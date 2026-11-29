package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

// openVRJobDatabase opens a database of the test's own.
func openVRJobDatabase(t *testing.T) *storage.Database {
	t.Helper()
	return storagetest.Open(t)
}

func TestVRReclassificationIsReportFirst(t *testing.T) {
	ctx := context.Background()
	database := openVRJobDatabase(t)
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "VR jobs"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "scenes", Kind: storage.LibrarySourceKindFilesystem, Locator: "/media/vr/scenes", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	scan, _, err := database.StartSourceScanJob(ctx, library.ID, source.ID)
	if err != nil || database.MarkScanJobRunning(ctx, scan.ID) != nil {
		t.Fatalf("start scan: %v", err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{ScanID: scan.ID, LibraryID: library.ID,
		SourceID: source.ID, RelativePath: "studio/something-sweet-8K.mp4", SHA256: strings.Repeat("a", 64),
		Size: 42, ModifiedAt: now, ObservedAt: now}}); err != nil {
		t.Fatalf("observe file: %v", err)
	}
	if _, err := database.CompleteScanJob(ctx, scan.ID, library.ID, []string{source.ID},
		storage.ScanCounters{ObservedFiles: 1}); err != nil {
		t.Fatal(err)
	}
	work, err := database.ClaimPendingInspection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CompleteInspection(ctx, storage.InspectionResult{BlobID: work.BlobID, Container: "mp4",
		DurationMS: 60_000, VideoCodec: "hevc", Width: 7680, Height: 3840}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.UpdateLibrarySource(ctx, source.ID, storage.CreateLibrarySourceParams{Name: source.Name,
		Kind: source.Kind, Locator: source.Locator, Enabled: true, VRLibrary: true}); err != nil {
		t.Fatal(err)
	}
	presentationKind := func() string {
		scenes, err := database.ListScenes(ctx, library.ID)
		if err != nil || len(scenes) != 1 {
			t.Fatalf("list scenes: %#v %v", scenes, err)
		}
		graph, err := database.GetCanonicalSceneGraph(ctx, scenes[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		return graph.Editions[0].Presentations[0].Presentation.Kind
	}
	if kind := presentationKind(); kind != "flat" {
		t.Fatalf("turning the setting on changed an existing presentation: %s", kind)
	}

	service, err := jobs.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })

	// An apply must follow a succeeded dry run.
	if _, _, err := service.StartVRReclassification(ctx, library.ID, jobs.VRReclassificationApply, ""); !errors.Is(err,
		jobs.ErrVRReclassificationDryRunRequired) {
		t.Fatalf("apply without a dry run = %v", err)
	}
	if _, _, err := service.StartVRReclassification(ctx, library.ID, "everything", ""); !errors.Is(err,
		storage.ErrInvalidJob) {
		t.Fatalf("unknown mode = %v", err)
	}

	dryRun, created, err := service.StartVRReclassification(ctx, library.ID, jobs.VRReclassificationDryRun, "")
	if err != nil || !created || dryRun.Type != storage.JobTypeVRReclassification || dryRun.Progress.Total != 1 {
		t.Fatalf("start dry run: %#v %t %v", dryRun, created, err)
	}
	dryRun = waitForJobStatus(t, database, library.ID, dryRun.ID, storage.JobSucceeded)
	var result jobs.VRReclassificationResult
	if err := json.Unmarshal(dryRun.ResultJSON, &result); err != nil || result.Mode != jobs.VRReclassificationDryRun ||
		result.Examined != 1 || result.Changed != 1 || result.ByRule["library"] != 1 || result.Proposals != 1 {
		t.Fatalf("dry run result = %s %v", dryRun.ResultJSON, err)
	}
	if strings.Contains(string(dryRun.ResultJSON), "something-sweet") {
		t.Fatalf("the job result exposes a path: %s", dryRun.ResultJSON)
	}
	if kind := presentationKind(); kind != "flat" {
		t.Fatalf("dry run changed the presentation: %s", kind)
	}
	report, err := service.VRReclassificationReport(ctx, library.ID, dryRun.ID)
	if err != nil || report.Result == nil || len(report.Samples) != 1 || !report.Progress.Done ||
		report.Samples[0].RelativePath != "studio/something-sweet-8K.mp4" || report.Samples[0].Rule != "library" ||
		report.Samples[0].ToStereoLayout != "side_by_side" {
		t.Fatalf("dry run report = %#v %v", report, err)
	}
	proposals, next, err := service.VRReclassificationProposals(ctx, library.ID, dryRun.ID, "library", "", 10)
	if err != nil || len(proposals) != 1 || next != "" || proposals[0].FromOrigin != "technical_default" {
		t.Fatalf("dry run proposals = %#v %q %v", proposals, next, err)
	}
	// The run is an ordinary operational job in the jobs list.
	listed, err := database.ListJobs(ctx, storage.ListJobsParams{LibraryID: library.ID, Limit: 10})
	if err != nil || len(listed) == 0 || listed[0].ID != dryRun.ID {
		t.Fatalf("the jobs list does not show the run: %#v %v", listed, err)
	}

	// One library's dry run does not approve another library's apply; an
	// apply that follows it changes the presentation.
	other, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.StartVRReclassification(ctx, other.ID, jobs.VRReclassificationApply, dryRun.ID); !errors.Is(err,
		jobs.ErrVRReclassificationDryRunRequired) {
		t.Fatalf("apply with another library's dry run = %v", err)
	}
	apply, created, err := service.StartVRReclassification(ctx, library.ID, jobs.VRReclassificationApply, dryRun.ID)
	if err != nil || !created {
		t.Fatalf("start apply: %#v %v", apply, err)
	}
	apply = waitForJobStatus(t, database, library.ID, apply.ID, storage.JobSucceeded)
	if err := json.Unmarshal(apply.ResultJSON, &result); err != nil || result.Mode != jobs.VRReclassificationApply ||
		result.Changed != 1 {
		t.Fatalf("apply result = %s %v", apply.ResultJSON, err)
	}
	if kind := presentationKind(); kind != "vr" {
		t.Fatalf("apply did not change the presentation: %s", kind)
	}
	status, err := service.VRReclassificationStatus(ctx, library.ID)
	if err != nil || status.DryRun == nil || status.DryRun.ID != dryRun.ID || status.Apply == nil ||
		status.Apply.ID != apply.ID {
		t.Fatalf("status = %#v %v", status, err)
	}

	// Once applied, a second apply finds nothing to change.
	again, _, err := service.StartVRReclassification(ctx, library.ID, jobs.VRReclassificationApply, dryRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	again = waitForJobStatus(t, database, library.ID, again.ID, storage.JobSucceeded)
	if err := json.Unmarshal(again.ResultJSON, &result); err != nil || result.Changed != 0 ||
		result.Skipped["already_applied"] != 1 {
		t.Fatalf("second apply result = %s %v", again.ResultJSON, err)
	}
}
