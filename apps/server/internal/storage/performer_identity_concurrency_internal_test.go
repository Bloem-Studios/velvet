package storage

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// concurrencyFixture is a library with StashDB and ThePornDB and performers written directly, for
// tests that hold locks across transactions.
type concurrencyFixture struct {
	t         *testing.T
	ctx       context.Context
	database  *Database
	providers map[string]string
	clock     int
}

func newConcurrencyFixture(t *testing.T) *concurrencyFixture {
	t.Helper()
	ctx := context.Background()
	database, err := Open(ctx, upgradeTestConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	fixture := &concurrencyFixture{t: t, ctx: ctx, database: database, providers: map[string]string{}}
	for _, key := range []string{"stashdb", "theporndb"} {
		provider, err := database.CreateMetadataProvider(ctx, CreateMetadataProviderParams{LibraryID: defaultLibraryID,
			Key: key, Name: key, Version: "1", AllowedFields: []string{"name", "gender", "external_alias", "performers"}})
		if err != nil {
			t.Fatal(err)
		}
		fixture.providers[key] = provider.ID
	}
	return fixture
}

func (fixture *concurrencyFixture) now() string {
	fixture.clock++
	return formatTime(time.Date(2026, 9, 9, 0, 0, fixture.clock, 0, time.UTC))
}

func (fixture *concurrencyFixture) sql(query string, args ...any) {
	fixture.t.Helper()
	if _, err := fixture.database.sql.ExecContext(fixture.ctx, fixture.database.bind(query), args...); err != nil {
		fixture.t.Fatalf("%.60s: %v", query, err)
	}
}

// performer writes a performer holding the given IDs ("namespace:id").
func (fixture *concurrencyFixture) performer(id, name string, ids ...string) {
	fixture.t.Helper()
	at := fixture.now()
	fixture.sql(`INSERT INTO catalog_entities (id,library_id,kind,name,name_key,match_key,description,created_at,updated_at)
		VALUES (?,?,'performer',?,?,?,'',?,?)`, id, defaultLibraryID, name, name, name, at, at)
	for _, key := range ids {
		namespace, externalID, _ := strings.Cut(key, ":")
		fixture.sql(`INSERT INTO catalog_entity_aliases (library_id,namespace,external_id,entity_id,created_at) VALUES (?,?,?,?,?)`,
			defaultLibraryID, namespace, externalID, id, at)
	}
}

func (fixture *concurrencyFixture) stashIDs(entityID string) int {
	fixture.t.Helper()
	var count int
	if err := fixture.database.sql.QueryRowContext(fixture.ctx, fixture.database.bind(`SELECT COUNT(*) FROM catalog_entity_aliases
		WHERE entity_id = ? AND namespace = 'stashdb'`), entityID).Scan(&count); err != nil {
		fixture.t.Fatal(err)
	}
	return count
}

// waitForLockWait returns once a statement matching pattern waits on a lock.
func (fixture *concurrencyFixture) waitForLockWait(pattern string) {
	fixture.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var waiting bool
		if err := fixture.database.sql.QueryRowContext(fixture.ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE $1)`, pattern).Scan(&waiting); err != nil {
			fixture.t.Fatal(err)
		}
		if waiting {
			return
		}
	}
	fixture.t.Fatal("no statement reached a lock wait: " + pattern)
}

// A manual merge and a provider apply racing on the merge's source serialize on the library's
// identity lock, taken before either entity is read: the merge's StashDB guard
// sees the IDs it merges, so no performer ends up with two StashDB people. The apply, waiting for
// the merge, finds its performer merged away.
func TestAManualMergeAndAProviderApplySerialize(t *testing.T) {
	fixture := newConcurrencyFixture(t)
	fixture.performer("p-kept", "Kept", "stashdb:s1")
	fixture.performer("p-other", "Other")
	ctx, cancel := context.WithTimeout(fixture.ctx, 20*time.Second)
	defer cancel()
	blocker, err := fixture.database.sql.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.ExecContext(ctx, `LOCK TABLE catalog_manual_relationship_authority IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	merged := make(chan error, 1)
	go func() {
		_, err := fixture.database.MergeCatalogEntities(ctx, "p-kept", "p-other", "operator")
		merged <- err
	}()
	fixture.waitForLockWait("%catalog_manual_relationship_authority%")
	applied := make(chan error, 1)
	go func() {
		_, err := fixture.database.AccumulateMetadataClaims(ctx, fixture.providers["stashdb"], "p-other", []ProviderMetadataClaim{{
			Field: "external_alias", ValueJSON: json.RawMessage(`{"namespace":"stashdb","externalId":"s2"}`),
			EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 100, ObservedAt: time.Now().UTC()}})
		applied <- err
	}()
	fixture.waitForLockWait("UPDATE libraries SET updated_at%")
	if err := blocker.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-merged; err != nil {
		t.Fatal(err)
	}
	if err := <-applied; err == nil {
		t.Fatal("the apply wrote to a performer merged away while it waited")
	}
	if ids := fixture.stashIDs("p-kept"); ids != 1 {
		t.Fatalf("the merged performer holds %d StashDB IDs", ids)
	}
}

// A merge and the gender refresh of the merge's source do not deadlock: the
// refresh holds the source's gender queue row, and the merge, which takes queue keys before any
// write, waits for it holding nothing the refresh needs, then completes.
func TestAMergeAndTheGenderRefreshDoNotDeadlock(t *testing.T) {
	fixture := newConcurrencyFixture(t)
	fixture.performer("p-kept", "Kept", "stashdb:s1")
	fixture.performer("p-source", "Source", "theporndb:t1")
	at := fixture.now()
	fixture.sql(`INSERT INTO scenes (id,library_id,title,created_at,updated_at) VALUES ('deadlock-scene',?,'Scene',?,?)`, defaultLibraryID, at, at)
	fixture.sql(`INSERT INTO scene_entity_relationships (scene_id,entity_id,position) VALUES ('deadlock-scene','p-source',0)`)
	fixture.sql(`INSERT INTO relational_metadata_claims (id,entity_id,field_name,value_json,provider,provider_version,evidence_json,confidence,authority,observed_at,created_at)
		VALUES ('gender-source','p-source','gender','"FEMALE"','theporndb','1','{}',1,100,?,?)`, at, at)
	ctx, cancel := context.WithTimeout(fixture.ctx, 20*time.Second)
	defer cancel()
	refresh, err := fixture.database.sql.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer refresh.Rollback()
	if _, err := refresh.ExecContext(ctx, `DELETE FROM content_category_dirty_genders WHERE entity_id = 'p-source'`); err != nil {
		t.Fatal(err)
	}
	merged := make(chan error, 1)
	go func() {
		_, err := fixture.database.MergeCatalogEntities(ctx, "p-kept", "p-source", "operator")
		merged <- err
	}()
	fixture.waitForLockWait("%content_category_dirty_genders%")
	_, refreshErr := fixture.database.refreshContentGendersTx(ctx, refresh, []string{"p-source"})
	if refreshErr == nil {
		refreshErr = refresh.Commit()
	}
	if mergeErr := <-merged; refreshErr != nil || mergeErr != nil {
		t.Fatalf("overlapping merge and gender refresh failed: refresh %v; merge %v", refreshErr, mergeErr)
	}
}
