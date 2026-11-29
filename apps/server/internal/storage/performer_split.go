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

	"github.com/Velvet-Project/velvet-server/internal/namekey"
)

// Splitting a performer that holds several people. Older builds let a scene apply give
// a performer a second StashDB ID by a name match, so one record could collect several people (one
// "Corinne" held three StashDB and three ThePornDB IDs, of people with different disambiguations
// and countries). StashDB is curated (2026-11-19): two of its IDs are two people unless
// StashDB's own word joins them. ThePornDB and the others have duplicates of their own.
//
// A record holding two StashDB people is split. pairSplitPeople pairs its other providers' IDs with
// the StashDB person the evidence names best (scenes, studios, country, disambiguation); an ID the
// evidence names nobody for stays with the record, and equal best matches leave the record whole
// and reported, for a person to decide. The person with the record's oldest StashDB ID keeps the
// record, with every user edit (overrides, artwork, links added by hand); each other person becomes
// a new performer, named by its newest name claim, with its IDs, the claims of those IDs, and the
// provider-added scene links whose scene's provider claims name only its IDs (a scene that names
// two of the people links to both). Each split is recorded with what it moved
// (catalog_entity_split_events) and is undone by merging the new performer back.

// PerformerSplitReason is the reason a split records.
const PerformerSplitReason = "automatic: one provider's IDs of different people"

// PerformerSplitGroup is one person a split finds.
type PerformerSplitGroup struct {
	// IDs are "namespace:externalId".
	IDs    []string
	Name   string
	Scenes []string
	// Keeps is true for the group that keeps the record.
	Keeps bool
}

// PerformerSplitPlan is what splitting a performer would do.
type PerformerSplitPlan struct {
	EntityID string
	Groups   []PerformerSplitGroup
	// Ambiguous is a record whose IDs could not be told apart; it is left whole.
	Ambiguous bool
	// Unmatched counts the other providers' IDs the evidence named no StashDB person for: they stay
	// with the record.
	Unmatched        int
	StaleIDs         []performerStaleID `json:"staleIds,omitempty"`
	casts            map[string][]performerCastObservation
	keepUnattributed bool
}

// Splits reports whether the plan splits the record.
func (plan PerformerSplitPlan) Splits() bool { return !plan.Ambiguous && len(plan.Groups) > 1 }

// PerformerSplit is one split performed: the record kept and the performers created.
type PerformerSplit struct {
	EntityID      string
	NewEntities   []string
	EventIDs      []string
	CorrectionIDs []string
	credits       []performerCreditChange
}

type splitAlias struct {
	namespace, externalID, createdAt, retiredInto string
}

func (alias splitAlias) key() string { return alias.namespace + ":" + alias.externalID }

// splitHeldIDs finds the alias key a record holds a provider ID under, whichever spelling of the
// provider's namespace names it: StashDB's claims and scene credits say "stashdb", and a record
// imported from Stash holds the same ID as stash-box:stashdb.org:performer (such a
// record's claims and scenes were nobody's, so its split followed the wrong person). Keyed as
// groupProviderIDs keys, so the split, the pairing and the StashDB guard agree on what one ID is.
type splitHeldIDs map[string]string

func newSplitHeldIDs(aliases []splitAlias) splitHeldIDs {
	held := splitHeldIDs{}
	for _, alias := range aliases {
		key := PerformerIDProvider(alias.namespace) + "\x00" + strings.TrimSpace(alias.externalID)
		if _, seen := held[key]; !seen {
			held[key] = alias.key()
		}
	}
	return held
}

// find is the alias key of namespace's id, if the record holds it.
func (held splitHeldIDs) find(namespace, id string) (string, bool) {
	if strings.TrimSpace(id) == "" {
		return "", false
	}
	key, found := held[PerformerIDProvider(strings.TrimSpace(namespace))+"\x00"+strings.TrimSpace(id)]
	return key, found
}

type splitClaim struct {
	id, field, value, provider, evidence, createdAt string
	// belongs is the alias key the claim is about, or "".
	belongs string
}

