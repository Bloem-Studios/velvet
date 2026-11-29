package httpapi_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The published contract says what a tile's count is and is not, and how ties
// order: clients must not promise a viewer that the count
// equals their own filtered Scenes list.
func TestFeaturedCategoryContractStatesTheCountAndTheOrder(t *testing.T) {
	payload, err := os.ReadFile(filepath.Join("..", "..", "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	contract := regexp.MustCompile(`\s+`).ReplaceAllString(string(payload), " ")
	for _, want := range []string{
		"It is not a viewer's count",
		"Viewer filters are not applied",
		"ties by the most-used member's folded name (case, accents and punctuation ignored) and then its tag ID",
		"as of `computedAt`",
	} {
		if !strings.Contains(contract, want) {
			t.Errorf("openapi.yaml does not say %q", want)
		}
	}
	if strings.Contains(contract, "matches the scene list filtered by that tag") {
		t.Error("the contract still promises the count equals the filtered scene list")
	}
}
