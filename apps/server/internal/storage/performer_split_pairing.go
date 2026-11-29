package storage

import "slices"

// Pairing a record's IDs into people (StashDB IDs stay separate, and the other providers cross-pollinate).
// A record holds several people only when it holds two
// StashDB people: StashDB IDs that StashDB's own word does not join (a redirect, or one fetch of its
// record listing both). Each other provider's ID (or IDs that provider joined) goes with the StashDB
// person the evidence names best:
//
//   - each scene whose provider claims name both counts three;
//   - each studio both appear for, through those scenes, counts one;
//   - the same country counts one, and different known countries rule the person out;
//   - disambiguations sharing a word count one, and known disambiguations sharing none rule the
//     person out.
//
// Several of one provider's IDs may go with one person (ThePornDB has duplicates of its own). An ID
// the evidence names nobody for stays with the person who keeps the record. Two equal best matches
// make the record ambiguous: it is left whole for a person to decide.

// splitFacts is what pairing reads about one record.
type splitFacts struct {
	// tiesToKeeper puts an ID tied between two StashDB people with the keeper instead of leaving the
	// record whole: an administrator decided the record's StashDB people are different.
	tiesToKeeper bool
	// operatorIDs stay on the record where the operator placed them.
	operatorIDs map[string]bool
	// aliases are the record's IDs, oldest first.
	aliases []splitAlias
	// redirects are the provider's own joins: its redirects and the IDs one fetch listed.
	redirects []storedProviderRedirect
	// countries, birth dates and disambiguations are what each ID's own claims say (keyed by
	// alias key).
	countries       map[string]string
	birthDates      map[string]string
	disambiguations map[string][]string
	nameKeys        map[string]map[string]bool
	// scenes maps each scene the record is on to the held IDs its provider claims name; studios
	// maps a scene to its studios.
	scenes  map[string][]string
	studios map[string][]string
}

// splitPeople is the pairing: people[0] keeps the record. unmatched counts the other providers'
// IDs that stayed with it because the evidence named no StashDB person.
type splitPeople struct {
	people    [][]string
	unmatched int
	ambiguous bool
}

type splitPerson struct {
	keys     []string
	provider string
}

// pairSplitPeople pairs a record's IDs into people. It returns no people unless the record holds
// two StashDB people.
func pairSplitPeople(facts splitFacts) splitPeople {
	// One provider's IDs: the same ID under two spellings, or IDs the provider joined (through any
	// intermediate the record does not hold), are one group: groupProviderIDs, the grouping the
	// StashDB guard uses too.
	ids := make([]heldProviderID, 0, len(facts.aliases))
	for _, alias := range facts.aliases {
		ids = append(ids, heldProviderID{namespace: alias.namespace, externalID: alias.externalID})
	}
	byProvider := map[string][]splitPerson{}
	for provider, groups := range groupProviderIDs(ids, facts.redirects) {
		for _, group := range groups {
			person := splitPerson{provider: provider}
			for _, id := range group {
				person.keys = append(person.keys, splitAlias{namespace: id.namespace, externalID: id.externalID}.key())
			}
			byProvider[provider] = append(byProvider[provider], person)
		}
	}
	stash := byProvider[strictIDProvider]
	if len(stash) < 2 {
		return splitPeople{}
	}
	people := make([][]string, 0, len(stash))
	for _, person := range stash {
		people = append(people, append([]string(nil), person.keys...))
	}
	evidence := newSplitEvidence(facts)
	providers := []string{}
	for provider := range byProvider {
		if provider != strictIDProvider {
			providers = append(providers, provider)
		}
	}
	slices.Sort(providers)
	unmatched := 0
	for _, provider := range providers {
		for _, group := range byProvider[provider] {
			if slices.ContainsFunc(group.keys, func(key string) bool { return facts.operatorIDs[key] }) {
				people[0] = append(people[0], group.keys...)
				continue
			}
			// Compared with each StashDB person's own IDs only, so the order IDs pair in does not
			// change the answer.
			best, bestScore, bestShared, tied := -1, 0, 0, false
			for partner, person := range stash {
				score, shared, ruledOut := evidence.score(group.keys, person.keys)
				switch {
				case ruledOut || score <= 0:
				case shared > bestShared || shared == bestShared && score > bestScore:
					best, bestScore, bestShared, tied = partner, score, shared, false
				case shared == bestShared && score == bestScore:
					tied = true
				}
			}
			switch {
			case tied && !facts.tiesToKeeper:
				return splitPeople{ambiguous: true}
			case tied:
				people[0] = append(people[0], group.keys...)
				unmatched++
			case best < 0:
				people[0] = append(people[0], group.keys...)
				unmatched++
			default:
				people[best] = append(people[best], group.keys...)
			}
		}
	}
	return splitPeople{people: people, unmatched: unmatched}
}

