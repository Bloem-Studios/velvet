package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const bloemPurgeLibrary = "00000000-0000-4000-8000-000000000001"

var bloemPurgeScanTime = time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)

type bloemMaintenanceFake struct {
	check      storage.BloemPurgeCheck
	checkErr   error
	preview    storage.BloemMissingFiles
	scenes     []int // scene counts answered in order
	purgeErr   error
	removed    int
	purgeCalls []int // limits

	combineResult storage.BloemCombineResult
	combineErr    error
	combineCalls  []string // "source>canonical dryRun"
}

func (fake *bloemMaintenanceFake) BloemCombineScenes(_ context.Context, _ string, source, canonical string,
	dryRun bool) (storage.BloemCombineResult, error) {
	fake.combineCalls = append(fake.combineCalls, fmt.Sprintf("%s>%s %t", source, canonical, dryRun))
	return fake.combineResult, fake.combineErr
}

func (fake *bloemMaintenanceFake) BloemPurgeCheck(context.Context, string) (storage.BloemPurgeCheck, error) {
	return fake.check, fake.checkErr
}

func (fake *bloemMaintenanceFake) BloemPreviewMissingFiles(context.Context, string) (storage.BloemMissingFiles, error) {
	return fake.preview, nil
}

func (fake *bloemMaintenanceFake) BloemLibrarySceneCount(context.Context, string) (int, error) {
	if len(fake.scenes) == 0 {
		return 0, nil
	}
	count := fake.scenes[0]
	fake.scenes = fake.scenes[1:]
	return count, nil
}

func (fake *bloemMaintenanceFake) BloemPurgeMissingFiles(_ context.Context, _ string, limit int) (int, error) {
	fake.purgeCalls = append(fake.purgeCalls, limit)
	return fake.removed, fake.purgeErr
}

// cleanBloemCheck is a check with a completed scan and nothing blocking.
func cleanBloemCheck() storage.BloemPurgeCheck {
	completed := bloemPurgeScanTime.Add(time.Hour)
	return storage.BloemPurgeCheck{LastScan: &storage.BloemLastScan{ID: "scan-1", Status: "completed",
		Phase: "complete", ObservedFiles: 1464, MissingFiles: 2542, CreatedAt: bloemPurgeScanTime,
		CompletedAt: &completed}}
}

const bloemCleanLastScanJSON = `{"id":"scan-1","status":"completed","phase":"complete","observedFiles":1464,
	"missingFiles":2542,"failedFiles":0,"createdAt":"2026-12-01T04:00:00Z","completedAt":"2026-12-01T05:00:00Z"}`

func useBloemMaintenance(t *testing.T, m httpapi.BloemLibraryMaintenance) {
	t.Helper()
	httpapi.SetBloemLibraryMaintenance(m)
	t.Cleanup(func() { httpapi.SetBloemLibraryMaintenance(nil) })
}

func bloemPurgePath(library string) string {
	return "/api/v1/bloem/admin/libraries/" + library + "/purge-missing"
}

func bloemErrorMessage(t *testing.T, body []byte) string {
	t.Helper()
	var decoded struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded.Error.Message
}

