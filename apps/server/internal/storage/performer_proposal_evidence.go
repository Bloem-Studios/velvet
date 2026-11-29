package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// What the possible-same-performer review queue compares: each record's profile, the
// profile each provider gives each ID the record holds, and the scenes the item is about. A record
// that holds several StashDB people shows only its combined profile; the provider profiles show
// each person by the claims their own fetch gave (a claim's evidence names the ID it was fetched
// as, evidenceExternalID). Reading them changes nothing.

// Evidence limits per item: the queue shows a handful, never a record's whole history.
const (
	performerProposalProviderProfileLimit = 8
	performerProposalSceneLimit           = 12
	performerProposalStudioLimit          = 3
)

// The claim fields a profile reads.
var performerProposalProfileFields = []string{"name", "aliases", "urls", "disambiguation", "gender", "birth_date",
	"country", "eye_color", "hair_color", "height_cm", "cup_size", "band_size", "waist_size", "hip_size",
	"career_start_year", "career_end_year"}

// PerformerProposalProfile is what an administrator compares of one person. Empty and zero values
// are unknown.
type PerformerProposalProfile struct {
	Name, Disambiguation, Country, BirthDate, Gender string
	HairColor, EyeColor, Measurements                string
	HeightCm, CareerStartYear, CareerEndYear         int
	AKACount                                         int
	Links                                            []string
	// Studios are the studios of the person's scenes, most scenes first.
	Studios []string
	// SceneCount is, on a provider profile, the record's scenes on which the provider credits the
	// ID; HasSceneCount says it was counted.
	SceneCount    int
	HasSceneCount bool
}

// PerformerProposalProviderProfile is one provider ID a record holds, with its provider's profile.
type PerformerProposalProviderProfile struct {
	Namespace, ExternalID string
	Profile               PerformerProposalProfile
}

// PerformerProposalScene is one scene of an item's evidence, with whom each provider credits on it.
type PerformerProposalScene struct {
	ID, Title, Studio string
	Credits           []PerformerProposalSceneCredit
}

// PerformerProposalSceneCredit is one provider's credit on a scene of a provider ID one of the
// item's records holds.
type PerformerProposalSceneCredit struct {
	Provider, Namespace, ExternalID, Name, PerformerID string
}

// performerProposalProfileValue is the newest value of one field, for building a profile.
type performerProposalProfileValue struct {
	value, createdAt string
}

// applyPerformerProposalField sets one decoded field on a profile.
func applyPerformerProposalField(profile *PerformerProposalProfile, field, value string) {
	switch field {
	case "name":
		profile.Name = proposalFieldText(value)
	case "disambiguation":
		profile.Disambiguation = proposalFieldText(value)
	case "country":
		profile.Country = proposalFieldText(value)
	case "birth_date":
		profile.BirthDate = proposalFieldText(value)
	case "gender":
		profile.Gender = proposalFieldText(value)
	case "hair_color":
		profile.HairColor = proposalFieldText(value)
	case "eye_color":
		profile.EyeColor = proposalFieldText(value)
	case "height_cm":
		profile.HeightCm = proposalFieldInt(value)
	case "career_start_year":
		profile.CareerStartYear = proposalFieldInt(value)
	case "career_end_year":
		profile.CareerEndYear = proposalFieldInt(value)
	case "aliases":
		profile.AKACount = len(decodeAKAs(value))
	case "urls":
		profile.Links = nonNilStrings(sceneClaimURLs(value))
	}
}

// performerProposalMeasurements writes band and cup, waist and hip as one line (34C-26-36), or ""
// when none is known.
func performerProposalMeasurements(fields map[string]string) string {
	band, cup := proposalFieldInt(fields["band_size"]), proposalFieldText(fields["cup_size"])
	waist, hip := proposalFieldInt(fields["waist_size"]), proposalFieldText(fields["hip_size"])
	if hip == "" {
		if number := proposalFieldInt(fields["hip_size"]); number > 0 {
			hip = strconv.Itoa(number)
		}
	}
	bust := cup
	if band > 0 {
		bust = strconv.Itoa(band) + cup
	}
	if bust == "" && waist == 0 && hip == "" {
		return ""
	}
	parts := []string{bust, "", hip}
	if waist > 0 {
		parts[1] = strconv.Itoa(waist)
	}
	for index, part := range parts {
		if part == "" {
			parts[index] = "?"
		}
	}
	return strings.Join(parts, "-")
}

