package metadata

import "github.com/Velvet-Project/velvet-server/internal/storage"

// GalleryPullApproved reports whether a provider gallery may import. A scene
// match and an already linked provider identity may import. A performer or
// studio gallery may import only after that identity was matched. Whether a
// stash-box manual search applies or holds its matches is the stash-box
// plugin's decision.
func GalleryPullApproved(kind, linkedProviderID, decision string) bool {
	if linkedProviderID != "" || kind == "scene" {
		return true
	}
	return decision == storage.MetadataMatchMatched
}
