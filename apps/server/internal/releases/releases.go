// Package releases coordinates optional public release discovery without owning personal rows.
package releases

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

const Contract = "release-following.v1"
const SourceContract = "performer-releases.v1"

var PageID = regexp.MustCompile(`^[A-Za-z0-9]{1,64}$`)
var ID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)
var ErrUnavailable = errors.New("release source unavailable")

type Follow struct {
	ID            string     `json:"id"`
	LibraryID     string     `json:"libraryId"`
	PerformerID   string     `json:"performerId"`
	Name          string     `json:"name"`
	SourceActorID string     `json:"sourceActorId"`
	CreatedAt     time.Time  `json:"createdAt"`
	LastCheckedAt *time.Time `json:"lastCheckedAt,omitempty"`
	NextCheckAt   time.Time  `json:"nextCheckAt"`
	Status        string     `json:"status"`
}
type Entry struct {
	ExternalID string `json:"externalId"`
	Code       string `json:"code"`
	Title      string `json:"title"`
	Date       string `json:"date"`
}
type Item struct {
	Entry
	FollowIDs    []string  `json:"followIds"`
	State        string    `json:"state"`
	DiscoveredAt time.Time `json:"discoveredAt"`
	SceneID      string    `json:"sceneId,omitempty"`
}
type Snapshot struct {
	Choices map[string]string `json:"choices,omitempty"`
	Follows []Follow          `json:"follows"`
	Items   []Item            `json:"items"`
	// ClearGenerations is the account's clear-generation map when the
	// user-data plugin's answer carried one (release-following.v2). Core
	// reports it in a response header, never in the body.
	ClearGenerations map[string]int64 `json:"-"`
}
type Failure struct {
	Code              string `json:"code"`
	RetryAfterSeconds int64  `json:"retryAfterSeconds,omitempty"`
}
type Result struct {
	Outcome string   `json:"outcome"`
	Items   []Entry  `json:"items"`
	Failure *Failure `json:"failure,omitempty"`
}
type Job struct {
	ActorID       string `json:"actorId"`
	FollowID      string `json:"followId"`
	SourceActorID string `json:"sourceActorId"`
	Lease         string `json:"lease"`
}
type Command struct {
	Operation  string    `json:"operation"`
	At         time.Time `json:"at"`
	Follow     *Follow   `json:"follow,omitempty"`
	FollowID   string    `json:"followId,omitempty"`
	ExternalID string    `json:"externalId,omitempty"`
	State      string    `json:"state,omitempty"`
	Job        *Job      `json:"job,omitempty"`
	Result     *Result   `json:"result,omitempty"`
	// ClearGeneration is the release_following clear generation a follow,
	// unfollow or state command was made against (release-following.v2).
	ClearGeneration *int64 `json:"clearGeneration,omitempty"`
}

func ValidCommand(c Command) bool {
	switch c.Operation {
	case "get", "erase":
		return true
	case "follow":
		return !c.At.IsZero() && c.Follow != nil && ID.MatchString(c.Follow.ID) && c.Follow.ID == c.Follow.PerformerID && ID.MatchString(c.Follow.LibraryID) && len(c.Follow.Name) > 0 && len(c.Follow.Name) <= 200 && PageID.MatchString(c.Follow.SourceActorID)
	case "unfollow":
		return ID.MatchString(c.FollowID)
	case "state":
		return PageID.MatchString(c.ExternalID) && (c.State == "new" || c.State == "wanted" || c.State == "ignored")
	}
	return false
}
func ValidResult(r Result) bool {
	if len(r.Items) > 50 {
		return false
	}
	if r.Outcome == "failed" {
		return r.Failure != nil && validFailure(r.Failure.Code) && r.Failure.RetryAfterSeconds >= 0 && r.Failure.RetryAfterSeconds <= 365*86400 && len(r.Items) == 0
	}
	if r.Outcome != "ok" || r.Failure != nil {
		return false
	}
	seen := map[string]bool{}
	for _, e := range r.Items {
		if !PageID.MatchString(e.ExternalID) || seen[e.ExternalID] || len(e.Code) == 0 || len(e.Code) > 64 || len(e.Title) == 0 || len(e.Title) > 400 {
			return false
		}
		if _, err := time.Parse("2006-01-02", e.Date); err != nil {
			return false
		}
		seen[e.ExternalID] = true
	}
	return true
}
func validFailure(code string) bool {
	switch code {
	case "authentication_failed", "permission_denied", "rate_limited", "timeout", "request_invalid", "upstream_unavailable", "provider_failed", "invalid_result", "unsupported_definition", "provider_budget_exhausted", "result_too_large", "plugin_unavailable":
		return true
	}
	return false
}

// Backend is the outbound performer-release source (the JavDB package,
// reached through the extension host). Fetch bounds each call to 30 seconds.
type Backend interface {
	PerformerReleaseSourceReady(context.Context) bool
	FetchPerformerReleases(context.Context, string) (Result, error)
}

