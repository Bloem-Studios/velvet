package stashparity_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/stashparity"
)

// stashRunFromManifest replays the committed goldens as if Stash had produced
// them on platform, so the check can be exercised without Docker.
func stashRunFromManifest(manifest stashparity.Manifest, image stashparity.StashImageRef, platform string) stashparity.StashRun {
	run := stashparity.StashRun{Provenance: stashparity.StashProvenance{Release: image.Release,
		ImageIndex: image.ImageIndex, Platform: platform, PlatformDigest: image.PlatformDigests[platform]},
		Rejected: []stashparity.StashRejection{}}
	for _, fixture := range manifest.Fixtures {
		if !fixture.Video {
			run.Rejected = append(run.Rejected, stashparity.StashRejection{RelativePath: fixture.File, Error: fixture.StashError})
			continue
		}
		run.Files = append(run.Files, stashparity.StashFile{RelativePath: fixture.File, Size: fixture.Size,
			DurationSeconds: fixture.StashDurationSeconds, OSHash: fixture.OSHash, MD5: fixture.MD5,
			PHash: fixture.StashPHash[platform], PHashHex16: fixture.PHash[platform]})
	}
	return run
}

func fileDigest(t *testing.T, path string) [32]byte {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return sha256.Sum256(payload)
}

// copyManifest copies the committed manifest so a test can prove the check
// leaves it byte-for-byte unchanged.
func copyManifest(t *testing.T) string {
	t.Helper()
	payload, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	path := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		t.Fatalf("copy manifest: %v", err)
	}
	return path
}

func fixtureDigests(t *testing.T) map[string][32]byte {
	t.Helper()
	entries, err := os.ReadDir(fixtureDir)
	if err != nil {
		t.Fatalf("list fixtures: %v", err)
	}
	digests := map[string][32]byte{}
	for _, entry := range entries {
		digests[entry.Name()] = fileDigest(t, filepath.Join(fixtureDir, entry.Name()))
	}
	return digests
}

func TestDiffGoldensReportsEveryChangedValue(t *testing.T) {
	recorded := loadManifest(t)
	fresh := loadManifest(t)
	fresh.Fixtures = append([]stashparity.GoldenFixture(nil), fresh.Fixtures...)
	changed := map[string]bool{}
	for index := range fresh.Fixtures {
		fixture := fresh.Fixtures[index]
		if !fixture.Video || len(changed) > 0 {
			continue
		}
		phash := map[string]string{}
		for platform, value := range fixture.PHash {
			phash[platform] = value
		}
		phash["linux/arm64"] = "0000000000000000"
		fixture.PHash, fixture.MD5 = phash, "00000000000000000000000000000000"
		fresh.Fixtures[index] = fixture
		changed[fixture.File] = true
	}
	if len(changed) == 0 {
		t.Fatal("no video fixture to change")
	}
	var file string
	for name := range changed {
		file = name
	}
	differences := stashparity.DiffGoldens(recorded, fresh, []string{"linux/amd64", "linux/arm64"})
	var fields []string
	for _, difference := range differences {
		if difference.File != file {
			t.Fatalf("unexpected difference %+v", difference)
		}
		fields = append(fields, difference.Field+"@"+difference.Platform)
	}
	if want := []string{"md5@", "phash@linux/arm64"}; !reflect.DeepEqual(fields, want) {
		t.Fatalf("differences = %v (%+v), want %v", fields, differences, want)
	}

	// A platform the fresh run did not cover is not a difference.
	if got := stashparity.DiffGoldens(recorded, fresh, []string{"linux/amd64"}); len(got) != 1 || got[0].Field != "md5" {
		t.Fatalf("amd64-only differences = %+v", got)
	}
	if got := stashparity.DiffGoldens(recorded, recorded, []string{"linux/amd64", "linux/arm64"}); len(got) != 0 {
		t.Fatalf("identical goldens differ: %+v", got)
	}

	// A fixture only one side has is reported, not ignored.
	fresh.Fixtures = fresh.Fixtures[1:]
	missing := stashparity.DiffGoldens(recorded, fresh, []string{"linux/arm64"})
	if len(missing) == 0 || missing[0].File != recorded.Fixtures[0].File || missing[0].Field != "fixture" {
		t.Fatalf("missing fixture differences = %+v", missing)
	}
}

