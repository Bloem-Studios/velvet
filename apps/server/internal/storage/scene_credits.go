package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Scene credit roles. A provider's "credits" claim lists them; a
// "cast_names" claim lists cast names only.
const (
	SceneCreditCast     = "cast"
	SceneCreditDirector = "director"
	SceneCreditWriter   = "writer"
	SceneCreditProducer = "producer"
)

// maximumSceneCredits bounds the credits a scene shows.
const maximumSceneCredits = 200

// SceneCredit is one cast or crew credit. PerformerID is set only when the
// credit's provider person ID is a known performer's alias.
type SceneCredit struct {
	Role        string
	Name        string
	Character   string
	PerformerID string
}

// providerSceneCredit is one entry of a "credits" claim.
type providerSceneCredit struct {
	Role      string `json:"role"`
	Name      string `json:"name"`
	Character string `json:"character"`
	Person    *struct {
		ID        string `json:"id"`
		Namespace string `json:"namespace"`
	} `json:"person"`
}

// sceneCreditAlias is a credit's provider person ID.
type sceneCreditAlias struct{ namespace, externalID string }

// SceneCredits resolves a scene's credits from the best-ranked provider that
// sends a "credits" claim, else from the best "cast_names" claim.
func (database *Database) SceneCredits(ctx context.Context, sceneID string) ([]SceneCredit, error) {
	unexpired, expiryArguments := unexpiredClaimSQL(sceneProviderClaimExpiry, "p", "c", database.claimResolutionNow())
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT c.field_name,c.value_json,p.provider_key,p.library_id
		FROM scene_provider_metadata_claims c JOIN metadata_providers p ON p.id=c.provider_id
		WHERE c.scene_id=? AND c.field_name IN ('credits','cast_names')
		AND `+latestSceneProviderObservationSQL+` AND `+unexpired+`
		ORDER BY c.field_name='credits' DESC,`+sceneProviderClaimRankOrder), append([]any{sceneID}, expiryArguments...)...)
	if err != nil {
		return nil, fmt.Errorf("resolve scene credits: %w", err)
	}
	var credits []SceneCredit
	var aliases []sceneCreditAlias
	var libraryID string
	for rows.Next() {
		var field, encoded, providerKey, library string
		if err := rows.Scan(&field, &encoded, &providerKey, &library); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan scene credit claim: %w", err)
		}
		if field == "credits" {
			credits, aliases = decodeSceneCredits(encoded, providerKey)
		} else {
			credits, aliases = decodeSceneCastNames(encoded), nil
		}
		if len(credits) > 0 {
			libraryID = library
			break
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("read scene credit claims: %w", err)
	}
	_ = rows.Close()
	if len(credits) == 0 {
		return []SceneCredit{}, nil
	}
	performers, err := database.sceneCreditPerformers(ctx, libraryID, aliases)
	if err != nil {
		return nil, err
	}
	for index, alias := range aliases {
		if alias.externalID != "" {
			credits[index].PerformerID = performers[alias]
		}
	}
	return credits, nil
}

// decodeSceneCredits keeps valid credits; a person ID counts only in the
// provider's own namespace or its ":person" namespace.
func decodeSceneCredits(encoded, providerKey string) ([]SceneCredit, []sceneCreditAlias) {
	var values []providerSceneCredit
	if json.Unmarshal([]byte(encoded), &values) != nil || len(values) > 500 {
		return nil, nil
	}
	credits, aliases := []SceneCredit{}, []sceneCreditAlias{}
	for _, value := range values {
		role := strings.TrimSpace(value.Role)
		name, character := strings.TrimSpace(value.Name), strings.TrimSpace(value.Character)
		switch role {
		case SceneCreditCast, SceneCreditDirector, SceneCreditWriter, SceneCreditProducer:
		default:
			continue
		}
		if name == "" || len(name) > 240 {
			continue
		}
		if len(character) > 240 || role != SceneCreditCast {
			character = ""
		}
		alias := sceneCreditAlias{}
		if value.Person != nil {
			namespace, externalID := strings.TrimSpace(value.Person.Namespace), strings.TrimSpace(value.Person.ID)
			if namespace == "" {
				namespace = providerKey
			}
			if externalID != "" && len(externalID) <= 191 && (namespace == providerKey || namespace == providerKey+":person") {
				alias = sceneCreditAlias{namespace: namespace, externalID: externalID}
			}
		}
		credits = append(credits, SceneCredit{Role: role, Name: name, Character: character})
		aliases = append(aliases, alias)
		if len(credits) == maximumSceneCredits {
			break
		}
	}
	return credits, aliases
}

// decodeSceneCastNames reads a list of cast names.
func decodeSceneCastNames(encoded string) []SceneCredit {
	var names []string
	if json.Unmarshal([]byte(encoded), &names) != nil || len(names) > 500 {
		return nil
	}
	credits := []SceneCredit{}
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" && len(name) <= 240 {
			credits = append(credits, SceneCredit{Role: SceneCreditCast, Name: name})
		}
		if len(credits) == maximumSceneCredits {
			break
		}
	}
	return credits
}

// sceneCreditPerformers maps provider person IDs to the library's performers.
func (database *Database) sceneCreditPerformers(ctx context.Context, libraryID string,
	aliases []sceneCreditAlias) (map[sceneCreditAlias]string, error) {
	found := map[sceneCreditAlias]string{}
	clauses, arguments := []string{}, []any{CatalogEntityPerformer, libraryID}
	seen := map[sceneCreditAlias]struct{}{}
	for _, alias := range aliases {
		if _, duplicate := seen[alias]; duplicate || alias.externalID == "" {
			continue
		}
		seen[alias] = struct{}{}
		clauses = append(clauses, "(a.namespace=? AND a.external_id=?)")
		arguments = append(arguments, alias.namespace, alias.externalID)
	}
	if len(clauses) == 0 {
		return found, nil
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT a.namespace,a.external_id,e.id
		FROM catalog_entity_aliases a JOIN catalog_entities e ON e.id=a.entity_id AND e.kind=? AND e.library_id=a.library_id
		WHERE a.library_id=? AND (`+strings.Join(clauses, " OR ")+`)`), arguments...)
	if err != nil {
		return nil, fmt.Errorf("resolve scene credit performers: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var alias sceneCreditAlias
		var entityID string
		if err := rows.Scan(&alias.namespace, &alias.externalID, &entityID); err != nil {
			return nil, fmt.Errorf("scan scene credit performer: %w", err)
		}
		found[alias] = entityID
	}
	return found, rows.Err()
}
