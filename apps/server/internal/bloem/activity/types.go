package activity

import (
	"database/sql"
	"time"
)

// Store keeps the play log in the bloem_ tables. Its methods are safe for
// concurrent use; each public call runs in at most one transaction.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// NewStore returns a Store on db (a PostgreSQL handle with the bloem_ tables
// migrated).
func NewStore(db *sql.DB) *Store {
	return &Store{db: db, now: func() time.Time { return time.Now().UTC() }}
}

// SessionStart is what Core knows about a playback session when it plans
// it: who, what, how it is delivered, and (from a trusted gateway only) the
// viewer's IP and User-Agent.
type SessionStart struct {
	SessionID, AccountDigest, LibraryID, SceneID string
	ClientIP, UserAgent                          string
	Intent, Executor, ExecutorDevice             string
	Width, Height                                int
	Bitrate                                      int64
}

// ActivityEvent is one accepted (non-replayed) player activity report for a
// playback session. Kind is started, progress or stopped. Executor and
// ExecutorDevice are what the upstream session names when the report
// arrives (it changes after a GPU→software fallback); empty when unknown.
type ActivityEvent struct {
	SessionID, AccountDigest, LibraryID, SceneID, Kind string
	Executor, ExecutorDevice                           string
	PositionMS, DurationMS                             int64
	Rate                                               float64
	OccurredAt                                         time.Time
}

// Profile is an account's display identity as the sign-in provider reports
// it, keyed by the account digest (owner_subject_digest).
type Profile struct {
	AccountDigest, DisplayName, Email, PreferredUsername string
}
