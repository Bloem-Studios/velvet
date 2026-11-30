package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Bloem: the local-NFO poster import and the artwork upload each keep a system source per library,
// under different roots (generated/local-nfo and generated/manual-artwork). Upstream named both
// "Manual artwork <library>", so whichever came second hit library_sources' unique name and every
// later upload in that library failed with a 500.
func TestManualArtworkSourcesForDifferentRootsCoexist(t *testing.T) {
	ctx := context.Background()
	fixture := newPersonCoverFixture(t, ctx)
	root := t.TempDir()
	now := time.Now().UTC()
	digestA := strings.Repeat("a", 64)
	digestB := strings.Repeat("b", 64)

	if _, err := fixture.database.ImportManualArtwork(ctx, fixture.library, filepath.Join(root, "local-nfo"),
		fixture.library+"/"+digestA+".jpg", digestA, 10, now); err != nil {
		t.Fatalf("local-nfo import: %v", err)
	}
	if _, err := fixture.database.ImportManualArtwork(ctx, fixture.library, filepath.Join(root, "manual-artwork"),
		fixture.library+"/"+digestB+".jpg", digestB, 10, now); err != nil {
		t.Fatalf("manual-artwork import after a local-nfo import: %v", err)
	}
	// Each root keeps reusing its own source.
	if _, err := fixture.database.ImportManualArtwork(ctx, fixture.library, filepath.Join(root, "manual-artwork"),
		fixture.library+"/"+digestA+".jpg", digestA, 10, now); err != nil {
		t.Fatalf("second manual-artwork import: %v", err)
	}
}
