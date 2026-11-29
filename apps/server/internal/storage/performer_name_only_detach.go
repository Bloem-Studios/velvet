package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Velvet-Project/velvet-server/internal/namekey"
)

const (
	performerNameOnlyDetach       = "name_only_detach"
	performerNameOnlySplitReason  = "repair: provider IDs on disconnected scenes"
	performerAliasesAttachedEvent = "performer_aliases_attached"
)

type nameOnlyGroup struct {
	keys, scenes []string
	keep         bool
}

type nameOnlyConnections struct {
	providers map[string]string
	physical  map[string][]string
	byScene   map[string][]string
	byID      map[string][]string
	protected map[string]bool
}

func (evidence nameOnlyEvidence) connections(entity string, aliases []splitAlias, held splitHeldIDs) nameOnlyConnections {
	connections := nameOnlyConnections{
		providers: map[string]string{}, physical: map[string][]string{}, byScene: map[string][]string{},
		byID: map[string][]string{}, protected: map[string]bool{},
	}
	for _, alias := range aliases {
		key, _ := held.find(alias.namespace, alias.externalID)
		connections.physical[key] = append(connections.physical[key], alias.key())
		provider := PerformerIDProvider(alias.namespace)
		physicalID := catalogMergeAlias{Namespace: alias.namespace, ExternalID: alias.externalID}
		connections.protected[key] = connections.protected[key] || provider == strictIDProvider || evidence.moved[physicalID]
		if key != alias.key() {
			continue
		}
		connections.providers[key] = provider
		for _, scene := range evidence.scenesByID[alias.externalID] {
			if slices.ContainsFunc(evidence.casts[scene], func(cast performerCastObservation) bool {
				return cast.matchesNamespace(alias.namespace) && slices.Contains(cast.heldIDs(held), key)
			}) {
				connections.byScene[scene] = append(connections.byScene[scene], key)
				connections.byID[key] = append(connections.byID[key], scene)
				connections.protected[key] = connections.protected[key] || evidence.manualOrRejected[entity][scene]
			}
		}
	}
	return connections
}

// A provider join can only add edges. Screen out scene-connected records before
// loading their claims, redirects, and operator history. For unanchored records,
// defer the largest-group choice until redirects have been taken into account.
func (connections nameOnlyConnections) mayDetach(anchored bool) bool {
	groups := connections.groups(nil)
	if anchored {
		return slices.ContainsFunc(groups, func(group nameOnlyGroup) bool { return !group.keep })
	}
	shared := connections.sharedProviders(groups)
	return slices.ContainsFunc(groups, func(group nameOnlyGroup) bool {
		return !group.keep && slices.ContainsFunc(connections.groupProviders(group), func(provider string) bool {
			return shared[provider] > 1
		})
	})
}