// performerProposalProfileOf builds a profile from each field's encoded value.
func performerProposalProfileOf(fields map[string]string) PerformerProposalProfile {
	profile := PerformerProposalProfile{Links: []string{}, Studios: []string{}}
	for _, field := range slices.Sorted(maps.Keys(fields)) {
		applyPerformerProposalField(&profile, field, fields[field])
	}
	profile.Measurements = performerProposalMeasurements(fields)
	return profile
}

// proposalFieldInt reads a JSON number, or a number written as a string; 0 otherwise.
func proposalFieldInt(value string) int {
	var number json.Number
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.UseNumber()
	if decoder.Decode(&number) != nil {
		var text string
		if json.Unmarshal([]byte(value), &text) != nil {
			return 0
		}
		number = json.Number(strings.TrimSpace(text))
	}
	parsed, err := number.Float64()
	if err != nil || parsed <= 0 || parsed > 1e6 {
		return 0
	}
	return int(parsed)
}

// performerIDProviderSQL is PerformerIDProvider of the text expression namespace, so a read can
// match a provider ID in SQL as splitHeldIDs.find matches it in Go.
func performerIDProviderSQL(namespace string) string {
	return `(CASE WHEN ` + namespace + ` = 'stashdb' OR left(` + namespace + `, ` + strconv.Itoa(len(stashDBImportNamespacePrefix)) +
		`) = '` + stashDBImportNamespacePrefix + `' THEN 'stashdb'
		WHEN left(` + namespace + `, 10) = 'stash-box:' AND strpos(substr(` + namespace + `, 11), ':') > 0 THEN
			CASE WHEN split_part(` + namespace + `, ':', 2) IN ('theporndb.net', 'theporndb.com') THEN 'theporndb'
			ELSE 'stash-box:' || split_part(` + namespace + `, ':', 2) END
		ELSE ` + namespace + ` END)`
}

// performerProposalHeldIDs is the current provider IDs records hold, as SQL arrays: each ID's
// record, provider (PerformerIDProvider), trimmed ID and the alias key it is held under.
type performerProposalHeldIDs struct{ entities, providers, externalIDs, keys []string }

func (held *performerProposalHeldIDs) add(entityID string, aliases []CatalogEntityAlias) {
	current := []splitAlias{}
	for _, alias := range aliases {
		if alias.RetiredInto == "" && strings.TrimSpace(alias.ExternalID) != "" {
			current = append(current, splitAlias{namespace: alias.Namespace, externalID: alias.ExternalID})
		}
	}
	byProvider := newSplitHeldIDs(current)
	for _, normalized := range slices.Sorted(maps.Keys(byProvider)) {
		provider, externalID, _ := strings.Cut(normalized, "\x00")
		held.entities = append(held.entities, entityID)
		held.providers = append(held.providers, provider)
		held.externalIDs = append(held.externalIDs, externalID)
		held.keys = append(held.keys, byProvider[normalized])
	}
}

// heldIDsSQL is a held(entity_id, provider, external_id, alias_key) relation of the held IDs.
const performerProposalHeldIDsSQL = `held(entity_id, provider, external_id, alias_key) AS (
	SELECT * FROM unnest(CAST(? AS text[]), CAST(? AS text[]), CAST(? AS text[]), CAST(? AS text[])))`

func (held performerProposalHeldIDs) args() []any {
	return []any{nonNilStrings(held.entities), nonNilStrings(held.providers), nonNilStrings(held.externalIDs),
		nonNilStrings(held.keys)}
}

