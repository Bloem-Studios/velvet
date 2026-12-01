package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const bloemPurgeLibrary = "00000000-0000-4000-8000-000000000001"

type bloemMaintenanceFake struct {
	active     bool
	activeErr  error
	preview    storage.BloemMissingFiles
	scenes     []int // scene counts answered in order
	purgeErr   error
	removed    int
	purgeCalls []int // limits
}

func (fake *bloemMaintenanceFake) BloemLibraryScanActive(context.Context, string) (bool, error) {
	return fake.active, fake.activeErr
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

func useBloemMaintenance(t *testing.T, m httpapi.BloemLibraryMaintenance) {
	t.Helper()
	httpapi.SetBloemLibraryMaintenance(m)
	t.Cleanup(func() { httpapi.SetBloemLibraryMaintenance(nil) })
}

func bloemPurgePath(library string) string {
	return "/api/v1/bloem/admin/libraries/" + library + "/purge-missing"
}

func TestBloemPurgeDryRunChangesNothing(t *testing.T) {
	fake := &bloemMaintenanceFake{preview: storage.BloemMissingFiles{Locations: 8, Scenes: 3}, scenes: []int{10}}
	useBloemMaintenance(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	response := rig.do(http.MethodPost, bloemPurgePath(bloemPurgeLibrary), `{"dryRun":true}`)
	if response.Code != http.StatusOK {
		t.Fatalf("dry run: %d %s", response.Code, response.Body.String())
	}
	bloemJSON(t, response, `{"libraryId":"`+bloemPurgeLibrary+`","dryRun":true,"missingLocations":8,
		"scenesToDelete":3,"removedLocations":0,"scenesBefore":10,"scenesAfter":10}`)
	if len(fake.purgeCalls) != 0 {
		t.Fatalf("a dry run purged: %v", fake.purgeCalls)
	}
}

func TestBloemPurgeAppliesWithLimit(t *testing.T) {
	fake := &bloemMaintenanceFake{preview: storage.BloemMissingFiles{Locations: 8, Scenes: 3}, scenes: []int{10, 7},
		removed: 8}
	useBloemMaintenance(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	response := rig.do(http.MethodPost, bloemPurgePath(bloemPurgeLibrary), `{"dryRun":false,"limit":500}`)
	if response.Code != http.StatusOK {
		t.Fatalf("purge: %d %s", response.Code, response.Body.String())
	}
	bloemJSON(t, response, `{"libraryId":"`+bloemPurgeLibrary+`","dryRun":false,"missingLocations":8,
		"scenesToDelete":3,"removedLocations":8,"scenesBefore":10,"scenesAfter":7}`)
	if len(fake.purgeCalls) != 1 || fake.purgeCalls[0] != 500 {
		t.Fatalf("purge limits = %v, want [500]", fake.purgeCalls)
	}
	if rig.audit.count() == 0 {
		t.Fatal("the purge was not audited")
	}
}

func TestBloemPurgeRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		principal httpapi.Principal
		fake      *bloemMaintenanceFake
		body      string
		status    int
		code      string
	}{
		"viewer":          {bloemViewer, &bloemMaintenanceFake{}, `{"dryRun":false}`, 403, "command_forbidden"},
		"catalog reader":  {bloemReaderToken, &bloemMaintenanceFake{}, `{"dryRun":false}`, 403, "command_forbidden"},
		"no dryRun":       {bloemAdmin, &bloemMaintenanceFake{}, `{}`, 400, "invalid_request"},
		"empty body":      {bloemAdmin, &bloemMaintenanceFake{}, ``, 400, "invalid_request"},
		"limit 0":         {bloemAdmin, &bloemMaintenanceFake{}, `{"dryRun":false,"limit":0}`, 400, "invalid_request"},
		"limit too large": {bloemAdmin, &bloemMaintenanceFake{}, `{"dryRun":false,"limit":100001}`, 400, "invalid_request"},
		"unknown field":   {bloemAdmin, &bloemMaintenanceFake{}, `{"dryRun":false,"all":true}`, 400, "invalid_request"},
		"scan active":     {bloemAdmin, &bloemMaintenanceFake{active: true}, `{"dryRun":false}`, 409, "scan_active"},
		"unknown library": {bloemAdmin, &bloemMaintenanceFake{activeErr: storage.ErrBloemLibraryNotFound}, `{"dryRun":true}`, 404, "library_not_found"},
		"store error":     {bloemAdmin, &bloemMaintenanceFake{activeErr: errors.New("db down")}, `{"dryRun":true}`, 500, "internal_error"},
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
	fake := &bloemMaintenanceFake{scenes: []int{10, 9}, removed: 1, purgeErr: errors.New("boom")}
	useBloemMaintenance(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	response := rig.do(http.MethodPost, bloemPurgePath(bloemPurgeLibrary), `{"dryRun":false}`)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("%d %s, want 500", response.Code, response.Body.String())
	}
}
