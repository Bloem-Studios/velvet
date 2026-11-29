// Package featured calculates the Categories page's featured tiles. It is
// pure: storage loads a library's tags, their
// scenes and studios, and this package groups duplicate tags into families,
// keeps the genre-type families, scores them and picks a diverse set. The
// rules here are the reviewed ones; changing a table changes every library's
// featured set, so each change ships with its tests.
package featured

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Tag is one catalog tag and what Core knows about it.
type Tag struct {
	ID   string
	Name string
	// Category and CategoryGroup are the tag's StashDB category name and group
	// (ACTION, SCENE or PEOPLE), empty when no stash-box provider sent one.
	Category      string
	CategoryGroup string
	// Aliases are the provider's other names for the tag.
	Aliases []string
}

// ageRange is a bracketed age or number range such as "(18-22)", "(18–22)",
// "[18+]" or "(30)". Only these are dropped: a bracketed word such as
// "(Female)" is part of the name, because gender and sex qualifiers make
// different tags ("Solo Female" is not "Solo").
var ageRange = regexp.MustCompile(`[(\[]\s*\d+\s*(?:[-–—~]\s*\d*\s*|\+\s*)?[)\]]`)

// SpellingVariants is the reviewed table of word spellings that mean the same
// word. Every other word is compared as written (after folding).
var SpellingVariants = map[string]string{
	"blond":    "blonde",
	"grey":     "gray",
	"colour":   "color",
	"coloured": "colored",
	"doggie":   "doggy",
}

// Equivalences is the reviewed table of whole names (family keys) that are the
// same tag. Nothing is merged by stripping words: "Lesbian Sex" and "Lesbian",
// "Group Sex" and "Group", "Solo Female" and "Solo" stay apart unless listed.
var Equivalences = map[string]string{
	"analsex":            "anal",
	"oralsex":            "oral",
	"doggy":              "doggystyle",
	"missionaryposition": "missionary",
	"cowgirlposition":    "cowgirl",
}

// nameTokens folds a name to its comparable words: compatibility form, accents
// and case folded, bracketed age ranges removed, punctuation as separators,
// spelling variants unified.
func nameTokens(name string) []string {
	folded := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFKD.String(name))
	folded = ageRange.ReplaceAllString(folded, " ")
	tokens := strings.FieldsFunc(folded, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for index, token := range tokens {
		if variant, ok := SpellingVariants[token]; ok {
			tokens[index] = variant
		}
	}
	return tokens
}

// FamilyKey is the exact normalisation that finds duplicate tags: the name's
// words (see nameTokens) joined without spaces, so "Doggy Style" and
// "Doggystyle" agree, then the reviewed equivalence table. A name with no
// words has no key and joins no family by name.
func FamilyKey(name string) string {
	key := strings.Join(nameTokens(name), "")
	if equivalent, ok := Equivalences[key]; ok {
		return equivalent
	}
	return key
}

// Groups puts duplicate tags together and returns each group's tag IDs in
// input order. Tags join when they share a family key, by name or by a
// provider alias (StashDB's own evidence that two names are one tag).
//
// Parent links are not read: a tag hierarchy ("Oral" over "Blowjob") is not
// duplication, and merging through it collapses whole branches. Featuring a
// parent and a child both is already handled by the diversity rule when their
// scenes overlap; when they do not, the two are different scene sets and may
// both be featured.
func Groups(tags []Tag) [][]string {
	parent := make([]int, len(tags))
	for index := range parent {
		parent[index] = index
	}
	var find func(int) int
	find = func(index int) int {
		for parent[index] != index {
			parent[index] = parent[parent[index]]
			index = parent[index]
		}
		return index
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			if rb < ra {
				ra, rb = rb, ra
			}
			parent[rb] = ra
		}
	}
	byKey := map[string]int{}
	link := func(index int, name string) {
		key := FamilyKey(name)
		if key == "" {
			return
		}
		if other, ok := byKey[key]; ok {
			union(index, other)
		} else {
			byKey[key] = index
		}
	}
	for index, tag := range tags {
		link(index, tag.Name)
	}
	for index, tag := range tags {
		for _, alias := range tag.Aliases {
			link(index, alias)
		}
	}
	members := map[int][]string{}
	order := []int{}
	for index, tag := range tags {
		root := find(index)
		if _, seen := members[root]; !seen {
			order = append(order, root)
		}
		members[root] = append(members[root], tag.ID)
	}
	result := make([][]string, 0, len(order))
	for _, root := range order {
		result = append(result, slices.Clone(members[root]))
	}
	return result
}