// PlanPerformerSplit reports how a performer would be split, without changing anything.
func (database *Database) PlanPerformerSplit(ctx context.Context, entityID string) (PerformerSplitPlan, error) {
	tx, err := database.sql.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return PerformerSplitPlan{}, fmt.Errorf("begin performer split plan: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	plan, _, _, err := database.planPerformerSplitTx(ctx, tx, entityID, false)
	if err != nil {
		return PerformerSplitPlan{}, err
	}
	return plan, tx.Commit()
}

// planPerformerSplitTx computes the plan, and returns the record's claims and each group's member
// keys for the split itself.
func (database *Database) planPerformerSplitTx(ctx context.Context, tx *sql.Tx, entityID string, tiesToKeeper bool) (PerformerSplitPlan,
	[]splitClaim, [][]string, error) {
	plan := PerformerSplitPlan{EntityID: entityID}
	entity, err := database.getCatalogEntityTx(ctx, tx, entityID)
	if errors.Is(err, ErrCatalogEntityNotFound) {
		return plan, nil, nil, nil
	}
	if err != nil || entity.Kind != CatalogEntityPerformer {
		return plan, nil, nil, err
	}
	// An operator who undid a split of this record keeps it whole: it is not split again.
	var unsplit int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM catalog_entity_split_events
		WHERE entity_id = ? AND reversed_at <> ''`), entityID).Scan(&unsplit); err != nil {
		return plan, nil, nil, fmt.Errorf("read reversed performer splits: %w", err)
	}
	if unsplit > 0 {
		return plan, nil, nil, nil
	}
	facts := splitFacts{countries: map[string]string{}, disambiguations: map[string][]string{}, studios: map[string][]string{}, nameKeys: map[string]map[string]bool{}}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT namespace, external_id, created_at, retired_into FROM catalog_entity_aliases
		WHERE entity_id = ? ORDER BY created_at COLLATE "C", namespace COLLATE "C", external_id COLLATE "C"`), entityID)
	if err != nil {
		return plan, nil, nil, fmt.Errorf("read performer IDs: %w", err)
	}
	for rows.Next() {
		var alias splitAlias
		if err := rows.Scan(&alias.namespace, &alias.externalID, &alias.createdAt, &alias.retiredInto); err != nil {
			_ = rows.Close()
			return plan, nil, nil, err
		}
		facts.aliases = append(facts.aliases, alias)
	}
	if err := rows.Close(); err != nil {
		return plan, nil, nil, err
	}
	people := map[string]map[string]bool{}
	for _, alias := range facts.aliases {
		provider := PerformerIDProvider(alias.namespace)
		if people[provider] == nil {
			people[provider] = map[string]bool{}
		}
		people[provider][alias.externalID] = true
	}
	// Only two StashDB IDs can make the record several people.
	if len(people[strictIDProvider]) < 2 {
		return plan, nil, nil, nil
	}
	held := newSplitHeldIDs(facts.aliases)
	claims, err := database.splitClaimsTx(ctx, tx, entityID, held)
	if err != nil {
		return plan, nil, nil, err
	}
	facts.addClaims(claims)
	// The provider's own word joins its IDs: its redirects, and the IDs one fetch of its record lists.
	if facts.redirects, err = database.storedProviderRedirectsTx(ctx, tx, entity.LibraryID, entityID); err != nil {
		return plan, nil, nil, err
	}
	facts.redirects = append(facts.redirects, splitListingJoins(claims)...)
	plan.casts, err = database.performerCastObservationsTx(ctx, tx, entityID)
	if err != nil {
		return plan, nil, nil, err
	}
	facts.scenes = map[string][]string{}
	for scene, observations := range plan.casts {
		for _, observation := range observations {
			facts.scenes[scene] = append(facts.scenes[scene], observation.heldIDs(held)...)
			for _, credit := range observation.credits {
				if id, found := held.find(credit.Namespace, credit.ID); found {
					facts.addName(id, credit.Name)
				}
			}
		}
	}
	for _, alias := range facts.aliases {
		if len(facts.nameKeys[alias.key()]) == 0 {
			facts.addName(alias.key(), entity.Name)
		}
	}
	studios, err := tx.QueryContext(ctx, database.bind(`SELECT studio.scene_id, studio.entity_id FROM scene_entity_relationships link
		JOIN scene_entity_relationships studio ON studio.scene_id = link.scene_id
		JOIN catalog_entities kind ON kind.id = studio.entity_id AND kind.kind = ?
		WHERE link.entity_id = ?`), CatalogEntityStudio, entityID)
	if err != nil {
		return plan, nil, nil, fmt.Errorf("read performer scene studios: %w", err)
	}
	for studios.Next() {
		var scene, studio string
		if err := studios.Scan(&scene, &studio); err != nil {
			_ = studios.Close()
			return plan, nil, nil, err
		}
		facts.studios[scene] = append(facts.studios[scene], studio)
	}
	if err := studios.Close(); err != nil {
		return plan, nil, nil, err
	}
	var kept bool
	plan.StaleIDs, kept, err = database.staleSplitIDsTx(ctx, tx, entity, facts.aliases, facts.redirects, held, plan.casts)
	if err != nil || kept {
		return plan, nil, nil, err
	}
	facts.aliases = slices.DeleteFunc(facts.aliases, func(alias splitAlias) bool {
		return slices.ContainsFunc(plan.StaleIDs, func(stale performerStaleID) bool {
			return alias.namespace == stale.Namespace && alias.externalID == stale.ExternalID
		})
	})
	facts.tiesToKeeper = tiesToKeeper
	facts.operatorIDs = map[string]bool{}
	for _, alias := range facts.aliases {
		if IsStashDBNamespace(alias.namespace) {
			continue
		}
		moved, err := database.operatorMovedPerformerIDTx(ctx, tx, entity.LibraryID,
			catalogMergeAlias{Namespace: alias.namespace, ExternalID: alias.externalID})
		if err != nil {
			return plan, nil, nil, err
		}
		facts.operatorIDs[alias.key()] = moved
	}
	paired := pairSplitPeople(facts)
	plan.Ambiguous, plan.Unmatched = paired.ambiguous, paired.unmatched
	if paired.ambiguous || len(paired.people) < 2 {
		return plan, nil, nil, nil
	}
	groups := paired.people
	scenes := slices.Sorted(maps.Keys(plan.casts))
	for index, keys := range groups {
		group := PerformerSplitGroup{IDs: slices.Sorted(slices.Values(keys)), Keeps: index == 0, Name: entity.Name}
		newest := ""
		for _, claim := range claims {
			if claim.field == "name" && slices.Contains(keys, claim.belongs) && claim.createdAt >= newest {
				var name string
				if json.Unmarshal([]byte(claim.value), &name) == nil && strings.TrimSpace(name) != "" {
					group.Name, newest = strings.TrimSpace(name), claim.createdAt
				}
			}
		}
		for _, scene := range scenes {
			if slices.ContainsFunc(plan.casts[scene], func(observation performerCastObservation) bool {
				return IsStashDBNamespace(observation.providerKey) &&
					slices.ContainsFunc(observation.heldIDs(held), func(id string) bool { return slices.Contains(keys, id) })
			}) {
				group.Scenes = append(group.Scenes, scene)
			}
		}
		plan.Groups = append(plan.Groups, group)
	}
	return plan, claims, groups, nil
}

