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
)

// One StashDB ID per performer (StashDB IDs stay separate; other providers such as
// ThePornDB cross-pollinate). StashDB is curated: two of its IDs are two people,
// unless StashDB's own word joins them, a redirect saying one was merged into the other or one fetch
// of its record listing both (StashDB lists a performer's merged IDs). ThePornDB and every other
// provider have duplicates of their own, so a performer may hold several of their IDs when the
// evidence is strong; across providers, combining is wanted.
//
// Every way a performer gains IDs keeps the StashDB rule: creating one through the catalog API, an
// entity apply, a scene apply, an automatic merge (the identity check never merges a pair that both
// hold StashDB IDs) and a manual or Match Review merge, which is refused with
// ErrPerformerProviderIDsDiffer.

// ErrPerformerProviderIDsDiffer reports that a performer would hold two people's StashDB IDs.
// Errors wrapping it are *PerformerProviderIDsError, which names the provider and the IDs.
var ErrPerformerProviderIDsDiffer = errors.New("a performer holds at most one StashDB ID")

// strictIDProvider is the one provider whose different IDs are always different people.
const strictIDProvider = "stashdb"

// PerformerProviderIDsError names the provider (StashDB) whose IDs would be two people's on one
// performer.
type PerformerProviderIDsError struct {
	Provider string
	IDs      []string
	// People name each StashDB person, by StashDB's own name for the ID where a claim gives one.
	People []PerformerStashDBPerson
}

// PerformerStashDBPerson is one StashDB performer a refused merge would combine.
type PerformerStashDBPerson struct {
	ExternalID string
	Name       string
}

func (err *PerformerProviderIDsError) Error() string {
	return fmt.Sprintf("a performer holds at most one StashDB ID: %s IDs %s are different people",
		err.Provider, strings.Join(err.IDs, ", "))
}

func (err *PerformerProviderIDsError) Is(target error) bool {
	return target == ErrPerformerProviderIDsDiffer
}

// CheckNewPerformerProviderIDs refuses a new performer's IDs when two are different people's
// StashDB IDs: the catalog API creates no such performer. Core's own writers (a portable catalog
// restore, test fixtures) may still hold what a library already has.
func CheckNewPerformerProviderIDs(aliases []CreateCatalogEntityAliasParams) error {
	ids := make([]heldProviderID, 0, len(aliases))
	for _, alias := range aliases {
		ids = append(ids, heldProviderID{namespace: strings.TrimSpace(alias.Namespace), externalID: strings.TrimSpace(alias.ExternalID)})
	}
	if conflict, found := performerProviderConflict(ids, nil); found {
		return conflict
	}
	return nil
}

const stashDBImportNamespacePrefix = "stash-box:stashdb.org:"

// IsStashDBNamespace reports whether a provider namespace is StashDB's: its provider key, or the
// endpoint alias a Stash import records for stashdb.org.
func IsStashDBNamespace(namespace string) bool {
	return namespace == "stashdb" || strings.HasPrefix(namespace, stashDBImportNamespacePrefix)
}

// PerformerIDProvider normalizes imported StashDB and ThePornDB namespaces to their provider keys.
// Other stash-box import namespaces retain the endpoint's host.
func PerformerIDProvider(namespace string) string {
	if IsStashDBNamespace(namespace) {
		return "stashdb"
	}
	if rest, found := strings.CutPrefix(namespace, "stash-box:"); found {
		if host, _, found := strings.Cut(rest, ":"); found {
			if host == "theporndb.net" || host == "theporndb.com" {
				return "theporndb"
			}
			return "stash-box:" + host
		}
	}
	return namespace
}

// heldProviderID is one provider ID a performer holds, or would hold.
type heldProviderID struct{ namespace, externalID string }

