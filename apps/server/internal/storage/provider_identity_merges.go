package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Upstream merges. A provider merges duplicate entities on its
// side and keeps answering for the merged IDs with the surviving entity.
// stash-box does this for performers: findPerformer on a merged ID returns
// the surviving performer, and the first-party stash-box plugin reports that
// in each claim's evidence as externalId (the ID it fetched) and
// mergedIntoId (the ID the provider says the entity now has). Studios, tags
// and scenes expose only "deleted"; the metadata-provider contract has no
// redirect field of its own, so the evidence is the explicit redirect marker
// Core reads, at its top level or under the sourceEvidence Core wraps a
// plugin's evidence in.
//
// Core's hook is an entity apply whose external_alias names an ID another
// local entity of the same kind already holds, under the provider's key or
// the stash-box:<endpoint host> alias a Stash import records. Older builds
// failed the apply. Now the apply never puts the ID on a second entity, and:
//
//   - with a redirect marker naming exactly these two entities (the fetched
//     ID's holder and the current ID's holder), the provider's scene links
//     move from the duplicate to the survivor (repointProviderSceneLinksTx),
//     with the operator's removals carried over, and merging the two is
//     proposed in Match Review;
//   - without one, the collision alone moves nothing: merging the applied
//     entity into the ID's holder is only proposed in Match Review.
//
// Core never merges by itself; an operator's merge decision runs the local
// entity merge.

// accumulateEntityProviderAliasTx records an entity apply's external_alias
// on entity, unless another local entity of the same kind already holds the
// ID; then it reports the collision. An ID held by an entity of another kind
// fails the apply.
func (database *Database) accumulateEntityProviderAliasTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider,
	entity CatalogEntity, values []ProviderMetadataClaim, claim ProviderMetadataClaim, externalID string,
	now time.Time) error {
	owner, _, err := database.providerIdentityOwnerTx(ctx, tx, provider, entity.Kind, externalID)
	if err != nil {
		return err
	}
	if owner == "" || owner == entity.ID {
		providerKeyOwner, err := database.catalogAliasOwnerTx(ctx, tx, provider.LibraryID, provider.Key, externalID)
		if err != nil {
			return err
		}
		if providerKeyOwner == "" {
			if entity.Kind == CatalogEntityPerformer {
				// A performer holds one StashDB ID: an apply that names a second is
				// refused, unless StashDB joined the two. Other providers' second IDs attach.
				// The provider's own word joins: this apply's redirect, and the IDs this fetch lists.
				redirects := fetchListingJoins(provider.Key, externalAliasClaims(values))
				if redirect, found := providerRedirectFromClaims(values); found {
					redirects = append(redirects, storedProviderRedirect{namespace: provider.Key, from: redirect.from, to: redirect.to})
				}
				if err := database.checkPerformerProviderIDsTx(ctx, tx, entity.LibraryID, []string{entity.ID},
					[]heldProviderID{{namespace: provider.Key, externalID: externalID}}, redirects); err != nil {
					return err
				}
			}
			if err := database.insertCatalogEntityAlias(ctx, tx, entity.ID, CreateCatalogEntityAliasParams{
				Namespace: provider.Key, ExternalID: externalID}, now); err != nil {
				return ErrMetadataClaimInvalid
			}
		}
		return nil
	}
	other, err := database.getCatalogEntityTx(ctx, tx, owner)
	if err != nil {
		return err
	}
	if other.Kind != entity.Kind || other.LibraryID != entity.LibraryID {
		return ErrMetadataClaimInvalid
	}
	return database.reportProviderIdentityMergeTx(ctx, tx, provider, entity, values, claim, externalID, owner, now)
}

// providerIdentityOwnerTx finds the local entity that holds a provider ID
// for kind: under the provider's key, or for a stash-box provider's
// performers and studios under the endpoint alias a Stash import records. It
// returns the owner and the namespace it was found in.
func (database *Database) providerIdentityOwnerTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider,
	kind CatalogEntityKind, externalID string) (string, string, error) {
	for _, namespace := range providerIdentityNamespaces(provider, kind) {
		owner, err := database.catalogAliasOwnerTx(ctx, tx, provider.LibraryID, namespace, externalID)
		if err != nil || owner != "" {
			return owner, namespace, err
		}
	}
	return "", provider.Key, nil
}

func providerIdentityNamespaces(provider MetadataProvider, kind CatalogEntityKind) []string {
	namespaces := []string{provider.Key}
	if provider.claimAdapter() == MetadataProviderAdapterStashBox &&
		(kind == CatalogEntityPerformer || kind == CatalogEntityStudio) {
		if imported := StashBoxEndpointNamespace(provider.Endpoint, string(kind)); imported != "" {
			namespaces = append(namespaces, imported)
		}
	}
	return namespaces
}

// providerRedirect is a provider's explicit statement that the ID it fetched
// (from) now answers as another ID (to).
type providerRedirect struct{ from, to string }

