package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

const performerOperatorMoveRule = "operator_provider_id_move"

// performerMoveReview preserves the pending card a Move ID decided, for correction undo: every
// correction the click applied carries it. Evidence is the card as it was when clicked; Settled is
// the card the click left pending with the IDs it did not move, or empty when it settled the card
// as matched.
type performerMoveReview struct {
	ID, ReviewedBy string
	ReviewedAt     *time.Time
	UpdatedAt      time.Time
	Evidence       string `json:",omitempty"`
	Settled        string `json:",omitempty"`
}

func (database *Database) performerRehomeInputsTx(ctx context.Context, tx *sql.Tx, library string,
	evidence performerIdentityEvidence) (string, map[string][]performerCastObservation, error) {
	if len(evidence.LocalEntityIDs) != 2 || len(evidence.Rehomes) == 0 {
		return "", nil, ErrMetadataClaimInvalid
	}
	first, second := evidence.LocalEntityIDs[0], evidence.LocalEntityIDs[1]
	digest, err := database.performerIdentityInputPartDigest(ctx, tx, "rehome", `
		SELECT to_jsonb(e)::text FROM catalog_entities e WHERE id IN (?, ?)
		UNION ALL SELECT to_jsonb(a)::text FROM catalog_entity_aliases a WHERE entity_id IN (?, ?)
		UNION ALL SELECT to_jsonb(c)::text FROM relational_metadata_claims c WHERE entity_id IN (?, ?)
		UNION ALL SELECT to_jsonb(o)::text FROM metadata_overrides o WHERE entity_id IN (?, ?)`,
		first, second, first, second, first, second, first, second)
	if err != nil {
		return "", nil, err
	}
	source, destination := evidence.Rehomes[0].SourceID, evidence.Rehomes[0].DestinationID
	if source == destination || !slices.Contains(evidence.LocalEntityIDs, source) || !slices.Contains(evidence.LocalEntityIDs, destination) {
		return "", nil, ErrMetadataClaimInvalid
	}
	var aliases []catalogMergeAlias
	for _, move := range evidence.Rehomes {
		if move.SourceID != source || move.DestinationID != destination || len(move.Aliases) == 0 {
			return "", nil, ErrMetadataClaimInvalid
		}
		if IsStashDBNamespace(move.Aliases[0].Namespace) {
			return "", nil, ErrMetadataClaimInvalid
		}
		aliases = append(aliases, move.Aliases[0])
	}
	casts, err := database.providerIDMoveCastsTx(ctx, tx, library, aliases)
	if err != nil {
		return "", nil, err
	}
	hash := sha256.New()
	hash.Write([]byte(digest))
	for _, scene := range slices.Sorted(maps.Keys(casts)) {
		hash.Write(mustMetadataJSON(scene))
		for _, cast := range casts[scene] {
			hash.Write(mustMetadataJSON([]any{cast.claimID, cast.providerID, cast.providerKey, cast.observedAt, cast.valid, cast.credits}))
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), casts, nil
}

// providerIDMoveCastsTx reads, by scene, the casts of every scene whose cast credits one of the
// provider IDs given in its own namespace.
func (database *Database) providerIDMoveCastsTx(ctx context.Context, tx *sql.Tx, library string,
	aliases []catalogMergeAlias) (map[string][]performerCastObservation, error) {
	casts := map[string][]performerCastObservation{}
	for _, alias := range aliases {
		matches, err := database.providerIDCastObservationsTx(ctx, tx, library, alias)
		if err != nil {
			return nil, err
		}
		held := newSplitHeldIDs([]splitAlias{{namespace: alias.Namespace, externalID: alias.ExternalID}})
		for scene, observations := range matches {
			if slices.ContainsFunc(observations, func(cast performerCastObservation) bool {
				return cast.matchesNamespace(alias.Namespace) && len(cast.heldIDs(held)) > 0
			}) {
				casts[scene] = observations
			}
		}
	}
	return casts, nil
}

// decidePerformerRehomeTx applies an administrator's Move ID from the library as it is when the
// button is pressed, and only what the card showed. Merges, unmerges and other moves change which
// record holds an ID and where its scene evidence points, so the card's stored correction and
// fingerprint (rehomeInputs) are a record of what Match Review showed, not a precondition. The card's
// destination is the record the operator approved: one merged into another record since the card
// was written (the merge's remap rewrote the card onto the survivor and recorded it in
// retargetedFrom, or the record is gone) is a different record, even when the merge gave the
// survivor the destination's StashDB ID and scene credits, so the card is out of date. For each
// provider ID on the card:
//   - the record holding it now is the move's source (a merge, unmerge or split may have moved it);
//   - the move is derived again by the identity check's own planning (performerRehomesForTx): a
//     StashDB ID is never moved, an ID an administrator already moved is not moved again, and the
//     scene evidence must still name the destination. A pair kept apart (not the same) is refused.
//     A name-only split's hold (splitEventIds) stops only automatic moves, so it does not refuse
//     this one, and a move undone before may be chosen again.
//
// What is still valid is applied as a reversible operator move from each holder; every correction
// carries the card as it was, so undoing any of them puts it back. The card is settled as matched
// only when every ID on it is on the destination now or was moved elsewhere by an administrator.
// Any other ID stays on the pending card, which loses only the moves applied; its holder is checked
// again and the decision reports the card out of date (errSceneLinkStale commits the moves). A card
// with nothing valid left is closed: its split event IDs stay as a name-only suggestion, its
// records are checked again, and the decision reports it out of date once.
//
// A click that names what Match Review showed (shown) is refused before anything else when the
// card names another destination now, or, when shown lists them, other provider IDs: a re-check
// may have rewritten the card since the page was fetched. Nothing is written but a check of the
// records holding the card's IDs, and the card stays as it is, so the page shows it on refetch.
func (database *Database) decidePerformerRehomeTx(ctx context.Context, tx *sql.Tx, item MetadataMatchCandidate, actor string,
	shown *PerformerProposalShown) (string, error) {
	var evidence performerIdentityEvidence
	if json.Unmarshal(item.EvidenceJSON, &evidence) != nil {
		return "", ErrMetadataClaimInvalid
	}
	if !item.Available || item.Status != MetadataMatchPending || evidence.Rule != performerRehomeRule {
		// A later check took the card's last move off, or it was decided: what Match Review showed is
		// out of date.
		return "", ErrMetadataMatchStale
	}
	var ids []catalogMergeAlias
	for _, move := range evidence.Rehomes {
		if move.DestinationID != evidence.Rehomes[0].DestinationID {
			return "", ErrMetadataClaimInvalid
		}
		for _, alias := range move.Aliases {
			if IsStashDBNamespace(alias.Namespace) {
				return "", ErrMetadataClaimInvalid
			}
			if !slices.Contains(ids, alias) {
				ids = append(ids, alias)
			}
		}
	}
	if len(ids) == 0 {
		return "", ErrMetadataClaimInvalid
	}
	now := time.Now().UTC()
	destinationID := evidence.Rehomes[0].DestinationID
	if shown != nil && !shown.matches(destinationID, performerRehomeShownIDs(evidence)) {
		if err := database.queueRehomeHolderChecksTx(ctx, tx, item.LibraryID, []performerIdentityEvidence{evidence}, now); err != nil {
			return "", err
		}
		return "", errSceneLinkStale
	}
	if len(evidence.RetargetedFrom) > 0 {
		return database.closeOutOfDatePerformerRehomeTx(ctx, tx, item, evidence, now)
	}
	resolved, err := database.resolveMergedCatalogEntityTx(ctx, tx, item.LibraryID, destinationID)
	if errors.Is(err, ErrCatalogEntityNotFound) || err == nil && resolved != destinationID {
		return database.closeOutOfDatePerformerRehomeTx(ctx, tx, item, evidence, now)
	}
	if err != nil {
		return "", err
	}
	destination, err := database.performerProfileTx(ctx, tx, destinationID)
	if err != nil {
		return "", err
	}
	// An ID the card shows staying with the profile it matches is not moved; one the library as it
	// is now keeps there is found by operatorPerformerRehomeTx (performer_rehome_stays.go).
	_, staying := performerRehomeStaying(evidence)
	var stayed []catalogMergeAlias
	byHolder := map[string][]catalogMergeAlias{}
	arrived := true
	for _, alias := range ids {
		holder, err := database.providerIDHolderTx(ctx, tx, item.LibraryID, alias)
		if err != nil {
			return "", err
		}
		arrived = arrived && holder == destinationID
		if holder != "" && holder != destinationID {
			if staying[alias] {
				stayed = append(stayed, alias)
				continue
			}
			byHolder[holder] = append(byHolder[holder], alias)
		}
	}
	if arrived {
		return database.recordPerformerIdentityReviewTx(ctx, tx, item, MetadataMatchMatched, actor, performerOperatorMoveRule, now)
	}
	review := &performerMoveReview{ID: item.ID, ReviewedBy: item.ReviewedBy, ReviewedAt: item.ReviewedAt,
		UpdatedAt: item.UpdatedAt, Evidence: string(item.EvidenceJSON)}
	holders := slices.Sorted(maps.Keys(byHolder))
	var first *PerformerIdentityCorrection
	for len(holders) > 0 && first == nil {
		var kept []catalogMergeAlias
		if first, kept, err = database.operatorPerformerRehomeTx(ctx, tx, item.LibraryID, holders[0], destination,
			byHolder[holders[0]]); err != nil {
			return "", err
		}
		stayed = append(stayed, kept...)
		holders = holders[1:]
	}
	if first == nil {
		if len(stayed) > 0 {
			// Nothing is written: the card stays as it is, explaining why its IDs stay.
			return "", &PerformerProviderIDsStayError{Stayed: performerRehomeListedIDs(evidence, stayed)}
		}
		return database.closeOutOfDatePerformerRehomeTx(ctx, tx, item, evidence, now)
	}
	// Settle the card before any move: a move prunes the pending cards of the IDs it moves, and
	// must not prune this one (undoing a move puts it back as it was).
	status, err := database.recordPerformerIdentityReviewTx(ctx, tx, item, MetadataMatchMatched, actor, performerOperatorMoveRule, now)
	if err != nil {
		return "", err
	}
	type appliedMove struct {
		id         string
		correction PerformerIdentityCorrection
	}
	var applied []appliedMove
	moved := map[catalogMergeAlias]bool{}
	apply := func(correction PerformerIdentityCorrection) error {
		correction.OperatorReview = review
		id, err := database.applyPerformerCorrectionTx(ctx, tx, item.LibraryID, correction, now)
		if err != nil {
			return err
		}
		applied = append(applied, appliedMove{id, correction})
		for _, alias := range correction.Aliases {
			moved[alias] = true
		}
		return nil
	}
	if err := apply(*first); err != nil {
		return "", err
	}
	// Each further holder is planned after the moves before it, which may share its scenes.
	for _, holder := range holders {
		correction, kept, err := database.operatorPerformerRehomeTx(ctx, tx, item.LibraryID, holder, destination, byHolder[holder])
		if err != nil {
			return "", err
		}
		stayed = append(stayed, kept...)
		if correction == nil {
			continue
		}
		if err := apply(*correction); err != nil {
			return "", err
		}
	}
	// An ID not moved is settled only when it is on the destination or an administrator moved it
	// elsewhere; any other stays on the card.
	var left []catalogMergeAlias
	for _, alias := range ids {
		if moved[alias] {
			continue
		}
		holder, err := database.providerIDHolderTx(ctx, tx, item.LibraryID, alias)
		if err != nil {
			return "", err
		}
		if holder == destinationID {
			continue
		}
		operatorMoved, err := database.operatorMovedPerformerIDTx(ctx, tx, item.LibraryID, alias)
		if err != nil {
			return "", err
		}
		if !operatorMoved {
			left = append(left, alias)
		}
	}
	if len(left) == 0 {
		return status, nil
	}
	remaining := evidence
	remaining.Rehomes = slices.DeleteFunc(slices.Clone(evidence.Rehomes), func(move PerformerIdentityCorrection) bool {
		return !slices.ContainsFunc(move.Aliases, func(alias catalogMergeAlias) bool { return slices.Contains(left, alias) })
	})
	if remaining.RehomeInputs, _, err = database.performerRehomeInputsTx(ctx, tx, item.LibraryID, remaining); err != nil &&
		!errors.Is(err, ErrMetadataClaimInvalid) {
		return "", err
	}
	encoded, err := json.Marshal(remaining)
	if err != nil {
		return "", err
	}
	review.Settled = string(encoded)
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_provider_match_candidates SET review_status = ?,
		reviewed_by = ?, reviewed_at = ?, updated_at = ?, evidence_json = ? WHERE id = ?`), MetadataMatchPending,
		item.ReviewedBy, nullableTime(item.ReviewedAt), formatTime(now), review.Settled, item.ID); err != nil {
		return "", fmt.Errorf("keep a provider ID move pending: %w", err)
	}
	for _, move := range applied {
		correction, err := json.Marshal(move.correction)
		if err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE performer_identity_corrections SET evidence_json = ? WHERE id = ?`),
			string(correction), move.id); err != nil {
			return "", fmt.Errorf("record a provider ID move review: %w", err)
		}
	}
	if err := database.queueRehomeHolderChecksTx(ctx, tx, item.LibraryID, []performerIdentityEvidence{remaining}, now); err != nil {
		return "", err
	}
	if len(stayed) > 0 {
		// The other IDs moved and are kept; the answer names the ones that stayed.
		return "", &PerformerProviderIDsStayError{Stayed: performerRehomeListedIDs(evidence, stayed),
			Moved: performerRehomeListedIDs(evidence, slices.Collect(maps.Keys(moved))), committed: true}
	}
	return "", errSceneLinkStale
}

