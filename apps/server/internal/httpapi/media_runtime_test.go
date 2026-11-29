package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/mediaruntime"
)

// The admin media-devices report names the FFmpeg in use honestly: an
// operator-supplied jellyfin-ffmpeg is accepted and reported as such, with its build
// configuration and fdk-aac; the public system info never shows its path or configuration.
func TestMediaDevicesReportTheOperatorSuppliedFFmpeg(t *testing.T) {
	database, _, _ := createHTTPCatalogFixture(t)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatalf("create job service: %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	fdkAAC, nonfree := true, false
	identity := mediaruntime.Identity{FFmpegPath: "/opt/operator/jellyfin-ffmpeg/ffmpeg",
		FFprobePath: "/opt/operator/jellyfin-ffmpeg/ffprobe", Version: "8.1.3-Jellyfin",
		BuildConfiguration: "--enable-gpl --enable-version3 --enable-libfdk-aac",
		SuppliedByOperator: true, Nonfree: &nonfree, FDKAAC: &fdkAAC, StashParity: mediaruntime.StashParityUnverified,
		State: mediaruntime.StateIdentified}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "media-admin", Roles: []string{"admin"}}},
		Audit: database, Jobs: service, JobRecords: database, Scenes: database,
		Catalog:      catalogread.New(database),
		MediaRuntime: func() mediaruntime.Identity { return identity },
	})
	routes := handler.Routes()
	devices := performJSONRequest(t, routes, http.MethodGet, "/api/v1/system/media-devices", nil, http.StatusOK)
	ffmpeg, ok := devices["ffmpeg"].(map[string]any)
	if !ok {
		t.Fatalf("media devices do not report the FFmpeg in use: %#v", devices)
	}
	for key, want := range map[string]any{
		"ffmpegPath": identity.FFmpegPath, "ffprobePath": identity.FFprobePath, "version": "8.1.3-Jellyfin",
		"buildConfiguration": identity.BuildConfiguration, "packaged": false, "suppliedByOperator": true,
		"nonfree": false, "fdkAac": true, "stashParity": "unverified", "state": "identified",
	} {
		if ffmpeg[key] != want {
			t.Errorf("ffmpeg.%s = %#v, want %#v", key, ffmpeg[key], want)
		}
	}
	info := performJSONRequest(t, routes, http.MethodGet, "/api/v1/system/info", nil, http.StatusOK)
	encoded := strings.ToLower(jsonString(t, info))
	for _, secret := range []string{"/opt/operator", "--enable-libfdk-aac"} {
		if strings.Contains(encoded, secret) {
			t.Errorf("public system info exposes %q", secret)
		}
	}
}

// The device page never waits for identification: while an FFmpeg that never
// answers is being identified, it reports state identifying at once.
func TestMediaDevicesDoNotWaitForIdentification(t *testing.T) {
	database, _, _ := createHTTPCatalogFixture(t)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatalf("create job service: %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	dir := t.TempDir()
	stuck := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(stuck, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	identifier := mediaruntime.NewIdentifier(stuck, stuck, mediaruntime.Pinned{})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go identifier.Run(ctx)
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "media-admin", Roles: []string{"admin"}}},
		Audit: database, Jobs: service, JobRecords: database, Scenes: database,
		Catalog: catalogread.New(database), MediaRuntime: identifier.Current,
	})
	started := time.Now()
	devices := performJSONRequest(t, handler.Routes(), http.MethodGet, "/api/v1/system/media-devices", nil, http.StatusOK)
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("the device page waited %s for identification", elapsed)
	}
	if ffmpeg := devices["ffmpeg"].(map[string]any); ffmpeg["state"] != "identifying" || ffmpeg["ffmpegPath"] != stuck {
		t.Fatalf("ffmpeg while identifying: %#v", ffmpeg)
	}
}

func jsonString(t *testing.T, value any) string {
	t.Helper()
	payload, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return string(payload)
}
