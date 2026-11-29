package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/namekey"
)

const (
	performerSceneCreditRule     = "stashdb_scene_credit"
	performerSceneRuleResolution = "resolved_by_scene_rule"
)

// performerSceneSuppression redirects one provider's returned performer to the
// retained credit without changing either performer's provider IDs.
type performerSceneSuppression struct {
	SceneID          string `json:"sceneId"`
	ProviderID       string `json:"providerId"`
	EntityID         string `json:"entityId"`
	RetainedEntityID string `json:"retainedEntityId"`
}

// The scene rule corrects the displayed credit. Both cast observations and
// the provider IDs that they name remain with their original records.
type performerSceneMatch struct {
	scene, nameKey      string
	source, destination performerProfile
	nonStashCasts       []performerCastObservation
	stashClaims         []string
	ambiguous           bool
}

// Restrict the cast walk to scenes with both kinds of observations. The
// shared reader selects only the latest unexpired observation for each provider.
func performerSceneCastQuery(now time.Time, libraryID, target string) (string, []any) {
	unexpired, expiryArgs := unexpiredClaimSQL(sceneProviderClaimExpiry, "p", "c", now)
	if target != "" {
		// Keep the cast lookup correlated with each of the performer's scene
		// links so this check never walks the library's cast history.
		query := `SELECT link.scene_id, c.provider_id, p.provider_key, c.id, c.value_json, c.observed_at
			FROM scene_entity_relationships link
			JOIN scenes s ON s.id = link.scene_id AND s.library_id = ?
			CROSS JOIN LATERAL (
				SELECT DISTINCT ON (c.provider_id) c.provider_id, c.id, c.value_json, c.observed_at
				FROM scene_provider_metadata_claims c
				WHERE c.scene_id = link.scene_id AND c.field_name = 'performers'
				ORDER BY c.provider_id, ` + observedOrderSQL("c.observed_at") + ` DESC, c.id DESC
			) c
			JOIN metadata_providers p ON p.id = c.provider_id AND p.library_id = s.library_id
			WHERE ` + unexpired + ` AND link.entity_id = ? ORDER BY link.scene_id, c.provider_id`
		args := append([]any{libraryID}, expiryArgs...)
		return query, append(args, target)
	}
	scenes := `SELECT DISTINCT c.scene_id FROM metadata_providers p
		JOIN scene_provider_metadata_claims c ON c.provider_id = p.id AND c.field_name = 'performers'
		JOIN scenes s ON s.id = c.scene_id
		WHERE p.library_id = ? AND s.library_id = p.library_id
		AND p.provider_key <> ? AND p.provider_key NOT LIKE ?
		AND EXISTS (SELECT 1 FROM scene_provider_metadata_claims other
			JOIN metadata_providers stash ON stash.id = other.provider_id
			WHERE other.scene_id = c.scene_id AND other.field_name = 'performers'
			AND (stash.provider_key = ? OR stash.provider_key LIKE ?))`
	args := []any{libraryID, strictIDProvider, stashDBImportNamespacePrefix + "%", strictIDProvider, stashDBImportNamespacePrefix + "%"}
	return performerCastQuery(scenes, unexpired), append(args, expiryArgs...)
}

func (database *Database) performerSceneMatchesTx(ctx context.Context, tx *sql.Tx, libraryID, target string) ([]performerSceneMatch, error) {
	query, args := performerSceneCastQuery(database.claimResolutionNow(), libraryID, target)
	casts, err := database.readPerformerCastQueryTx(ctx, tx, query, args...)
	if err != nil {
		return nil, err
	}
	return database.matchPerformerSceneCastsTx(ctx, tx, libraryID, target, casts)
}

func (database *Database) matchPerformerSceneCastsTx(ctx context.Context, tx *sql.Tx, libraryID, target string,
	casts map[string][]performerCastObservation) ([]performerSceneMatch, error) {
	profiles := map[string]performerProfile{}
	owners := map[[2]string]string{}
	var matches []performerSceneMatch
	for _, scene := range slices.Sorted(maps.Keys(casts)) {
		stashDB, other := false, false
		for _, cast := range casts[scene] {
			if IsStashDBNamespace(cast.providerKey) {
				stashDB = true
			} else {
				other = true
			}
		}
		if !stashDB || !other {
			continue
		}
		people, unknownStashNames, err := database.performerScenePeopleTx(ctx, tx, libraryID, casts[scene], profiles, owners)
		if err != nil {
			return nil, err
		}
		matches = append(matches, performerSceneCastMatches(scene, target, people, unknownStashNames)...)
	}
	return matches, nil
}

