package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// --apply-approved applies, with Core stopped, only the actions of a fresh repair
// plan that the approved previews approve, and writes what it did to --report-dir: a progress
// journal as it goes (journal.go), then the JSON report, a preview of the held-back actions for
// the next review, and a Markdown summary. Its logs on standard error are structured (JSON lines);
// the report is also printed on standard output.

// The files an approved apply writes in its report directory once it is done. None may exist: a
// run never overwrites an earlier run's report. Earlier runs' progress journals may: a run that
// stopped before its report leaves only its journal, and a run in that directory reads it.
const (
	approvedReportFile   = "approved-repair-report.json"
	heldBackPreviewFile  = "held-back-preview.json"
	approvedSummaryFile  = "approved-repair-summary.md"
	approvedFileMode     = 0o640
	approvedReportDirMod = 0o750
)

// approvedRun is an approved apply whose files were read and checked before the database is
// opened.
type approvedRun struct {
	libraryID string
	files     []string
	approved  []storage.PerformerIdentityRepairPreview
	reportDir string
	baseURL   string
	// earlierJournals are the progress journals earlier runs that stopped left in reportDir, and
	// earlier the actions they record.
	earlierJournals []string
	earlier         []storage.PerformerRepairApprovedItem
}

// approvedReport is the JSON report of an approved apply.
type approvedReport struct {
	storage.PerformerRepairApprovedResult
	ApprovedFiles []string `json:"approvedFiles"`
	// HeldBackFile and SummaryFile are the paths of the held-back preview and the summary.
	HeldBackFile string `json:"heldBackPreview"`
	SummaryFile  string `json:"summary"`
	// ProgressJournal is this run's progress journal: what committed, batch by batch, with the
	// event IDs. EarlierJournals are the journals of earlier runs in the directory it read.
	ProgressJournal string   `json:"progressJournal"`
	EarlierJournals []string `json:"earlierJournals"`
	// CommitUnrecorded are the actions of a batch of this run that was about to commit when the
	// apply stopped and whose commit the journal does not record as finished: the commit failed,
	// or its outcome is unknown. They are held back as apply_failed too.
	CommitUnrecorded []storage.PerformerRepairApprovedItem `json:"commitUnrecorded"`
	// Message says, in a sentence, what the run did.
	Message string `json:"message"`
	Error   string `json:"error,omitempty"`
}

// prepareApprovedApply reads and checks the approved previews and the report directory, opening
// no database: a preview from another version, edited after it was written, or from another
// library, and a report directory holding an earlier run's report, are refused before Core's stop
// is spent on a plan. It reads the progress journals earlier runs that stopped before their report
// left in the directory, refusing one of another library.
func prepareApprovedApply(opts options) (approvedRun, error) {
	run := approvedRun{libraryID: opts.libraries[0], files: opts.applyApproved, reportDir: opts.reportDir, baseURL: opts.baseURL}
	for _, path := range opts.applyApproved {
		preview, err := readApprovedPreview(path)
		if err != nil {
			return run, fmt.Errorf("%s: %w", path, err)
		}
		run.approved = append(run.approved, preview)
	}
	if err := storage.CheckApprovedPerformerRepairs(run.libraryID, run.approved); err != nil {
		return run, err
	}
	for _, name := range []string{approvedReportFile, heldBackPreviewFile, approvedSummaryFile} {
		path := filepath.Join(run.reportDir, name)
		if _, err := os.Lstat(path); err == nil {
			// A report beside a journal with no end line was left by a run that stopped while
			// writing it: name that journal, the record of what committed, rather than sending the
			// operator to a new directory where a rerun could no longer see those actions.
			if unfinished, err := unfinishedJournals(run.reportDir); err == nil && len(unfinished) > 0 {
				return run, fmt.Errorf("%s exists, but the run that wrote it did not finish: its progress journal %s is "+
					"the record of what it committed, with the events to undo. Check it, then move the report files "+
					"(not the journal) aside and rerun in this directory", path, unfinished[len(unfinished)-1])
			}
			return run, fmt.Errorf("%s exists: give --report-dir a directory without an earlier run's report", path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return run, err
		}
	}
	info, err := os.Stat(run.reportDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return run, nil
	case err != nil:
		return run, err
	case !info.IsDir():
		return run, fmt.Errorf("--report-dir %s is not a directory", run.reportDir)
	}
	run.earlierJournals, run.earlier, err = earlierJournals(run.reportDir, run.libraryID, run.approvedDigests(), "")
	return run, err
}

// approvedDigests are the digests of the run's approved previews.
func (run approvedRun) approvedDigests() []string {
	digests := make([]string, 0, len(run.approved))
	for _, preview := range run.approved {
		digests = append(digests, preview.Digest)
	}
	return digests
}

// readApprovedPreview decodes an approved preview as --apply-repair-preview does. Its version is
// read first, so a file from another version is refused as that, not as an unknown field.
func readApprovedPreview(path string) (storage.PerformerIdentityRepairPreview, error) {
	var preview storage.PerformerIdentityRepairPreview
	raw, err := os.ReadFile(path)
	if err != nil {
		return preview, err
	}
	var version struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &version); err != nil {
		return preview, fmt.Errorf("read approved preview: %w", err)
	}
	if version.Version != 5 {
		return preview, fmt.Errorf("approved preview is version %d, not 5: run --repair-preview again", version.Version)
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&preview); err != nil {
		return preview, fmt.Errorf("read approved preview: %w", err)
	}
	if !preview.Valid() {
		return preview, errors.New("the approved preview does not match its digest: it was edited after it was written")
	}
	return preview, nil
}

