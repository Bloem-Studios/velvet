package featured

import (
	"slices"
	"testing"
)

// Equal scores order by the folded name, not the stored bytes: "Ébène" sorts
// as "ebene", before "Fun", although its first byte (0xC3) sorts after 'F'.
func TestEqualScoresOrderByTheFoldedName(t *testing.T) {
	tags := []Tag{{ID: "z", Name: "Fun"}, {ID: "y", Name: "Ébène"}, {ID: "x", Name: "dance"}}
	scenes := map[string][]int32{"z": {0, 1}, "y": {2, 3}, "x": {4, 5}}
	input := fixtureInput(tags, scenes, 6, 6)
	if got := pickNames(Select(input)); !slices.Equal(got, []string{"dance", "Ébène", "Fun"}) {
		t.Fatalf("order = %v", got)
	}
}