// groupProviderIDs groups a record's held IDs, per provider, into the people the provider's own
// word makes them: joins are its redirects and the IDs one fetch of its record lists,
// and they connect IDs through any intermediate the record does not hold (A redirected to B, B to C,
// with A and C held, are one person). The one implementation behind the StashDB guard and the
// split. Groups come in the order of their first held ID, members in held order.
func groupProviderIDs(ids []heldProviderID, joins []storedProviderRedirect) map[string][][]heldProviderID {
	parent := map[string]string{}
	key := func(namespace, externalID string) string {
		return PerformerIDProvider(namespace) + "\x00" + strings.TrimSpace(externalID)
	}
	var find func(string) string
	find = func(node string) string {
		if parent[node] == "" || parent[node] == node {
			parent[node] = node
			return node
		}
		root := find(parent[node])
		parent[node] = root
		return root
	}
	for _, id := range ids {
		find(key(id.namespace, id.externalID))
	}
	for _, join := range joins {
		if strings.TrimSpace(join.from) == "" || strings.TrimSpace(join.to) == "" {
			continue
		}
		from, to := find(key(join.namespace, join.from)), find(key(join.namespace, join.to))
		if from != to {
			parent[from] = to
		}
	}
	groups := map[string][][]heldProviderID{}
	index := map[string]int{}
	for _, id := range ids {
		provider, root := PerformerIDProvider(id.namespace), find(key(id.namespace, id.externalID))
		if position, found := index[root]; found {
			groups[provider][position] = append(groups[provider][position], id)
			continue
		}
		index[root] = len(groups[provider])
		groups[provider] = append(groups[provider], []heldProviderID{id})
	}
	return groups
}

// performerProviderConflict reports the StashDB IDs among ids when they are more than one person
// (groupProviderIDs), with the smallest ID of each. Other providers' IDs never conflict.
func performerProviderConflict(ids []heldProviderID, joins []storedProviderRedirect) (*PerformerProviderIDsError, bool) {
	people := groupProviderIDs(ids, joins)[strictIDProvider]
	if len(people) < 2 {
		return nil, false
	}
	conflict := &PerformerProviderIDsError{Provider: strictIDProvider}
	for _, person := range people {
		smallest := ""
		for _, id := range person {
			if smallest == "" || id.externalID < smallest {
				smallest = id.externalID
			}
		}
		if !slices.Contains(conflict.IDs, smallest) {
			conflict.IDs = append(conflict.IDs, smallest)
		}
	}
	slices.Sort(conflict.IDs)
	return conflict, len(conflict.IDs) > 1
}

// checkPerformerProviderIDsTx returns a *PerformerProviderIDsError when the performers' IDs
// together, with extra, would be more than one person's StashDB IDs.
func (database *Database) checkPerformerProviderIDsTx(ctx context.Context, tx *sql.Tx, libraryID string, entityIDs []string,
	extra []heldProviderID, extraJoins []storedProviderRedirect) error {
	ids, joins, err := database.performerProviderIDsAndJoinsTx(ctx, tx, libraryID, entityIDs)
	if err != nil {
		return err
	}
	if conflict, found := performerProviderConflict(append(ids, extra...), append(joins, extraJoins...)); found {
		for _, id := range conflict.IDs {
			name, err := database.stashDBPersonNameTx(ctx, tx, entityIDs, id)
			if err != nil {
				return err
			}
			conflict.People = append(conflict.People, PerformerStashDBPerson{ExternalID: id, Name: name})
		}
		return conflict
	}
	return nil
}