// splitClaimsTx reads the record's claims and which held ID each is about: the ID its evidence
// names as fetched (a profile apply), or, for a scene apply's identity claims (whose evidence is
// the scene's), the ID the external_alias names, which its name claim shares the evidence of.
func (database *Database) splitClaimsTx(ctx context.Context, tx *sql.Tx, entityID string, held splitHeldIDs) ([]splitClaim, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT id, field_name, value_json, provider, evidence_json, created_at
		FROM relational_metadata_claims WHERE entity_id = ? ORDER BY id COLLATE "C"`), entityID)
	if err != nil {
		return nil, fmt.Errorf("read performer claims: %w", err)
	}
	claims := []splitClaim{}
	for rows.Next() {
		var claim splitClaim
		if err := rows.Scan(&claim.id, &claim.field, &claim.value, &claim.provider, &claim.evidence, &claim.createdAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		claims = append(claims, claim)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	attributeSplitClaims(claims, held)
	return claims, nil
}

// attributeSplitClaims sets which held ID each claim is about (see splitClaimsTx).
func attributeSplitClaims(claims []splitClaim, held splitHeldIDs) {
	byEvidence := map[string]string{}
	for index, claim := range claims {
		if key, found := held.find(claim.provider, evidenceExternalID(json.RawMessage(claim.evidence))); found {
			claims[index].belongs = key
			continue
		}
		if claim.field == "external_alias" {
			var value struct{ Namespace, ExternalID string }
			if json.Unmarshal([]byte(claim.value), &value) != nil {
				continue
			}
			if key, found := held.find(value.Namespace, value.ExternalID); found {
				claims[index].belongs = key
				byEvidence[claim.provider+"\x00"+claim.evidence] = key
			}
		}
	}
	for index, claim := range claims {
		if claim.belongs == "" {
			claims[index].belongs = byEvidence[claim.provider+"\x00"+claim.evidence]
		}
	}
}

// SplitPerformer splits a performer that holds several people, recording each split.
func (database *Database) SplitPerformer(ctx context.Context, entityID string) (PerformerSplit, error) {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return PerformerSplit{}, fmt.Errorf("begin performer split: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	split, err := database.splitPerformerTx(ctx, tx, entityID, false, time.Now().UTC())
	if err != nil {
		return PerformerSplit{}, err
	}
	if err := tx.Commit(); err != nil {
		return PerformerSplit{}, fmt.Errorf("commit performer split: %w", err)
	}
	return split, nil
}

type splitSnapshot struct {
	Aliases         []catalogMergeAlias     `json:"aliases"`
	Claims          []string                `json:"claims"`
	MovedScenes     []string                `json:"movedScenes"`
	SharedScene     []string                `json:"sharedScenes"`
	OriginalCredits []performerCreditChange `json:"originalCredits,omitempty"`
	DetachmentID    string                  `json:"detachmentId,omitempty"`
}

func (database *Database) splitPerformerTx(ctx context.Context, tx *sql.Tx, entityID string, tiesToKeeper bool,
	now time.Time) (PerformerSplit, error) {
	return database.splitPerformerWithIDsTx(ctx, tx, entityID, tiesToKeeper, now, nil)
}

func (database *Database) splitPerformerWithIDsTx(ctx context.Context, tx *sql.Tx, entityID string, tiesToKeeper bool,
	now time.Time, allocatedIDs []string) (PerformerSplit, error) {
	split := PerformerSplit{EntityID: entityID}
	// The identity lock before the record is read, then its content category queue keys, as every
	// identity write takes them.
	if err := database.lockEntityLibraryIdentitiesTx(ctx, tx, entityID); err != nil {
		return split, err
	}
	entity, err := database.getCatalogEntityTx(ctx, tx, entityID)
	if errors.Is(err, ErrCatalogEntityNotFound) {
		return split, nil
	}
	if err != nil {
		return split, err
	}
	plan, claims, _, err := database.planPerformerSplitTx(ctx, tx, entityID, tiesToKeeper)
	if err != nil || !plan.Splits() && len(plan.StaleIDs) == 0 {
		return split, err
	}
	var detachmentID string
	if len(plan.StaleIDs) > 0 {
		correction := PerformerIdentityCorrection{SourceID: entityID, DestinationID: entityID,
			SourceName: entity.Name, DestinationName: entity.Name, StaleIDs: plan.StaleIDs}
		detachmentID, err = database.applyPerformerCorrectionTx(ctx, tx, entity.LibraryID, correction, now)
		if err != nil {
			return split, err
		}
		split.CorrectionIDs = append(split.CorrectionIDs, detachmentID)
	}
	if !plan.Splits() {
		return split, nil
	}
	result, err := database.applyPerformerSplitPlanTx(ctx, tx, entity, plan, claims, detachmentID, PerformerSplitReason,
		"same_provider_ids/1", now, allocatedIDs)
	result.CorrectionIDs = split.CorrectionIDs
	return result, err
}

func (database *Database) applyPerformerSplitPlanTx(ctx context.Context, tx *sql.Tx, entity CatalogEntity, plan PerformerSplitPlan,
	claims []splitClaim, detachmentID, reason, rule string, now time.Time, allocatedIDs []string) (PerformerSplit, error) {
	entityID := entity.ID
	split := PerformerSplit{EntityID: entityID}
	if err := database.lockContentCategoryKeysTx(ctx, tx, []string{entityID}); err != nil {
		return split, err
	}
	aliasesByKey := map[string]splitAlias{}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT namespace, external_id FROM catalog_entity_aliases WHERE entity_id = ?`), entityID)
	if err != nil {
		return split, fmt.Errorf("read split performer IDs: %w", err)
	}
	for rows.Next() {
		var alias splitAlias
		if err := rows.Scan(&alias.namespace, &alias.externalID); err != nil {
			_ = rows.Close()
			return split, err
		}
		aliasesByKey[alias.key()] = alias
	}
	if err := rows.Close(); err != nil {
		return split, err
	}
	newIDs, snapshots := []string{""}, []splitSnapshot{{}}
	for index, group := range plan.Groups[1:] {
		keys := group.IDs
		var newID string
		if allocatedIDs != nil {
			if len(allocatedIDs) != len(plan.Groups)-1 {
				return split, fmt.Errorf("the reviewed split for %s has a different number of performers", entityID)
			}
			newID = allocatedIDs[index]
		} else {
			var err error
			newID, err = newUUIDv7()
			if err != nil {
				return split, err
			}
		}
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO catalog_entities
			(id, library_id, kind, name, name_key, match_key, description, parent_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, '', NULL, ?, ?)`), newID, entity.LibraryID, entity.Kind, group.Name,
			strings.ToLower(strings.TrimSpace(group.Name)), namekey.Key(group.Name), formatTime(now), formatTime(now)); err != nil {
			return split, fmt.Errorf("create split performer: %w", err)
		}
		snapshot := splitSnapshot{Aliases: []catalogMergeAlias{}, Claims: []string{}, MovedScenes: []string{}, SharedScene: []string{}}
		for _, key := range keys {
			// Looked up by key: a Stash import's namespace ("stash-box:stashdb.org:performer")
			// holds colons itself.
			alias := aliasesByKey[key]
			if _, err := tx.ExecContext(ctx, database.bind(`UPDATE catalog_entity_aliases SET entity_id = ?
				WHERE entity_id = ? AND namespace = ? AND external_id = ?`), newID, entityID, alias.namespace, alias.externalID); err != nil {
				return split, fmt.Errorf("move split performer ID: %w", err)
			}
			snapshot.Aliases = append(snapshot.Aliases, catalogMergeAlias{Namespace: alias.namespace, ExternalID: alias.externalID})
		}
		for _, claim := range claims {
			if claim.belongs == "" || !slices.Contains(keys, claim.belongs) {
				continue
			}
			if _, err := tx.ExecContext(ctx, database.bind(`UPDATE relational_metadata_claims SET entity_id = ?
				WHERE id = ? AND entity_id = ?`), newID, claim.id, entityID); err != nil {
				return split, fmt.Errorf("move split performer claim: %w", err)
			}
			snapshot.Claims = append(snapshot.Claims, claim.id)
		}
		newIDs, snapshots = append(newIDs, newID), append(snapshots, snapshot)
	}
	credits, originals, err := database.splitScenesBetweenPeopleTx(ctx, tx, entityID, plan, newIDs, aliasesByKey)
	if err != nil {
		return split, err
	}
	split.credits = credits
	for index := range snapshots {
		snapshots[index].OriginalCredits = originals
		snapshots[index].DetachmentID = detachmentID
	}
	moved := map[string]bool{}
	for _, credit := range credits {
		if credit.EntityID == entityID && credit.After.Position == nil {
			moved[credit.SceneID] = true
		}
	}
	for _, credit := range credits {
		index := slices.Index(newIDs, credit.EntityID)
		if index <= 0 {
			continue
		}
		if moved[credit.SceneID] {
			snapshots[index].MovedScenes = append(snapshots[index].MovedScenes, credit.SceneID)
			delete(moved, credit.SceneID)
		} else {
			snapshots[index].SharedScene = append(snapshots[index].SharedScene, credit.SceneID)
		}
	}
	for index := range plan.Groups[1:] {
		newID, snapshot := newIDs[index+1], snapshots[index+1]
		encodedSnapshot, err := json.Marshal(snapshot)
		if err != nil {
			return split, err
		}
		evidence, err := json.Marshal(map[string]any{"rule": rule, "groups": plan.Groups})
		if err != nil {
			return split, err
		}
		eventID, err := newUUIDv7()
		if err != nil {
			return split, err
		}
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO catalog_entity_split_events
			(id, library_id, kind, entity_id, new_entity_id, reason, snapshot_json, evidence_json, occurred_at, reversed_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '')`), eventID, entity.LibraryID, entity.Kind, entityID, newID,
			reason, string(encodedSnapshot), string(evidence), formatTime(now)); err != nil {
			return split, fmt.Errorf("record performer split: %w", err)
		}
		split.NewEntities = append(split.NewEntities, newID)
		split.EventIDs = append(split.EventIDs, eventID)
	}
	if err := database.queueVRReevaluationForEntitiesTx(ctx, tx, append([]string{entityID}, split.NewEntities...)...); err != nil {
		return split, err
	}
	for _, newID := range split.NewEntities {
		if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.entities", entityIdentityEvent("split", entityID, newID)); err != nil {
			return split, err
		}
	}
	// The record and every person split out of it are checked again, as any identity write queues
	// them (an administrator's "not the same person" split queued none).
	if len(split.NewEntities) > 0 {
		if err := database.queuePerformerIdentityChecksTx(ctx, tx, now, append([]string{entityID}, split.NewEntities...)...); err != nil {
			return split, err
		}
	}
	return split, nil
}

