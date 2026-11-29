package storage

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Link provenance stores at most one provider source for a scene link.
// That row grants studio replacement and upstream re-pointing authority.
// Other providers' latest claims can corroborate the link at read time.
// An operator's addition has manual authority, and their removal blocks
// re-adds by every provider. A link without either source is imported.
const (
	SceneLinkSourceManual   = "manual"
	SceneLinkSourceImported = "imported"
	SceneLinkSourceProvider = "provider"
)

// sceneLinkTarget is the target kind scene rows use in the relationship
// authority tables.
const sceneLinkTarget = "scene"

// sceneLinkEveryProvider is the rejection extension that bars every
// automatic source, as an image's manual removal does.
const sceneLinkEveryProvider = "*"

// SceneLinkProvider identifies a provider supporting a scene link.
type SceneLinkProvider struct {
	ProviderID   string `json:"providerId"`
	ProviderKey  string `json:"providerKey"`
	ProviderName string `json:"providerName"`
}

// SceneLinkSource is where one scene link came from. The scalar provider
// identifies the first ranked provider, or the recorded source when none
// still returns the link. Providers includes the full ranked list in v2.
type SceneLinkSource struct {
	Kind         string              `json:"kind"`
	ProviderID   string              `json:"providerId,omitempty"`
	ProviderKey  string              `json:"providerKey,omitempty"`
	ProviderName string              `json:"providerName,omitempty"`
	Providers    []SceneLinkProvider `json:"providers,omitempty"`
	// NoLongerReturned reports that no provider still returns a provider link.
	NoLongerReturned bool `json:"noLongerReturned"`
}

type rankedSceneLinkProvider struct {
	SceneLinkProvider
	rank int
}

func rankSceneLinkProvider(provider MetadataProvider) rankedSceneLinkProvider {
	return rankedSceneLinkProvider{SceneLinkProvider: SceneLinkProvider{ProviderID: provider.ID,
		ProviderKey: provider.Key, ProviderName: provider.Name}, rank: mainImageProviderRank(provider)}
}

func compareSceneLinkProviders(a, b rankedSceneLinkProvider) int {
	if byRank := cmp.Compare(a.rank, b.rank); byRank != 0 {
		return byRank
	}
	if byKey := cmp.Compare(a.ProviderKey, b.ProviderKey); byKey != 0 {
		return byKey
	}
	return cmp.Compare(a.ProviderID, b.ProviderID)
}

