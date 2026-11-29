package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The progress journal. An approved apply commits batch by batch, and the report is
// written only at the end, so a run that stops before then would leave committed actions that no
// file names. Each run therefore appends, as it goes, to a journal of its own in the report
// directory, created new and synced after every line:
//
//   - a "start" line: the library, the approved files and their digests;
//   - for each batch, a "committing" line just before the batch commits and a "committed" line
//     right after, each with the batch's actions (fresh plan position, kind, label, substance
//     key, approved digest and event IDs) and the fresh and applied digests;
//   - an "end" line once the report is written, naming it.
//
// A "committing" line with no "committed" line after it is a batch whose commit's outcome the
// journal does not record: the run stopped in between, or the commit failed. The first run's
// journal is approved-repair-progress.jsonl; a run in a directory that already holds one (an
// earlier run that stopped before writing its report) takes the next free number,
// approved-repair-progress-2.jsonl and so on, and reads the earlier ones first.
const (
	progressJournalPrefix = "approved-repair-progress"
	progressJournalSuffix = ".jsonl"
)

const (
	journalStart      = "start"
	journalCommitting = "committing"
	journalCommitted  = "committed"
	journalEnd        = "end"
)

// journalLine is one line of a progress journal.
type journalLine struct {
	Type            string                                `json:"type"`
	Time            string                                `json:"time"`
	LibraryID       string                                `json:"libraryId,omitempty"`
	ApprovedFiles   []string                              `json:"approvedFiles,omitempty"`
	ApprovedDigests []string                              `json:"approvedDigests,omitempty"`
	FreshDigest     string                                `json:"freshDigest,omitempty"`
	AppliedDigest   string                                `json:"appliedDigest,omitempty"`
	Actions         []storage.PerformerRepairApprovedItem `json:"actions,omitempty"`
	Message         string                                `json:"message,omitempty"`
	Report          string                                `json:"report,omitempty"`
}

// progressJournal is the journal a run appends to.
type progressJournal struct {
	path string
	file *os.File
	now  func() time.Time
}

// createProgressJournal creates the run's journal, under the first free name, and writes and
// syncs its start line and the directory entry.
func createProgressJournal(run approvedRun, now func() time.Time) (*progressJournal, error) {
	if err := os.MkdirAll(run.reportDir, approvedReportDirMod); err != nil {
		return nil, err
	}
	journal := &progressJournal{now: now}
	for n := 1; ; n++ {
		journal.path = filepath.Join(run.reportDir, progressJournalName(n))
		file, err := os.OpenFile(journal.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, approvedFileMode)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		journal.file = file
		break
	}
	digests := make([]string, 0, len(run.approved))
	for _, preview := range run.approved {
		digests = append(digests, preview.Digest)
	}
	if err := journal.append(journalLine{Type: journalStart, LibraryID: run.libraryID, ApprovedFiles: run.files,
		ApprovedDigests: digests}); err != nil {
		_ = journal.file.Close()
		return nil, err
	}
	if err := syncDir(run.reportDir); err != nil {
		_ = journal.file.Close()
		return nil, err
	}
	return journal, nil
}

func progressJournalName(n int) string {
	if n == 1 {
		return progressJournalPrefix + progressJournalSuffix
	}
	return progressJournalPrefix + "-" + strconv.Itoa(n) + progressJournalSuffix
}

// append writes one line and syncs it to disk before returning.
func (journal *progressJournal) append(line journalLine) error {
	line.Time = journal.now().UTC().Format(time.RFC3339Nano)
	encoded, err := json.Marshal(line)
	if err != nil {
		return err
	}
	if _, err := journal.file.Write(append(encoded, '\n')); err != nil {
		return err
	}
	return journal.file.Sync()
}

// progress records a batch about to commit or committed (storage.PerformerRepairApprovedOptions).
func (journal *progressJournal) progress(batch storage.PerformerRepairBatchProgress) error {
	kind := journalCommitting
	if batch.Committed {
		kind = journalCommitted
	}
	return journal.append(journalLine{Type: kind, FreshDigest: batch.FreshDigest, AppliedDigest: batch.AppliedDigest,
		Actions: batch.Actions})
}

