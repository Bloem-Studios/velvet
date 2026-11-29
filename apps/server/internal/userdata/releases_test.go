package userdata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/releases"
)

// These tests drive release following through the catalog with an in-memory
// transport, against the fixtures the WASM characterization recorded before
// release following moved here (extensions/release_characterization_test.go).

type releaseRequest struct {
	Surface string           `json:"surface"`
	Role    string           `json:"role"`
	Command releases.Command `json:"command"`
}

func releaseRequests(t *testing.T) map[string]releaseRequest {
	t.Helper()
	var requests map[string]releaseRequest
	readFixture(t, "release-requests.json", &requests)
	return requests
}

// releaseProvider declares release-following v1 (the schedule task's) and v2
// (account commands'), and the release-schedule task.
func releaseProvider() Provider {
	return Provider{Resources: map[string][]string{Resource: {ContractV1}, ReleaseResource: {releases.Contract, ReleaseContractV2}},
		Tasks: []string{"migrate", ReleaseScheduleTask}}
}

// releaseAnswer is an answer every call of its kind decodes: a v2 account
// answer with the account's generations, or a v1 task answer with no job.
func releaseAnswer(call Call) json.RawMessage {
	if call.Kind == "task" {
		return json.RawMessage(`{"contract":"release-following.v1","job":null}`)
	}
	answer, _ := json.Marshal(map[string]any{"contract": ReleaseContractV2, "clearGenerations": zeroGenerations()})
	return answer
}

func callRelease(catalog *Catalog, request releaseRequest) (any, error) {
	ctx := context.Background()
	if request.Surface == ReleaseResource {
		return catalog.InvokeReleaseFollowing(ctx, subject, request.Role, request.Command)
	}
	if request.Command.Operation == "due" {
		return catalog.TakeDueReleaseCheck(ctx, request.Command.At)
	}
	var result releases.Result
	if request.Command.Result != nil {
		result = *request.Command.Result
	}
	return "completed", catalog.CompleteReleaseCheck(ctx, request.Command.At, request.Command.Job, result)
}

func releaseErrorClass(err error) string {
	var cleared *ErrCleared
	switch {
	case errors.As(err, &cleared):
		return "cleared " + cleared.Category + " " + cleared.ClearGenerations.Header()
	case errors.Is(err, ErrUpgradeRequired):
		return "upgrade_required"
	case errors.Is(err, ErrInvalid):
		return "invalid"
	case errors.Is(err, ErrUnavailable):
		return "unavailable"
	}
	return "error: " + err.Error()
}

var releaseWireEnvelope = regexp.MustCompile(`^\{"version":"v1","requestId":"user-data-REQUEST","kind":"([a-z]+)","name":"([a-z-]+)","method":"([A-Z]+)","actor":\{"id":"PSEUDONYM","role":"([a-z]+)"\},"payload":(.*),"host":\{"database":\{"driver":"","features":null\},"brokers":null\}\}$`)

func TestReleaseWirePayloadsMatchTheWASMCharacterization(t *testing.T) {
	requests := releaseRequests(t)
	var wires map[string]string
	readFixture(t, "release-wire.json", &wires)
	catalog, host, _ := newMemoryCatalog(releaseProvider())
	checked := 0
	for name, wire := range wires {
		request := requests[name]
		if request.Surface == "performer-releases" {
			continue
		}
		host.reply = func(_ context.Context, call Call) (Reply, error) {
			return Reply{OK: true, Payload: releaseAnswer(call)}, nil
		}
		if _, err := callRelease(catalog, request); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		calls := host.sent()
		host.calls = nil
		match := releaseWireEnvelope.FindStringSubmatch(wire)
		if len(calls) != 1 || match == nil {
			t.Fatalf("%s: %d calls, wire %s", name, len(calls), wire)
		}
		call := calls[0]
		wantSubject := subject
		if call.Kind == "task" {
			wantSubject = "system:extension:" + PluginID
		}
		if call.Kind != match[1] || call.Name != match[2] || call.Method != match[3] || call.Role != match[4] ||
			string(call.Payload) != match[5] || call.Subject != wantSubject || !wireRequestID.MatchString(call.RequestID) {
			t.Errorf("%s:\n got %s %s %s %s %s %q\nwant %s %s %s %s %s", name, call.Kind, call.Name, call.Method, call.Role,
				call.Payload, call.Subject, match[1], match[2], match[3], match[4], match[5])
		}
		checked++
	}
	if checked != 10 {
		t.Fatalf("checked %d release requests", checked)
	}
}

