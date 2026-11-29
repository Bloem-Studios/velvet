package storage_test

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/contentcategory"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// TestContentCategoryScaleTimings times every video and category combination of the reads the
// content setting drives, on a database built at a large library's scale by
// testdata/scale_fixture.sql. It runs
// only with VELVET_SCALE_FIXTURE_DSN set, and it migrates that database first, so the same file times
// a server before rule v2 (it calls rule v2's methods only when they exist).
//
// "Cold" is the first read on a new connection pool, with no directory snapshot built (what a
// first page costs after any catalog change); "warm" is the median of the next three.
// PostgreSQL's own buffers stay warm between combinations.
func TestContentCategoryScaleTimings(t *testing.T) {
	dsn := os.Getenv("VELVET_SCALE_FIXTURE_DSN")
	if dsn == "" {
		t.Skip("VELVET_SCALE_FIXTURE_DSN is not set")
	}
	const libraryID = "00000000-0000-4000-8000-0000000cc2a1"
	ctx := context.Background()
	opened := time.Now()
	database, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("open and migrate: %v", time.Since(opened).Round(time.Millisecond))
	// Rule v2's backfill, which the server drains in the background.
	if method := reflect.ValueOf(database).MethodByName("RefreshContentCategoriesNow"); method.IsValid() {
		drained := time.Now()
		if out := method.Call([]reflect.Value{reflect.ValueOf(ctx)}); !out[0].IsNil() {
			t.Fatal(out[0].Interface())
		}
		t.Logf("backfill drain: %v", time.Since(drained).Round(time.Millisecond))
	}
	// The reconciliation's first sweep, one bounded step per idle pass, as the server runs it.
	if method := reflect.ValueOf(database).MethodByName("RefreshContentCategories"); method.IsValid() &&
		reflect.ValueOf(database).MethodByName("ContentCategoryDiagnostics").IsValid() {
		swept, passes := time.Now(), 0
		for ; passes < 1000; passes++ {
			diagnostics := reflect.ValueOf(database).MethodByName("ContentCategoryDiagnostics").Call(
				[]reflect.Value{reflect.ValueOf(ctx), reflect.ValueOf(libraryID)})
			if !diagnostics[1].IsNil() {
				t.Fatal(diagnostics[1].Interface())
			}
			if summary := diagnostics[0].FieldByName("Reconciliation"); summary.IsValid() &&
				summary.FieldByName("FinishedAt").String() != "" {
				t.Logf("reconciliation sweep: %+v over %d passes in %v", summary.Interface(), passes,
					time.Since(swept).Round(time.Millisecond))
				break
			}
			if out := method.Call([]reflect.Value{reflect.ValueOf(ctx)}); !out[1].IsNil() {
				t.Fatal(out[1].Interface())
			}
		}
	}
	if method := reflect.ValueOf(database).MethodByName("ContentCategoryDiagnostics"); method.IsValid() {
		out := method.Call([]reflect.Value{reflect.ValueOf(ctx), reflect.ValueOf(libraryID)})
		if !out[1].IsNil() {
			t.Fatal(out[1].Interface())
		}
		t.Logf("diagnostics: %+v", out[0].Interface())
	}
	_ = database.Close()
	performers := func(sortBy, direction, video string, category contentcategory.Category) storage.EntityDirectoryFilters {
		return storage.EntityDirectoryFilters{Sort: sortBy, Direction: direction, Video: video, Category: category}
	}
	type read struct {
		name string
		run  func(*storage.Database, string, contentcategory.Category) (int64, error)
	}
	reads := []read{
		{"scenes limit=24", func(database *storage.Database, video string, category contentcategory.Category) (int64, error) {
			page, err := database.ListScenesPage(ctx, storage.ListScenesPageParams{LibraryID: libraryID, Limit: 24,
				Sort: "created_at", Direction: "desc", Video: video, Category: category})
			return page.Total, err
		}},
		// What the directory serves for a first page: the whole order (its snapshot), then the
		// page's rows.
		{"performers created_at limit=100", func(database *storage.Database, video string, category contentcategory.Category) (int64, error) {
			order, err := database.ListCatalogEntityDirectoryOrder(ctx, libraryID, storage.CatalogEntityPerformer,
				performers("created_at", "desc", video, category))
			if err != nil {
				return 0, err
			}
			_, err = database.CatalogEntityDirectoryRows(ctx, libraryID, order.IDs[:min(100, len(order.IDs))],
				order.SceneCounts)
			return int64(len(order.IDs)), err
		}},
		// The A-Z letters: the name order's snapshot.
		{"performer letters", func(database *storage.Database, video string, category contentcategory.Category) (int64, error) {
			order, err := database.ListCatalogEntityDirectoryOrder(ctx, libraryID, storage.CatalogEntityPerformer,
				performers("name", "asc", video, category))
			return int64(len(order.LetterStarts)), err
		}},
		// A page read by keyset with its count: what a walk reads when its order is too large to
		// keep, and what a search reads.
		{"performers keyset+count", func(database *storage.Database, video string, category contentcategory.Category) (int64, error) {
			filters := performers("created_at", "desc", video, category)
			filters.Limit = 100
			page, err := database.ListCatalogEntityDirectoryPage(ctx, libraryID, storage.CatalogEntityPerformer, filters)
			return page.Total, err
		}},
	}
	// VELVET_SCALE_FIXTURE_ONLY ("read|video|category", e.g. "performer letters|vr|gay") times one
	// combination, for its plans.
	only := os.Getenv("VELVET_SCALE_FIXTURE_ONLY")
	lines := []string{}
	for _, read := range reads {
		for _, video := range []string{"", "vr", "flat"} {
			for _, category := range []contentcategory.Category{contentcategory.All, contentcategory.Straight,
				contentcategory.Gay, contentcategory.Trans} {
				named := strings.Join([]string{read.name, max(video, "all"), max(string(category), "all")}, "|")
				if only != "" && named != only {
					continue
				}
				database, err := storage.Open(ctx, storage.Config{DSN: dsn})
				if err != nil {
					t.Fatal(err)
				}
				times := []time.Duration{}
				var total int64
				for attempt := 0; attempt < 4; attempt++ {
					started := time.Now()
					total, err = read.run(database, video, category)
					if err != nil {
						t.Fatalf("%s video=%q category=%q: %v", read.name, video, category, err)
					}
					times = append(times, time.Since(started))
				}
				_ = database.Close()
				warm := append([]time.Duration{}, times[1:]...)
				sort.Slice(warm, func(i, j int) bool { return warm[i] < warm[j] })
				videoName, categoryName := video, string(category)
				if videoName == "" {
					videoName = "all"
				}
				if categoryName == "" {
					categoryName = "all"
				}
				lines = append(lines, fmt.Sprintf("| %s | %s | %s | %d | %.1f | %.1f |", read.name, videoName,
					categoryName, total, float64(times[0].Microseconds())/1000, float64(warm[1].Microseconds())/1000))
			}
		}
	}
	t.Log("\n| read | video | category | total | cold ms | warm ms |\n|---|---|---|---|---|---|\n" +
		strings.Join(lines, "\n"))
}
