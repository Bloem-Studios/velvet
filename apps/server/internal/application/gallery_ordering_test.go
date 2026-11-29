package application_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/application"
)

type orderedGallery struct {
	ID           string
	CoverImageID string
	Chapters     []struct {
		Index int64
		Title string
	}
	Items []struct {
		Image        struct{ ID, Title string }
		Position     int64
		ChapterIndex *int64
	}
}

func scanGalleryFixture(t *testing.T, app *application.Application, libraryID string) {
	t.Helper()
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodPost, "/api/v1/libraries/"+libraryID+"/scans", nil))
	var scan struct{ ID string }
	if response.Code != http.StatusAccepted || json.Unmarshal(response.Body.Bytes(), &scan) != nil {
		t.Fatalf("start scan: %d %s", response.Code, response.Body.String())
	}
	waitForScanStatus(t, app, libraryID, scan.ID, "completed")
}

func readOnlyGallery(t *testing.T, app *application.Application, libraryID string) orderedGallery {
	t.Helper()
	base := "/api/v1/libraries/" + libraryID + "/galleries"
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodGet, base, nil))
	var page struct {
		Total int64
		Items []struct{ ID string }
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &page) != nil || page.Total != 1 || len(page.Items) != 1 {
		t.Fatalf("gallery page: %d %s", response.Code, response.Body.String())
	}
	response = httptest.NewRecorder()
	app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodGet, base+"/"+page.Items[0].ID, nil))
	var gallery orderedGallery
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &gallery) != nil {
		t.Fatalf("gallery detail: %d %s", response.Code, response.Body.String())
	}
	return gallery
}

