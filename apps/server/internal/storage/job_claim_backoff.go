package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// A deferred claim leaves its job queued: the
// frame-cover gate could not be read, or the claim's write timed out. The
// job then waits out a backoff before any runnable list offers it again, so
// a persistent fault never has the scheduler claim the same jobs back in a
// loop, and the lane goes on to its other work. The backoff starts at
// claimBackoffBase and doubles with each deferral in a row, up to
// claimBackoffCap; a successful claim resets it.
const (
	claimBackoffBase = 5 * time.Second
	claimBackoffCap  = 5 * time.Minute
)

// ClaimDeferredError is a deferred claim: errors.Is(err, ErrClaimDeferred).
type ClaimDeferredError struct {
	// RetryAt is when the job is listed again.
	RetryAt time.Time
	// Deferrals is how many claims of it in a row were deferred.
	Deferrals int64
	Cause     error
}

func (deferred *ClaimDeferredError) Error() string {
	return fmt.Sprintf("%v: %v (deferral %d, retry at %s)", ErrClaimDeferred, deferred.Cause, deferred.Deferrals,
		deferred.RetryAt.Format(time.RFC3339))
}

func (deferred *ClaimDeferredError) Is(target error) bool { return target == ErrClaimDeferred }

func (deferred *ClaimDeferredError) Unwrap() error { return deferred.Cause }

// DeferJobClaim records that jobID's claim was deferred for cause and starts
// its next backoff. It always returns a *ClaimDeferredError; when the backoff
// cannot be written (the database being what failed, say), its RetryAt is
// the base backoff from now, for the scheduler to honour by itself.
func (database *Database) DeferJobClaim(ctx context.Context, jobID string, cause error) error {
	now := time.Now().UTC()
	deferred := &ClaimDeferredError{RetryAt: now.Add(claimBackoffBase), Deferrals: 1, Cause: cause}
	var notBefore int64
	err := database.sql.QueryRowContext(ctx, database.bind(`UPDATE operational_jobs
		SET claim_deferrals=claim_deferrals+1,
			claim_not_before_unix_nano=CAST(? AS BIGINT)+LEAST(CAST(? AS BIGINT),
				CAST(? AS BIGINT)*CAST(power(2,LEAST(claim_deferrals,20)) AS BIGINT))
		WHERE id=? AND status=? RETURNING claim_deferrals,claim_not_before_unix_nano`), now.UnixNano(),
		int64(claimBackoffCap), int64(claimBackoffBase), jobID, JobQueued).Scan(&deferred.Deferrals, &notBefore)
	if err != nil {
		deferred.Cause = errors.Join(cause, fmt.Errorf("record claim backoff: %w", err))
		return deferred
	}
	deferred.RetryAt = time.Unix(0, notBefore).UTC()
	return deferred
}

// statementTimedOut is true for a statement PostgreSQL cancelled for its
// statement_timeout (SQLSTATE 57014).
func statementTimedOut(err error) bool {
	var pgError *pgconn.PgError
	return errors.As(err, &pgError) && pgError.Code == "57014"
}
