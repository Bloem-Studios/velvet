package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/pgtest"
)

const fixtureLibrary = "0197aaaa-0000-7000-8000-000000000001"

func TestApplyApprovedOptions(t *testing.T) {
	opts, err := parseOptions([]string{"--library", fixtureLibrary, "--apply-approved", "a.json", "--apply-approved", "b.json",
		"--report-dir", "out", "--base-url", "https://velvet.example.test/"})
	if err != nil || len(opts.applyApproved) != 2 || opts.reportDir != "out" || opts.baseURL != "https://velvet.example.test" {
		t.Fatalf("options = %+v, %v", opts, err)
	}
	for name, args := range map[string][]string{
		"no library":          {"--apply-approved", "a.json", "--report-dir", "out"},
		"two libraries":       {"--library", "a", "--library", "b", "--apply-approved", "a.json", "--report-dir", "out"},
		"no report dir":       {"--library", "a", "--apply-approved", "a.json"},
		"report dir alone":    {"--library", "a", "--report-dir", "out"},
		"with the exact mode": {"--library", "a", "--apply-approved", "a.json", "--apply-repair-preview", "a.json", "--report-dir", "out"},
		"with a preview":      {"--library", "a", "--apply-approved", "a.json", "--repair-preview", "--report-dir", "out"},
		"with --apply":        {"--library", "a", "--apply-approved", "a.json", "--apply", "--report-dir", "out"},
		"with a summary":      {"--repair-summary", "a.json", "--apply-approved", "a.json", "--report-dir", "out"},
		"a bad base URL":      {"--library", "a", "--apply-approved", "a.json", "--report-dir", "out", "--base-url", "ftp://x"},
		"an empty file":       {"--library", "a", "--apply-approved", "", "--report-dir", "out"},
	} {
		if _, err := parseOptions(args); err == nil {
			t.Errorf("%s: %v parsed", name, args)
		}
	}
	// The exact apply keeps its options.
	if opts, err := parseOptions([]string{"--library", "a", "--apply-repair-preview", "a.json"}); err != nil || opts.applyRepair != "a.json" {
		t.Fatalf("--apply-repair-preview = %+v, %v", opts, err)
	}
}

