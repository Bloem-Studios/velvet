package extensions

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// The legacy handoff holds restores off per account (HoldUserDataRestores:
// the restore-publication lock, then the workspace lock inside each read and
// invocation) while restores publish and advance under the same lock order.
// Run together, neither deadlocks, and every handoff snapshot sees one state:
// each restore raises the account's high-water mark, which a snapshot would
// show changing if a restore published inside it. Which side runs first is
// left to the scheduler here; TestARestoreWaitsOutAHeldAccount forces the
// overlap.
func TestARestoreAndTheHandoffRunTogetherWithoutDeadlock(t *testing.T) {
	registry := restorableUserDataProvider(t)
	handoff := userdata.New(registry.UserDataHandoffHost())
	handoff.SetTimeout(successDeadline(userdata.DefaultTimeout))
	subject := ActorSubject(true, "https://issuer.example", "alice")
	actor, err := registry.extensionActor(UserDataPluginID, subject, "user")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	var group sync.WaitGroup
	errs := make(chan error, 16)
	group.Add(2)
	go func() {
		defer group.Done()
		for round := range 3 {
			// A restore during which the handoff held an account is refused
			// (it still takes both locks first); either outcome is fine here.
			if err := registry.ImportOwnedData(ctx, UserDataPluginID, ownedArchive(t, map[string]string{
				"data/home-rails/actor.json":                               "restored",
				"data/clear-generations-established/" + actor.ID + ".json": fmt.Sprintf(`{"highWater":%d}`, 1000*(round+1))})); err != nil &&
				!errors.Is(err, ErrChangedDuringRestore) {
				errs <- err
				return
			}
		}
	}()
	go func() {
		defer group.Done()
		for range 3 {
			err := registry.HoldUserDataRestores(ctx, func() error {
				before, err := registry.UserDataClearEvidence(ctx, subject)
				if err != nil {
					return err
				}
				status, err := handoff.Invoke(ctx, subject, "user", userdata.Request{Operation: userdata.OpGetClearGenerations})
				if err != nil {
					return err
				}
				if _, err := handoff.Invoke(ctx, subject, "user", userdata.Request{Operation: userdata.OpImport,
					Resume:           []userdata.Resume{{LibraryID: "library-a", SceneID: "scene-a", PositionMS: 1, DurationMS: 2, UpdatedAt: time.Now()}},
					ClearGenerations: status.ClearGenerations}); err != nil {
					return err
				}
				after, err := registry.UserDataClearEvidence(ctx, subject)
				if err != nil {
					return err
				}
				if before.HighWater != after.HighWater || before.Established != after.Established {
					t.Errorf("a restore published inside a held account: %#v then %#v", before, after)
				}
				return nil
			})
			if err != nil {
				errs <- err
				return
			}
		}
	}()
	finished := make(chan struct{})
	go func() { group.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("a restore and the handoff deadlocked")
	}
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}
