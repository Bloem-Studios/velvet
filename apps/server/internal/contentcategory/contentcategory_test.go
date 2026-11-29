package contentcategory_test

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/contentcategory"
	"github.com/Velvet-Project/velvet-server/internal/namekey"
)

type fixture struct {
	Version      string              `json:"version"`
	TagKeywords  map[string][]string `json:"tagKeywords"`
	GenderGroups map[string][]string `json:"genderGroups"`
	Tags         []struct {
		Name       string   `json:"name"`
		Key        string   `json:"key"`
		Words      []string `json:"words"`
		Categories []string `json:"categories"`
	} `json:"tags"`
	Keys []struct {
		Name string `json:"name"`
		Key  string `json:"key"`
	} `json:"keys"`
	Genders []struct {
		Gender string `json:"gender"`
		Group  string `json:"group"`
	} `json:"genders"`
	Scenes []struct {
		Name       string   `json:"name"`
		Performers []string `json:"performers"`
		Tags       []string `json:"tags"`
		Categories []string `json:"categories"`
		Mixed      bool     `json:"mixed"`
		Fallback   bool     `json:"fallback"`
	} `json:"scenes"`
}

func readFixture(t *testing.T) fixture {
	t.Helper()
	raw, err := os.ReadFile("../../api/fixtures/content-category-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var value fixture
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func names(mask contentcategory.Mask) []string {
	result := []string{}
	for _, category := range contentcategory.Categories {
		if mask&category.Bit() != 0 {
			result = append(result, string(category))
		}
	}
	return result
}

// The shared fixture is the list every client checks its copy against, so
// Core's lists must be the fixture's lists exactly.
func TestFixtureHoldsCoreLists(t *testing.T) {
	value := readFixture(t)
	if value.Version != contentcategory.Version {
		t.Fatalf("fixture version %q, rule version %q", value.Version, contentcategory.Version)
	}
	if len(value.TagKeywords) != len(contentcategory.Categories) {
		t.Errorf("tagKeywords has %d categories", len(value.TagKeywords))
	}
	for _, category := range contentcategory.Categories {
		if got := contentcategory.TagKeywords[category]; !slices.Equal(value.TagKeywords[string(category)], got) {
			t.Errorf("tagKeywords[%s] = %v in the fixture, %v in Core", category, value.TagKeywords[string(category)], got)
		}
	}
	for group, genders := range value.GenderGroups {
		if got := contentcategory.GenderGroups[contentcategory.GenderGroup(group)]; !slices.Equal(genders, got) {
			t.Errorf("genderGroups[%s] = %v in the fixture, %v in Core", group, genders, got)
		}
	}
	if len(value.GenderGroups) != len(contentcategory.GenderGroups) {
		t.Errorf("genderGroups has %d groups, Core %d", len(value.GenderGroups), len(contentcategory.GenderGroups))
	}
}

func TestFixtureTagCases(t *testing.T) {
	for _, item := range readFixture(t).Tags {
		if got := names(contentcategory.TagCategories(item.Name)); !slices.Equal(got, item.Categories) {
			t.Errorf("tag %q (words %q) names %v, want %v", item.Name, contentcategory.Tokens(item.Name), got, item.Categories)
		}
		if key := namekey.Key(item.Name); key != item.Key {
			t.Errorf("tag %q has key %q in the fixture, %q in Core", item.Name, item.Key, key)
		}
		if words := contentcategory.Tokens(item.Name); !slices.Equal(words, item.Words) && len(words)+len(item.Words) > 0 {
			t.Errorf("tag %q has words %q in the fixture, %q in Core", item.Name, item.Words, words)
		}
	}
}

// Clients reproduce namekey.Key; these are Core's keys for names that
// exercise each of its steps.
func TestFixtureKeysAreCoreKeys(t *testing.T) {
	for _, item := range readFixture(t).Keys {
		if key := namekey.Key(item.Name); key != item.Key {
			t.Errorf("Key(%q) = %q, fixture %q", item.Name, key, item.Key)
		}
	}
}

func TestFixtureGenderCases(t *testing.T) {
	for _, item := range readFixture(t).Genders {
		if got := contentcategory.GroupOf(item.Gender); string(got) != item.Group {
			t.Errorf("gender %q is in group %q, want %q", item.Gender, got, item.Group)
		}
	}
}

// Every row of the rule table, and the
// fallbacks, decide a scene's categories as the fixture says, on every
// client.
func TestFixtureSceneCases(t *testing.T) {
	for _, item := range readFixture(t).Scenes {
		var tags contentcategory.Mask
		for _, name := range item.Tags {
			tags |= contentcategory.TagCategories(name)
		}
		decision := contentcategory.Decide(item.Performers, tags)
		if got := names(decision.Categories); !slices.Equal(got, item.Categories) {
			t.Errorf("%s: categories %v, want %v", item.Name, got, item.Categories)
		}
		if decision.Mixed != item.Mixed || decision.Fallback != item.Fallback {
			t.Errorf("%s: mixed %t, fallback %t; want %t, %t", item.Name, decision.Mixed, decision.Fallback,
				item.Mixed, item.Fallback)
		}
	}
}

func TestTagCategoriesMask(t *testing.T) {
	for _, test := range []struct {
		name string
		want contentcategory.Mask
	}{
		{"Big Tits", 0},
		{"Cumming", 0},
		{"Gay", contentcategory.Gay.Bit()},
		{"Straight", contentcategory.Straight.Bit()},
		{"TS", contentcategory.Trans.Bit()},
		{"Gay Trans", contentcategory.Gay.Bit() | contentcategory.Trans.Bit()},
		{"", 0},
		{"   ", 0},
	} {
		if got := contentcategory.TagCategories(test.name); got != test.want {
			t.Errorf("TagCategories(%q) = %b, want %b", test.name, got, test.want)
		}
	}
}

func TestTokensSplitTheMatchKeyIntoWords(t *testing.T) {
	for name, want := range map[string][]string{
		"Big Tits":         {"big", "tits"},
		"Male-Male":        {"male", "male"},
		"Boy/Girl":         {"boy", "girl"},
		"Straight (MF)":    {"straight", "mf"},
		"  TRANS   woman ": {"trans", "woman"},
		"Ｔｇｉｒｌ":            {"tgirl"},
		"Don't":            {"don", "t"},
		"Tuxly & Vesta":    {"tuxly", "and", "vesta"},
		"Chloé":            {"chloé"},
		"!!":               nil,
	} {
		if got := contentcategory.Tokens(name); !slices.Equal(got, want) {
			t.Errorf("Tokens(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestParseAcceptsOnlyTheEnum(t *testing.T) {
	for value, want := range map[string]contentcategory.Category{
		"": contentcategory.All, "straight": contentcategory.Straight, "gay": contentcategory.Gay, "trans": contentcategory.Trans,
	} {
		if got, ok := contentcategory.Parse(value); !ok || got != want {
			t.Errorf("Parse(%q) = %q, %v", value, got, ok)
		}
	}
	for _, value := range []string{"all", "Straight", " gay", "bi", "trans "} {
		if _, ok := contentcategory.Parse(value); ok {
			t.Errorf("Parse(%q) accepted", value)
		}
	}
}

func TestNormalizeGender(t *testing.T) {
	for value, want := range map[string]string{
		"Transgender Female": "transgender_female", "transgender-male": "transgender_male",
		"NON_BINARY": "non_binary", "Female": "female",
	} {
		if got := contentcategory.NormalizeGender(value); got != want {
			t.Errorf("NormalizeGender(%q) = %q, want %q", value, got, want)
		}
	}
}