// ListSceneLinkSources returns the source of each of a scene's links of one
// kind, keyed by entity ID. Every linked entity has an entry.
func (database *Database) ListSceneLinkSources(ctx context.Context, sceneID string,
	kind CatalogEntityKind) (map[string]SceneLinkSource, error) {
	if !sceneLinkKind(kind) {
		return nil, ErrCatalogRelationshipInvalid
	}
	tx, err := database.sql.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, fmt.Errorf("begin scene link source read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT relationship.entity_id,
		COALESCE(provider.id,''), COALESCE(provider.provider_key,''), COALESCE(provider.name,''),
		COALESCE(provider.adapter_kind,''), COALESCE(provider.plugin_id,''), COALESCE(provider.endpoint,''),
		COALESCE(ownership.active,FALSE), manual.entity_id IS NOT NULL
		FROM scene_entity_relationships relationship
		JOIN catalog_entities entity ON entity.id=relationship.entity_id
		LEFT JOIN metadata_provider_relationship_ownership ownership ON ownership.target_kind=?
			AND ownership.target_id=relationship.scene_id AND ownership.entity_id=relationship.entity_id
		LEFT JOIN metadata_providers provider ON provider.id=ownership.provider_id
		LEFT JOIN catalog_manual_relationship_authority manual ON manual.target_kind=?
			AND manual.target_id=relationship.scene_id AND manual.entity_id=relationship.entity_id
		WHERE relationship.scene_id=? AND entity.kind=?
		ORDER BY relationship.entity_id, ownership.created_at, ownership.provider_id`), sceneLinkTarget,
		sceneLinkTarget, sceneID, kind)
	if err != nil {
		return nil, fmt.Errorf("list scene link sources: %w", err)
	}
	type ownedLink struct {
		provider rankedSceneLinkProvider
		active   bool
	}
	sources := map[string]SceneLinkSource{}
	owned := map[string]ownedLink{}
	entities := map[string]bool{}
	for rows.Next() {
		var entityID string
		var provider MetadataProvider
		var active, manual bool
		if err := rows.Scan(&entityID, &provider.ID, &provider.Key, &provider.Name, &provider.Adapter,
			&provider.PluginID, &provider.Endpoint, &active, &manual); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan scene link source: %w", err)
		}
		if _, seen := sources[entityID]; seen {
			continue
		}
		switch {
		case manual:
			sources[entityID] = SceneLinkSource{Kind: SceneLinkSourceManual}
		case provider.ID == "":
			sources[entityID] = SceneLinkSource{Kind: SceneLinkSourceImported}
		default:
			sources[entityID] = SceneLinkSource{Kind: SceneLinkSourceProvider}
			owned[entityID] = ownedLink{rankSceneLinkProvider(provider), active}
			entities[entityID] = true
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scene link sources: %w", err)
	}
	if len(owned) == 0 {
		return sources, nil
	}
	claims, err := database.sceneLinkClaims(ctx, tx, []string{sceneID})
	if err != nil {
		return nil, err
	}
	aliases, err := database.sceneLinkAliases(ctx, tx, entities)
	if err != nil {
		return nil, err
	}
	for entityID, link := range owned {
		var providers []rankedSceneLinkProvider
		if link.active {
			providers = append(providers, link.provider)
		}
		for providerID, claim := range claims[sceneID] {
			if providerID == link.provider.ProviderID {
				continue
			}
			if namesSceneLink(claim.fields[kind], aliases[entityID]) {
				providers = append(providers, claim.rankedSceneLinkProvider)
			}
		}
		noLongerReturned := len(providers) == 0
		if noLongerReturned {
			providers = append(providers, link.provider)
		}
		slices.SortFunc(providers, compareSceneLinkProviders)
		lead := providers[0]
		source := SceneLinkSource{Kind: SceneLinkSourceProvider, ProviderID: lead.ProviderID, ProviderKey: lead.ProviderKey,
			ProviderName: lead.ProviderName, NoLongerReturned: noLongerReturned,
			Providers: make([]SceneLinkProvider, 0, len(providers))}
		for _, provider := range providers {
			source.Providers = append(source.Providers, provider.SceneLinkProvider)
		}
		sources[entityID] = source
	}
	return sources, nil
}

// SceneLinkRemoved reports whether an operator removed entityID from the
// scene by hand, so no provider links it there again.
func (database *Database) SceneLinkRemoved(ctx context.Context, sceneID, entityID string) (bool, error) {
	var removed bool
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1
		FROM catalog_manual_relationship_rejections WHERE extension_id=? AND target_kind=? AND target_id=?
		AND entity_id=?)`), sceneLinkEveryProvider, sceneLinkTarget, sceneID, entityID).Scan(&removed); err != nil {
		return false, fmt.Errorf("check scene link removal: %w", err)
	}
	return removed, nil
}

func sceneLinkKind(kind CatalogEntityKind) bool {
	return kind == CatalogEntityPerformer || kind == CatalogEntityStudio || kind == CatalogEntityTag
}

func (database *Database) sceneLinkRemovedTx(ctx context.Context, tx *sql.Tx, sceneID, entityID string) (bool, error) {
	var removed bool
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1
		FROM catalog_manual_relationship_rejections WHERE extension_id=? AND target_kind=? AND target_id=?
		AND entity_id=?)`), sceneLinkEveryProvider, sceneLinkTarget, sceneID, entityID).Scan(&removed); err != nil {
		return false, fmt.Errorf("check scene link removal: %w", err)
	}
	return removed, nil
}

func (database *Database) sceneLinkedTx(ctx context.Context, tx *sql.Tx, sceneID, entityID string) (bool, error) {
	var linked bool
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM scene_entity_relationships
		WHERE scene_id=? AND entity_id=?)`), sceneID, entityID).Scan(&linked); err != nil {
		return false, fmt.Errorf("check scene link: %w", err)
	}
	return linked, nil
}