// runApprovedApply runs the approved apply and writes its report. It returns the path of its
// progress journal once it has one, which names what committed when the run fails.
func runApprovedApply(ctx context.Context, dsn string, run approvedRun, logger *slog.Logger) (string, error) {
	running, err := storage.PerformerIdentityMaintenanceDSN(dsn, 0, false)
	if err != nil {
		return "", err
	}
	database, err := storage.OpenMetadataMaintenance(ctx, running)
	if err != nil {
		return "", err
	}
	defer database.Close()
	maintenance, err := database.BeginPerformerIdentityMaintenance(ctx)
	if err != nil {
		return "", err
	}
	defer maintenance.Close()
	journal, err := createProgressJournal(run, time.Now)
	if err != nil {
		return "", fmt.Errorf("create the progress journal: %w", err)
	}
	defer func() { _ = journal.Close() }()
	// Read the earlier journals again now that this run's own exists: another run that passed the
	// same checks before this one created its journal may have committed and stopped since.
	if run.earlierJournals, run.earlier, err = earlierJournals(run.reportDir, run.libraryID, run.approvedDigests(),
		journal.path); err != nil {
		_ = journal.finish(err.Error(), "")
		return journal.path, err
	}
	logger.Info("planning the repair again to apply the approved actions", "library", run.libraryID,
		"approvedFiles", run.files, "progressJournal", journal.path, "earlierJournals", run.earlierJournals)
	result, applyErr := maintenance.ApplyApprovedRepairWith(ctx, run.libraryID, run.approved, storage.PerformerRepairApprovedOptions{
		Earlier:  run.earlier,
		Progress: journal.progress})
	if result.FreshDigest == "" {
		if applyErr != nil {
			_ = journal.finish(applyErr.Error(), "")
		}
		return journal.path, applyErr
	}
	report := approvedReport{PerformerRepairApprovedResult: result, ApprovedFiles: run.files,
		HeldBackFile: filepath.Join(run.reportDir, heldBackPreviewFile), SummaryFile: filepath.Join(run.reportDir, approvedSummaryFile),
		ProgressJournal: journal.path, EarlierJournals: append([]string{}, run.earlierJournals...)}
	// The report's applied actions must be what the journal on disk records as committed.
	if err := checkJournalAgainstReport(journal.path, result); err != nil {
		applyErr = errors.Join(applyErr, err)
	}
	if report.CommitUnrecorded, err = unrecordedCommits(journal.path, result); err != nil {
		applyErr = errors.Join(applyErr, err)
	}
	report.Message = approvedMessage(result, applyErr)
	if len(report.CommitUnrecorded) > 0 {
		report.Message += fmt.Sprintf("; the commit of %d held-back %s did not finish or its outcome is unknown: "+
			"check their events before applying again", len(report.CommitUnrecorded), verb(len(report.CommitUnrecorded), "action", "actions"))
	}
	if applyErr != nil {
		report.Error = applyErr.Error()
	}
	if err := writeApprovedReport(run, report); err != nil {
		return journal.path, errors.Join(applyErr, fmt.Errorf("write the report: %w", err))
	}
	reportPath := filepath.Join(run.reportDir, approvedReportFile)
	if err := journal.finish(report.Message, reportPath); err != nil {
		applyErr = errors.Join(applyErr, fmt.Errorf("finish the progress journal: %w", err))
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		return journal.path, errors.Join(applyErr, err)
	}
	counts := result.Counts
	logger.Info(report.Message, "library", run.libraryID, "freshDigest", result.FreshDigest,
		"appliedDigest", result.AppliedDigest, "approved", counts.Approved, "fresh", counts.Fresh, "matched", counts.Matched,
		"applied", counts.Applied, "partlyApplied", counts.PartlyApplied, "alreadyApplied", counts.AlreadyApplied,
		"dropped", counts.Dropped, "heldBack", counts.HeldBack, "commitUnrecorded", len(report.CommitUnrecorded),
		"events", len(result.EventIDs), "report", reportPath, "heldBackPreview", report.HeldBackFile,
		"summary", report.SummaryFile, "progressJournal", journal.path)
	return journal.path, applyErr
}

