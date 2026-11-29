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

// A unanimous re-home needs two scenes and no unresolved cast. A larger sample
// can outweigh a conflicting StashDB credit, but only for one destination.
const (
	performerRehomeRule              = "provider_id_rehome"
	performerRehomeMajorityMinScenes = 10
	performerRehomeMajorityPercent   = 85
)

// PerformerIdentityCorrection records the scene observations and the exact ID and credit changes.
type PerformerIdentityCorrection struct {
	SourceID        string                 `json:"sourceId"`
	SourceName      string                 `json:"sourceName"`
	DestinationID   string                 `json:"destinationId"`
	DestinationName string                 `json:"destinationName"`
	StaleIDs        []performerStaleID     `json:"staleIds,omitempty"`
	Aliases         []catalogMergeAlias    `json:"aliases,omitempty"`
	Claims          []string               `json:"claims,omitempty"`
	Agreeing        []performerRehomeScene `json:"agreeing,omitempty"`
	// Disagreeing retains the unclassified evidence of earlier review items.
	Disagreeing          []performerRehomeScene      `json:"disagreeing,omitempty"`
	RetainedCredits      []performerRehomeScene      `json:"retainedCredits,omitempty"`
	SceneSuppressions    []performerSceneSuppression `json:"sceneSuppressions,omitempty"`
	SceneUndoID          string                      `json:"sceneUndoId,omitempty"`
	FoldedContradictions []performerRehomeScene      `json:"foldedContradictions,omitempty"`
	Contradicting        []performerRehomeScene      `json:"contradicting,omitempty"`
	Unconfirmed          []performerRehomeScene      `json:"unconfirmed,omitempty"`
	Majority             bool                        `json:"majority,omitempty"`
	Rule                 string                      `json:"rule,omitempty"`
	ClosedProposals      []string                    `json:"closedProposals,omitempty"`
	Credits              []performerCreditChange     `json:"credits,omitempty"`
	RetireSource         bool                        `json:"retireSource,omitempty"`
	Proposal             string                      `json:"proposal,omitempty"`
	OperatorReview       *performerMoveReview        `json:"operatorReview,omitempty"`
	// Undone marks a proposed move an administrator undid before (performerRehomeUndone): it is
	// never applied automatically, but stays on the pair's card for Move ID or "not the same".
	Undone bool `json:"undone,omitempty"`
	// ReopenedAt, on an undone correction, is when a reopen of its pair cleared it, so the move is
	// decided by the normal rules again.
	ReopenedAt string `json:"reopenedAt,omitempty"`
	// ProfileEvidence compares the moving ID's own profile with the source's other IDs and the
	// destination's, and ProfileVerdict is what it decided (performer_rehome_profile.go).
	ProfileEvidence []PerformerRehomeProfileEvidence `json:"profileEvidence,omitempty"`
	ProfileVerdict  string                           `json:"profileVerdict,omitempty"`
}

// performerRehomeUndone is the proposal of a move an administrator undid: it waits for Move ID.
const performerRehomeUndone = "operator_undone"

type performerRehomeScene struct {
	SceneID   string   `json:"sceneId"`
	NameKey   string   `json:"nameKey,omitempty"`
	ClaimIDs  []string `json:"claimIds"`
	Competing bool     `json:"competing,omitempty"`
}

func (profile performerProfile) splitAliases() []splitAlias {
	var aliases []splitAlias
	for _, namespace := range slices.Sorted(maps.Keys(profile.namespaces)) {
		for _, id := range profile.namespaces[namespace] {
			aliases = append(aliases, splitAlias{namespace: namespace, externalID: id})
		}
	}
	return aliases
}

// performerRehomesTx returns supported corrections and review proposals for the source's IDs.
// Destination profiles and StashDB ID ownership are cached for the rest of this source's check.
func (database *Database) performerRehomesTx(ctx context.Context, tx *sql.Tx, source performerProfile,
	destinationFilter string) ([]PerformerIdentityCorrection, error) {
	return database.performerRehomesForTx(ctx, tx, source, destinationFilter, false)
}

