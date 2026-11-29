package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
)

type performerRepairOverlap struct {
	scene      string
	historical bool
	ids        []string
}

func (database *Database) performerRepairScopeTx(ctx context.Context, tx *sql.Tx, libraryID string,
	totals *PerformerRepairTotals) (map[string]bool, []performerRepairOverlap, error) {
	scope := map[string]bool{}
	splits, err := tx.QueryContext(ctx, database.bind(`SELECT entity_id, new_entity_id, reversed_at
		FROM catalog_entity_split_events WHERE library_id = ?`), libraryID)
	if err != nil {
		return nil, nil, err
	}
	participants := map[string]bool{}
	families := map[string][]string{}
	for splits.Next() {
		var source, created, reversed string
		if err := splits.Scan(&source, &created, &reversed); err != nil {
			_ = splits.Close()
			return nil, nil, err
		}
		totals.PastSplits++
		if reversed == "" {
			participants[source], participants[created] = true, true
			families[source] = append(families[source], created)
		}
	}
	if err := splits.Close(); err != nil {
		return nil, nil, err
	}
	resolvedPeople := map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(participants)) {
		resolved, err := database.resolveMergedCatalogEntityTx(ctx, tx, libraryID, id)
		if errors.Is(err, ErrCatalogEntityNotFound) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		scope[resolved] = true
		resolvedPeople[id] = resolved
	}
	multiple, err := tx.QueryContext(ctx, database.bind(`SELECT entity_id FROM catalog_entity_aliases
		WHERE library_id = ? AND (namespace = 'stashdb' OR namespace LIKE 'stash-box:stashdb.org:%')
		GROUP BY entity_id HAVING COUNT(DISTINCT external_id) > 1`), libraryID)
	if err != nil {
		return nil, nil, err
	}
	for multiple.Next() {
		var id string
		if err := multiple.Scan(&id); err != nil {
			_ = multiple.Close()
			return nil, nil, err
		}
		scope[id] = true
	}
	if err := multiple.Close(); err != nil {
		return nil, nil, err
	}

	overlaps, err := database.performerCurrentOverlapsTx(ctx, tx, libraryID)
	if err != nil {
		return nil, nil, err
	}
	doubleCreditScenes := map[string]bool{}
	for _, overlap := range overlaps {
		doubleCreditScenes[overlap.scene] = true
		for _, id := range overlap.ids {
			scope[id] = true
		}
	}
	matches, err := database.performerSceneMatchesTx(ctx, tx, libraryID, "")
	if err != nil {
		return nil, nil, err
	}
	for _, match := range matches {
		from, to := match.source.entity.ID, match.destination.entity.ID
		if scope[from] && scope[to] && doubleCreditScenes[match.scene] {
			continue
		}
		linked, err := database.sceneRuleDoubleCreditTx(ctx, tx, match.scene, match.source.entity.ID, match.destination.entity.ID)
		if err != nil {
			return nil, nil, err
		}
		if linked {
			scope[from], scope[to], doubleCreditScenes[match.scene] = true, true, true
		}
	}
	totals.DoubleCreditScenes = len(doubleCreditScenes)
	historical, err := database.performerHistoricalOverlapsTx(ctx, tx, families, resolvedPeople)
	if err != nil {
		return nil, nil, err
	}
	type overlapKey struct{ scene, first, second string }
	existing := map[overlapKey]bool{}
	for _, overlap := range overlaps {
		if len(overlap.ids) == 2 {
			existing[overlapKey{overlap.scene, overlap.ids[0], overlap.ids[1]}] = true
		}
	}
	for _, overlap := range historical {
		if !existing[overlapKey{overlap.scene, overlap.ids[0], overlap.ids[1]}] {
			overlaps = append(overlaps, overlap)
		}
	}
	return scope, overlaps, nil
}

