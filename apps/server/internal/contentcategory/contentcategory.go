// Package contentcategory is the one rule Velvet uses for the All, Straight,
// Gay and Trans content setting: rule v3 (with the solo rule of 2026-11-19),
// which replaces the earlier hide-only rule. Each of Straight, Gay and Trans
// selects scenes, and a scene can be in several; All lists everything.
//
// Genders decide first, from each performer's resolved gender (an override
// wins; storage keeps it resolved):
//
//   - any trans performer (intersex and non-binary are grouped with trans for
//     now): Trans;
//   - a woman and a man, in any group: Straight;
//   - two or more performers, all women or all men: Gay (girl-girl is Gay);
//   - a solo woman or a solo man: Straight only (v3: Gay needs two or more).
//
// When some performers' genders are unknown, the known ones decide if they
// can (a trans performer, a woman with a man, two or more of one gender);
// otherwise, and when no performer's gender is known, the scene's category
// tags decide, and with none it is Straight. A scene with no performers is
// in the categories its tags name, or All only. Tags never override genders
// that decide: a woman and a man tagged "gay" stay Straight.
//
// A tag names a category when its name holds one of that category's
// keywords as whole words of its match key (see Tokens), so "ts" in "Big
// Tits" names nothing.
//
// api/fixtures/content-category-cases.json holds the lists and a case for
// every rule, which Core, Web's device-local copy and the native clients all
// check.
package contentcategory

import (
	"strings"
	"unicode"

	"github.com/Velvet-Project/velvet-server/internal/namekey"
)

// Version names the rule. Storage keeps every derived value (each tag's
// categories, each performer's resolved gender, each scene's categories and
// each performer's membership); a change to the rule bumps Version and ships
// with a storage migration that computes them again. Version 3 (2026-11-19)
// makes a solo woman or man Straight only.
const Version = "3"

// Category is a content setting value. All, the empty value, lists
// everything.
type Category string

const (
	All      Category = ""
	Straight Category = "straight"
	Gay      Category = "gay"
	Trans    Category = "trans"
)

// Categories lists the categories that select, in bit order.
var Categories = []Category{Straight, Gay, Trans}

// Parse reads a category parameter: empty is All; anything else must be
// straight, gay or trans exactly.
func Parse(value string) (Category, bool) {
	switch category := Category(value); category {
	case All, Straight, Gay, Trans:
		return category, true
	}
	return All, false
}

// Mask holds one bit per category: a tag's categories, or a scene's. Zero is
// a scene in All only.
type Mask int64

// Bit is the category's bit in a Mask; All has none.
func (category Category) Bit() Mask {
	switch category {
	case Straight:
		return 1
	case Gay:
		return 2
	case Trans:
		return 4
	}
	return 0
}

// TagKeywords are the keywords by which a tag names each category.
var TagKeywords = map[Category][]string{
	Straight: {"straight", "heterosexual", "male-female", "mf", "boy-girl", "bg"},
	Gay:      {"gay", "homosexual", "male-male", "mm", "boy-boy", "bb"},
	Trans: {"trans", "transgender", "transsexual", "ts", "tgirl", "shemale", "ladyboy", "crossdresser", "sissy",
		"femboy", "mtf", "ftm"},
}

// GenderGroup is what the rule reads of a performer's gender.
type GenderGroup string

const (
	Unknown GenderGroup = "unknown"
	Woman   GenderGroup = "woman"
	Man     GenderGroup = "man"
	// TransGroup holds trans performers, and for now intersex and
	// non-binary ones (an open question).
	TransGroup GenderGroup = "trans"
)

// GenderGroups lists the normalised genders (NormalizeGender) of each group;
// any other gender, and none, is Unknown.
var GenderGroups = map[GenderGroup][]string{
	Woman: {"female", "woman"},
	Man:   {"male", "man"},
	TransGroup: {"transgender_female", "transgender_male", "trans", "transgender", "trans_female", "trans_male",
		"trans_woman", "trans_man", "intersex", "non_binary", "nonbinary"},
}

