package storage

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// "Seen" on a stays card. A provider ID move card whose every ID stays with its
// current record (profile verdict stays, performer_rehome_stays.go) has no decision to make:
// Move ID would move nothing and not-same is refused. An administrator can mark it seen, which
// records, per pair the card shows (the provider ID, its current record and the proposed one),
// a fingerprint of the evidence the card showed, who and when. The card then leaves the pending
// list and its counts while that evidence is unchanged, and comes back by itself when it changes.
//
// It is a review acknowledgement only: it never moves, detaches or merges anything, is never
// read by the identity check or any decision, and is never identity evidence.

// performerStaysSeenVersion is mixed into every fingerprint: a change to what it covers changes
// every fingerprint, so a card acknowledged under the old rule comes back.
const performerStaysSeenVersion = "stays-seen/1"

// staysSeenPair is one acknowledged pair of a stays card.
type staysSeenPair struct {
	Namespace, ExternalID, SourceID, DestinationID string
}

// performerStaysMoveFingerprint is the fingerprint of what the card shows of one move: the ID,
// both records, the verdict and the profile lines behind it, the scenes counted in each bucket and
// whether it was undone before. Claim IDs are left out: a provider refresh renews them without
// changing anything the card shows.
func performerStaysMoveFingerprint(move PerformerIdentityCorrection) string {
	sceneIDs := func(scenes ...[]performerRehomeScene) []string {
		ids := []string{}
		for _, list := range scenes {
			for _, scene := range list {
				ids = append(ids, scene.SceneID)
			}
		}
		slices.Sort(ids)
		return slices.Compact(ids)
	}
	evidence := slices.Clone(move.ProfileEvidence)
	slices.SortFunc(evidence, func(a, b PerformerRehomeProfileEvidence) int {
		return cmp.Or(strings.Compare(a.Record, b.Record), strings.Compare(a.Field, b.Field),
			strings.Compare(a.Value, b.Value), strings.Compare(a.Other, b.Other))
	})
	alias := move.Aliases[0]
	shown := []any{performerStaysSeenVersion, alias.Namespace, alias.ExternalID, move.SourceID, move.DestinationID,
		move.ProfileVerdict, evidence, sceneIDs(move.Agreeing), sceneIDs(move.Disagreeing, move.Contradicting),
		sceneIDs(move.Contradicting), sceneIDs(move.Unconfirmed), move.Undone}
	sum := sha256.Sum256(mustMetadataJSON(shown))
	return fmt.Sprintf("%x", sum)
}

// performerStaysCard is, for a provider ID move card whose every ID stays, its pairs with each
// one's fingerprint and the card's fingerprint (over all of them); ok is false for any other card.
func performerStaysCard(evidence performerIdentityEvidence) (pairs map[staysSeenPair]string, card string, ok bool) {
	if evidence.Rule != performerRehomeRule || len(evidence.Rehomes) == 0 {
		return nil, "", false
	}
	pairs = map[staysSeenPair]string{}
	for _, move := range evidence.Rehomes {
		if move.ProfileVerdict != PerformerRehomeProfileStays || len(move.Aliases) == 0 {
			return nil, "", false
		}
		alias := move.Aliases[0]
		pairs[staysSeenPair{Namespace: alias.Namespace, ExternalID: alias.ExternalID, SourceID: move.SourceID,
			DestinationID: move.DestinationID}] = performerStaysMoveFingerprint(move)
	}
	keys := make([]staysSeenPair, 0, len(pairs))
	for pair := range pairs {
		keys = append(keys, pair)
	}
	slices.SortFunc(keys, func(a, b staysSeenPair) int {
		return cmp.Or(strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.ExternalID, b.ExternalID),
			strings.Compare(a.SourceID, b.SourceID), strings.Compare(a.DestinationID, b.DestinationID))
	})
	hash := sha256.New()
	hash.Write([]byte(performerStaysSeenVersion))
	for _, pair := range keys {
		hash.Write(mustMetadataJSON([]string{pair.Namespace, pair.ExternalID, pair.SourceID, pair.DestinationID, pairs[pair]}))
	}
	return pairs, fmt.Sprintf("%x", hash.Sum(nil)), true
}

// performerStaysFingerprint is the fingerprint Match Review sends back with "Seen", or empty when
// the card is not a pending stays card.
func performerStaysFingerprint(status string, evidence performerIdentityEvidence) string {
	if status != MetadataMatchPending {
		return ""
	}
	_, card, ok := performerStaysCard(evidence)
	if !ok {
		return ""
	}
	return card
}

