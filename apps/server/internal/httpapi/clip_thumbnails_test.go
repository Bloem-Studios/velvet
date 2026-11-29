package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A clip thumbnail is read like the scene's other images and
// made on demand. The first read queues it and answers asset_generating; once
// it is made every reader gets the same image, with an ETag, from one asset;
// a lost file is made again on the next read.
func TestClipThumbnailsAreMadeOnDemandForEveryReader(t *testing.T) {
	ctx := context.Background()
	database, library, scene := createHTTPCatalogFixture(t)
	root := t.TempDir()
	completed := make(chan storage.GeneratedAsset, 4)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(instantGeneratedAssetRunner{database: database, root: root, completed: completed})
	t.Cleanup(func() { _ = service.Close() })
	reader := func(subject string) http.Handler {
		return httpapi.NewTestHandler(t, httpapi.Dependencies{
			Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
				Subject: subject, Roles: []string{"user"}}},
			Jobs: service, JobRecords: database, Scenes: database, ImageGalleries: database,
			GeneratedAssetRoot: root, ClientPolicies: database,
		}).Routes()
	}
	first, second := reader("first-viewer"), reader("second-viewer")
	path := "/api/v1/scenes/" + scene.ID + "/clip-thumbnails/12345"
	get := func(routes http.Handler, path, etag string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		if etag != "" {
			request.Header.Set("If-None-Match", etag)
		}
		response := httptest.NewRecorder()
		routes.ServeHTTP(response, request)
		return response
	}
	waitForCompletion := func() {
		t.Helper()
		select {
		case <-completed:
		case <-time.After(10 * time.Second):
			t.Fatal("the clip thumbnail was not made")
		}
	}

	generating := get(first, path, "")
	if generating.Code != http.StatusNotFound || !strings.Contains(generating.Body.String(), "asset_generating") ||
		generating.Header().Get("Retry-After") != "2" || generating.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("first read = %d %#v %s", generating.Code, generating.Header(), generating.Body.String())
	}
	waitForCompletion()
	ready := get(first, path, "")
	etag := ready.Header().Get("ETag")
	if ready.Code != http.StatusOK || ready.Body.String() != "recreated-thumbnail" ||
		ready.Header().Get("Content-Type") != "image/jpeg" || etag != `"`+strings.Repeat("a", 64)+`"` ||
		ready.Header().Get("Cache-Control") != "private, max-age=300" {
		t.Fatalf("ready read = %d %#v %q", ready.Code, ready.Header(), ready.Body.String())
	}
	if cached := get(second, path, etag); cached.Code != http.StatusNotModified {
		t.Fatalf("another reader's revalidation = %d", cached.Code)
	}
	if other := get(second, path, ""); other.Code != http.StatusOK || other.Header().Get("ETag") != etag {
		t.Fatalf("another reader = %d %#v", other.Code, other.Header())
	}
	assets, err := database.ListGeneratedAssets(ctx, library.ID, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	var clipThumbnails []storage.GeneratedAsset
	for _, asset := range assets {
		if asset.Type == "thumbnail" && strings.Contains(string(asset.Parameters), storage.ClipThumbnailRecipeVersion) {
			clipThumbnails = append(clipThumbnails, asset)
		}
	}
	if len(clipThumbnails) != 1 || strings.Contains(string(clipThumbnails[0].Parameters), "viewer") {
		t.Fatalf("clip thumbnail assets = %#v; want one, naming no reader", clipThumbnails)
	}

	// The file is lost: the next read makes it again.
	content, err := database.ResolveGeneratedAssetContent(ctx, library.ID, clipThumbnails[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(content.StorageKey))); err != nil {
		t.Fatal(err)
	}
	if lost := get(second, path, ""); lost.Code != http.StatusNotFound || !strings.Contains(lost.Body.String(), "asset_generating") {
		t.Fatalf("read of a lost clip thumbnail = %d %s", lost.Code, lost.Body.String())
	}
	waitForCompletion()
	if again := get(first, path, ""); again.Code != http.StatusOK {
		t.Fatalf("read after the repair = %d %s", again.Code, again.Body.String())
	}

	for _, test := range []struct {
		path string
		code int
		want string
	}{
		{"/api/v1/scenes/" + scene.ID + "/clip-thumbnails/012345", http.StatusBadRequest, "invalid_request"},
		{"/api/v1/scenes/" + scene.ID + "/clip-thumbnails/-1", http.StatusBadRequest, "invalid_request"},
		{"/api/v1/scenes/" + scene.ID + "/clip-thumbnails/1.5", http.StatusBadRequest, "invalid_request"},
		{"/api/v1/scenes/" + scene.ID + "/clip-thumbnails/60000", http.StatusBadRequest, "invalid_request"},
		{"/api/v1/scenes/00000000-0000-4000-8000-000000000000/clip-thumbnails/0", http.StatusNotFound, "asset_not_found"},
	} {
		if response := get(first, test.path, ""); response.Code != test.code || !strings.Contains(response.Body.String(), test.want) {
			t.Fatalf("%s = %d %s; want %d %s", test.path, response.Code, response.Body.String(), test.code, test.want)
		}
	}
}