// writePreview writes the fixture preview, changed by change, to a new file.
func writePreview(t *testing.T, change func(map[string]any)) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "repair-preview.json"))
	if err != nil {
		t.Fatal(err)
	}
	var preview map[string]any
	if err := json.Unmarshal(raw, &preview); err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(preview)
	}
	encoded, _ := json.Marshal(preview)
	path := filepath.Join(t.TempDir(), "approved.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The approved previews and the report directory are checked before any database is opened.
func TestPrepareApprovedApplyRefusesBeforeOpeningTheDatabase(t *testing.T) {
	valid := writePreview(t, nil)
	approvedOptions := func(library, dir string, files ...string) options {
		return options{libraries: stringList{library}, applyApproved: files, reportDir: dir}
	}
	run, err := prepareApprovedApply(approvedOptions(fixtureLibrary, filepath.Join(t.TempDir(), "new"), valid, valid))
	if err != nil || len(run.approved) != 2 || run.approved[0].Digest == "" {
		t.Fatalf("prepare = %+v, %v", run, err)
	}
	used := t.TempDir()
	if err := os.WriteFile(filepath.Join(used, heldBackPreviewFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	notDir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		opts options
		want string
	}{
		"version 4": {approvedOptions(fixtureLibrary, t.TempDir(), writePreview(t, func(p map[string]any) {
			p["version"] = 4
			p["surprise"] = true
		})), "version 4, not 5"},
		"edited": {approvedOptions(fixtureLibrary, t.TempDir(), valid, writePreview(t, func(p map[string]any) {
			p["actions"] = p["actions"].([]any)[1:]
		})), "does not match its digest"},
		"unknown field":        {approvedOptions(fixtureLibrary, t.TempDir(), writePreview(t, func(p map[string]any) { p["surprise"] = 1 })), "unknown field"},
		"another library":      {approvedOptions("other-library", t.TempDir(), valid), "belongs to another library"},
		"missing":              {approvedOptions(fixtureLibrary, t.TempDir(), filepath.Join(t.TempDir(), "gone.json")), "no such file"},
		"an earlier report":    {approvedOptions(fixtureLibrary, used, valid), "exists"},
		"report dir is a file": {approvedOptions(fixtureLibrary, notDir, valid), "not a directory"},
	} {
		if _, err := prepareApprovedApply(test.opts); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v, want an error with %q", name, err, test.want)
		}
	}
}

// The fixture preview's actions all have a substance key, so approving it approves each of them.
func TestTheFixturePreviewApprovesEachOfItsActions(t *testing.T) {
	preview, err := readApprovedPreview(writePreview(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	selection, err := storage.SelectApprovedPerformerRepairActions(preview, []storage.PerformerIdentityRepairPreview{preview})
	if err != nil || len(selection.Apply) != len(preview.Actions) {
		t.Fatalf("selection = %+v, %v", selection, err)
	}
}

func approvedReportFixture(t *testing.T, dir string) (approvedRun, approvedReport) {
	t.Helper()
	held, err := readRepairPreview(filepath.Join("testdata", "repair-preview.json"))
	if err != nil {
		t.Fatal(err)
	}
	result := storage.PerformerRepairApprovedResult{LibraryID: fixtureLibrary, ApprovedDigests: []string{"approved-digest"},
		FreshDigest: "fresh-digest", AppliedDigest: "applied-digest",
		Counts: storage.PerformerRepairApprovedCounts{Approved: 4, Fresh: 7, Matched: 4, Applied: 2, Dropped: 1, HeldBack: 5},
		Applied: []storage.PerformerRepairApprovedItem{
			{Index: 0, Kind: "rehome", Label: "Ana <b>Ash</b> -> Ana Ash", Approved: "approved-digest", EventIDs: []string{"event-1"}},
			{Index: 6, Kind: "stale_credit", Label: "Bea -> Bea", Approved: "approved-digest", EventIDs: []string{"event-2"}},
		},
		Dropped: []storage.PerformerRepairApprovedItem{{Index: 3, Kind: "scene_credit_fold", Label: "Cid -> Cid", Approved: "approved-digest"}},
		HeldBack: []storage.PerformerRepairApprovedItem{
			{Index: 1, Kind: "name_only_detach", Label: "Dee / Dee", Reason: storage.PerformerRepairNotApproved},
			{Index: 2, Kind: "name_only_detach", Label: "Eve / Eve", Reason: storage.PerformerRepairLinkedToHeldBack, BlockedBy: []int{1},
				Approved: "approved-digest"},
			{Index: 3, Kind: "name_only_detach", Label: "Fay / Fay", Reason: storage.PerformerRepairRehearsalFailed,
				Detail: "name-only detachment changed since preview", Approved: "approved-digest"},
			{Index: 4, Kind: "detach_stale_ids", Label: "Gil", Reason: storage.PerformerRepairLinkedToHeldBack, BlockedBy: []int{1, 3}},
			{Index: 5, Kind: "stale_credit", Label: "Hal -> Hal", Reason: storage.PerformerRepairDuplicateKey},
		},
		EventIDs: []string{"event-1", "event-2"}, HeldBackPreview: held}
	run := approvedRun{libraryID: fixtureLibrary, files: []string{"approved-preview.json"}, reportDir: dir,
		baseURL: "https://velvet.example.test"}
	report := approvedReport{PerformerRepairApprovedResult: result, ApprovedFiles: run.files,
		HeldBackFile: filepath.Join("report", heldBackPreviewFile), SummaryFile: filepath.Join("report", approvedSummaryFile),
		ProgressJournal: filepath.Join("report", progressJournalName(1)), EarlierJournals: []string{},
		CommitUnrecorded: []storage.PerformerRepairApprovedItem{}, Message: approvedMessage(result, nil)}
	return run, report
}

// A run writes its JSON report, a held-back preview the next review and apply read, and a
// Markdown summary, each created new.
func TestApprovedApplyWritesItsReport(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "report")
	run, report := approvedReportFixture(t, dir)
	if err := writeApprovedReport(run, report); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, approvedReportFile))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	counts, _ := decoded["counts"].(map[string]any)
	if decoded["heldBackPreview"] != report.HeldBackFile || counts["applied"] != 2.0 || counts["heldBack"] != 5.0 ||
		len(decoded["heldBack"].([]any)) != 5 || decoded["message"] != "applied 2 approved actions and held back 5 for the next review" {
		t.Fatalf("report = %s", raw)
	}
	held, err := readApprovedPreview(filepath.Join(dir, heldBackPreviewFile))
	if err != nil || held.Digest != report.HeldBackPreview.Digest || len(held.Actions) != len(report.HeldBackPreview.Actions) {
		t.Fatalf("held-back preview = %+v, %v", held, err)
	}
	if err := writeApprovedReport(run, report); err == nil {
		t.Fatal("a second run overwrote the report")
	}
}

