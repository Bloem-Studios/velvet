package extensions

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// heldAccountWindow is how long a restore that reached the publication lock
// inside a held account is given to show it was not held off. A correct hold
// keeps it out however long the window is.
const heldAccountWindow = time.Second * raceSlowdown

// A restore that starts inside a held account (the barrier: the restore has
// spooled its upload and reached the publication lock) cannot publish until
// the account is released, so the account's evidence is one snapshot. The
// archive raises the account's high-water mark, which the evidence would
// show if it published.
func TestARestoreWaitsOutAHeldAccount(t *testing.T) {
	registry := restorableUserDataProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	subject := ActorSubject(true, "https://issuer.example", "alice")
	actor, err := registry.extensionActor(UserDataPluginID, subject, "user")
	if err != nil {
		t.Fatal(err)
	}
	writeOwned(t, registry.Registry, "clear-generations/"+actor.ID+".json", countersFile(nil))
	writeOwned(t, registry.Registry, "clear-generations-established/"+actor.ID+".json", `{"highWater":0}`)
	waiting := make(chan struct{})
	restoreLockWaitHook = sync.OnceFunc(func() { close(waiting) })
	defer func() { restoreLockWaitHook = func() {} }()
	restored := make(chan error, 1)
	err = registry.HoldUserDataRestores(ctx, func() error {
		before, err := registry.UserDataClearEvidence(ctx, subject)
		if err != nil {
			return err
		}
		if !before.Established || before.HighWater != 0 {
			t.Fatalf("seeded evidence: %#v", before)
		}
		go func() {
			restored <- registry.importOwnedData(ctx, UserDataPluginID, ownedArchive(t, map[string]string{
				"data/clear-generations-established/" + actor.ID + ".json": `{"highWater":50}`}))
		}()
		<-waiting
		select {
		case err := <-restored:
			t.Errorf("a restore published inside a held account: %v", err)
			restored <- err
		case <-time.After(heldAccountWindow):
		}
		after, err := registry.UserDataClearEvidence(ctx, subject)
		if err != nil {
			return err
		}
		if after.HighWater != before.HighWater || after.Established != before.Established {
			t.Errorf("the evidence changed inside a held account: %#v then %#v", before, after)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-restored; err != nil {
		t.Fatal(err)
	}
	after, err := registry.UserDataClearEvidence(ctx, subject)
	if err != nil || after.HighWater != 50 {
		t.Fatalf("the restore did not publish once the account was released: %#v %v", after, err)
	}
}

// stalledUpload is a restore upload that delivers its first bytes and then
// blocks until released.
type stalledUpload struct {
	sent    bool
	stalled chan struct{}
	release chan struct{}
}

func (upload *stalledUpload) Read(buffer []byte) (int, error) {
	if !upload.sent {
		upload.sent = true
		close(upload.stalled)
		return copy(buffer, "PK"), nil
	}
	<-upload.release
	return 0, errors.New("upload abandoned")
}

// A restore reads its upload before it takes any lock: while the upload is
// stalled, the handoff holds and releases accounts, invocations run, and an
// advance is not held up; abandoning the upload fails the restore cleanly.
func TestAStalledUploadHoldsNoLock(t *testing.T) {
	registry := restorableUserDataProvider(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	upload := &stalledUpload{stalled: make(chan struct{}), release: make(chan struct{})}
	restored := make(chan error, 1)
	go func() { restored <- registry.importOwnedData(ctx, UserDataPluginID, upload) }()
	<-upload.stalled
	held, release := context.WithTimeout(ctx, 10*time.Second*raceSlowdown)
	defer release()
	ran := false
	if err := registry.HoldUserDataRestores(held, func() error {
		ran = true
		_, err := registry.UserDataClearEvidence(held, ActorSubject(true, "https://issuer.example", "alice"))
		return err
	}); err != nil || !ran {
		t.Fatalf("a stalled upload held the handoff: %v (ran %v)", err, ran)
	}
	close(upload.release)
	if err := <-restored; err == nil {
		t.Fatalf("an abandoned upload: %v", err)
	}
}

// Waiting to hold an account (behind a restore that is publishing or an
// advance) honours the handoff's context: shutting the handoff down returns
// at once instead of after the restore. A restore waiting for the publication
// lock likewise stops when its request is cancelled.
func TestWaitingForThePublicationLockHonoursCancellation(t *testing.T) {
	registry := restorableUserDataProvider(t)
	registry.clearGenerationsMu.Lock()
	defer registry.clearGenerationsMu.Unlock()

	handoff, shutdown := context.WithCancel(context.Background())
	held := make(chan error, 1)
	go func() {
		held <- registry.HoldUserDataRestores(handoff, func() error {
			t.Error("an account was held while a restore held the lock")
			return nil
		})
	}()
	shutdown()
	select {
	case err := <-held:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("a cancelled hold: %v", err)
		}
	case <-time.After(10 * time.Second * raceSlowdown):
		t.Fatal("a cancelled handoff kept waiting for the publication lock")
	}

	waiting := make(chan struct{})
	restoreLockWaitHook = sync.OnceFunc(func() { close(waiting) })
	defer func() { restoreLockWaitHook = func() {} }()
	request, abandon := context.WithCancel(context.Background())
	restored := make(chan error, 1)
	go func() {
		restored <- registry.importOwnedData(request, UserDataPluginID, ownedArchive(t, map[string]string{
			"data/home-rails/actor.json": "restored"}))
	}()
	<-waiting
	abandon()
	select {
	case err := <-restored:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("a cancelled restore: %v", err)
		}
	case <-time.After(10 * time.Second * raceSlowdown):
		t.Fatal("a cancelled restore kept waiting for the publication lock")
	}
}