// performerRehomesForTx is performerRehomesTx. For an administrator's Move ID (operator) it also
// keeps a proposal a scene credit fold covers: the fold settles which record a scene credits, not
// where the ID belongs, and the held move it leaves waiting stays the administrator's to apply.
func (database *Database) performerRehomesForTx(ctx context.Context, tx *sql.Tx, source performerProfile,
	destinationFilter string, operator bool) ([]PerformerIdentityCorrection, error) {
	var corrections []PerformerIdentityCorrection
	aliases := source.splitAliases()
	held := newSplitHeldIDs(aliases)
	// Claimed names belong to the individual ID. Use the local record's names when
	// a provider cast supplies an ID alone and there is no profile name for that ID.
	var claimsLoaded bool
	var sourceClaims []splitClaim
	nameFacts := splitFacts{nameKeys: map[string]map[string]bool{}}
	profiles, owners := map[string]performerProfile{}, map[string]string{}
	destinationClaims := map[string][]splitClaim{}
	for _, alias := range aliases {
		provider := PerformerIDProvider(alias.namespace)
		if provider == strictIDProvider {
			continue
		}
		if key, _ := held.find(alias.namespace, alias.externalID); key != alias.key() {
			continue
		}
		casts, err := database.providerIDCastObservationsTx(ctx, tx, source.entity.LibraryID,
			catalogMergeAlias{Namespace: alias.namespace, ExternalID: alias.externalID})
		if err != nil {
			return nil, err
		}
		if len(casts) == 0 {
			continue
		}
		operatorMoved, err := database.operatorMovedPerformerIDTx(ctx, tx, source.entity.LibraryID,
			catalogMergeAlias{Namespace: alias.namespace, ExternalID: alias.externalID})
		if err != nil {
			return nil, err
		}
		if operatorMoved {
			continue
		}
		if !claimsLoaded {
			claims, err := database.splitClaimsTx(ctx, tx, source.entity.ID, held)
			if err != nil {
				return nil, err
			}
			sourceClaims = claims
			for _, claim := range claims {
				if claim.belongs == "" {
					continue
				}
				switch claim.field {
				case "name":
					var name string
					if json.Unmarshal([]byte(claim.value), &name) == nil {
						nameFacts.addName(claim.belongs, name)
					}
				case "aliases":
					for _, name := range decodeAKAs(claim.value) {
						nameFacts.addName(claim.belongs, name)
					}
				}
			}
			claimsLoaded = true
		}
		var observations []performerRehomeScene
		conflictingSource := map[string]bool{}
		sceneCandidates := map[string]map[string]bool{}
		agreeing := map[string][]performerRehomeScene{}
		possible := map[string]bool{}
		var unheldNamesake bool
		for _, scene := range slices.Sorted(maps.Keys(casts)) {
			observation := performerRehomeScene{SceneID: scene}
			var credited bool
			sourceKeys := maps.Clone(nameFacts.nameKeys[alias.key()])
			if sourceKeys == nil {
				sourceKeys = map[string]bool{}
			}
			for _, cast := range casts[scene] {
				if !cast.matchesNamespace(alias.namespace) {
					continue
				}
				for _, credit := range cast.credits {
					if key, found := held.find(credit.Namespace, credit.ID); found && key == alias.key() {
						credited = true
						if name := namekey.Key(credit.Name); name != "" {
							sourceKeys[name] = true
						}
						if !slices.Contains(observation.ClaimIDs, cast.claimID) {
							observation.ClaimIDs = append(observation.ClaimIDs, cast.claimID)
						}
					}
				}
			}
			if !credited {
				continue
			}
			if len(sourceKeys) == 0 {
				sourceKeys = source.keys
			}
			candidates := map[string]bool{}
			var creditsSource, sourceNamesake, incomplete bool
			for _, cast := range casts[scene] {
				if !IsStashDBNamespace(cast.providerKey) {
					continue
				}
				observation.ClaimIDs = append(observation.ClaimIDs, cast.claimID)
				var namesAnother bool
				for _, credit := range cast.credits {
					if !IsStashDBNamespace(credit.Namespace) || strings.TrimSpace(credit.ID) == "" {
						continue
					}
					if stashKey, found := held.find(credit.Namespace, credit.ID); found {
						creditsSource = true
						stashNames := nameFacts.nameKeys[stashKey]
						if len(stashNames) == 0 {
							stashNames = source.stashNames
						}
						sourceNamesake = sourceNamesake || sourceKeys[namekey.Key(credit.Name)] ||
							nameKeysIntersect(sourceKeys, stashNames) || nameKeysIntersect(sourceKeys, source.stashAliases)
						continue
					}
					id, found := owners[credit.ID]
					if !found {
						id, err = database.providerIDOwnerTx(ctx, tx, source.entity.LibraryID, cast.providerKey, credit.ID)
						if err != nil {
							return nil, err
						}
						owners[credit.ID] = id
					}
					switch {
					case id == source.entity.ID:
						creditsSource = true
						sourceNamesake = sourceNamesake || sourceKeys[namekey.Key(credit.Name)] ||
							nameKeysIntersect(sourceKeys, source.stashNames) || nameKeysIntersect(sourceKeys, source.stashAliases)
					case id == "":
						if sourceKeys[namekey.Key(credit.Name)] {
							creditsSource = true // A potentially matching StashDB person has no local holder.
							unheldNamesake, sourceNamesake = true, true
						}
					default:
						other, found := profiles[id]
						if !found {
							other, err = database.performerProfileTx(ctx, tx, id)
							if err != nil {
								return nil, err
							}
							profiles[id] = other
						}
						if sourceKeys[namekey.Key(credit.Name)] || nameKeysIntersect(sourceKeys, other.keys) {
							candidates[id] = true
							possible[id] = true
							namesAnother = true
						}
					}
				}
				incomplete = incomplete || !namesAnother
			}
			observations = append(observations, observation)
			conflictingSource[scene], sceneCandidates[scene] = sourceNamesake, candidates
			if creditsSource || incomplete || len(candidates) != 1 {
				continue
			}
			for destination := range candidates {
				agreeing[destination] = append(agreeing[destination], observation)
			}
		}
		ambiguous := len(possible) > 1 || unheldNamesake
		if destinationFilter != "" && !possible[destinationFilter] {
			continue
		}
		for _, id := range slices.Sorted(maps.Keys(possible)) {
			// A check at one StashDB holder still shows every competing destination.
			if !ambiguous && (len(agreeing[id]) == 0 || destinationFilter != "" && destinationFilter != id) {
				continue
			}
			other := profiles[id]
			correction := PerformerIdentityCorrection{
				SourceID: source.entity.ID, SourceName: source.entity.Name,
				DestinationID: id, DestinationName: other.entity.Name,
				Agreeing: agreeing[id],
			}
			if ambiguous {
				correction.Proposal = performerIdentityAmbiguousStashDB
			}
			for _, stored := range aliases {
				if key, _ := held.find(stored.namespace, stored.externalID); key == alias.key() {
					correction.Aliases = append(correction.Aliases,
						catalogMergeAlias{Namespace: stored.namespace, ExternalID: stored.externalID})
				}
			}
			agreeingScenes := map[string]bool{}
			for _, agree := range correction.Agreeing {
				agreeingScenes[agree.SceneID] = true
			}
			for _, observation := range observations {
				if agreeingScenes[observation.SceneID] {
					continue
				}
				candidates := sceneCandidates[observation.SceneID]
				if conflictingSource[observation.SceneID] || len(candidates) > 1 || len(candidates) == 1 && !candidates[id] {
					observation.Competing = candidates[id]
					correction.Contradicting = append(correction.Contradicting, observation)
				} else {
					correction.Unconfirmed = append(correction.Unconfirmed, observation)
				}
			}
			claims, found := destinationClaims[id]
			if !found {
				if claims, err = database.splitClaimsTx(ctx, tx, id, newSplitHeldIDs(other.splitAliases())); err != nil {
					return nil, err
				}
				destinationClaims[id] = claims
			}
			correction.ProfileEvidence, correction.ProfileVerdict = rehomeProfileVerdict(sourceClaims, alias.key(), claims)
			if err := database.planPerformerRehomeTx(ctx, tx, source, other, casts, held, alias.key(), &correction); err != nil {
				return nil, err
			}
			if !operator && !correction.Undone && correction.Proposal != "" && correction.Proposal != "operator_separated" {
				covered, err := database.sceneFoldsCoverRehomesTx(ctx, tx, source.entity.LibraryID, []PerformerIdentityCorrection{correction}, nil)
				if err != nil {
					return nil, err
				}
				if covered {
					// The fold settled the cast evidence. Let the identity check
					// evaluate any independent evidence for this pair.
					continue
				}
			}
			corrections = append(corrections, correction)
		}
	}
	// A cast can support a move on its own while scene links point at a
	// competing StashDB holder. Keep those corrections in review as well.
	if !source.holdsStashDBID() && slices.ContainsFunc(corrections, func(c PerformerIdentityCorrection) bool {
		return c.Proposal == ""
	}) {
		namesakes, err := database.performerStashDBNamesakesTx(ctx, tx, source)
		if err != nil {
			return nil, err
		}
		if len(namesakes.people) > 0 {
			for index := range corrections {
				if corrections[index].Proposal == "" {
					corrections[index].Proposal = performerIdentityAmbiguousStashDB
				}
			}
		}
	}

	return corrections, nil
}