// forgetSceneLinkSourceTx removes a link's recorded source, provider or
// manual.
func (database *Database) forgetSceneLinkSourceTx(ctx context.Context, tx *sql.Tx, sceneID, entityID string) error {
	for _, table := range []string{"metadata_provider_relationship_ownership", "catalog_manual_relationship_authority"} {
		if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM `+table+` WHERE target_kind=? AND target_id=?
			AND entity_id=?`), sceneLinkTarget, sceneID, entityID); err != nil {
			return fmt.Errorf("forget scene link source: %w", err)
		}
	}
	return nil
}

// recordSceneLinkProviderTx makes provider the source of a link it just
// added.
func (database *Database) recordSceneLinkProviderTx(ctx context.Context, tx *sql.Tx, providerID, sceneID,
	entityID string, now time.Time) error {
	if err := database.forgetSceneLinkSourceTx(ctx, tx, sceneID, entityID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO metadata_provider_relationship_ownership
		(provider_id,target_kind,target_id,entity_id,active,created_at) VALUES (?,?,?,?,?,?)`), providerID,
		sceneLinkTarget, sceneID, entityID, true, formatTime(now)); err != nil {
		return fmt.Errorf("record scene link provider: %w", err)
	}
	return nil
}

// adoptSceneLinkTx records a provider as source when its identity matches an
// existing link without recorded authority. The caller holds the library lock.
func (database *Database) adoptSceneLinkTx(ctx context.Context, tx *sql.Tx, providerID, sceneID, entityID string,
	now time.Time) error {
	return database.insertInferredSceneLinksTx(ctx, tx, []inferredSceneLink{
		{providerID: providerID, sceneID: sceneID, entityID: entityID},
	}, now)
}

// sceneLinkUnattributedTx distinguishes a pre-existing link without authority
// from a new link and from one that already has a source.
func (database *Database) sceneLinkUnattributedTx(ctx context.Context, tx *sql.Tx, sceneID, entityID string) (bool, error) {
	var unattributed bool
	err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM scene_entity_relationships link
		WHERE link.scene_id=? AND link.entity_id=?
		AND NOT EXISTS (SELECT 1 FROM metadata_provider_relationship_ownership owner
			WHERE owner.target_kind='scene' AND owner.target_id=link.scene_id AND owner.entity_id=link.entity_id)
		AND NOT EXISTS (SELECT 1 FROM catalog_manual_relationship_authority manual
			WHERE manual.target_kind='scene' AND manual.target_id=link.scene_id AND manual.entity_id=link.entity_id))`),
		sceneID, entityID).Scan(&unattributed)
	if err != nil {
		return false, fmt.Errorf("check unattributed scene link: %w", err)
	}
	return unattributed, nil
}

// recordSceneLinkManualTx records a link an operator added by hand. It
// clears a removal of the same link.
func (database *Database) recordSceneLinkManualTx(ctx context.Context, tx *sql.Tx, sceneID, entityID string,
	now time.Time) error {
	if err := database.clearSceneLinkRemovalTx(ctx, tx, sceneID, entityID); err != nil {
		return err
	}
	if err := database.forgetSceneLinkSourceTx(ctx, tx, sceneID, entityID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO catalog_manual_relationship_authority
		(target_kind,target_id,entity_id,updated_at) VALUES (?,?,?,?)`), sceneLinkTarget, sceneID, entityID,
		formatTime(now)); err != nil {
		return fmt.Errorf("record manual scene link: %w", err)
	}
	return nil
}

// markSceneLinkManualTx restores recorded operator authority from a snapshot.
func (database *Database) markSceneLinkManualTx(ctx context.Context, tx *sql.Tx, sceneID, entityID string,
	now time.Time) error {
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO catalog_manual_relationship_authority
		(target_kind,target_id,entity_id,updated_at) VALUES (?,?,?,?)
		ON CONFLICT (target_kind,target_id,entity_id) DO NOTHING`), sceneLinkTarget, sceneID, entityID,
		formatTime(now)); err != nil {
		return fmt.Errorf("record manual scene link: %w", err)
	}
	return nil
}

// recordSceneLinkRemovalTx remembers that an operator removed a link by hand.
func (database *Database) recordSceneLinkRemovalTx(ctx context.Context, tx *sql.Tx, sceneID, entityID string,
	now time.Time) error {
	if err := database.forgetSceneLinkSourceTx(ctx, tx, sceneID, entityID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO catalog_manual_relationship_rejections
		(extension_id,target_kind,target_id,entity_id,created_at) VALUES (?,?,?,?,?)
		ON CONFLICT (extension_id,target_kind,target_id,entity_id) DO UPDATE SET created_at=excluded.created_at`),
		sceneLinkEveryProvider, sceneLinkTarget, sceneID, entityID, formatTime(now)); err != nil {
		return fmt.Errorf("record scene link removal: %w", err)
	}
	return nil
}

