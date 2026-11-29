package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The versioned repair attributes previously unowned links to
// the highest-ranked provider naming their identity in its latest claim.
// It commits the cursor with each batch and yields between batches so other
// writers can take the library identity lock.
const (
	sceneLinkInferenceID = "scene_links_v2"
	// sceneLinkInferenceBatch keeps each batch, which holds its libraries'
	// identity locks, to tens of milliseconds on PostgreSQL.
	sceneLinkInferenceBatch = 250
	// sceneLinkInferenceChunk bounds the bound parameters one statement uses.
	sceneLinkInferenceChunk = 400
	// sceneLinkInferenceClaimBudget bounds the stored studio, performers and
	// tags claim rows one batch reads under the lock, so scenes with a long
	// observation history make a batch smaller rather than longer. A batch
	// always takes at least one scene.
	sceneLinkInferenceClaimBudget = 5_000
)

// sceneLinkInferencePause is the pause between batches, which lets other
// writers take the rows a batch locked.
const sceneLinkInferencePause = 20 * time.Millisecond

// sceneLinkInferenceInsideBatch is a test seam run inside a batch's locked
// transaction, after its reads and before its writes.
var sceneLinkInferenceInsideBatch func()

// sceneLinkInferenceBeforeBatch is a test seam run after a batch's scenes are
// chosen and before its transaction begins, where a concurrent apply could
// land.
var sceneLinkInferenceBeforeBatch func()

// RunSceneLinkSourceInference infers the sources of existing scene links
// batch by batch until none remain or ctx ends.
func (database *Database) RunSceneLinkSourceInference(ctx context.Context) error {
	// A batch is bounded and always runs to its commit or rollback: stopping
	// cancels ctx, which is checked between batches, never inside one. A
	// transaction cancelled mid-write is rolled back on another goroutine,
	// which can still hold its locks after the server's Close returns.
	work := context.WithoutCancel(ctx)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		done, err := database.InferSceneLinkSourcesBatch(work, sceneLinkInferenceBatch)
		if err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(sceneLinkInferencePause):
		}
	}
}

// InferSceneLinkSourcesBatch infers the sources of the links of up to limit
// scenes after the stored cursor and commits them with the advanced cursor.
// It reports true once every scene has been visited.
func (database *Database) InferSceneLinkSourcesBatch(ctx context.Context, limit int) (bool, error) {
	if limit < 1 {
		return false, ErrCatalogRelationshipInvalid
	}
	var after, completed string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT after_scene_id, completed_at
		FROM scene_link_source_inference WHERE id=?`), sceneLinkInferenceID).Scan(&after, &completed)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read scene link source inference: %w", err)
	}
	if strings.TrimSpace(completed) != "" {
		return true, nil
	}
	scenes, err := database.stringColumn(ctx, `SELECT id FROM scenes WHERE id > ? ORDER BY id LIMIT ?`, after, limit)
	if err != nil {
		return false, fmt.Errorf("list scenes for link source inference: %w", err)
	}
	if scenes, err = database.sceneLinkInferenceWithinBudget(ctx, scenes); err != nil {
		return false, err
	}
	now := time.Now().UTC()
	if len(scenes) == 0 {
		if _, err := database.sql.ExecContext(ctx, database.bind(`UPDATE scene_link_source_inference
			SET completed_at=?, updated_at=? WHERE id=? AND after_scene_id=? AND completed_at=''`),
			formatTime(now), formatTime(now), sceneLinkInferenceID, after); err != nil {
			return false, fmt.Errorf("complete scene link source inference: %w", err)
		}
		return true, nil
	}
	if sceneLinkInferenceBeforeBatch != nil {
		sceneLinkInferenceBeforeBatch()
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin scene link source inference: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := database.lockSceneLibrariesTx(ctx, tx, scenes, true); lockNotAvailable(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	inferred, err := database.inferSceneLinkSources(ctx, tx, scenes)
	if err != nil {
		return false, err
	}
	if sceneLinkInferenceInsideBatch != nil {
		sceneLinkInferenceInsideBatch()
	}
	for start := 0; start < len(inferred); start += sceneLinkInferenceChunk / 3 {
		chunk := inferred[start:min(len(inferred), start+sceneLinkInferenceChunk/3)]
		if err := database.insertInferredSceneLinksTx(ctx, tx, chunk, now); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE scene_link_source_inference SET after_scene_id=?, updated_at=?
		WHERE id=? AND after_scene_id=? AND completed_at=''`),
		scenes[len(scenes)-1], formatTime(now), sceneLinkInferenceID, after); err != nil {
		return false, fmt.Errorf("advance scene link source inference: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit scene link source inference: %w", err)
	}
	return false, nil
}