// providerRedirectFromClaims reads the redirect marker from an apply's
// claims' evidence: externalId differs from a non-empty mergedIntoId. Claims
// that state different redirects are ambiguous and give none.
func providerRedirectFromClaims(values []ProviderMetadataClaim) (providerRedirect, bool) {
	found := map[providerRedirect]bool{}
	type marker struct {
		ExternalID   string `json:"externalId"`
		MergedIntoID string `json:"mergedIntoId"`
	}
	for _, value := range values {
		var evidence struct {
			marker
			SourceEvidence marker `json:"sourceEvidence"`
		}
		if json.Unmarshal(value.EvidenceJSON, &evidence) != nil {
			continue
		}
		for _, candidate := range []marker{evidence.marker, evidence.SourceEvidence} {
			from, to := strings.TrimSpace(candidate.ExternalID), strings.TrimSpace(candidate.MergedIntoID)
			if from != "" && to != "" && from != to {
				found[providerRedirect{from: from, to: to}] = true
			}
		}
	}
	if len(found) != 1 {
		return providerRedirect{}, false
	}
	for redirect := range found {
		return redirect, true
	}
	return providerRedirect{}, false
}

// reportProviderIdentityMergeTx handles an entity apply's external_alias
// that owner, another local entity of the same kind, already holds.
func (database *Database) reportProviderIdentityMergeTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider,
	entity CatalogEntity, values []ProviderMetadataClaim, claim ProviderMetadataClaim, externalID, owner string,
	now time.Time) error {
	// Linking writers take the library identity lock before any Match Review
	// row or scene link (the lock order).
	if err := database.lockLibraryIdentitiesTx(ctx, tx, entity.LibraryID); err != nil {
		return err
	}
	duplicate, survivor, current, merged := entity.ID, owner, externalID, ""
	confirmed := false
	if redirect, found := providerRedirectFromClaims(values); found {
		fromOwner, _, err := database.providerIdentityOwnerTx(ctx, tx, provider, entity.Kind, redirect.from)
		if err != nil {
			return err
		}
		toOwner, _, err := database.providerIdentityOwnerTx(ctx, tx, provider, entity.Kind, redirect.to)
		if err != nil {
			return err
		}
		pair := map[string]bool{entity.ID: true, owner: true}
		if fromOwner != "" && toOwner != "" && fromOwner != toOwner && pair[fromOwner] && pair[toOwner] {
			duplicate, survivor, current, merged, confirmed = fromOwner, toOwner, redirect.to, redirect.from, true
		}
	}
	_, namespace, err := database.providerIdentityOwnerTx(ctx, tx, provider, entity.Kind, current)
	if err != nil {
		return err
	}
	moved := 0
	// An operator who kept the two separate has answered for the pair,
	// whichever way the provider's claims point: the provider's links stay
	// where they are on every later apply too.
	kept, err := database.entityPairKeptSeparateTx(ctx, tx, provider.ID, duplicate, survivor)
	if err != nil {
		return err
	}
	if confirmed && !kept {
		if moved, err = database.repointProviderSceneLinksTx(ctx, tx, provider.ID, duplicate, survivor, now); err != nil {
			return err
		}
	}
	survivorEntity, err := database.getCatalogEntityTx(ctx, tx, survivor)
	if err != nil {
		return err
	}
	if err := database.recordEntityMergeReviewTx(ctx, tx, provider, entity.Kind, duplicate, survivorEntity, namespace,
		current, merged, confirmed, kept, claim, now); err != nil {
		return err
	}
	action := "identity_collision"
	if confirmed {
		action = "identity_merged_upstream"
	}
	if err := database.insertMetadataProviderEvent(ctx, tx, MetadataProviderEvent{ProviderID: provider.ID,
		LibraryID: provider.LibraryID, EntityID: duplicate, Action: action, Actor: "system",
		DetailJSON: mustMetadataJSON(map[string]any{"externalId": current, "mergedExternalId": merged,
			"survivingEntityId": survivor, "relationshipsMoved": moved}), OccurredAt: now}); err != nil {
		return err
	}
	if moved > 0 {
		if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.relationships",
			json.RawMessage(`{"operation":"provider_identity_merged"}`)); err != nil {
			return err
		}
	}
	return nil
}