func (database *Database) planPerformerRehomeTx(ctx context.Context, tx *sql.Tx, source, destination performerProfile,
	casts map[string][]performerCastObservation, held splitHeldIDs, aliasKey string, correction *PerformerIdentityCorrection) error {
	separated, err := database.performerPairSeparatedForTx(ctx, tx, correction.SourceID, correction.DestinationID, false, "")
	if err != nil {
		return err
	}
	// A move undone before, and not reopened since, is the administrator's to apply again.
	var reversed bool
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM performer_identity_corrections
		WHERE library_id = ? AND source_id = ? AND destination_id = ? AND reversed_at <> ''
		AND (evidence_json::jsonb -> 'aliases') @> CAST(? AS jsonb)
		AND COALESCE(evidence_json::jsonb ->> 'reopenedAt', '') = '')`), source.entity.LibraryID, correction.SourceID,
		correction.DestinationID, string(mustMetadataJSON(correction.Aliases[:1]))).Scan(&reversed); err != nil {
		return err
	}
	// A pair a name-only split holds for an administrator is not moved automatically: the move is
	// proposed, and Move ID stays the administrator's to choose.
	awaiting, err := database.nameOnlySplitHoldTx(ctx, tx, correction.SourceID, correction.DestinationID)
	if err != nil {
		return err
	}
	agree, contradict, unconfirmed := len(correction.Agreeing), len(correction.Contradicting), len(correction.Unconfirmed)
	unanimous := agree >= 2 && contradict+unconfirmed == 0
	majority := agree >= performerRehomeMajorityMinScenes &&
		100*agree >= performerRehomeMajorityPercent*(agree+contradict)
	switch {
	case separated:
		correction.Proposal = "operator_separated"
	case reversed:
		// Proposed, never applied automatically: the pair's card offers Move ID again.
		correction.Undone = true
		if correction.Proposal == "" {
			correction.Proposal = performerRehomeUndone
		}
	// The ID's own profile outweighs the scenes: a destination it conflicts with is only proposed,
	// with the reason, and a current home it agrees with that a stub destination cannot match keeps
	// it (performer_rehome_profile.go).
	case correction.ProfileVerdict == PerformerRehomeProfileBlocked:
		correction.Proposal = performerRehomeProfileConflicts
	case correction.ProfileVerdict == PerformerRehomeProfileStays:
		correction.Proposal = performerRehomeProfileStays
	case correction.Proposal != "":
	case awaiting:
		correction.Proposal = PerformerIdentityAwaitingReview
	case unanimous || majority:
	case contradict+unconfirmed > 0:
		correction.Proposal = "scene_evidence_disagrees"
	default:
		correction.Proposal = "insufficient_scene_evidence"
	}
	if correction.Proposal != "" {
		return nil
	}
	if err := database.checkPerformerProviderIDsTx(ctx, tx, source.entity.LibraryID, []string{destination.entity.ID}, nil, nil); err != nil {
		if errors.Is(err, ErrPerformerProviderIDsDiffer) {
			correction.Proposal = performerIdentityAmbiguousStashDB
			return nil
		}
		return err
	}
	correction.Majority = !unanimous && majority
	transferredScenes := slices.Concat(correction.Agreeing, correction.Unconfirmed)
	for _, observation := range transferredScenes {
		rejected, err := database.performerCreditRejectedTx(ctx, tx, observation.SceneID, correction.SourceID, correction.DestinationID)
		if err != nil {
			return err
		}
		if rejected {
			correction.Proposal = "manual_credit_rejection"
			return nil
		}
	}
	claims, err := database.splitClaimsTx(ctx, tx, source.entity.ID, held)
	if err != nil {
		return err
	}
	for _, claim := range claims {
		if claim.belongs == aliasKey {
			correction.Claims = append(correction.Claims, claim.id)
		}
	}
	destinationHeld := newSplitHeldIDs(destination.splitAliases())
	for _, alias := range correction.Aliases {
		destinationHeld[PerformerIDProvider(alias.Namespace)+"\x00"+alias.ExternalID] = aliasKey
	}
	for _, observation := range correction.Contradicting {
		fold, blocked, err := database.planRehomeContradictionTx(ctx, tx, source, destination, observation,
			casts[observation.SceneID], held, destinationHeld, aliasKey)
		if err != nil {
			return err
		}
		if blocked {
			correction.Proposal = "scene_evidence_disagrees"
			correction.Credits, correction.FoldedContradictions, correction.SceneSuppressions = nil, nil, nil
			return nil
		}
		if fold != nil {
			correction.Credits = append(correction.Credits, fold.Credits...)
			correction.FoldedContradictions = append(correction.FoldedContradictions, fold.Agreeing...)
			correction.SceneSuppressions = append(correction.SceneSuppressions, fold.SceneSuppressions...)
		}
	}
	var removed int64
	for _, observation := range transferredScenes {
		changes, retained, err := database.planPerformerCreditTransferTx(ctx, tx, correction.SourceID, correction.DestinationID,
			observation.SceneID, casts[observation.SceneID], held, destinationHeld, aliasKey)
		if err != nil {
			return err
		}
		if retained {
			correction.RetainedCredits = append(correction.RetainedCredits, observation)
			linked, err := database.sceneLinkedTx(ctx, tx, observation.SceneID, correction.DestinationID)
			if err != nil {
				return err
			}
			if !linked {
				correction.SceneSuppressions = append(correction.SceneSuppressions, rehomeSceneSuppressions(
					observation.SceneID, correction.SourceID, correction.DestinationID, casts[observation.SceneID], destinationHeld, aliasKey)...)
			}
		}
		for _, change := range changes {
			if change.EntityID == correction.SourceID && change.Before.Position != nil && change.After.Position == nil {
				removed++
			}
		}
		correction.Credits = append(correction.Credits, changes...)
	}
	correction.RetireSource = len(source.splitAliases()) == len(correction.Aliases) && source.scenes == removed
	return nil
}

// A conflicting scene keeps its StashDB credit. If the destination already
// has a stray credit, the scene rule must be able to fold it before moving the ID.
func (database *Database) planRehomeContradictionTx(ctx context.Context, tx *sql.Tx, source, destination performerProfile,
	observation performerRehomeScene, casts []performerCastObservation, sourceHeld, destinationHeld splitHeldIDs,
	movedAlias string) (*PerformerIdentityCorrection, bool, error) {
	scene := observation.SceneID
	both, err := database.sceneRuleDoubleCreditTx(ctx, tx, scene, source.entity.ID, destination.entity.ID)
	if err != nil {
		return nil, false, err
	}
	match := performerSceneMatch{scene: scene, source: destination, destination: source}
	for _, cast := range casts {
		if IsStashDBNamespace(cast.providerKey) {
			if len(cast.heldIDs(destinationHeld)) > 0 {
				return nil, both, nil
			}
			if len(cast.heldIDs(sourceHeld)) > 0 {
				match.stashClaims = append(match.stashClaims, cast.claimID)
			}
		} else if len(cast.heldIDs(destinationHeld)) > 0 {
			match.nonStashCasts = append(match.nonStashCasts, cast)
		}
	}
	if len(match.stashClaims) == 0 {
		return nil, both, nil
	}
	if !both {
		linked, err := database.sceneLinkedTx(ctx, tx, scene, source.entity.ID)
		if err != nil || !linked {
			return nil, false, err
		}
		return &PerformerIdentityCorrection{SceneSuppressions: rehomeSceneSuppressions(
			scene, source.entity.ID, destination.entity.ID, casts, destinationHeld, movedAlias)}, false, nil
	}
	fold, err := database.planPerformerSceneFoldTx(ctx, tx, match)
	return fold, fold == nil, err
}

// The moved ID cannot publish a second credit where the source was kept.
// A cast that names another ID already held by the destination can still link it.
func rehomeSceneSuppressions(scene, source, destination string, casts []performerCastObservation,
	destinationHeld splitHeldIDs, movedAlias string) []performerSceneSuppression {
	var suppressions []performerSceneSuppression
	for _, cast := range casts {
		if ids := cast.heldIDs(destinationHeld); len(ids) == 1 && ids[0] == movedAlias {
			suppressions = append(suppressions, performerSceneSuppression{
				SceneID: scene, ProviderID: cast.providerID, EntityID: destination, RetainedEntityID: source,
			})
		}
	}
	return suppressions
}

func (database *Database) planPerformerCreditTransferTx(ctx context.Context, tx *sql.Tx, source, destination, scene string,
	casts []performerCastObservation, sourceHeld, destinationHeld splitHeldIDs, movedAlias string) ([]performerCreditChange, bool, error) {
	return database.planPerformerCreditMoveTx(ctx, tx, source, destination, scene, casts, sourceHeld, destinationHeld, movedAlias, false)
}

func (database *Database) planPerformerCreditMoveTx(ctx context.Context, tx *sql.Tx, source, destination, scene string,
	casts []performerCastObservation, sourceHeld, destinationHeld splitHeldIDs, movedAlias string, moveIndependentCredit bool) ([]performerCreditChange, bool, error) {
	original, err := database.performerCreditTx(ctx, tx, scene, source)
	if err != nil {
		return nil, false, err
	}
	receiving, err := database.performerCreditTx(ctx, tx, scene, destination)
	if err != nil {
		return nil, false, err
	}
	manual, err := database.manualSceneLinkTx(ctx, tx, source, scene)
	if err != nil {
		return nil, false, err
	}
	sourceAfter := performerCreditState{Position: original.Position}
	destinationAfter := performerCreditState{Position: receiving.Position, Owners: slices.Clone(receiving.Owners)}
	canRemove := !manual
	for _, cast := range casts {
		if !cast.valid {
			continue
		}
		if slices.ContainsFunc(cast.heldIDs(sourceHeld), func(id string) bool { return id != movedAlias }) {
			canRemove = false
			if original.Position != nil {
				sourceAfter.Owners = append(sourceAfter.Owners, activePerformerCreditOwner(original, cast))
			}
		}
		if len(cast.heldIDs(destinationHeld)) > 0 {
			owner := activePerformerCreditOwner(receiving, cast)
			destinationAfter.Owners = slices.DeleteFunc(destinationAfter.Owners, func(existing performerCreditOwner) bool {
				return existing.ProviderID == owner.ProviderID
			})
			destinationAfter.Owners = append(destinationAfter.Owners, owner)
		}
	}
	for _, owner := range original.Owners {
		if slices.ContainsFunc(sourceAfter.Owners, func(existing performerCreditOwner) bool { return existing.ProviderID == owner.ProviderID }) {
			continue
		}
		if slices.ContainsFunc(casts, func(cast performerCastObservation) bool { return cast.valid && cast.providerID == owner.ProviderID }) {
			owner.Active = false
		}
		canRemove = canRemove && !owner.Active
		sourceAfter.Owners = append(sourceAfter.Owners, owner)
	}
	// If the source still needs this credit, preserve the scene's cast and
	// ownership. Moving the ID cannot establish a second credit there.
	if original.Position != nil && !canRemove && !moveIndependentCredit {
		return nil, true, nil
	}
	if canRemove {
		sourceAfter = performerCreditState{}
	}
	if destinationAfter.Position == nil {
		if original.Position != nil {
			destinationAfter.Position = original.Position
		} else {
			destinationAfter.Position = new(int)
			if err := tx.QueryRowContext(ctx, database.bind(`SELECT COALESCE(MAX(position), -1) + 1
				FROM scene_entity_relationships WHERE scene_id = ?`), scene).Scan(destinationAfter.Position); err != nil {
				return nil, false, err
			}
		}
	}
	changes := []performerCreditChange{}
	for _, change := range []performerCreditChange{
		{SceneID: scene, EntityID: source, Before: original, After: sourceAfter},
		{SceneID: scene, EntityID: destination, Before: receiving, After: destinationAfter},
	} {
		slices.SortFunc(change.After.Owners, func(a, b performerCreditOwner) int { return strings.Compare(a.ProviderID, b.ProviderID) })
		if !change.Before.equal(change.After) {
			changes = append(changes, change)
		}
	}
	return changes, false, nil
}

const performerRehomeMergeReason = "automatic: source emptied by provider-ID rehome"

func (database *Database) applyPerformerCorrectionTx(ctx context.Context, tx *sql.Tx, libraryID string,
	correction PerformerIdentityCorrection, now time.Time) (string, error) {
	if err := database.lockContentCategoryKeysTx(ctx, tx, sortedUniqueStrings([]string{correction.SourceID, correction.DestinationID})); err != nil {
		return "", err
	}
	if err := database.movePerformerCorrectionClaimsTx(ctx, tx, correction, correction.SourceID, correction.DestinationID); err != nil {
		return "", err
	}
	// The destination holds the moved IDs now: take their moves off every other card that names a
	// record no longer holding them, before a retiring merge rewrites the source's cards onto it.
	if err := database.prunePerformerRehomesTx(ctx, tx, libraryID, correction.Aliases, func(move PerformerIdentityCorrection) bool {
		return move.SourceID == correction.DestinationID || rehomeMovesPair(move, correction.SourceID, correction.DestinationID)
	}, now); err != nil {
		return "", err
	}
	if err := database.detachStalePerformerIDsTx(ctx, tx, libraryID, correction.SourceID, correction.StaleIDs); err != nil {
		return "", err
	}
	for _, change := range correction.Credits {
		if err := database.writePerformerCreditTx(ctx, tx, change.SceneID, change.EntityID, change.After); err != nil {
			return "", err
		}
	}
	evidence, err := json.Marshal(correction)
	if err != nil {
		return "", err
	}
	var mergeEventID string
	if correction.RetireSource {
		if err := database.mergeCatalogEntitiesWithEvidenceTx(ctx, tx, correction.DestinationID, correction.SourceID,
			performerRehomeMergeReason, string(evidence)); err != nil {
			return "", err
		}
		if err := tx.QueryRowContext(ctx, database.bind(`SELECT id FROM catalog_entity_merge_events WHERE source_id = ?
			AND destination_id = ? AND reversed_at = '' ORDER BY occurred_at DESC, id DESC LIMIT 1`),
			correction.SourceID, correction.DestinationID).Scan(&mergeEventID); err != nil {
			return "", err
		}
	}
	id, err := newUUIDv7()
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO performer_identity_corrections
		(id, library_id, source_id, destination_id, merge_event_id, evidence_json, occurred_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`), id, libraryID, correction.SourceID, correction.DestinationID,
		mergeEventID, string(evidence), formatTime(now)); err != nil {
		return "", fmt.Errorf("record performer identity correction: %w", err)
	}
	for _, suppression := range correction.SceneSuppressions {
		if err := database.insertPerformerSceneSuppressionTx(ctx, tx, libraryID, storedPerformerSceneSuppression{performerSceneSuppression: suppression, CorrectionID: id}); err != nil {
			return "", fmt.Errorf("record corrected performer scene credit: %w", err)
		}
	}
	if err := database.closeSceneRuleProposalsTx(ctx, tx, libraryID, correction.ClosedProposals, now); err != nil {
		return "", err
	}
	if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.entities",
		entityIdentityEvent("performer_identity_correction", correction.DestinationID, correction.SourceID)); err != nil {
		return "", err
	}
	if len(correction.Aliases) > 0 {
		if err := database.queuePerformerIdentityChecksTx(ctx, tx, now, correction.DestinationID); err != nil {
			return "", err
		}
	}
	return id, nil
}