// Resolve cast IDs through their current aliases. Superseded StashDB IDs
// remain aliases of the surviving performer after a confirmed upstream merge.
func (database *Database) performerScenePeopleTx(ctx context.Context, tx *sql.Tx, libraryID string,
	casts []performerCastObservation, profiles map[string]performerProfile, owners map[[2]string]string) (
	map[string]*performerScenePerson, []string, error) {
	people := map[string]*performerScenePerson{}
	var unknownStashNames []string
	for _, cast := range casts {
		for _, credit := range cast.credits {
			stashDB := IsStashDBNamespace(cast.providerKey)
			if credit.ID == "" || !cast.matchesNamespace(credit.Namespace) {
				continue
			}
			key := [2]string{PerformerIDProvider(credit.Namespace), credit.ID}
			id, found := owners[key]
			if !found {
				var err error
				id, err = database.providerIDOwnerTx(ctx, tx, libraryID, credit.Namespace, credit.ID)
				if err != nil {
					return nil, nil, err
				}
				owners[key] = id
			}
			name := namekey.Key(credit.Name)
			if id == "" {
				if stashDB && name != "" {
					unknownStashNames = append(unknownStashNames, name)
				}
				continue
			}
			person := people[id]
			if person == nil {
				profile, found := profiles[id]
				if !found {
					var err error
					profile, err = database.performerProfileTx(ctx, tx, id)
					if err != nil {
						return nil, nil, err
					}
					profiles[id] = profile
				}
				person = &performerScenePerson{profile: profile, names: map[string]bool{},
					stashNames: map[string]bool{}, stashAliases: map[string]bool{}}
				people[id] = person
			}
			if stashDB {
				if name != "" {
					person.stashNames[name] = true
				}
				person.hasCastAliases = person.hasCastAliases || len(credit.Aliases) > 0
				for _, alias := range decodeAKAs(string(credit.Aliases)) {
					person.stashAliases[namekey.Key(alias)] = true
				}
				person.stashClaims = append(person.stashClaims, cast.claimID)
				if person.stashIDs == nil {
					person.stashIDs = map[string]bool{}
				}
				person.stashIDs[credit.ID] = true
			} else {
				if name != "" {
					person.names[name] = true
				}
				if !slices.ContainsFunc(person.nonStashCasts, func(other performerCastObservation) bool { return other.claimID == cast.claimID }) {
					person.nonStashCasts = append(person.nonStashCasts, cast)
				}
			}
		}
	}
	for _, person := range people {
		// Cast spellings are current scene evidence. Use profile names and
		// aliases only for the details that the cast did not return.
		entityName := namekey.Key(person.profile.entity.Name)
		if len(person.names) == 0 {
			person.names[entityName] = true
		}
		if len(person.stashNames) == 0 {
			maps.Copy(person.stashNames, person.profile.stashNames)
			person.stashNames[entityName] = true
		}
		if !person.hasCastAliases {
			maps.Copy(person.stashAliases, person.profile.stashAliases)
		}
	}
	return people, unknownStashNames, nil
}

type performerScenePerson struct {
	profile                  performerProfile
	names                    map[string]bool
	stashNames, stashAliases map[string]bool
	hasCastAliases           bool
	stashClaims              []string
	stashIDs                 map[string]bool
	nonStashCasts            []performerCastObservation
}

