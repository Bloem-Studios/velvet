package storage_test

import (
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A performer's provider apply queues it for the identity check, which runs after the apply
// commits: draining the queue merges the reported pair.
func TestAPerformerApplyQueuesTheIdentityCheck(t *testing.T) {
	fixture := newIdentityFixture(t)
	stash, tpdb := fixture.halden()
	if !fixture.exists(tpdb) || !fixture.exists(stash) {
		t.Fatal("the apply itself merged; the check must run after it commits")
	}
	checked, err := fixture.drainPerformerIdentityQueue()
	if err != nil || checked == 0 {
		t.Fatalf("drained %d checks: %v", checked, err)
	}
	if fixture.exists(tpdb) {
		t.Fatal("draining the queue did not merge the pair")
	}
	if checked, err := fixture.database.ReconcileQueuedPerformerIdentities(fixture.ctx, 10); err != nil || checked != 0 {
		t.Fatalf("the queue was not emptied: %d more %v", checked, err)
	}
}

// A scene apply that links a performer queues the scene's performers for the check. A name-only
// pair already waiting in the possible-same-performer list stays exactly as it is, unmerged, even
// when a later link gives the two a shared scene (by design, no check acts on a
// waiting name-only pair; an administrator decides it).
func TestASceneApplyThatLinksAPerformerQueuesTheScenesPerformers(t *testing.T) {
	fixture := newIdentityFixture(t)
	stash := fixture.performer(fixture.stashdb, "7538f679-0000-4000-8000-000000000001", "Hollis Halden",
		claim{field: "aliases", value: []string{"Hollie Halden"}}, claim{field: "gender", value: "TRANSGENDER_FEMALE"})
	tpdb := fixture.performer(fixture.theporndb, "bd2400bc-0000-4000-8000-000000000002", "Hollie Halden",
		claim{field: "gender", value: "TRANSGENDER_FEMALE"})
	fixture.onScene(0, stash)
	if checked, err := fixture.drainPerformerIdentityQueue(); err != nil || checked == 0 {
		t.Fatalf("drained %d checks: %v", checked, err)
	}
	if !fixture.exists(tpdb) {
		t.Fatal("a bare name match merged")
	}
	waiting := fixture.identityItems(stash, tpdb)
	if len(waiting) != 1 {
		t.Fatalf("items %+v; want the name-only pair waiting", waiting)
	}
	if err := fixture.database.AccumulateSceneMetadataClaims(fixture.ctx, fixture.theporndb.ID, fixture.scenes[0].ID,
		[]storage.ProviderMetadataClaim{fixture.value(claim{field: "performers", value: []map[string]any{{"performer": map[string]string{
			"id": "bd2400bc-0000-4000-8000-000000000002", "name": "Hollie Halden", "namespace": "theporndb"}}}})}); err != nil {
		t.Fatal(err)
	}
	checked, err := fixture.drainPerformerIdentityQueue()
	if err != nil || checked == 0 {
		t.Fatalf("checked %d %v; want the scene's performers checked", checked, err)
	}
	if !fixture.exists(tpdb) || !fixture.exists(stash) {
		t.Fatal("a waiting name-only pair was merged")
	}
	after := fixture.identityItems(stash, tpdb)
	if len(after) != 1 || string(after[0].EvidenceJSON) != string(waiting[0].EvidenceJSON) || !after[0].ObservedAt.Equal(waiting[0].ObservedAt) {
		t.Fatalf("item %+v; want it exactly as it was", after)
	}
}

func (fixture *identityFixture) drainPerformerIdentityQueue() (int, error) {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		checked, err := fixture.database.ReconcileQueuedPerformerIdentities(fixture.ctx, 10)
		if err != nil || checked > 0 {
			return checked, err
		}
	}
	return 0, nil
}
