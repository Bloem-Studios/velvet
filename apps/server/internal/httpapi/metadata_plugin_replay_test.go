package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// replayedMetadataPlugin answers every metadata fetch with one recorded
// plugin envelope. Recordings live with the metadata package's parity
// fixtures (copied from velvet-plugins).
type replayedMetadataPlugin struct {
	plugin extensions.MetadataProviderPlugin
	result extensions.MetadataProviderResult
	calls  []extensions.MetadataProviderCall
}

func recordedStashBoxPlugin(t *testing.T, name string) *replayedMetadataPlugin {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "metadata", "testdata", "plugin-parity", "stashbox", "cases", name,
		"envelope.json"))
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Contract   string                              `json:"contract"`
		Outcome    string                              `json:"outcome"`
		Claims     []extensions.MetadataFetchClaim     `json:"claims"`
		Candidates []extensions.MetadataFetchCandidate `json:"candidates"`
		Failure    *extensions.MetadataFetchFailure    `json:"failure"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&envelope); err != nil {
		t.Fatal(err)
	}
	return &replayedMetadataPlugin{plugin: extensions.MetadataProviderPlugin{ID: storage.MetadataStashBoxPluginID,
		Version: "0.0.0", State: extensions.MetadataPluginReady,
		Contracts: []string{"metadata-provider.v1", "metadata-provider.v2"}, ProviderEndpointHosts: true},
		result: extensions.MetadataProviderResult{Contract: envelope.Contract, Outcome: envelope.Outcome,
			Claims: envelope.Claims, Candidates: envelope.Candidates, Failure: envelope.Failure}}
}

func (plugin *replayedMetadataPlugin) MetadataProviderPlugin(context.Context, string) (extensions.MetadataProviderPlugin, error) {
	return plugin.plugin, nil
}

func (plugin *replayedMetadataPlugin) InvokeMetadataProvider(_ context.Context, id string,
	call extensions.MetadataProviderCall) (extensions.MetadataProviderResult, error) {
	plugin.calls = append(plugin.calls, call)
	if id != plugin.plugin.ID {
		return extensions.MetadataProviderResult{}, extensions.ErrMetadataProviderUnavailable
	}
	result := plugin.result
	result.Plugin = plugin.plugin
	return result, nil
}

func (plugin *replayedMetadataPlugin) InvokeMetadataCandidateImages(context.Context, string,
	extensions.MetadataCandidateImagesCall) (extensions.MetadataCandidateImagesResult, error) {
	return extensions.MetadataCandidateImagesResult{}, errors.New("candidate images were not recorded")
}

// replaceImageSetImages rewrites the images of a recorded image-set claim and
// its raw images claim; with no images it removes both claims.
func (plugin *replayedMetadataPlugin) replaceImageSetImages(t *testing.T, field string, images []map[string]any) {
	t.Helper()
	claims := plugin.result.Claims[:0]
	for _, value := range plugin.result.Claims {
		switch value.Field {
		case "images":
			if len(images) == 0 {
				continue
			}
			raw := []map[string]any{}
			for _, image := range images {
				raw = append(raw, map[string]any{"id": image["externalId"], "url": image["url"],
					"width": image["width"], "height": image["height"]})
			}
			value.Value = mustTestJSON(t, raw)
		case field:
			if len(images) == 0 {
				continue
			}
			var set map[string]any
			if err := json.Unmarshal(value.Value, &set); err != nil {
				t.Fatal(err)
			}
			set["images"] = images
			value.Value = mustTestJSON(t, set)
		}
		claims = append(claims, value)
	}
	plugin.result.Claims = claims
}

func mustTestJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}