func TestReleaseResponsesDecodeAsCharacterized(t *testing.T) {
	requests := releaseRequests(t)
	var cases []struct {
		Name    string          `json:"name"`
		Request string          `json:"request"`
		OK      bool            `json:"ok"`
		Payload json.RawMessage `json:"payload"`
	}
	readFixture(t, "release-responses.json", &cases)
	var answers map[string]struct {
		Answer json.RawMessage `json:"answer"`
		Audit  string          `json:"audit"`
	}
	readFixture(t, "release-answers.json", &answers)
	checked := 0
	for _, item := range cases {
		request := requests[item.Request]
		if request.Surface == "performer-releases" {
			continue
		}
		catalog, host, audit := newMemoryCatalog(releaseProvider())
		host.reply = func(context.Context, Call) (Reply, error) {
			return Reply{OK: item.OK, Error: "rejected", Payload: item.Payload}, nil
		}
		value, err := callRelease(catalog, request)
		got, _ := json.Marshal(value)
		if err != nil {
			got, _ = json.Marshal(releaseErrorClass(err))
		}
		want := answers[item.Name]
		if !bytes.Equal(canonical(t, got), canonical(t, want.Answer)) {
			t.Errorf("%s:\n got %s\nwant %s", item.Name, got, want.Answer)
		}
		audit.mu.Lock()
		events := audit.events
		audit.mu.Unlock()
		if len(events) != 1 || events[0].ExtensionID+" "+events[0].Host+"."+events[0].Method+" "+events[0].Outcome != want.Audit {
			t.Errorf("%s: audit %#v, want %s", item.Name, events, want.Audit)
		}
		checked++
	}
	if checked < 30 {
		t.Fatalf("checked %d release answers", checked)
	}
}

// Release following has no contract default and is gated independently of
// Home Rails; the schedule also needs its task. Every refusal is audited as
// denied without reaching the transport.
func TestReleaseGatingIsPerResource(t *testing.T) {
	at := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name     string
		provider Provider
		get, due string
	}{
		{"undeclared everything", Provider{}, "upgrade_required", "upgrade_required"},
		{"only home-rails", homeRailsProvider(contracts...), "upgrade_required", "upgrade_required"},
		{"release without home-rails", Provider{Resources: map[string][]string{ReleaseResource: {releases.Contract, ReleaseContractV2}}, Tasks: []string{ReleaseScheduleTask}}, "completed", "completed"},
		{"release without the task", Provider{Resources: map[string][]string{ReleaseResource: {releases.Contract, ReleaseContractV2}}}, "completed", "upgrade_required"},
		{"release v1 only: account commands need v2", Provider{Resources: map[string][]string{ReleaseResource: {releases.Contract}}, Tasks: []string{ReleaseScheduleTask}}, "upgrade_required", "completed"},
		{"release v2 only: the schedule keeps v1", Provider{Resources: map[string][]string{ReleaseResource: {ReleaseContractV2}}, Tasks: []string{ReleaseScheduleTask}}, "completed", "upgrade_required"},
		{"a future release contract only", Provider{Resources: map[string][]string{ReleaseResource: {"release-following.v3"}}, Tasks: []string{ReleaseScheduleTask}}, "upgrade_required", "upgrade_required"},
	} {
		catalog, host, audit := newMemoryCatalog(test.provider)
		host.reply = func(_ context.Context, call Call) (Reply, error) {
			return Reply{OK: true, Payload: releaseAnswer(call)}, nil
		}
		class := func(err error) string {
			if err == nil {
				return "completed"
			}
			return releaseErrorClass(err)
		}
		_, err := catalog.InvokeReleaseFollowing(context.Background(), subject, "user", releases.Command{Operation: "get", At: at})
		if class(err) != test.get {
			t.Fatalf("%s: get %v", test.name, err)
		}
		_, err = catalog.TakeDueReleaseCheck(context.Background(), at)
		if class(err) != test.due {
			t.Fatalf("%s: due %v", test.name, err)
		}
		reached := 0
		if test.get == "completed" {
			reached++
		}
		if test.due == "completed" {
			reached++
		}
		if len(host.sent()) != reached {
			t.Fatalf("%s: %d transport calls, want %d", test.name, len(host.sent()), reached)
		}
		want := []string{map[bool]string{true: "completed", false: "denied"}[test.get == "completed"],
			map[bool]string{true: "completed", false: "denied"}[test.due == "completed"]}
		if got := audit.outcomes(); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("%s: audit %v, want %v", test.name, got, want)
		}
	}
}