func (database *Database) movePerformerCorrectionClaimsTx(ctx context.Context, tx *sql.Tx, correction PerformerIdentityCorrection,
	from, to string) error {
	for _, alias := range correction.Aliases {
		result, err := tx.ExecContext(ctx, database.bind(`UPDATE catalog_entity_aliases SET entity_id = ?
			WHERE entity_id = ? AND namespace = ? AND external_id = ?`), to, from, alias.Namespace, alias.ExternalID)
		if err != nil {
			return fmt.Errorf("move performer provider ID: %w", err)
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return fmt.Errorf("performer provider ID %s:%s is no longer on %s", alias.Namespace, alias.ExternalID, from)
		}
	}
	for _, claim := range correction.Claims {
		result, err := tx.ExecContext(ctx, database.bind(`UPDATE relational_metadata_claims SET entity_id = ?
			WHERE id = ? AND entity_id = ?`), to, claim, from)
		if err != nil {
			return fmt.Errorf("move performer provider claim: %w", err)
		}
		if count, err := result.RowsAffected(); correction.OperatorReview != nil && (err != nil || count != 1) {
			return ErrMetadataMatchStale
		}
	}
	return nil
}

// reconcilePerformerCorrectionsTx commits at most one movement per identity step. A move
// changes the evidence for later IDs and must end the step, just like a whole-record merge.
func (database *Database) reconcilePerformerCorrectionsTx(ctx context.Context, tx *sql.Tx, libraryID, current string,
	corrections []PerformerIdentityCorrection, decided map[string]bool, outcome *PerformerIdentityOutcome,
	now time.Time) (string, bool, error) {
	proposals := map[[2]string][]PerformerIdentityCorrection{}
	for _, correction := range corrections {
		first, second := correction.SourceID, correction.DestinationID
		decided[first+"\x00"+second], decided[second+"\x00"+first] = true, true
		if correction.Proposal == "operator_separated" {
			continue
		}
		if correction.Proposal != "" {
			pair := [2]string{first, second}
			proposals[pair] = append(proposals[pair], correction)
			continue
		}
		if _, err := database.applyPerformerCorrectionTx(ctx, tx, libraryID, correction, now); err != nil {
			return current, false, err
		}
		outcome.Rehomed = append(outcome.Rehomed, correction)
		if correction.RetireSource {
			outcome.Merged = append(outcome.Merged, PerformerIdentityMerge{SurvivorID: second, SourceID: first})
			if current == first {
				current = second
			}
		}
		if err := database.settlePerformerRehomeProposalTx(ctx, tx, first, second, now); err != nil {
			return current, false, err
		}
		return current, true, nil
	}
	pairs := slices.SortedFunc(maps.Keys(proposals), func(a, b [2]string) int {
		if order := strings.Compare(a[0], b[0]); order != 0 {
			return order
		}
		return strings.Compare(a[1], b[1])
	})
	for _, pair := range pairs {
		if err := database.proposePerformerRehomesTx(ctx, tx, proposals[pair], now); err != nil {
			return current, false, err
		}
		outcome.Proposed = append(outcome.Proposed, PerformerIdentityPair{EntityID: pair[0], OtherID: pair[1]})
	}
	return current, false, nil
}

