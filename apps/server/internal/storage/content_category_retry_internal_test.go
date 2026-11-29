package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// A row retried after a deadlock may not be the row the retry takes: SKIP LOCKED passes a row a
// writer holds, so the retry can take the next one. A row error is parked on the row its own attempt
// took (the first attempt's row was parked, and the failing one stayed queued).
func TestARetriedRowParksTheRowItsAttemptTook(t *testing.T) {
	ctx := context.Background()
	fixture := newContentRefreshFixture(t)
	database := fixture.database
	performers := []CatalogEntity{fixture.entity(CatalogEntityPerformer, "First"), fixture.entity(CatalogEntityPerformer, "Second")}
	sort.Slice(performers, func(i, j int) bool { return performers[i].ID < performers[j].ID })
	first, second := performers[0].ID, performers[1].ID
	if err := database.RefreshContentCategoriesNow(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first, second} {
		if _, err := database.sql.ExecContext(ctx, database.bind(`INSERT INTO content_category_dirty_genders (entity_id)
			VALUES (?) ON CONFLICT DO NOTHING`), id); err != nil {
			t.Fatal(err)
		}
	}
	// A writer takes the first row as soon as the attempt that failed on it lets it go.
	held := make(chan *sql.Tx, 1)
	waiting := func() bool {
		var waiters int
		_ = database.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiters)
		return waiters > 0
	}
	takeFirst := func() {
		go func() {
			tx, err := database.sql.BeginTx(ctx, nil)
			if err != nil {
				held <- nil
				return
			}
			_, _ = tx.ExecContext(ctx, database.bind(`SELECT entity_id FROM content_category_dirty_genders
				WHERE entity_id = ? FOR UPDATE`), first)
			held <- tx
		}()
		for deadline := time.Now().Add(5 * time.Second); !waiting() && time.Now().Before(deadline); {
			time.Sleep(10 * time.Millisecond)
		}
	}
	released := false
	release := func() {
		if !released {
			released = true
			if writer := <-held; writer != nil {
				_ = writer.Rollback()
			}
		}
	}
	refresh := func(_ context.Context, _ *sql.Tx, ids []string) (func(), error) {
		switch {
		case len(ids) > 1:
			return nil, errors.New("the batch fails, so its rows are retried one at a time")
		case ids[0] == first:
			takeFirst()
			return nil, &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}
		default:
			// The writer is done once the retry has taken the next row.
			release()
			return nil, fmt.Errorf("%w: the second row's own error", errContentCategoryRow)
		}
	}
	drainCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, parked, err := database.drainContentCategoryQueue(drainCtx, contentGenderQueue, refresh)
	release()
	if err != nil || parked == 0 {
		t.Fatalf("parked %d, %v; want a row parked", parked, err)
	}
	rows, err := database.sql.QueryContext(ctx, `SELECT row_id FROM content_category_parked WHERE queue = 'genders'`)
	parkedIDs, err := scanStrings(rows, err)
	if err != nil {
		t.Fatal(err)
	}
	if len(parkedIDs) != 1 || parkedIDs[0] != second {
		t.Fatalf("parked %v, want only the second row (%s), whose own attempt failed", parkedIDs, second)
	}
}
