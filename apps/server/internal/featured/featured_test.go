package featured

import (
	"fmt"
	"math"
	"slices"
	"testing"
)

func TestFamilyKeyMergesOnlyReviewedDuplicates(t *testing.T) {
	for _, pair := range [][2]string{
		{"Doggy Style", "Doggystyle"},
		{"Doggie-Style", "doggy style"},
		{"Doggy", "Doggystyle"},
		{"Blond Hair", "Blonde Hair"},
		{"Grey Hair", "Gray Hair"},
		{"Coloured Hair", "Colored Hair"},
		{"Teen (18-22)", "Teen"},
		{"Teen (18–22)", "Teen [18+]"},
		{"Anal", "Anal Sex"},
		{"Oral", "Oral Sex"},
		{"Missionary Position", "Missionary"},
		{"Café", "cafe"},
	} {
		if FamilyKey(pair[0]) != FamilyKey(pair[1]) {
			t.Errorf("%q (%q) and %q (%q) should be one family", pair[0], FamilyKey(pair[0]), pair[1], FamilyKey(pair[1]))
		}
	}
	// Gender and sex qualifiers are part of the tag.
	for _, pair := range [][2]string{
		{"Solo Female", "Solo"},
		{"Solo Male", "Solo"},
		{"Solo Female", "Solo Male"},
		{"Trans Female", "Trans Male"},
		{"Lesbian Sex", "Lesbian"},
		{"Group Sex", "Group"},
		{"Teen Male", "Teen"},
		{"Teen Girl (18–22)", "Teen"},
		{"Blonde Hair (Female)", "Blonde Hair"},
		{"Standing Sex", "Standing"},
		{"Boy Girl", "Boy"},
		{"Reverse Cowgirl", "Cowgirl"},
		{"Big Tits", "Tits"},
	} {
		if FamilyKey(pair[0]) == FamilyKey(pair[1]) {
			t.Errorf("%q and %q should stay apart (both %q)", pair[0], pair[1], FamilyKey(pair[0]))
		}
	}
	if FamilyKey("(18-22)") != "" || FamilyKey("!!!") != "" {
		t.Fatal("a name with no words has no key")
	}
}

