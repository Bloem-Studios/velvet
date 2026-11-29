package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The stash-box and TMDB parity fixtures are copied from velvet-plugins
// plugins/metadata-stashbox/testdata/cases and plugins/metadata-tmdb/testdata.
// built-in.json (built-in-claims.json for TMDB) is what Core's built-in
// adapter produced from fetchWithAdapter for the case's recorded provider
// responses, captured before that adapter was removed; envelope.json is the
// plugin's answer to the same responses. These tests replay each envelope
// through fetchFromPlugin, the layer that replaced fetchWithAdapter, and
// require Core to keep exactly what the built-in adapter kept.

type stashBoxParityCase struct {
	Provider struct {
		Key           string   `json:"key"`
		Name          string   `json:"name"`
		AllowedFields []string `json:"allowedFields"`
		IncludeDrafts bool     `json:"includeDrafts"`
	} `json:"provider"`
	Entity        extensions.MetadataFetchEntity `json:"entity"`
	HoldForReview bool                           `json:"holdForReview"`
}

type builtInParityRecord struct {
	Outcome    string                   `json:"outcome"`
	Failure    string                   `json:"failure"`
	Claims     []builtInParityClaim     `json:"claims"`
	Candidates []builtInParityCandidate `json:"candidates"`
}

type builtInParityClaim struct {
	Field      string          `json:"field"`
	Value      json.RawMessage `json:"value"`
	Evidence   json.RawMessage `json:"evidence"`
	Confidence float64         `json:"confidence"`
	Authority  int64           `json:"authority"`
}

type builtInParityCandidate struct {
	ExternalID  string          `json:"externalId"`
	DisplayName string          `json:"displayName"`
	Evidence    json.RawMessage `json:"evidence"`
	Unavailable bool            `json:"unavailable"`
}

// recordedEnvelope decodes a plugin's recorded answer strictly, as the
// extension host does.
func recordedEnvelope(t *testing.T, path string) extensions.MetadataProviderResult {
	t.Helper()
	var envelope struct {
		Contract   string                              `json:"contract"`
		Outcome    string                              `json:"outcome"`
		Claims     []extensions.MetadataFetchClaim     `json:"claims"`
		Candidates []extensions.MetadataFetchCandidate `json:"candidates"`
		Failure    *extensions.MetadataFetchFailure    `json:"failure"`
	}
	decoder := json.NewDecoder(bytes.NewReader(readParityFile(t, path)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&envelope); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return extensions.MetadataProviderResult{Contract: envelope.Contract, Outcome: envelope.Outcome,
		Claims: envelope.Claims, Candidates: envelope.Candidates, Failure: envelope.Failure}
}

func readParityFile(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "plugin-parity", path))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// replayedPlugin answers every fetch with one recorded envelope.
type replayedPlugin struct {
	plugin extensions.MetadataProviderPlugin
	result extensions.MetadataProviderResult
	calls  []extensions.MetadataProviderCall
}

func (plugin *replayedPlugin) MetadataProviderPlugin(context.Context, string) (extensions.MetadataProviderPlugin, error) {
	return plugin.plugin, nil
}

func (plugin *replayedPlugin) InvokeMetadataProvider(_ context.Context, _ string,
	call extensions.MetadataProviderCall) (extensions.MetadataProviderResult, error) {
	plugin.calls = append(plugin.calls, call)
	result := plugin.result
	result.Plugin = plugin.plugin
	return result, nil
}

func (plugin *replayedPlugin) InvokeMetadataCandidateImages(context.Context, string,
	extensions.MetadataCandidateImagesCall) (extensions.MetadataCandidateImagesResult, error) {
	return extensions.MetadataCandidateImagesResult{}, errors.New("not recorded")
}

// parityRepository records what fetchFromPlugin keeps; it needs no catalog.
type parityRepository struct {
	Repository
	candidates []storage.MetadataMatchCandidateInput
	events     []storage.MetadataProviderEvent
}