// The clip thumbnail answers exactly as the scene's other images do to a
// caller who cannot read them: no credential, or images denied by policy.
func TestClipThumbnailsAreDeniedLikeTheScenesOtherImages(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	path := "/api/v1/scenes/" + scene.ID + "/clip-thumbnails/1000"
	anonymous := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identityResolverStub{err: httpapi.ErrUnauthenticated},
		Jobs: service, Scenes: database, ImageGalleries: database, GeneratedAssetRoot: t.TempDir()}).Routes()
	response := httptest.NewRecorder()
	anonymous.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous read = %d %s", response.Code, response.Body.String())
	}

	imagesAllowed := false
	if _, err := database.UpsertClientPolicyScope(context.Background(), "production", "device_class", "unknown",
		storage.ClientPolicyPatch{ImagesAllowed: &imagesAllowed}, 0); err != nil {
		t.Fatal(err)
	}
	reader := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "viewer", Roles: []string{"user"}}},
		Jobs: service, Scenes: database, ImageGalleries: database, GeneratedAssetRoot: t.TempDir(),
		ClientPolicies: database}).Routes()
	denied := performJSONRequest(t, reader, http.MethodGet, path, nil, http.StatusForbidden)
	if denied["error"].(map[string]any)["code"] != "images_disabled_by_policy" {
		t.Fatalf("read under an images-off policy = %#v", denied)
	}
	assets, err := database.ListGeneratedAssets(context.Background(), scene.LibraryID, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, asset := range assets {
		if strings.Contains(string(asset.Parameters), storage.ClipThumbnailRecipeVersion) {
			t.Fatalf("a denied read queued a clip thumbnail: %#v", asset)
		}
	}
}

// New clip thumbnails are bounded per account, so a
// person's device credentials share one window; past it the answer is 429
// clip_thumbnail_quota_exceeded with the seconds until a place frees, and
// another person is unaffected. Reading one that exists takes no place.
func TestClipThumbnailsAreBoundedPerAccountAcrossCredentials(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	service.SetGeneratedAssetRunner(instantGeneratedAssetRunner{database: database, root: root})
	t.Cleanup(func() { _ = service.Close() })
	reader := func(subject, credential string) http.Handler {
		return httpapi.NewTestHandler(t, httpapi.Dependencies{
			Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalUserDevice,
				Issuer: "https://issuer.example", Subject: subject, CredentialID: credential, Roles: []string{"user"}}},
			Jobs: service, JobRecords: database, Scenes: database, ImageGalleries: database,
			GeneratedAssetRoot: root, ClientPolicies: database,
		}).Routes()
	}
	phone, television := reader("viewer", "phone"), reader("viewer", "television")
	get := func(routes http.Handler, startMS int) *httptest.ResponseRecorder {
		t.Helper()
		response := httptest.NewRecorder()
		routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet,
			"/api/v1/scenes/"+scene.ID+"/clip-thumbnails/"+strconv.Itoa(startMS), nil))
		return response
	}
	for index := range jobservice.ClipThumbnailAccountLimit {
		routes := phone
		if index%2 == 1 {
			routes = television
		}
		if response := get(routes, 100+index); response.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d refused inside the bound: %s", index, response.Body.String())
		}
	}
	refused := get(television, 50_000)
	retryAfter, err := strconv.Atoi(refused.Header().Get("Retry-After"))
	if refused.Code != http.StatusTooManyRequests ||
		!strings.Contains(refused.Body.String(), "clip_thumbnail_quota_exceeded") || err != nil ||
		retryAfter < 1 || retryAfter > int(jobservice.ClipThumbnailWindow.Seconds()) {
		t.Fatalf("request past the account bound = %d %#v %s", refused.Code, refused.Header(), refused.Body.String())
	}
	if existing := get(phone, 100); existing.Code == http.StatusTooManyRequests {
		t.Fatalf("an existing thumbnail was refused: %s", existing.Body.String())
	}
	if other := get(reader("someone-else", "phone"), 50_000); other.Code == http.StatusTooManyRequests {
		t.Fatalf("another person was refused: %s", other.Body.String())
	}
}
