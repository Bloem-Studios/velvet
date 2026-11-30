package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/Velvet-Project/velvet-server/internal/namekey"
)

// studioWebsiteCandidate is a studio as the website match sees it. nameKeys
// are its name and AKAs on the shared match key (namekey.Key), which
// decide whether two studios share a name. brands are the same names reduced
// to letters and digits, which only ever compare with a website's domain
// label: that is domain normalization, not name equality.
type studioWebsiteCandidate struct {
	nameKeys map[string]bool
	brands   map[string]bool
	domains  map[string]bool
	blocked  bool
}

func newStudioWebsiteCandidate(name string) *studioWebsiteCandidate {
	candidate := &studioWebsiteCandidate{nameKeys: map[string]bool{}, brands: map[string]bool{}, domains: map[string]bool{}}
	candidate.addName(name)
	return candidate
}

func (candidate *studioWebsiteCandidate) addName(name string) {
	if key := namekey.Key(name); key != "" {
		candidate.nameKeys[key] = true
	}
	if brand := studioIdentityKey(name); brand != "" {
		candidate.brands[brand] = true
	}
}

func studioProfileFromGraph(graph CatalogEntityGraph) studioWebsiteCandidate {
	profile := newStudioWebsiteCandidate(graph.Entity.Name)
	for _, claim := range graph.Claims {
		switch claim.Field {
		case "aliases":
			var aliases []string
			if json.Unmarshal(claim.ValueJSON, &aliases) == nil {
				for _, alias := range aliases {
					profile.addName(alias)
				}
			}
		case "urls":
			var urls []struct{ URL string }
			if json.Unmarshal(claim.ValueJSON, &urls) == nil {
				for _, item := range urls {
					if host := studioWebsiteHost(item.URL); host != "" {
						profile.domains[host] = true
					}
				}
			}
		}
	}
	return *profile
}

// MergeStudiosByEvidence requires independent provider identities and a
// dedicated website supported by matching studio names or AKAs. The generic
// merge remains available for an operator who has other evidence.
func (database *Database) MergeStudiosByEvidence(ctx context.Context, destinationID, sourceID string) (CatalogEntityGraph, error) {
	destination, err := database.GetCatalogEntityGraph(ctx, destinationID)
	if err != nil {
		return CatalogEntityGraph{}, err
	}
	source, err := database.GetCatalogEntityGraph(ctx, sourceID)
	if err != nil {
		return CatalogEntityGraph{}, err
	}
	if destination.Entity.Kind != CatalogEntityStudio || source.Entity.Kind != CatalogEntityStudio ||
		destination.Entity.LibraryID != source.Entity.LibraryID || destinationID == sourceID ||
		!studioWebsiteEvidenceMatches(studioProfileFromGraph(source), studioProfileFromGraph(destination)) {
		return CatalogEntityGraph{}, ErrCatalogRelationshipInvalid
	}
	for _, left := range destination.Aliases {
		for _, right := range source.Aliases {
			if left.Namespace == right.Namespace {
				return CatalogEntityGraph{}, ErrCatalogRelationshipInvalid
			}
		}
	}
	return database.MergeCatalogEntities(ctx, destinationID, sourceID, "matching_dedicated_website_and_name_or_aka")
}

func studioIdentityKey(name string) string {
	var builder strings.Builder
	for _, letter := range strings.ToLower(name) {
		if unicode.IsLetter(letter) || unicode.IsNumber(letter) {
			builder.WriteRune(letter)
		}
	}
	return builder.String()
}

func studioWebsiteHost(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
	parts := strings.Split(host, ".")
	if len(parts) < 2 {
		return ""
	}
	for _, excluded := range []string{"twitter.com", "x.com", "instagram.com", "facebook.com",
		"iafd.com", "indexxx.com", "stashdb.org", "theporndb.net", "wikipedia.org"} {
		if host == excluded || strings.HasSuffix(host, "."+excluded) {
			return ""
		}
	}
	return host
}

func studioURLsJSON(urls []string) []map[string]string {
	result := make([]map[string]string, 0, len(urls))
	for _, value := range urls {
		if strings.TrimSpace(value) != "" {
			result = append(result, map[string]string{"url": value})
		}
	}
	return result
}