// hydratePerformerProposalProfilesTx fills, in tx, each side's record profile (its resolved
// values) and the provider profile of each ID it holds. Every read names the library: a side
// is a record of the library, and only the library's scenes and studios describe it.
func (database *Database) hydratePerformerProposalProfilesTx(ctx context.Context, tx *sql.Tx, libraryID string,
	sides map[string]PerformerProposalSide) error {
	ids := slices.Sorted(maps.Keys(sides))
	if len(ids) == 0 {
		return nil
	}
	idsSQL := ` IN (` + placeholderList(len(ids)) + `)`
	idArgs := make([]any, len(ids))
	for index, id := range ids {
		idArgs[index] = id
	}
	// The record's own values, as the performer page resolves them (an override, else the best claim).
	columns, args := []string{}, []any{}
	for _, field := range performerProposalProfileFields {
		column, fieldArgs := database.resolvedEntityFieldSQL("entity", field)
		columns, args = append(columns, column), append(args, fieldArgs...)
	}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT entity.id,`+strings.Join(columns, ",")+
		` FROM catalog_entities entity WHERE entity.id`+idsSQL+` AND entity.library_id = ?`),
		append(append(args, idArgs...), libraryID)...)
	if err != nil {
		return fmt.Errorf("resolve performer proposal profiles: %w", err)
	}
	for rows.Next() {
		var id string
		values := make([]string, len(performerProposalProfileFields))
		targets := []any{&id}
		for index := range values {
			targets = append(targets, &values[index])
		}
		if err := rows.Scan(targets...); err != nil {
			_ = rows.Close()
			return err
		}
		side, ok := sides[id]
		if !ok {
			continue
		}
		fields := map[string]string{}
		for index, field := range performerProposalProfileFields {
			if values[index] != "null" {
				fields[field] = values[index]
			}
		}
		// The record's name is the catalog name; its claims only fill the rest.
		delete(fields, "name")
		side.Profile = performerProposalProfileOf(fields)
		side.Profile.Name = side.Entity.Name
		side.Profile.AKACount = len(side.Aliases)
		sides[id] = side
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := database.hydratePerformerProposalStudiosTx(ctx, tx, libraryID, sides, idsSQL, idArgs); err != nil {
		return err
	}
	return database.hydratePerformerProposalProviderProfilesTx(ctx, tx, libraryID, sides, idsSQL, idArgs)
}

// hydratePerformerProposalStudiosTx fills each record's most frequent studios on the library's
// scenes, at most performerProposalStudioLimit each.
func (database *Database) hydratePerformerProposalStudiosTx(ctx context.Context, tx *sql.Tx, libraryID string,
	sides map[string]PerformerProposalSide, idsSQL string, idArgs []any) error {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT entity_id, name FROM (
			SELECT link.entity_id, TRIM(studio.name) AS name, ROW_NUMBER() OVER (PARTITION BY link.entity_id
				ORDER BY COUNT(DISTINCT link.scene_id) DESC, TRIM(studio.name)) AS rank
			FROM scene_entity_relationships link
			JOIN scenes scene ON scene.id = link.scene_id AND scene.library_id = ?
			JOIN scene_entity_relationships credit ON credit.scene_id = link.scene_id
			JOIN catalog_entities studio ON studio.id = credit.entity_id AND studio.kind = ? AND studio.library_id = ?
			WHERE link.entity_id`+idsSQL+` AND TRIM(studio.name) <> ''
			GROUP BY link.entity_id, TRIM(studio.name)) ranked
		WHERE rank <= ? ORDER BY entity_id, rank`),
		append(append([]any{libraryID, string(CatalogEntityStudio), libraryID}, idArgs...), performerProposalStudioLimit)...)
	if err != nil {
		return fmt.Errorf("read performer proposal studios: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		if side, ok := sides[id]; ok {
			side.Profile.Studios = append(side.Profile.Studios, name)
			sides[id] = side
		}
	}
	return rows.Err()
}