type inferredSceneLink struct {
	providerID, sceneID, entityID string
}

func (database *Database) insertInferredSceneLinksTx(ctx context.Context, tx *sql.Tx, links []inferredSceneLink,
	now time.Time) error {
	if len(links) == 0 {
		return nil
	}
	values := make([]string, len(links))
	args := []any{formatTime(now)}
	for index, link := range links {
		values[index] = "(?,?,?)"
		args = append(args, link.providerID, link.sceneID, link.entityID)
	}
	args = append(args, sceneLinkTarget, sceneLinkTarget)
	query := `INSERT INTO metadata_provider_relationship_ownership
		(provider_id,target_kind,target_id,entity_id,active,created_at)
		SELECT v.column1, '` + sceneLinkTarget + `', v.column2, v.column3, TRUE, CAST(? AS VARCHAR(35))
		FROM (VALUES ` + strings.Join(values, ",") + `) AS v
		WHERE EXISTS (SELECT 1 FROM scene_entity_relationships link WHERE link.scene_id=v.column2
			AND link.entity_id=v.column3)
		AND NOT EXISTS (SELECT 1 FROM metadata_provider_relationship_ownership owner WHERE owner.target_kind=?
			AND owner.target_id=v.column2 AND owner.entity_id=v.column3)
		AND NOT EXISTS (SELECT 1 FROM catalog_manual_relationship_authority manual WHERE manual.target_kind=?
			AND manual.target_id=v.column2 AND manual.entity_id=v.column3)`
	if _, err := tx.ExecContext(ctx, database.bind(query), args...); err != nil {
		return fmt.Errorf("record inferred scene link sources: %w", err)
	}
	return nil
}

// inferSceneLinkSources chooses one recorded provider per unattributed
// link using only the latest observation per provider and field.
func (database *Database) inferSceneLinkSources(ctx context.Context, tx *sql.Tx, scenes []string) ([]inferredSceneLink, error) {
	type link struct {
		sceneID, entityID string
		kind              CatalogEntityKind
	}
	links := []link{}
	entities := map[string]bool{}
	for start := 0; start < len(scenes); start += sceneLinkInferenceChunk {
		chunk := scenes[start:min(len(scenes), start+sceneLinkInferenceChunk)]
		args := append(stringArgs(chunk), sceneLinkTarget, sceneLinkTarget)
		rows, err := tx.QueryContext(ctx, database.bind(`SELECT relationship.scene_id, relationship.entity_id,
			entity.kind FROM scene_entity_relationships relationship
			JOIN catalog_entities entity ON entity.id=relationship.entity_id
			WHERE relationship.scene_id IN (`+placeholders(len(chunk))+`)
			AND entity.kind IN ('performer','studio','tag')
			AND NOT EXISTS (SELECT 1 FROM metadata_provider_relationship_ownership owner WHERE owner.target_kind=?
				AND owner.target_id=relationship.scene_id AND owner.entity_id=relationship.entity_id)
			AND NOT EXISTS (SELECT 1 FROM catalog_manual_relationship_authority manual WHERE manual.target_kind=?
				AND manual.target_id=relationship.scene_id AND manual.entity_id=relationship.entity_id)`), args...)
		if err != nil {
			return nil, fmt.Errorf("list scene links for source inference: %w", err)
		}
		for rows.Next() {
			var item link
			if err := rows.Scan(&item.sceneID, &item.entityID, &item.kind); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan scene link for source inference: %w", err)
			}
			links = append(links, item)
			entities[item.entityID] = true
		}
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf("close scene links for source inference: %w", err)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate scene links for source inference: %w", err)
		}
	}
	if len(links) == 0 {
		return nil, nil
	}
	claims, err := database.sceneLinkClaims(ctx, tx, scenes)
	if err != nil {
		return nil, err
	}
	if len(claims) == 0 {
		return nil, nil
	}
	aliases, err := database.sceneLinkAliases(ctx, tx, entities)
	if err != nil {
		return nil, err
	}
	result := []inferredSceneLink{}
	for _, item := range links {
		var owner rankedSceneLinkProvider
		for _, provider := range claims[item.sceneID] {
			if namesSceneLink(provider.fields[item.kind], aliases[item.entityID]) &&
				(owner.ProviderID == "" || compareSceneLinkProviders(provider.rankedSceneLinkProvider, owner) < 0) {
				owner = provider.rankedSceneLinkProvider
			}
		}
		if owner.ProviderID != "" {
			result = append(result, inferredSceneLink{providerID: owner.ProviderID, sceneID: item.sceneID,
				entityID: item.entityID})
		}
	}
	return result, nil
}

