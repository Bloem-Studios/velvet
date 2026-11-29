package metadata

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestPinnedCompatibilityFixturesNormalizeIntoClaims(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, kind := range []string{compatibilityXPath, compatibilityJSON, compatibilityGraphQL,
		compatibilityScript, compatibilityStashBox} {
		t.Run(kind, func(t *testing.T) {
			encoded, err := json.Marshal(map[string]any{
				"compatibility": map[string]any{"kind": kind, "version": "fixture-v1", "definitionDigest": digest},
				"claims": []map[string]any{{"field": "name", "value": "Matched", "evidence": map[string]any{"fixture": true},
					"confidence": 1, "authority": 50, "observedAt": "2026-08-12T12:00:00Z"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			provider := storage.MetadataProvider{Version: "fixture-v1+sha256." + digest}
			claims, err := decodeClaims(provider, encoded)
			if err != nil || len(claims) != 1 || !strings.Contains(string(claims[0].EvidenceJSON), kind) ||
				!strings.Contains(string(claims[0].EvidenceJSON), digest) {
				t.Fatalf("fixture was not normalized with pinned provenance: %#v, %v", claims, err)
			}
		})
	}
}

func TestCompatibilityFixtureRejectsUnpinnedDefinition(t *testing.T) {
	digest := strings.Repeat("a", 64)
	encoded := []byte(`{"compatibility":{"kind":"xpath","version":"fixture-v1","definitionDigest":"` + digest +
		`"},"claims":[]}`)
	_, err := decodeClaims(storage.MetadataProvider{Version: "fixture-v1+sha256." + strings.Repeat("b", 64)}, encoded)
	if !errors.Is(err, ErrUnsupportedDefinition) {
		t.Fatalf("unpinned definition was accepted: %v", err)
	}
}