// Following is the user-data provider's release-following resource and
// release-schedule task (the userdata catalog). It owns their contract
// gating, timeout and audit.
type Following interface {
	InvokeReleaseFollowing(context.Context, string, string, Command) (Snapshot, error)
	TakeDueReleaseCheck(context.Context, time.Time) (*Job, error)
	CompleteReleaseCheck(context.Context, time.Time, *Job, Result) error
}
type cooldown struct {
	Until time.Time `json:"until"`
	Code  string    `json:"code"`
}
type cached struct {
	at     time.Time
	result Result
}
type Service struct {
	backend   Backend
	following Following
	path      string
	mu        sync.Mutex
	hold      cooldown
	cache     map[string]cached
	slot      chan struct{}
	cancel    context.CancelFunc
	done      chan struct{}
}

func New(backend Backend, following Following, path string) *Service {
	s := &Service{backend: backend, following: following, path: path, cache: map[string]cached{}, slot: make(chan struct{}, 1)}
	if path != "" {
		if b, err := os.ReadFile(path); err == nil {
			if json.Unmarshal(b, &s.hold) != nil {
				s.hold = cooldown{Until: time.Now().Add(6 * time.Hour), Code: "upstream_unavailable"}
			}
		}
	}
	return s
}
func (s *Service) Invoke(ctx context.Context, subject, role string, c Command) (Snapshot, error) {
	return s.following.InvokeReleaseFollowing(ctx, subject, role, c)
}
func failed(code string, delay int64) Result {
	return Result{Outcome: "failed", Items: []Entry{}, Failure: &Failure{code, delay}}
}
func (s *Service) saveHold(h cooldown) error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	b, _ := json.Marshal(h)
	f, err := os.OpenFile(s.path+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(s.path+".tmp", s.path)
}
func (s *Service) Fetch(ctx context.Context, actorID string) (Result, error) {
	if !PageID.MatchString(actorID) || !s.backend.PerformerReleaseSourceReady(ctx) {
		return Result{}, ErrUnavailable
	}
	s.mu.Lock()
	now := time.Now().UTC()
	if c, ok := s.cache[actorID]; ok && now.Sub(c.at) < 6*time.Hour {
		s.mu.Unlock()
		return c.result, nil
	}
	if s.hold.Until.After(now) {
		r := failed(s.hold.Code, int64(s.hold.Until.Sub(now).Seconds())+1)
		s.mu.Unlock()
		return r, nil
	}
	s.mu.Unlock()
	select {
	case s.slot <- struct{}{}:
		defer func() { <-s.slot }()
	case <-ctx.Done():
		return Result{}, ctx.Err()
	default:
		return failed("rate_limited", 60), nil
	}
	// Recheck after obtaining the sole source slot and persist the request reservation.
	s.mu.Lock()
	if s.hold.Until.After(time.Now()) {
		r := failed(s.hold.Code, int64(time.Until(s.hold.Until).Seconds())+1)
		s.mu.Unlock()
		return r, nil
	}
	s.hold = cooldown{now.Add(time.Minute), "rate_limited"}
	hold := s.hold
	s.mu.Unlock()
	if err := s.saveHold(hold); err != nil {
		return Result{}, ErrUnavailable
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r, err := s.backend.FetchPerformerReleases(callCtx, actorID)
	if err != nil {
		r = failed("plugin_unavailable", 3600)
	}
	if !ValidResult(r) {
		r = failed("invalid_result", 21600)
	}
	s.mu.Lock()
	if r.Outcome == "ok" {
		if len(s.cache) >= 256 {
			s.cache = map[string]cached{}
		}
		s.cache[actorID] = cached{now, r}
	} else {
		delay := r.Failure.RetryAfterSeconds
		if delay < 900 {
			delay = 900
		}
		s.hold = cooldown{now.Add(time.Duration(delay) * time.Second), r.Failure.Code}
	}
	hold = s.hold
	s.mu.Unlock()
	if err := s.saveHold(hold); err != nil {
		return Result{}, ErrUnavailable
	}
	return r, nil
}

// Poll processes at most one private lease. The plugin stores the next due time and choices.
func (s *Service) Poll(ctx context.Context) error {
	if !s.backend.PerformerReleaseSourceReady(ctx) {
		return nil
	}
	j, err := s.following.TakeDueReleaseCheck(ctx, time.Now().UTC())
	if err != nil || j == nil {
		return err
	}
	r, err := s.Fetch(ctx, j.SourceActorID)
	if err != nil {
		r = failed("upstream_unavailable", 3600)
	}
	return s.following.CompleteReleaseCheck(ctx, time.Now().UTC(), j, r)
}
func (s *Service) Start(ctx context.Context) {
	lifetime, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-lifetime.Done():
				return
			case <-ticker.C:
				// One poll: due (5 s user-data budget), fetch (30 s), complete (5 s).
				call, cancel := context.WithTimeout(lifetime, 40*time.Second)
				_ = s.Poll(call)
				cancel()
			}
		}
	}()
}
func (s *Service) Close() error {
	if s.cancel != nil {
		s.cancel()
		<-s.done
	}
	return nil
}
