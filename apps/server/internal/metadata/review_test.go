package metadata

import (
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestGalleryPullRequiresAMatchedIdentity(t *testing.T) {
	t.Parallel()
	if !GalleryPullApproved("scene", "", "") || !GalleryPullApproved("performer", "stash-1", "") {
		t.Fatal("a scene or a linked identity may import its gallery")
	}
	if GalleryPullApproved("performer", "", "") || GalleryPullApproved("studio", "", storage.MetadataMatchPending) {
		t.Fatal("an unmatched performer or studio gallery stays held")
	}
	if !GalleryPullApproved("performer", "", storage.MetadataMatchMatched) {
		t.Fatal("a matched performer gallery may import")
	}
}
