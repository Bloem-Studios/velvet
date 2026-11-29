package demo

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestBootstrapCreatesOneIdempotentDemoCatalogWithFlatVRAndCaptions(t *testing.T) {
	root := t.TempDir()
	flat := []byte("flat demo fixture bytes")
	vr := []byte("vr demo fixture bytes")
	writeFixture(t, root, "flat/Velvet Demo Flat.mp4", flat)
	writeFixture(t, root, "vr/Velvet Demo VR180 SBS.mp4", vr)
	manifest := validManifestForPaths(t, root, "flat/Velvet Demo Flat.mp4", "vr/Velvet Demo VR180 SBS.mp4")
	manifest.LibraryName = "Velvet Public Demo"
	manifest.Assets[0].SHA256, manifest.Assets[0].Bytes = digest(flat), int64(len(flat))
	manifest.Assets[1].SHA256, manifest.Assets[1].Bytes = digest(vr), int64(len(vr))
	manifestPath := filepath.Join(root, "manifest.json")
	payload, err := json.Marshal(manifest)
	if err != nil || os.WriteFile(manifestPath, payload, 0o600) != nil {
		t.Fatalf("write manifest: %v", err)
	}
	probe := filepath.Join(t.TempDir(), "ffprobe")
	probeScript := `#!/bin/sh
last=
for argument do last=$argument; done
case "$(cat "$last")" in
  "flat demo fixture bytes") printf '%s\n' '{"format":{"format_name":"mov,mp4","duration":"3.000","bit_rate":"500000"},"streams":[{"codec_type":"video","codec_name":"mpeg4","width":640,"height":360,"avg_frame_rate":"24/1","pix_fmt":"yuv420p"},{"codec_type":"subtitle","codec_name":"mov_text","tags":{"language":"eng"}}]}' ;;
  *) printf '%s\n' '{"format":{"format_name":"mov,mp4","duration":"3.000","bit_rate":"500000"},"streams":[{"codec_type":"video","codec_name":"mpeg4","width":640,"height":360,"avg_frame_rate":"24/1","pix_fmt":"yuv420p"}]}' ;;
esac
`
	if err := os.WriteFile(probe, []byte(probeScript), 0o700); err != nil {
		t.Fatalf("write fake ffprobe: %v", err)
	}
	demoDatabase := newDemoDatabase(t)
	configuration := BootstrapConfig{DatabaseDSN: demoDatabase.DSN,
		DataRoot:     demoDatabase.Root,
		ManifestPath: manifestPath, CorpusRoot: root, FFprobePath: probe, FFprobeConcurrency: 1,
		FFprobeTimeout: time.Second, Timeout: 5 * time.Second}

	first, err := Bootstrap(context.Background(), configuration)
	if err != nil {
		t.Fatalf("bootstrap demo: %v", err)
	}
	second, err := Bootstrap(context.Background(), configuration)
	if err != nil {
		t.Fatalf("repeat demo bootstrap: %v", err)
	}
	if first.LibraryID != second.LibraryID || first.SourceID != second.SourceID || first.AssetCount != 2 {
		t.Fatalf("bootstrap was not idempotent: first=%#v second=%#v", first, second)
	}

	database, err := storage.Open(context.Background(), storage.Config{DSN: demoDatabase.TestDSN})
	if err != nil {
		t.Fatalf("open demo database: %v", err)
	}
	defer database.Close()
	libraries, err := database.ListLibraries(context.Background())
	if err != nil || len(libraries) != 1 || libraries[0].Name != manifest.LibraryName {
		t.Fatalf("unexpected demo libraries: %#v %v", libraries, err)
	}
	sources, err := database.ListLibrarySourcesByLibrary(context.Background(), first.LibraryID)
	if err != nil || len(sources) != 1 || sources[0].Locator != root || sources[0].Writable {
		t.Fatalf("demo source is not isolated read-only media: %#v %v", sources, err)
	}
	page, err := database.ListScenesPage(context.Background(), storage.ListScenesPageParams{LibraryID: first.LibraryID, Limit: 10})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("demo catalog did not contain both scenes: %#v %v", page, err)
	}
	hasFlat, hasVR, hasCaption := false, false, false
	for _, scene := range page.Items {
		graph, graphErr := database.GetCanonicalSceneGraph(context.Background(), scene.ID)
		if graphErr != nil {
			t.Fatalf("load demo scene: %v", graphErr)
		}
		for _, edition := range graph.Editions {
			for _, presentation := range edition.Presentations {
				hasFlat = hasFlat || presentation.Presentation.Kind == "flat"
				hasVR = hasVR || presentation.Presentation.Kind == "vr" &&
					presentation.Presentation.Projection == "equirectangular_180" &&
					presentation.Presentation.StereoLayout == "side_by_side"
				for _, rendition := range presentation.Renditions {
					hasCaption = hasCaption || rendition.Rendition.SubtitleCodec == "mov_text"
				}
			}
		}
	}
	if !hasFlat || !hasVR || !hasCaption {
		t.Fatalf("demo catalog coverage is incomplete: flat=%v vr=%v captions=%v", hasFlat, hasVR, hasCaption)
	}
}