// ErrPerformerStaysSeenInvalid is a "Seen" with a fingerprint that is not one.
var ErrPerformerStaysSeenInvalid = errors.New("performer stays seen request is invalid")

// MarkPerformerStaysCardSeen records that actor saw the pending stays card id of libraryID as its
// fingerprint describes it. It answers ErrMetadataMatchNotFound for no such card, and
// ErrMetadataMatchStale when the card is no longer a pending stays card or its evidence is no
// longer what fingerprint describes (the page is out of date; nothing is recorded).
func (database *Database) MarkPerformerStaysCardSeen(ctx context.Context, libraryID, id, fingerprint, actor string) error {
	if len(fingerprint) != sha256.Size*2 || strings.Trim(fingerprint, "0123456789abcdef") != "" {
		return ErrPerformerStaysSeenInvalid
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin performer stays seen: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var kind, status, encoded string
	err = tx.QueryRowContext(ctx, database.bind(`SELECT match_kind, review_status, evidence_json
		FROM metadata_provider_match_candidates WHERE id = ? AND library_id = ? FOR UPDATE`), id, libraryID).
		Scan(&kind, &status, &encoded)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && kind != MetadataMatchKindPerformerIdentity) {
		return ErrMetadataMatchNotFound
	}
	if err != nil {
		return fmt.Errorf("find performer stays card: %w", err)
	}
	var evidence performerIdentityEvidence
	if json.Unmarshal([]byte(encoded), &evidence) != nil || performerStaysFingerprint(status, evidence) != fingerprint {
		return ErrMetadataMatchStale
	}
	pairs, _, _ := performerStaysCard(evidence)
	now := formatTime(time.Now().UTC())
	for pair, moveFingerprint := range pairs {
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO performer_stays_seen
			(library_id, namespace, external_id, source_id, destination_id, evidence_fingerprint, seen_by, seen_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (library_id, namespace, external_id, source_id, destination_id) DO UPDATE SET
				evidence_fingerprint = excluded.evidence_fingerprint, seen_by = excluded.seen_by, seen_at = excluded.seen_at`),
			libraryID, pair.Namespace, pair.ExternalID, pair.SourceID, pair.DestinationID, moveFingerprint, actor, now); err != nil {
			return fmt.Errorf("record performer stays seen: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit performer stays seen: %w", err)
	}
	return nil
}

type sqlQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// seenPerformerStaysCardsTx lists the library's pending stays cards every pair of which was marked
// seen with the evidence the card shows now: the list leaves them out, and so do its counts. A
// library with nothing marked seen reads nothing more.
func (database *Database) seenPerformerStaysCardsTx(ctx context.Context, q sqlQueryer, libraryID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, database.bind(`SELECT namespace, external_id, source_id, destination_id, evidence_fingerprint
		FROM performer_stays_seen WHERE library_id = ?`), libraryID)
	if err != nil {
		return nil, fmt.Errorf("list performer stays seen: %w", err)
	}
	seen := map[staysSeenPair]string{}
	for rows.Next() {
		var pair staysSeenPair
		var fingerprint string
		if err := rows.Scan(&pair.Namespace, &pair.ExternalID, &pair.SourceID, &pair.DestinationID, &fingerprint); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan performer stays seen: %w", err)
		}
		seen[pair] = fingerprint
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(seen) == 0 {
		return nil, nil
	}
	// Only provider ID move cards (the list's provider_id_rehome reason) are stays cards.
	rows, err = q.QueryContext(ctx, database.bind(`SELECT id, evidence_json FROM metadata_provider_match_candidates
		WHERE library_id = ? AND review_status = ? AND match_kind = ? AND (`+performerProposalPrioritySQL+`) = ?`),
		libraryID, MetadataMatchPending, MetadataMatchKindPerformerIdentity,
		slices.Index(performerProposalReasons[:], PerformerProposalReasonRehome))
	if err != nil {
		return nil, fmt.Errorf("list performer stays cards: %w", err)
	}
	defer rows.Close()
	var hidden []string
	for rows.Next() {
		var id, encoded string
		if err := rows.Scan(&id, &encoded); err != nil {
			return nil, fmt.Errorf("scan performer stays card: %w", err)
		}
		var evidence performerIdentityEvidence
		if json.Unmarshal([]byte(encoded), &evidence) != nil {
			continue
		}
		pairs, _, ok := performerStaysCard(evidence)
		if !ok {
			continue
		}
		all := true
		for pair, fingerprint := range pairs {
			if seen[pair] != fingerprint {
				all = false
				break
			}
		}
		if all {
			hidden = append(hidden, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate performer stays cards: %w", err)
	}
	return hidden, nil
}