// performerProviderIDsAndJoinsTx reads the IDs and the provider evidence that joins them:
// recorded retirements, redirects, and the IDs listed together in a profile fetch.
func (database *Database) performerProviderIDsAndJoinsTx(ctx context.Context, tx *sql.Tx, libraryID string,
	entityIDs []string) ([]heldProviderID, []storedProviderRedirect, error) {
	var ids []heldProviderID
	var joins []storedProviderRedirect
	for _, entityID := range entityIDs {
		rows, err := tx.QueryContext(ctx, database.bind(`SELECT namespace, external_id, retired_into FROM catalog_entity_aliases
			WHERE entity_id = ?`), entityID)
		if err != nil {
			return nil, nil, fmt.Errorf("read performer provider IDs: %w", err)
		}
		for rows.Next() {
			var id heldProviderID
			var retiredInto string
			if err := rows.Scan(&id.namespace, &id.externalID, &retiredInto); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			ids = append(ids, id)
			if retiredInto != "" {
				joins = append(joins, storedProviderRedirect{namespace: id.namespace, from: id.externalID, to: retiredInto})
			}
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
		stated, err := database.storedProviderRedirectsTx(ctx, tx, libraryID, entityID)
		if err != nil {
			return nil, nil, err
		}
		joins = append(joins, stated...)
		listed, err := tx.QueryContext(ctx, database.bind(`SELECT provider, value_json, evidence_json FROM relational_metadata_claims
			WHERE entity_id = ? AND field_name = 'external_alias'`), entityID)
		if err != nil {
			return nil, nil, fmt.Errorf("read performer provider listings: %w", err)
		}
		byProvider := map[string][]ProviderMetadataClaim{}
		for listed.Next() {
			var provider, value, evidence string
			if err := listed.Scan(&provider, &value, &evidence); err != nil {
				_ = listed.Close()
				return nil, nil, err
			}
			byProvider[provider] = append(byProvider[provider], ProviderMetadataClaim{
				ValueJSON: json.RawMessage(value), EvidenceJSON: json.RawMessage(evidence)})
		}
		if err := listed.Close(); err != nil {
			return nil, nil, err
		}
		if err := listed.Err(); err != nil {
			return nil, nil, err
		}
		for _, provider := range slices.Sorted(maps.Keys(byProvider)) {
			joins = append(joins, fetchListingJoins(provider, byProvider[provider])...)
		}
	}
	return ids, joins, nil
}

// stashDBPersonNameTx is StashDB's name for one of its IDs: the newest StashDB name claim among
// the entities whose evidence names the ID, else the name of the local record holding it.
func (database *Database) stashDBPersonNameTx(ctx context.Context, tx *sql.Tx, entityIDs []string, externalID string) (string, error) {
	args := []any{"%" + externalID + "%"}
	for _, id := range entityIDs {
		args = append(args, id)
	}
	var value string
	err := tx.QueryRowContext(ctx, database.bind(`SELECT value_json FROM relational_metadata_claims
		WHERE field_name = 'name' AND provider = 'stashdb' AND evidence_json LIKE ? AND entity_id IN (`+placeholderList(len(entityIDs))+`)
		ORDER BY created_at DESC, id DESC LIMIT 1`), args...).Scan(&value)
	var name string
	if err == nil && json.Unmarshal([]byte(value), &name) == nil && strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name), nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read StashDB performer name: %w", err)
	}
	err = tx.QueryRowContext(ctx, database.bind(`SELECT entity.name FROM catalog_entity_aliases alias
		JOIN catalog_entities entity ON entity.id = alias.entity_id
		WHERE alias.external_id = ? AND (alias.namespace = 'stashdb' OR alias.namespace LIKE 'stash-box:stashdb.org:%') LIMIT 1`),
		externalID).Scan(&name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read StashDB performer holder: %w", err)
	}
	return name, nil
}

// evidenceExternalID is the ID a claim's evidence names as fetched, at its top level or under the
// sourceEvidence Core wraps a plugin's evidence in.
func evidenceExternalID(evidence json.RawMessage) string {
	var decoded struct {
		ExternalID     string `json:"externalId"`
		SourceEvidence struct {
			ExternalID string `json:"externalId"`
		} `json:"sourceEvidence"`
	}
	if json.Unmarshal(evidence, &decoded) != nil {
		return ""
	}
	if id := strings.TrimSpace(decoded.ExternalID); id != "" {
		return id
	}
	return strings.TrimSpace(decoded.SourceEvidence.ExternalID)
}

