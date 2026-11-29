package jobs

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A catalog reader cannot queue the whole flat library: an
// account has at most SeekVideoAccountQuota on-demand seek videos queued or
// running, and a full quota still lets a request for an existing one through.
func TestOnDemandSeekVideosStopAtTheAccountQuota(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	type video struct{ scene, rendition string }
	videos := make([]video, 0, SeekVideoAccountQuota+1)
	for index := range SeekVideoAccountQuota + 1 {
		scene, _, rendition := fixture.addInspectedVideo(t, fmt.Sprintf("flat-%02d.mp4", index),
			"0123456789abcdef"[index], flatSeekVideoSource)
		videos = append(videos, video{scene, rendition})
	}
	service := newPipelineService(t, fixture.database, parkedAssetRunner{})
	reader := SeekVideoRequester{Credential: "credential:quest", Account: "viewer"}
	for _, item := range videos[:SeekVideoAccountQuota] {
		if err := service.RequestSeekVideoFor(ctx, reader, item.scene, item.rendition); err != nil {
			t.Fatal(err)
		}
	}
	last := videos[SeekVideoAccountQuota]
	if err := service.RequestSeekVideoFor(ctx, reader, last.scene, last.rendition); !errors.Is(err, ErrSeekVideoQuota) {
		t.Fatalf("request beyond the account quota = %v", err)
	}
	if _, found, _ := fixture.database.FindSeekVideo(ctx, fixture.library.ID, last.rendition); found {
		t.Fatal("a refused request queued a seek video")
	}
	// The same scene again queues nothing and passes the full quota.
	if err := service.RequestSeekVideoFor(ctx, reader, videos[0].scene, videos[0].rendition); err != nil {
		t.Fatalf("an existing seek video was refused: %v", err)
	}
	// Another account has its own quota.
	other := SeekVideoRequester{Credential: "credential:other", Account: "other"}
	if err := service.RequestSeekVideoFor(ctx, other, last.scene, last.rendition); err != nil {
		t.Fatalf("another account was refused: %v", err)
	}
}

func TestOnDemandSeekVideoSubmissionsAreRateLimitedPerCredential(t *testing.T) {
	var ledger seekVideoLedger
	now := time.Now()
	for range SeekVideoSubmissionLimit {
		if !ledger.allowSubmission("credential:quest", now) {
			t.Fatal("a submission within the limit was refused")
		}
	}
	if ledger.allowSubmission("credential:quest", now) {
		t.Fatal("a submission beyond the limit was allowed")
	}
	if !ledger.allowSubmission("credential:other", now) {
		t.Fatal("another credential shares the limit")
	}
	if !ledger.allowSubmission("credential:quest", now.Add(SeekVideoSubmissionWindow)) {
		t.Fatal("the window did not slide")
	}
}

func TestFinishedOnDemandSeekVideosLeaveTheQuota(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	scene, _, rendition := fixture.addInspectedVideo(t, "flat.mp4", 'a', flatSeekVideoSource)
	service := newPipelineService(t, fixture.database, completingAssetRunner{database: fixture.database})
	reader := SeekVideoRequester{Credential: "credential:quest", Account: "viewer"}
	if err := service.RequestSeekVideoFor(ctx, reader, scene, rendition); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "the seek video to finish", func() bool {
		asset, found, _ := fixture.database.FindSeekVideo(ctx, fixture.library.ID, rendition)
		return found && asset.Status == string(storage.GeneratedAssetReady)
	})
	if account, global := service.seekVideoRequests.prune(ctx, fixture.database); account["viewer"] != 0 || global != 0 {
		t.Fatalf("a finished seek video still counts: %v %d", account, global)
	}
}

// failingAssetReads fails every generated asset read with err.
type failingAssetReads struct {
	*storage.Database
	err error
}

func (reads failingAssetReads) GetGeneratedAsset(context.Context, string, string) (storage.GeneratedAsset, error) {
	return storage.GeneratedAsset{}, reads.err
}

// A cancelled or failed read of an outstanding seek
// video keeps its reservation; only a terminal status or a missing asset
// releases it.
func TestSeekVideoQuotaKeepsReservationsWhenTheReadFails(t *testing.T) {
	fixture := newBackfillFixture(t)
	var ledger seekVideoLedger
	ledger.record("viewer", "asset-1", fixture.library.ID)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, reads := range []Repository{
		failingAssetReads{Database: fixture.database, err: context.Canceled},
		failingAssetReads{Database: fixture.database, err: errors.New("connection reset")},
	} {
		if account, global := ledger.prune(cancelled, reads); account["viewer"] != 1 || global != 1 {
			t.Fatalf("a failed read released the reservation: %v %d", account, global)
		}
	}
	missing := failingAssetReads{Database: fixture.database, err: storage.ErrGeneratedAssetNotFound}
	if account, global := ledger.prune(context.Background(), missing); account["viewer"] != 0 || global != 0 {
		t.Fatalf("a missing asset kept its reservation: %v %d", account, global)
	}
}

func TestSeekVideoSubmissionWindowsEvictTheLeastRecentCredentialOnly(t *testing.T) {
	var ledger seekVideoLedger
	start := time.Now()
	for index := range seekVideoCredentialLimit {
		ledger.allowSubmission(fmt.Sprintf("credential:%d", index), start.Add(time.Duration(index)*time.Millisecond))
	}
	for range SeekVideoSubmissionLimit {
		ledger.allowSubmission("credential:5", start.Add(time.Hour))
	}
	ledger.allowSubmission("credential:new", start.Add(2*time.Hour))
	if _, kept := ledger.submissions["credential:0"]; kept {
		t.Fatal("the least recent credential was kept")
	}
	if len(ledger.submissions) != seekVideoCredentialLimit {
		t.Fatalf("ledger holds %d credentials", len(ledger.submissions))
	}
	if ledger.allowSubmission("credential:5", start.Add(time.Hour+time.Second)) {
		t.Fatal("eviction wiped another credential's window")
	}
}
