package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
)

// sceneOpenRecorder is the jobs service with a lookup-on-open that records
// its call and then blocks, as a slow database would.
type sceneOpenRecorder struct {
	*jobservice.Service
	calls   chan [2]string
	release chan struct{}
}

func (recorder *sceneOpenRecorder) QueueSceneOpenLookups(ctx context.Context, sceneID,
	account string) (jobservice.SceneOpenLookupResult, error) {
	recorder.calls <- [2]string{sceneID, account}
	select {
	case <-recorder.release:
	case <-ctx.Done():
	}
	return jobservice.SceneOpenLookupResult{}, nil
}

// Opening a scene's details queues its lookup-on-open for the person, and the
// response never waits for it.
func TestOpeningASceneQueuesLookupWithoutWaiting(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	recorder := &sceneOpenRecorder{Service: service, calls: make(chan [2]string, 4), release: make(chan struct{})}
	defer close(recorder.release)
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "scene-viewer", Roles: []string{"user"}}},
		Audit: database, Jobs: recorder, JobRecords: database, Scenes: database,
		Catalog: catalogread.New(database), ImageGalleries: database, GeneratedAssetRoot: t.TempDir(),
	})
	started := time.Now()
	performJSONRequest(t, handler.Routes(), http.MethodGet, "/api/v1/scenes/"+scene.ID, nil, http.StatusOK)
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the scene read waited %s for its lookup", elapsed)
	}
	select {
	case call := <-recorder.calls:
		if call[0] != scene.ID || call[1] == "" || call[1] == "anonymous" {
			t.Fatalf("lookup on open = %q", call)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("opening the scene queued no lookup")
	}
}
