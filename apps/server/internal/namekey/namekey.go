// Package namekey is the one rule Velvet uses to decide that two names are the
// same name (2026-11-09). It is for matching only: displayed names
// stay exactly as a provider or person wrote them.
package namekey

import (
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Version names the rule. Stored keys made under another version are made
// again: 1 lower-cased and replaced & before dropping trailing punctuation;
// 2 case-folds and drops trailing punctuation first.
const Version = "2"

// quote and dash styles that compare equal.
var styles = strings.NewReplacer(
	"’", "'", "‘", "'", "ʼ", "'", "“", `"`, "”", `"`, "″", `"`,
	"‐", "-", "–", "-", "—", "-", "−", "-",
)

// Key is name's match key:
//
//   - NFKC, so full-width and compatibility forms fold to their plain form;
//   - a full Unicode case fold (Straße and STRASSE, σ and ς compare equal);
//   - one quote style for ' ’ ‘ ʼ, one for " “ ” ″, and one dash for - ‐ – — −;
//   - whitespace runs collapse to one space, and the ends are trimmed;
//   - trailing . , ! ? ; : are dropped;
//   - then "&" standing alone as a word reads "and".
//
// Apostrophes and inner dots stay: Don't and Dont differ, as do A.J. and AJ.
// Accents stay significant: Chloé and Chloe differ. Key is idempotent: a key
// is its own key.
func Key(name string) string {
	// Invalid UTF-8 would stop the transformers part way; replace it first.
	// The steps settle in one or two passes; repeat them until the key no
	// longer changes so that a key is always its own key.
	key := strings.ToValidUTF8(name, "�")
	for range 4 {
		next := normalize(key)
		if next == key {
			break
		}
		key = next
	}
	return key
}

func normalize(name string) string {
	// Styles go first, because NFKC turns ″ into two primes, and again after,
	// for the quotes and dashes NFKC and folding produce. Folding can leave a
	// string NFKC changes, so NFKC runs again after it. Lower case after the
	// fold settles the scripts whose fold is upper case (Cherokee folds ꮻ
	// to Ꮻ but Ꮻ to ꮻ), so a key stays its own key.
	folded := styles.Replace(name)
	folded = styles.Replace(norm.NFKC.String(folded))
	folded = styles.Replace(norm.NFKC.String(strings.ToLower(cases.Fold().String(folded))))
	key := strings.Join(strings.FieldsFunc(folded, unicode.IsSpace), " ")
	for {
		trimmed := strings.TrimRightFunc(strings.TrimRight(key, ".,!?;:"), unicode.IsSpace)
		if trimmed == key {
			break
		}
		key = trimmed
	}
	words := strings.Split(key, " ")
	for index, word := range words {
		if word == "&" {
			words[index] = "and"
		}
	}
	return strings.Join(words, " ")
}
