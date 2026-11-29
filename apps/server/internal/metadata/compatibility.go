package metadata

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	compatibilityXPath    = "xpath"
	compatibilityJSON     = "json"
	compatibilityGraphQL  = "graphql_remote_stash"
	compatibilityScript   = "approved_script"
	compatibilityStashBox = "stash_box"
)

var compatibilityVersionPin = regexp.MustCompile(`(?i)^([a-z0-9][a-z0-9._-]{0,63})\+sha256\.([a-f0-9]{64})$`)

type compatibilityDescriptor struct {
	Kind             string `json:"kind"`
	Version          string `json:"version"`
	DefinitionDigest string `json:"definitionDigest"`
}

func normalizeCompatibilityClaims(provider storage.MetadataProvider, descriptor *compatibilityDescriptor,
	claims []storage.ProviderMetadataClaim) ([]storage.ProviderMetadataClaim, error) {
	if descriptor == nil {
		return claims, nil
	}
	descriptor.Kind = strings.TrimSpace(descriptor.Kind)
	descriptor.Version = strings.TrimSpace(descriptor.Version)
	descriptor.DefinitionDigest = strings.ToLower(strings.TrimSpace(descriptor.DefinitionDigest))
	if !validCompatibilityKind(descriptor.Kind) {
		return nil, ErrUnsupportedDefinition
	}
	match := compatibilityVersionPin.FindStringSubmatch(provider.Version)
	if len(match) != 3 || match[1] != descriptor.Version || match[2] != descriptor.DefinitionDigest {
		return nil, ErrUnsupportedDefinition
	}
	for index := range claims {
		var sourceEvidence any
		if err := json.Unmarshal(claims[index].EvidenceJSON, &sourceEvidence); err != nil {
			return nil, ErrInvalidResult
		}
		claims[index].EvidenceJSON = mustJSON(map[string]any{
			"compatibility": map[string]any{"kind": descriptor.Kind, "version": descriptor.Version,
				"definitionDigest": descriptor.DefinitionDigest},
			"sourceEvidence": sourceEvidence,
		})
	}
	return claims, nil
}

func validCompatibilityKind(kind string) bool {
	switch kind {
	case compatibilityXPath, compatibilityJSON, compatibilityGraphQL, compatibilityScript, compatibilityStashBox:
		return true
	default:
		return false
	}
}
