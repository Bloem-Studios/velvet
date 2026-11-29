package application

import (
	"errors"
	"testing"
	"time"
)

// Stopped tells a restore refused during the handoff whether the handoff
// stopped for good (and needs the administrator) or is still running or
// retrying.
func TestTheHandoffReportsWhenItHasStopped(t *testing.T) {
	handoff := newUserDataHandoff(nil, nil)
	if handoff.Stopped() {
		t.Fatal("a fresh handoff has not stopped")
	}
	handoff.fail(time.Now(), errors.New("plugin unavailable"))
	if handoff.Stopped() {
		t.Fatal("a handoff that will retry has not stopped")
	}
	handoff.failPermanent(errUserDataHandoffPermanent)
	if !handoff.Stopped() {
		t.Fatal("a permanent failure stops the handoff")
	}
	handoff.succeed(true)
	if handoff.Stopped() {
		t.Fatal("a handoff that completed has not stopped")
	}
}