func TestBloemPurgeDryRunChangesNothing(t *testing.T) {
	fake := &bloemMaintenanceFake{check: cleanBloemCheck(), preview: storage.BloemMissingFiles{Locations: 8, Scenes: 3},
		scenes: []int{10}}
	useBloemMaintenance(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	response := rig.do(http.MethodPost, bloemPurgePath(bloemPurgeLibrary), `{"dryRun":true}`)
	if response.Code != http.StatusOK {
		t.Fatalf("dry run: %d %s", response.Code, response.Body.String())
	}
	bloemJSON(t, response, `{"libraryId":"`+bloemPurgeLibrary+`","dryRun":true,"missingLocations":8,
		"scenesToDelete":3,"removedLocations":0,"scenesBefore":10,"scenesAfter":10,
		"lastScan":`+bloemCleanLastScanJSON+`,"filesNotInCatalog":0,"blockedBy":[]}`)
	if len(fake.purgeCalls) != 0 {
		t.Fatalf("a dry run purged: %v", fake.purgeCalls)
	}
}

// A dry run reports every reason an apply would be refused, and still answers 200.
func TestBloemPurgeDryRunReportsBlocks(t *testing.T) {
	check := storage.BloemPurgeCheck{FilesNotInCatalog: 2, Blocks: []storage.BloemPurgeBlock{
		{Code: storage.BloemPurgeScanActive, Message: "scanning"},
		{Code: storage.BloemPurgeFilesNotInCatalog, Message: "2 videos"},
	}}
	fake := &bloemMaintenanceFake{check: check, scenes: []int{10}}
	useBloemMaintenance(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	response := rig.do(http.MethodPost, bloemPurgePath(bloemPurgeLibrary), `{"dryRun":true}`)
	if response.Code != http.StatusOK {
		t.Fatalf("dry run: %d %s", response.Code, response.Body.String())
	}
	bloemJSON(t, response, `{"libraryId":"`+bloemPurgeLibrary+`","dryRun":true,"missingLocations":0,
		"scenesToDelete":0,"removedLocations":0,"scenesBefore":10,"scenesAfter":10,"lastScan":null,
		"filesNotInCatalog":2,"blockedBy":[{"code":"scan_active","message":"scanning"},
		{"code":"purge_files_not_in_catalog","message":"2 videos"}]}`)
}

func TestBloemPurgeAppliesWithLimit(t *testing.T) {
	fake := &bloemMaintenanceFake{check: cleanBloemCheck(), preview: storage.BloemMissingFiles{Locations: 8, Scenes: 3},
		scenes: []int{10, 7}, removed: 8}
	useBloemMaintenance(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	response := rig.do(http.MethodPost, bloemPurgePath(bloemPurgeLibrary),
		`{"dryRun":false,"limit":500,"expectScenesToDelete":3}`)
	if response.Code != http.StatusOK {
		t.Fatalf("purge: %d %s", response.Code, response.Body.String())
	}
	bloemJSON(t, response, `{"libraryId":"`+bloemPurgeLibrary+`","dryRun":false,"missingLocations":8,
		"scenesToDelete":3,"removedLocations":8,"scenesBefore":10,"scenesAfter":7,
		"lastScan":`+bloemCleanLastScanJSON+`,"filesNotInCatalog":0,"blockedBy":[]}`)
	if len(fake.purgeCalls) != 1 || fake.purgeCalls[0] != 500 {
		t.Fatalf("purge limits = %v, want [500]", fake.purgeCalls)
	}
	if rig.audit.count() == 0 {
		t.Fatal("the purge was not audited")
	}
}

func TestBloemPurgeRefusals(t *testing.T) {
	blocked := func(codes ...string) *bloemMaintenanceFake {
		check := cleanBloemCheck()
		for _, code := range codes {
			check.Blocks = append(check.Blocks, storage.BloemPurgeBlock{Code: code, Message: code})
		}
		return &bloemMaintenanceFake{check: check, preview: storage.BloemMissingFiles{Locations: 8, Scenes: 3}}
	}
	apply := `{"dryRun":false,"expectScenesToDelete":3}`
	for name, tc := range map[string]struct {
		principal httpapi.Principal
		fake      *bloemMaintenanceFake
		body      string
		status    int
		code      string
	}{
		"viewer":               {bloemViewer, blocked(), apply, 403, "command_forbidden"},
		"catalog reader":       {bloemReaderToken, blocked(), apply, 403, "command_forbidden"},
		"no dryRun":            {bloemAdmin, blocked(), `{}`, 400, "invalid_request"},
		"empty body":           {bloemAdmin, blocked(), ``, 400, "invalid_request"},
		"dryRun null":          {bloemAdmin, blocked(), `{"dryRun":null}`, 400, "invalid_request"},
		"limit 0":              {bloemAdmin, blocked(), `{"dryRun":false,"limit":0,"expectScenesToDelete":3}`, 400, "invalid_request"},
		"limit too large":      {bloemAdmin, blocked(), `{"dryRun":false,"limit":100001,"expectScenesToDelete":3}`, 400, "invalid_request"},
		"unknown field":        {bloemAdmin, blocked(), `{"dryRun":false,"all":true}`, 400, "invalid_request"},
		"apply without expect": {bloemAdmin, blocked(), `{"dryRun":false}`, 400, "invalid_request"},
		"negative expect":      {bloemAdmin, blocked(), `{"dryRun":false,"expectScenesToDelete":-1}`, 400, "invalid_request"},
		"expect mismatch":      {bloemAdmin, blocked(), `{"dryRun":false,"expectScenesToDelete":4}`, 409, "purge_expectation_mismatch"},
		"scan active":          {bloemAdmin, blocked(storage.BloemPurgeScanActive), apply, 409, "scan_active"},
		"path scan active":     {bloemAdmin, blocked(storage.BloemPurgePathScanActive), apply, 409, "purge_path_scan_active"},
		"scan not completed":   {bloemAdmin, blocked(storage.BloemPurgeNoCompletedScan), apply, 409, "purge_scan_not_completed"},
		"scan failed files":    {bloemAdmin, blocked(storage.BloemPurgeScanFailedFiles), apply, 409, "purge_scan_failed_files"},
		"scan before source":   {bloemAdmin, blocked(storage.BloemPurgeScanBeforeSource), apply, 409, "purge_scan_predates_source"},
		"resumable scan":       {bloemAdmin, blocked(storage.BloemPurgeResumableScan), apply, 409, "purge_resumable_scan"},
		"files not in catalog": {bloemAdmin, blocked(storage.BloemPurgeFilesNotInCatalog), apply, 409, "purge_files_not_in_catalog"},
		"source unreadable":    {bloemAdmin, blocked(storage.BloemPurgeSourceUnreadable), apply, 409, "purge_source_unreadable"},
		"first block wins": {bloemAdmin, blocked(storage.BloemPurgeScanFailedFiles, storage.BloemPurgeResumableScan),
			apply, 409, "purge_scan_failed_files"},
		"unknown library": {bloemAdmin, &bloemMaintenanceFake{checkErr: storage.ErrBloemLibraryNotFound}, `{"dryRun":true}`,
			404, "library_not_found"},
		"store error": {bloemAdmin, &bloemMaintenanceFake{checkErr: errors.New("db down")}, `{"dryRun":true}`, 500,
			"internal_error"},
	} {
		t.Run(name, func(t *testing.T) {
			useBloemMaintenance(t, tc.fake)
			rig := newBloemAdminRig(t, tc.principal)
			response := rig.do(http.MethodPost, bloemPurgePath(bloemPurgeLibrary), tc.body)
			if response.Code != tc.status || bloemErrorCode(t, response) != tc.code {
				t.Fatalf("%d %s, want %d %s", response.Code, response.Body.String(), tc.status, tc.code)
			}
			if len(tc.fake.purgeCalls) != 0 {
				t.Fatalf("a refused request purged: %v", tc.fake.purgeCalls)
			}
		})
	}
}

func TestBloemPurgeWithoutStoreIs503(t *testing.T) {
	useBloemMaintenance(t, nil)
	rig := newBloemAdminRig(t, bloemAdmin)
	response := rig.do(http.MethodPost, bloemPurgePath(bloemPurgeLibrary), `{"dryRun":true}`)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d %s, want 503", response.Code, response.Body.String())
	}
}

func TestBloemPurgeReportsFailure(t *testing.T) {
	fake := &bloemMaintenanceFake{check: cleanBloemCheck(), preview: storage.BloemMissingFiles{Locations: 8, Scenes: 3},
		scenes: []int{10, 9}, removed: 1, purgeErr: errors.New("boom")}
	useBloemMaintenance(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	response := rig.do(http.MethodPost, bloemPurgePath(bloemPurgeLibrary), `{"dryRun":false,"expectScenesToDelete":3}`)
	if response.Code != http.StatusInternalServerError || bloemErrorCode(t, response) != "purge_failed" {
		t.Fatalf("%d %s, want 500 purge_failed", response.Code, response.Body.String())
	}
	if message := bloemErrorMessage(t, response.Body.Bytes()); !strings.Contains(message, "after removing 1 of 8") {
		t.Fatalf("message %q does not say how many were removed", message)
	}
}

func TestBloemPurgeStopsWhenAScanStarts(t *testing.T) {
	fake := &bloemMaintenanceFake{check: cleanBloemCheck(), preview: storage.BloemMissingFiles{Locations: 8, Scenes: 3},
		scenes: []int{10, 9}, removed: 2, purgeErr: storage.ErrBloemPurgeScanStarted}
	useBloemMaintenance(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	response := rig.do(http.MethodPost, bloemPurgePath(bloemPurgeLibrary), `{"dryRun":false,"expectScenesToDelete":3}`)
	if response.Code != http.StatusConflict || bloemErrorCode(t, response) != "scan_active" {
		t.Fatalf("%d %s, want 409 scan_active", response.Code, response.Body.String())
	}
	if message := bloemErrorMessage(t, response.Body.Bytes()); !strings.Contains(message, "after removing 2 of 8") {
		t.Fatalf("message %q does not say how many were removed", message)
	}
}

// Every block storage can answer has its own API code (an unknown one would be "purge_blocked").
func TestBloemPurgeBlocksHaveTheirOwnCodes(t *testing.T) {
	for _, code := range []string{storage.BloemPurgeScanActive, storage.BloemPurgePathScanActive,
		storage.BloemPurgeNoCompletedScan, storage.BloemPurgeScanFailedFiles, storage.BloemPurgeScanBeforeSource,
		storage.BloemPurgeResumableScan, storage.BloemPurgeFilesNotInCatalog, storage.BloemPurgeSourceUnreadable} {
		check := cleanBloemCheck()
		check.Blocks = []storage.BloemPurgeBlock{{Code: code, Message: code}}
		useBloemMaintenance(t, &bloemMaintenanceFake{check: check})
		rig := newBloemAdminRig(t, bloemAdmin)
		response := rig.do(http.MethodPost, bloemPurgePath(bloemPurgeLibrary), `{"dryRun":false,"expectScenesToDelete":0}`)
		if got := bloemErrorCode(t, response); got != code {
			t.Errorf("block %s answered %s", code, got)
		}
	}
}