func (repository *parityRepository) UpsertMetadataMatchCandidates(_ context.Context, _, _, _ string,
	values []storage.MetadataMatchCandidateInput, _ time.Time) ([]storage.MetadataMatchCandidate, error) {
	repository.candidates = append(repository.candidates, values...)
	return nil, nil
}

func (repository *parityRepository) RecordMetadataProviderEvent(_ context.Context, event storage.MetadataProviderEvent) error {
	repository.events = append(repository.events, event)
	return nil
}

func TestStashBoxPluginKeepsWhatTheBuiltInAdapterKeptForEveryRecordedCase(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join("testdata", "plugin-parity", "stashbox", "cases"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 29 {
		t.Fatalf("stash-box parity cases are missing: %d", len(entries))
	}
	for _, entry := range entries {
		name := entry.Name()
		t.Run(name, func(t *testing.T) {
			directory := filepath.Join("stashbox", "cases", name)
			var recorded stashBoxParityCase
			if err := json.Unmarshal(readParityFile(t, filepath.Join(directory, "case.json")), &recorded); err != nil {
				t.Fatal(err)
			}
			var builtIn builtInParityRecord
			if err := json.Unmarshal(readParityFile(t, filepath.Join(directory, "built-in.json")), &builtIn); err != nil {
				t.Fatal(err)
			}
			provider := storage.MetadataProvider{ID: "provider-1", LibraryID: "library-1", Key: recorded.Provider.Key,
				Name: recorded.Provider.Name, Adapter: storage.MetadataProviderAdapterPlugin,
				PluginID: storage.MetadataStashBoxPluginID, Endpoint: "https://stashdb.org/graphql",
				AllowedFields: recorded.Provider.AllowedFields, IncludeDrafts: recorded.Provider.IncludeDrafts,
				ContentProfile: storage.MetadataContentProfileAdult, RequestBudget: 25, MaxResultBytes: 1 << 20}
			entity := providerEntity{ID: "entity-1", Kind: recorded.Entity.Kind, Name: recorded.Entity.Name,
				ProviderID: recorded.Entity.ExternalID, DurationMS: recorded.Entity.DurationMS,
				TitleHints: recorded.Entity.TitleHints, StudioHints: recorded.Entity.StudioHints,
				StashIDs: recorded.Entity.StashBoxIDs, HoldForReview: recorded.HoldForReview}
			for _, group := range recorded.Entity.Fingerprints {
				values := []providerFingerprint{}
				for _, fingerprint := range group {
					values = append(values, providerFingerprint{Hash: fingerprint.Hash, Algorithm: fingerprint.Algorithm})
				}
				entity.Fingerprints = append(entity.Fingerprints, values)
			}
			// Core discloses to the plugin exactly the entity the case was recorded with.
			disclosed := pluginFetchRequest(provider, providerRequest{Entity: entity})
			if !parityJSONEqual(t, mustJSON(disclosed.Entity), mustJSON(recorded.Entity)) ||
				disclosed.HoldForReview != recorded.HoldForReview || disclosed.Provider.Key != recorded.Provider.Key {
				t.Fatalf("Core discloses a different request than the case recorded:\n%s\n%s", mustJSON(disclosed),
					readParityFile(t, filepath.Join(directory, "case.json")))
			}

			plugin := &replayedPlugin{plugin: extensions.MetadataProviderPlugin{ID: storage.MetadataStashBoxPluginID,
				Version: "0.0.0", State: extensions.MetadataPluginReady},
				result: recordedEnvelope(t, filepath.Join(directory, "envelope.json"))}
			repository := &parityRepository{}
			service := New(repository, Config{Plugins: plugin})
			claims, _, err := service.fetchFromPlugin(context.Background(), context.Background(), provider, "entity-1",
				"operator-1", providerRequest{Entity: entity}, "stash-box-secret")
			code, _ := FailureCode(err)
			switch builtIn.Outcome {
			case "matched":
				if err != nil {
					t.Fatalf("built-in matched, plugin failed: %v", err)
				}
				requireBuiltInClaims(t, builtIn.Claims, claims, storage.MetadataStashBoxPluginID, nil)
			case "candidates":
				if code != "match_review_required" || !errors.Is(err, ErrAmbiguousMatch) {
					t.Fatalf("built-in held candidates for review, plugin run = %q %v", code, err)
				}
				requireBuiltInCandidates(t, builtIn.Candidates, repository.candidates)
			case "no_match":
				if code != "no_match" {
					t.Fatalf("built-in found no match, plugin run = %q %v", code, err)
				}
			case "failed":
				if code != builtIn.Failure {
					t.Fatalf("built-in failed with %q, plugin run = %q %v", builtIn.Failure, code, err)
				}
			default:
				t.Fatalf("unknown built-in outcome %q", builtIn.Outcome)
			}
			if builtIn.Outcome != "matched" && len(claims) != 0 {
				t.Fatalf("a %s outcome kept claims: %#v", builtIn.Outcome, claims)
			}
			if builtIn.Outcome != "candidates" && len(repository.candidates) != 0 {
				t.Fatalf("a %s outcome recorded candidates: %#v", builtIn.Outcome, repository.candidates)
			}
			if len(plugin.calls) != 1 || plugin.calls[0].Credential != "stash-box-secret" {
				t.Fatalf("plugin was not invoked once with the provider credential: %#v", plugin.calls)
			}
		})
	}
}

func TestTMDBPluginKeepsWhatTheBuiltInAdapterKeptForImportedScenes(t *testing.T) {
	accepted := time.Now().UTC()
	for _, fixture := range []struct{ name, envelope, builtIn string }{
		{"Ordinary Film", "envelope.json", "built-in-claims.json"},
		{"The Lattice", "envelope-full.json", "built-in-claims-full.json"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			var builtIn []builtInParityClaim
			if err := json.Unmarshal(readParityFile(t, filepath.Join("tmdb", fixture.builtIn)), &builtIn); err != nil {
				t.Fatal(err)
			}
			provider := storage.MetadataProvider{ID: "provider-1", LibraryID: "library-1", Key: "tmdb", Name: "TMDB",
				Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataTMDBPluginID,
				Endpoint: "https://api.themoviedb.org/3", ContentProfile: storage.MetadataContentProfileGeneral,
				TermsAcceptedAt: &accepted, AllowedFields: []string{"external_alias", "name", "overview", "poster_path",
					"release_date", "studio", "performers"}, RequestBudget: 25, MaxResultBytes: 1 << 20}
			plugin := &replayedPlugin{plugin: extensions.MetadataProviderPlugin{ID: storage.MetadataTMDBPluginID,
				Version: "0.0.0", State: extensions.MetadataPluginReady},
				result: recordedEnvelope(t, filepath.Join("tmdb", fixture.envelope))}
			service := New(&parityRepository{}, Config{Plugins: plugin})
			claims, _, err := service.fetchFromPlugin(context.Background(), context.Background(), provider, "scene-1",
				"operator-1", providerRequest{Entity: providerEntity{ID: "scene-1", Kind: "scene", Name: fixture.name}},
				"tmdb-token")
			if err != nil {
				t.Fatalf("TMDB plugin pull failed: %v", err)
			}
			// Core expires TMDB claims from its own observation time, so the
			// plugin omits the built-in adapter's cacheExpiresAt.
			requireBuiltInClaims(t, builtIn, claims, storage.MetadataTMDBPluginID, []string{"cacheExpiresAt"})
			if request := plugin.calls[0].Request; request.Entity.Kind != "scene" || request.Entity.Name != fixture.name ||
				plugin.calls[0].Credential != "tmdb-token" {
				t.Fatalf("plugin did not receive the scene title and credential the built-in adapter searched with: %#v",
					plugin.calls[0])
			}
		})
	}
}