// The summary of the fixture report; rerun with -update-repair-summary to accept a
// change.
func TestApprovedSummaryGolden(t *testing.T) {
	_, report := approvedReportFixture(t, "report")
	var out bytes.Buffer
	if err := renderApprovedSummary(&out, report, "https://velvet.example.test"); err != nil {
		t.Fatal(err)
	}
	document := out.String()
	path := filepath.Join("testdata", "approved-summary.golden.md")
	if *updateRepairSummary {
		if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if document != string(want) {
		t.Fatalf("summary differs from %s (rerun with -update-repair-summary to accept):\n%s", path, document)
	}
	for _, expected := range []string{"## Applied (2)", "## Approved but no longer planned (1)", "## Held back (5)",
		"--undo-repair-event", "--apply-approved", "(plan actions 2, 4)", "changed since preview",
		"# Performer identity repair review"} {
		if !strings.Contains(document, expected) {
			t.Errorf("the summary lacks %q", expected)
		}
	}
	if strings.Contains(document, "<b>") || strings.Contains(document, "--apply-repair-preview "+"'report") {
		t.Error("the summary has unescaped data or tells to apply the held-back preview exactly")
	}
}

func TestApprovedMessages(t *testing.T) {
	for want, counts := range map[string]storage.PerformerRepairApprovedCounts{
		"nothing applied: no action of the fresh plan was approved":                                {Fresh: 3, HeldBack: 3},
		"nothing applied: every approved action of the fresh plan is linked to a held-back action": {Fresh: 3, Matched: 2, HeldBack: 3},
		"applied all 3 actions of the fresh plan":                                                  {Fresh: 3, Matched: 3, Applied: 3},
		"applied all 2 actions of the fresh plan; 2 approved actions were applied by an earlier run that stopped, " +
			"as its progress journal records": {Approved: 4, Fresh: 2, Matched: 2, Applied: 2, AlreadyApplied: 2},
	} {
		if got := approvedMessage(storage.PerformerRepairApprovedResult{Counts: counts}, nil); got != want {
			t.Errorf("message = %q, want %q", got, want)
		}
	}
	// A stopped apply counts the committed actions, not the events.
	stopped := storage.PerformerRepairApprovedResult{Counts: storage.PerformerRepairApprovedCounts{Fresh: 102, Matched: 102,
		Applied: 100, HeldBack: 2}, EventIDs: make([]string, 140)}
	if got, want := approvedMessage(stopped, errors.New("batch failed")),
		"the approved apply stopped: 100 actions were committed, and 2 actions are held back for the next review"; got != want {
		t.Errorf("message = %q, want %q", got, want)
	}
}

// An action a stopped apply did not commit is listed as held back with the error that stopped it.
func TestApprovedSummaryShowsWhyAnApprovedActionWasNotApplied(t *testing.T) {
	_, report := approvedReportFixture(t, "report")
	report.Error = "apply the approved actions (2 of 3 committed): performer credit changed since preview"
	report.HeldBack = append(report.HeldBack, storage.PerformerRepairApprovedItem{Index: 7, Kind: "rehome", Label: "Ivy -> Ivy",
		Reason: storage.PerformerRepairApplyFailed, Approved: "approved-digest", Detail: report.Error})
	var out bytes.Buffer
	if err := renderApprovedSummary(&out, report, "https://velvet.example.test"); err != nil {
		t.Fatal(err)
	}
	// The error is data, escaped where it appears.
	escaped := `apply the approved actions \(2 of 3 committed\)\: performer credit changed since preview`
	for _, expected := range []string{"- Ivy → Ivy (`rehome`, plan action 8): approved, but not applied: the apply stopped before committing it: " +
		escaped + "\n", "- Stopped: " + escaped + "\n"} {
		if !strings.Contains(out.String(), expected) {
			t.Errorf("the summary lacks %q:\n%s", expected, out.String())
		}
	}
}

// An applied action whose linked group did not apply whole (a group larger than a batch, whose
// later batch failed) is named in the summary with the group's actions that were not applied, and
// the message and the summary's counts call it out.
func TestApprovedSummaryShowsAGroupThatDidNotApplyWhole(t *testing.T) {
	_, report := approvedReportFixture(t, "report")
	report.Error = "apply the approved actions (2 of 3 committed): performer credit changed since preview"
	report.Applied[1].Reason, report.Applied[1].GroupApplyFailed = storage.PerformerRepairGroupPartlyApplied, []int{7}
	report.HeldBack = append(report.HeldBack, storage.PerformerRepairApprovedItem{Index: 7, Kind: "stale_credit", Label: "Bea -> Bea",
		Reason: storage.PerformerRepairApplyFailed, Approved: "approved-digest", Detail: report.Error})
	report.Counts.PartlyApplied = 1
	report.Message = approvedMessage(report.PerformerRepairApprovedResult, errors.New(report.Error))
	if want := "the approved apply stopped: 2 actions were committed, and 5 actions are held back for the next review; " +
		"1 of the committed actions belongs to linked groups that did not apply whole"; report.Message != want {
		t.Errorf("message = %q, want %q", report.Message, want)
	}
	var out bytes.Buffer
	if err := renderApprovedSummary(&out, report, "https://velvet.example.test"); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		"- Partly applied groups: 1 applied action shares a linked group with an action that was not applied, so its group did not apply whole.",
		"- Bea → Bea (`stale_credit`, plan action 7): events `event-2`; its linked group did not apply whole: plan action 8 not applied\n",
	} {
		if !strings.Contains(out.String(), expected) {
			t.Errorf("the summary lacks %q:\n%s", expected, out.String())
		}
	}
}