func approvedMessage(result storage.PerformerRepairApprovedResult, err error) string {
	message := approvedRunMessage(result, err)
	if n := result.Counts.AlreadyApplied; n > 0 {
		message += fmt.Sprintf("; %d approved %s applied by an earlier run that stopped, as its progress journal records",
			n, verb(n, "action was", "actions were"))
	}
	return message
}

func approvedRunMessage(result storage.PerformerRepairApprovedResult, err error) string {
	counts := result.Counts
	switch {
	case err != nil && counts.PartlyApplied > 0:
		return fmt.Sprintf("the approved apply stopped: %d %s committed, and %d %s held back for the next review; "+
			"%d of the committed %s to linked groups that did not apply whole",
			counts.Applied, verb(counts.Applied, "action was", "actions were"), counts.HeldBack,
			verb(counts.HeldBack, "action is", "actions are"), counts.PartlyApplied,
			verb(counts.PartlyApplied, "actions belongs", "actions belong"))
	case err != nil:
		return fmt.Sprintf("the approved apply stopped: %d %s committed, and %d %s held back for the next review",
			counts.Applied, verb(counts.Applied, "action was", "actions were"), counts.HeldBack,
			verb(counts.HeldBack, "action is", "actions are"))
	case counts.Applied == 0 && counts.Matched == 0:
		return "nothing applied: no action of the fresh plan was approved"
	case counts.Applied == 0:
		return "nothing applied: every approved action of the fresh plan is linked to a held-back action"
	case counts.HeldBack == 0:
		return fmt.Sprintf("applied all %d actions of the fresh plan", counts.Applied)
	default:
		return fmt.Sprintf("applied %d approved actions and held back %d for the next review", counts.Applied, counts.HeldBack)
	}
}