func (database *Database) performerCurrentOverlapsTx(ctx context.Context, tx *sql.Tx, libraryID string) ([]performerRepairOverlap, error) {
	// Only same-name performers can seed an overlap. Aggregate their scene links once, using
	// the entity/scenes index when most performers have distinct match keys.
	rows, err := tx.QueryContext(ctx, database.bind(`WITH duplicate_names AS (
		SELECT match_key FROM catalog_entities WHERE library_id = ? AND kind = 'performer' AND match_key <> ''
		GROUP BY match_key HAVING COUNT(*) > 1
	)
	SELECT link.scene_id, json_agg(entity.id ORDER BY entity.id)
	FROM duplicate_names names JOIN catalog_entities entity ON entity.match_key = names.match_key
	JOIN scene_entity_relationships link ON link.entity_id = entity.id
	WHERE entity.library_id = ? AND entity.kind = 'performer'
	GROUP BY link.scene_id, entity.match_key HAVING COUNT(*) > 1 ORDER BY link.scene_id, entity.match_key`),
		libraryID, libraryID)
	if err != nil {
		return nil, fmt.Errorf("find double credits: %w", err)
	}
	defer rows.Close()
	var overlaps []performerRepairOverlap
	for rows.Next() {
		var scene, members string
		if err := rows.Scan(&scene, &members); err != nil {
			return nil, err
		}
		var ids []string
		if json.Unmarshal([]byte(members), &ids) != nil || len(ids) < 2 {
			return nil, fmt.Errorf("invalid performer overlap on scene %s", scene)
		}
		overlaps = append(overlaps, performerRepairOverlap{scene: scene, ids: ids})
	}
	return overlaps, rows.Err()
}

func (database *Database) sceneRuleDoubleCreditTx(ctx context.Context, tx *sql.Tx, scene, first, second string) (bool, error) {
	var linked int
	err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM scene_entity_relationships
		WHERE scene_id = ? AND entity_id IN (?, ?)`), scene, first, second).Scan(&linked)
	return linked == 2, err
}

func (database *Database) performerHistoricalOverlapsTx(ctx context.Context, tx *sql.Tx,
	families map[string][]string, resolved map[string]string) ([]performerRepairOverlap, error) {
	type pair struct {
		FirstID  string `json:"first_id"`
		SecondID string `json:"second_id"`
	}
	pairs := map[pair]bool{}
	for oldKeeper, children := range families {
		members := append([]string{oldKeeper}, children...)
		for i, member := range members {
			first := resolved[member]
			for _, other := range members[i+1:] {
				second := resolved[other]
				if first != "" && second != "" && first != second {
					pairs[pair{min(first, second), max(first, second)}] = true
				}
			}
		}
	}
	if len(pairs) == 0 {
		return nil, nil
	}
	// A historical split can leave a credit solely on the wrong person. Probe the
	// formerly shared cast through that person's active StashDB ownership, even
	// where the other person currently has no local link.
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT owned.scene_id, family.first_id, family.second_id
		FROM jsonb_to_recordset(CAST(? AS jsonb)) family(first_id text, second_id text)
		CROSS JOIN LATERAL (
			SELECT DISTINCT link.scene_id FROM scene_entity_relationships link
			JOIN metadata_provider_relationship_ownership owner ON owner.target_kind = 'scene'
				AND owner.target_id = link.scene_id AND owner.entity_id = link.entity_id AND owner.active
			JOIN metadata_providers p ON p.id = owner.provider_id
			WHERE link.entity_id IN (family.first_id, family.second_id)
			AND (p.provider_key = 'stashdb' OR p.provider_key LIKE 'stash-box:stashdb.org:%')
		) owned
		ORDER BY owned.scene_id, family.first_id, family.second_id`), string(mustMetadataJSON(slices.Collect(maps.Keys(pairs)))))
	if err != nil {
		return nil, fmt.Errorf("find past splits' shared scene credits: %w", err)
	}
	defer rows.Close()
	var overlaps []performerRepairOverlap
	for rows.Next() {
		var scene, first, second string
		if err := rows.Scan(&scene, &first, &second); err != nil {
			return nil, err
		}
		overlaps = append(overlaps, performerRepairOverlap{scene: scene, historical: true, ids: []string{first, second}})
	}
	return overlaps, rows.Err()
}

