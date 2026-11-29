package application

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

const (
	userDataHandoffBackoffMin = time.Second
	userDataHandoffBackoffMax = time.Minute
)

// userDataHandoff moves legacy Core rows to the plugin once it is usable and
// keeps rail operations unavailable until that move has been acknowledged.
type userDataHandoff struct {
	database *storage.Database
	provider userDataProvider
	// importer is the handoff's own catalog (see application.go), used to
	// check the plugin can take the rows; nil means provider.
	importer userDataProvider

	mu                sync.Mutex
	running           bool
	suspect           bool
	loggedUnavailable bool
	loggedPermanent   bool
	stopRetry         bool
	attempt           int
	nextTry           time.Time
	now               func() time.Time
	after             func(time.Duration) (<-chan time.Time, func())

	lifetime   context.Context
	cancel     context.CancelFunc
	wake       chan struct{}
	exited     chan struct{}
	closed     bool
	waiters    []chan struct{}
	timerC     <-chan time.Time
	timerStop  func()
	timerArmed bool
	parkedGen  int
	parked     sync.Cond
}

func newUserDataHandoff(database *storage.Database, provider userDataProvider) *userDataHandoff {
	handoff := &userDataHandoff{database: database, provider: provider, now: time.Now}
	handoff.parked.L = &handoff.mu
	return handoff
}

// start drops empty legacy tables, or logs and waits when rows exist and the
// plugin cannot accept them. A failed export does not stop the server.
func (handoff *userDataHandoff) start(ctx context.Context) error {
	handoff.bind(ctx)
	pending, err := handoff.database.LegacyUserDataPending(ctx)
	if err != nil {
		handoff.Close()
		return err
	}
	handoff.mu.Lock()
	handoff.suspect = pending
	handoff.mu.Unlock()
	if !pending {
		if err := handoff.database.ReconcileUserDataHandoff(handoff.lifetime); err != nil {
			handoff.Close()
			return err
		}
		return nil
	}
	handoff.Trigger(ctx)
	return nil
}

// bind starts the reconciler on the application's lifetime. Cancelling the
// context, or Close, stops the scheduler and an in-flight handoff.
func (handoff *userDataHandoff) bind(ctx context.Context) {
	handoff.mu.Lock()
	defer handoff.mu.Unlock()
	if handoff.lifetime != nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	lifetime, cancel := context.WithCancel(ctx)
	handoff.lifetime = lifetime
	handoff.cancel = cancel
	handoff.wake = make(chan struct{}, 1)
	handoff.exited = make(chan struct{})
	go handoff.loop()
}

// Signal asks the reconciler to run the handoff without waiting for it.
// Enable uses this so a cancelled request cannot roll the import back.
func (handoff *userDataHandoff) Signal() {
	handoff.kick()
}

// Trigger runs one handoff attempt on the application lifetime and returns
// when that attempt finishes. A trigger inside the backoff window does not
// start another attempt.
func (handoff *userDataHandoff) Trigger(ctx context.Context) {
	if handoff.exited == nil {
		_, _ = handoff.execute(false)
		return
	}
	done := make(chan struct{})
	handoff.mu.Lock()
	if handoff.closed {
		handoff.mu.Unlock()
		return
	}
	handoff.waiters = append(handoff.waiters, done)
	handoff.mu.Unlock()
	handoff.kick()
	select {
	case <-done:
	case <-ctx.Done():
	case <-handoff.exited:
	}
}

// Close stops the scheduler and waits for it to leave. It is safe to call twice.
func (handoff *userDataHandoff) Close() {
	handoff.mu.Lock()
	if handoff.closed {
		exited := handoff.exited
		handoff.mu.Unlock()
		if exited != nil {
			<-exited
		}
		return
	}
	handoff.closed = true
	cancel := handoff.cancel
	handoff.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	handoff.kick()
	if handoff.exited != nil {
		<-handoff.exited
	}
}

func (handoff *userDataHandoff) kick() {
	if handoff.wake == nil {
		return
	}
	select {
	case handoff.wake <- struct{}{}:
	default:
	}
}