// writeApprovedReport writes the report's three files, each created new.
func writeApprovedReport(run approvedRun, report approvedReport) error {
	if err := os.MkdirAll(run.reportDir, approvedReportDirMod); err != nil {
		return err
	}
	// Each file is written to a temporary name, synced, then linked into place, which fails if the
	// name exists, and the directory is synced: a run that stops part way leaves no half-written
	// report under the real name, only its progress journal.
	write := func(name string, render func(io.Writer) error) error {
		file, err := os.CreateTemp(run.reportDir, "."+name+".tmp-*")
		if err != nil {
			return err
		}
		temporary := file.Name()
		defer func() { _ = os.Remove(temporary) }()
		if err := file.Chmod(approvedFileMode); err != nil {
			_ = file.Close()
			return err
		}
		if err := render(file); err != nil {
			_ = file.Close()
			return err
		}
		if err := file.Sync(); err != nil {
			_ = file.Close()
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
		if err := os.Link(temporary, filepath.Join(run.reportDir, name)); err != nil {
			return err
		}
		return syncDir(run.reportDir)
	}
	encode := func(value any) func(io.Writer) error {
		return func(w io.Writer) error {
			encoder := json.NewEncoder(w)
			encoder.SetIndent("", "  ")
			return encoder.Encode(value)
		}
	}
	// The report first: it is what says which events to undo.
	if err := write(approvedReportFile, encode(report)); err != nil {
		return err
	}
	if err := write(heldBackPreviewFile, encode(report.HeldBackPreview)); err != nil {
		return err
	}
	return write(approvedSummaryFile, func(w io.Writer) error {
		return renderApprovedSummary(w, report, run.baseURL)
	})
}

// renderApprovedSummary is the Markdown summary of an approved apply: what it applied, dropped
// and held back, how to undo it, and the review of the held-back actions.
func renderApprovedSummary(w io.Writer, report approvedReport, base string) error {
	var out strings.Builder
	printf := func(format string, args ...any) { _, _ = fmt.Fprintf(&out, format, args...) }
	counts := report.Counts
	printf("# Performer identity approved repair\n\n")
	// The message is the tool's own sentence; the data in the document is escaped where it appears.
	message := plain(report.Message)
	printf("%s.\n\n", strings.ToUpper(message[:1])+message[1:])
	printf("- Library: %s\n", code(report.LibraryID))
	for _, file := range report.ApprovedFiles {
		printf("- Approved preview: %s\n", code(file))
	}
	printf("- Fresh plan digest: %s\n", code(report.FreshDigest))
	if report.AppliedDigest != "" {
		printf("- Applied actions' digest: %s\n", code(report.AppliedDigest))
	}
	printf("- Approved actions: %s; fresh plan actions: %s, of which approved: %s\n", number(counts.Approved),
		number(counts.Fresh), number(counts.Matched))
	printf("- Applied: %s; dropped: %s; held back: %s\n", number(counts.Applied), number(counts.Dropped), number(counts.HeldBack))
	if counts.AlreadyApplied > 0 {
		printf("- Applied by an earlier run that stopped: %s\n", number(counts.AlreadyApplied))
	}
	if report.ProgressJournal != "" {
		printf("- Progress journal: %s, each batch as it committed, with its event IDs. If this summary is missing "+
			"or incomplete, that file is the record of what committed.\n", code(report.ProgressJournal))
	}
	for _, journal := range report.EarlierJournals {
		printf("- Earlier run's progress journal, read: %s\n", code(journal))
	}
	if report.Error != "" {
		printf("- Stopped: %s\n", text(report.Error))
	}
	if counts.PartlyApplied > 0 {
		printf("- Partly applied groups: %s applied %s a linked group with an action that was not applied, "+
			"so %s did not apply whole. Review the held-back actions of %s before applying again.\n",
			number(counts.PartlyApplied), verb(counts.PartlyApplied, "action shares", "actions share"),
			verb(counts.PartlyApplied, "its group", "their groups"), verb(counts.PartlyApplied, "that group", "those groups"))
	}
	printf("\n")
	label := func(value string) string { return strings.ReplaceAll(text(value), " -&gt; ", " → ") }
	item := func(item storage.PerformerRepairApprovedItem) string {
		return fmt.Sprintf("%s (%s, plan action %s)", label(item.Label), code(item.Kind), number(item.Index+1))
	}
	eventList := func(ids []string) string {
		events := make([]string, 0, len(ids))
		for _, id := range ids {
			events = append(events, code(id))
		}
		return joinOr(events, "(none recorded)")
	}
	if len(report.Applied) > 0 {
		printf("## Applied (%s)\n\n", number(len(report.Applied)))
		for _, applied := range report.Applied {
			partly := ""
			if len(applied.GroupApplyFailed) > 0 {
				mates := make([]string, 0, len(applied.GroupApplyFailed))
				for _, index := range applied.GroupApplyFailed {
					mates = append(mates, number(index+1))
				}
				partly = "; its linked group did not apply whole: plan " +
					verb(len(mates), "action ", "actions ") + strings.Join(mates, ", ") + " not applied"
			}
			printf("- %s: events %s%s\n", item(applied), eventList(applied.EventIDs), partly)
		}
		printf("\n")
	}
	if len(report.AlreadyApplied) > 0 {
		printf("## Applied by an earlier run that stopped (%s)\n\n", number(len(report.AlreadyApplied)))
		printf("The fresh plan no longer has these because an earlier run committed them before it stopped, " +
			"as its progress journal records. A journal does not record an undo: one undone since is listed here " +
			"but is no longer in the library.\n\n")
		for _, done := range report.AlreadyApplied {
			printf("- %s (%s, action %s of the approved preview %s): events %s, in %s\n", label(done.Label), code(done.Kind),
				number(done.Index+1), code(done.Approved), eventList(done.EventIDs), code(done.Journal))
		}
		printf("\n")
	}
	if len(report.CommitUnrecorded) > 0 {
		printf("## Commit not recorded (%s)\n\n", number(len(report.CommitUnrecorded)))
		printf("The apply stopped while committing these, and the progress journal does not record that the commit " +
			"finished. They are held back, but may be in the library: check for their events before applying them again.\n\n")
		for _, unrecorded := range report.CommitUnrecorded {
			printf("- %s: events %s\n", item(unrecorded), eventList(unrecorded.EventIDs))
		}
		printf("\n")
	}
	if len(report.Dropped) > 0 {
		printf("## Approved but no longer planned (%s)\n\n", number(len(report.Dropped)))
		printf("The fresh plan no longer has these, and this run did nothing for them.")
		if len(report.EarlierJournals) == 0 {
			printf(" If an earlier run of these approvals stopped before writing its report in another directory, " +
				"some of these may be actions it committed: its progress journal lists them, with their events.")
		}
		printf("\n\n")
		for _, dropped := range report.Dropped {
			note := ""
			if dropped.Reason == storage.PerformerRepairCommitUnrecorded {
				note = fmt.Sprintf(": an earlier run was committing it when it stopped, and %s does not record whether "+
					"the commit finished; check for events %s", code(dropped.Journal), eventList(dropped.EventIDs))
			}
			printf("- %s (%s, action %s of the approved preview %s)%s\n", label(dropped.Label), code(dropped.Kind),
				number(dropped.Index+1), code(dropped.Approved), note)
		}
		printf("\n")
	}
	if len(report.HeldBack) > 0 {
		printf("## Held back (%s)\n\n", number(len(report.HeldBack)))
		printf("Nothing was done for these. They are in %s for the next review.\n\n", code(report.HeldBackFile))
		for _, held := range report.HeldBack {
			reason := heldBackReasons[held.Reason]
			if reason == "" {
				reason = text(held.Reason)
			}
			if len(held.BlockedBy) > 0 {
				blockers := make([]string, 0, len(held.BlockedBy))
				for _, index := range held.BlockedBy {
					blockers = append(blockers, number(index+1))
				}
				reason += " (plan " + verb(len(blockers), "action ", "actions ") + strings.Join(blockers, ", ") + ")"
			}
			if (held.Reason == storage.PerformerRepairRehearsalFailed || held.Reason == storage.PerformerRepairApplyFailed) &&
				held.Detail != "" {
				reason += ": " + text(held.Detail)
			}
			printf("- %s: %s\n", item(held), reason)
		}
		printf("\n")
	}
	droppedEvents := slices.ContainsFunc(report.Dropped, func(dropped storage.PerformerRepairApprovedItem) bool {
		return len(dropped.EventIDs) > 0
	})
	if len(report.EventIDs) > 0 || len(report.AlreadyApplied) > 0 || len(report.CommitUnrecorded) > 0 || droppedEvents {
		printf("## How to undo\n\n")
		printf("Undo an applied action by its event ID, with Core stopped; undo several in the reverse of the order " +
			"listed:\n\n")
		printf("```sh\nvelvet-performer-identity --library %s --undo-repair-event \"$EVENT_ID\"\n```\n\n", shellQuote(report.LibraryID))
	}
	if _, err := io.WriteString(w, out.String()); err != nil {
		return err
	}
	if len(report.HeldBack) == 0 {
		_, err := fmt.Fprintf(w, "The runbook is %s.\n", code(runbookPath))
		return err
	}
	if _, err := io.WriteString(w, "---\n\n"); err != nil {
		return err
	}
	return renderHeldBackSummary(w, report.HeldBackPreview, report.HeldBackFile, base)
}

var heldBackReasons = map[string]string{
	storage.PerformerRepairNotApproved:      "not approved: new, or changed since its review",
	storage.PerformerRepairDuplicateKey:     "two actions of the fresh plan have this substance, so the approval cannot say which",
	storage.PerformerRepairLinkedToHeldBack: "approved, but linked to a held-back action by a performer, provider ID, Match Review card or evidence scene",
	storage.PerformerRepairRehearsalFailed:  "approved, but its checks failed when rehearsed without the held-back actions",
	storage.PerformerRepairApplyFailed:      "approved, but not applied: the apply stopped before committing it",
}
