package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Retired provider IDs. A provider that merges two of its records keeps answering for
// the merged one: StashDB lists a performer's merged IDs (merged_ids) on its current record, and a
// fetch of a merged ID says which record it was merged into (merged_into_id). Both IDs stay on the
// local performer, so old Stash imports and scene references still resolve, but the merged one is
// retired: catalog_entity_aliases.retired_into names the current ID it was merged into, and the
// performer shows one identity for the provider with its retired IDs as a quiet line.
//
// An ID is retired when the record's own provider evidence says so: a fetch of it redirected
// (mergedIntoId), a fetch of the record's current ID listed it, or the claim itself carries the
// stash-box plugin's marker (retiredId with mergedInto). Redirects are followed to the end of their
// chain; a parked chain retires nothing.

// retiredMarker is the stash-box plugin's marker on a merged ID's external_alias claim.
type retiredMarker struct {
	RetiredID  bool   `json:"retiredId"`
	MergedInto string `json:"mergedInto"`
}

func claimRetiredMarker(evidence json.RawMessage) (retiredMarker, bool) {
	var decoded struct {
		retiredMarker
		SourceEvidence retiredMarker `json:"sourceEvidence"`
	}
	if json.Unmarshal(evidence, &decoded) != nil {
		return retiredMarker{}, false
	}
	for _, marker := range []retiredMarker{decoded.retiredMarker, decoded.SourceEvidence} {
		if marker.RetiredID && strings.TrimSpace(marker.MergedInto) != "" {
			return retiredMarker{RetiredID: true, MergedInto: strings.TrimSpace(marker.MergedInto)}, true
		}
	}
	return retiredMarker{}, false
}

// retiredProviderIDs works out, from a record's held IDs and its claims (external_alias and
// redirect evidence), which held IDs are retired and the current ID each was merged into. Every
// spelling of a retired ID is marked (only one alias row per ID was).
//
// Direction comes from the provider's explicit word: a redirect (the fetched ID answers as another)
// and the stash-box plugin's retired marker. A fetch's listing joins the IDs it lists to the record
// that is live, the fetched ID followed along those redirects, so a redirected answer listing the
// old and the new ID retires the old one into the new one (the listing pointed the
// new ID back at the fetched old one, against the redirect, and the cycle marked neither). An ID
// the provider explicitly redirected keeps that direction.
func retiredProviderIDs(ids []heldProviderID, claims []ProviderMetadataClaim, providers []string) map[heldProviderID]string {
	key := func(namespace, externalID string) string {
		return PerformerIDProvider(namespace) + "\x00" + strings.TrimSpace(externalID)
	}
	held := map[string][]heldProviderID{}
	for _, id := range ids {
		held[key(id.namespace, id.externalID)] = append(held[key(id.namespace, id.externalID)], id)
	}
	explicit, listings := []storedProviderRedirect{}, map[string][]ProviderMetadataClaim{}
	for index, claim := range claims {
		provider := PerformerIDProvider(providers[index])
		if redirect, found := providerRedirectFromClaims([]ProviderMetadataClaim{{EvidenceJSON: claim.EvidenceJSON}}); found {
			explicit = append(explicit, storedProviderRedirect{namespace: provider, from: redirect.from, to: redirect.to})
		}
		if claim.Field != "external_alias" {
			continue
		}
		listings[provider] = append(listings[provider], claim)
		var value struct {
			ExternalID string `json:"externalId"`
		}
		if marker, found := claimRetiredMarker(claim.EvidenceJSON); found && json.Unmarshal(claim.ValueJSON, &value) == nil &&
			strings.TrimSpace(value.ExternalID) != "" && strings.TrimSpace(value.ExternalID) != marker.MergedInto {
			explicit = append(explicit, storedProviderRedirect{namespace: provider, from: strings.TrimSpace(value.ExternalID), to: marker.MergedInto})
		}
	}
	// Where the provider's explicit word leads from an ID: the end of its chain, or itself.
	next := map[string]string{}
	for _, redirect := range explicit {
		next[key(redirect.namespace, redirect.from)] = strings.TrimSpace(redirect.to)
	}
	live := func(provider, id string) string {
		for seen := map[string]bool{}; !seen[id]; {
			seen[id] = true
			to, found := next[key(provider, id)]
			if !found {
				return id
			}
			id = to
		}
		return id
	}
	edges := slices.Clone(explicit)
	for _, provider := range slices.Sorted(maps.Keys(listings)) {
		for _, join := range fetchListingJoins(provider, listings[provider]) {
			// join.to is the fetched ID; each other ID it listed goes to the live record.
			target := live(provider, join.to)
			for _, id := range []string{join.from, join.to} {
				if _, redirected := next[key(provider, id)]; redirected || id == target {
					continue
				}
				edges = append(edges, storedProviderRedirect{namespace: provider, from: id, to: target})
			}
		}
	}
	slices.SortFunc(edges, func(left, right storedProviderRedirect) int {
		return strings.Compare(left.namespace+"\x00"+left.from+"\x00"+left.to, right.namespace+"\x00"+right.from+"\x00"+right.to)
	})
	edges = slices.Compact(edges)
	kept := redirectsFromHeldIDs(edges, func(redirect storedProviderRedirect) bool {
		return len(held[key(redirect.namespace, redirect.from)]) > 0
	})
	ends, _ := providerRedirectChainEnds(kept)
	retired := map[heldProviderID]string{}
	for _, end := range ends {
		if end.to == end.from {
			continue
		}
		for _, id := range held[key(end.namespace, end.from)] {
			retired[id] = end.to
		}
	}
	return retired
}