func (database *Database) clearSceneLinkRemovalTx(ctx context.Context, tx *sql.Tx, sceneID, entityID string) error {
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM catalog_manual_relationship_rejections
		WHERE extension_id=? AND target_kind=? AND target_id=? AND entity_id=?`), sceneLinkEveryProvider,
		sceneLinkTarget, sceneID, entityID); err != nil {
		return fmt.Errorf("clear scene link removal: %w", err)
	}
	return nil
}

// sceneLinksOwnedByTx reports whether provider added every one of entityIDs
// to the scene.
func (database *Database) sceneLinksOwnedByTx(ctx context.Context, tx *sql.Tx, providerID, sceneID string,
	entityIDs []string) (bool, error) {
	if len(entityIDs) == 0 {
		return false, nil
	}
	for _, entityID := range entityIDs {
		var owned bool
		if err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1
			FROM metadata_provider_relationship_ownership WHERE provider_id=? AND target_kind=? AND target_id=?
			AND entity_id=?)`), providerID, sceneLinkTarget, sceneID, entityID).Scan(&owned); err != nil {
			return false, fmt.Errorf("check scene link provider: %w", err)
		}
		if !owned {
			return false, nil
		}
	}
	return true, nil
}

// markSceneLinksReturnedTx records which of the links of one kind that
// provider added to the scene its latest apply returned. A link it no longer
// returns is kept and marked; one it returns again is unmarked.
func (database *Database) markSceneLinksReturnedTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider, sceneID string,
	kind CatalogEntityKind, returned []string) error {
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_provider_relationship_ownership SET active=?
		WHERE provider_id=? AND target_kind=? AND target_id=? AND active=?
		AND entity_id IN (SELECT id FROM catalog_entities WHERE kind=?)`), false, provider.ID, sceneLinkTarget, sceneID,
		true, kind); err != nil {
		return fmt.Errorf("mark scene links no longer returned: %w", err)
	}
	entitySQL := "?"
	if kind == CatalogEntityPerformer {
		// A provider still naming a folded performer returns the retained credit.
		entitySQL = `COALESCE((SELECT retained_entity_id FROM current_performer_scene_credit_suppressions
			WHERE library_id=? AND scene_id=? AND provider_id=? AND entity_id=? AND retained_entity_id<>entity_id
			ORDER BY origin_scene_id = scene_id DESC, origin_scene_id LIMIT 1), ?)`
	}
	for _, entityID := range returned {
		args := []any{true, provider.ID, sceneLinkTarget, sceneID}
		if kind == CatalogEntityPerformer {
			args = append(args, provider.LibraryID, sceneID, provider.ID, entityID)
		}
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_provider_relationship_ownership SET active=?
			WHERE provider_id=? AND target_kind=? AND target_id=? AND entity_id=`+entitySQL), append(args, entityID)...); err != nil {
			return fmt.Errorf("mark scene link returned: %w", err)
		}
	}
	return nil
}