func (handoff *userDataHandoff) loop() {
	defer func() {
		handoff.stopTimer()
		handoff.releaseWaiters()
		handoff.mu.Lock()
		handoff.timerArmed = false
		handoff.parkedGen++
		handoff.parked.Broadcast()
		handoff.mu.Unlock()
		close(handoff.exited)
	}()
	for {
		handoff.mu.Lock()
		timerC := handoff.timerC
		handoff.timerArmed = timerC != nil
		handoff.parkedGen++
		handoff.parked.Broadcast()
		handoff.mu.Unlock()
		if handoff.lifetime.Err() != nil {
			return
		}
		select {
		case <-handoff.lifetime.Done():
			return
		case <-handoff.wake:
			delay, retry := handoff.execute(false)
			if handoff.lifetime.Err() != nil {
				return
			}
			handoff.arm(delay, retry)
			handoff.releaseWaiters()
		case <-timerC:
			handoff.detachTimer()
			delay, retry := handoff.execute(true)
			if handoff.lifetime.Err() != nil {
				return
			}
			handoff.arm(delay, retry)
			handoff.releaseWaiters()
		}
	}
}

func (handoff *userDataHandoff) execute(fromTimer bool) (time.Duration, bool) {
	if handoff.stopping() {
		return 0, false
	}
	handoff.mu.Lock()
	if handoff.running {
		handoff.mu.Unlock()
		return 0, false
	}
	now := handoff.now()
	if fromTimer && handoff.stopRetry {
		handoff.mu.Unlock()
		return 0, false
	}
	if !fromTimer && !handoff.nextTry.IsZero() && now.Before(handoff.nextTry) {
		retryAt := handoff.nextTry
		delay := retryAt.Sub(now)
		handoff.mu.Unlock()
		slog.Info("user-data handoff retry is waiting", "retry_at", retryAt)
		if delay < 0 {
			delay = 0
		}
		return delay, true
	}
	handoff.running = true
	handoff.mu.Unlock()
	defer func() {
		handoff.mu.Lock()
		handoff.running = false
		handoff.mu.Unlock()
	}()

	ctx := handoff.lifetime
	if ctx == nil {
		ctx = context.Background()
	}
	pending, err := handoff.database.LegacyUserDataPending(ctx)
	if err != nil {
		return handoff.classify(now, err)
	}
	if !pending {
		if err := handoff.database.ReconcileUserDataHandoff(ctx); err != nil {
			return handoff.classify(now, err)
		}
		handoff.succeed(false)
		return 0, false
	}
	if handoff.provider == nil {
		handoff.unavailable()
		return 0, false
	}
	importer := handoff.provider
	if handoff.importer != nil {
		importer = handoff.importer
	}
	if err := importer.Available(ctx); err != nil {
		if handoff.stopping() || errors.Is(err, context.Canceled) {
			handoff.mu.Lock()
			handoff.suspect = true
			handoff.mu.Unlock()
			return 0, false
		}
		handoff.unavailable()
		return 0, false
	}
	if err := handoff.database.ReconcileUserDataHandoff(ctx); err != nil {
		return handoff.classify(now, err)
	}
	handoff.succeed(true)
	return 0, false
}

func (handoff *userDataHandoff) classify(now time.Time, err error) (time.Duration, bool) {
	if handoff.stopping() || errors.Is(err, context.Canceled) {
		handoff.mu.Lock()
		handoff.suspect = true
		handoff.mu.Unlock()
		return 0, false
	}
	if permanentUserDataHandoff(err) {
		handoff.failPermanent(err)
		return 0, false
	}
	handoff.fail(now, err)
	handoff.mu.Lock()
	delay := handoff.nextTry.Sub(now)
	handoff.mu.Unlock()
	if delay < 0 {
		delay = 0
	}
	return delay, true
}

// Stopped reports that the handoff stopped on a permanent failure (the plugin
// refused the rows, or they belong to a second OIDC issuer): it is not
// retried on its own, only when the plugin is enabled again or Core restarts.
func (handoff *userDataHandoff) Stopped() bool {
	handoff.mu.Lock()
	defer handoff.mu.Unlock()
	return handoff.stopRetry
}

func permanentUserDataHandoff(err error) bool {
	return errors.Is(err, errUserDataHandoffPermanent) || errors.Is(err, userdata.ErrRejected)
}

func (handoff *userDataHandoff) stopping() bool {
	return handoff.lifetime != nil && handoff.lifetime.Err() != nil
}

func (handoff *userDataHandoff) unavailable() {
	handoff.mu.Lock()
	handoff.suspect = true
	handoff.nextTry = time.Time{}
	handoff.attempt = 0
	already := handoff.loggedUnavailable
	handoff.loggedUnavailable = true
	handoff.mu.Unlock()
	if !already {
		slog.Warn("user data is unavailable until the user-data plugin is installed and enabled")
	}
}