// hydratePerformerProposalProviderProfilesTx builds, for each ID a record holds and has not
// retired, the profile from the newest claim of each field that ID's own fetch gave. The read
// attributes each claim as attributeSplitClaims does (by the ID its evidence names, else by the
// external_alias claim of its fetch) and returns only the newest claim per record, ID and field,
// never the record's whole claim history.
func (database *Database) hydratePerformerProposalProviderProfilesTx(ctx context.Context, tx *sql.Tx, libraryID string,
	sides map[string]PerformerProposalSide, idsSQL string, idArgs []any) error {
	var held performerProposalHeldIDs
	for _, id := range slices.Sorted(maps.Keys(sides)) {
		held.add(id, sides[id].ProviderIDs)
	}
	values := map[string]map[string]map[string]string{} // record -> alias key -> field -> value
	if len(held.keys) > 0 {
		fieldArgs := []any{"external_alias"}
		for _, field := range performerProposalProfileFields {
			fieldArgs = append(fieldArgs, field)
		}
		args := append(held.args(), libraryID)
		args = append(append(args, idArgs...), fieldArgs...)
		rows, err := tx.QueryContext(ctx, database.bind(database.performerProposalProviderClaimsSQL(idsSQL, len(fieldArgs))), args...)
		if err != nil {
			return fmt.Errorf("read performer proposal provider claims: %w", err)
		}
		for rows.Next() {
			var entityID, key, field, value string
			if err := rows.Scan(&entityID, &key, &field, &value); err != nil {
				_ = rows.Close()
				return err
			}
			if values[entityID] == nil {
				values[entityID] = map[string]map[string]string{}
			}
			if values[entityID][key] == nil {
				values[entityID][key] = map[string]string{}
			}
			values[entityID][key][field] = value
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for id, side := range sides {
		side.ProviderProfiles = performerProposalProviderProfiles(side.ProviderIDs, values[id])
		sides[id] = side
	}
	return nil
}

// performerProposalProviderClaimsSQL reads the newest claim of each field per record and held ID
// (args: held.args(), the library, the records idsSQL names, then fields field names). It scans
// the records' claims of those fields by relational_metadata_claims_entity_field_idx and returns
// at most one row per record, held ID and field.
func (database *Database) performerProposalProviderClaimsSQL(idsSQL string, fields int) string {
	return `WITH ` + performerProposalHeldIDsSQL + `,
		claims AS (
			SELECT claim.id, claim.entity_id, claim.field_name, claim.value_json, claim.provider, claim.evidence_json,
				claim.created_at, ` + performerIDProviderSQL("TRIM(claim.provider)") + ` AS provider_key,
				` + database.evidenceExternalIDSQL("claim.evidence_doc") + ` AS evidence_id,
				CASE WHEN claim.field_name = 'external_alias' THEN velvet_try_jsonb(claim.value_json) END AS alias_doc
			FROM (SELECT c.id, c.entity_id, c.field_name, c.value_json, c.provider, c.evidence_json, c.created_at,
					` + database.evidenceDocumentSQL("c.evidence_json") + ` AS evidence_doc
				FROM relational_metadata_claims c
				JOIN catalog_entities entity ON entity.id = c.entity_id AND entity.library_id = ?
				WHERE c.entity_id` + idsSQL + ` AND c.field_name IN (` + placeholderList(fields) + `)` +
		database.evidenceDocumentBarrierSQL() + `) claim),
		direct AS (
			SELECT claims.*, by_evidence.alias_key AS evidence_key, by_value.alias_key AS value_key
			FROM claims
			LEFT JOIN held by_evidence ON by_evidence.entity_id = claims.entity_id
				AND by_evidence.provider = claims.provider_key AND by_evidence.external_id = claims.evidence_id
			LEFT JOIN held by_value ON claims.field_name = 'external_alias' AND jsonb_typeof(claims.alias_doc) = 'object'
				AND by_value.entity_id = claims.entity_id
				AND by_value.provider = ` + performerIDProviderSQL("TRIM(COALESCE(claims.alias_doc ->> 'namespace', ''))") + `
				AND by_value.external_id = TRIM(COALESCE(claims.alias_doc ->> 'externalId', ''))),
		fetches AS (
			SELECT DISTINCT ON (entity_id, provider, evidence_json) entity_id, provider, evidence_json, value_key
			FROM direct WHERE evidence_key IS NULL AND value_key IS NOT NULL
			ORDER BY entity_id, provider, evidence_json, id COLLATE "C" DESC)
		SELECT DISTINCT ON (entity_id, belongs, field_name) entity_id, belongs, field_name, value_json FROM (
			SELECT direct.entity_id, COALESCE(direct.evidence_key, direct.value_key, fetches.value_key) AS belongs,
				direct.field_name, direct.value_json, direct.created_at, direct.id
			FROM direct LEFT JOIN fetches ON fetches.entity_id = direct.entity_id AND fetches.provider = direct.provider
				AND fetches.evidence_json = direct.evidence_json
			WHERE direct.field_name <> 'external_alias') attributed
		WHERE belongs IS NOT NULL
		ORDER BY entity_id, belongs, field_name, created_at COLLATE "C" DESC, id COLLATE "C" DESC`
}

// performerProposalProviderProfiles is the profile of each current ID from its fields' newest
// values (by alias key): StashDB first, then by provider and ID; an ID with no claim of its own is
// left out.
func performerProposalProviderProfiles(aliases []CatalogEntityAlias, values map[string]map[string]string) []PerformerProposalProviderProfile {
	current := []splitAlias{}
	for _, alias := range aliases {
		if alias.RetiredInto == "" {
			current = append(current, splitAlias{namespace: alias.Namespace, externalID: alias.ExternalID})
		}
	}
	slices.SortFunc(current, func(first, second splitAlias) int {
		firstStash, secondStash := IsStashDBNamespace(first.namespace), IsStashDBNamespace(second.namespace)
		if firstStash != secondStash {
			if firstStash {
				return -1
			}
			return 1
		}
		return strings.Compare(first.key(), second.key())
	})
	profiles := []PerformerProposalProviderProfile{}
	for _, alias := range current {
		fields := values[alias.key()]
		if len(fields) == 0 {
			continue
		}
		profiles = append(profiles, PerformerProposalProviderProfile{Namespace: alias.namespace,
			ExternalID: alias.externalID, Profile: performerProposalProfileOf(fields)})
		if len(profiles) == performerProposalProviderProfileLimit {
			break
		}
	}
	return profiles
}

// hydratePerformerProposalScenes fills the scenes an item is about: on a record holding several
// StashDB people, the scenes a provider credits one of them on (contested scenes, crediting two,
// first), with each provider profile's count and studios; on a provider ID move, the scenes its
// evidence names; on a pair, the scenes both records are on; on a tie, its scene.
// It reads in tx, the page's read-only transaction, so a page holds one connection, and only the
// library's scenes: at most performerProposalSceneLimit of them, whatever the record's history.
func (database *Database) hydratePerformerProposalScenesTx(ctx context.Context, tx *sql.Tx, libraryID string,
	proposal *PerformerIdentityProposal, evidence performerIdentityEvidence) error {
	if len(proposal.Performers) == 0 {
		return nil
	}
	var err error
	// Who holds each provider ID: the scene credits name IDs, the queue names records.
	type holder struct{ performerID, key string }
	holders := map[string]holder{}
	aliases := []splitAlias{}
	for _, side := range proposal.Performers {
		for _, alias := range side.ProviderIDs {
			if alias.RetiredInto != "" {
				continue
			}
			held := splitAlias{namespace: alias.Namespace, externalID: alias.ExternalID}
			aliases = append(aliases, held)
			key := PerformerIDProvider(alias.Namespace) + "\x00" + strings.TrimSpace(alias.ExternalID)
			if _, seen := holders[key]; !seen {
				holders[key] = holder{performerID: side.Entity.ID, key: held.key()}
			}
		}
	}
	held := newSplitHeldIDs(aliases)
	var sceneIDs []string
	var credited map[string]performerProposalCreditedScenes
	if proposal.Kind == PerformerProposalSplit {
		var splitHeld performerProposalHeldIDs
		splitHeld.add(proposal.Performers[0].Entity.ID, proposal.Performers[0].ProviderIDs)
		if sceneIDs, credited, err = database.performerProposalSplitScenesTx(ctx, tx, libraryID,
			proposal.Performers[0].Entity.ID, splitHeld); err != nil {
			return err
		}
	} else {
		sceneIDs = performerProposalEvidenceSceneIDs(*proposal, evidence)
		if len(sceneIDs) == 0 && len(proposal.Performers) == 2 {
			if sceneIDs, err = database.performerProposalSharedScenesTx(ctx, tx, libraryID, proposal.Performers[0].Entity.ID,
				proposal.Performers[1].Entity.ID); err != nil {
				return err
			}
		}
	}
	if len(sceneIDs) > performerProposalSceneLimit {
		sceneIDs = sceneIDs[:performerProposalSceneLimit]
	}
	if len(sceneIDs) == 0 {
		return nil
	}
	casts, err := database.readPerformerCastTx(ctx, tx, database.claimResolutionNow(),
		`SELECT id AS scene_id FROM scenes WHERE id = ANY(CAST(? AS text[])) AND library_id = ?`, sceneIDs, libraryID)
	if err != nil {
		return err
	}
	titles, studios, err := database.performerProposalSceneFactsTx(ctx, tx, libraryID, sceneIDs)
	if err != nil {
		return err
	}
	type sceneCredits struct {
		credits []PerformerProposalSceneCredit
		stashDB map[string]bool
	}
	byScene := map[string]sceneCredits{}
	for _, scene := range sceneIDs {
		entry := sceneCredits{credits: []PerformerProposalSceneCredit{}, stashDB: map[string]bool{}}
		for _, observation := range casts[scene] {
			for _, credit := range observation.credits {
				key, found := held.find(credit.Namespace, credit.ID)
				if !found {
					continue
				}
				owner := holders[PerformerIDProvider(strings.TrimSpace(credit.Namespace))+"\x00"+strings.TrimSpace(credit.ID)]
				entry.credits = append(entry.credits, PerformerProposalSceneCredit{Provider: observation.providerKey,
					Namespace: credit.Namespace, ExternalID: strings.TrimSpace(credit.ID), Name: strings.TrimSpace(credit.Name),
					PerformerID: owner.performerID})
				if IsStashDBNamespace(observation.providerKey) || IsStashDBNamespace(credit.Namespace) {
					entry.stashDB[key] = true
				}
			}
		}
		byScene[scene] = entry
	}
	// A split's provider profiles count all the record's scenes each ID is credited on, and their
	// studios, not only the scenes shown.
	if proposal.Kind == PerformerProposalSplit {
		side := &proposal.Performers[0]
		// The sides are shared by every item naming the record: count on this item's copy.
		side.ProviderProfiles = slices.Clone(side.ProviderProfiles)
		for index := range side.ProviderProfiles {
			profile := &side.ProviderProfiles[index]
			scenes := credited[splitAlias{namespace: profile.Namespace, externalID: profile.ExternalID}.key()]
			profile.Profile.SceneCount, profile.Profile.HasSceneCount = scenes.count, true
			names := slices.Sorted(maps.Keys(scenes.studios))
			slices.SortStableFunc(names, func(first, second string) int { return scenes.studios[second] - scenes.studios[first] })
			if len(names) > performerProposalStudioLimit {
				names = names[:performerProposalStudioLimit]
			}
			profile.Profile.Studios = names
		}
	}
	ordered := slices.Clone(sceneIDs)
	if proposal.Kind == PerformerProposalSplit {
		ordered = slices.DeleteFunc(ordered, func(scene string) bool { return len(byScene[scene].stashDB) == 0 })
		slices.SortStableFunc(ordered, func(first, second string) int {
			return min(len(byScene[second].stashDB), 2) - min(len(byScene[first].stashDB), 2)
		})
	}
	if len(ordered) > performerProposalSceneLimit {
		ordered = ordered[:performerProposalSceneLimit]
	}
	proposal.Scenes = []PerformerProposalScene{}
	for _, scene := range ordered {
		title, ok := titles[scene]
		if !ok {
			continue
		}
		proposal.Scenes = append(proposal.Scenes, PerformerProposalScene{ID: scene, Title: title, Studio: studios[scene],
			Credits: byScene[scene].credits})
	}
	return nil
}

// performerProposalEvidenceSceneIDs is the scenes a provider ID move's evidence names, contradicting
// ones first, or a tie's scene.
func performerProposalEvidenceSceneIDs(proposal PerformerIdentityProposal, evidence performerIdentityEvidence) []string {
	scenes := []string{}
	add := func(id string) {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(scenes, id) {
			scenes = append(scenes, id)
		}
	}
	if proposal.Kind == PerformerProposalTie {
		add(proposal.SceneID)
	}
	for _, move := range evidence.Rehomes {
		for _, group := range [][]performerRehomeScene{move.Contradicting, move.Disagreeing, move.Agreeing, move.Unconfirmed} {
			for _, scene := range group {
				add(scene.SceneID)
			}
		}
	}
	return scenes
}

// performerProposalCreditedScenes is how many of a record's scenes credit one ID it holds, and
// how many of those are each studio's.
type performerProposalCreditedScenes struct {
	count   int
	studios map[string]int
}

// performerProposalSplitScenesTx chooses, in SQL, the scenes a split item shows: the library's
// scenes of the record on which a provider credits a StashDB ID it holds, those crediting two
// first, at most performerProposalSceneLimit. With them it counts, per ID the record holds
// (alias key), all the record's scenes crediting it and their studios. A credit names an ID as
// splitHeldIDs.find does: its namespace, else the provider's, by PerformerIDProvider.
func (database *Database) performerProposalSplitScenesTx(ctx context.Context, tx *sql.Tx, libraryID, entityID string,
	held performerProposalHeldIDs) ([]string, map[string]performerProposalCreditedScenes, error) {
	credited := map[string]performerProposalCreditedScenes{}
	if len(held.keys) == 0 {
		return nil, credited, nil
	}
	unexpired, expiryArgs := unexpiredClaimSQL(sceneProviderClaimExpiry, "p", "c", database.claimResolutionNow())
	creditNamespace := `TRIM(CASE WHEN COALESCE(entry -> 'performer' ->> 'namespace', '') = '' THEN p.provider_key
		ELSE entry -> 'performer' ->> 'namespace' END)`
	args := append(held.args(), libraryID, entityID)
	args = append(args, expiryArgs...)
	args = append(args, string(CatalogEntityStudio), libraryID, performerProposalSceneLimit)
	rows, err := tx.QueryContext(ctx, database.bind(`WITH `+performerProposalHeldIDsSQL+`,
		credits AS MATERIALIZED (
			SELECT DISTINCT c.scene_id, held.alias_key,
				(held.provider = 'stashdb' OR `+performerIDProviderSQL("p.provider_key")+` = 'stashdb') AS stashdb
			FROM scene_entity_relationships link
			JOIN scenes scene ON scene.id = link.scene_id AND scene.library_id = ?
			JOIN scene_provider_metadata_claims c ON c.scene_id = link.scene_id AND c.field_name = 'performers'
			JOIN metadata_providers p ON p.id = c.provider_id
			CROSS JOIN LATERAL jsonb_array_elements(`+performerCastJSONSQL("c.value_json")+`) entry
			JOIN held ON held.external_id = TRIM(entry -> 'performer' ->> 'id')
				AND held.provider = `+performerIDProviderSQL(creditNamespace)+`
			WHERE link.entity_id = ? AND `+latestSceneProviderObservationSQL+` AND `+unexpired+`),
		studio_of AS (
			SELECT scenes.scene_id, COALESCE((SELECT TRIM(studio.name) FROM scene_entity_relationships link
				JOIN catalog_entities studio ON studio.id = link.entity_id AND studio.kind = ? AND studio.library_id = ?
				WHERE link.scene_id = scenes.scene_id ORDER BY link.position, studio.id LIMIT 1), '') AS studio
			FROM (SELECT DISTINCT scene_id FROM credits) scenes)
		SELECT 'count' AS row_kind, credits.alias_key, studio_of.studio, COUNT(DISTINCT credits.scene_id) AS scenes, '' AS scene_id
		FROM credits JOIN studio_of ON studio_of.scene_id = credits.scene_id
		GROUP BY credits.alias_key, studio_of.studio
		UNION ALL
		SELECT * FROM (
			SELECT 'scene', '', '', 0, scene_id FROM credits GROUP BY scene_id HAVING bool_or(stashdb)
			ORDER BY LEAST(COUNT(DISTINCT alias_key) FILTER (WHERE stashdb), 2) DESC, scene_id COLLATE "C" LIMIT ?) shown`),
		args...)
	if err != nil {
		return nil, nil, fmt.Errorf("read performer proposal split scenes: %w", err)
	}
	defer rows.Close()
	scenes := []string{}
	for rows.Next() {
		var kind, key, studio, scene string
		var count int
		if err := rows.Scan(&kind, &key, &studio, &count, &scene); err != nil {
			return nil, nil, err
		}
		if kind == "scene" {
			scenes = append(scenes, scene)
			continue
		}
		entry := credited[key]
		if entry.studios == nil {
			entry.studios = map[string]int{}
		}
		entry.count += count
		if studio != "" {
			entry.studios[studio] += count
		}
		credited[key] = entry
	}
	return scenes, credited, rows.Err()
}

// performerProposalSharedScenesTx is the library's scenes both records are on.
func (database *Database) performerProposalSharedScenesTx(ctx context.Context, tx *sql.Tx, libraryID, first,
	second string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT one.scene_id FROM scene_entity_relationships one
		JOIN scene_entity_relationships other ON other.scene_id = one.scene_id AND other.entity_id = ?
		JOIN scenes scene ON scene.id = one.scene_id AND scene.library_id = ?
		WHERE one.entity_id = ? ORDER BY one.scene_id LIMIT ?`), second, libraryID, first, performerProposalSceneLimit)
	if err != nil {
		return nil, fmt.Errorf("read performer proposal shared scenes: %w", err)
	}
	defer rows.Close()
	scenes := []string{}
	for rows.Next() {
		var scene string
		if err := rows.Scan(&scene); err != nil {
			return nil, err
		}
		scenes = append(scenes, scene)
	}
	return scenes, rows.Err()
}

// performerProposalSceneFactsTx is each of the library's scenes' title and studio.
func (database *Database) performerProposalSceneFactsTx(ctx context.Context, tx *sql.Tx, libraryID string,
	sceneIDs []string) (map[string]string, map[string]string, error) {
	titles, studios := map[string]string{}, map[string]string{}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT scene.id, scene.title, COALESCE((SELECT studio.name
		FROM scene_entity_relationships link JOIN catalog_entities studio ON studio.id = link.entity_id AND studio.kind = ?
			AND studio.library_id = scene.library_id
		WHERE link.scene_id = scene.id ORDER BY link.position, studio.id LIMIT 1), '')
		FROM scenes scene WHERE scene.id = ANY(CAST(? AS text[])) AND scene.library_id = ?`),
		string(CatalogEntityStudio), sceneIDs, libraryID)
	if err != nil {
		return nil, nil, fmt.Errorf("read performer proposal scenes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, title, studio string
		if err := rows.Scan(&id, &title, &studio); err != nil {
			return nil, nil, err
		}
		titles[id], studios[id] = title, strings.TrimSpace(studio)
	}
	return titles, studios, rows.Err()
}
