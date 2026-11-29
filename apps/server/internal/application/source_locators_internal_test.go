package application

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Relative filesystem locators are never
// made absolute against a guess. Without VELVET_LEGACY_SOURCE_BASE they are
// left as they are, disabled for their locators, and named in one WARN; with
// it they are made absolute once, at WARN, and enabled again, and a collision
// is left as it is, disabled, with a WARN.
func TestRelativeSourceLocatorsWaitForAnExplicitBase(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.DSN(t)
	database, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Legacy"})
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	ids := map[string]string{}
	for _, source := range []struct{ name, saved, relative string }{
		{"legacy", "/placeholder/legacy", "legacy/media"},
		{"other", "/placeholder/other", "other/media"},
		{"clash", "/placeholder/clash", "clash"},
		{"taken", filepath.Join(base, "clash"), ""},
	} {
		created, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
			Name: source.name, Kind: storage.LibrarySourceKindFilesystem, Locator: source.saved, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		ids[source.name] = created.ID
		if source.relative != "" {
			if _, err := raw.ExecContext(ctx, `UPDATE library_sources SET locator = $1, locator_hash = $2 WHERE id = $3`,
				source.relative, "legacy-"+source.name, created.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	locator := func(name string) string {
		source, err := database.GetLibrarySource(ctx, ids[name])
		if err != nil {
			t.Fatal(err)
		}
		return source.Locator
	}
	run := func(base string) string {
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
		if err := absolutizeSourceLocators(ctx, database, base, logger); err != nil {
			t.Fatal(err)
		}
		return logs.String()
	}

	state := func(name string) (bool, string) {
		source, err := database.GetLibrarySource(ctx, ids[name])
		if err != nil {
			t.Fatal(err)
		}
		return source.Enabled, source.DisabledReason
	}
	disabledForLocator := func(name string) bool {
		enabled, reason := state(name)
		return !enabled && reason == storage.SourceDisabledUnresolvedLocator
	}

	logs := run("")
	if locator("legacy") != "legacy/media" || locator("other") != "other/media" || locator("clash") != "clash" {
		t.Fatal("relative locators were changed without a base")
	}
	if !disabledForLocator("legacy") || !disabledForLocator("other") || !disabledForLocator("clash") {
		t.Fatal("without a base, relative sources were not disabled for their locators")
	}
	if enabled, _ := state("taken"); !enabled {
		t.Fatal("an absolute source was disabled")
	}
	if strings.Count(logs, "level=WARN") != 1 || !strings.Contains(logs, "count=3") ||
		!strings.Contains(logs, ids["legacy"]) {
		t.Fatalf("without a base, logs = %q; want one WARN naming the three", logs)
	}

	logs = run(base)
	if locator("legacy") != filepath.Join(base, "legacy", "media") || locator("other") != filepath.Join(base, "other", "media") {
		t.Fatalf("with a base: %q, %q", locator("legacy"), locator("other"))
	}
	if enabled, reason := state("legacy"); !enabled || reason != "" {
		t.Fatalf("a converted source = enabled %v, reason %q; want it enabled again", enabled, reason)
	}
	if locator("clash") != "clash" || !disabledForLocator("clash") {
		t.Fatalf("a colliding locator was changed to %q, or enabled", locator("clash"))
	}
	if strings.Count(logs, "made absolute") != 2 || strings.Count(logs, "left as it is") != 1 ||
		!strings.Contains(logs, "count=1") || strings.Count(logs, "level=WARN") != 4 {
		t.Fatalf("with a base, logs = %q; want two conversions, one collision and the one left disabled, at WARN", logs)
	}

	logs = run(base)
	if strings.Contains(logs, "made absolute") || locator("legacy") != filepath.Join(base, "legacy", "media") {
		t.Fatalf("a second run converted again: %q", logs)
	}
}

// Conversion takes only sources Velvet disabled for
// their locators, so the first startup that already has a base disables an
// enabled relative source first, then converts it on that same startup.
func TestTheFirstStartupWithABaseConvertsAtOnce(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.DSN(t)
	database, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Legacy"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Legacy", Kind: storage.LibrarySourceKindFilesystem, Locator: "/placeholder/legacy", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	if _, err := raw.ExecContext(ctx, `UPDATE library_sources SET locator = 'legacy/media', locator_hash = 'legacy'
		WHERE id = $1`, source.ID); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	if err := absolutizeSourceLocators(ctx, database, base, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))); err != nil {
		t.Fatal(err)
	}
	converted, err := database.GetLibrarySource(ctx, source.ID)
	if err != nil || converted.Locator != filepath.Join(base, "legacy", "media") || !converted.Enabled ||
		converted.DisabledReason != "" {
		t.Fatalf("after the first startup with a base: %+v, %v; want it converted and enabled", converted, err)
	}
}