// finish writes the end line, naming the report when one was written.
func (journal *progressJournal) finish(message, report string) error {
	return journal.append(journalLine{Type: journalEnd, Message: message, Report: report})
}

func (journal *progressJournal) Close() error { return journal.file.Close() }

func syncDir(dir string) error {
	handle, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = handle.Close() }()
	return handle.Sync()
}

// journalRecord is what a journal records: the actions whose batch committed, and those of a batch
// about to commit with no record of whether it did.
type journalRecord struct {
	libraryID       string
	approvedDigests []string
	committed       []storage.PerformerRepairApprovedItem
	unrecorded      []storage.PerformerRepairApprovedItem
	ended           bool
}

// readProgressJournal reads a journal. A last line cut short (a run that stopped while writing
// it) is not counted: a cut "committing" line was written before its batch committed, and a cut
// "committed" line leaves its batch's "committing" line without one, so its actions are
// unrecorded. Any other line that does not read is an error.
func readProgressJournal(path string) (journalRecord, error) {
	var record journalRecord
	raw, err := os.ReadFile(path)
	if err != nil {
		return record, err
	}
	lines := bytes.Split(raw, []byte("\n"))
	pending := map[string][]storage.PerformerRepairApprovedItem{}
	var order []string
	batchKey := func(line journalLine) string {
		positions := make([]string, 0, len(line.Actions))
		for _, item := range line.Actions {
			positions = append(positions, strconv.Itoa(item.Index))
		}
		return line.AppliedDigest + "/" + strings.Join(positions, ",")
	}
	for number, text := range lines {
		if len(bytes.TrimSpace(text)) == 0 {
			continue
		}
		var line journalLine
		if err := json.Unmarshal(text, &line); err != nil {
			if number == len(lines)-1 {
				break // cut short: the file does not end with its newline
			}
			return record, fmt.Errorf("%s line %d: %w", path, number+1, err)
		}
		switch line.Type {
		case journalStart:
			if number != 0 {
				return record, fmt.Errorf("%s line %d: a second start line", path, number+1)
			}
			record.libraryID = line.LibraryID
			record.approvedDigests = line.ApprovedDigests
		case journalCommitting:
			key := batchKey(line)
			if _, ok := pending[key]; !ok {
				order = append(order, key)
			}
			pending[key] = line.Actions
		case journalCommitted:
			delete(pending, batchKey(line))
			record.committed = append(record.committed, line.Actions...)
		case journalEnd:
			record.ended = true
		default:
			return record, fmt.Errorf("%s line %d: unknown line type %q", path, number+1, line.Type)
		}
		if number == 0 && line.Type != journalStart {
			return record, fmt.Errorf("%s does not start with a start line", path)
		}
	}
	// A run that stopped while writing its start line committed nothing: it writes the line before
	// it plans.
	if record.libraryID == "" && (len(record.committed) > 0 || len(pending) > 0) {
		return record, fmt.Errorf("%s has no start line", path)
	}
	for _, key := range order {
		record.unrecorded = append(record.unrecorded, pending[key]...)
	}
	return record, nil
}