// markRetiredProviderIDsTx sets retired_into on the entity's IDs from its own provider evidence,
// and clears it on an ID that is no longer retired.
func (database *Database) markRetiredProviderIDsTx(ctx context.Context, tx *sql.Tx, entityID string) error {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT namespace, external_id, retired_into FROM catalog_entity_aliases
		WHERE entity_id = ?`), entityID)
	if err != nil {
		return fmt.Errorf("read entity provider IDs: %w", err)
	}
	ids, current := []heldProviderID{}, map[heldProviderID]string{}
	for rows.Next() {
		var id heldProviderID
		var into string
		if err := rows.Scan(&id.namespace, &id.externalID, &into); err != nil {
			_ = rows.Close()
			return err
		}
		ids, current[id] = append(ids, id), into
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	claimRows, err := tx.QueryContext(ctx, database.bind(`SELECT provider, field_name, value_json, evidence_json
		FROM relational_metadata_claims WHERE entity_id = ? AND (field_name = 'external_alias' OR evidence_json LIKE '%mergedIntoId%')
		ORDER BY id`), entityID)
	if err != nil {
		return fmt.Errorf("read entity provider evidence: %w", err)
	}
	claims, providers := []ProviderMetadataClaim{}, []string{}
	for claimRows.Next() {
		var provider, field, value, evidence string
		if err := claimRows.Scan(&provider, &field, &value, &evidence); err != nil {
			_ = claimRows.Close()
			return err
		}
		claims = append(claims, ProviderMetadataClaim{Field: field, ValueJSON: json.RawMessage(value), EvidenceJSON: json.RawMessage(evidence)})
		providers = append(providers, provider)
	}
	if err := claimRows.Close(); err != nil {
		return err
	}
	retired := retiredProviderIDs(ids, claims, providers)
	for _, id := range ids {
		if retired[id] == current[id] {
			continue
		}
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE catalog_entity_aliases SET retired_into = ?
			WHERE entity_id = ? AND namespace = ? AND external_id = ?`), retired[id], entityID, id.namespace, id.externalID); err != nil {
			return fmt.Errorf("mark retired provider ID: %w", err)
		}
	}
	return nil
}

// backfillRetiredProviderIDs marks the retired IDs of every entity holding two IDs from one
// provider, from the provider evidence it already has.
func (database *Database) backfillRetiredProviderIDs(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT entity_id, namespace FROM catalog_entity_aliases ORDER BY entity_id`)
	if err != nil {
		return fmt.Errorf("list entity provider IDs: %w", err)
	}
	counts := map[string]map[string]int{}
	order := []string{}
	for rows.Next() {
		var entityID, namespace string
		if err := rows.Scan(&entityID, &namespace); err != nil {
			_ = rows.Close()
			return err
		}
		if counts[entityID] == nil {
			counts[entityID] = map[string]int{}
			order = append(order, entityID)
		}
		counts[entityID][PerformerIDProvider(namespace)]++
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, entityID := range order {
		several := false
		for _, count := range counts[entityID] {
			several = several || count > 1
		}
		if !several {
			continue
		}
		if err := database.markRetiredProviderIDsTx(ctx, tx, entityID); err != nil {
			return err
		}
	}
	return nil
}
