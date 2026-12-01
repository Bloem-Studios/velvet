package httpapi_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	bloemCombineSource    = "01a228d2-ec5a-79bf-94e7-b474d36f3bb4"
	bloemCombineCanonical = "01a228d1-0303-7be0-8097-c22f93feee01"
)

func bloemCombinePath(library string) string {
	return "/api/v1/bloem/admin/libraries/" + library + "/combine-scenes"
}

func bloemCombineBody(dryRun string) string {
	return `{"sourceSceneId":"` + bloemCombineSource + `","canonicalSceneId":"` + bloemCombineCanonical +
		`","dryRun":` + dryRun + `}`
}

func TestBloemCombineScenesAnswersTheResult(t *testing.T) {
	for _, dryRun := range []string{"true", "false"} {
		t.Run("dryRun "+dryRun, func(t *testing.T) {
			fake := &bloemMaintenanceFake{combineResult: storage.BloemCombineResult{SourceSceneID: bloemCombineSource,
				CanonicalSceneID: bloemCombineCanonical, TMDBID: "568467", EditionsBefore: 1, EditionsAfter: 2}}
			useBloemMaintenance(t, fake)
			rig := newBloemAdminRig(t, bloemAdmin)
			response := rig.do(http.MethodPost, bloemCombinePath(bloemPurgeLibrary), bloemCombineBody(dryRun))
			if response.Code != http.StatusOK {
				t.Fatalf("%d %s", response.Code, response.Body.String())
			}
			bloemJSON(t, response, `{"libraryId":"`+bloemPurgeLibrary+`","dryRun":`+dryRun+`,"sourceSceneId":"`+
				bloemCombineSource+`","canonicalSceneId":"`+bloemCombineCanonical+`","tmdbId":"568467",
				"editionsBefore":1,"editionsAfter":2}`)
			if want := bloemCombineSource + ">" + bloemCombineCanonical + " " + dryRun; len(fake.combineCalls) != 1 ||
				fake.combineCalls[0] != want {
				t.Fatalf("calls = %v, want [%s]", fake.combineCalls, want)
			}
		})
	}
}

func TestBloemCombineScenesRefusals(t *testing.T) {
	refused := func(code string) *bloemMaintenanceFake {
		return &bloemMaintenanceFake{combineErr: &storage.BloemCombineError{Code: code, Message: code}}
	}
	ok := &bloemMaintenanceFake{}
	for name, tc := range map[string]struct {
		fake   *bloemMaintenanceFake
		body   string
		status int
		code   string
		called bool
	}{
		"no dryRun":         {ok, `{"sourceSceneId":"` + bloemCombineSource + `","canonicalSceneId":"` + bloemCombineCanonical + `"}`, 400, "invalid_request", false},
		"bad source":        {ok, `{"sourceSceneId":"x","canonicalSceneId":"` + bloemCombineCanonical + `","dryRun":true}`, 400, "invalid_request", false},
		"unknown field":     {ok, `{"sourceSceneId":"` + bloemCombineSource + `","canonicalSceneId":"` + bloemCombineCanonical + `","dryRun":true,"x":1}`, 400, "invalid_request", false},
		"unknown library":   {&bloemMaintenanceFake{combineErr: storage.ErrBloemLibraryNotFound}, bloemCombineBody("true"), 404, "library_not_found", true},
		"scene not found":   {refused(storage.BloemCombineSceneNotFound), bloemCombineBody("true"), 404, "combine_scene_not_found", true},
		"same scene":        {refused(storage.BloemCombineSameScene), bloemCombineBody("true"), 400, "combine_same_scene", true},
		"no tmdb":           {refused(storage.BloemCombineCanonicalNoTMDB), bloemCombineBody("false"), 409, "combine_canonical_without_tmdb", true},
		"tmdb differs":      {refused(storage.BloemCombineTMDBDiffers), bloemCombineBody("false"), 409, "combine_tmdb_differs", true},
		"already combined":  {refused(storage.BloemCombineAlreadyCombined), bloemCombineBody("false"), 409, "combine_already_combined", true},
		"too many editions": {refused(storage.BloemCombineTooManyEditions), bloemCombineBody("false"), 409, "combine_too_many_editions", true},
		"store error":       {&bloemMaintenanceFake{combineErr: errors.New("db down")}, bloemCombineBody("false"), 500, "internal_error", true},
	} {
		t.Run(name, func(t *testing.T) {
			tc.fake.combineCalls = nil
			useBloemMaintenance(t, tc.fake)
			rig := newBloemAdminRig(t, bloemAdmin)
			response := rig.do(http.MethodPost, bloemCombinePath(bloemPurgeLibrary), tc.body)
			if response.Code != tc.status || bloemErrorCode(t, response) != tc.code {
				t.Fatalf("%d %s, want %d %s", response.Code, response.Body.String(), tc.status, tc.code)
			}
			if called := len(tc.fake.combineCalls) > 0; called != tc.called {
				t.Fatalf("store called = %t, want %t", called, tc.called)
			}
		})
	}
}

func TestBloemCombineScenesIsAdminOnly(t *testing.T) {
	for name, principal := range map[string]httpapi.Principal{"viewer": bloemViewer, "catalog reader": bloemReaderToken} {
		t.Run(name, func(t *testing.T) {
			fake := &bloemMaintenanceFake{}
			useBloemMaintenance(t, fake)
			rig := newBloemAdminRig(t, principal)
			response := rig.do(http.MethodPost, bloemCombinePath(bloemPurgeLibrary), bloemCombineBody("false"))
			if response.Code != http.StatusForbidden || bloemErrorCode(t, response) != "command_forbidden" {
				t.Fatalf("%d %s, want 403 command_forbidden", response.Code, response.Body.String())
			}
			if len(fake.combineCalls) != 0 {
				t.Fatalf("a refused request combined: %v", fake.combineCalls)
			}
		})
	}
}

func TestBloemCombineScenesWithoutStoreIs503(t *testing.T) {
	useBloemMaintenance(t, nil)
	rig := newBloemAdminRig(t, bloemAdmin)
	response := rig.do(http.MethodPost, bloemCombinePath(bloemPurgeLibrary), bloemCombineBody("true"))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d %s, want 503", response.Code, response.Body.String())
	}
}
