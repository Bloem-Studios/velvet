package httpapi

// Bloem: playback hooks that feed the play log (internal/bloem/activity).
// Each hook is one line in playback.go. A hook never changes upstream's
// response: it runs after upstream's own work succeeded, recovers from a
// panic, gives the play log at most bloemActivityTimeout, and logs a failure
// with the session id only (no IP, name or user agent).

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Velvet-Project/velvet-server/internal/bloem/activity"
	"github.com/Velvet-Project/velvet-server/internal/playback"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	// BloemClientIPHeader carries the viewer's address as the web gateway
	// saw it (an address, or an IPv6 /64 prefix). Trusted only from a
	// configured gateway peer.
	BloemClientIPHeader = "Bloem-Client-IP"
	// BloemClientUAHeader carries the viewer's browser User-Agent. Trusted
	// only from a configured gateway peer.
	BloemClientUAHeader = "Bloem-Client-UA"

	bloemActivityTimeout = 2 * time.Second
	bloemUserAgentMax    = 512
	bloemClientIPMax     = 64
)

// BloemActivity is the play log the playback hooks write and the Bloem
// admin routes read. *activity.Store implements it.
type BloemActivity interface {
	RecordSessionStart(context.Context, activity.SessionStart) error
	RecordActivity(context.Context, activity.ActivityEvent) error
	EndSession(context.Context, string) error
	UpsertProfile(context.Context, activity.Profile) error
	ListLive(context.Context) ([]activity.LiveSession, error)
	ListHistory(context.Context, activity.HistoryFilter) (activity.HistoryPage, error)
	ListAccounts(context.Context) ([]activity.Account, error)
	Insights(context.Context, activity.InsightsQuery) (activity.Insights, error)
	PersonDetail(context.Context, string) (activity.PersonDetail, error)
}

var _ BloemActivity = (*activity.Store)(nil)

type bloemActivityHolder struct{ activity BloemActivity }

var bloemActivityStore atomic.Pointer[bloemActivityHolder]

// SetBloemActivity sets the play log, once at startup. nil turns every hook
// into a no-op.
func SetBloemActivity(a BloemActivity) {
	if a == nil {
		bloemActivityStore.Store(nil)
		return
	}
	bloemActivityStore.Store(&bloemActivityHolder{activity: a})
}

// CurrentBloemActivity is the play log SetBloemActivity set, or nil.
func CurrentBloemActivity() BloemActivity {
	if holder := bloemActivityStore.Load(); holder != nil {
		return holder.activity
	}
	return nil
}

// bloemSessionStarted records the delivery, account and (from a trusted
// gateway) client of a session the planner just created. The session row is
// read back for the values the plan does not carry (the executor device); if
// that read fails the plan's values are used. A plan without a session (no
// session store) records nothing.
func (handler *Handler) bloemSessionStarted(request *http.Request, principal Principal, plan playback.Plan,
	libraryID, sceneID string) {
	store := CurrentBloemActivity()
	if store == nil || plan.SessionID == "" {
		return
	}
	bloemHook(request, "session start", plan.SessionID, func(ctx context.Context) error {
		ownerDigest := PrincipalIdentityDigest(principal)
		start := activity.SessionStart{SessionID: plan.SessionID, AccountDigest: ownerDigest,
			LibraryID: libraryID, SceneID: bloemFirst(plan.SceneID, sceneID), Intent: string(plan.Intent),
			Executor: plan.Executor.Preferred, Width: int(plan.Rendition.Width), Height: int(plan.Rendition.Height),
			Bitrate: plan.Rendition.Bitrate}
		if session, err := handler.playbackSessions.GetPlaybackSession(ctx, plan.SessionID, ownerDigest, false); err == nil {
			start.LibraryID = bloemFirst(session.LibraryID, start.LibraryID)
			start.SceneID = bloemFirst(session.SceneID, start.SceneID)
			start.Intent = bloemFirst(session.Intent, start.Intent)
			start.Executor = bloemFirst(session.Executor, start.Executor)
			start.ExecutorDevice = session.ExecutorDevice
			if session.RenditionWidth > 0 && session.RenditionHeight > 0 {
				start.Width, start.Height = int(session.RenditionWidth), int(session.RenditionHeight)
			}
			if session.Bitrate > 0 {
				start.Bitrate = session.Bitrate
			}
		}
		start.ClientIP, start.UserAgent = handler.bloemTrustedClient(request)
		return store.RecordSessionStart(ctx, start)
	})
}