// planNameOnlyDetachTx groups provider IDs by shared scenes and upstream joins.
// With StashDB, every component connected to a StashDB ID stays. Without StashDB,
// the largest component stays and only components sharing a provider can move.
func (database *Database) planNameOnlyDetachTx(ctx context.Context, tx *sql.Tx, entity CatalogEntity,
	aliases []splitAlias, held splitHeldIDs, connections nameOnlyConnections, evidence nameOnlyEvidence,
	studios nameOnlySceneStudios) (PerformerSplitPlan, []splitClaim, int, int, error) {
	plan := PerformerSplitPlan{EntityID: entity.ID, keepUnattributed: true}
	keepRecord, accepted, err := database.nameOnlyOperatorDecisionsTx(ctx, tx, entity)
	if err != nil || keepRecord {
		return plan, nil, 0, 0, err
	}
	claims, err := database.splitClaimsTx(ctx, tx, entity.ID, held)
	if err != nil {
		return plan, nil, 0, 0, err
	}
	joins, err := database.storedProviderRedirectsTx(ctx, tx, entity.LibraryID, entity.ID)
	if err != nil {
		return plan, nil, 0, 0, err
	}
	joins = append(joins, splitListingJoins(claims)...)
	ids := make([]heldProviderID, 0, len(aliases))
	for _, alias := range aliases {
		ids = append(ids, heldProviderID{namespace: alias.namespace, externalID: alias.externalID})
		key, _ := held.find(alias.namespace, alias.externalID)
		connections.protected[key] = connections.protected[key] || accepted[PerformerIDProvider(alias.namespace)+"\x00"+alias.externalID]
	}
	for _, claim := range claims {
		if claim.provider == "manual" && claim.field == "external_alias" && claim.belongs != "" {
			connections.protected[claim.belongs] = true
		}
	}
	neighbors := map[string][]string{}
	for _, providerGroups := range groupProviderIDs(ids, joins) {
		for _, group := range providerGroups {
			first, _ := held.find(group[0].namespace, group[0].externalID)
			for _, member := range group[1:] {
				key, _ := held.find(member.namespace, member.externalID)
				if key != first {
					neighbors[first] = append(neighbors[first], key)
					neighbors[key] = append(neighbors[key], first)
				}
			}
		}
	}
	groups := connections.groups(neighbors)
	if !nameOnlyAnchored(aliases) && len(groups) > 0 {
		shared := connections.sharedProviders(groups)
		largest := 0
		for i, group := range groups {
			if len(group.scenes) > len(groups[largest].scenes) ||
				(len(group.scenes) == len(groups[largest].scenes) && len(group.keys) > len(groups[largest].keys)) {
				largest = i
			}
			groups[i].keep = group.keep || !slices.ContainsFunc(connections.groupProviders(group), func(provider string) bool {
				return shared[provider] > 1
			})
		}
		groups[largest].keep = true
	}
	keeper := PerformerSplitGroup{Keeps: true, Name: entity.Name}
	keeperKeys := map[string]bool{}
	supportsKeeper := func(cast performerCastObservation) bool {
		return slices.ContainsFunc(cast.heldIDs(held), func(key string) bool { return keeperKeys[key] })
	}
	names := map[string]nameOnlyClaimName{}
	for _, claim := range claims {
		if claim.field != "name" || claim.belongs == "" || claim.createdAt < names[claim.belongs].at {
			continue
		}
		var name string
		if json.Unmarshal([]byte(claim.value), &name) == nil && strings.TrimSpace(name) != "" {
			names[claim.belongs] = nameOnlyClaimName{strings.TrimSpace(name), claim.createdAt}
		}
	}

	for _, alias := range aliases {
		key, _ := held.find(alias.namespace, alias.externalID)
		if key == alias.key() && names[key].name == "" {
			if name := evidence.castName(connections.byID[key], alias, held); name.name != "" {
				names[key] = name
			}
		}
	}

	plan.Groups = []PerformerSplitGroup{keeper}
	type groupKey struct{ name, network string }
	byStudio := map[groupKey]int{}
	skipped, grouped := 0, 0
	for _, group := range groups {
		var ids []string
		for _, key := range group.keys {
			ids = append(ids, connections.physical[key]...)
		}
		if !group.keep {
			var fullNames int
			group.keep, fullNames = nameOnlyGroupKept(group, entity.Name, names, connections.physical)
			skipped += fullNames
		}
		if group.keep {
			for _, key := range group.keys {
				keeperKeys[key] = true
			}
			keeper.IDs = append(keeper.IDs, ids...)
			keeper.Scenes = append(keeper.Scenes, group.scenes...)
			continue
		}

		person := PerformerSplitGroup{IDs: ids, Scenes: group.scenes, Name: entity.Name}
		newest := ""
		for _, key := range group.keys {
			if name, ok := names[key]; ok && name.at >= newest {
				person.Name, newest = name.name, name.at
			}
		}
		key := groupKey{namekey.Key(person.Name), studios.singleNetwork(group.scenes)}
		if key.network != "" && !slices.ContainsFunc(group.keys, func(id string) bool {
			return namekey.Key(nameOnlyName(names, id, entity.Name)) != key.name
		}) {
			if existing, ok := byStudio[key]; ok {
				previous := &plan.Groups[existing]
				previous.IDs = sortedUniqueStrings(append(previous.IDs, ids...))
				previous.Scenes = sortedUniqueStrings(append(previous.Scenes, group.scenes...))
				grouped++
				continue
			}
			byStudio[key] = len(plan.Groups)
		}
		slices.Sort(person.IDs)
		plan.Groups = append(plan.Groups, person)
	}
	if plan.Splits() {
		plan.casts = make(map[string][]performerCastObservation, len(connections.byScene))
		for scene := range connections.byScene {
			plan.casts[scene] = evidence.casts[scene]
		}
		for _, group := range plan.Groups[1:] {
			for _, scene := range group.Scenes {
				// A historical cast can name a keeper ID under another provider's namespace.
				if !slices.ContainsFunc(plan.casts[scene], supportsKeeper) {
					continue
				}
				ownership, err := database.sceneLinkOwnershipTx(ctx, tx, scene, entity.ID)
				if err != nil {
					return plan, nil, 0, 0, err
				}
				for _, owner := range ownership {
					if owner.active && slices.ContainsFunc(plan.casts[scene], func(cast performerCastObservation) bool {
						return cast.providerID == owner.provider && supportsKeeper(cast)
					}) {
						keeper.Scenes = append(keeper.Scenes, scene)
						break
					}
				}
			}
		}
	}
	keeper.IDs, keeper.Scenes = sortedUniqueStrings(keeper.IDs), sortedUniqueStrings(keeper.Scenes)
	plan.Groups[0] = keeper
	return plan, claims, skipped, grouped, nil
}