// markSceneLinkNotReturnedTx marks one link provider added as no longer
// returned by it.
func (database *Database) markSceneLinkNotReturnedTx(ctx context.Context, tx *sql.Tx, providerID, sceneID,
	entityID string) error {
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_provider_relationship_ownership SET active=?
		WHERE provider_id=? AND target_kind=? AND target_id=? AND entity_id=?`), false, providerID, sceneLinkTarget,
		sceneID, entityID); err != nil {
		return fmt.Errorf("mark scene link no longer returned: %w", err)
	}
	return nil
}

func sceneLinkClaimKind(field string) CatalogEntityKind {
	switch field {
	case "studio":
		return CatalogEntityStudio
	case "performers":
		return CatalogEntityPerformer
	case "tags":
		return CatalogEntityTag
	default:
		return ""
	}
}

// replaceSceneLinksTx records an operator's replacement of one kind of a
// scene's links: a link they removed is remembered as removed, and one they
// added is manual and clears its removal. Links they kept keep their source.
func (database *Database) replaceSceneLinksTx(ctx context.Context, tx *sql.Tx, sceneID string, before,
	after []string, now time.Time) error {
	kept := make(map[string]bool, len(after))
	for _, id := range after {
		kept[id] = true
	}
	previous := make(map[string]bool, len(before))
	for _, id := range before {
		previous[id] = true
		if !kept[id] {
			if err := database.recordSceneLinkRemovalTx(ctx, tx, sceneID, id, now); err != nil {
				return err
			}
		}
	}
	for _, id := range after {
		if !previous[id] {
			if err := database.recordSceneLinkManualTx(ctx, tx, sceneID, id, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// replaceSceneStudioByHandTx applies a Match Review choice on the deciding
// scene. A studio already held keeps its source.
func (database *Database) replaceSceneStudioByHandTx(ctx context.Context, tx *sql.Tx, sceneID, target string,
	current []string, now time.Time) error {
	for _, displaced := range current {
		if displaced == target {
			continue
		}
		if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM scene_entity_relationships WHERE scene_id=?
			AND entity_id=?`), sceneID, displaced); err != nil {
			return fmt.Errorf("replace scene studio by hand: %w", err)
		}
		if err := database.recordSceneLinkRemovalTx(ctx, tx, sceneID, displaced, now); err != nil {
			return err
		}
	}
	return database.addSceneLinkByHandTx(ctx, tx, sceneID, target, 0, now)
}

func (database *Database) addSceneLinkByHandTx(ctx context.Context, tx *sql.Tx, sceneID, entityID string,
	position int, now time.Time) error {
	added, err := database.ensureSceneRelationshipTx(ctx, tx, sceneID, entityID, position)
	if err != nil {
		return err
	}
	if !added {
		return database.clearSceneLinkRemovalTx(ctx, tx, sceneID, entityID)
	}
	return database.recordSceneLinkManualTx(ctx, tx, sceneID, entityID, now)
}

// combineSceneLinkProvenanceTx prepares a scene combine (source into
// canonical) so the combined scene keeps one source per link and honours
// both scenes' manual removals: a link canonical's operator removed is not
// carried over from source, and a source link canonical already has keeps
// canonical's source. No removal is ever dropped: when the canonical scene
// links an entity the source scene's operator removed, the combined scene
// keeps both the link and the removal record, so neither is lost silently
// and no provider adds the entity again once it goes. The generic move then
// carries the rest, the source's removals included.
func (database *Database) combineSceneLinkProvenanceTx(ctx context.Context, tx *sql.Tx, source, canonical string) error {
	statements := []struct {
		query string
		args  []any
	}{
		{`DELETE FROM scene_entity_relationships WHERE scene_id=? AND entity_id IN (SELECT entity_id
			FROM catalog_manual_relationship_rejections WHERE extension_id=? AND target_kind=? AND target_id=?)`,
			[]any{source, sceneLinkEveryProvider, sceneLinkTarget, canonical}},
		{`DELETE FROM metadata_provider_relationship_ownership WHERE target_kind=? AND target_id=? AND entity_id NOT IN
			(SELECT entity_id FROM scene_entity_relationships WHERE scene_id=?)`, []any{sceneLinkTarget, source, source}},
		{`DELETE FROM catalog_manual_relationship_authority WHERE target_kind=? AND target_id=? AND entity_id NOT IN
			(SELECT entity_id FROM scene_entity_relationships WHERE scene_id=?)`, []any{sceneLinkTarget, source, source}},
		{`DELETE FROM metadata_provider_relationship_ownership WHERE target_kind=? AND target_id=? AND entity_id IN
			(SELECT entity_id FROM scene_entity_relationships WHERE scene_id=?)`, []any{sceneLinkTarget, source, canonical}},
		{`DELETE FROM catalog_manual_relationship_authority WHERE target_kind=? AND target_id=? AND entity_id IN
			(SELECT entity_id FROM scene_entity_relationships WHERE scene_id=?)`, []any{sceneLinkTarget, source, canonical}},
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, database.bind(statement.query), statement.args...); err != nil {
			return fmt.Errorf("combine scene link provenance: %w", err)
		}
	}
	return nil
}