// splitScenesBetweenPeopleTx assigns the scene and each provider's ownership independently.
func (database *Database) splitScenesBetweenPeopleTx(ctx context.Context, tx *sql.Tx, entityID string, plan PerformerSplitPlan,
	newIDs []string, aliases map[string]splitAlias) ([]performerCreditChange, []performerCreditChange, error) {
	named := map[string][]int{}
	held := make([]splitHeldIDs, len(plan.Groups))
	for index, group := range plan.Groups {
		var ids []splitAlias
		for _, key := range group.IDs {
			ids = append(ids, aliases[key])
		}
		held[index] = newSplitHeldIDs(ids)
		for _, scene := range group.Scenes {
			named[scene] = append(named[scene], index)
		}
	}
	var changes, originals []performerCreditChange
	for _, scene := range slices.Sorted(maps.Keys(named)) {
		if plan.keepUnattributed && !slices.ContainsFunc(named[scene], func(group int) bool { return group > 0 }) {
			continue
		}
		before, err := database.performerCreditTx(ctx, tx, scene, entityID)
		if err != nil {
			return nil, nil, err
		}
		manual, err := database.manualSceneLinkTx(ctx, tx, entityID, scene)
		if err != nil {
			return nil, nil, err
		}
		rejected, err := database.performerCreditRejectedTx(ctx, tx, scene, entityID, entityID)
		if err != nil {
			return nil, nil, err
		}
		if before.Position == nil || rejected {
			continue
		}
		originals = append(originals, performerCreditChange{SceneID: scene, EntityID: entityID, Before: before})
		people := named[scene]
		position := *before.Position
		for index, newID := range newIDs {
			if index == 0 {
				newID = entityID
			}
			linked := slices.Contains(people, index) || index == 0 && manual
			if !linked && index != 0 {
				continue
			}
			var after performerCreditState
			if linked {
				after.Position = new(int)
				*after.Position = position
				if index != 0 && (people[0] != index || manual) {
					if err := tx.QueryRowContext(ctx, database.bind(`SELECT COALESCE(MAX(position), 0) + 1
						FROM scene_entity_relationships WHERE scene_id = ?`), scene).Scan(after.Position); err != nil {
						return nil, nil, err
					}
				}
				for _, observation := range plan.casts[scene] {
					if observation.valid && len(observation.heldIDs(held[index])) > 0 {
						after.Owners = append(after.Owners, activePerformerCreditOwner(before, observation))
					}
				}
				if index == 0 {
					for _, owner := range before.Owners {
						if !slices.ContainsFunc(after.Owners, func(current performerCreditOwner) bool {
							return owner.ProviderID == current.ProviderID
						}) {
							if slices.ContainsFunc(plan.casts[scene], func(observation performerCastObservation) bool {
								return observation.valid && observation.providerID == owner.ProviderID &&
									(!plan.keepUnattributed || slices.ContainsFunc(held, func(ids splitHeldIDs) bool {
										return len(observation.heldIDs(ids)) > 0
									}))
							}) {
								owner.Active = false
							}
							after.Owners = append(after.Owners, owner)
						}
					}
				}
			}
			var prior performerCreditState
			if index == 0 {
				prior = before
			}
			slices.SortFunc(after.Owners, func(a, b performerCreditOwner) int { return strings.Compare(a.ProviderID, b.ProviderID) })
			if prior.equal(after) {
				continue
			}
			if err := database.writePerformerCreditTx(ctx, tx, scene, newID, after); err != nil {
				return nil, nil, err
			}
			changes = append(changes, performerCreditChange{SceneID: scene, EntityID: newID, Before: prior, After: after})
		}
	}
	return changes, originals, nil
}