func TestCheckReportsReleasesAndGoldenChangesWithoutWriting(t *testing.T) {
	pinned := stashparity.PinnedStashImage()
	newer := stashparity.StashImageRef{Release: "v0.33.0", ImageIndex: "stashapp/stash@sha256:" + strings.Repeat("a", 64),
		PlatformDigests: map[string]string{"linux/amd64": "sha256:" + strings.Repeat("b", 64),
			"linux/arm64": "sha256:" + strings.Repeat("c", 64)}}
	moved := pinned
	moved.ImageIndex = "stashapp/stash@sha256:" + strings.Repeat("d", 64)
	changePHash := func(run stashparity.StashRun) stashparity.StashRun {
		files := append([]stashparity.StashFile(nil), run.Files...)
		files[0].PHash, files[0].PHashHex16 = "1", "0000000000000001"
		run.Files = files
		return run
	}
	for _, test := range []struct {
		name          string
		latest        stashparity.StashImageRef
		mutate        func(stashparity.StashRun) stashparity.StashRun
		verdict       string
		newer         bool
		changed       bool
		exitCodeIsOne bool
	}{
		{name: "current", latest: pinned, verdict: stashparity.VerdictCurrent},
		{name: "newer release, same values", latest: newer, verdict: stashparity.VerdictRecordNewRelease, newer: true,
			exitCodeIsOne: true},
		{name: "newer release, changed values", latest: newer, mutate: changePHash,
			verdict: stashparity.VerdictInvestigate, newer: true, changed: true, exitCodeIsOne: true},
		{name: "same release, changed values", latest: pinned, mutate: changePHash,
			verdict: stashparity.VerdictInvestigate, changed: true, exitCodeIsOne: true},
		{name: "same release tag moved to another image", latest: moved, verdict: stashparity.VerdictInvestigate,
			exitCodeIsOne: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			manifest := copyManifest(t)
			beforeManifest, beforeFixtures := fileDigest(t, manifest), fixtureDigests(t)
			recorded := loadManifest(t)
			var ran []string
			report, err := stashparity.Check(context.Background(), stashparity.CheckConfig{
				Fixtures: fixtureDir, Manifest: manifest, Platforms: []string{"linux/amd64", "linux/arm64"},
				LatestRelease: func(context.Context) (string, error) { return test.latest.Release, nil },
				ResolveImage: func(_ context.Context, release string) (stashparity.StashImageRef, error) {
					if release != test.latest.Release {
						return stashparity.StashImageRef{}, errors.New("resolved the wrong release " + release)
					}
					return test.latest, nil
				},
				RunStash: func(_ context.Context, root string, config stashparity.StashConfig) (stashparity.StashRun, error) {
					if root != fixtureDir || !reflect.DeepEqual(config.Image, test.latest) {
						t.Fatalf("ran Stash on %s with %+v, want the latest image on the fixtures", root, config.Image)
					}
					ran = append(ran, config.Platform)
					run := stashRunFromManifest(recorded, config.Image, config.Platform)
					if test.mutate != nil && config.Platform == "linux/arm64" {
						run = test.mutate(run)
					}
					return run, nil
				},
			})
			if err != nil {
				t.Fatalf("check: %v", err)
			}
			if !reflect.DeepEqual(ran, []string{"linux/amd64", "linux/arm64"}) {
				t.Fatalf("ran Stash on %v", ran)
			}
			if report.RecordedRelease != stashparity.StashRelease || report.LatestRelease != test.latest.Release ||
				report.NewerRelease != test.newer || report.GoldensChanged != test.changed || report.Verdict != test.verdict ||
				report.VelvetStoredPHashVersion != "stash-v0.32.0-exact-v1" ||
				report.RecordedImageIndex != stashparity.StashImageIndex || report.LatestImageIndex != test.latest.ImageIndex {
				t.Fatalf("report = %+v", report)
			}
			if test.changed && (len(report.Differences) != 1 || report.Differences[0].Field != "phash" ||
				report.Differences[0].Platform != "linux/arm64" || report.Differences[0].Fresh != "0000000000000001") {
				t.Fatalf("differences = %+v", report.Differences)
			}
			if (report.ExitCode() == 1) != test.exitCodeIsOne {
				t.Fatalf("exit code %d for verdict %s", report.ExitCode(), report.Verdict)
			}
			if fileDigest(t, manifest) != beforeManifest {
				t.Fatal("the check rewrote the golden manifest")
			}
			if !reflect.DeepEqual(fixtureDigests(t), beforeFixtures) {
				t.Fatal("the check changed a fixture")
			}
			if _, err := json.Marshal(report); err != nil {
				t.Fatalf("report is not JSON: %v", err)
			}
		})
	}
}