// mergeSceneLinkProvenanceTx prepares an entity merge (source into
// destination) for scene links: a scene both are linked to keeps the
// destination's source; the destination's removal from a scene the source is
// linked to is dropped, because the merged entity stays linked there; and the
// source's removals move to the destination where it is not linked. Links
// are never dropped by a merge. The generic authority move then carries the
// source's remaining provider and manual rows.
func (database *Database) mergeSceneLinkProvenanceTx(ctx context.Context, tx *sql.Tx, destinationID, sourceID string) error {
	statements := []struct {
		query string
		args  []any
	}{
		{`DELETE FROM metadata_provider_relationship_ownership WHERE target_kind=? AND entity_id=? AND target_id IN
			(SELECT scene_id FROM scene_entity_relationships WHERE entity_id=?) AND NOT EXISTS (
				SELECT 1 FROM current_performer_scene_credit_suppressions fold WHERE fold.retained_entity_id = ?
				AND fold.scene_id = target_id AND fold.provider_id = metadata_provider_relationship_ownership.provider_id)`, []any{sceneLinkTarget, sourceID, destinationID, sourceID}},
		{`DELETE FROM catalog_manual_relationship_authority WHERE target_kind=? AND entity_id=? AND target_id IN
			(SELECT scene_id FROM scene_entity_relationships WHERE entity_id=?)`, []any{sceneLinkTarget, sourceID, destinationID}},
		{`DELETE FROM catalog_manual_relationship_rejections WHERE target_kind=? AND entity_id=? AND target_id IN
			(SELECT scene_id FROM scene_entity_relationships WHERE entity_id=?)`, []any{sceneLinkTarget, destinationID, sourceID}},
		{`INSERT INTO catalog_manual_relationship_rejections (extension_id,target_kind,target_id,entity_id,created_at)
			SELECT source.extension_id,source.target_kind,source.target_id,?,source.created_at
			FROM catalog_manual_relationship_rejections source WHERE source.target_kind=? AND source.entity_id=?
			AND NOT EXISTS (SELECT 1 FROM scene_entity_relationships link WHERE link.scene_id=source.target_id
				AND link.entity_id=?)
			AND NOT EXISTS (SELECT 1 FROM catalog_manual_relationship_rejections existing
				WHERE existing.extension_id=source.extension_id AND existing.target_kind=source.target_kind
				AND existing.target_id=source.target_id AND existing.entity_id=?)`,
			[]any{destinationID, sceneLinkTarget, sourceID, destinationID, destinationID}},
		{`DELETE FROM catalog_manual_relationship_rejections WHERE target_kind=? AND entity_id=?`,
			[]any{sceneLinkTarget, sourceID}},
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, database.bind(statement.query), statement.args...); err != nil {
			return fmt.Errorf("merge scene link provenance: %w", err)
		}
	}
	return nil
}