// journalPaths lists the progress journals in dir in the order they were made. The numbers must
// run without a gap from the first: a missing one would hide the journals after it, so it is an
// error rather than the end of the list.
func journalPaths(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	numbers := map[int]bool{}
	highest := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, progressJournalPrefix) || !strings.HasSuffix(name, progressJournalSuffix) {
			continue
		}
		middle := strings.TrimSuffix(strings.TrimPrefix(name, progressJournalPrefix), progressJournalSuffix)
		n := 1
		if middle != "" {
			parsed, err := strconv.Atoi(strings.TrimPrefix(middle, "-"))
			if !strings.HasPrefix(middle, "-") || err != nil || parsed < 2 || progressJournalName(parsed) != name {
				return nil, fmt.Errorf("%s looks like a progress journal but is not named as one: move it out of the report directory",
					filepath.Join(dir, name))
			}
			n = parsed
		}
		numbers[n] = true
		highest = max(highest, n)
	}
	paths := make([]string, 0, highest)
	for n := 1; n <= highest; n++ {
		path := filepath.Join(dir, progressJournalName(n))
		if !numbers[n] {
			return nil, fmt.Errorf("%s is missing but a later progress journal exists: restore it, since the later journals "+
				"cannot be trusted to name everything committed without it", path)
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// unfinishedJournals are the journals in dir with no end line: their run stopped before it
// finished its report, so the journal, not any report beside it, is the record of what committed.
func unfinishedJournals(dir string) ([]string, error) {
	paths, err := journalPaths(dir)
	if err != nil {
		return nil, err
	}
	var unfinished []string
	for _, path := range paths {
		record, err := readProgressJournal(path)
		if err != nil {
			return nil, err
		}
		if !record.ended {
			unfinished = append(unfinished, path)
		}
	}
	return unfinished, nil
}

// earlierJournals reads the journals earlier runs left in the report directory, in the order they
// were made, other than except (this run's own). It refuses a journal of another library, and one
// of other approved previews: its committed actions would not be ones this run's approvals name,
// so they would go unreported. Their actions are what the run reports approved actions the fresh
// plan no longer has against (storage.PerformerRepairApprovedOptions.Earlier).
func earlierJournals(dir, libraryID string, approvedDigests []string, except string) ([]string, []storage.PerformerRepairApprovedItem, error) {
	all, err := journalPaths(dir)
	if err != nil {
		return nil, nil, err
	}
	want := slices.Sorted(slices.Values(approvedDigests))
	var paths []string
	var items []storage.PerformerRepairApprovedItem
	for _, path := range all {
		if path == except {
			continue
		}
		record, err := readProgressJournal(path)
		if err != nil {
			return nil, nil, err
		}
		if record.libraryID != libraryID && record.libraryID != "" {
			return nil, nil, fmt.Errorf("%s is another library's progress journal: give --report-dir this library's directory", path)
		}
		if record.libraryID != "" && !slices.Equal(slices.Sorted(slices.Values(record.approvedDigests)), want) {
			return nil, nil, fmt.Errorf("%s is a run of other approved previews: rerun with the same --apply-approved files, "+
				"or give --report-dir a new directory and check that journal for what its run committed", path)
		}
		paths = append(paths, path)
		for _, item := range record.unrecorded {
			item.Reason, item.Journal = storage.PerformerRepairCommitUnrecorded, path
			items = append(items, item)
		}
		for _, item := range record.committed {
			item.Reason, item.Journal = storage.PerformerRepairAlreadyApplied, path
			items = append(items, item)
		}
	}
	return paths, items, nil
}

// checkJournalAgainstReport reads the run's journal back and checks that the actions it records
// as committed are exactly the report's applied actions, with the same events. An applied action
// the journal does not have must have no events: a batch an earlier run of the same actions
// committed, which the checkpoint reports.
func checkJournalAgainstReport(path string, result storage.PerformerRepairApprovedResult) error {
	record, err := readProgressJournal(path)
	if err != nil {
		return err
	}
	journaled := map[int][]string{}
	for _, item := range record.committed {
		journaled[item.Index] = item.EventIDs
	}
	for _, item := range result.Applied {
		events, ok := journaled[item.Index]
		switch {
		case ok && !slices.Equal(events, item.EventIDs):
			return fmt.Errorf("the progress journal %s records plan action %d with events %v, the report with %v", path,
				item.Index+1, events, item.EventIDs)
		case !ok && len(item.EventIDs) > 0:
			return fmt.Errorf("the progress journal %s does not record plan action %d as committed", path, item.Index+1)
		}
		delete(journaled, item.Index)
	}
	for index := range journaled {
		return fmt.Errorf("the progress journal %s records plan action %d as committed, the report does not", path, index+1)
	}
	return nil
}

// unrecordedCommits are the actions of the run's batch whose commit the journal does not record
// as finished, when the report does not have them as applied: the commit failed or its outcome is
// unknown.
func unrecordedCommits(path string, result storage.PerformerRepairApprovedResult) ([]storage.PerformerRepairApprovedItem, error) {
	record, err := readProgressJournal(path)
	if err != nil {
		return nil, err
	}
	applied := map[int]bool{}
	for _, item := range result.Applied {
		applied[item.Index] = true
	}
	out := []storage.PerformerRepairApprovedItem{}
	for _, item := range record.unrecorded {
		if !applied[item.Index] {
			item.Reason = storage.PerformerRepairCommitUnrecorded
			out = append(out, item)
		}
	}
	return out, nil
}