// entityPairKeptSeparateTx reports whether an operator kept the two entities
// apart on any entity_merge item from this provider, in either direction.
func (database *Database) entityPairKeptSeparateTx(ctx context.Context, tx *sql.Tx, providerID, first,
	second string) (bool, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT evidence_json FROM metadata_provider_match_candidates
		WHERE provider_id=? AND match_kind=? AND review_status=? AND entity_id IN (?,?)`), providerID,
		MetadataMatchKindEntityMerge, MetadataMatchKeepSeparate, first, second)
	if err != nil {
		return false, fmt.Errorf("read entity merge decisions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var encoded string
		if err := rows.Scan(&encoded); err != nil {
			return false, fmt.Errorf("scan entity merge decision: %w", err)
		}
		var evidence sceneLinkReviewEvidence
		if json.Unmarshal([]byte(encoded), &evidence) != nil {
			continue
		}
		if slices.Contains(evidence.LocalEntityIDs, first) && slices.Contains(evidence.LocalEntityIDs, second) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// recordEntityMergeReviewTx proposes merging duplicate into survivor in Match
// Review. The item is the duplicate's, keyed by the provider ID the survivor
// holds; an operator's keep_separate is remembered and not raised again.
// confirmed records whether the provider stated the merge (a redirect
// marker) or the two only claimed the same ID.
func (database *Database) recordEntityMergeReviewTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider,
	kind CatalogEntityKind, duplicate string, survivor CatalogEntity, namespace, current, merged string,
	confirmed, kept bool, claim ProviderMetadataClaim, now time.Time) error {
	// A pair kept separate in either direction starts, and stays, kept.
	initial := MetadataMatchPending
	if kept {
		initial = MetadataMatchKeepSeparate
	}
	key := sceneLinkReviewKey(MetadataMatchKindEntityMerge, current)
	identity := sceneProviderIdentity{kind: kind, namespace: namespace, externalID: current, name: survivor.Name,
		evidence: claim.EvidenceJSON, confidence: claim.Confidence, authority: claim.Authority, observedAt: claim.ObservedAt}
	evidence := newSceneLinkReviewEvidence(identity, []string{duplicate, survivor.ID})
	evidence.MergedExternalID, evidence.Confirmed = merged, confirmed
	encoded, err := json.Marshal(evidence)
	if err != nil {
		return fmt.Errorf("encode entity merge review: %w", err)
	}
	var id, status string
	err = tx.QueryRowContext(ctx, database.bind(`SELECT id,review_status FROM metadata_provider_match_candidates
		WHERE provider_id=? AND entity_id=? AND external_id=?`+database.metadataMatchWriteLock()),
		provider.ID, duplicate, key).Scan(&id, &status)
	if errors.Is(err, sql.ErrNoRows) {
		id, err = newUUIDv7()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO metadata_provider_match_candidates
			(id,provider_id,library_id,entity_id,entity_kind,external_id,display_name,evidence_json,review_status,
			available,reviewed_by,observed_at,reviewed_at,updated_at,match_kind) VALUES (?,?,?,?,?,?,?,?,?,?,'',?,NULL,?,?)`),
			id, provider.ID, provider.LibraryID, duplicate, string(kind), key, survivor.Name, string(encoded),
			initial, true, formatTime(now), formatTime(now), MetadataMatchKindEntityMerge); err != nil {
			return fmt.Errorf("record entity merge review: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("find entity merge review: %w", err)
	}
	if status != MetadataMatchKeepSeparate {
		status = initial
	}
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_provider_match_candidates SET display_name=?,
		evidence_json=?,review_status=?,available=?,observed_at=?,updated_at=? WHERE id=?`), survivor.Name,
		string(encoded), status, true, formatTime(now), formatTime(now), id); err != nil {
		return fmt.Errorf("refresh entity merge review: %w", err)
	}
	return nil
}

// decideEntityMergeReviewTx applies an operator's decision on an entity_merge
// item: merge runs the local entity merge of the item's entity into the
// entity that now holds the provider's ID (stored matched); keep_separate
// keeps both and is remembered. It returns the stored status and the
// surviving entity.
func (database *Database) decideEntityMergeReviewTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider,
	item MetadataMatchCandidate, evidence sceneLinkReviewEvidence, decision, entityID string) (string, string, error) {
	if entityID != "" {
		return "", "", ErrMetadataClaimInvalid
	}
	switch decision {
	case MetadataMatchKeepSeparate:
		return MetadataMatchKeepSeparate, "", nil
	case MetadataMatchMerge:
	default:
		return "", "", ErrMetadataClaimInvalid
	}
	survivor, err := database.catalogAliasOwnerTx(ctx, tx, item.LibraryID, evidence.Incoming.Namespace,
		evidence.Incoming.ExternalID)
	if err != nil {
		return "", "", err
	}
	if survivor == "" || survivor == item.EntityID {
		return "", "", ErrMetadataClaimInvalid
	}
	if _, err := database.getCatalogEntityTx(ctx, tx, item.EntityID); err != nil {
		if errors.Is(err, ErrCatalogEntityNotFound) {
			return "", "", ErrMetadataClaimInvalid
		}
		return "", "", err
	}
	if err := database.mergeCatalogEntitiesTx(ctx, tx, survivor, item.EntityID,
		"provider_merge:"+provider.Key); err != nil {
		return "", "", err
	}
	return MetadataMatchMatched, survivor, nil
}

// externalAliasClaims is an apply's external_alias claims.
func externalAliasClaims(values []ProviderMetadataClaim) []ProviderMetadataClaim {
	claims := []ProviderMetadataClaim{}
	for _, value := range values {
		if value.Field == "external_alias" {
			claims = append(claims, value)
		}
	}
	return claims
}