type nameOnlyClaimName struct{ name, at string }

// Cast entries can carry the provider ID's name before a profile was imported.
func (evidence nameOnlyEvidence) castName(scenes []string, alias splitAlias, held splitHeldIDs) nameOnlyClaimName {
	var latest nameOnlyClaimName
	for _, scene := range scenes {
		for _, cast := range evidence.casts[scene] {
			if !cast.matchesNamespace(alias.namespace) || cast.observedAt < latest.at {
				continue
			}
			for _, credit := range cast.credits {
				key, _ := held.find(credit.Namespace, credit.ID)
				if name := strings.TrimSpace(credit.Name); key == alias.key() && name != "" {
					latest = nameOnlyClaimName{name: name, at: cast.observedAt}
				}
			}
		}
	}
	return latest
}

func nameOnlyName(names map[string]nameOnlyClaimName, id, fallback string) string {
	if name, ok := names[id]; ok {
		return name.name
	}
	return fallback
}

// A stage name is one normalized whitespace-delimited token with a Unicode
// letter. Initials, hyphens, digits alongside letters, and non-Latin letters
// qualify. A connected component stays together if any ID fails this check.
func nameOnlyGroupKept(group nameOnlyGroup, fallback string, names map[string]nameOnlyClaimName,
	physical map[string][]string) (keep bool, fullNames int) {
	for _, id := range group.keys {
		name := nameOnlyName(names, id, fallback)
		key := namekey.Key(name)
		hasLetter := strings.ContainsFunc(name, unicode.IsLetter)
		multiple := strings.Contains(key, " ")
		keep = keep || key == "" || !hasLetter || multiple
		if hasLetter && multiple {
			fullNames += len(physical[id])
		}
	}
	return keep, fullNames
}

func nameOnlyAnchored(aliases []splitAlias) bool {
	return slices.ContainsFunc(aliases, func(alias splitAlias) bool { return IsStashDBNamespace(alias.namespace) })
}