func (database *Database) planStalePerformerCreditsTx(ctx context.Context, tx *sql.Tx,
	overlap performerRepairOverlap) ([]PerformerIdentityCorrection, error) {
	var linked int
	args := []any{overlap.scene}
	for _, id := range overlap.ids {
		args = append(args, id)
	}
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM scene_entity_relationships
		WHERE scene_id = ? AND entity_id IN (`+placeholderList(len(overlap.ids))+`)`), args...).Scan(&linked); err != nil {
		return nil, err
	}
	if linked == 0 || !overlap.historical && linked < 2 {
		return nil, nil
	}
	casts, err := database.readPerformerCastTx(ctx, tx, database.claimResolutionNow(),
		`SELECT id AS scene_id FROM scenes WHERE id = ?`, overlap.scene)
	if err != nil {
		return nil, err
	}
	type participant struct {
		profile performerProfile
		held    splitHeldIDs
	}
	var people []participant
	for _, id := range overlap.ids {
		if !overlap.historical && linked != len(overlap.ids) {
			present, err := database.sceneLinkedTx(ctx, tx, overlap.scene, id)
			if err != nil {
				return nil, err
			}
			if !present {
				continue
			}
		}
		profile, err := database.performerProfileTx(ctx, tx, id)
		if errors.Is(err, ErrCatalogEntityNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if profile.holdsStashDBID() {
			people = append(people, participant{profile: profile, held: newSplitHeldIDs(profile.splitAliases())})
		}
	}
	var supported, unsupported []participant
	for _, person := range people {
		if slices.ContainsFunc(casts[overlap.scene], func(cast performerCastObservation) bool {
			return IsStashDBNamespace(cast.providerKey) && len(cast.heldIDs(person.held)) > 0
		}) {
			supported = append(supported, person)
		} else {
			unsupported = append(unsupported, person)
		}
	}
	if len(supported) != 1 {
		return nil, nil
	}
	destination := supported[0]
	var corrections []PerformerIdentityCorrection
	for _, source := range unsupported {
		from, to := source.profile.entity.ID, destination.profile.entity.ID
		if !overlap.historical && !nameKeysIntersect(source.profile.keys, destination.profile.keys) {
			continue
		}
		rejected, err := database.performerCreditRejectedTx(ctx, tx, overlap.scene, from, to)
		if err != nil {
			return nil, err
		}
		if rejected {
			continue
		}
		var reversed bool
		if err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM performer_identity_corrections
			WHERE library_id = ? AND source_id = ? AND destination_id = ? AND reversed_at <> ''
			AND (evidence_json::jsonb -> 'agreeing') @> CAST(? AS jsonb))`), source.profile.entity.LibraryID, from, to,
			string(mustMetadataJSON([]map[string]string{{"sceneId": overlap.scene}}))).Scan(&reversed); err != nil {
			return nil, err
		}
		if reversed {
			continue
		}
		before, err := database.performerCreditTx(ctx, tx, overlap.scene, from)
		if err != nil {
			return nil, err
		}
		if before.Position == nil {
			continue
		}
		// A stale provider ownership row is required. An unexplained or manually linked
		// same-name credit may represent a genuine second performer.
		evidence := performerRehomeScene{SceneID: overlap.scene}
		for _, cast := range casts[overlap.scene] {
			if cast.valid && IsStashDBNamespace(cast.providerKey) && len(cast.heldIDs(destination.held)) > 0 &&
				slices.ContainsFunc(before.Owners, func(owner performerCreditOwner) bool {
					return owner.Active && owner.ProviderID == cast.providerID
				}) {
				evidence.ClaimIDs = append(evidence.ClaimIDs, cast.claimID)
			}
		}
		if len(evidence.ClaimIDs) == 0 {
			continue
		}
		changes, _, err := database.planPerformerCreditTransferTx(ctx, tx, from, to, overlap.scene, casts[overlap.scene],
			source.held, destination.held, "")
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(changes, func(change performerCreditChange) bool {
			return change.EntityID == from
		}) {
			corrections = append(corrections, PerformerIdentityCorrection{SourceID: from, SourceName: source.profile.entity.Name,
				DestinationID: to, DestinationName: destination.profile.entity.Name, Credits: changes, Agreeing: []performerRehomeScene{evidence}})
		}
	}
	return corrections, nil
}