func (database *Database) proposePerformerRehomesTx(ctx context.Context, tx *sql.Tx,
	corrections []PerformerIdentityCorrection, now time.Time) error {
	first, err := database.performerProfileTx(ctx, tx, corrections[0].SourceID)
	if err != nil {
		return err
	}
	second, err := database.performerProfileTx(ctx, tx, corrections[0].DestinationID)
	if err != nil {
		return err
	}
	evidence := performerIdentityEvidence{Rule: performerRehomeRule, LocalEntityIDs: []string{first.entity.ID, second.entity.ID},
		Rehomes: corrections}
	if evidence.RehomeInputs, _, err = database.performerRehomeInputsTx(ctx, tx, first.entity.LibraryID, evidence); err != nil {
		return err
	}
	if slices.ContainsFunc(corrections, func(c PerformerIdentityCorrection) bool {
		return c.Proposal == performerIdentityAmbiguousStashDB
	}) {
		evidence.Contradictions = []string{performerIdentityAmbiguousStashDB}
	}
	for _, profile := range []performerProfile{first, second} {
		evidence.Entities = append(evidence.Entities, performerIdentityEntityRef{ID: profile.entity.ID, Name: profile.entity.Name,
			Namespaces: slices.Sorted(maps.Keys(profile.namespaces))})
	}
	return database.proposePerformerIdentityTx(ctx, tx, first, second, evidence, now)
}