// performerRehomeShownIDs are the provider IDs Match Review lists for a Move ID card, one per move
// (performerProposalFromItem); a move's further aliases are spellings of the same ID.
func performerRehomeShownIDs(evidence performerIdentityEvidence) []PerformerProposalProviderID {
	var ids []PerformerProposalProviderID
	for _, move := range evidence.Rehomes {
		if len(move.Aliases) == 0 {
			continue
		}
		id := PerformerProposalProviderID{Namespace: move.Aliases[0].Namespace, ExternalID: move.Aliases[0].ExternalID}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// matches reports whether the card as it is now is the one Match Review showed: the same
// destination, when sent, and the same set of provider IDs, when sent.
func (shown PerformerProposalShown) matches(destinationID string, ids []PerformerProposalProviderID) bool {
	if shown.DestinationID != "" && shown.DestinationID != destinationID {
		return false
	}
	if shown.ProviderIDs == nil {
		return true
	}
	for _, id := range shown.ProviderIDs {
		if !slices.Contains(ids, id) {
			return false
		}
	}
	for _, id := range ids {
		if !slices.Contains(shown.ProviderIDs, id) {
			return false
		}
	}
	return true
}

// providerIDHolderTx is the record holding the provider ID in the library, or "" when none does.
func (database *Database) providerIDHolderTx(ctx context.Context, tx *sql.Tx, libraryID string, alias catalogMergeAlias) (string, error) {
	var holder string
	err := tx.QueryRowContext(ctx, database.bind(`SELECT entity_id FROM catalog_entity_aliases
		WHERE library_id = ? AND namespace = ? AND external_id = ?`), libraryID, alias.Namespace,
		alias.ExternalID).Scan(&holder)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("find the holder of a moving provider ID: %w", err)
	}
	return holder, nil
}

// operatorPerformerRehomeTx is the operator move of the IDs given from the record holding them to
// the destination, when the library as it is now still supports it, or nil (decidePerformerRehomeTx).
// Each ID is decided on its own: one whose own profile keeps it with its holder (profile verdict
// stays) is not moved, and is returned in stayed.
func (database *Database) operatorPerformerRehomeTx(ctx context.Context, tx *sql.Tx, libraryID, holderID string,
	destination performerProfile, ids []catalogMergeAlias) (_ *PerformerIdentityCorrection, stayed []catalogMergeAlias, _ error) {
	source, derived, err := database.performerRehomesAtClickTx(ctx, tx, holderID, destination.entity.ID, ids)
	if err != nil || derived == nil {
		return nil, nil, err
	}
	correction := PerformerIdentityCorrection{
		SourceID: holderID, SourceName: source.entity.Name, DestinationID: destination.entity.ID,
		DestinationName: destination.entity.Name, Rule: performerOperatorMoveRule,
	}
	var moving []splitAlias
	var castAliases []catalogMergeAlias
	for _, proposed := range derived {
		// An undone move (performerRehomeUndone) may be chosen again.
		if proposed.ProfileVerdict == PerformerRehomeProfileStays {
			stayed = append(stayed, proposed.Aliases...)
			continue
		}
		correction.Agreeing = append(correction.Agreeing, proposed.Agreeing...)
		correction.Contradicting = append(correction.Contradicting, proposed.Contradicting...)
		correction.Unconfirmed = append(correction.Unconfirmed, proposed.Unconfirmed...)
		correction.Disagreeing = append(correction.Disagreeing, proposed.Disagreeing...)
		castAliases = append(castAliases, proposed.Aliases[0])
		for _, alias := range proposed.Aliases {
			if !slices.Contains(correction.Aliases, alias) {
				correction.Aliases = append(correction.Aliases, alias)
				moving = append(moving, splitAlias{namespace: alias.Namespace, externalID: alias.ExternalID})
			}
		}
	}
	if len(correction.Aliases) == 0 {
		return nil, stayed, nil
	}
	casts, err := database.providerIDMoveCastsTx(ctx, tx, libraryID, castAliases)
	if err != nil {
		return nil, nil, err
	}
	sourceHeld := newSplitHeldIDs(source.splitAliases())
	moved := newSplitHeldIDs(moving)
	destinationHeld := newSplitHeldIDs(destination.splitAliases())
	claims, err := database.splitClaimsTx(ctx, tx, holderID, sourceHeld)
	if err != nil {
		return nil, nil, err
	}
	for _, claim := range claims {
		if slices.ContainsFunc(moving, func(alias splitAlias) bool { return alias.key() == claim.belongs }) {
			correction.Claims = append(correction.Claims, claim.id)
		}
	}
	for key, alias := range moved {
		delete(sourceHeld, key)
		destinationHeld[key] = alias
	}
	for _, scene := range slices.Sorted(maps.Keys(casts)) {
		rejected, err := database.performerCreditRejectedTx(ctx, tx, scene, holderID, destination.entity.ID)
		if err != nil {
			return nil, nil, err
		}
		if rejected {
			observation := performerRehomeScene{SceneID: scene}
			for _, cast := range casts[scene] {
				observation.ClaimIDs = append(observation.ClaimIDs, cast.claimID)
			}
			correction.RetainedCredits = append(correction.RetainedCredits, observation)
			continue
		}
		changes, _, err := database.planPerformerCreditMoveTx(ctx, tx, holderID, destination.entity.ID, scene,
			casts[scene], sourceHeld, destinationHeld, "", true)
		if err != nil {
			return nil, nil, err
		}
		correction.Credits = append(correction.Credits, changes...)
	}
	return &correction, stayed, nil
}

// performerRehomesAtClickTx is the identity check's own planning (performerRehomesForTx) of the
// moves of ids from the record holding them to the destination, as the library is when an
// administrator decides a card: Move ID applies what it still supports, and not-same is refused
// when an ID of it stays (performer_rehome_stays.go). It is nil when the pair is kept apart.
func (database *Database) performerRehomesAtClickTx(ctx context.Context, tx *sql.Tx, holderID, destinationID string,
	ids []catalogMergeAlias) (performerProfile, []PerformerIdentityCorrection, error) {
	separated, err := database.performerPairSeparatedForTx(ctx, tx, holderID, destinationID, false, "")
	if err != nil || separated {
		return performerProfile{}, nil, err
	}
	source, err := database.performerProfileTx(ctx, tx, holderID)
	if err != nil {
		return performerProfile{}, nil, err
	}
	derived, err := database.performerRehomesForTx(ctx, tx, source, "", true)
	if err != nil {
		return performerProfile{}, nil, err
	}
	matching := []PerformerIdentityCorrection{}
	for _, proposed := range derived {
		if proposed.DestinationID == destinationID && slices.ContainsFunc(proposed.Aliases, func(alias catalogMergeAlias) bool {
			return slices.Contains(ids, alias)
		}) {
			matching = append(matching, proposed)
		}
	}
	return source, matching, nil
}

// closeOutOfDatePerformerRehomeTx closes a provider ID move with nothing valid left: its split
// event IDs stay as the name-only suggestion holding its pair, or it goes; its records and the
// holders of its IDs are checked again, and the decision reports it out of date.
func (database *Database) closeOutOfDatePerformerRehomeTx(ctx context.Context, tx *sql.Tx, item MetadataMatchCandidate,
	evidence performerIdentityEvidence, now time.Time) (string, error) {
	if err := database.queueRehomeHolderChecksTx(ctx, tx, item.LibraryID, []performerIdentityEvidence{evidence}, now); err != nil {
		return "", err
	}
	statement, args := `DELETE FROM metadata_provider_match_candidates WHERE id = ?`, []any{item.ID}
	if events, _ := nameOnlySplitEvents(string(item.EvidenceJSON)); len(events) > 0 {
		statement = `UPDATE metadata_provider_match_candidates SET evidence_json = ?, updated_at = ? WHERE id = ?`
		args = []any{nameOnlyHoldEvidence(string(item.EvidenceJSON), events), formatTime(now), item.ID}
	}
	if _, err := tx.ExecContext(ctx, database.bind(statement), args...); err != nil {
		return "", fmt.Errorf("close an out-of-date provider ID move: %w", err)
	}
	return "", errSceneLinkStale
}

// restorePerformerMoveReviewTx puts the card a Move ID decided back as it was when clicked, for
// undoing any correction the click applied: when the card is as the click left it (matched, or
// pending with the IDs it did not move), or already back as it was because a sibling move was
// undone. A card a later identity check changed is left as that check wrote it, never overwritten
// with an older one, and the undo still puts the IDs back; the undo queues a check of its records
// (reversePerformerCorrectionTx), which proposes the moves again from the library as it is.
func (database *Database) restorePerformerMoveReviewTx(ctx context.Context, tx *sql.Tx, review *performerMoveReview) error {
	if review == nil {
		return nil
	}
	statement := `UPDATE metadata_provider_match_candidates
		SET review_status = ?, reviewed_by = ?, reviewed_at = ?, updated_at = ? WHERE id = ? AND review_status = ?`
	args := []any{MetadataMatchPending, review.ReviewedBy, nullableTime(review.ReviewedAt), formatTime(review.UpdatedAt),
		review.ID, MetadataMatchMatched}
	if review.Evidence != "" {
		settledStatus, settled := MetadataMatchMatched, review.Settled
		if settled != "" {
			settledStatus = MetadataMatchPending
		} else {
			settled = review.Evidence
		}
		statement = `UPDATE metadata_provider_match_candidates
			SET review_status = ?, reviewed_by = ?, reviewed_at = ?, updated_at = ?, evidence_json = ?
			WHERE id = ? AND ((review_status = ? AND evidence_json = ?) OR (review_status = ? AND evidence_json = ?
			AND reviewed_by = ? AND updated_at = ?))`
		args = []any{MetadataMatchPending, review.ReviewedBy, nullableTime(review.ReviewedAt), formatTime(review.UpdatedAt),
			review.Evidence, review.ID, settledStatus, settled, MetadataMatchPending, review.Evidence, review.ReviewedBy,
			formatTime(review.UpdatedAt)}
	}
	result, err := tx.ExecContext(ctx, database.bind(statement), args...)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); review.Evidence == "" && (err != nil || count != 1) {
		return errors.New("performer move review changed since the decision")
	}
	return err
}

