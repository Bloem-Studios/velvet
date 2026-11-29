package httpapi_test

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A directory search answers alias matches after name matches, each with matchedAlias, on the full
// and summary paths, and its cursor walk keeps that order.
func TestDirectorySearchAnswersAliasMatchesWithTheMatchedAlias(t *testing.T) {
	fixture := newDirectoryFixture(t, "Corinne", "Quill Fenwick", "Somebody")
	provider, err := fixture.database.CreateMetadataProvider(context.Background(), storage.CreateMetadataProviderParams{
		LibraryID: fixture.library.ID, Key: "profiles", Name: "Profiles", Version: "1", AllowedFields: []string{"aliases"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.AccumulateMetadataClaims(context.Background(), provider.ID, fixture.performer["Quill Fenwick"],
		[]storage.ProviderMetadataClaim{{Field: "aliases", ValueJSON: json.RawMessage(`["Corinne"]`),
			EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 100, ObservedAt: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{fixture.base, fixture.summary} {
		page := readDirectory(t, fixture.routes, path+"&q=corinne&limit=5", nil)
		items := page.body["items"].([]any)
		if names := directoryNames(page.body); !slices.Equal(names, []string{"Corinne", "Quill Fenwick"}) {
			t.Fatalf("%s: %v", path, names)
		}
		if aka, _ := items[1].(map[string]any)["matchedAlias"].(string); aka != "Corinne" {
			t.Fatalf("%s: matchedAlias %q", path, aka)
		}
		if _, present := items[0].(map[string]any)["matchedAlias"]; present {
			t.Fatalf("%s: a name match carries matchedAlias", path)
		}
	}
	walked, next := walkPage(t, fixture.routes, fixture.summary+"&q=corinne&limit=1")
	more, _ := walkPage(t, fixture.routes, fixture.summary+"&q=corinne&limit=1&cursor="+url.QueryEscape(next))
	if walked = append(walked, more...); !slices.Equal(walked, []string{fixture.performer["Corinne"], fixture.performer["Quill Fenwick"]}) {
		t.Fatalf("cursor walk %v", walked)
	}
}