// prunePerformerCheckRehomesTx tidies Match Review after the source's complete identity check
// proposed the moves of its IDs (corrections, every destination of each): a card that moves one of
// those IDs on any other pair is out of date and loses that move (prunePerformerRehomesTx). A
// check given only some destinations (a destination filter) must not call it.
func (database *Database) prunePerformerCheckRehomesTx(ctx context.Context, tx *sql.Tx, libraryID string,
	corrections []PerformerIdentityCorrection, now time.Time) error {
	var ids []catalogMergeAlias
	for _, correction := range corrections {
		if correction.Proposal != "" && correction.Proposal != "operator_separated" {
			ids = append(ids, correction.Aliases...)
		}
	}
	return database.prunePerformerRehomesTx(ctx, tx, libraryID, ids, func(move PerformerIdentityCorrection) bool {
		return slices.ContainsFunc(corrections, func(correction PerformerIdentityCorrection) bool {
			return rehomeMovesPair(move, correction.SourceID, correction.DestinationID)
		})
	}, now)
}

// settlePerformerRehomeProposalTx settles the pair's pending provider ID move after an automatic
// move between the two records. A move on it whose ID is on its destination now, or that an
// administrator moved elsewhere, is settled; any other (a move undone before, which waits for Move
// ID, or one the check only proposed) stays on the pending card, and the card is matched only when
// none is left.
func (database *Database) settlePerformerRehomeProposalTx(ctx context.Context, tx *sql.Tx, source, destination string, now time.Time) error {
	first, second := min(source, destination), max(source, destination)
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT id, library_id, evidence_json FROM metadata_provider_match_candidates
		WHERE entity_id = ? AND external_id = ? AND review_status = ? AND velvet_try_jsonb(evidence_json) ->> 'rule' = ?
		ORDER BY id`+database.metadataMatchWriteLock()), first, MetadataMatchKindPerformerIdentity+":"+second,
		MetadataMatchPending, performerRehomeRule)
	if err != nil {
		return fmt.Errorf("settle a provider ID move: %w", err)
	}
	type card struct{ id, library, encoded string }
	var cards []card
	for rows.Next() {
		var row card
		if err := rows.Scan(&row.id, &row.library, &row.encoded); err != nil {
			_ = rows.Close()
			return err
		}
		cards = append(cards, row)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, row := range cards {
		var evidence performerIdentityEvidence
		var left []PerformerIdentityCorrection
		if json.Unmarshal([]byte(row.encoded), &evidence) == nil {
			for _, move := range evidence.Rehomes {
				if len(move.Aliases) == 0 {
					continue
				}
				holder, err := database.providerIDHolderTx(ctx, tx, row.library, move.Aliases[0])
				if err != nil {
					return err
				}
				if holder == move.DestinationID {
					continue
				}
				operatorMoved, err := database.operatorMovedPerformerIDTx(ctx, tx, row.library, move.Aliases[0])
				if err != nil {
					return err
				}
				if !operatorMoved {
					left = append(left, move)
				}
			}
		}
		if len(left) == 0 {
			if _, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_provider_match_candidates
				SET review_status = ?, reviewed_by = 'system', reviewed_at = ?, updated_at = ? WHERE id = ?`),
				MetadataMatchMatched, formatTime(now), formatTime(now), row.id); err != nil {
				return fmt.Errorf("settle a provider ID move: %w", err)
			}
			continue
		}
		if len(left) == len(evidence.Rehomes) {
			continue
		}
		evidence.Rehomes = left
		if !slices.ContainsFunc(left, func(move PerformerIdentityCorrection) bool {
			return move.Proposal == performerIdentityAmbiguousStashDB
		}) {
			evidence.Contradictions = slices.DeleteFunc(evidence.Contradictions, func(code string) bool {
				return code == performerIdentityAmbiguousStashDB
			})
		}
		if evidence.RehomeInputs, _, err = database.performerRehomeInputsTx(ctx, tx, row.library, evidence); err != nil &&
			!errors.Is(err, ErrMetadataClaimInvalid) {
			return err
		}
		encoded, err := json.Marshal(evidence)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_provider_match_candidates SET evidence_json = ?,
			updated_at = ? WHERE id = ?`), string(encoded), formatTime(now), row.id); err != nil {
			return fmt.Errorf("keep a provider ID move pending: %w", err)
		}
	}
	return nil
}

// UndoPerformerIdentityCorrection reverses the named event. A retired source uses the normal
// unmerge so the record is restored before its ID and credits are put back.
func (database *Database) UndoPerformerIdentityCorrection(ctx context.Context, libraryID, eventID string) error {
	var mergeID, destination string
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT merge_event_id, destination_id
		FROM performer_identity_corrections WHERE library_id = ? AND id = ? AND reversed_at = ''`), libraryID, eventID).
		Scan(&mergeID, &destination); err != nil {
		return fmt.Errorf("find performer identity correction: %w", err)
	}
	if mergeID != "" {
		_, err := database.unmergeCatalogEntity(ctx, destination, mergeID)
		return err
	}
	return database.performerIdentityStep(ctx, nil, func(tx *sql.Tx) error {
		if err := database.lockLibraryIdentitiesTx(ctx, tx, libraryID); err != nil {
			return err
		}
		var evidence string
		if err := tx.QueryRowContext(ctx, database.bind(`SELECT evidence_json FROM performer_identity_corrections
			WHERE library_id = ? AND id = ? AND reversed_at = ''`), libraryID, eventID).Scan(&evidence); err != nil {
			return fmt.Errorf("read performer identity correction: %w", err)
		}
		return database.reversePerformerCorrectionTx(ctx, tx, eventID, evidence, time.Now().UTC())
	})
}