// bloemActivityRecorded forwards an activity report upstream accepted. A
// replayed event (upstream answers it with the stored activity) is forwarded
// too, with the original time, kind and position: the play log ignores an
// event no newer than the last one it applied for the session. session is
// read for this request, so its executor is the current one (upstream
// rewrites it after a GPU→software fallback).
func (handler *Handler) bloemActivityRecorded(request *http.Request, session storage.PlaybackSession,
	recorded storage.PlaybackActivity) {
	store := CurrentBloemActivity()
	if store == nil || session.ID == "" || recorded.OccurredAt == nil {
		return
	}
	bloemHook(request, "activity", session.ID, func(ctx context.Context) error {
		return store.RecordActivity(ctx, activity.ActivityEvent{SessionID: session.ID,
			AccountDigest: session.OwnerSubjectDigest, LibraryID: session.LibraryID, SceneID: session.SceneID,
			Kind: recorded.Kind, Executor: session.Executor, ExecutorDevice: session.ExecutorDevice,
			PositionMS: recorded.PositionMS, DurationMS: recorded.DurationMS,
			Rate: recorded.PlaybackRate, OccurredAt: *recorded.OccurredAt})
	})
}

// bloemSessionRevoked closes the viewing a revoked session fed, when that
// session is the viewing's newest (see activity.Store.EndSession): after the
// owner's revoke, a revoke by policy, and the admin Stop.
func (handler *Handler) bloemSessionRevoked(request *http.Request, sessionID string) {
	store := CurrentBloemActivity()
	if store == nil || sessionID == "" {
		return
	}
	bloemHook(request, "session end", sessionID, func(ctx context.Context) error {
		return store.EndSession(ctx, sessionID)
	})
}

// bloemHook runs write on a context that outlives a disconnecting client
// (upstream's write already happened) but not bloemActivityTimeout. A
// failure or panic is logged with the session id and swallowed.
func bloemHook(request *http.Request, hook, sessionID string, write func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(request.Context()), bloemActivityTimeout)
	defer cancel()
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Warn("bloem play log hook panicked", "hook", hook, "session_id", sessionID)
		}
	}()
	if err := write(ctx); err != nil {
		slog.Warn("bloem play log hook failed", "hook", hook, "session_id", sessionID, "error", err)
	}
}

// bloemTrustedClient returns the client IP and User-Agent the web gateway
// sent, or empty strings when the request did not come from a configured
// gateway peer. The IP must be an address or a prefix (stored in canonical
// form); anything else is dropped. The User-Agent is cleaned of invalid
// UTF-8 and control characters and capped at bloemUserAgentMax characters.
func (handler *Handler) bloemTrustedClient(request *http.Request) (clientIP, userAgent string) {
	peers := handler.devicePairing.gatewayPeers
	if peers == nil || !peers.Contains(request.RemoteAddr) {
		return "", ""
	}
	return bloemClientIP(request.Header.Get(BloemClientIPHeader)),
		bloemUserAgent(request.Header.Get(BloemClientUAHeader))
}

func bloemClientIP(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > bloemClientIPMax {
		return ""
	}
	if address, err := netip.ParseAddr(raw); err == nil && address.Zone() == "" {
		return address.String()
	}
	if prefix, err := netip.ParsePrefix(raw); err == nil {
		return prefix.String()
	}
	return ""
}

func bloemUserAgent(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(raw, ""))
	cleaned = strings.TrimSpace(cleaned)
	if utf8.RuneCountInString(cleaned) > bloemUserAgentMax {
		cleaned = strings.TrimSpace(string([]rune(cleaned)[:bloemUserAgentMax]))
	}
	return cleaned
}

// bloemFirst returns the first non-empty value.
func bloemFirst(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