// fetchListingJoins joins the IDs a provider's external_alias claims list to the ID their fetch
// fetched: one record of the provider listing both says they are one. A fetched ID counts as a
// listing only when its fetches list that ID itself, as a profile fetch does (StashDB's live record
// lists itself and the IDs merged into it); a scene apply's identity claims carry the scene's
// evidence, whose fetched ID is the scene's, never listed as a performer's, and join nothing.
// Claims are grouped by the ID their evidence fetched (one fetch's claims carry evidence that
// differs in other details).
func fetchListingJoins(provider string, claims []ProviderMetadataClaim) []storedProviderRedirect {
	listed := map[string][]string{} // fetched ID -> listed IDs of this provider
	order := []string{}
	for _, claim := range claims {
		var value struct {
			Namespace  string `json:"namespace"`
			ExternalID string `json:"externalId"`
		}
		fetched := evidenceExternalID(claim.EvidenceJSON)
		if fetched == "" || json.Unmarshal(claim.ValueJSON, &value) != nil || strings.TrimSpace(value.ExternalID) == "" ||
			PerformerIDProvider(value.Namespace) != PerformerIDProvider(provider) {
			continue
		}
		if _, seen := listed[fetched]; !seen {
			order = append(order, fetched)
		}
		if id := strings.TrimSpace(value.ExternalID); !slices.Contains(listed[fetched], id) {
			listed[fetched] = append(listed[fetched], id)
		}
	}
	joins := []storedProviderRedirect{}
	for _, fetched := range order {
		if !slices.Contains(listed[fetched], fetched) {
			continue
		}
		for _, id := range listed[fetched] {
			if id != fetched {
				joins = append(joins, storedProviderRedirect{namespace: provider, from: id, to: fetched})
			}
		}
	}
	return joins
}

// portablePerformerStashConflicts reports, as restore conflicts, the snapshot's performers whose
// StashDB IDs are more than one person by the snapshot's own provider evidence (its claims'
// redirects and listings): a portable restore never brings back a combination the StashDB guard
// refuses.
func portablePerformerStashConflicts(snapshot PortableCatalogSnapshot) []PortableCatalogImportConflict {
	conflicts := []PortableCatalogImportConflict{}
	for _, portable := range snapshot.Entities {
		if portable.Entity.Kind != CatalogEntityPerformer {
			continue
		}
		ids := make([]heldProviderID, 0, len(portable.Aliases))
		held := map[string]bool{}
		for _, alias := range portable.Aliases {
			ids = append(ids, heldProviderID{namespace: alias.Namespace, externalID: alias.ExternalID})
			held[PerformerIDProvider(alias.Namespace)+"\x00"+alias.ExternalID] = true
		}
		if len(groupProviderIDs(ids, nil)[strictIDProvider]) < 2 {
			continue
		}
		stated := []storedProviderRedirect{}
		listings := map[string][]ProviderMetadataClaim{}
		for _, claim := range portable.Claims {
			if redirect, found := providerRedirectFromClaims([]ProviderMetadataClaim{{EvidenceJSON: claim.EvidenceJSON}}); found {
				stated = append(stated, storedProviderRedirect{namespace: claim.Provider, from: redirect.from, to: redirect.to})
			}
			if claim.Field == "external_alias" {
				listings[claim.Provider] = append(listings[claim.Provider],
					ProviderMetadataClaim{ValueJSON: claim.ValueJSON, EvidenceJSON: claim.EvidenceJSON})
			}
		}
		joins := redirectsFromHeldIDs(stated, func(redirect storedProviderRedirect) bool {
			return held[PerformerIDProvider(redirect.namespace)+"\x00"+redirect.from]
		})
		for _, provider := range slices.Sorted(maps.Keys(listings)) {
			joins = append(joins, fetchListingJoins(provider, listings[provider])...)
		}
		if conflict, found := performerProviderConflict(ids, joins); found {
			conflicts = append(conflicts, PortableCatalogImportConflict{Kind: "performer", ID: portable.Entity.ID,
				Reason: "holds different StashDB people (" + strings.Join(conflict.IDs, ", ") + "); split or unmerge them before the restore"})
		}
	}
	return conflicts
}