func (database *Database) reverseMergedPerformerCorrectionTx(ctx context.Context, tx *sql.Tx, mergeID string, now time.Time) error {
	var id, evidence string
	err := tx.QueryRowContext(ctx, database.bind(`SELECT id, evidence_json FROM performer_identity_corrections
		WHERE merge_event_id = ? AND reversed_at = ''`), mergeID).Scan(&id, &evidence)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return database.reversePerformerCorrectionTx(ctx, tx, id, evidence, now)
}

func (database *Database) reversePerformerCorrectionTx(ctx context.Context, tx *sql.Tx, eventID, evidence string, now time.Time) error {
	var correction PerformerIdentityCorrection
	if err := json.Unmarshal([]byte(evidence), &correction); err != nil {
		return err
	}
	if correction.Rule == performerSceneCreditRule {
		return database.undoPerformerSceneFoldTx(ctx, tx, eventID, correction, now)
	}
	if err := database.lockContentCategoryKeysTx(ctx, tx, sortedUniqueStrings([]string{correction.SourceID, correction.DestinationID})); err != nil {
		return err
	}
	for _, id := range []string{correction.SourceID, correction.DestinationID} {
		if _, err := database.getCatalogEntityTx(ctx, tx, id); err != nil {
			// A performer merged onward since the correction: name the merge to undo first, as unmerge does.
			if errors.Is(err, ErrCatalogEntityNotFound) {
				if library, libraryErr := database.catalogEntityLibraryWith(ctx, tx, id); libraryErr == nil {
					if survivor, mergedErr := database.resolveMergedCatalogEntityWith(ctx, tx, library, id); mergedErr == nil {
						return &CatalogUnmergeOrderError{DestinationID: id, SurvivorID: survivor}
					}
				}
			}
			return fmt.Errorf("find performer to reverse identity correction: %w", err)
		}
	}
	for _, change := range correction.Credits {
		live, err := database.performerCreditTx(ctx, tx, change.SceneID, change.EntityID)
		if err != nil {
			return err
		}
		rejected, err := database.performerCreditRejectedTx(ctx, tx, change.SceneID, change.EntityID, change.EntityID)
		if err != nil {
			return err
		}
		manual, err := database.manualSceneLinkTx(ctx, tx, change.EntityID, change.SceneID)
		if err != nil {
			return err
		}
		if !live.equal(change.After) || rejected || (manual && change.Before.Position == nil) {
			// Also reached after unmerging a merge recorded before merges kept credit positions and
			// ownership times: the restored credit cannot match exactly, so undo refuses and writes nothing.
			return fmt.Errorf("performer credit %s on scene %s no longer matches the correction (edited since, or restored by "+
				"unmerging an older merge that did not record credit details); undo refused and nothing was changed",
				change.EntityID, change.SceneID)
		}
	}
	if err := database.movePerformerCorrectionClaimsTx(ctx, tx, correction, correction.DestinationID, correction.SourceID); err != nil {
		return err
	}
	for _, stale := range correction.StaleIDs {
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO catalog_entity_aliases
			(library_id, namespace, external_id, entity_id, created_at)
			SELECT library_id, ?, ?, id, ? FROM catalog_entities WHERE id = ?`),
			stale.Namespace, stale.ExternalID, stale.CreatedAt, correction.SourceID); err != nil {
			return fmt.Errorf("restore stale provider ID: %w", err)
		}
	}
	for _, change := range correction.Credits {
		if err := database.writePerformerCreditTx(ctx, tx, change.SceneID, change.EntityID, change.Before); err != nil {
			return err
		}
	}
	if err := database.restorePerformerMoveReviewTx(ctx, tx, correction.OperatorReview); err != nil {
		return err
	}
	if correction.OperatorReview != nil {
		// The record the IDs went back to is checked again; the undone move is not chosen
		// automatically, but proposed (performerRehomeUndone), so the check only refreshes Match
		// Review and the pair's card offers Move ID for it again.
		if err := database.queuePerformerIdentityChecksTx(ctx, tx, now, correction.SourceID, correction.DestinationID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM performer_scene_credit_suppressions WHERE correction_id = ?`),
		eventID); err != nil {
		return fmt.Errorf("remove corrected performer scene credit: %w", err)
	}
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE performer_identity_corrections SET reversed_at = ? WHERE id = ?`),
		formatTime(now), eventID); err != nil {
		return err
	}
	return database.enqueueCatalogChangedTx(ctx, tx, "catalog.entities",
		entityIdentityEvent("performer_identity_undo", correction.DestinationID, correction.SourceID))
}

func (database *Database) performerPairHasCorrectionTx(ctx context.Context, tx *sql.Tx, libraryID, first, second string) (bool, error) {
	var found bool
	err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM performer_identity_corrections
		WHERE library_id = ? AND ((source_id = ? AND destination_id = ?) OR (source_id = ? AND destination_id = ?))
		AND (evidence_json::jsonb -> 'aliases') IS NOT NULL)`), libraryID, first, second, second, first).Scan(&found)
	return found, err
}