// splitEvidence indexes a record's facts for scoring.
type splitEvidence struct {
	facts    splitFacts
	scenesOf map[string][]string // alias key -> scenes naming it
}

func newSplitEvidence(facts splitFacts) splitEvidence {
	evidence := splitEvidence{facts: facts, scenesOf: map[string][]string{}}
	for scene, named := range facts.scenes {
		for _, key := range named {
			evidence.scenesOf[key] = append(evidence.scenesOf[key], scene)
		}
	}
	return evidence
}

// score is the evidence that the IDs in person and partner are one person, or ruledOut when their
// countries, birth dates or disambiguations disagree: a contradiction rules a partner out before
// any corroboration counts (a ThePornDB ID born in 1980 went with a StashDB person
// born in 1990 they shared scenes with).
func (evidence splitEvidence) score(person, partner []string) (score, shared int, ruledOut bool) {
	known := func(values map[string]string, keys []string) string {
		for _, key := range keys {
			if value := values[key]; value != "" {
				return value
			}
		}
		return ""
	}
	country := func(keys []string) string { return known(evidence.facts.countries, keys) }
	if first, second := known(evidence.facts.birthDates, person), known(evidence.facts.birthDates, partner); first != "" && second != "" {
		if birthDatesDiffer(first, second) {
			return 0, 0, true
		}
		score++
	}
	disambiguations := func(keys []string) []string {
		values := []string{}
		for _, key := range keys {
			values = append(values, evidence.facts.disambiguations[key]...)
		}
		return values
	}
	if first, second := country(person), country(partner); first != "" && second != "" {
		if first != second {
			return 0, 0, true
		}
		score++
	}
	if first, second := disambiguations(person), disambiguations(partner); len(first) > 0 && len(second) > 0 {
		if disambiguationsConflict(first, second) {
			return 0, 0, true
		}
		score++
	}
	scenes := func(keys []string) map[string]bool {
		found := map[string]bool{}
		for _, key := range keys {
			for _, scene := range evidence.scenesOf[key] {
				found[scene] = true
			}
		}
		return found
	}
	if evidence.facts.nameKeys != nil {
		first, second := map[string]bool{}, map[string]bool{}
		for _, id := range person {
			for key := range evidence.facts.nameKeys[id] {
				first[key] = true
			}
		}
		for _, id := range partner {
			for key := range evidence.facts.nameKeys[id] {
				second[key] = true
			}
		}
		if !nameKeysIntersect(first, second) {
			return 0, 0, true
		}
	}
	personScenes, partnerScenes := scenes(person), scenes(partner)
	personStudios, partnerStudios := map[string]bool{}, map[string]bool{}
	for scene := range personScenes {
		if partnerScenes[scene] {
			score += 3
			shared++
		}
		for _, studio := range evidence.facts.studios[scene] {
			personStudios[studio] = true
		}
	}
	for scene := range partnerScenes {
		for _, studio := range evidence.facts.studios[scene] {
			partnerStudios[studio] = true
		}
	}
	for studio := range personStudios {
		if partnerStudios[studio] {
			score++
		}
	}
	return score, shared, false
}