func activePerformerCreditOwner(before performerCreditState, observation performerCastObservation) performerCreditOwner {
	for _, owner := range before.Owners {
		if owner.ProviderID == observation.providerID {
			owner.Active = true
			return owner
		}
	}
	return performerCreditOwner{ProviderID: observation.providerID, CreatedAt: observation.observedAt, Active: true}
}

// sceneLinkOwner is one provider's ownership of a scene link.
type sceneLinkOwner struct {
	provider, createdAt string
	active              bool
}

// sceneLinkOwnershipTx lists the providers that own the performer's link to the scene.
func (database *Database) sceneLinkOwnershipTx(ctx context.Context, tx *sql.Tx, scene, entityID string) ([]sceneLinkOwner, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT provider_id, active, created_at FROM metadata_provider_relationship_ownership
		WHERE target_kind = ? AND target_id = ? AND entity_id = ? ORDER BY provider_id`), sceneLinkTarget, scene, entityID)
	if err != nil {
		return nil, fmt.Errorf("read split performer scene sources: %w", err)
	}
	defer rows.Close()
	owners := []sceneLinkOwner{}
	for rows.Next() {
		var owner sceneLinkOwner
		if err := rows.Scan(&owner.provider, &owner.active, &owner.createdAt); err != nil {
			return nil, err
		}
		owners = append(owners, owner)
	}
	return owners, rows.Err()
}

// manualSceneLinkTx reports whether a user linked the performer to the scene by hand.
func (database *Database) manualSceneLinkTx(ctx context.Context, tx *sql.Tx, entityID, scene string) (bool, error) {
	var count int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM catalog_manual_relationship_authority
		WHERE target_kind = ? AND target_id = ? AND entity_id = ?`), sceneLinkTarget, scene, entityID).Scan(&count); err != nil {
		return false, fmt.Errorf("read manual scene link: %w", err)
	}
	return count > 0, nil
}