func (database *Database) operatorMovedPerformerIDTx(ctx context.Context, tx *sql.Tx, library string,
	alias catalogMergeAlias) (bool, error) {
	var moved bool
	err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM performer_identity_corrections
		WHERE library_id = ? AND reversed_at = '' AND evidence_json::jsonb ->> 'rule' = ?
		AND evidence_json::jsonb -> 'aliases' @> CAST(? AS jsonb))`),
		library, performerOperatorMoveRule, string(mustMetadataJSON([]catalogMergeAlias{alias}))).Scan(&moved)
	return moved, err
}

func (database *Database) operatorMovedPerformerCastTx(ctx context.Context, tx *sql.Tx, library string,
	aliases []splitAlias, casts []performerCastObservation) (bool, error) {
	held := newSplitHeldIDs(aliases)
	for _, cast := range casts {
		credited := cast.heldIDs(held)
		for _, alias := range aliases {
			if !cast.matchesNamespace(alias.namespace) {
				continue
			}
			key, _ := held.find(alias.namespace, alias.externalID)
			if !slices.Contains(credited, key) {
				continue
			}
			moved, err := database.operatorMovedPerformerIDTx(ctx, tx, library,
				catalogMergeAlias{Namespace: alias.namespace, ExternalID: alias.externalID})
			if err != nil || moved {
				return moved, err
			}
		}
	}
	return false, nil
}