func requireBuiltInClaims(t *testing.T, builtIn []builtInParityClaim, plugin []storage.ProviderMetadataClaim,
	pluginID string, ignoredEvidence []string) {
	t.Helper()
	if len(builtIn) != len(plugin) {
		t.Fatalf("claim count differs: built-in %d, plugin %d", len(builtIn), len(plugin))
	}
	for index := range builtIn {
		want, got := builtIn[index], plugin[index]
		var evidence struct {
			Plugin struct {
				ID       string `json:"id"`
				Contract string `json:"contract"`
			} `json:"plugin"`
			SourceEvidence json.RawMessage `json:"sourceEvidence"`
		}
		if err := json.Unmarshal(got.EvidenceJSON, &evidence); err != nil || evidence.Plugin.ID != pluginID ||
			evidence.Plugin.Contract != extensions.MetadataProviderContract {
			t.Fatalf("claim %d lacks plugin provenance: %s", index, got.EvidenceJSON)
		}
		wantEvidence := want.Evidence
		if len(ignoredEvidence) > 0 {
			var values map[string]any
			if err := json.Unmarshal(want.Evidence, &values); err != nil {
				t.Fatal(err)
			}
			for _, key := range ignoredEvidence {
				delete(values, key)
			}
			wantEvidence = mustJSON(values)
		}
		// The stash-box plugin (0.1.3) marks a merged ID's claim as retired, which the built-in
		// adapter never wrote; everything else matches.
		gotEvidence := evidence.SourceEvidence
		var marked map[string]any
		if json.Unmarshal(gotEvidence, &marked) == nil && marked["retiredId"] != nil {
			delete(marked, "retiredId")
			delete(marked, "mergedInto")
			gotEvidence = mustJSON(marked)
		}
		if want.Field != got.Field || !parityJSONEqual(t, want.Value, got.ValueJSON) ||
			!parityJSONEqual(t, wantEvidence, gotEvidence) || want.Confidence != got.Confidence ||
			want.Authority != got.Authority || got.ObservedAt.IsZero() {
			t.Fatalf("claim %d differs:\nbuilt-in %s %s %s %v %d\nplugin   %s %s %s %v %d", index, want.Field, want.Value,
				wantEvidence, want.Confidence, want.Authority, got.Field, got.ValueJSON, evidence.SourceEvidence,
				got.Confidence, got.Authority)
		}
	}
}