// GroupOf is the group of a gender, as stored or as a provider wrote it.
func GroupOf(gender string) GenderGroup {
	normalized := NormalizeGender(strings.TrimSpace(gender))
	for _, group := range []GenderGroup{Woman, Man, TransGroup} {
		for _, listed := range GenderGroups[group] {
			if listed == normalized {
				return group
			}
		}
	}
	return Unknown
}

// keywordTokens holds each category's keywords already split into tokens.
var keywordTokens = func() map[Category][][]string {
	result := map[Category][][]string{}
	for category, keywords := range TagKeywords {
		for _, keyword := range keywords {
			result[category] = append(result[category], Tokens(keyword))
		}
	}
	return result
}()

// Tokens splits a name's match key (namekey.Key: NFKC, case-folded, quote
// and dash styles unified, whitespace collapsed) into words. A word is a
// longest run of letters, digits and combining marks; spaces, hyphens,
// slashes, brackets, apostrophes, dots and every other character separate
// words. "Male-Male" and "male / male" are both the words male, male.
func Tokens(name string) []string {
	return strings.FieldsFunc(namekey.Key(name), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
	})
}

// matches reports whether keyword's words appear in tokens as consecutive
// whole words. The keyword's last word also matches that word plus a plural
// "s" (tgirls, shemales).
func matches(tokens, keyword []string) bool {
	if len(keyword) == 0 {
		return false
	}
	last := len(keyword) - 1
	for start := 0; start+len(keyword) <= len(tokens); start++ {
		matched := true
		for offset, word := range keyword {
			token := tokens[start+offset]
			if token != word && (offset != last || token != word+"s") {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// TagCategories is the set of categories a tag with this name names.
func TagCategories(name string) Mask {
	tokens := Tokens(name)
	var mask Mask
	for _, category := range Categories {
		for _, keyword := range keywordTokens[category] {
			if matches(tokens, keyword) {
				mask |= category.Bit()
				break
			}
		}
	}
	return mask
}

// NormalizeGender lower-cases a gender and reads each space or hyphen as an
// underscore, so "Transgender Female", "transgender-female" and
// TRANSGENDER_FEMALE are one gender. Storage keeps genders normalised.
func NormalizeGender(gender string) string {
	return strings.NewReplacer(" ", "_", "-", "_").Replace(strings.ToLower(gender))
}

// Decision is a scene's categories, and how they were decided.
type Decision struct {
	Categories Mask
	// Mixed is a scene where some performers' genders are known and some
	// are not.
	Mixed bool
	// Fallback is a scene with performers whose genders did not decide: the
	// tags did, or with no category tag it is Straight.
	Fallback bool
}

// Decide applies the rule to a scene: its performers' genders (one entry
// per performer, "" for unknown) and the categories its tags name.
func Decide(genders []string, tags Mask) Decision {
	var women, men, trans, unknown int
	for _, gender := range genders {
		switch GroupOf(gender) {
		case Woman:
			women++
		case Man:
			men++
		case TransGroup:
			trans++
		default:
			unknown++
		}
	}
	return DecideCounts(women, men, trans, unknown, tags)
}

// DecideCounts is Decide for a scene's performers counted by gender group.
func DecideCounts(women, men, trans, unknown int, tags Mask) Decision {
	known := women + men + trans
	if known+unknown == 0 {
		return Decision{Categories: tags}
	}
	var decided Mask
	if trans > 0 {
		decided |= Trans.Bit()
	}
	if women > 0 && men > 0 {
		decided |= Straight.Bit()
	}
	if trans == 0 && known >= 2 && (women == known || men == known) {
		decided |= Gay.Bit()
	}
	if unknown == 0 && known == 1 && trans == 0 {
		// A solo woman or a solo man: Straight only (rule v3).
		decided |= Straight.Bit()
	}
	decision := Decision{Categories: decided, Mixed: known > 0 && unknown > 0}
	if decided != 0 {
		return decision
	}
	decision.Fallback = true
	decision.Categories = tags
	if decision.Categories == 0 {
		decision.Categories = Straight.Bit()
	}
	return decision
}