// UnsplitPerformer undoes a split: the new performer, with everything it gathered since, is merged
// back into the record, and the split is marked reversed.
func (database *Database) UnsplitPerformer(ctx context.Context, eventID string) error {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin performer unsplit: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// The identity lock first: the split names its library, and the split is read
	// again under the lock, so two unsplits of one split do not both run.
	var libraryID string
	err = tx.QueryRowContext(ctx, database.bind(`SELECT library_id FROM catalog_entity_split_events WHERE id = ?`),
		eventID).Scan(&libraryID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCatalogEntityNotFound
	}
	if err != nil {
		return fmt.Errorf("find performer split: %w", err)
	}
	if err := database.lockLibraryIdentitiesTx(ctx, tx, libraryID); err != nil {
		return err
	}
	var entityID, newID, occurredAt, snapshotJSON, reason string
	err = tx.QueryRowContext(ctx, database.bind(`SELECT entity_id, new_entity_id, occurred_at, snapshot_json, reason
		FROM catalog_entity_split_events WHERE id = ? AND reversed_at = ''`), eventID).
		Scan(&entityID, &newID, &occurredAt, &snapshotJSON, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCatalogEntityNotFound
	}
	if err != nil {
		return fmt.Errorf("find performer split: %w", err)
	}
	// Either performer may have been merged into another since (the split event
	// kept the original IDs, and the unsplit failed with invalid catalog relationship). Both are
	// followed through their merge events: already one performer, the split is undone; merged into
	// a third performer, joining them back would merge that one too, so it is refused, naming it.
	keeper, err := database.resolveMergedCatalogEntityTx(ctx, tx, libraryID, entityID)
	if err != nil {
		return err
	}
	made, err := database.resolveMergedCatalogEntityTx(ctx, tx, libraryID, newID)
	if err != nil {
		return err
	}
	if keeper != made && (keeper != entityID || made != newID) {
		moved, into := newID, made
		if keeper != entityID {
			moved, into = entityID, keeper
		}
		refused := &PerformerSplitMergedError{PerformerID: moved, MergedIntoID: into}
		if err := tx.QueryRowContext(ctx, database.bind(`SELECT name FROM catalog_entities WHERE id = ?`), into).
			Scan(&refused.MergedIntoName); err != nil {
			return fmt.Errorf("read the performer a split person was merged into: %w", err)
		}
		return refused
	}
	// An unresolved studio suggestion belongs to the name-only splits that
	// proposed it. Take exactly this split off its suggestions on every path,
	// including after the detached record was merged home, and before the
	// unsplit merge would remap them to the keeper. A suggestion a merge
	// collapsed from several splits stays while another of them is applied.
	if reason == performerNameOnlySplitReason {
		if err := database.dropNameOnlySplitEventsTx(ctx, tx, libraryID, []string{eventID}, time.Now().UTC()); err != nil {
			return err
		}
	}
	if keeper == made {
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE catalog_entity_split_events SET reversed_at = ? WHERE id = ?`),
			formatTime(time.Now().UTC()), eventID); err != nil {
			return fmt.Errorf("record performer unsplit: %w", err)
		}
		return tx.Commit()
	}
	// An unsplit is the explicit way back: it may put two StashDB people on one record again, as
	// they were before the split.
	if err := database.mergeCatalogEntitiesCheckedTx(ctx, tx, entityID, newID, "unsplit",
		`{"rule":"unsplit","splitEventId":"`+eventID+`"}`, false); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE catalog_entity_split_events SET reversed_at = ? WHERE id = ?`),
		formatTime(time.Now().UTC()), eventID); err != nil {
		return fmt.Errorf("record performer unsplit: %w", err)
	}
	var siblings bool
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM catalog_entity_split_events
		WHERE entity_id = ? AND occurred_at = ? AND reversed_at = '')`), entityID, occurredAt).Scan(&siblings); err != nil {
		return err
	}
	if !siblings {
		var snapshot splitSnapshot
		if err := json.Unmarshal([]byte(snapshotJSON), &snapshot); err != nil {
			return err
		}
		if snapshot.DetachmentID != "" {
			var evidence string
			err := tx.QueryRowContext(ctx, database.bind(`SELECT evidence_json FROM performer_identity_corrections
				WHERE id = ? AND reversed_at = ''`), snapshot.DetachmentID).Scan(&evidence)
			switch {
			case err == nil:
				if err := database.reversePerformerCorrectionTx(ctx, tx, snapshot.DetachmentID, evidence, time.Now().UTC()); err != nil {
					return err
				}
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		}
		for _, original := range snapshot.OriginalCredits {
			rejected, err := database.performerCreditRejectedTx(ctx, tx, original.SceneID, entityID, entityID)
			if err != nil {
				return err
			}
			if !rejected {
				if err := database.writePerformerCreditTx(ctx, tx, original.SceneID, entityID, original.Before); err != nil {
					return err
				}
			}
		}
	}
	return tx.Commit()
}

func (facts *splitFacts) addName(id, name string) {
	if key := namekey.Key(name); key != "" && facts.nameKeys != nil {
		if facts.nameKeys[id] == nil {
			facts.nameKeys[id] = map[string]bool{}
		}
		facts.nameKeys[id][key] = true
	}
}

func nameKeysIntersect(first, second map[string]bool) bool {
	for key := range first {
		if second[key] {
			return true
		}
	}
	return false
}

// addClaims records what each ID's own claims say about its country, birth date and disambiguation.
func (facts *splitFacts) addClaims(claims []splitClaim) {
	if facts.birthDates == nil {
		facts.birthDates = map[string]string{}
	}
	for _, claim := range claims {
		if claim.belongs == "" {
			continue
		}
		if claim.field == "aliases" {
			var aliases []string
			if json.Unmarshal([]byte(claim.value), &aliases) == nil {
				for _, alias := range aliases {
					facts.addName(claim.belongs, alias)
				}
			}
			continue
		}
		if !slices.Contains([]string{"name", "country", "birth_date", "disambiguation"}, claim.field) {
			continue
		}
		var text string
		if json.Unmarshal([]byte(claim.value), &text) != nil || strings.TrimSpace(text) == "" {
			continue
		}
		switch claim.field {
		case "name":
			facts.addName(claim.belongs, text)
		case "country":
			facts.countries[claim.belongs] = strings.ToUpper(strings.TrimSpace(text))
		case "birth_date":
			facts.birthDates[claim.belongs] = strings.TrimSpace(text)
		default:
			facts.disambiguations[claim.belongs] = append(facts.disambiguations[claim.belongs], strings.TrimSpace(text))
		}
	}
}

// sceneClaimNames lists the held IDs one scene provider claim's performers name.
func sceneClaimNames(providerKey, value string, held splitHeldIDs) []string {
	return decodePerformerCast("", providerKey, "", value).heldIDs(held)
}

// PerformerSplitMergedError refuses an unsplit after one of the split's performers was merged into
// another performer: joining the two back would merge that performer too. Unmerging it first makes
// the unsplit possible.
type PerformerSplitMergedError struct {
	PerformerID, MergedIntoID, MergedIntoName string
}

func (err *PerformerSplitMergedError) Error() string {
	return fmt.Sprintf("performer %s of the split was merged into %s (%s) since", err.PerformerID, err.MergedIntoID, err.MergedIntoName)
}

// PerformerSplitEvent is one recorded split, for an administrator to review or undo.
type PerformerSplitEvent struct {
	ID            string
	EntityID      string
	NewEntityID   string
	NewEntityName string
	Reason        string
	OccurredAt    time.Time
	// ReversedAt is set once an unsplit merged the new performer back.
	ReversedAt *time.Time
}

// ListPerformerSplits lists the splits that took people out of the performer, or made it out of
// another, newest first (at most 100).
func (database *Database) ListPerformerSplits(ctx context.Context, entityID string) ([]PerformerSplitEvent, error) {
	if _, err := database.getCatalogEntity(ctx, entityID); err != nil {
		return nil, err
	}
	// The splits of the performer and of every record merged into it (a split whose
	// keeper was merged away showed on no page).
	rows, err := database.sql.QueryContext(ctx, database.bind(`WITH RECURSIVE absorbed(id) AS (
			SELECT CAST(? AS VARCHAR(36))
			UNION SELECT merge.source_id FROM catalog_entity_merge_events merge JOIN absorbed ON merge.destination_id = absorbed.id
			WHERE merge.reversed_at = '')
		SELECT split.id, split.entity_id, split.new_entity_id,
		COALESCE(made.name, ''), split.reason, split.occurred_at, split.reversed_at
		FROM catalog_entity_split_events split LEFT JOIN catalog_entities made ON made.id = split.new_entity_id
		WHERE split.entity_id IN (SELECT id FROM absorbed) OR split.new_entity_id IN (SELECT id FROM absorbed)
		ORDER BY split.occurred_at DESC, split.id DESC LIMIT 100`), entityID)
	if err != nil {
		return nil, fmt.Errorf("list performer splits: %w", err)
	}
	defer rows.Close()
	events := []PerformerSplitEvent{}
	for rows.Next() {
		var event PerformerSplitEvent
		var occurred, reversed string
		if err := rows.Scan(&event.ID, &event.EntityID, &event.NewEntityID, &event.NewEntityName, &event.Reason,
			&occurred, &reversed); err != nil {
			return nil, err
		}
		if event.OccurredAt, err = parseTime(occurred); err != nil {
			return nil, err
		}
		if reversed != "" {
			at, err := parseTime(reversed)
			if err != nil {
				return nil, err
			}
			event.ReversedAt = &at
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

// UnsplitCatalogEntity undoes one of the performer's splits (UnsplitPerformer), and returns the
// performer's graph. A split that is not the performer's, or already undone, is not found.
func (database *Database) UnsplitCatalogEntity(ctx context.Context, entityID, splitID string) (CatalogEntityGraph, error) {
	// Asked from the page of either performer of the split, or of one a later merge put it in
	// (the keeper had to still exist, so a merge of it answered 404, not the 409
	// that names the performer it is in, and a split both sides of which a merge joined could not be
	// marked undone).
	var libraryID, keeper, made string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT library_id, entity_id, new_entity_id FROM catalog_entity_split_events
		WHERE id = ? AND reversed_at = ''`), splitID).Scan(&libraryID, &keeper, &made)
	if errors.Is(err, sql.ErrNoRows) {
		return CatalogEntityGraph{}, ErrCatalogEntityNotFound
	}
	if err != nil {
		return CatalogEntityGraph{}, fmt.Errorf("find performer split: %w", err)
	}
	participant := func(id string) string {
		tx, err := database.sql.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return ""
		}
		defer func() { _ = tx.Rollback() }()
		resolved, err := database.resolveMergedCatalogEntityTx(ctx, tx, libraryID, id)
		if err != nil {
			return ""
		}
		return resolved
	}
	page := participant(entityID)
	if page == "" || (entityID != keeper && entityID != made && page != participant(keeper) && page != participant(made)) {
		return CatalogEntityGraph{}, ErrCatalogEntityNotFound
	}
	if err := database.UnsplitPerformer(ctx, splitID); err != nil {
		return CatalogEntityGraph{}, err
	}
	// The page's performer, or the one the unsplit merged it into.
	if page = participant(entityID); page == "" {
		return CatalogEntityGraph{}, ErrCatalogEntityNotFound
	}
	return database.GetCatalogEntityGraph(ctx, page)
}