func TestGroupsUseNamesAndAliasesButNotParentLinks(t *testing.T) {
	tags := []Tag{
		{ID: "a", Name: "Doggy Style"},
		{ID: "b", Name: "Doggystyle"},
		{ID: "c", Name: "Rear Entry", Aliases: []string{"Doggy style"}},
		{ID: "d", Name: "Cunnilingus"},
		{ID: "e", Name: "Oral"},
		{ID: "f", Name: "Blowjob"},
		{ID: "g", Name: "Solo Female"},
		{ID: "h", Name: "Solo"},
	}
	got := Groups(tags)
	want := [][]string{{"a", "b", "c"}, {"d"}, {"e"}, {"f"}, {"g"}, {"h"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
}

func TestEligibilityFromStashDBCategoriesAndTheFallbackRules(t *testing.T) {
	cases := []struct {
		tag  Tag
		want bool
	}{
		{Tag{Name: "Cowgirl", Category: "Position", CategoryGroup: "ACTION"}, true},
		{Tag{Name: "Anal", Category: "Sex Acts", CategoryGroup: "ACTION"}, true},
		{Tag{Name: "Office", Category: "Location", CategoryGroup: "SCENE"}, true},
		{Tag{Name: "Romantic", Category: "Theme", CategoryGroup: "SCENE"}, true},
		{Tag{Name: "MILF", Category: "Age", CategoryGroup: "PEOPLE"}, true},
		{Tag{Name: "Couple", Category: "Role", CategoryGroup: "PEOPLE"}, true},
		{Tag{Name: "Brown Hair", Category: "Hair Color", CategoryGroup: "PEOPLE"}, false},
		{Tag{Name: "Caucasian", Category: "Ethnicity", CategoryGroup: "PEOPLE"}, false},
		{Tag{Name: "Petite", Category: "Body Type", CategoryGroup: "PEOPLE"}, false},
		{Tag{Name: "Lingerie", Category: "Clothing", CategoryGroup: "PEOPLE"}, false},
		{Tag{Name: "4K Available", Category: "Production", CategoryGroup: "SCENE"}, false},
		{Tag{Name: "POV", Category: "Camera Angle", CategoryGroup: "SCENE"}, false},
		{Tag{Name: "Something", Category: "Miscellaneous", CategoryGroup: "SCENE"}, false},
		{Tag{Name: "Freckles", Category: "Unusual Things", CategoryGroup: "PEOPLE"}, false},
		{Tag{Name: "Dancing", Category: "Unusual Things", CategoryGroup: "SCENE"}, true},
		// No category: the fallback list and token rules decide.
		{Tag{Name: "Hairless Pussy"}, false},
		{Tag{Name: "Tattoos"}, false},
		{Tag{Name: "Tattooed"}, false},
		{Tag{Name: "Pierced Nipples"}, false},
		{Tag{Name: "Tits"}, false},
		{Tag{Name: "Huge Tits"}, false},
		{Tag{Name: "Small Natural Tits"}, false},
		{Tag{Name: "Blue Eyes"}, false},
		{Tag{Name: "Hazel Eyes"}, false},
		{Tag{Name: "Blonde Hair (Female)"}, false},
		{Tag{Name: "Brown Hair"}, false},
		{Tag{Name: "Blond Hair"}, false},
		// British spellings are folded before the word rules.
		{Tag{Name: "Coloured Hair"}, false},
		{Tag{Name: "Colored Hair"}, false},
		{Tag{Name: "Face"}, false},
		{Tag{Name: "Indoors"}, false},
		{Tag{Name: "All Sex"}, false},
		{Tag{Name: "Pussy"}, false},
		{Tag{Name: "POV"}, false},
		{Tag{Name: "Point of View"}, false},
		{Tag{Name: "180°"}, false},
		{Tag{Name: "VR 180"}, false},
		{Tag{Name: "8K"}, false},
		{Tag{Name: "2160p"}, false},
		{Tag{Name: "4320p"}, false},
		{Tag{Name: "1440p"}, false},
		{Tag{Name: "60 FPS"}, false},
		{Tag{Name: "69"}, true},
		{Tag{Name: "4K Available"}, false},
		// Acts and themes that name a body part or a format word stay eligible.
		{Tag{Name: "Pussy Licking"}, true},
		{Tag{Name: "Ass Worship"}, true},
		{Tag{Name: "POV Blowjob"}, true},
		{Tag{Name: "Massage"}, true},
		{Tag{Name: "Outdoors"}, true},
		{Tag{Name: "Solo Female"}, true},
		{Tag{Name: "Facial"}, true},
		{Tag{Name: "Face Sitting"}, true},
		{Tag{Name: "Facesitting"}, true},
	}
	for _, item := range cases {
		if got, reason := TagEligible(item.tag); got != item.want {
			t.Errorf("%s (%s/%s): eligible=%v (%s), want %v", item.tag.Name, item.tag.Category, item.tag.CategoryGroup,
				got, reason, item.want)
		}
	}
}

// fixtureInput builds an input from tag → scene numbers; scene n has studio
// "s<n % studios>" (none when studios is 0) and a cover when n is even.
func fixtureInput(tags []Tag, scenes map[string][]int32, sceneCount, studios int) Input {
	input := Input{Tags: tags, Groups: Groups(tags), TagScenes: scenes, OverlapThreshold: DefaultOverlapThreshold}
	for n := range sceneCount {
		scene := Scene{ID: fmt.Sprintf("scene-%03d", n), AddedUnixNano: int64(n)}
		if studios > 0 {
			scene.Studios = []string{fmt.Sprintf("s%d", n%studios)}
		}
		if n%2 == 0 {
			scene.CoverAssetID = fmt.Sprintf("cover-%03d", n)
		}
		input.Scenes = append(input.Scenes, scene)
	}
	return input
}

func span(from, to int32) []int32 {
	result := []int32{}
	for n := from; n < to; n++ {
		result = append(result, n)
	}
	return result
}

func pickNames(picks []Pick) []string {
	names := []string{}
	for _, pick := range picks {
		names = append(names, pick.Name)
	}
	return names
}

func TestSelectScoresMergesSkipsAndPicksDiverseFamilies(t *testing.T) {
	tags := []Tag{
		{ID: "doggy1", Name: "Doggy Style", Category: "Position", CategoryGroup: "ACTION"},
		{ID: "doggy2", Name: "Doggystyle"},
		{ID: "outdoor", Name: "Outdoor", Category: "Location", CategoryGroup: "SCENE"},
		{ID: "yard", Name: "Backyard", Category: "Location", CategoryGroup: "SCENE"},
		{ID: "hair", Name: "Brown Hair", Category: "Hair Color", CategoryGroup: "PEOPLE"},
		{ID: "onestudio", Name: "House Style", Category: "Theme", CategoryGroup: "SCENE"},
		{ID: "massage", Name: "Massage"},
		{ID: "single", Name: "Kitchen"},
	}
	scenes := map[string][]int32{
		"doggy1":    span(0, 30),
		"doggy2":    span(20, 50),                                   // merged: the family has scenes 0–49
		"outdoor":   span(50, 90),                                   // 40 scenes
		"yard":      span(60, 92),                                   // 32 scenes, 30 shared with Outdoor: overlap 0.94, skipped at 0.7
		"hair":      span(0, 100),                                   // appearance: never featured
		"onestudio": {0, 10, 20, 30, 40, 50, 60, 70, 80, 90, 1, 11}, // 12 scenes but two studios: below Massage
		"massage":   span(90, 100),                                  // 10 scenes, no category, eligible
		"single":    {5},                                            // one scene: always last
	}
	input := fixtureInput(tags, scenes, 100, 10)
	picks := Select(input)
	if names := pickNames(picks); !slices.Equal(names, []string{"Doggy Style", "Outdoor", "Massage", "House Style"}) {
		t.Fatalf("picks = %v", names)
	}
	doggy := picks[0]
	if doggy.SceneCount != 50 || doggy.StudioCount != 10 || !slices.Equal(doggy.TagIDs, []string{"doggy1", "doggy2"}) ||
		!slices.Equal(doggy.Members, []string{"doggy1", "doggy2"}) {
		t.Fatalf("doggy family = %+v", doggy)
	}
	if math.Abs(doggy.Score-math.Log(51)*math.Log(12)) > 1e-9 {
		t.Fatalf("score = %v", doggy.Score)
	}
	// The newest scene with a cover: 48 (49 has none).
	if doggy.CoverScene != "scene-048" || doggy.CoverAsset != "cover-048" {
		t.Fatalf("cover = %s %s", doggy.CoverScene, doggy.CoverAsset)
	}
	// Raising the threshold above Backyard's overlap keeps it; Kitchen (one
	// scene, inside Doggy's set) is still skipped as overlapping.
	input.OverlapThreshold = 0.95
	if names := pickNames(Select(input)); !slices.Contains(names, "Backyard") {
		t.Fatalf("threshold 0.95 still skipped Backyard: %v", names)
	}
	// Under a content type that hides Doggy Style's scenes, the family is
	// named by its most-used remaining member and keeps both members.
	hidden := fixtureInput(tags, map[string][]int32{"doggy1": {}, "doggy2": span(20, 50)}, 100, 10)
	picks = Select(hidden)
	if len(picks) != 1 || picks[0].Name != "Doggystyle" || !slices.Equal(picks[0].TagIDs, []string{"doggy2"}) ||
		!slices.Equal(picks[0].Members, []string{"doggy2", "doggy1"}) {
		t.Fatalf("hidden picks = %+v", picks)
	}
}

func TestOneSceneFamiliesRankLastAndStudioLessLibrariesStillRank(t *testing.T) {
	tags := []Tag{{ID: "a", Name: "Alpha"}, {ID: "b", Name: "Beta"}, {ID: "c", Name: "Gamma"}}
	// No studios at all: scores are ln(1 + scenes) × ln 2, never zero.
	input := fixtureInput(tags, map[string][]int32{"a": {0}, "b": {1, 2}, "c": {3, 4, 5}}, 6, 0)
	picks := Select(input)
	if names := pickNames(picks); !slices.Equal(names, []string{"Gamma", "Beta", "Alpha"}) {
		t.Fatalf("studio-less picks = %v", names)
	}
	if picks[2].Score <= 0 {
		t.Fatal("a one-scene family still scores above zero")
	}
	// A one-scene family with many studios still ranks after two scenes and one studio.
	input = fixtureInput(tags, map[string][]int32{"a": {0}, "b": {1, 2}}, 3, 0)
	input.Scenes[0].Studios = []string{"s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8"}
	input.Scenes[1].Studios = []string{"s1"}
	if names := pickNames(Select(input)); !slices.Equal(names, []string{"Beta", "Alpha"}) {
		t.Fatalf("one-scene ordering = %v", names)
	}
}

func TestFamilyOfCountsAPinnedFamilyEvenWhenIneligible(t *testing.T) {
	tags := []Tag{{ID: "hair", Name: "Brown Hair"}, {ID: "hair2", Name: "Brown  hair!"}, {ID: "x", Name: "Other"}}
	input := fixtureInput(tags, map[string][]int32{"hair": {0, 1}, "hair2": {1, 2}}, 3, 2)
	if len(Select(input)) != 0 {
		t.Fatal("appearance is not selected")
	}
	pick, ok := FamilyOf(input, "hair2")
	if !ok || pick.SceneCount != 3 || len(pick.Members) != 2 || !slices.Contains(pick.Members, "hair") {
		t.Fatalf("pinned family = %+v %v", pick, ok)
	}
	if _, ok := FamilyOf(input, "x"); ok {
		t.Fatal("a family with no scene is not shown")
	}
}

func TestSelectIsDeterministicAndCapped(t *testing.T) {
	tags := []Tag{}
	scenes := map[string][]int32{}
	for n := range MaxPicks + 20 {
		id := fmt.Sprintf("tag-%03d", n)
		tags = append(tags, Tag{ID: id, Name: fmt.Sprintf("Theme %03d", n), Category: "Theme", CategoryGroup: "SCENE"})
		scenes[id] = []int32{int32(2 * n), int32(2*n + 1)} // disjoint, equal scores
	}
	input := fixtureInput(tags, scenes, 2*(MaxPicks+20), 7)
	first := pickNames(Select(input))
	if len(first) != MaxPicks || first[0] != "Theme 000" {
		t.Fatalf("picks = %d, first %q", len(first), first[0])
	}
	slices.Reverse(input.Tags)
	input.Groups = Groups(input.Tags)
	if second := pickNames(Select(input)); !slices.Equal(first, second) {
		t.Fatal("pick order depends on input order")
	}
	if Overlap([]int32{1, 2, 3, 4}, []int32{3, 4}) != 1 || Overlap([]int32{1, 2}, []int32{3}) != 0 {
		t.Fatal("overlap is shared over the smaller set")
	}
}
