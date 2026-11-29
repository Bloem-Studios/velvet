package metadata_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

var errRunOptionsAccepted = errors.New("run options accepted")

// acceptedRunRepository stops a run at its first storage read, so a test can
// tell options the run accepted from options it refused.
type acceptedRunRepository struct{ metadata.Repository }

func (acceptedRunRepository) GetMetadataProvider(context.Context, string) (storage.MetadataProvider, error) {
	return storage.MetadataProvider{}, errRunOptionsAccepted
}

// TestRunOptionsValidation pins the run-option combinations the metadata
// module refuses on each of its entry points, and the validator error behind
// each refusal that HTTP and jobs share.
func TestRunOptionsValidation(t *testing.T) {
	service := metadata.New(acceptedRunRepository{}, metadata.Config{})
	long := func(length int) string { return strings.Repeat("a", length) }
	cases := []struct {
		name    string
		options metadata.RunOptions
		invalid bool
		cause   error
	}{
		{name: "plain"},
		{name: "search", options: metadata.RunOptions{SearchQuery: "query"}},
		{name: "external id", options: metadata.RunOptions{ExternalID: "remote"}},
		{name: "background", options: metadata.RunOptions{Background: true}},
		{name: "gallery pull", options: metadata.RunOptions{PullGalleries: true}},
		{name: "blank search in background", options: metadata.RunOptions{Background: true, SearchQuery: " "}},
		{name: "blank search with gallery pull", options: metadata.RunOptions{PullGalleries: true, SearchQuery: " "}},
		{name: "search at limit", options: metadata.RunOptions{SearchQuery: " " + long(500) + " "}},
		{name: "external id at limit", options: metadata.RunOptions{ExternalID: long(512)}},
		{name: "search too long", options: metadata.RunOptions{SearchQuery: long(501)}, invalid: true},
		{name: "external id too long", options: metadata.RunOptions{ExternalID: long(513)}, invalid: true},
		{name: "search and external id", options: metadata.RunOptions{SearchQuery: "q", ExternalID: "e"}, invalid: true,
			cause: metadata.ErrRunLookupConflict},
		{name: "background search", options: metadata.RunOptions{Background: true, SearchQuery: "q"}, invalid: true,
			cause: metadata.ErrRunLookupConflict},
		{name: "background external id", options: metadata.RunOptions{Background: true, ExternalID: "e"}, invalid: true,
			cause: metadata.ErrRunLookupConflict},
		{name: "gallery pull search", options: metadata.RunOptions{PullGalleries: true, SearchQuery: "q"}, invalid: true,
			cause: metadata.ErrRunGalleryPullCombined},
		{name: "gallery pull external id", options: metadata.RunOptions{PullGalleries: true, ExternalID: "e"}, invalid: true,
			cause: metadata.ErrRunGalleryPullCombined},
		{name: "gallery pull background", options: metadata.RunOptions{PullGalleries: true, Background: true}, invalid: true,
			cause: metadata.ErrRunGalleryPullCombined},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			for entry, run := range map[string]func() error{
				"RunWithOptions": func() error {
					_, err := service.RunWithOptions(context.Background(), "provider", "entity", "admin", test.options)
					return err
				},
				"RunWithIDOptions": func() error {
					_, err := service.RunWithIDOptions(context.Background(), "provider", "entity", "admin", "run", test.options)
					return err
				},
			} {
				err := run()
				if test.invalid && !errors.Is(err, storage.ErrMetadataProviderInvalid) {
					t.Fatalf("%s accepted %#v: %v", entry, test.options, err)
				}
				if test.cause != nil && !errors.Is(err, test.cause) {
					t.Fatalf("%s refused %#v with %v, want cause %v", entry, test.options, err, test.cause)
				}
				if !test.invalid && !errors.Is(err, errRunOptionsAccepted) {
					t.Fatalf("%s refused %#v: %v", entry, test.options, err)
				}
			}
		})
	}
}