func requireBuiltInCandidates(t *testing.T, builtIn []builtInParityCandidate, plugin []storage.MetadataMatchCandidateInput) {
	t.Helper()
	if len(builtIn) == 0 || len(builtIn) != len(plugin) {
		t.Fatalf("candidate count differs: built-in %d, plugin %d", len(builtIn), len(plugin))
	}
	for index := range builtIn {
		want, got := builtIn[index], plugin[index]
		var evidence struct {
			SourceEvidence json.RawMessage `json:"sourceEvidence"`
		}
		if err := json.Unmarshal(got.EvidenceJSON, &evidence); err != nil {
			t.Fatal(err)
		}
		if want.ExternalID != got.ExternalID || want.DisplayName != got.DisplayName ||
			want.Unavailable != got.Unavailable || !parityJSONEqual(t, want.Evidence, evidence.SourceEvidence) {
			t.Fatalf("candidate %d differs:\nbuilt-in %s %q %t %s\nplugin   %s %q %t %s", index, want.ExternalID,
				want.DisplayName, want.Unavailable, want.Evidence, got.ExternalID, got.DisplayName, got.Unavailable,
				evidence.SourceEvidence)
		}
	}
}

func parityJSONEqual(t *testing.T, left, right json.RawMessage) bool {
	t.Helper()
	var a, b any
	if json.Unmarshal(left, &a) != nil || json.Unmarshal(right, &b) != nil {
		return false
	}
	encodedA, _ := json.Marshal(a)
	encodedB, _ := json.Marshal(b)
	return bytes.Equal(encodedA, encodedB)
}