func (connections nameOnlyConnections) groups(neighbors map[string][]string) []nameOnlyGroup {
	var groups []nameOnlyGroup
	visited := map[string]bool{}
	for _, start := range slices.Sorted(maps.Keys(connections.providers)) {
		if visited[start] {
			continue
		}
		var group nameOnlyGroup
		scenes := map[string]bool{}
		queue := []string{start}
		visited[start] = true
		for len(queue) > 0 {
			key := queue[0]
			queue = queue[1:]
			group.keys = append(group.keys, key)
			group.keep = group.keep || connections.protected[key]
			connected := slices.Clone(neighbors[key])
			for _, scene := range connections.byID[key] {
				if scenes[scene] {
					continue
				}
				scenes[scene] = true
				connected = append(connected, connections.byScene[scene]...)
			}
			for _, other := range connected {
				if !visited[other] {
					visited[other] = true
					queue = append(queue, other)
				}
			}
		}
		slices.Sort(group.keys)
		group.scenes = slices.Sorted(maps.Keys(scenes))
		group.keep = group.keep || len(group.scenes) == 0
		groups = append(groups, group)
	}
	return groups
}

func (connections nameOnlyConnections) sharedProviders(groups []nameOnlyGroup) map[string]int {
	shared := map[string]int{}
	for _, group := range groups {
		if len(group.scenes) > 0 {
			for _, provider := range connections.groupProviders(group) {
				shared[provider]++
			}
		}
	}
	return shared
}

func (connections nameOnlyConnections) groupProviders(group nameOnlyGroup) []string {
	var unique []string
	for _, key := range group.keys {
		if provider := connections.providers[key]; !slices.Contains(unique, provider) {
			unique = append(unique, provider)
		}
	}
	return unique
}

func (database *Database) nameOnlyOperatorDecisionsTx(ctx context.Context, tx *sql.Tx, entity CatalogEntity) (bool, map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`WITH RECURSIVE ancestry(id) AS (
		SELECT CAST(? AS varchar(36)) UNION SELECT m.source_id FROM catalog_entity_merge_events m
		JOIN ancestry ON m.destination_id = ancestry.id WHERE m.reversed_at = '')
		SELECT '', '' FROM catalog_entity_merge_events m JOIN ancestry a ON m.destination_id = a.id
		WHERE m.reversed_at = '' AND (m.reason NOT LIKE 'automatic:%' OR m.evidence_json = '')
		AND NOT (m.reason = 'unsplit' AND COALESCE(velvet_try_jsonb(m.evidence_json) ->> 'rule', '') = 'unsplit')
		UNION ALL SELECT '', '' FROM catalog_entity_split_events s
		JOIN ancestry a ON s.entity_id = a.id WHERE s.reversed_at <> '' AND s.reason = ?
		UNION ALL SELECT alias ->> 'namespace', alias ->> 'externalId' FROM catalog_entity_split_events s
		JOIN ancestry a ON s.entity_id = a.id
		CROSS JOIN LATERAL jsonb_array_elements(CASE
			WHEN jsonb_typeof(velvet_try_jsonb(s.snapshot_json) -> 'aliases') = 'array'
			THEN velvet_try_jsonb(s.snapshot_json) -> 'aliases' ELSE '[]'::jsonb END) alias
		WHERE s.reversed_at <> '' AND s.reason <> ?
		AND COALESCE(alias ->> 'namespace', '') <> '' AND COALESCE(alias ->> 'externalId', '') <> ''
		UNION ALL SELECT p.provider_key, m.external_id FROM metadata_provider_match_candidates m
		JOIN ancestry a ON m.entity_id = a.id JOIN metadata_providers p ON p.id = m.provider_id
		WHERE m.match_kind = 'identity' AND m.review_status = 'matched' AND m.reviewed_by NOT IN ('', 'system')
		UNION ALL SELECT alias ->> 'namespace', alias ->> 'externalId' FROM metadata_provider_events e
		JOIN ancestry a ON e.entity_id = a.id CROSS JOIN LATERAL jsonb_array_elements(e.detail_json::jsonb) alias
		WHERE e.provider_id = '' AND e.action = ?`),
		entity.ID, performerNameOnlySplitReason, performerNameOnlySplitReason, performerAliasesAttachedEvent)
	if err != nil {
		return false, nil, fmt.Errorf("read operator performer decisions: %w", err)
	}
	defer rows.Close()
	accepted := map[string]bool{}
	for rows.Next() {
		var provider, id string
		if err := rows.Scan(&provider, &id); err != nil {
			return false, nil, err
		}
		if provider == "" {
			return true, nil, nil
		}
		accepted[PerformerIDProvider(provider)+"\x00"+id] = true
	}
	return false, accepted, rows.Err()
}