func TestBootstrapRejectsCanonicalMetadataThatDoesNotMatchManifest(t *testing.T) {
	corpusRoot := t.TempDir()
	flat, vr := []byte("flat demo fixture bytes"), []byte("vr demo fixture bytes")
	writeFixture(t, corpusRoot, "flat.mp4", flat)
	writeFixture(t, corpusRoot, "alternate.mp4", vr)
	manifest := validManifestForPaths(t, corpusRoot, "flat.mp4", "alternate.mp4")
	manifest.Assets[0].SHA256, manifest.Assets[0].Bytes = digest(flat), int64(len(flat))
	manifest.Assets[1].SHA256, manifest.Assets[1].Bytes = digest(vr), int64(len(vr))
	manifestPath := filepath.Join(corpusRoot, "manifest.json")
	payload, err := json.Marshal(manifest)
	if err != nil || os.WriteFile(manifestPath, payload, 0o600) != nil {
		t.Fatalf("write manifest: %v", err)
	}
	probe := filepath.Join(t.TempDir(), "ffprobe")
	probeScript := `#!/bin/sh
printf '%s\n' '{"format":{"format_name":"mov,mp4","duration":"3.000","bit_rate":"500000"},"streams":[{"codec_type":"video","codec_name":"mpeg4","width":640,"height":360,"avg_frame_rate":"24/1","pix_fmt":"yuv420p"},{"codec_type":"subtitle","codec_name":"mov_text"}]}'
`
	if err := os.WriteFile(probe, []byte(probeScript), 0o700); err != nil {
		t.Fatalf("write fake ffprobe: %v", err)
	}
	demoDatabase := newDemoDatabase(t)
	_, err = Bootstrap(context.Background(), BootstrapConfig{
		DatabaseDSN: demoDatabase.DSN, DataRoot: demoDatabase.Root,
		ManifestPath: manifestPath, CorpusRoot: corpusRoot, FFprobePath: probe,
		FFprobeConcurrency: 1, FFprobeTimeout: time.Second, Timeout: 5 * time.Second})
	if err == nil {
		t.Fatal("bootstrap accepted canonical flat metadata for a manifest-declared VR asset")
	}
}

// The bootstrap opens only the demo's dedicated database: the velvet_demo
// database over the socket inside its data root. Any other database, and the
// former SQLite file, is refused before anything is opened.
func TestBootstrapRefusesEveryDatabaseButTheDedicatedDemoDatabase(t *testing.T) {
	dataRoot := t.TempDir()
	socket := filepath.Join(dataRoot, "instance", "postgres")
	valid := BootstrapConfig{DataRoot: dataRoot, ManifestPath: "/demo/manifest.json", CorpusRoot: "/media/demo",
		FFprobePath: "ffprobe", FFprobeConcurrency: 1, FFprobeTimeout: time.Second, Timeout: time.Second,
		DatabaseDSN: "host=" + socket + " dbname=velvet_demo user=velvet_demo"}
	if err := validateBootstrapConfig(valid); err != nil {
		t.Fatalf("dedicated demo database refused: %v", err)
	}
	for _, dsn := range []string{
		filepath.Join(dataRoot, "instance", "demo.db"),
		"postgres://production-user:production-secret@production.invalid/customer",
		"host=127.0.0.1 dbname=velvet_demo user=velvet_demo",
		"host=" + socket + " dbname=velvet user=velvet_demo",
		"host=" + filepath.Join(t.TempDir(), "instance", "postgres") + " dbname=velvet_demo",
		"host=" + socket + ",production.invalid dbname=velvet_demo",
	} {
		configuration := valid
		configuration.DatabaseDSN = dsn
		if err := validateBootstrapConfig(configuration); err == nil {
			t.Fatalf("demo bootstrap accepted %q", dsn)
		}
	}
	relative := valid
	relative.DataRoot = "data"
	relative.DatabaseDSN = "host=data/instance/postgres dbname=velvet_demo"
	if err := validateBootstrapConfig(relative); err == nil {
		t.Fatal("demo bootstrap accepted a relative data root")
	}
}