func assertGalleryTitles(t *testing.T, gallery orderedGallery, want []string) {
	t.Helper()
	got := make([]string, len(gallery.Items))
	for index, item := range gallery.Items {
		got[index] = item.Image.Title
		if item.Position != int64(index) {
			t.Fatalf("non-contiguous position: %d", item.Position)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("gallery order: got %v, want %v", got, want)
	}
}

func TestFolderGalleryScanUsesNaturalFilenameOrder(t *testing.T) {
	app := newTestApplication(t)
	libraryID := createTestLibrary(t, app, "Natural photos")
	root := t.TempDir()
	for _, name := range []string{"10.jpg", "2.jpg", "1.jpg", "0003.jpg", "1000000000000000000000000000000.jpg", "20.jpg"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("photograph-fixture:"+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	createTestSourceInLibrary(t, app, libraryID, "Photos", root)
	scanGalleryFixture(t, app, libraryID)
	gallery := readOnlyGallery(t, app, libraryID)
	assertGalleryTitles(t, gallery, []string{"1", "2", "0003", "10", "20", "1000000000000000000000000000000"})
	scanGalleryFixture(t, app, libraryID)
	again := readOnlyGallery(t, app, libraryID)
	if again.ID != gallery.ID {
		t.Fatal("rescan created another gallery")
	}
	assertGalleryTitles(t, again, []string{"1", "2", "0003", "10", "20", "1000000000000000000000000000000"})
}

func TestFolderGalleryRescanPreservesManualOrderChaptersAndCover(t *testing.T) {
	app := newTestApplication(t)
	libraryID := createTestLibrary(t, app, "Ordered photos")
	root := t.TempDir()
	for _, name := range []string{"1.jpg", "2.jpg", "10.jpg"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("photograph-fixture:"+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	createTestSourceInLibrary(t, app, libraryID, "Photos", root)
	scanGalleryFixture(t, app, libraryID)
	gallery := readOnlyGallery(t, app, libraryID)
	cover := gallery.Items[1].Image.ID
	body, err := json.Marshal(map[string]any{
		"coverImageId": cover,
		"chapters":     []map[string]any{{"index": 7, "title": "Favorites"}},
		"items": []map[string]any{
			{"imageId": gallery.Items[2].Image.ID, "position": 0, "chapterIndex": 7},
			{"imageId": gallery.Items[0].Image.ID, "position": 1},
			{"imageId": cover, "position": 2, "chapterIndex": 7},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodPatch,
		"/api/v1/libraries/"+libraryID+"/galleries/"+gallery.ID, bytes.NewReader(body)))
	if response.Code != http.StatusOK {
		t.Fatalf("save ordering: %d %s", response.Code, response.Body.String())
	}
	scanGalleryFixture(t, app, libraryID)
	assertGalleryTitles(t, readOnlyGallery(t, app, libraryID), []string{"10", "1", "2"})
	if err := os.Remove(filepath.Join(root, "1.jpg")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "3.jpg"), []byte("photograph-fixture:3.jpg"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		scanGalleryFixture(t, app, libraryID)
		refreshed := readOnlyGallery(t, app, libraryID)
		assertGalleryTitles(t, refreshed, []string{"10", "2", "3"})
		if refreshed.ID != gallery.ID || refreshed.CoverImageID != cover || len(refreshed.Chapters) != 1 ||
			refreshed.Chapters[0].Title != "Favorites" || refreshed.Items[0].ChapterIndex == nil ||
			*refreshed.Items[0].ChapterIndex != 7 || refreshed.Items[2].ChapterIndex != nil {
			t.Fatalf("rescan lost manual choices: %#v", refreshed)
		}
	}
	// A failed/offline source is not evidence that its gallery members vanished.
	offline := filepath.Join(t.TempDir(), "offline")
	if err := os.Rename(root, offline); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Rename(offline, root) }()
	failed := startTestScan(t, app, libraryID, http.StatusAccepted)
	waitForScanStatus(t, app, libraryID, failed.ID, "failed")
	retained := readOnlyGallery(t, app, libraryID)
	assertGalleryTitles(t, retained, []string{"10", "2", "3"})
	if retained.ID != gallery.ID || retained.CoverImageID != cover {
		t.Fatal("offline source lost gallery identity or cover")
	}
}

func TestZIPGalleryRefreshPreservesManualSequence(t *testing.T) {
	app := newTestApplication(t)
	libraryID := createTestLibrary(t, app, "Archive photos")
	root := t.TempDir()
	writeArchive := func(names []string) {
		t.Helper()
		file, err := os.Create(filepath.Join(root, "photos.zip"))
		if err != nil {
			t.Fatal(err)
		}
		writer := zip.NewWriter(file)
		for _, name := range names {
			member, err := writer.Create(name + ".jpg")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := member.Write([]byte("photo:" + name)); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	writeArchive([]string{"10", "2", "1"})
	createTestSourceInLibrary(t, app, libraryID, "Archive", root)
	scanGalleryFixture(t, app, libraryID)
	gallery := readOnlyGallery(t, app, libraryID)
	assertGalleryTitles(t, gallery, []string{"10", "2", "1"})
	cover := gallery.Items[1].Image.ID
	body, err := json.Marshal(map[string]any{"coverImageId": cover, "items": []map[string]any{
		{"imageId": gallery.Items[2].Image.ID, "position": 0},
		{"imageId": gallery.Items[0].Image.ID, "position": 1},
		{"imageId": cover, "position": 2},
	}})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodPatch,
		"/api/v1/libraries/"+libraryID+"/galleries/"+gallery.ID, bytes.NewReader(body)))
	if response.Code != http.StatusOK {
		t.Fatalf("save ZIP order: %d %s", response.Code, response.Body.String())
	}
	writeArchive([]string{"2", "3", "1", "10"})
	for range 2 {
		scanGalleryFixture(t, app, libraryID)
		refreshed := readOnlyGallery(t, app, libraryID)
		assertGalleryTitles(t, refreshed, []string{"1", "10", "2", "3"})
		if refreshed.ID != gallery.ID || refreshed.CoverImageID != cover {
			t.Fatal("ZIP refresh lost identity or cover")
		}
	}
}

func TestFolderGalleryScanHidesArtworkFoldersButKeepsPhotoAlbums(t *testing.T) {
	app := newTestApplication(t)
	libraryID := createTestLibrary(t, app, "Photos and artwork")
	root := t.TempDir()
	for _, name := range []string{"Studio/logo.jpg", "Studio/Poster.jpg", "Studio/thumbnail.JPG", "Photos/1.jpg", "Photos/2.jpg"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte("image-fixture:"+name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	createTestSourceInLibrary(t, app, libraryID, "Images", root)
	scanGalleryFixture(t, app, libraryID)
	gallery := readOnlyGallery(t, app, libraryID)
	assertGalleryTitles(t, gallery, []string{"1", "2"})
	scanGalleryFixture(t, app, libraryID)
	again := readOnlyGallery(t, app, libraryID)
	if again.ID != gallery.ID {
		t.Fatal("scan changed the album identity")
	}
}
