package storage

import (
	"errors"
	"testing"
	"time"
)

func bloemGiveTMDB(t *testing.T, database *Database, libraryID, sceneID, tmdbID string) {
	t.Helper()
	if _, err := database.sql.Exec(database.bind(`INSERT INTO scene_external_aliases
		(library_id,namespace,external_id,scene_id,created_at) VALUES (?,?,?,?,?)`), libraryID, "tmdb", tmdbID, sceneID,
		formatTime(time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
}

func bloemEditionCount(t *testing.T, database *Database, sceneID string) int {
	t.Helper()
	var count int
	if err := database.sql.QueryRow(database.bind(`SELECT COUNT(*) FROM editions WHERE scene_id=?`), sceneID).
		Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func requireBloemCombineRefused(t *testing.T, err error, code string) {
	t.Helper()
	var refused *BloemCombineError
	if !errors.As(err, &refused) || refused.Code != code {
		t.Fatalf("err = %v, want refusal %s", err, code)
	}
}

func TestBloemCombineScenesDryRunThenApply(t *testing.T) {
	ctx, database := openBloemPurgeDatabase(t)
	// Two files of one film, each its own scene; the 720p copy holds the TMDB match.
	lib := newBloemPurgeFixture(t, ctx, database, "Softcore", [][2]string{
		{"Ammonite (2020) {tmdb-568467}/Ammonite 720p.mkv", "a"},
		{"Ammonite (2020) {tmdb-568467}/Ammonite Remux-1080p.mkv", "b"},
	})
	id, keep, copyID := lib.library.ID, lib.scenes["a"], lib.scenes["b"]
	bloemGiveTMDB(t, database, id, keep, "568467")

	dry, err := database.BloemCombineScenes(ctx, id, copyID, keep, true)
	if err != nil {
		t.Fatal(err)
	}
	if dry != (BloemCombineResult{SourceSceneID: copyID, CanonicalSceneID: keep, TMDBID: "568467", EditionsBefore: 1,
		EditionsAfter: 2}) {
		t.Fatalf("dry run = %+v", dry)
	}
	if bloemEditionCount(t, database, keep) != 1 || bloemEditionCount(t, database, copyID) != 1 {
		t.Fatal("a dry run changed the editions")
	}
	if count, _ := database.BloemLibrarySceneCount(ctx, id); count != 2 {
		t.Fatalf("scenes after a dry run = %d", count)
	}

	applied, err := database.BloemCombineScenes(ctx, id, copyID, keep, false)
	if err != nil {
		t.Fatal(err)
	}
	if applied != dry {
		t.Fatalf("apply = %+v, dry run = %+v", applied, dry)
	}
	if bloemEditionCount(t, database, keep) != 2 || bloemEditionCount(t, database, copyID) != 0 {
		t.Fatal("the copy's edition did not move to the kept scene")
	}
	var renditionScene, mergedInto string
	if err := database.sql.QueryRow(database.bind(`SELECT r.scene_id FROM scanner_renditions r
		JOIN file_locations fl ON fl.blob_id=r.blob_id AND fl.library_id=r.library_id WHERE fl.id=?`),
		lib.paths["Ammonite (2020) {tmdb-568467}/Ammonite Remux-1080p.mkv"]).Scan(&renditionScene); err != nil {
		t.Fatal(err)
	}
	if renditionScene != keep {
		t.Fatalf("the 1080p file maps to scene %s, want %s", renditionScene, keep)
	}
	if err := database.sql.QueryRow(database.bind(`SELECT canonical_scene_id FROM scene_identity_merges
		WHERE source_scene_id=? AND namespace='tmdb' AND external_id='568467'`), copyID).Scan(&mergedInto); err != nil ||
		mergedInto != keep {
		t.Fatalf("merge record = %q, %v", mergedInto, err)
	}

	_, err = database.BloemCombineScenes(ctx, id, copyID, keep, false)
	requireBloemCombineRefused(t, err, BloemCombineAlreadyCombined)
}

func TestBloemCombineScenesRefusals(t *testing.T) {
	ctx, database := openBloemPurgeDatabase(t)
	lib := newBloemPurgeFixture(t, ctx, database, "Softcore", [][2]string{{"a.mkv", "a"}, {"b.mkv", "b"},
		{"c.mkv", "c"}})
	other := newBloemPurgeFixture(t, ctx, database, "Hardcore", [][2]string{{"x.mkv", "x"}})
	id := lib.library.ID
	bloemGiveTMDB(t, database, id, lib.scenes["a"], "1")
	bloemGiveTMDB(t, database, id, lib.scenes["c"], "3")

	if _, err := database.BloemCombineScenes(ctx, "00000000-0000-4000-8000-00000000dead", lib.scenes["b"],
		lib.scenes["a"], true); !errors.Is(err, ErrBloemLibraryNotFound) {
		t.Fatalf("unknown library: %v", err)
	}
	_, err := database.BloemCombineScenes(ctx, id, other.scenes["x"], lib.scenes["a"], true)
	requireBloemCombineRefused(t, err, BloemCombineSceneNotFound)
	_, err = database.BloemCombineScenes(ctx, id, lib.scenes["a"], lib.scenes["a"], true)
	requireBloemCombineRefused(t, err, BloemCombineSameScene)
	// The scene to keep has no TMDB id.
	_, err = database.BloemCombineScenes(ctx, id, lib.scenes["a"], lib.scenes["b"], true)
	requireBloemCombineRefused(t, err, BloemCombineCanonicalNoTMDB)
	// Two different films.
	_, err = database.BloemCombineScenes(ctx, id, lib.scenes["c"], lib.scenes["a"], false)
	requireBloemCombineRefused(t, err, BloemCombineTMDBDiffers)
	for _, letter := range []string{"a", "b", "c"} {
		if bloemEditionCount(t, database, lib.scenes[letter]) != 1 {
			t.Fatalf("a refused combine changed scene %s", letter)
		}
	}
}