// splitListingJoins joins the IDs each provider's fetches list together (fetchListingJoins), over
// all of a record's external_alias claims of that provider at once: one listing spans several claims.
func splitListingJoins(claims []splitClaim) []storedProviderRedirect {
	byProvider := map[string][]ProviderMetadataClaim{}
	for _, claim := range claims {
		if claim.field == "external_alias" {
			byProvider[claim.provider] = append(byProvider[claim.provider], ProviderMetadataClaim{
				ValueJSON: json.RawMessage(claim.value), EvidenceJSON: json.RawMessage(claim.evidence)})
		}
	}
	joins := []storedProviderRedirect{}
	for _, provider := range slices.Sorted(maps.Keys(byProvider)) {
		joins = append(joins, fetchListingJoins(provider, byProvider[provider])...)
	}
	return joins
}

// performerSplitReviewRule marks a performer_identity item that asks an administrator about one
// record holding several StashDB people the split could not tell apart.
const performerSplitReviewRule = "ambiguous_split/1"

// ProposePerformerSplitReview records, for a record the split left whole because the evidence
// tied, one performer_identity item in the same list as the pairs: its StashDB people, by
// StashDB's own name. Deciding "not the same person" on it splits the record, the tied IDs staying
// with the person who keeps it. A record already decided is not proposed again.
func (database *Database) ProposePerformerSplitReview(ctx context.Context, entityID string) error {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin performer split review: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := database.proposePerformerSplitReviewTx(ctx, tx, entityID); err != nil {
		return err
	}
	return tx.Commit()
}

