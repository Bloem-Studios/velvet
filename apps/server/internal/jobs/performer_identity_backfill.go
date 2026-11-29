package jobs

import (
	"context"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The performer identity backfill is a maintenance operation: Core is
// stopped and velvet-performer-identity runs a library's dry run and its apply against the
// database (storage.PerformerIdentityMaintenance). Its runs are operational jobs of type
// performer_identity_backfill so they read as any job's, but Core never starts one, and its workers
// never launch one: the type is not recovered, so an apply the tool left interrupted waits for the
// tool to resume it.

// Performer identity backfill modes.
const (
	PerformerIdentityDryRun = storage.PerformerIdentityDryRun
	PerformerIdentityApply  = storage.PerformerIdentityApply
)

// runPerformerIdentityBackfill is never reached: nothing in Core launches the type. A run that was
// launched anyway is the tool's to finish, so it is failed, not run, and says why.
func (service *Service) runPerformerIdentityBackfill(_ context.Context, job storage.Job) *storage.Job {
	service.fail(job.ID, "performer_identity_backfill_maintenance",
		"The performer identity backfill runs with velvet-performer-identity while Core is stopped.")
	return nil
}