// repointProviderSceneLinksTx moves the scene links provider added to from
// over to to, after the provider stated that from's identity was merged into
// to's upstream. A scene already linked to to keeps that link, and its link to
// from goes. A scene an operator removed to from is left alone, and every
// scene the operator removed from from is recorded as removed for to as well,
// so the next apply does not bring the person back. A moved link keeps its
// "no longer returned" mark: only a scene apply carrying that kind clears it.
// Manual links and other providers' links stay on from until an operator
// merges the two entities. It returns how many links moved.
func (database *Database) repointProviderSceneLinksTx(ctx context.Context, tx *sql.Tx, providerID, from, to string,
	now time.Time) (int, error) {
	removals, err := database.sceneLinkRemovalScenesTx(ctx, tx, from)
	if err != nil {
		return 0, err
	}
	for _, sceneID := range removals {
		linkedTo, err := database.sceneLinkedTx(ctx, tx, sceneID, to)
		if err != nil {
			return 0, err
		}
		if linkedTo {
			continue
		}
		if err := database.recordSceneLinkRemovalTx(ctx, tx, sceneID, to, now); err != nil {
			return 0, err
		}
	}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT target_id, active FROM metadata_provider_relationship_ownership
		WHERE provider_id=? AND target_kind=? AND entity_id=? ORDER BY target_id`), providerID, sceneLinkTarget, from)
	if err != nil {
		return 0, fmt.Errorf("list provider scene links to re-point: %w", err)
	}
	type ownedLink struct {
		sceneID string
		active  bool
	}
	links := []ownedLink{}
	for rows.Next() {
		var link ownedLink
		if err := rows.Scan(&link.sceneID, &link.active); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("scan provider scene link to re-point: %w", err)
		}
		links = append(links, link)
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("close provider scene links to re-point: %w", err)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate provider scene links to re-point: %w", err)
	}
	moved := 0
	movedScenes := []string{}
	for _, link := range links {
		sceneID := link.sceneID
		linkedFrom, err := database.sceneLinkedTx(ctx, tx, sceneID, from)
		if err != nil {
			return moved, err
		}
		if !linkedFrom {
			continue
		}
		removed, err := database.sceneLinkRemovedTx(ctx, tx, sceneID, to)
		if err != nil {
			return moved, err
		}
		if removed {
			continue
		}
		linkedTo, err := database.sceneLinkedTx(ctx, tx, sceneID, to)
		if err != nil {
			return moved, err
		}
		if linkedTo {
			if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM scene_entity_relationships WHERE scene_id=?
				AND entity_id=?`), sceneID, from); err != nil {
				return moved, fmt.Errorf("drop re-pointed scene link: %w", err)
			}
			if err := database.forgetSceneLinkSourceTx(ctx, tx, sceneID, from); err != nil {
				return moved, err
			}
			moved++
			movedScenes = append(movedScenes, sceneID)
			continue
		}
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE scene_entity_relationships SET entity_id=?
			WHERE scene_id=? AND entity_id=?`), to, sceneID, from); err != nil {
			return moved, fmt.Errorf("re-point scene link: %w", err)
		}
		if err := database.forgetSceneLinkSourceTx(ctx, tx, sceneID, from); err != nil {
			return moved, err
		}
		if err := database.recordSceneLinkProviderTx(ctx, tx, providerID, sceneID, to, now); err != nil {
			return moved, err
		}
		if !link.active {
			if err := database.markSceneLinkNotReturnedTx(ctx, tx, providerID, sceneID, to); err != nil {
				return moved, err
			}
		}
		moved++
		movedScenes = append(movedScenes, sceneID)
	}
	// The moved scenes carry to instead of from: they are queued for the tag
	// rule when either is a tag, and re-evaluated after this
	// transaction commits.
	if err := database.queueVRReevaluationIfTagsTx(ctx, tx, movedScenes, from, to); err != nil {
		return moved, err
	}
	return moved, nil
}

// sceneLinkRemovalScenesTx lists the scenes an operator removed entityID from.
func (database *Database) sceneLinkRemovalScenesTx(ctx context.Context, tx *sql.Tx, entityID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT target_id FROM catalog_manual_relationship_rejections
		WHERE extension_id=? AND target_kind=? AND entity_id=? ORDER BY target_id`), sceneLinkEveryProvider,
		sceneLinkTarget, entityID)
	if err != nil {
		return nil, fmt.Errorf("list scene link removals: %w", err)
	}
	defer rows.Close()
	scenes := []string{}
	for rows.Next() {
		var sceneID string
		if err := rows.Scan(&sceneID); err != nil {
			return nil, fmt.Errorf("scan scene link removal: %w", err)
		}
		scenes = append(scenes, sceneID)
	}
	return scenes, rows.Err()
}

// sceneLinkProvenance is one scene link's recorded source, as an entity merge
// snapshot keeps it.
type sceneLinkProvenance struct {
	SceneID    string `json:"sceneId"`
	ProviderID string `json:"providerId,omitempty"`
	Active     bool   `json:"active,omitempty"`
	Manual     bool   `json:"manual,omitempty"`
	CreatedAt  string `json:"createdAt,omitempty"`
}