func studioWebsiteEvidenceMatches(incoming, candidate studioWebsiteCandidate) bool {
	sharedName := false
	for key := range incoming.nameKeys {
		if key != "" && candidate.nameKeys[key] {
			sharedName = true
			break
		}
	}
	if !sharedName || candidate.blocked {
		return false
	}
	for host := range incoming.domains {
		if !candidate.domains[host] {
			continue
		}
		parts := strings.Split(host, ".")
		brand := studioIdentityKey(parts[len(parts)-2])
		if brand != "" && incoming.brands[brand] && candidate.brands[brand] {
			return true
		}
	}
	return false
}

// findStudioByWebsiteTx treats provider IDs as exact identities. Website and
// AKA evidence is used only when the provider ID is new, and only if a single
// studio has the same dedicated website and a compatible name or AKA.
//
// It also reports the studios the website evidence rules out, which the name
// fallback then skips: a studio already linked to another ID
// in the namespace, and a studio whose own dedicated websites are all
// different from the provider's. A studio with no recorded website is not
// ruled out.
func (database *Database) findStudioByWebsiteTx(ctx context.Context, tx *sql.Tx, libraryID, namespace string,
	identity sceneProviderIdentity) (string, map[string]bool, error) {
	incoming := *newStudioWebsiteCandidate(identity.name)
	for _, alias := range identity.aliases {
		incoming.addName(alias)
	}
	for _, raw := range identity.urls {
		if host := studioWebsiteHost(raw); host != "" {
			incoming.domains[host] = true
		}
	}
	if len(incoming.domains) == 0 {
		return "", nil, nil
	}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT entity.id, entity.name, claim.field_name,
		claim.value_json, alias.namespace FROM catalog_entities entity
		LEFT JOIN relational_metadata_claims claim ON claim.entity_id = entity.id
			AND claim.field_name IN ('aliases', 'urls')
		LEFT JOIN catalog_entity_aliases alias ON alias.entity_id = entity.id
		WHERE entity.library_id = ? AND entity.kind = ?`), libraryID, CatalogEntityStudio)
	if err != nil {
		return "", nil, fmt.Errorf("find studio website candidates: %w", err)
	}
	defer rows.Close()
	candidates := map[string]*studioWebsiteCandidate{}
	for rows.Next() {
		var id, name string
		var field, value, provider sql.NullString
		if err := rows.Scan(&id, &name, &field, &value, &provider); err != nil {
			return "", nil, fmt.Errorf("scan studio website candidate: %w", err)
		}
		candidate := candidates[id]
		if candidate == nil {
			candidate = newStudioWebsiteCandidate(name)
			candidates[id] = candidate
		}
		if provider.Valid && provider.String == namespace {
			candidate.blocked = true
		}
		if !field.Valid || !value.Valid {
			continue
		}
		switch field.String {
		case "aliases":
			var aliases []string
			if json.Unmarshal([]byte(value.String), &aliases) == nil {
				for _, alias := range aliases {
					candidate.addName(alias)
				}
			}
		case "urls":
			var urls []struct{ URL string }
			if json.Unmarshal([]byte(value.String), &urls) == nil {
				for _, item := range urls {
					if host := studioWebsiteHost(item.URL); host != "" {
						candidate.domains[host] = true
					}
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return "", nil, fmt.Errorf("iterate studio website candidates: %w", err)
	}
	excluded := map[string]bool{}
	matches := []string{}
	for id, candidate := range candidates {
		if studioWebsiteEvidenceMatches(incoming, *candidate) {
			matches = append(matches, id)
		}
		if candidate.blocked || (len(candidate.domains) > 0 && !sharesStudioWebsite(incoming, *candidate)) {
			excluded[id] = true
		}
	}
	if len(matches) == 1 {
		return matches[0], excluded, nil
	}
	return "", excluded, nil
}

func sharesStudioWebsite(incoming, candidate studioWebsiteCandidate) bool {
	for host := range incoming.domains {
		if candidate.domains[host] {
			return true
		}
	}
	return false
}
