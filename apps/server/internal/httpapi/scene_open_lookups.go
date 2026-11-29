package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
)

// sceneOpenLookupTimeout bounds the background work one scene open starts.
const sceneOpenLookupTimeout = 15 * time.Second

// SceneOpenLookupQueue queues a scene's overdue scene-scoped provider
// lookups when a person opens or plays it. The jobs service implements it.
type SceneOpenLookupQueue interface {
	QueueSceneOpenLookups(context.Context, string, string) (jobservice.SceneOpenLookupResult, error)
}

// sceneOpenAccount reports whether a scene read or play is a person's open,
// and the account it counts against. A person (an OIDC user, or a player
// acting as its owner) opens scenes as themselves. A service credential's
// read is an open only when it is the gateway naming the player's owner
// under the acting-account contract; the gateway's list hydration, images
// and similar-item reads name nobody and are not opens.
func sceneOpenAccount(request *http.Request) (string, bool) {
	principal, ok := request.Context().Value(principalContextKey{}).(Principal)
	if !ok {
		return "", false
	}
	if principal.Kind == PrincipalDeviceToken {
		return trustedActingAccount(request, principal)
	}
	return PrincipalIdentityDigest(principal), true
}

// queueSceneOpenLookups starts, without waiting for it, the lookup-on-open of
// sceneID when the request is a person's open (see sceneOpenAccount). The
// request never waits on it and never fails because of it.
func (handler *Handler) queueSceneOpenLookups(request *http.Request, sceneID string) {
	queue, ok := handler.jobs.(SceneOpenLookupQueue)
	if !ok || queue == nil || sceneID == "" {
		return
	}
	account, open := sceneOpenAccount(request)
	if !open {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(request.Context()), sceneOpenLookupTimeout)
	go func() {
		defer cancel()
		if _, err := queue.QueueSceneOpenLookups(ctx, sceneID, account); err != nil {
			slog.Warn("queue metadata lookup on scene open", "error", err)
		}
	}()
}
