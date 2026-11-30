package application_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/application"
	"github.com/Velvet-Project/velvet-server/internal/buildinfo"
	"github.com/Velvet-Project/velvet-server/internal/config"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

func TestAutomaticScannedThumbnailsSurviveRestartAndUnchangedRescan(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is required for the real-media pipeline proof")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("FFprobe is required for the real-media pipeline proof")
	}
	root := t.TempDir()
	input := filepath.Join(root, "fixture.mp4")
	create := exec.Command(ffmpeg, "-nostdin", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x180:rate=5", "-t", "3", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-y", input)
	if output, err := create.CombinedOutput(); err != nil {
		t.Fatalf("create synthetic media: %v %s", err, output)
	}
	// The first process answers runtime capability probes normally but blocks
	// execution, so shutdown deterministically interrupts an admitted asset.
	blockedFFmpeg := filepath.Join(t.TempDir(), "ffmpeg-blocked")
	wrapper := fmt.Sprintf("#!/bin/sh\nfor arg do\n  if [ \"$arg\" = \"-i\" ]; then exec sleep 300; fi\ndone\nexec %q \"$@\"\n", ffmpeg)
	if err := os.WriteFile(blockedFFmpeg, []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{HTTPAddress: ":8080", ShutdownTimeout: time.Second, DatabaseDriver: "postgres", DatabaseDSN: storagetest.DSN(t), LogLevel: "error",
		FFprobePath: ffprobe, FFprobeConcurrency: 1, FFprobeTimeout: 10 * time.Second,
		FFmpegPath: blockedFFmpeg, GeneratedAssetRoot: t.TempDir(), RuntimeRoot: t.TempDir(), GeneratedAssetTimeout: 30 * time.Second,
		BackgroundStallPercent: 100, BackgroundMemoryPercent: 100,
		BootstrapDeviceToken: testAdminDeviceToken, BootstrapDeviceScopes: []string{"catalog:read", "catalog:write"}}
	var app *application.Application
	start := func() {
		t.Helper()
		var err error
		app, err = application.NewWithOptions(context.Background(), cfg, buildinfo.Info{Version: "fixture"}, application.Options{IdentityResolver: adminIdentityResolver{}})
		if err != nil {
			t.Fatal(err)
		}
	}
	start()
	t.Cleanup(func() {
		if app != nil {
			_ = app.Close()
		}
	})
	libraryID := createTestLibrary(t, app, "Disposable pipeline proof")
	createTestSourceInLibrary(t, app, libraryID, "Synthetic media", root)
	scan := startTestScan(t, app, libraryID, http.StatusAccepted)
	waitForScanStatus(t, app, libraryID, scan.ID, "completed")
	read := func(path string, result any) {
		t.Helper()
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, response.Code, response.Body.String())
		}
		if err := json.Unmarshal(response.Body.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}
	type asset struct {
		ID, JobID, Status, Type string
		AttemptCount            int64
		Error                   struct{ Code, Message string }
	}
	assetsPath := "/api/v1/libraries/" + libraryID + "/generated-assets?limit=100"
	var interrupted asset
	deadline := time.Now().Add(20 * time.Second)
	for interrupted.ID == "" {
		var pending struct{ Items []asset }
		read(assetsPath, &pending)
		for _, item := range pending.Items {
			if item.Status == "running" && item.Type == "thumbnail" {
				interrupted = item
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("automatic thumbnail was not admitted: %#v", pending.Items)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	app = nil
	cfg.FFmpegPath = ffmpeg
	start()
	var before struct{ Items []asset }
	deadline = time.Now().Add(60 * time.Second)
	for {
		read(assetsPath, &before)
		ready := len(before.Items) >= 5
		for _, item := range before.Items {
			ready = ready && item.Status == "ready"
		}
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("automatic assets did not complete: %#v", before.Items)
		}
		time.Sleep(100 * time.Millisecond)
	}
	resumed := false
	for _, item := range before.Items {
		if item.ID == interrupted.ID && item.JobID == interrupted.JobID {
			resumed = true
		}
	}
	if !resumed || len(before.Items) != 5 {
		t.Fatalf("interrupted thumbnail did not resume its durable identity: before=%#v after=%#v", interrupted, before.Items)
	}
	var scenes struct {
		Items []struct{ ID, ArtworkURL string }
	}
	read("/api/v1/libraries/"+libraryID+"/scenes?limit=10", &scenes)
	if len(scenes.Items) != 1 || scenes.Items[0].ArtworkURL == "" {
		t.Fatalf("card did not receive ready artwork: %#v", scenes)
	}
	content := httptest.NewRecorder()
	app.Handler().ServeHTTP(content, newAuthenticatedRequest(http.MethodGet, scenes.Items[0].ArtworkURL, nil))
	if content.Code != http.StatusOK || len(content.Body.Bytes()) < 4 || content.Body.Bytes()[0] != 255 || content.Body.Bytes()[1] != 216 {
		t.Fatalf("thumbnail image not delivered: %d", content.Code)
	}
	var images struct{ Total int64 }
	read("/api/v1/libraries/"+libraryID+"/images?limit=1", &images)
	if images.Total != 0 {
		t.Fatal("generated artwork leaked into Images")
	}
	rescanRequest := httptest.NewRecorder()
	app.Handler().ServeHTTP(rescanRequest, newAuthenticatedRequest(http.MethodPost,
		"/api/v1/libraries/"+libraryID+"/scenes/"+scenes.Items[0].ID+"/rescan", nil))
	if rescanRequest.Code != http.StatusAccepted {
		t.Fatalf("queue targeted scene rescan: %d %s", rescanRequest.Code, rescanRequest.Body.String())
	}
	var targeted struct {
		Jobs []struct{ ID, Type, Status string }
	}
	if err := json.NewDecoder(rescanRequest.Body).Decode(&targeted); err != nil || len(targeted.Jobs) != 1 ||
		targeted.Jobs[0].Type != "path_scan" {
		t.Fatalf("targeted scene rescan response: %#v, %v", targeted, err)
	}
	deadline = time.Now().Add(10 * time.Second)
	for {
		var job struct{ Status string }
		read("/api/v1/libraries/"+libraryID+"/jobs/"+targeted.Jobs[0].ID, &job)
		if job.Status == "succeeded" {
			break
		}
		if job.Status == "failed" || job.Status == "cancelled" || time.Now().After(deadline) {
			t.Fatalf("targeted scene rescan did not complete: %#v", job)
		}
		time.Sleep(20 * time.Millisecond)
	}
	inspection := waitForFileInspection(t, app, libraryID, "completed")
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	app = nil
	start()
	scan = startTestScan(t, app, libraryID, http.StatusAccepted)
	rescan := waitForScanStatus(t, app, libraryID, scan.ID, "completed")
	if rescan.UnchangedFiles != 1 || rescan.HashedFiles != 0 || rescan.BytesHashed != 0 {
		t.Fatalf("unchanged rescan repeated verification: %#v", rescan)
	}
	// Observe beyond one automatic recovery interval; identity and attempt counts must stay fixed.
	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		var after struct{ Items []asset }
		read(assetsPath, &after)
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("restart/rescan duplicated asset work: before=%#v after=%#v", before, after)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if after := waitForFileInspection(t, app, libraryID, "completed"); after.AttemptCount != inspection.AttemptCount {
		t.Fatal("unchanged media was reinspected after restart")
	}
}