// entitySceneLinkProvenanceTx lists the recorded sources of entityID's scene
// links.
func (database *Database) entitySceneLinkProvenanceTx(ctx context.Context, tx *sql.Tx,
	entityID string) ([]sceneLinkProvenance, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT target_id, provider_id, active, 0, created_at
		FROM metadata_provider_relationship_ownership WHERE target_kind=? AND entity_id=?
		UNION ALL SELECT target_id, '', FALSE, 1, '' FROM catalog_manual_relationship_authority WHERE target_kind=? AND entity_id=?
		ORDER BY 1, 2`), sceneLinkTarget, entityID, sceneLinkTarget, entityID)
	if err != nil {
		return nil, fmt.Errorf("list entity scene link sources: %w", err)
	}
	defer rows.Close()
	sources := []sceneLinkProvenance{}
	for rows.Next() {
		var source sceneLinkProvenance
		var manual int
		if err := rows.Scan(&source.SceneID, &source.ProviderID, &source.Active, &manual, &source.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan entity scene link source: %w", err)
		}
		source.Manual = manual == 1
		sources = append(sources, source)
	}
	return sources, rows.Err()
}

// restoreSceneLinkProvenanceTx puts back the scene link provenance an entity
// merge moved, after an unmerge has restored the links: the source's links
// get their sources back (a link the merge moved leaves nothing behind on the
// destination), the source's removals return to it, and the destination's
// removals are what they were before the merge.
func (database *Database) restoreSceneLinkProvenanceTx(ctx context.Context, tx *sql.Tx, destinationID, sourceID string,
	snapshot catalogMergeSnapshot, now time.Time) error {
	for _, scene := range snapshot.Scenes {
		if !scene.Shared {
			if err := database.forgetSceneLinkSourceTx(ctx, tx, scene.ID, destinationID); err != nil {
				return err
			}
		}
		if err := database.forgetSceneLinkSourceTx(ctx, tx, scene.ID, sourceID); err != nil {
			return err
		}
	}
	for _, source := range snapshot.SceneLinkSources {
		if source.Manual {
			if err := database.markSceneLinkManualTx(ctx, tx, source.SceneID, sourceID, now); err != nil {
				return err
			}
			continue
		}
		createdAt := source.CreatedAt
		if createdAt == "" {
			createdAt = formatTime(now)
		}
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO metadata_provider_relationship_ownership
			(provider_id,target_kind,target_id,entity_id,active,created_at)
			SELECT id,CAST(? AS VARCHAR(16)),CAST(? AS VARCHAR(36)),CAST(? AS VARCHAR(36)),CAST(? AS BOOLEAN),
				CAST(? AS VARCHAR(35)) FROM metadata_providers WHERE id=?
			ON CONFLICT (provider_id,target_kind,target_id,entity_id) DO UPDATE SET active=excluded.active`),
			sceneLinkTarget, source.SceneID, sourceID, source.Active, createdAt, source.ProviderID); err != nil {
			return fmt.Errorf("restore scene link source: %w", err)
		}
	}
	kept := map[string]bool{}
	for _, sceneID := range snapshot.DestinationSceneRemovals {
		kept[sceneID] = true
	}
	// Removals are restored exactly as the snapshot holds them, without the
	// side effects of recording a new removal: a scene combine can leave an
	// entity both linked and removed on one scene, and that link's source and
	// the removal both come back.
	for _, sceneID := range snapshot.SceneRemovals {
		if !kept[sceneID] {
			if err := database.clearSceneLinkRemovalTx(ctx, tx, sceneID, destinationID); err != nil {
				return err
			}
		}
		if err := database.restoreSceneLinkRemovalTx(ctx, tx, sceneID, sourceID, now); err != nil {
			return err
		}
	}
	for _, sceneID := range snapshot.DestinationSceneRemovals {
		if err := database.restoreSceneLinkRemovalTx(ctx, tx, sceneID, destinationID, now); err != nil {
			return err
		}
	}
	return nil
}

// restoreSceneLinkRemovalTx puts back a removal record and nothing else.
func (database *Database) restoreSceneLinkRemovalTx(ctx context.Context, tx *sql.Tx, sceneID, entityID string,
	now time.Time) error {
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO catalog_manual_relationship_rejections
		(extension_id,target_kind,target_id,entity_id,created_at) VALUES (?,?,?,?,?)
		ON CONFLICT (extension_id,target_kind,target_id,entity_id) DO NOTHING`), sceneLinkEveryProvider,
		sceneLinkTarget, sceneID, entityID, formatTime(now)); err != nil {
		return fmt.Errorf("restore scene link removal: %w", err)
	}
	return nil
}

// SceneLinkSourceInferenceComplete reports whether the inference of existing
// links' sources has finished.
func (database *Database) SceneLinkSourceInferenceComplete(ctx context.Context) (bool, error) {
	var completed string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT completed_at FROM scene_link_source_inference
		WHERE id=?`), sceneLinkInferenceID).Scan(&completed)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read scene link source inference: %w", err)
	}
	return strings.TrimSpace(completed) != "", nil
}
