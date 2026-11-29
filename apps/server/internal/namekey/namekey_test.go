package namekey_test

import (
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/namekey"
)

// One match key wherever Velvet decides two names
// are the same.
func TestKeyEquatesTheKnownVariants(t *testing.T) {
	for _, pair := range [][2]string{
		{"Name of Scene", "Name Of Scene"},
		{"Name  of   Scene", "Name of Scene"},
		{"Don't Stop", "Don’t Stop"},
		{"Don‘t Stop", "Donʼt Stop"},
		{`Say "Hi"`, "Say “Hi”"},
		{"Say ″Hi″", `Say "Hi"`},
		{"Studio Name.", "Studio Name"},
		{"Studio Name!?", "Studio Name"},
		{"Tuxly & Vesta", "Tuxly and Vesta"},
		{"Tuxly & Vesta", "Tuxly And Vesta"},
		{"Blanket – Raw", "Blanket - Raw"},
		{"Blanket — Raw", "Blanket ‐ Raw"},
		{"Blanket − Raw", "Blanket - Raw"},
		{"Ｔｕｘｌｙ", "Tuxly"},
		{"ＡＺＱ　Girls", "AZQ Girls"},
		{"  ÉLODIE  ", "élodie"},
		// A full Unicode case fold, not lower case.
		{"Straße", "STRASSE"},
		{"ΟΔΥΣΣΕΥΣ", "οδυσσευς"},
		{"Σίσυφος", "ςίσυφος"},
		// Trailing punctuation goes before & reads and.
		{"Studio &.", "Studio and"},
		{"Studio & !", "Studio And"},
	} {
		if namekey.Key(pair[0]) != namekey.Key(pair[1]) {
			t.Errorf("Key(%q) = %q, Key(%q) = %q; want equal", pair[0], namekey.Key(pair[0]), pair[1], namekey.Key(pair[1]))
		}
	}
}

func TestKeyKeepsMeaningfulDifferences(t *testing.T) {
	for _, pair := range [][2]string{
		{"Chloé", "Chloe"},
		{"A&B", "A and B"}, // & joins words only when it stands alone
		{"Fumes.test", "Fakes com"},
		{"Studio-X", "Studio X"},
		{"Dont", "Don't"},
	} {
		if namekey.Key(pair[0]) == namekey.Key(pair[1]) {
			t.Errorf("Key(%q) == Key(%q) = %q; want different", pair[0], pair[1], namekey.Key(pair[0]))
		}
	}
}

// trickyNames are inputs where one normalization step can expose work for
// another.
var trickyNames = []string{"Studio &.", "Studio & !", "& .", "&", " & & ", "Tod &. Jory", "Straße.", "ΣΑΣ",
	"Ｓｔｕｄｉｏ　＆．", "Say ″Hi″.", "ﬁ & ﬂ", "Ǆemal", "İstanbul", "x – – y ;", "ﬀ...", "ẞ", "a & b",
	"ẛ̣", "ΐ", "Å & Å", "x　&　y!"}

// Key is a fixed point: a key is its own key.
func TestKeyIsIdempotent(t *testing.T) {
	for _, name := range trickyNames {
		if key := namekey.Key(name); namekey.Key(key) != key {
			t.Errorf("Key(%q) = %q but Key(%q) = %q", name, key, key, namekey.Key(key))
		}
	}
}

func FuzzKeyIsIdempotent(f *testing.F) {
	for _, name := range trickyNames {
		f.Add(name)
	}
	f.Fuzz(func(t *testing.T, name string) {
		if key := namekey.Key(name); namekey.Key(key) != key {
			t.Errorf("Key(%q) = %q but Key(%q) = %q", name, key, key, namekey.Key(key))
		}
	})
}

func TestKeyOfPunctuationOnlyIsEmpty(t *testing.T) {
	for _, name := range []string{"", "   ", "...", "!?"} {
		if got := namekey.Key(name); got != "" {
			t.Errorf("Key(%q) = %q, want empty", name, got)
		}
	}
}
