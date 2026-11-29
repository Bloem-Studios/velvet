// Command velvet-performer-identity runs the performer identity backfill as a maintenance
// operation, with Core stopped: for each library, a dry run in one
// transaction, and with --apply the apply right after it, each performer it walks committed with
// its actions and checkpoint, stopping at the first action that is not the dry run's.
// --apply-dry-run applies a library's dry run run earlier in the same window, once its actions
// were read. --resume goes on with an apply that was interrupted. It prints one JSON report. The
// runbook is docs/operations/performer-identity-backfill.md. --repair-summary renders a repair
// preview as a Markdown review document, reading only the file. --apply-approved plans the
// repair again and applies only the actions the approved previews approve (approved.go).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type libraryReport struct {
	LibraryID string     `json:"libraryId"`
	DryRun    *runReport `json:"dryRun,omitempty"`
	Apply     *runReport `json:"apply,omitempty"`
	Error     string     `json:"error,omitempty"`
	Resume    string     `json:"resume,omitempty"`
}

type runReport struct {
	JobID  string                                  `json:"jobId"`
	Status string                                  `json:"status"`
	Result storage.PerformerIdentityBackfillResult `json:"result"`
}

type report struct {
	SchemaVersion int64 `json:"schemaVersion"`
	// MigrationSeconds is how long opening the database took, pending migrations included.
	MigrationSeconds float64         `json:"migrationSeconds"`
	ServerVersion    int             `json:"serverVersion"`
	Libraries        []libraryReport `json:"libraries"`
}

// options are the parsed command line.
type options struct {
	libraries     stringList
	apply         bool
	applyDryRun   string
	resume        string
	repairPreview bool
	applyRepair   string
	undoRepair    string
	// repairSummary and baseURL render a reviewed repair preview as Markdown, with no database.
	repairSummary string
	baseURL       string
	// applyApproved and reportDir apply the approved actions of a fresh plan.
	applyApproved fileList
	reportDir     string
}

// flagError is a flag the flag set could not parse; it exits 2, as flag.ExitOnError would.
type flagError struct{ err error }

func (e flagError) Error() string { return e.err.Error() }
func (e flagError) Unwrap() error { return e.err }

func parseOptions(args []string) (options, error) {
	var opts options
	flags := flag.NewFlagSet("velvet-performer-identity", flag.ContinueOnError)
	flags.Var(&opts.libraries, "library", "library ID to run (repeatable); default every library with performers")
	flags.BoolVar(&opts.apply, "apply", false, "apply each library right after its dry run; without it only the dry run runs")
	flags.StringVar(&opts.applyDryRun, "apply-dry-run", "", "apply this succeeded dry run job of the library, run earlier in the same window (with exactly one --library)")
	flags.StringVar(&opts.resume, "resume", "", "apply job ID to resume after an interruption (with exactly one --library)")
	flags.BoolVar(&opts.repairPreview, "repair-preview", false, "preview performer ID and credit repairs in one library")
	flags.StringVar(&opts.applyRepair, "apply-repair-preview", "", "apply or resume the reviewed repair JSON file")
	flags.StringVar(&opts.undoRepair, "undo-repair-event", "", "undo a provider-ID correction, credit correction, or split by its event ID")
	flags.StringVar(&opts.repairSummary, "repair-summary", "", "render a repair preview JSON file as a Markdown review document; opens no database")
	flags.StringVar(&opts.baseURL, "base-url", "", "with --repair-summary or --apply-approved, the Web address to link existing performers' pages under")
	flags.Var(&opts.applyApproved, "apply-approved", "plan the repair again and apply only the actions this approved preview "+
		"JSON file approves (repeatable; with exactly one --library and --report-dir)")
	flags.StringVar(&opts.reportDir, "report-dir", "", "with --apply-approved, the directory to write the progress journal, the "+
		"report, the held-back preview and the summary in; after a run that stopped, the same directory")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return opts, err
		}
		// The flag set has printed the error and its usage already.
		return opts, flagError{err}
	}
	if flags.NArg() != 0 {
		return opts, errors.New(usage)
	}
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	approved := len(opts.applyApproved) > 0
	if set["report-dir"] && !approved {
		return opts, errors.New("--report-dir goes only with --apply-approved")
	}
	if set["repair-summary"] || set["base-url"] && !approved {
		if strings.TrimSpace(opts.repairSummary) == "" {
			return opts, errors.New("--repair-summary needs the preview FILE; --base-url goes only with it")
		}
		for name := range set {
			if name != "repair-summary" && name != "base-url" {
				return opts, errors.New("--repair-summary takes only --base-url: it reads the file and opens no database")
			}
		}
		base, err := performerPageBase(opts.baseURL)
		opts.baseURL = base
		return opts, err
	}
	repairModes := 0
	for _, selected := range []bool{opts.repairPreview, opts.applyRepair != "", opts.undoRepair != "", approved} {
		if selected {
			repairModes++
		}
	}
	if repairModes > 1 || repairModes == 1 && (len(opts.libraries) != 1 || opts.apply || opts.resume != "" || opts.applyDryRun != "") {
		return opts, errors.New("repair requires exactly one --library and one repair mode")
	}
	if approved {
		if strings.TrimSpace(opts.reportDir) == "" {
			return opts, errors.New("--apply-approved needs --report-dir DIR for its report")
		}
		base, err := performerPageBase(opts.baseURL)
		opts.baseURL = base
		return opts, err
	}
	single := opts.resume != "" || opts.applyDryRun != ""
	if single && (len(opts.libraries) != 1 || opts.apply || opts.resume != "" && opts.applyDryRun != "") {
		return opts, errors.New(usage)
	}
	return opts, nil
}