// proposePerformerSplitReviewTx is ProposePerformerSplitReview in tx.
func (database *Database) proposePerformerSplitReviewTx(ctx context.Context, tx *sql.Tx, entityID string) error {
	if err := database.lockEntityLibraryIdentitiesTx(ctx, tx, entityID); err != nil {
		return err
	}
	profile, err := database.performerProfileTx(ctx, tx, entityID)
	if err != nil {
		return err
	}
	checked := database.checkPerformerProviderIDsTx(ctx, tx, profile.entity.LibraryID, []string{entityID}, nil, nil)
	var conflict *PerformerProviderIDsError
	if !errors.As(checked, &conflict) {
		return checked
	}
	providerID, err := database.performerReviewProviderTx(ctx, tx, profile)
	if err != nil || providerID == "" {
		return err
	}
	evidence := performerIdentityEvidence{Rule: performerSplitReviewRule, LocalEntityIDs: []string{entityID},
		NameKeys: []string{}, Corroborations: []string{}, Contradictions: []string{performerIdentityStashDBPeopleDiffer},
		Entities: []performerIdentityEntityRef{profile.reference()}, StashDBPeople: conflict.IDs}
	encoded, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	key := "performer_split:" + entityID
	var existing string
	err = tx.QueryRowContext(ctx, database.bind(`SELECT id FROM metadata_provider_match_candidates
		WHERE provider_id = ? AND entity_id = ? AND external_id = ?`), providerID, entityID, key).Scan(&existing)
	now := formatTime(time.Now().UTC())
	switch {
	case errors.Is(err, sql.ErrNoRows):
		id, err := newUUIDv7()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO metadata_provider_match_candidates
			(id,provider_id,library_id,entity_id,entity_kind,external_id,display_name,evidence_json,review_status,
			available,reviewed_by,observed_at,reviewed_at,updated_at,match_kind) VALUES (?,?,?,?,?,?,?,?,?,?,'',?,NULL,?,?)`),
			id, providerID, profile.entity.LibraryID, entityID, string(CatalogEntityPerformer), key, profile.entity.Name,
			string(encoded), MetadataMatchPending, true, now, now, MetadataMatchKindPerformerIdentity); err != nil {
			return fmt.Errorf("record performer split review: %w", err)
		}
	case err != nil:
		return fmt.Errorf("find performer split review: %w", err)
	default:
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_provider_match_candidates SET evidence_json = ?,
			display_name = ?, observed_at = ?, updated_at = ? WHERE id = ? AND review_status = ?`), string(encoded),
			profile.entity.Name, now, now, existing, MetadataMatchPending); err != nil {
			return fmt.Errorf("refresh performer split review: %w", err)
		}
	}
	return nil
}
