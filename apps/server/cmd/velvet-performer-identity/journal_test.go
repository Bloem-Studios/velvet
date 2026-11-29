package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func journalClock() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) }

func journalBatch(committed bool, positions ...int) storage.PerformerRepairBatchProgress {
	batch := storage.PerformerRepairBatchProgress{Committed: committed, FreshDigest: "fresh", AppliedDigest: "applied"}
	for _, position := range positions {
		batch.Actions = append(batch.Actions, storage.PerformerRepairApprovedItem{Index: position, Kind: "stale_credit",
			Label: "Ana -> Ana", Key: "key-" + string(rune('a'+position)), Approved: "approved",
			EventIDs: []string{"event-" + string(rune('a'+position))}})
	}
	return batch
}

// A run killed after its first batch committed and while its second was committing, in the middle
// of writing that batch's committed line. Its journal is in the report directory,
// one synced JSON line each, and is the record of what committed: the first batch's actions with
// their events. The second batch has a committing line and no committed line: whether it committed
// is not recorded. A rerun in the same directory reads the journal, reports what it records
// against the approved actions the fresh plan no longer has, and writes a journal of its own.
func TestTheProgressJournalOfAKilledRunIsReadByTheRerun(t *testing.T) {
	approved := writePreview(t, nil)
	dir := filepath.Join(t.TempDir(), "report")
	run, err := prepareApprovedApply(options{libraries: stringList{fixtureLibrary}, applyApproved: fileList{approved}, reportDir: dir})
	if err != nil || len(run.earlier) != 0 {
		t.Fatalf("prepare = %+v, %v", run, err)
	}
	journal, err := createProgressJournal(run, journalClock)
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(dir, "approved-repair-progress.jsonl")
	if journal.path != first {
		t.Fatalf("journal = %s", journal.path)
	}
	for _, batch := range []storage.PerformerRepairBatchProgress{journalBatch(false, 0, 1), journalBatch(true, 0, 1),
		journalBatch(false, 2)} {
		if err := journal.progress(batch); err != nil {
			t.Fatal(err)
		}
	}
	// Killed while writing the second batch's committed line.
	if _, err := journal.file.WriteString(`{"type":"committed","time":"2026-11-27T12:00:00Z","actions":[{"ind`); err != nil {
		t.Fatal(err)
	}
	_ = journal.Close()

	raw, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	var types []string
	for _, line := range lines[:len(lines)-1] {
		var decoded journalLine
		if err := json.Unmarshal([]byte(line), &decoded); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		types = append(types, decoded.Type)
	}
	if !slices.Equal(types, []string{journalStart, journalCommitting, journalCommitted, journalCommitting}) {
		t.Fatalf("journal lines %v:\n%s", types, raw)
	}
	if info, err := os.Stat(first); err != nil || info.Mode().Perm() != approvedFileMode {
		t.Fatalf("journal mode = %v, %v", info, err)
	}

	rerun, err := prepareApprovedApply(options{libraries: stringList{fixtureLibrary}, applyApproved: fileList{approved}, reportDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rerun.earlierJournals, []string{first}) {
		t.Fatalf("earlier journals = %v", rerun.earlierJournals)
	}
	got := map[string]storage.PerformerRepairApprovedItem{}
	for _, item := range rerun.earlier {
		got[item.Key] = item
	}
	for key, want := range map[string]string{"key-a": storage.PerformerRepairAlreadyApplied, "key-b": storage.PerformerRepairAlreadyApplied,
		"key-c": storage.PerformerRepairCommitUnrecorded} {
		item := got[key]
		if item.Reason != want || item.Journal != first || len(item.EventIDs) != 1 || item.EventIDs[0] != "event-"+key[4:] {
			t.Errorf("%s: %+v, want %s", key, item, want)
		}
	}
	if len(rerun.earlier) != 3 {
		t.Fatalf("earlier = %+v", rerun.earlier)
	}
	second, err := createProgressJournal(rerun, journalClock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	if second.path != filepath.Join(dir, "approved-repair-progress-2.jsonl") {
		t.Fatalf("the rerun's journal = %s", second.path)
	}
}

// A journal of another library, or one that does not read before its last line, is refused before
// the database is opened; a journal cut short while its start line was written committed nothing.
func TestARerunRefusesAJournalItCannotTrust(t *testing.T) {
	approved := writePreview(t, nil)
	prepare := func(content string) error {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, progressJournalName(1)), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := prepareApprovedApply(options{libraries: stringList{fixtureLibrary}, applyApproved: fileList{approved}, reportDir: dir})
		return err
	}
	preview, err := readApprovedPreview(approved)
	if err != nil {
		t.Fatal(err)
	}
	start := `{"type":"start","time":"t","libraryId":"` + fixtureLibrary + `","approvedDigests":["` + preview.Digest + `"]}` + "\n"
	for name, test := range map[string]struct {
		content, want string
	}{
		"another library": {`{"type":"start","time":"t","libraryId":"other"}` + "\n", "another library's progress journal"},
		"other approved previews": {`{"type":"start","time":"t","libraryId":"` + fixtureLibrary +
			`","approvedDigests":["another"]}` + "\n", "a run of other approved previews"},
		"a broken middle line":  {start + "{broken\n" + `{"type":"end","time":"t"}` + "\n", "line 2"},
		"an unknown line":       {start + `{"type":"surprise","time":"t"}` + "\n", "unknown line type"},
		"no start line":         {`{"type":"committed","time":"t","actions":[{"index":0,"key":"k"}]}` + "\n", "start line"},
		"a second start line":   {start + start, "a second start line"},
		"cut in its start line": {`{"type":"sta`, ""},
		"a start line only":     {start, ""},
	} {
		err := prepare(test.content)
		if test.want == "" && err != nil || test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
			t.Errorf("%s: %v, want %q", name, err, test.want)
		}
	}
	// A gap in the journal numbers is refused: the journals after it cannot be trusted alone.
	gap := t.TempDir()
	for _, n := range []int{1, 3} {
		if err := os.WriteFile(filepath.Join(gap, progressJournalName(n)), []byte(start), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := prepareApprovedApply(options{libraries: stringList{fixtureLibrary}, applyApproved: fileList{approved},
		reportDir: gap}); err == nil || !strings.Contains(err.Error(), progressJournalName(2)+" is missing") {
		t.Fatalf("a gap in the journal numbers: %v", err)
	}
	// A report beside a journal with no end line names that journal instead of sending the
	// operator to a new directory.
	stopped := t.TempDir()
	for _, name := range []string{progressJournalName(1), approvedReportFile} {
		if err := os.WriteFile(filepath.Join(stopped, name), []byte(start), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := prepareApprovedApply(options{libraries: stringList{fixtureLibrary}, applyApproved: fileList{approved},
		reportDir: stopped}); err == nil || !strings.Contains(err.Error(), "did not finish") ||
		!strings.Contains(err.Error(), progressJournalName(1)) {
		t.Fatalf("a report left by a run that stopped: %v", err)
	}
	// A directory holding a finished run's report is still refused, journal or not.
	dir := t.TempDir()
	finished := start + `{"type":"end","time":"t"}` + "\n"
	for _, name := range []string{progressJournalName(1), approvedReportFile} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(finished), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := prepareApprovedApply(options{libraries: stringList{fixtureLibrary}, applyApproved: fileList{approved},
		reportDir: dir}); err == nil || !strings.Contains(err.Error(), "exists") || strings.Contains(err.Error(), "did not finish") {
		t.Fatalf("prepare = %v", err)
	}
}

// The run reads its journal back before it writes the report: the report's applied actions must
// be what the journal records as committed, with the same events, and a batch whose commit the
// journal does not record is named.
func TestTheReportIsCheckedAgainstTheJournal(t *testing.T) {
	dir := t.TempDir()
	run := approvedRun{libraryID: fixtureLibrary, reportDir: dir}
	journal, err := createProgressJournal(run, journalClock)
	if err != nil {
		t.Fatal(err)
	}
	for _, batch := range []storage.PerformerRepairBatchProgress{journalBatch(false, 0, 1), journalBatch(true, 0, 1),
		journalBatch(false, 2)} {
		if err := journal.progress(batch); err != nil {
			t.Fatal(err)
		}
	}
	_ = journal.Close()
	applied := func(items ...storage.PerformerRepairApprovedItem) storage.PerformerRepairApprovedResult {
		return storage.PerformerRepairApprovedResult{Applied: items}
	}
	a, b := journalBatch(true, 0).Actions[0], journalBatch(true, 1).Actions[0]
	if err := checkJournalAgainstReport(journal.path, applied(a, b)); err != nil {
		t.Fatal(err)
	}
	// An action a checkpoint of an earlier run reports, with no events, is not in this journal.
	if err := checkJournalAgainstReport(journal.path, applied(a, b, storage.PerformerRepairApprovedItem{Index: 9})); err != nil {
		t.Fatal(err)
	}
	otherEvents := b
	otherEvents.EventIDs = []string{"event-other"}
	unjournaled := storage.PerformerRepairApprovedItem{Index: 2, EventIDs: []string{"event-c"}}
	for name, result := range map[string]storage.PerformerRepairApprovedResult{
		"an action missing from the report": applied(a),
		"other events":                      applied(a, otherEvents),
		"an action the journal lacks":       applied(a, b, unjournaled),
	} {
		if err := checkJournalAgainstReport(journal.path, result); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	unrecorded, err := unrecordedCommits(journal.path, applied(a, b))
	if err != nil || len(unrecorded) != 1 || unrecorded[0].Index != 2 || unrecorded[0].Reason != storage.PerformerRepairCommitUnrecorded ||
		!slices.Equal(unrecorded[0].EventIDs, []string{"event-c"}) {
		t.Fatalf("unrecorded = %+v, %v", unrecorded, err)
	}
}

// The summary names the run's journal, the earlier journals it read, the actions an earlier run
// applied with their events, a commit the journal does not record, and a dropped action an earlier
// run was committing.
func TestApprovedSummaryShowsTheJournalAndWhatEarlierRunsCommitted(t *testing.T) {
	_, report := approvedReportFixture(t, "report")
	report.EarlierJournals = []string{"report/approved-repair-progress.jsonl"}
	report.ProgressJournal = "report/approved-repair-progress-2.jsonl"
	report.AlreadyApplied = []storage.PerformerRepairApprovedItem{{Index: 8, Kind: "rehome", Label: "Jo -> Jo", Approved: "approved-digest",
		Reason: storage.PerformerRepairAlreadyApplied, EventIDs: []string{"event-9"}, Journal: "report/approved-repair-progress.jsonl"}}
	report.Counts.AlreadyApplied = 1
	report.Dropped = append(report.Dropped, storage.PerformerRepairApprovedItem{Index: 9, Kind: "stale_credit", Label: "Kit -> Kit",
		Approved: "approved-digest", Reason: storage.PerformerRepairCommitUnrecorded, EventIDs: []string{"event-10"},
		Journal: "report/approved-repair-progress.jsonl"})
	report.CommitUnrecorded = []storage.PerformerRepairApprovedItem{{Index: 6, Kind: "stale_credit", Label: "Bea -> Bea",
		EventIDs: []string{"event-7"}}}
	report.Message = approvedMessage(report.PerformerRepairApprovedResult, nil)
	var out bytes.Buffer
	if err := renderApprovedSummary(&out, report, "https://velvet.example.test"); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		"; 1 approved action was applied by an earlier run that stopped, as its progress journal records.\n",
		"- Progress journal: `report/approved-repair-progress-2.jsonl`, each batch as it committed",
		"- Earlier run's progress journal, read: `report/approved-repair-progress.jsonl`\n",
		"- Applied by an earlier run that stopped: 1\n",
		"## Applied by an earlier run that stopped (1)\n",
		"- Jo → Jo (`rehome`, action 9 of the approved preview `approved-digest`): events `event-9`, in `report/approved-repair-progress.jsonl`\n",
		"## Commit not recorded (1)\n",
		"- Bea → Bea (`stale_credit`, plan action 7): events `event-7`\n",
		"- Kit → Kit (`stale_credit`, action 10 of the approved preview `approved-digest`): an earlier run was committing it when it " +
			"stopped, and `report/approved-repair-progress.jsonl` does not record whether the commit finished; check for events `event-10`\n",
	} {
		if !strings.Contains(out.String(), expected) {
			t.Errorf("the summary lacks %q:\n%s", expected, out.String())
		}
	}
	// With an earlier journal read, the dropped section does not ask to look for one.
	if strings.Contains(out.String(), "in another directory") {
		t.Error("the summary asks for an earlier journal it read")
	}
}
