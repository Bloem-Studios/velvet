package httpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

// TestEntityDirectoryEvidence measures the entity directory on a synthetic library of 26k
// performers, 2k studios and 5k tags. It is evidence, not a contract: it runs only
// with VELVET_ENTITY_DIRECTORY_EVIDENCE=before or after, and the same file runs on an older tree (which
// has only the whole directory and its limit) and a newer one, each with the reads its clients
// make. It prints one ENTITYDIRECTORYEVIDENCE line per scenario.
func TestEntityDirectoryEvidence(t *testing.T) {
	mode := os.Getenv("VELVET_ENTITY_DIRECTORY_EVIDENCE")
	if mode != "before" && mode != "after" {
		t.Skip("set VELVET_ENTITY_DIRECTORY_EVIDENCE=before or after to measure the entity directory")
	}
	ctx := context.Background()
	dsn := storagetest.DSN(t)
	database, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Evidence"})
	if err != nil {
		t.Fatal(err)
	}
	provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "profiles", Name: "Profiles", Version: "1", AllowedFields: []string{"gender"},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	started := time.Now()
	for _, statement := range []string{
		// 26k performers, 2k studios (one in seven a subsidiary), 5k tags; names scatter over letters.
		`INSERT INTO catalog_entities (id,library_id,kind,name,name_key,description,parent_id,created_at,updated_at)
		 SELECT 'p-'||i, $1, 'performer', initcap(substr(md5(i::text),1,7))||' '||i, lower(initcap(substr(md5(i::text),1,7))||' '||i),
		   'Biography '||repeat('x', 200), NULL,
		   to_char(TIMESTAMPTZ '2025-01-01' + i * INTERVAL '1 minute', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
		   to_char(TIMESTAMPTZ '2025-01-01' + i * INTERVAL '1 minute', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
		 FROM generate_series(1, 26000) i`,
		`INSERT INTO catalog_entities (id,library_id,kind,name,name_key,description,parent_id,created_at,updated_at)
		 SELECT 's-'||i, $1, 'studio', 'Studio '||substr(md5('s'||i),1,6), 'studio '||substr(md5('s'||i),1,6), '', NULL,
		   '2025-01-01T00:00:00Z', '2025-01-01T00:00:00Z' FROM generate_series(1, 2000) i`,
		`UPDATE catalog_entities SET parent_id='s-'||(1 + (substr(id,3)::int % 50)) WHERE kind='studio' AND substr(id,3)::int % 7 = 0 AND substr(id,3)::int > 50`,
		`INSERT INTO catalog_entities (id,library_id,kind,name,name_key,description,parent_id,created_at,updated_at)
		 SELECT 't-'||i, $1, 'tag', 'Tag '||substr(md5('t'||i),1,6), 'tag '||substr(md5('t'||i),1,6), '', NULL,
		   '2025-01-01T00:00:00Z', '2025-01-01T00:00:00Z' FROM generate_series(1, 5000) i`,
		// 20k scenes, each with three performers, one studio and four tags.
		`INSERT INTO scenes (id,library_id,title,created_at,updated_at)
		 SELECT 'sc-'||i, $1, 'Scene '||i, '2025-01-01T00:00:00Z', '2025-01-01T00:00:00Z' FROM generate_series(1, 20000) i`,
		`INSERT INTO scene_entity_relationships (scene_id,entity_id,position)
		 SELECT DISTINCT ON (scene_id, entity_id) scene_id, entity_id, 0 FROM (
		   SELECT 'sc-'||i AS scene_id, 'p-'||(1 + (i*7) % 26000) AS entity_id FROM generate_series(1, 20000) i
		   UNION ALL SELECT 'sc-'||i, 'p-'||(1 + (i*13+5) % 26000) FROM generate_series(1, 20000) i
		   UNION ALL SELECT 'sc-'||i, 'p-'||(1 + (i*31+11) % 3000) FROM generate_series(1, 20000) i
		   UNION ALL SELECT 'sc-'||i, 's-'||(1 + (i*3) % 2000) FROM generate_series(1, 20000) i
		   UNION ALL SELECT 'sc-'||i, 't-'||(1 + (i*k) % 5000) FROM generate_series(1, 20000) i, generate_series(1, 4) k
		 ) links`,
		// Gender claims on four performers in five.
		`INSERT INTO relational_metadata_claims (id,entity_id,field_name,value_json,provider,provider_version,evidence_json,confidence,authority,observed_at,created_at)
		 SELECT 'c-'||i, 'p-'||i, 'gender',
		   (ARRAY['"FEMALE"','"MALE"','"TRANSGENDER_FEMALE"','"FEMALE"','"NON_BINARY"'])[1 + i % 5],
		   'profiles', '1', '{}', 1, 100, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'
		 FROM generate_series(1, 26000) i WHERE i % 5 <> 0`,
		`ANALYZE`,
	} {
		var err error
		if containsPlaceholder(statement) {
			_, err = raw.ExecContext(ctx, statement, library.ID)
		} else {
			_, err = raw.ExecContext(ctx, statement)
		}
		if err != nil {
			t.Fatalf("%.60s: %v", statement, err)
		}
	}
	_ = provider
	t.Logf("fixture loaded in %s", time.Since(started))

	newRoutes := func() http.Handler {
		return httpapi.NewTestHandler(t, httpapi.Dependencies{
			Identity: identityResolverStub{principal: httpapi.Principal{
				Kind: httpapi.PrincipalOIDCUser, Subject: "evidence", Roles: []string{"user"},
			}},
			Audit: database, Entities: database, Scenes: database, Catalog: catalogread.New(database),
		}).Routes()
	}
	base := "/api/v1/libraries/" + library.ID + "/entity-directory"
	type scenario struct{ name, before, after string }
	scenarios := []scenario{
		{"home performers (limit 100, newest, straight)",
			base + "?kind=performer&sort=created_at&direction=desc&limit=100&category=straight",
			base + "/summary?kind=performer&sort=created_at&direction=desc&limit=100&category=straight"},
		{"home performers, full rows",
			base + "?kind=performer&sort=created_at&direction=desc&limit=100&category=straight",
			base + "?kind=performer&sort=created_at&direction=desc&limit=100&category=straight"},
		{"home performers, no category",
			base + "?kind=performer&sort=created_at&direction=desc&limit=100",
			base + "/summary?kind=performer&sort=created_at&direction=desc&limit=100"},
		{"browse performers first page (A-Z)",
			base + "?kind=performer",
			base + "?kind=performer&sort=name&limit=60"},
		{"browse performers letter index", "",
			base + "/letters?kind=performer"},
		{"browse studios first page (most scenes)",
			base + "?kind=studio&sort=sceneCount&direction=desc",
			base + "/summary?kind=studio&sort=sceneCount&direction=desc&limit=60"},
		{"picker performer search",
			base + "?kind=performer",
			base + "/summary?kind=performer&q=ab&limit=13"},
		{"picker tag search",
			base + "?kind=tag",
			base + "/summary?kind=tag&q=a1&limit=13"},
	}
	const coldSamples, warmSamples = 9, 31
	for _, item := range scenarios {
		target := item.after
		if mode == "before" {
			target = item.before
		}
		if target == "" {
			continue
		}
		cold := make([]time.Duration, 0, coldSamples)
		var bytes int
		for range coldSamples {
			routes := newRoutes()
			elapsed, status, body, _ := timedRead(routes, target, "")
			if status != http.StatusOK {
				t.Fatalf("%s: status %d: %.200s", item.name, status, body)
			}
			cold = append(cold, elapsed)
			bytes = len(body)
		}
		routes := newRoutes()
		_, _, _, etag := timedRead(routes, target, "")
		warm := make([]time.Duration, 0, warmSamples)
		revalidate := make([]time.Duration, 0, warmSamples)
		for range warmSamples {
			elapsed, _, _, _ := timedRead(routes, target, "")
			warm = append(warm, elapsed)
			if etag != "" {
				elapsed, status, _, _ := timedRead(routes, target, etag)
				if status != http.StatusNotModified {
					t.Fatalf("%s: revalidation status %d", item.name, status)
				}
				revalidate = append(revalidate, elapsed)
			}
		}
		record := map[string]any{"mode": mode, "scenario": item.name, "target": target, "bytes": bytes,
			"coldP50ms": percentile(cold, 50), "coldP95ms": percentile(cold, 95),
			"warmP50ms": percentile(warm, 50), "warmP95ms": percentile(warm, 95)}
		if len(revalidate) > 0 {
			record["notModifiedP50ms"], record["notModifiedP95ms"] = percentile(revalidate, 50), percentile(revalidate, 95)
		}
		line, _ := json.Marshal(record)
		fmt.Println("ENTITYDIRECTORYEVIDENCE " + string(line))
	}
}

func timedRead(routes http.Handler, target, ifNoneMatch string) (time.Duration, int, []byte, string) {
	request := httptest.NewRequest(http.MethodGet, target, nil)
	if ifNoneMatch != "" {
		request.Header.Set("If-None-Match", ifNoneMatch)
	}
	recorder := httptest.NewRecorder()
	started := time.Now()
	routes.ServeHTTP(recorder, request)
	return time.Since(started), recorder.Code, recorder.Body.Bytes(), recorder.Header().Get("ETag")
}

func percentile(samples []time.Duration, rank int) float64 {
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	index := (len(sorted)*rank + 99) / 100
	if index < 1 {
		index = 1
	}
	return float64(sorted[index-1].Microseconds()) / 1000
}

func containsPlaceholder(statement string) bool {
	for index := 0; index+1 < len(statement); index++ {
		if statement[index] == '$' && statement[index+1] == '1' {
			return true
		}
	}
	return false
}