// sceneLinkInferenceWithinBudget keeps the leading scenes whose stored
// studio, performers and tags claims fit the batch's claim budget. It reads
// only an index-covered count, outside the batch's lock.
func (database *Database) sceneLinkInferenceWithinBudget(ctx context.Context, scenes []string) ([]string, error) {
	if len(scenes) == 0 {
		return scenes, nil
	}
	counts := map[string]int{}
	for start := 0; start < len(scenes); start += sceneLinkInferenceChunk {
		chunk := scenes[start:min(len(scenes), start+sceneLinkInferenceChunk)]
		rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT scene_id, COUNT(*)
			FROM scene_provider_metadata_claims WHERE scene_id IN (`+placeholders(len(chunk))+`)
			AND field_name IN ('studio','performers','tags') GROUP BY scene_id`), stringArgs(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("count scene claims for link source inference: %w", err)
		}
		for rows.Next() {
			var sceneID string
			var count int
			if err := rows.Scan(&sceneID, &count); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan scene claim count for link source inference: %w", err)
			}
			counts[sceneID] = count
		}
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf("close scene claim counts for link source inference: %w", err)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate scene claim counts for link source inference: %w", err)
		}
	}
	total := 0
	for index, sceneID := range scenes {
		total += counts[sceneID]
		if index > 0 && total > sceneLinkInferenceClaimBudget {
			return scenes[:index], nil
		}
	}
	return scenes, nil
}

type sceneLinkProviderClaims struct {
	rankedSceneLinkProvider
	fields map[CatalogEntityKind]map[string]bool
}

// sceneLinkClaims indexes identities from the latest unexpired observation
// per scene, provider and link field.
func (database *Database) sceneLinkClaims(ctx context.Context, tx *sql.Tx,
	scenes []string) (map[string]map[string]*sceneLinkProviderClaims, error) {
	result := map[string]map[string]*sceneLinkProviderClaims{}
	unexpired, expiryArgs := unexpiredClaimSQL(sceneProviderClaimExpiry, "p", "c", database.claimResolutionNow())
	for start := 0; start < len(scenes); start += sceneLinkInferenceChunk {
		chunk := scenes[start:min(len(scenes), start+sceneLinkInferenceChunk)]
		args := append(stringArgs(chunk), expiryArgs...)
		latest := `SELECT DISTINCT ON (c.scene_id, c.provider_id, c.field_name)
			c.scene_id, c.provider_id, c.field_name, c.value_json, c.observed_at
			FROM scene_provider_metadata_claims c
			WHERE c.scene_id IN (` + placeholders(len(chunk)) + `) AND c.field_name IN ('studio','performers','tags')
			ORDER BY c.scene_id, c.provider_id, c.field_name, ` + observedOrderSQL("c.observed_at") + ` DESC, c.id DESC`
		rows, err := tx.QueryContext(ctx, database.bind(`SELECT c.scene_id, c.provider_id, c.field_name, c.value_json,
			p.provider_key, p.name, p.adapter_kind, p.plugin_id, p.endpoint
			FROM (`+latest+`) c JOIN metadata_providers p ON p.id=c.provider_id WHERE `+unexpired), args...)
		if err != nil {
			return nil, fmt.Errorf("list scene link claims: %w", err)
		}
		for rows.Next() {
			var sceneID, field, value string
			var provider MetadataProvider
			if err := rows.Scan(&sceneID, &provider.ID, &field, &value,
				&provider.Key, &provider.Name, &provider.Adapter, &provider.PluginID, &provider.Endpoint); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan scene link claim: %w", err)
			}
			identities, err := decodeSceneProviderIdentities([]ProviderMetadataClaim{{Field: field, ValueJSON: []byte(value)}})
			if err != nil || len(identities) == 0 {
				continue
			}
			if result[sceneID] == nil {
				result[sceneID] = map[string]*sceneLinkProviderClaims{}
			}
			byProvider := result[sceneID][provider.ID]
			if byProvider == nil {
				byProvider = &sceneLinkProviderClaims{rankedSceneLinkProvider: rankSceneLinkProvider(provider),
					fields: map[CatalogEntityKind]map[string]bool{}}
				result[sceneID][provider.ID] = byProvider
			}
			for _, identity := range identities {
				named := byProvider.fields[identity.kind]
				if named == nil {
					named = map[string]bool{}
					byProvider.fields[identity.kind] = named
				}
				for _, key := range sceneLinkIdentityKeys(provider, identity) {
					named[key] = true
				}
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate scene link claims: %w", err)
		}
	}
	return result, nil
}

func namesSceneLink(identities map[string]bool, aliases []string) bool {
	for _, alias := range aliases {
		if identities[alias] {
			return true
		}
	}
	return false
}

// sceneLinkIdentityKeys are the alias keys under which a provider identity
// names a local entity.
func sceneLinkIdentityKeys(provider MetadataProvider, identity sceneProviderIdentity) []string {
	namespace, valid := sceneProviderIdentityNamespace(provider, identity)
	if !valid {
		return nil
	}
	keys := []string{namespace + "\x00" + identity.externalID}
	if provider.claimAdapter() == MetadataProviderAdapterStashBox && identity.kind != CatalogEntityTag {
		if imported := StashBoxEndpointNamespace(provider.Endpoint, string(identity.kind)); imported != "" {
			keys = append(keys, imported+"\x00"+identity.externalID)
		}
	}
	return keys
}

func (database *Database) sceneLinkAliases(ctx context.Context, tx *sql.Tx,
	entities map[string]bool) (map[string][]string, error) {
	ids := make([]string, 0, len(entities))
	for id := range entities {
		ids = append(ids, id)
	}
	aliases := map[string][]string{}
	for start := 0; start < len(ids); start += sceneLinkInferenceChunk {
		chunk := ids[start:min(len(ids), start+sceneLinkInferenceChunk)]
		rows, err := tx.QueryContext(ctx, database.bind(`SELECT entity_id, namespace, external_id
			FROM catalog_entity_aliases WHERE entity_id IN (`+placeholders(len(chunk))+`) AND retired_into=''`), stringArgs(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("list entity aliases for link source inference: %w", err)
		}
		for rows.Next() {
			var entityID, namespace, externalID string
			if err := rows.Scan(&entityID, &namespace, &externalID); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan entity alias for link source inference: %w", err)
			}
			aliases[entityID] = append(aliases[entityID], namespace+"\x00"+externalID)
		}
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf("close entity aliases for link source inference: %w", err)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate entity aliases for link source inference: %w", err)
		}
	}
	return aliases, nil
}

// lockSceneLibrariesTx takes the library identity lock of every library the
// scenes belong to, in library ID order so two batches cannot deadlock.
// The source repair yields on contention, while title reconciliation waits.
func (database *Database) lockSceneLibrariesTx(ctx context.Context, tx *sql.Tx, scenes []string, nowait bool) error {
	libraries := map[string]bool{}
	for start := 0; start < len(scenes); start += sceneLinkInferenceChunk {
		chunk := scenes[start:min(len(scenes), start+sceneLinkInferenceChunk)]
		rows, err := tx.QueryContext(ctx, database.bind(`SELECT DISTINCT library_id FROM scenes WHERE id IN (`+
			placeholders(len(chunk))+`)`), stringArgs(chunk)...)
		if err != nil {
			return fmt.Errorf("list scene libraries for link source inference: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan scene library for link source inference: %w", err)
			}
			libraries[id] = true
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close scene libraries for link source inference: %w", err)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate scene libraries for link source inference: %w", err)
		}
	}
	ids := make([]string, 0, len(libraries))
	for id := range libraries {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if nowait {
			if _, err := tx.ExecContext(ctx, database.bind(`SELECT id FROM libraries WHERE id=? FOR NO KEY UPDATE NOWAIT`), id); err != nil {
				return fmt.Errorf("acquire scene link inference identity lock: %w", err)
			}
		} else if err := database.lockLibraryIdentitiesTx(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

func (database *Database) stringColumn(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := database.sql.QueryContext(ctx, database.bind(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []string{}
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func placeholders(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

func stringArgs(values []string) []any {
	args := make([]any, len(values))
	for index, value := range values {
		args[index] = value
	}
	return args
}