// The whole run against a database: an approved preview of a library with nothing to repair is
// matched against a fresh plan with nothing in it, nothing is applied, and the run says so in its
// report files and its structured log.
func TestApprovedApplyRunsAgainstTheDatabaseAndAppliesNothingWhenNothingMatches(t *testing.T) {
	ctx := context.Background()
	dsn := pgtest.Empty(t)
	database, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	libraries, err := database.ListLibraries(ctx)
	if err != nil || len(libraries) == 0 {
		t.Fatalf("libraries = %+v, %v", libraries, err)
	}
	library := libraries[0].ID
	_ = database.Close()
	tool, err := storage.PerformerIdentityMaintenanceDSN(dsn, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	// A closed pool's sessions end a moment after it closes, and the tool runs alone.
	alone := func(work func(*storage.PerformerIdentityMaintenance) error) {
		t.Helper()
		var err error
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			var opened *storage.Database
			if opened, err = storage.OpenMetadataMaintenance(ctx, tool); err == nil {
				var maintenance *storage.PerformerIdentityMaintenance
				if maintenance, err = opened.BeginPerformerIdentityMaintenance(ctx); err == nil {
					err = work(maintenance)
					_ = maintenance.Close()
				}
				_ = opened.Close()
			}
			if err == nil || time.Now().After(deadline) {
				break
			}
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	var preview storage.PerformerIdentityRepairPreview
	alone(func(maintenance *storage.PerformerIdentityMaintenance) error {
		preview, err = maintenance.PreviewRepair(ctx, library)
		return err
	})
	path := filepath.Join(t.TempDir(), "approved.json")
	encoded, _ := json.Marshal(preview)
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "report")
	run, err := prepareApprovedApply(options{libraries: stringList{library}, applyApproved: fileList{path}, reportDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		logs.Reset()
		if _, err = runApprovedApply(ctx, dsn, run, slog.New(slog.NewJSONHandler(&logs, nil))); err == nil || time.Now().After(deadline) {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	var report approvedReport
	raw, err := os.ReadFile(filepath.Join(dir, approvedReportFile))
	if err != nil || json.Unmarshal(raw, &report) != nil {
		t.Fatalf("report %s: %v", raw, err)
	}
	if report.Message != "nothing applied: no action of the fresh plan was approved" || report.Counts.Applied != 0 ||
		report.AppliedDigest != "" || report.FreshDigest == "" {
		t.Fatalf("report = %s", raw)
	}
	if held, err := readApprovedPreview(filepath.Join(dir, heldBackPreviewFile)); err != nil || len(held.Actions) != 0 {
		t.Fatalf("held-back preview = %+v, %v", held, err)
	}
	if summary, err := os.ReadFile(filepath.Join(dir, approvedSummaryFile)); err != nil ||
		!strings.Contains(string(summary), "Nothing applied: no action of the fresh plan was approved.") {
		t.Fatalf("summary = %s, %v", summary, err)
	}
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	var last map[string]any
	for _, line := range lines {
		if err := json.Unmarshal([]byte(line), &last); err != nil {
			t.Fatalf("a log line is not structured: %q", line)
		}
	}
	if last["msg"] != report.Message || last["applied"] != 0.0 || last["heldBack"] != 0.0 ||
		last["progressJournal"] != report.ProgressJournal || filepath.Dir(report.ProgressJournal) != dir {
		t.Fatalf("last log line = %v", last)
	}
	// The run's journal starts and, with the report written, ends; a run that had to wait for Core's
	// sessions to end may have left journals of attempts that committed nothing before it.
	record, err := readProgressJournal(report.ProgressJournal)
	if err != nil || record.libraryID != library || !record.ended || len(record.committed) != 0 || len(record.unrecorded) != 0 {
		t.Fatalf("journal = %+v, %v", record, err)
	}
	if summary, _ := os.ReadFile(filepath.Join(dir, approvedSummaryFile)); !strings.Contains(string(summary), report.ProgressJournal) {
		t.Fatalf("the summary does not name the journal:\n%s", summary)
	}
}
