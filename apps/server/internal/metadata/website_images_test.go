package metadata

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// agentServer records the headers of each image request in order.
type agentServer struct {
	mu      sync.Mutex
	headers []http.Header
	server  *httptest.Server
}

func newAgentServer(t *testing.T, status int, contentType string) *agentServer {
	t.Helper()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	recorder := &agentServer{}
	recorder.server = httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		recorder.mu.Lock()
		recorder.headers = append(recorder.headers, request.Header.Clone())
		recorder.mu.Unlock()
		if status != http.StatusOK {
			response.WriteHeader(status)
			return
		}
		response.Header().Set("Content-Type", contentType)
		_, _ = response.Write(encoded.Bytes())
	}))
	t.Cleanup(recorder.server.Close)
	return recorder
}

func (recorder *agentServer) seen() []http.Header {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	return append([]http.Header(nil), recorder.headers...)
}

// approveAll approves every endpoint and image host the provider names.
func approveAll(provider *storage.MetadataProvider) {
	provider.HostApprovals = nil
	for _, candidate := range provider.ProviderHostCandidates() {
		candidate.ApprovedBy = "admin"
		provider.HostApprovals = append(provider.HostApprovals, candidate)
	}
}

func websiteImageFixture(t *testing.T, recorder *agentServer, pluginID string) (*Service, storage.MetadataProvider,
	providerEntityImageSet, providerEntityImage) {
	t.Helper()
	parsed, err := url.Parse(recorder.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	provider := storage.MetadataProvider{ID: "provider-1", LibraryID: "library-1", Key: "site", Name: "Site", Version: "1",
		Adapter: storage.MetadataProviderAdapterPlugin, PluginID: pluginID, Enabled: true, OutboundEnabled: true,
		Endpoint: "https://" + parsed.Host, ImageHosts: []string{parsed.Hostname()}}
	approveAll(&provider)
	service := New(nil, Config{HTTPClient: recorder.server.Client(), ImageRoot: t.TempDir(), RuntimeRoot: t.TempDir(),
		MaxImageBytes: 1 << 20})
	gallery := providerEntityImageSet{PerformerExternalID: "Riley_Reid", GalleryExternalID: "Riley_Reid:images", Title: "Riley"}
	picture := providerEntityImage{ExternalID: "image-1", URL: recorder.server.URL + "/pics/a.png", Width: 2, Height: 2,
		Rights: "provider terms apply"}
	return service, provider, gallery, picture
}

func TestWebsiteImageDownloadUsesFirefoxOnTheFirstRequest(t *testing.T) {
	recorder := newAgentServer(t, http.StatusOK, "image/png")
	service, provider, gallery, picture := websiteImageFixture(t, recorder, storage.MetadataBabepediaPluginID)
	file, _, _, err := service.downloadProviderImage(context.Background(), provider, "performer-1", gallery, picture)
	if err != nil || file.Size == 0 {
		t.Fatalf("the website image did not download: %#v, %v", file, err)
	}
	headers := recorder.seen()
	if len(headers) != 1 || headers[0].Get("User-Agent") != firefoxUserAgent ||
		headers[0].Get("Accept-Language") != "en-US,en;q=0.5" ||
		headers[0].Get("Accept") != "image/avif,image/webp,image/png,image/svg+xml,image/*;q=0.8,*/*;q=0.5" {
		t.Fatalf("request headers = %v", headers)
	}
}

func TestWebsiteImageDownloadRejectsNonImageContentType(t *testing.T) {
	recorder := newAgentServer(t, http.StatusOK, "text/html; charset=utf-8")
	service, provider, gallery, picture := websiteImageFixture(t, recorder, storage.MetadataBabepediaPluginID)
	file, _, created, err := service.downloadProviderImage(context.Background(), provider, "performer-1", gallery, picture)
	if !errors.Is(err, ErrInvalidResult) || created || file.Size != 0 {
		t.Fatalf("download accepted a non-image Content-Type: %#v, created %t, %v", file, created, err)
	}
}

func TestWebsiteImageRefusalDoesNotTriggerAnotherRequest(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		recorder := newAgentServer(t, status, "")
		service, provider, gallery, picture := websiteImageFixture(t, recorder, storage.MetadataBoobpediaPluginID)
		_, _, _, err := service.downloadProviderImage(context.Background(), provider, "performer-1", gallery, picture)
		if !errors.Is(err, ErrInvalidResult) || errors.Is(err, ErrProviderFailed) {
			t.Fatalf("status %d: a refused website image must not be retried later: %v", status, err)
		}
		if headers := recorder.seen(); len(headers) != 1 {
			t.Fatalf("status %d: request headers = %v", status, headers)
		}
	}
}

func TestStashBoxImageDownloadKeepsItsAgentAndFailure(t *testing.T) {
	recorder := newAgentServer(t, http.StatusForbidden, "")
	service, provider, gallery, picture := websiteImageFixture(t, recorder, storage.MetadataStashBoxPluginID)
	_, _, _, err := service.downloadProviderImage(context.Background(), provider, "performer-1", gallery, picture)
	if !errors.Is(err, ErrProviderFailed) {
		t.Fatalf("a stash-box 403 = %v", err)
	}
	headers := recorder.seen()
	if len(headers) != 1 || headers[0].Get("User-Agent") == firefoxUserAgent || headers[0].Get("Accept-Language") != "" {
		t.Fatalf("stash-box request headers = %v", headers)
	}
}

func TestWebsiteImageHostsGetTwoSlots(t *testing.T) {
	service := &Service{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first, err := service.acquireImageHost(ctx, "images.example", websiteImagePullHosts)
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.acquireImageHost(ctx, "images.example", websiteImagePullHosts)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := service.acquireImageHost(ctx, "images.example", websiteImagePullHosts); err == nil {
		t.Fatal("a website host gave out a third slot")
	}
	first()
	second()
}