// Every release failure is audited exactly once, including failures before
// the transport: no provider, Core's own refusal, and a transport error.
func TestReleaseFailuresAreAuditedBeforeAndAfterTheTransport(t *testing.T) {
	at := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	job := &releases.Job{ActorID: strings.Repeat("a", 64), FollowID: "performer-1", SourceActorID: "ActorA", Lease: "lease-1"}
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	for _, test := range []struct {
		name        string
		providerErr error
		reply       func(context.Context, Call) (Reply, error)
		call        func(*Catalog) error
		class       string
		audit       string
	}{
		{"no provider, follow-state", ErrUnavailable, nil, func(c *Catalog) error {
			_, err := c.InvokeReleaseFollowing(context.Background(), subject, "user", releases.Command{Operation: "get", At: at})
			return err
		}, "unavailable", "release-following.get denied"},
		{"no provider, schedule", ErrUnavailable, nil, func(c *Catalog) error {
			_, err := c.TakeDueReleaseCheck(context.Background(), at)
			return err
		}, "unavailable", "release-schedule.due denied"},
		{"invalid command", nil, nil, func(c *Catalog) error {
			_, err := c.InvokeReleaseFollowing(context.Background(), subject, "user", releases.Command{Operation: "drop"})
			return err
		}, "invalid", "release-following.invalid rejected"},
		{"a checked write without its generation", nil, nil, func(c *Catalog) error {
			_, err := c.InvokeReleaseFollowing(context.Background(), subject, "user", releases.Command{Operation: "unfollow", FollowID: "performer-1"})
			return err
		}, "invalid", "release-following.unfollow rejected"},
		{"a generation out of range", nil, nil, func(c *Catalog) error {
			_, err := c.InvokeReleaseFollowing(context.Background(), subject, "user", releases.Command{Operation: "state",
				ExternalID: "Video1", State: "wanted", ClearGeneration: generation(-1)})
			return err
		}, "invalid", "release-following.state rejected"},
		{"a read with a generation", nil, nil, func(c *Catalog) error {
			_, err := c.InvokeReleaseFollowing(context.Background(), subject, "user", releases.Command{Operation: "get", ClearGeneration: generation(0)})
			return err
		}, "invalid", "release-following.get rejected"},
		{"an erase with a generation", nil, nil, func(c *Catalog) error {
			_, err := c.InvokeReleaseFollowing(context.Background(), subject, "user", releases.Command{Operation: "erase", ClearGeneration: generation(0)})
			return err
		}, "invalid", "release-following.erase rejected"},
		{"invalid completion", nil, nil, func(c *Catalog) error {
			return c.CompleteReleaseCheck(context.Background(), at, nil, releases.Result{Outcome: "ok"})
		}, "invalid", "release-schedule.complete rejected"},
		{"transport error", nil, func(context.Context, Call) (Reply, error) { return Reply{}, errors.New("trap") }, func(c *Catalog) error {
			return c.CompleteReleaseCheck(context.Background(), at, job, releases.Result{Outcome: "ok"})
		}, "unavailable", "release-schedule.complete failed"},
		{"deadline", nil, func(ctx context.Context, _ Call) (Reply, error) { return Reply{}, context.DeadlineExceeded }, func(c *Catalog) error {
			_, err := c.InvokeReleaseFollowing(expired, subject, "admin", releases.Command{Operation: "erase", At: at})
			return err
		}, "unavailable", "release-following.erase deadline_exceeded"},
	} {
		catalog, host, audit := newMemoryCatalog(releaseProvider())
		host.providerErr, host.reply = test.providerErr, test.reply
		if got := releaseErrorClass(test.call(catalog)); got != test.class {
			t.Fatalf("%s: %s", test.name, got)
		}
		audit.mu.Lock()
		events := audit.events
		audit.mu.Unlock()
		if len(events) != 1 || events[0].ExtensionID != PluginID || events[0].Host+"."+events[0].Method+" "+events[0].Outcome != test.audit ||
			!strings.HasPrefix(events[0].RequestID, "user-data-") {
			t.Fatalf("%s: audit %#v", test.name, events)
		}
	}
}