func performerSceneCastMatches(scene, target string, people map[string]*performerScenePerson, unknownStashNames []string) []performerSceneMatch {
	var matches []performerSceneMatch
	ids := slices.Sorted(maps.Keys(people))
	for _, sourceID := range ids {
		source := people[sourceID]
		if len(source.nonStashCasts) == 0 {
			continue
		}
		var candidates []performerSceneMatch
		for _, destinationID := range ids {
			destination := people[destinationID]
			if destinationID == sourceID || len(destination.stashClaims) == 0 {
				continue
			}
			var matchedKey, weakAlias string
			for _, key := range slices.Sorted(maps.Keys(source.names)) {
				if key == "" {
					continue
				}
				if destination.stashNames[key] {
					matchedKey = key
					break
				}
				if destination.stashAliases[key] {
					// A second provider's cast can corroborate a one-word alias.
					independent := slices.ContainsFunc(source.nonStashCasts[1:], func(cast performerCastObservation) bool {
						return PerformerIDProvider(cast.providerKey) != PerformerIDProvider(source.nonStashCasts[0].providerKey)
					})
					if strings.Contains(key, " ") || independent {
						matchedKey = key
					} else {
						weakAlias = key
					}
				}
			}
			if matchedKey != "" || weakAlias != "" {
				candidates = append(candidates, performerSceneMatch{scene: scene, nameKey: matchedKey,
					source: source.profile, destination: destination.profile, nonStashCasts: source.nonStashCasts,
					stashClaims: sortedUniqueStrings(destination.stashClaims),
					ambiguous:   matchedKey == "" || len(destination.stashIDs) > 1})
			}

		}
		for _, candidate := range candidates {
			if target == "" || target == sourceID || target == candidate.destination.entity.ID {
				candidate.ambiguous = candidate.ambiguous || len(source.stashClaims) > 0 || len(candidates) > 1 ||
					slices.ContainsFunc(unknownStashNames, func(key string) bool { return source.names[key] })
				matches = append(matches, candidate)
			}
		}
	}
	return matches
}

func (database *Database) planPerformerSceneFoldTx(ctx context.Context, tx *sql.Tx, match performerSceneMatch) (*PerformerIdentityCorrection, error) {
	if match.ambiguous {
		return nil, nil
	}
	from, to, scene, library := match.source.entity.ID, match.destination.entity.ID, match.scene, match.source.entity.LibraryID
	losing, err := database.performerCreditTx(ctx, tx, scene, from)
	if err != nil || losing.Position == nil {
		return nil, err
	}
	winning, err := database.performerCreditTx(ctx, tx, scene, to)
	if err != nil || winning.Position == nil {
		return nil, err
	}
	for _, id := range []string{from, to} {
		manual, err := database.manualSceneLinkTx(ctx, tx, id, scene)
		if err != nil || manual {
			return nil, err
		}
	}
	rejected, err := database.performerCreditRejectedTx(ctx, tx, scene, from, to)
	if err != nil || rejected {
		return nil, err
	}
	moved, err := database.operatorMovedPerformerCastTx(ctx, tx, library, match.source.splitAliases(), match.nonStashCasts)
	if err != nil || moved {
		return nil, err
	}
	separated, err := database.performerPairSeparatedForTx(ctx, tx, from, to, true, scene)
	if err != nil || separated {
		return nil, err
	}
	losingAfter := performerCreditState{Owners: slices.Clone(losing.Owners)}
	winningAfter := performerCreditState{Position: winning.Position, Owners: slices.Clone(winning.Owners)}
	claims := slices.Clone(match.stashClaims)
	for i, owner := range losing.Owners {
		if !owner.Active {
			continue
		}
		index := slices.IndexFunc(match.nonStashCasts, func(cast performerCastObservation) bool { return cast.providerID == owner.ProviderID })
		if index < 0 {
			// An active owner without supporting non-StashDB cast evidence
			// may still own this credit independently.
			return nil, nil
		}
		claims = append(claims, match.nonStashCasts[index].claimID)
		losingAfter.Owners[i].Active = false
		old := slices.IndexFunc(winningAfter.Owners, func(other performerCreditOwner) bool { return other.ProviderID == owner.ProviderID })
		if old >= 0 {
			winningAfter.Owners[old].Active = true
		} else {
			winningAfter.Owners = append(winningAfter.Owners, owner)
		}
	}
	if len(claims) == len(match.stashClaims) {
		return nil, nil
	}
	for _, cast := range match.nonStashCasts {
		claims = append(claims, cast.claimID)
	}
	claims = sortedUniqueStrings(claims)
	reversed, err := database.performerSceneFoldReversedTx(ctx, tx, library, scene, from, to, claims)
	if err != nil || reversed {
		return nil, err
	}
	slices.SortFunc(winningAfter.Owners, func(a, b performerCreditOwner) int { return strings.Compare(a.ProviderID, b.ProviderID) })
	correction := &PerformerIdentityCorrection{SourceID: from, SourceName: match.source.entity.Name,
		DestinationID: to, DestinationName: match.destination.entity.Name, Rule: performerSceneCreditRule,
		Agreeing: []performerRehomeScene{{SceneID: scene, ClaimIDs: claims, NameKey: match.nameKey}},
		Credits: []performerCreditChange{
			{SceneID: scene, EntityID: from, Before: losing, After: losingAfter},
			{SceneID: scene, EntityID: to, Before: winning, After: winningAfter},
		}}
	for _, cast := range match.nonStashCasts {
		correction.SceneSuppressions = append(correction.SceneSuppressions, performerSceneSuppression{
			SceneID: scene, ProviderID: cast.providerID, EntityID: from, RetainedEntityID: to,
		})
	}
	return correction, nil
}

