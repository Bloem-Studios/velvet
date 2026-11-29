package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
)

// A provider ID whose own profile keeps it with its current record (profile verdict stays,
// performer_rehome_profile.go) is decided on its own, on the server, not only by what Match
// Review offers:
//   - Move ID moves only the card's other IDs and answers which stayed; a card whose every ID
//     stays is refused and nothing is written;
//   - not-same is refused on a card holding such an ID, as the card lists it or as the library
//     says when clicked: it would record the pair as different people and so hold the two apart
//     after the provider merges its duplicate listing.

// ErrPerformerProviderIDStays is a decision refused, in whole or for some IDs, because a provider
// ID stays with the record whose profile it matches (*PerformerProviderIDsStayError says which).
var ErrPerformerProviderIDStays = errors.New("a provider ID stays with the record whose profile it matches")

// PerformerProviderIDsStayError names the provider IDs of a decision that stayed where they are,
// and those a Move ID moved anyway (none when the decision was refused).
type PerformerProviderIDsStayError struct {
	Stayed, Moved []PerformerProposalProviderID
	// committed is a Move ID that moved the other IDs: its changes are kept.
	committed bool
}

func (stays *PerformerProviderIDsStayError) Error() string {
	return ErrPerformerProviderIDStays.Error()
}

func (stays *PerformerProviderIDsStayError) Is(target error) bool {
	return target == ErrPerformerProviderIDStays
}

// performerRehomeStaying is the provider IDs of a card's moves whose profile verdict is stays, as
// the card lists them and by every spelling the moves carry.
func performerRehomeStaying(evidence performerIdentityEvidence) ([]PerformerProposalProviderID, map[catalogMergeAlias]bool) {
	var listed []PerformerProposalProviderID
	aliases := map[catalogMergeAlias]bool{}
	if evidence.Rule != performerRehomeRule {
		return nil, aliases
	}
	for _, move := range evidence.Rehomes {
		if move.ProfileVerdict != PerformerRehomeProfileStays || len(move.Aliases) == 0 {
			continue
		}
		id := PerformerProposalProviderID{Namespace: move.Aliases[0].Namespace, ExternalID: move.Aliases[0].ExternalID}
		if !slices.Contains(listed, id) {
			listed = append(listed, id)
		}
		for _, alias := range move.Aliases {
			aliases[alias] = true
		}
	}
	return listed, aliases
}

// refuseNotSameForStayingIDTx refuses not-same on a provider ID move card holding an ID that
// stays where it is: one the stored card marks stays, or one Move ID would keep there if clicked
// now, derived from the library as it is (performerRehomesAtClickTx), as Move ID decides it.
func (database *Database) refuseNotSameForStayingIDTx(ctx context.Context, tx *sql.Tx, item MetadataMatchCandidate) error {
	var evidence performerIdentityEvidence
	if json.Unmarshal(item.EvidenceJSON, &evidence) != nil || evidence.Rule != performerRehomeRule || len(evidence.Rehomes) == 0 {
		return nil
	}
	listed, _ := performerRehomeStaying(evidence)
	destinationID := evidence.Rehomes[0].DestinationID
	byHolder := map[string][]catalogMergeAlias{}
	for _, move := range evidence.Rehomes {
		for _, alias := range move.Aliases {
			holder, err := database.providerIDHolderTx(ctx, tx, item.LibraryID, alias)
			if err != nil {
				return err
			}
			if holder != "" && holder != destinationID && !slices.Contains(byHolder[holder], alias) {
				byHolder[holder] = append(byHolder[holder], alias)
			}
		}
	}
	var live []catalogMergeAlias
	for _, holder := range slices.Sorted(maps.Keys(byHolder)) {
		_, derived, err := database.performerRehomesAtClickTx(ctx, tx, holder, destinationID, byHolder[holder])
		if err != nil {
			return err
		}
		for _, proposed := range derived {
			if proposed.ProfileVerdict == PerformerRehomeProfileStays {
				live = append(live, proposed.Aliases...)
			}
		}
	}
	for _, id := range performerRehomeListedIDs(evidence, live) {
		if !slices.Contains(listed, id) {
			listed = append(listed, id)
		}
	}
	if len(listed) > 0 {
		return &PerformerProviderIDsStayError{Stayed: listed}
	}
	return nil
}

// performerRehomeListedIDs is the card's provider IDs, as it lists them (one per move), that
// any of aliases spells.
func performerRehomeListedIDs(evidence performerIdentityEvidence, aliases []catalogMergeAlias) []PerformerProposalProviderID {
	var ids []PerformerProposalProviderID
	for _, move := range evidence.Rehomes {
		if len(move.Aliases) == 0 || !slices.ContainsFunc(move.Aliases, func(alias catalogMergeAlias) bool {
			return slices.Contains(aliases, alias)
		}) {
			continue
		}
		id := PerformerProposalProviderID{Namespace: move.Aliases[0].Namespace, ExternalID: move.Aliases[0].ExternalID}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}