var performerRepairInputParts = []struct{ name, query string }{
	{"entities", `SELECT to_jsonb(entity)::text FROM catalog_entities entity WHERE entity.library_id = ?`},
	{"provider IDs", `SELECT to_jsonb(alias)::text FROM catalog_entity_aliases alias WHERE alias.library_id = ?`},
	{"claims", `SELECT to_jsonb(claim)::text FROM relational_metadata_claims claim JOIN catalog_entities entity ON entity.id = claim.entity_id
		WHERE entity.library_id = ? AND entity.kind = 'performer'`},
	{"overrides", `SELECT to_jsonb(o)::text FROM metadata_overrides o JOIN catalog_entities entity ON entity.id = o.entity_id
		WHERE entity.library_id = ? AND entity.kind = 'performer'`},
	{"scene links", `SELECT concat_ws('|', link.scene_id, link.entity_id, link.position) FROM scene_entity_relationships link
		JOIN catalog_entities entity ON entity.id = link.entity_id WHERE entity.library_id = ?`},
	// For a corrected cast, refreshing the same observation changes only its timestamp.
	// Keep the chosen row and expiry in the fingerprint, along with the raw cast evidence.
	{"scene casts", `SELECT CASE WHEN suppressed.scene_id IS NOT NULL
		THEN (to_jsonb(c) - 'observed_at' || jsonb_build_object('latest', (` + latestSceneProviderObservationSQL + `)))::text
		ELSE to_jsonb(c)::text END FROM scene_provider_metadata_claims c JOIN scenes s ON s.id = c.scene_id
		LEFT JOIN (SELECT DISTINCT library_id, scene_id, provider_id FROM current_performer_scene_credit_suppressions) suppressed
		ON suppressed.library_id = s.library_id AND suppressed.scene_id = c.scene_id AND suppressed.provider_id = c.provider_id
		WHERE s.library_id = ? AND c.field_name = 'performers'`},
	{"scene credit suppressions", `SELECT to_jsonb(s)::text FROM current_performer_scene_credit_suppressions s WHERE s.library_id = ?`},
	{"provider ownership", `SELECT to_jsonb(o)::text FROM metadata_provider_relationship_ownership o
		JOIN catalog_entities entity ON entity.id = o.entity_id WHERE entity.library_id = ? AND entity.kind = 'performer'`},
	{"manual credits", `SELECT to_jsonb(a)::text FROM catalog_manual_relationship_authority a
		JOIN catalog_entities entity ON entity.id = a.entity_id WHERE entity.library_id = ? AND entity.kind = 'performer'`},
	{"manual removals", `SELECT to_jsonb(r)::text FROM catalog_manual_relationship_rejections r
		JOIN catalog_entities entity ON entity.id = r.entity_id WHERE entity.library_id = ? AND entity.kind = 'performer'`},
	{"providers", `SELECT to_jsonb(p)::text FROM metadata_providers p WHERE p.library_id = ?`},
	{"merges", `SELECT to_jsonb(m)::text FROM catalog_entity_merge_events m WHERE m.library_id = ? AND m.kind = 'performer'`},
	{"splits", `SELECT to_jsonb(s)::text FROM catalog_entity_split_events s WHERE s.library_id = ?`},
	{"decisions", `SELECT to_jsonb(m)::text FROM metadata_provider_match_candidates m WHERE m.library_id = ? AND m.entity_kind = 'performer'`},
	{"manual provider IDs", `SELECT to_jsonb(e)::text FROM metadata_provider_events e
		WHERE e.library_id = ? AND e.provider_id = '' AND e.action = '` + performerAliasesAttachedEvent + `'`},
	{"corrections", `SELECT to_jsonb(c)::text FROM performer_identity_corrections c WHERE c.library_id = ?`},
}

func (database *Database) performerRepairInputsTx(ctx context.Context, tx *sql.Tx, libraryID string) (string, error) {
	inputs, err := database.performerIdentityInputDigest(ctx, tx, libraryID, performerRepairInputParts)
	if err != nil {
		return "", err
	}
	// A reviewed cast can expire before apply even when its stored row stays the same.
	unexpired, expiryArgs := unexpiredClaimSQL(sceneProviderClaimExpiry, "p", "c", database.claimResolutionNow())
	expired, err := database.performerIdentityInputPartDigest(ctx, tx, "expired latest scene casts", `SELECT c.id
		FROM scene_provider_metadata_claims c JOIN scenes s ON s.id = c.scene_id
		JOIN metadata_providers p ON p.id = c.provider_id
		WHERE s.library_id = ? AND c.field_name = 'performers' AND NOT (`+unexpired+`)
		AND `+latestSceneProviderObservationSQL, append([]any{libraryID}, expiryArgs...)...)
	if err != nil {
		return "", err
	}
	return inputs + ";" + expired, nil
}