// An undo declines the decision on this cast evidence. A later, different
// cast can support a new correction; refreshing the same claim cannot.
func (database *Database) performerSceneFoldReversedTx(ctx context.Context, tx *sql.Tx,
	library, scene, from, to string, claims []string) (bool, error) {
	var reversed bool
	err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM performer_identity_corrections c
		CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN c.evidence_json::jsonb ->> 'rule' = ?
			THEN c.evidence_json::jsonb -> 'agreeing' ELSE c.evidence_json::jsonb -> 'foldedContradictions' END) decision
		LEFT JOIN scene_identity_merges merged ON merged.source_scene_id = decision ->> 'sceneId'
		WHERE c.library_id = ? AND c.reversed_at <> '' AND (
			(c.evidence_json::jsonb ->> 'rule' = ? AND ((c.source_id = ? AND c.destination_id = ?)
				OR (c.evidence_json::jsonb ->> 'sourceId' = ? AND c.evidence_json::jsonb ->> 'destinationId' = ?)))
			OR (c.source_id = ? AND c.destination_id = ?))
		AND (COALESCE(merged.canonical_scene_id, decision ->> 'sceneId') = ? OR c.evidence_json::jsonb ->> 'sceneUndoId' = ?)
		AND decision -> 'claimIds' = CAST(? AS jsonb))`), performerSceneCreditRule, library, performerSceneCreditRule,
		from, to, from, to, to, from, scene, scene, string(mustMetadataJSON(claims))).Scan(&reversed)
	return reversed, err
}

func (database *Database) preparePerformerSceneFoldTx(ctx context.Context, tx *sql.Tx, match performerSceneMatch) (*PerformerIdentityCorrection, error) {
	correction, err := database.planPerformerSceneFoldTx(ctx, tx, match)
	if err != nil || correction == nil {
		return correction, err
	}
	correction.ClosedProposals, err = database.planSceneRuleProposalClosuresTx(ctx, tx, match.source.entity.LibraryID, correction)
	return correction, err
}

func (database *Database) reconcilePerformerSceneFoldTx(ctx context.Context, tx *sql.Tx, profile performerProfile,
	decided map[string]bool, outcome *PerformerIdentityOutcome, now time.Time) (string, bool, error) {
	current, library := profile.entity.ID, profile.entity.LibraryID
	matches, err := database.performerSceneMatchesTx(ctx, tx, library, current)
	if err != nil {
		return current, false, err
	}
	var reverse []PerformerIdentityCorrection
	rechecked := map[string]bool{}
	for _, match := range matches {
		from := match.source.entity.ID
		if from != current && !rechecked[from] {
			// Either participant may be checked first. Give an ID-wide
			// automatic re-home precedence over the scene correction.
			rechecked[from] = true
			rehomes, err := database.performerRehomesTx(ctx, tx, match.source, current)
			if err != nil {
				return current, false, err
			}
			for _, rehome := range rehomes {
				if rehome.Proposal == "" {
					return database.reconcilePerformerCorrectionsTx(ctx, tx, library, current,
						[]PerformerIdentityCorrection{rehome}, decided, outcome, now)
				}
				reverse = append(reverse, rehome)
			}
		}
		correction, err := database.preparePerformerSceneFoldTx(ctx, tx, match)
		if err != nil {
			return current, false, err
		}
		if correction == nil {
			continue
		}
		if _, err := database.applyPerformerCorrectionTx(ctx, tx, library, *correction, now); err != nil {
			return current, false, err
		}
		outcome.SceneFolds = append(outcome.SceneFolds, *correction)
		return current, true, nil
	}
	return database.reconcilePerformerCorrectionsTx(ctx, tx, library, current, reverse, decided, outcome, now)
}

// performerSceneFoldsCoverPairTx reports whether the pair has a fold and every
// currently shared scene was folded. An undone fold still covers that scene so
// its restored credit alone cannot cause a whole-record merge.
func (database *Database) performerSceneFoldsCoverPairTx(ctx context.Context, tx *sql.Tx, library, first, second string) (bool, error) {
	var covered bool
	err := tx.QueryRowContext(ctx, database.bind(`WITH folded AS (
		SELECT evidence_json::jsonb -> 'agreeing' -> 0 ->> 'sceneId' AS scene_id
		FROM performer_identity_corrections WHERE library_id = ?
		AND ((source_id = ? AND destination_id = ?) OR (source_id = ? AND destination_id = ?))
		AND evidence_json::jsonb ->> 'rule' = ?
	)
	SELECT EXISTS (SELECT 1 FROM folded) AND NOT EXISTS (
		SELECT 1 FROM scene_entity_relationships first_link
		JOIN scene_entity_relationships second_link ON second_link.scene_id = first_link.scene_id
		WHERE first_link.entity_id = ? AND second_link.entity_id = ?
		AND NOT EXISTS (SELECT 1 FROM folded WHERE folded.scene_id = first_link.scene_id)
	)`), library, first, second, second, first, performerSceneCreditRule, first, second).Scan(&covered)
	if err != nil {
		return false, fmt.Errorf("check whether scene folds cover the shared scenes: %w", err)
	}
	return covered, nil
}

// sceneFoldsCoverRehomesTx tests the scenes that support the proposed
// destination. An opposing or unconfirmed scene does not back the proposal.
func (database *Database) sceneFoldsCoverRehomesTx(ctx context.Context, tx *sql.Tx, library string,
	rehomes []PerformerIdentityCorrection, folding *PerformerIdentityCorrection) (bool, error) {
	if len(rehomes) == 0 {
		return false, nil
	}
	for _, rehome := range rehomes {
		// A conflict elsewhere can make the ID ambiguous while each scene
		// still has one clear credit. A contested slot on the same scene
		// remains open, as does older ambiguous evidence without that detail.
		if len(rehome.Agreeing) == 0 ||
			slices.ContainsFunc(rehome.Contradicting, func(scene performerRehomeScene) bool { return scene.Competing }) ||
			(rehome.Proposal == performerIdentityAmbiguousStashDB && len(rehome.Disagreeing) > 0) {
			return false, nil
		}
		var foldingScene string
		if folding != nil && folding.SourceID == rehome.SourceID && folding.DestinationID == rehome.DestinationID {
			foldingScene = folding.Agreeing[0].SceneID
		}
		var recorded string
		err := tx.QueryRowContext(ctx, database.bind(`SELECT COALESCE(json_agg(evidence_json::jsonb -> 'agreeing' -> 0 ->> 'sceneId')::text, '[]')
			FROM performer_identity_corrections correction WHERE library_id = ? AND source_id = ? AND destination_id = ?
			AND reversed_at = '' AND evidence_json::jsonb ->> 'rule' = ?
			AND NOT EXISTS (SELECT 1 FROM scene_entity_relationships link WHERE link.entity_id = correction.source_id
				AND link.scene_id = correction.evidence_json::jsonb -> 'agreeing' -> 0 ->> 'sceneId')
			AND EXISTS (SELECT 1 FROM scene_entity_relationships link WHERE link.entity_id = correction.destination_id
				AND link.scene_id = correction.evidence_json::jsonb -> 'agreeing' -> 0 ->> 'sceneId')`),
			library, rehome.SourceID, rehome.DestinationID, performerSceneCreditRule).Scan(&recorded)
		if err != nil {
			return false, err
		}
		var scenes []string
		if err := json.Unmarshal([]byte(recorded), &scenes); err != nil {
			return false, err
		}
		if slices.ContainsFunc(rehome.Agreeing, func(evidence performerRehomeScene) bool {
			return evidence.SceneID != foldingScene && !slices.Contains(scenes, evidence.SceneID)
		}) {
			return false, nil
		}
	}
	return true, nil
}

func (database *Database) sceneRulePairProposalsTx(ctx context.Context, tx *sql.Tx, library, from, to, status string) ([]MetadataMatchCandidate, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT `+metadataMatchColumns+` FROM metadata_provider_match_candidates
		WHERE library_id = ? AND entity_id = ? AND external_id = ? AND match_kind = ? AND review_status = ?
		AND evidence_json::jsonb ->> 'rule' = ? ORDER BY id`+database.metadataMatchWriteLock()),
		library, min(from, to), MetadataMatchKindPerformerIdentity+":"+max(from, to), MetadataMatchKindPerformerIdentity, status, performerRehomeRule)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []MetadataMatchCandidate
	for rows.Next() {
		var item MetadataMatchCandidate
		if err := scanMetadataMatchCandidate(rows, &item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (database *Database) planSceneRuleProposalClosuresTx(ctx context.Context, tx *sql.Tx, library string,
	correction *PerformerIdentityCorrection) ([]string, error) {
	items, err := database.sceneRulePairProposalsTx(ctx, tx, library, correction.SourceID, correction.DestinationID, MetadataMatchPending)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, item := range items {
		var evidence performerIdentityEvidence
		if err := json.Unmarshal(item.EvidenceJSON, &evidence); err != nil {
			return nil, err
		}
		if len(evidence.SplitEventIDs) > 0 {
			// A move carrying a name-only split's ID holds the pair for an administrator
			// (nameOnlyProposalWaitingTx). The fold settles which record the scene credits, not
			// whether the two are one performer, so the item stays pending, as a merge collapsing
			// suggestions keeps the richer item pending with the IDs; there is no second row to
			// carry the hold (one item per provider and pair). Undoing the fold leaves it as it is.
			continue
		}
		covered, err := database.sceneFoldsCoverRehomesTx(ctx, tx, library, evidence.Rehomes, correction)
		if err != nil {
			return nil, err
		}
		if covered {
			ids = append(ids, item.ID)
		}
	}
	return ids, nil
}

func (database *Database) closeSceneRuleProposalsTx(ctx context.Context, tx *sql.Tx, library string, ids []string, now time.Time) error {
	for _, id := range ids {
		var item MetadataMatchCandidate
		err := scanMetadataMatchCandidate(tx.QueryRowContext(ctx, database.bind(`SELECT `+metadataMatchColumns+`
			FROM metadata_provider_match_candidates WHERE id = ? AND library_id = ? AND review_status = ?`+database.metadataMatchWriteLock()),
			id, library, MetadataMatchPending), &item)
		if err != nil {
			return fmt.Errorf("read proposal to resolve by scene rule: %w", err)
		}
		var evidence performerIdentityEvidence
		if err := json.Unmarshal(item.EvidenceJSON, &evidence); err != nil {
			return err
		}
		if len(evidence.SplitEventIDs) > 0 {
			// The pair became held after the fold was planned: the hold stands.
			continue
		}
		evidence.Resolution = performerSceneRuleResolution
		item.EvidenceJSON = mustMetadataJSON(evidence)
		if _, err := database.recordPerformerIdentityReviewTx(ctx, tx, item, MetadataMatchMatched, "system",
			performerSceneRuleResolution, now); err != nil {
			return err
		}
	}
	return nil
}

func (database *Database) reopenSceneRuleProposalsTx(ctx context.Context, tx *sql.Tx, correction PerformerIdentityCorrection, now time.Time) error {
	var library string
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT library_id FROM catalog_entities WHERE id = ?`), correction.SourceID).Scan(&library); err != nil {
		return err
	}
	items, err := database.sceneRulePairProposalsTx(ctx, tx, library, correction.SourceID, correction.DestinationID, MetadataMatchMatched)
	if err != nil {
		return err
	}
	for _, item := range items {
		var evidence performerIdentityEvidence
		if err := json.Unmarshal(item.EvidenceJSON, &evidence); err != nil {
			return err
		}
		if evidence.Resolution != performerSceneRuleResolution || item.ReviewedBy != "system" {
			continue
		}
		covered, err := database.sceneFoldsCoverRehomesTx(ctx, tx, library, evidence.Rehomes, nil)
		if err != nil {
			return err
		}
		if !covered {
			evidence.Resolution = ""
			if _, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_provider_match_candidates
				SET review_status = ?, reviewed_by = '', reviewed_at = NULL, updated_at = ?, evidence_json = ? WHERE id = ?`),
				MetadataMatchPending, formatTime(now), string(mustMetadataJSON(evidence)), item.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