func (handoff *userDataHandoff) fail(now time.Time, err error) {
	handoff.mu.Lock()
	handoff.suspect = true
	handoff.stopRetry = false
	handoff.attempt++
	delay := userDataHandoffBackoffMin
	for step := 1; step < handoff.attempt; step++ {
		delay *= 2
		if delay >= userDataHandoffBackoffMax {
			delay = userDataHandoffBackoffMax
			break
		}
	}
	handoff.nextTry = now.Add(delay)
	retryAt := handoff.nextTry
	handoff.mu.Unlock()
	slog.Error("user-data handoff failed", "error", err, "retry_at", retryAt)
}

func (handoff *userDataHandoff) failPermanent(err error) {
	handoff.mu.Lock()
	handoff.suspect = true
	handoff.stopRetry = true
	handoff.nextTry = time.Time{}
	handoff.attempt = 0
	already := handoff.loggedPermanent
	handoff.loggedPermanent = true
	handoff.mu.Unlock()
	if !already {
		slog.Error("user-data handoff stopped", "error", err, "reason", "permanent")
	}
}

func (handoff *userDataHandoff) succeed(exported bool) {
	handoff.mu.Lock()
	handoff.suspect = false
	handoff.attempt = 0
	handoff.nextTry = time.Time{}
	handoff.stopRetry = false
	handoff.mu.Unlock()
	if exported {
		slog.Info("user-data handoff completed")
	}
}

func (handoff *userDataHandoff) arm(delay time.Duration, retry bool) {
	handoff.stopTimer()
	if !retry || handoff.stopping() {
		return
	}
	handoff.mu.Lock()
	closed := handoff.closed || handoff.stopRetry
	handoff.mu.Unlock()
	if closed {
		return
	}
	if delay < 0 {
		delay = 0
	}
	timerC, stop := handoff.newTimer(delay)
	handoff.mu.Lock()
	if handoff.closed || handoff.lifetime.Err() != nil || handoff.stopRetry {
		handoff.mu.Unlock()
		stop()
		return
	}
	handoff.timerC = timerC
	handoff.timerStop = stop
	handoff.mu.Unlock()
}

func (handoff *userDataHandoff) newTimer(delay time.Duration) (<-chan time.Time, func()) {
	if handoff.after != nil {
		return handoff.after(delay)
	}
	timer := time.NewTimer(delay)
	return timer.C, func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
}

func (handoff *userDataHandoff) stopTimer() {
	handoff.mu.Lock()
	stop := handoff.timerStop
	handoff.timerStop = nil
	handoff.timerC = nil
	handoff.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (handoff *userDataHandoff) detachTimer() {
	handoff.mu.Lock()
	handoff.timerStop = nil
	handoff.timerC = nil
	handoff.mu.Unlock()
}

func (handoff *userDataHandoff) releaseWaiters() {
	handoff.mu.Lock()
	waiters := handoff.waiters
	handoff.waiters = nil
	handoff.mu.Unlock()
	for _, waiter := range waiters {
		close(waiter)
	}
}

func (handoff *userDataHandoff) blocked(ctx context.Context) bool {
	handoff.mu.Lock()
	running := handoff.running
	suspect := handoff.suspect
	handoff.mu.Unlock()
	if running {
		return true
	}
	if !suspect {
		return false
	}
	// A bounded existence probe observes external cleanup even when retries are
	// parked. Requests must never collect or validate the full handoff payload.
	pending, err := handoff.database.LegacyUserDataPending(ctx)
	if err != nil || pending {
		return true
	}
	handoff.mu.Lock()
	handoff.suspect = false
	handoff.mu.Unlock()
	return false
}

// The gate covers only the legacy Home Rails import: while it is pending or
// unverified, every user-data operation answers unavailable.

func (handoff *userDataHandoff) Available(ctx context.Context) error {
	if handoff.blocked(ctx) || handoff.provider == nil {
		return userdata.ErrUnavailable
	}
	return handoff.provider.Available(ctx)
}

// Capabilities keeps Enabled (plugin activation, including browser-only
// storage) while the gate reports every server capability as unavailable.
func (handoff *userDataHandoff) Capabilities(ctx context.Context) userdata.Capabilities {
	if handoff.provider == nil {
		return userdata.Capabilities{}
	}
	capabilities := handoff.provider.Capabilities(ctx)
	if handoff.blocked(ctx) {
		return userdata.Capabilities{Enabled: capabilities.Enabled}
	}
	return capabilities
}

func (handoff *userDataHandoff) Invoke(ctx context.Context, subject, role string, request userdata.Request) (userdata.Result, error) {
	if handoff.blocked(ctx) || handoff.provider == nil {
		return userdata.Result{}, userdata.ErrUnavailable
	}
	return handoff.provider.Invoke(ctx, subject, role, request)
}