const usage = "usage: velvet-performer-identity [--library ID]... [--apply]\n" +
	"       velvet-performer-identity --library ID --apply-dry-run DRY_RUN_JOB_ID\n" +
	"       velvet-performer-identity --library ID --resume APPLY_JOB_ID\n" +
	"       velvet-performer-identity --library ID --repair-preview | --apply-repair-preview FILE | --undo-repair-event EVENT_ID\n" +
	"       velvet-performer-identity --library ID --apply-approved APPROVED.json... --report-dir DIR [--base-url URL]\n" +
	"       velvet-performer-identity --repair-summary FILE [--base-url URL]"

func main() {
	opts, err := parseOptions(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	var bad flagError
	if errors.As(err, &bad) {
		os.Exit(2)
	}
	if err != nil {
		fatal(err)
	}
	if opts.repairSummary != "" {
		preview, err := readRepairPreview(opts.repairSummary)
		if err != nil {
			fatal(err)
		}
		if err := renderRepairSummary(os.Stdout, preview, opts.repairSummary, opts.baseURL); err != nil {
			fatal(err)
		}
		return
	}
	if len(opts.applyApproved) > 0 {
		// Structured logs only: an approved apply's lines are JSON.
		logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
		failed := func(err error, attrs ...any) {
			logger.Error("approved performer identity repair failed", append([]any{"error", err.Error()}, attrs...)...)
			os.Exit(1)
		}
		run, err := prepareApprovedApply(opts)
		if err != nil {
			failed(err)
		}
		dsn := os.Getenv("VELVET_DATABASE_DSN")
		if strings.TrimSpace(dsn) == "" {
			failed(errors.New("VELVET_DATABASE_DSN is not set"))
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		// A failed run's last line names its progress journal: what committed, with the event IDs.
		if journal, err := runApprovedApply(ctx, dsn, run, logger); err != nil {
			stop()
			if journal != "" {
				failed(err, "progressJournal", journal)
			}
			failed(err)
		}
		return
	}
	libraries := opts.libraries
	dsn := os.Getenv("VELVET_DATABASE_DSN")
	if strings.TrimSpace(dsn) == "" {
		fatal(errors.New("VELVET_DATABASE_DSN is not set"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if opts.repairPreview || opts.applyRepair != "" || opts.undoRepair != "" {
		if err := runRepair(ctx, dsn, libraries[0], opts.repairPreview, opts.applyRepair, opts.undoRepair); err != nil {
			fatal(err)
		}
		return
	}

	// Migrations first, as Core's start would apply them, with no statement timeout; then the run,
	// with the run's timeouts.
	out := report{}
	migrating, err := storage.PerformerIdentityMaintenanceDSN(dsn, 0, true)
	if err != nil {
		fatal(err)
	}
	opened := time.Now()
	upgraded, err := storage.Open(ctx, storage.Config{DSN: migrating})
	if err != nil {
		fatal(fmt.Errorf("open and upgrade the database: %w", err))
	}
	out.MigrationSeconds = time.Since(opened).Seconds()
	if out.SchemaVersion, err = upgraded.SchemaVersion(ctx); err != nil {
		fatal(err)
	}
	if out.ServerVersion, err = upgraded.ServerVersionNum(ctx); err != nil {
		fatal(err)
	}
	_ = upgraded.Close()
	running, err := storage.PerformerIdentityMaintenanceDSN(dsn, out.ServerVersion, false)
	if err != nil {
		fatal(err)
	}
	database, err := storage.Open(ctx, storage.Config{DSN: running})
	if err != nil {
		fatal(err)
	}
	defer database.Close()
	maintenance, err := database.BeginPerformerIdentityMaintenance(ctx)
	if err != nil {
		fatal(err)
	}
	defer maintenance.Close()
	if len(libraries) == 0 {
		if libraries, err = librariesWithPerformers(ctx, database); err != nil {
			fatal(err)
		}
	}
	failed := false
	for _, libraryID := range libraries {
		entry := libraryReport{LibraryID: libraryID}
		progress := func(jobID string, progress storage.PerformerIdentityBackfillProgress) {
			_, _ = fmt.Fprintf(os.Stderr, "%s %s: %d performers walked, %d actions\n", time.Now().UTC().Format(time.RFC3339),
				jobID, progress.Examined, progress.Actions)
		}
		switch {
		case opts.resume != "":
			job, result, err := maintenance.ResumeApply(ctx, libraryID, opts.resume, progress)
			entry.Apply = &runReport{JobID: job.ID, Status: string(job.Status), Result: result}
			if err != nil {
				entry.Error, entry.Resume = err.Error(), resumeHint(libraryID, job, err)
			}
		case opts.applyDryRun != "":
			// The dry run's fingerprint and actions hold the apply to it: one run before anything
			// else changed the library, the apply goes through; otherwise it stops.
			job, result, err := maintenance.Apply(ctx, libraryID, opts.applyDryRun, progress)
			entry.Apply = &runReport{JobID: job.ID, Status: string(job.Status), Result: result}
			if err != nil {
				entry.Error, entry.Resume = err.Error(), resumeHint(libraryID, job, err)
			}
		default:
			dryJob, dry, err := maintenance.DryRun(ctx, libraryID, progress)
			entry.DryRun = &runReport{JobID: dryJob.ID, Status: string(dryJob.Status), Result: dry}
			if err != nil {
				entry.Error = err.Error()
			} else if opts.apply {
				job, result, err := maintenance.Apply(ctx, libraryID, dryJob.ID, progress)
				entry.Apply = &runReport{JobID: job.ID, Status: string(job.Status), Result: result}
				if err != nil {
					entry.Error, entry.Resume = err.Error(), resumeHint(libraryID, job, err)
				}
			}
		}
		for _, run := range []*runReport{entry.DryRun, entry.Apply} {
			if run != nil && run.JobID != "" {
				if job, err := database.GetJob(context.Background(), libraryID, run.JobID); err == nil {
					run.Status = string(job.Status)
				}
			}
		}
		out.Libraries = append(out.Libraries, entry)
		if entry.Error != "" {
			failed = true
			break
		}
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(out); err != nil {
		fatal(err)
	}
	if failed {
		os.Exit(1)
	}
}

func runRepair(ctx context.Context, dsn, libraryID string, preview bool, applyPath, undoID string) error {
	running, err := storage.PerformerIdentityMaintenanceDSN(dsn, 0, false)
	if err != nil {
		return err
	}
	database, err := storage.OpenMetadataMaintenance(ctx, running)
	if err != nil {
		return err
	}
	defer database.Close()
	maintenance, err := database.BeginPerformerIdentityMaintenance(ctx)
	if err != nil {
		return err
	}
	defer maintenance.Close()
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	switch {
	case preview:
		result, err := maintenance.PreviewRepair(ctx, libraryID)
		if err != nil {
			return err
		}
		totals := result.Totals
		_, _ = fmt.Fprintf(os.Stderr, "Preview %s\n%d past splits, %d double-credit scenes, %d performers examined\n",
			result.Digest, totals.PastSplits, totals.DoubleCreditScenes, totals.Examined)
		_, _ = fmt.Fprintf(os.Stderr, "%d provider IDs to move, %d credits to add, %d to remove, %d ownership changes\n",
			totals.IDsRehomed, totals.CreditsAdded, totals.CreditsRemoved, totals.OwnershipChanges)
		_, _ = fmt.Fprintf(os.Stderr, "%d records to retire, %d new splits, %d stale IDs to detach, %d proposals\n",
			totals.RecordsRetired, totals.Splits, totals.StaleIDsDetached, totals.Proposals)
		_, _ = fmt.Fprintf(os.Stderr, "%d majority re-homes (%d agreeing, %d contradicting, %d unconfirmed scenes)\n",
			totals.MajorityRehomes, totals.MajorityAgreeingScenes, totals.MajorityContradictingScenes, totals.MajorityUnconfirmedScenes)
		_, _ = fmt.Fprintf(os.Stderr, "%d scene-rule credit folds on %d scenes affecting %d records, %d proposals closed by the scene rule\n",
			totals.SceneRuleFolds, totals.SceneRuleScenes, totals.SceneRuleRecords, totals.SceneRuleProposalsClosed)
		_, _ = fmt.Fprintf(os.Stderr, "%d double-credit scenes left after the plan\n", totals.DoubleCreditScenesRemaining)
		_, _ = fmt.Fprintf(os.Stderr, "%d IDs to detach by one-word name, %d records to create, %d merges avoided by studio grouping, %d review suggestions, %d full-name IDs skipped\n",
			totals.NameOnlyIDsDetached, totals.NameOnlyRecordsCreated, totals.NameOnlyStudioMergesAvoided,
			totals.NameOnlyReviewSuggestions, totals.NameOnlyFullNameIDsSkipped)
		for _, action := range result.Actions {
			if action.Split == nil {
				continue
			}
			for _, record := range action.Split.NameOnlyRecords {
				studios := make([]string, 0, len(record.Studios))
				for _, studio := range record.Studios {
					studios = append(studios, fmt.Sprintf("%q", studio.Name))
				}
				studioList := strings.Join(studios, ", ")
				if studioList == "" {
					studioList = "none"
				}
				_, _ = fmt.Fprintf(os.Stderr, "  %q (%s), provider IDs %q, %d scenes, studios %s\n",
					record.Name, record.EntityID, record.ProviderIDs, record.SceneCount, studioList)
			}
		}
		for _, item := range result.Top {
			_, _ = fmt.Fprintf(os.Stderr, "%6d scenes  %s (%s)\n", item.Scenes, item.Name, item.EntityID)
		}
		return encoder.Encode(result)
	case applyPath != "":
		file, err := os.Open(applyPath)
		if err != nil {
			return err
		}
		defer file.Close()
		decoder := json.NewDecoder(file)
		decoder.DisallowUnknownFields()
		var reviewed storage.PerformerIdentityRepairPreview
		if err := decoder.Decode(&reviewed); err != nil {
			return err
		}
		if reviewed.LibraryID != libraryID {
			return errors.New("repair preview belongs to another library")
		}
		result, err := maintenance.ApplyRepair(ctx, reviewed)
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "%d reviewed actions applied before stopping\n", result.Actions)
			return err
		}
		_, _ = fmt.Fprintf(os.Stderr, "Applied %d reviewed performer identity actions\n", result.Actions)
		return encoder.Encode(result)
	default:
		if err := database.UndoPerformerIdentityRepairEvent(ctx, libraryID, undoID); err != nil {
			return err
		}
		return encoder.Encode(map[string]string{"undoneEventId": undoID})
	}
}

// resumeHint is how to go on with an apply that stopped without failing: interrupted, or stopped
// because another client connected.
func resumeHint(libraryID string, job storage.Job, err error) string {
	var diverged *storage.PerformerIdentityApplyDivergedError
	var changed *storage.PerformerIdentityInputsChangedError
	var counts *storage.PerformerIdentityCountsDifferError
	var ran *storage.PerformerIdentityCoreRanError
	if job.ID == "" || errors.As(err, &diverged) || errors.As(err, &changed) || errors.As(err, &counts) || errors.As(err, &ran) {
		return ""
	}
	return "velvet-performer-identity --library " + libraryID + " --resume " + job.ID
}

func librariesWithPerformers(ctx context.Context, database *storage.Database) ([]string, error) {
	libraries, err := database.ListLibraries(ctx)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, library := range libraries {
		count, err := database.CountLibraryPerformers(ctx, library.ID)
		if err != nil {
			return nil, err
		}
		if count > 0 {
			ids = append(ids, library.ID)
		}
	}
	return ids, nil
}

// fileList is a repeatable file path flag.
type fileList []string

func (list *fileList) String() string { return strings.Join(*list, ",") }

func (list *fileList) Set(value string) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("empty file path")
	}
	*list = append(*list, value)
	return nil
}

type stringList []string

func (list *stringList) String() string { return strings.Join(*list, ",") }

func (list *stringList) Set(value string) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("empty library ID")
	}
	*list = append(*list, strings.TrimSpace(value))
	return nil
}

func fatal(err error) {
	_, _ = fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