// UndoPerformerIdentityRepairEvent reverses a repair correction or a split from the library.
func (database *Database) UndoPerformerIdentityRepairEvent(ctx context.Context, library, event string) error {
	var split string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT id FROM catalog_entity_split_events WHERE library_id = ? AND id = ?`),
		library, event).Scan(&split)
	switch {
	case err == nil:
		return database.UnsplitPerformer(ctx, split)
	case errors.Is(err, sql.ErrNoRows):
		return database.UndoPerformerIdentityCorrection(ctx, library, event)
	default:
		return fmt.Errorf("find performer split to undo: %w", err)
	}
}

func (database *Database) previewNameOnlyDetachesTx(ctx context.Context, tx *sql.Tx, preview *PerformerIdentityRepairPreview, now time.Time) error {
	aliases, err := database.nameOnlyAliasesTx(ctx, tx, preview.LibraryID, "")
	if err != nil {
		return err
	}
	preview.Totals.NameOnlyExamined = len(aliases)
	if len(aliases) == 0 {
		return nil
	}
	evidence, err := database.nameOnlyEvidenceTx(ctx, tx, preview.LibraryID, "", aliases)
	if err != nil {
		return err
	}
	var studios nameOnlySceneStudios
	detached, events := map[string]*PerformerRepairSplit{}, map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(aliases)) {
		held := newSplitHeldIDs(aliases[id])
		connections := evidence.connections(id, aliases[id], held)
		if !connections.mayDetach(nameOnlyAnchored(aliases[id])) {
			continue
		}
		if studios == nil {
			studios, err = database.nameOnlySceneStudiosTx(ctx, tx, preview.LibraryID, nil)
			if err != nil {
				return err
			}
		}
		entity, err := database.getCatalogEntityTx(ctx, tx, id)
		if err != nil {
			return err
		}
		plan, claims, skipped, grouped, err := database.planNameOnlyDetachTx(ctx, tx, entity, aliases[id], held, connections, evidence, studios)
		if err != nil {
			return err
		}
		preview.Totals.NameOnlyFullNameIDsSkipped += skipped
		if !plan.Splits() {
			continue
		}
		split, err := database.applyPerformerSplitPlanTx(ctx, tx, entity, plan, claims, "", performerNameOnlySplitReason, performerNameOnlyDetach, now, nil)
		if err != nil {
			return err
		}
		preview.Totals.NameOnlyStudioMergesAvoided += grouped
		details := &PerformerRepairSplit{Plan: plan, NewEntities: split.NewEntities, Credits: split.credits}
		details.NameOnlyRecords = studios.records(details)
		for index, id := range split.NewEntities {
			detached[id], events[id] = details, split.EventIDs[index]
		}
		preview.Actions = append(preview.Actions, PerformerRepairAction{Kind: performerNameOnlyDetach, Split: details})
	}
	if len(detached) == 0 {
		return nil
	}
	reviews, err := database.nameOnlyReviewsTx(ctx, tx, preview, studios)
	if err != nil {
		return err
	}
	if err := database.proposeNameOnlyReviewsTx(ctx, tx, reviews, events, now); err != nil {
		return err
	}
	for _, review := range reviews {
		details := detached[review.NewEntityID]
		details.NameOnlyReviews = append(details.NameOnlyReviews, review)
	}
	preview.Totals.NameOnlyReviewSuggestions = len(reviews)
	return nil
}