// releaseDeadline is how long the transport had for one release call.
func releaseDeadline(t *testing.T, catalog *Catalog, host *memoryHost, call func() error) time.Duration {
	t.Helper()
	var remaining time.Duration
	host.reply = func(ctx context.Context, call Call) (Reply, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("release call without a deadline")
		}
		remaining = time.Until(deadline)
		return Reply{OK: true, Payload: releaseAnswer(call)}, nil
	}
	if err := call(); err != nil {
		t.Fatal(err)
	}
	return remaining
}

// Follow state and the schedule are interactive user-data calls: they share
// the catalog's 5-second budget (and its override), not the 30 seconds that
// only the outbound source fetch keeps.
func TestReleaseFollowingUsesTheUserDataBudget(t *testing.T) {
	at := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	job := &releases.Job{ActorID: strings.Repeat("a", 64), FollowID: "performer-1", SourceActorID: "ActorA", Lease: "lease-1"}
	near := func(got, want time.Duration) bool { return got <= want && got > want-time.Second }
	provider := releaseProvider()
	provider.Timeout = time.Minute
	catalog, host, _ := newMemoryCatalog(provider)
	for name, call := range map[string]func() error{
		"follow state": func() error {
			_, err := catalog.InvokeReleaseFollowing(context.Background(), subject, "user", releases.Command{Operation: "get", At: at})
			if errors.Is(err, ErrUnavailable) {
				return nil // the job answer is not a snapshot; only the deadline matters here
			}
			return err
		},
		"due": func() error {
			_, err := catalog.TakeDueReleaseCheck(context.Background(), at)
			return err
		},
		"complete": func() error {
			return catalog.CompleteReleaseCheck(context.Background(), at, job, releases.Result{Outcome: "ok"})
		},
	} {
		if got := releaseDeadline(t, catalog, host, call); !near(got, DefaultTimeout) {
			t.Errorf("%s: deadline %s, want %s", name, got, DefaultTimeout)
		}
	}
	catalog.SetTimeout(2 * time.Second)
	if got := releaseDeadline(t, catalog, host, func() error {
		_, err := catalog.TakeDueReleaseCheck(context.Background(), at)
		return err
	}); !near(got, 2*time.Second) {
		t.Fatalf("override: deadline %s", got)
	}
}

// The provider's manifest limit is its own ceiling for one run, which the
// runner enforces whatever Core asks. When it is below a resource's budget
// the call gets the manifest limit, and the catalog warns once per provider,
// resource and limit instead of cutting the budget silently.
func TestAManifestLimitBelowTheBudgetIsReported(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	at := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	provider := releaseProvider()
	provider.Timeout = 3 * time.Second
	catalog, host, _ := newMemoryCatalog(provider)
	due := func() error {
		_, err := catalog.TakeDueReleaseCheck(context.Background(), at)
		return err
	}
	for range 2 {
		if got := releaseDeadline(t, catalog, host, due); got > 3*time.Second || got < 2*time.Second {
			t.Fatalf("capped deadline %s", got)
		}
	}
	if _, err := catalog.Invoke(context.Background(), subject, "user", Request{Operation: OpEraseAll}); !errors.Is(err, ErrUpgradeRequired) {
		t.Fatalf("home-rails v1 provider: %v", err)
	}
	host.provider.Resources[Resource] = contracts
	host.reply = nil
	if _, err := catalog.Invoke(context.Background(), subject, "user", Request{Operation: OpEraseAll}); err != nil {
		t.Fatal(err)
	}
	output := logs.String()
	if strings.Count(output, "manifest timeout shortens") != 2 || !strings.Contains(output, "resource=release-following") ||
		!strings.Contains(output, "resource=home-rails") || !strings.Contains(output, "budget=5s") || !strings.Contains(output, "limit=3s") {
		t.Fatalf("cap warnings:\n%s", output)
	}
	logs.Reset()
	if got := releaseDeadline(t, catalog, host, due); got > 3*time.Second {
		t.Fatalf("capped deadline %s", got)
	}
	if logs.Len() != 0 {
		t.Fatalf("warned twice:\n%s", logs.String())
	}
}