// TestGoldensKeepsAnOldGoldenSetWhoseValuesDiffer: regenerating goldens may
// only refresh provenance in place. Changed values go to a new manifest.
func TestGoldensKeepsAnOldGoldenSetWhoseValuesDiffer(t *testing.T) {
	manifest := copyManifest(t)
	before := fileDigest(t, manifest)
	same := loadManifest(t)
	same.StashRelease = "v0.33.0"
	if err := stashparity.GuardGoldenReplacement(manifest, same); err != nil {
		t.Fatalf("equal values must be replaceable: %v", err)
	}
	changed := loadManifest(t)
	changed.Fixtures = append([]stashparity.GoldenFixture(nil), changed.Fixtures...)
	for index, fixture := range changed.Fixtures {
		if fixture.Video {
			changed.Fixtures[index].OSHash = "0000000000000000"
			break
		}
	}
	err := stashparity.GuardGoldenReplacement(manifest, changed)
	if err == nil || !strings.Contains(err.Error(), "oshash") {
		t.Fatalf("changed values must be refused, got %v", err)
	}
	if fileDigest(t, manifest) != before {
		t.Fatal("the guard rewrote the manifest")
	}
	if err := stashparity.GuardGoldenReplacement(filepath.Join(t.TempDir(), "manifest-v0.33.0.json"), changed); err != nil {
		t.Fatalf("a new golden set at a new path must be allowed: %v", err)
	}

	// Adding a fixture keeps every old value; dropping one does not.
	added := loadManifest(t)
	added.Fixtures = append(added.Fixtures, stashparity.GoldenFixture{File: "zz-new.mp4", Size: 9, Video: true})
	if err := stashparity.GuardGoldenReplacement(manifest, added); err != nil {
		t.Fatalf("adding a fixture must be allowed: %v", err)
	}
	dropped := loadManifest(t)
	dropped.Fixtures = dropped.Fixtures[1:]
	if err := stashparity.GuardGoldenReplacement(manifest, dropped); err == nil {
		t.Fatal("dropping a recorded fixture must be refused")
	}
}

func TestParseStashImageIndexRecordsPlatformDigests(t *testing.T) {
	raw := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[
		{"digest":"sha256:aaaa","platform":{"architecture":"amd64","os":"linux"}},
		{"digest":"sha256:bbbb","platform":{"architecture":"arm64","os":"linux","variant":"v8"}},
		{"digest":"sha256:cccc","platform":{"architecture":"unknown","os":"unknown"}},
		{"digest":"sha256:dddd","platform":{"architecture":"arm","os":"linux","variant":"v7"}}]}`)
	image, err := stashparity.ParseStashImageIndex("v0.33.0", raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	want := stashparity.StashImageRef{Release: "v0.33.0",
		ImageIndex:      "stashapp/stash@sha256:" + sha256Hex(raw),
		PlatformDigests: map[string]string{"linux/amd64": "sha256:aaaa", "linux/arm64": "sha256:bbbb"}}
	if !reflect.DeepEqual(image, want) {
		t.Fatalf("image = %+v, want %+v", image, want)
	}
	if _, err := stashparity.ParseStashImageIndex("v0.33.0", []byte(`{"manifests":[]}`)); err == nil {
		t.Fatal("an index without the pinned platforms must be refused")
	}
}

func sha256Hex(payload []byte) string {
	sum := sha256.Sum256(payload)
	const digits = "0123456789abcdef"
	var builder strings.Builder
	for _, value := range sum {
		builder.WriteByte(digits[value>>4])
		builder.WriteByte(digits[value&0x0f])
	}
	return builder.String()
}

func TestLatestStashReleaseReadsThePublishedRelease(t *testing.T) {
	body := `{"tag_name":"v0.33.0","draft":false,"prerelease":false}`
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Accept") != "application/vnd.github+json" {
			t.Errorf("accept header = %q", request.Header.Get("Accept"))
		}
		_, _ = writer.Write([]byte(body))
	}))
	defer server.Close()
	release, err := stashparity.LatestStashRelease(context.Background(), server.Client(), server.URL)
	if err != nil || release != "v0.33.0" {
		t.Fatalf("latest = %q, %v", release, err)
	}
	for _, refused := range []string{
		`{"tag_name":"v0.34.0-rc1","draft":false,"prerelease":true}`,
		`{"tag_name":"v0.34.0","draft":true,"prerelease":false}`,
		`{"tag_name":"latest","draft":false,"prerelease":false}`,
	} {
		body = refused
		if release, err := stashparity.LatestStashRelease(context.Background(), server.Client(), server.URL); err == nil {
			t.Fatalf("%s accepted as %q", refused, release)
		}
	}
}
