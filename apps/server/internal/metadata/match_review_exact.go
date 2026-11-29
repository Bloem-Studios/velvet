package metadata

import (
	"encoding/json"

	"github.com/Velvet-Project/velvet-server/internal/namekey"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// exactStudioMatch reports whether a stash-box studio search found the
// studio the run is about. It is exact when either:
//
//   - the studio is already linked to that stash-box id: it holds the alias
//     the run started from, or an operator matched the candidate; or
//   - the search returned exactly one studio and its name equals the Velvet
//     studio's name on the shared match key (namekey.Key), and nothing
//     looser: Dont and Don't, or AJ and A.J., differ.
//     Aliases never count.
//
// An exact search also approves the studio's gallery (exactStudioGallery).
//
// decision is the operator's decision on the candidate, already looked up.
func exactStudioMatch(run reviewRun, claims []storage.ProviderMetadataClaim, externalID, decision string) bool {
	if decision == storage.MetadataMatchMatched ||
		(run.linkedProviderID != "" && run.linkedProviderID == externalID) {
		return true
	}
	if searchResultCount(claims) != 1 {
		return false
	}
	found := namekey.Key(claimedName(claims))
	return found != "" && found == namekey.Key(run.ownName)
}

// searchResultCount is how many studios the provider's search returned, as
// the plugin reports it in its claims' evidence. A plugin that doesn't say
// reports none, so the search is never exact.
func searchResultCount(claims []storage.ProviderMetadataClaim) int {
	for _, claim := range claims {
		// pluginEvidence nests the plugin's own evidence under sourceEvidence.
		var evidence struct {
			SourceEvidence struct {
				CandidateCount int `json:"candidateCount"`
			} `json:"sourceEvidence"`
		}
		if json.Unmarshal(claim.EvidenceJSON, &evidence) == nil && evidence.SourceEvidence.CandidateCount > 0 {
			return evidence.SourceEvidence.CandidateCount
		}
	}
	return 0
}

// claimedName is the provider's name claim, without any fallback.
func claimedName(claims []storage.ProviderMetadataClaim) string {
	for _, claim := range claims {
		var name string
		if claim.Field == "name" && json.Unmarshal(claim.ValueJSON, &name) == nil {
			return name
		}
	}
	return ""
}
