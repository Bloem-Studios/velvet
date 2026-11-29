package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/fingerprint"
)

// observer reads the server's database through its own connection, which
// the write counter never sees; its statements are never counted as writes.
type observer struct {
	db *sql.DB
}

func (o *observer) bind(query string) string {
	var builder strings.Builder
	index := 0
	for _, char := range query {
		if char == '?' {
			index++
			builder.WriteString("$" + strconv.Itoa(index))
			continue
		}
		builder.WriteRune(char)
	}
	return builder.String()
}

func parseStamp(value sql.NullString) time.Time {
	if !value.Valid || value.String == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, value.String)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

type scanStatus struct {
	ID          string    `json:"id"`
	Status      string    `json:"status"`
	Observed    int64     `json:"observedFiles"`
	Hashed      int64     `json:"hashedFiles"`
	New         int64     `json:"newFiles"`
	Changed     int64     `json:"changedFiles"`
	Unchanged   int64     `json:"unchangedFiles"`
	Missing     int64     `json:"missingFiles"`
	Failed      int64     `json:"failedFiles"`
	BytesHashed int64     `json:"bytesHashed"`
	CreatedAt   time.Time `json:"createdAt"`
	StartedAt   time.Time `json:"startedAt"`
	CompletedAt time.Time `json:"completedAt"`
}

func (s scanStatus) wall() time.Duration { return s.CompletedAt.Sub(s.CreatedAt) }

func (o *observer) scan(ctx context.Context, id string) (scanStatus, error) {
	var status scanStatus
	var created, started, completed sql.NullString
	err := o.db.QueryRowContext(ctx, o.bind(`SELECT id,status,observed_files,hashed_files,new_files,changed_files,
		unchanged_files,missing_files,failed_files,bytes_hashed,created_at,started_at,completed_at FROM scan_jobs WHERE id=?`), id).
		Scan(&status.ID, &status.Status, &status.Observed, &status.Hashed, &status.New, &status.Changed, &status.Unchanged,
			&status.Missing, &status.Failed, &status.BytesHashed, &created, &started, &completed)
	status.CreatedAt, status.StartedAt, status.CompletedAt = parseStamp(created), parseStamp(started), parseStamp(completed)
	return status, err
}

// activeWork counts unfinished jobs by kind; generated-asset jobs are keyed
// by their asset type. Inspections are pipeline work without a job row.
func (o *observer) activeWork(ctx context.Context) (map[string]int64, error) {
	rows, err := o.db.QueryContext(ctx, `SELECT j.job_type,
			COALESCE((SELECT MIN(a.asset_type) FROM generated_assets a WHERE a.job_id=j.id),''), j.status, COUNT(*)
		FROM operational_jobs j WHERE j.status IN ('queued','running','cancelling') GROUP BY 1,2,3`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	work := map[string]int64{}
	for rows.Next() {
		var jobType, assetType, status string
		var count int64
		if err := rows.Scan(&jobType, &assetType, &status, &count); err != nil {
			return nil, err
		}
		kind := jobType
		if assetType != "" {
			kind = assetType
		}
		work[kind+" "+status] += count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var pending, running int64
	if err := o.db.QueryRowContext(ctx, `SELECT
			COALESCE(SUM(CASE WHEN status='pending' THEN 1 ELSE 0 END),0),
			COALESCE(SUM(CASE WHEN status='running' THEN 1 ELSE 0 END),0) FROM media_inspections`).Scan(&pending, &running); err != nil {
		return nil, err
	}
	if pending > 0 {
		work["inspection queued"] = pending
	}
	if running > 0 {
		work["inspection running"] = running
	}
	return work, nil
}

// pendingWork totals unfinished work. The harness configures no metadata
// providers or extensions, so every job is scan pipeline work.
func pendingWork(work map[string]int64) int64 {
	var total int64
	for _, count := range work {
		total += count
	}
	return total
}

type videoState struct {
	Path        string
	BlobID      string
	SHA256      string
	Size        int64
	PHash       string
	OSHash      string
	PHashStored time.Time
	Inspected   time.Time
	InspectFrom time.Time
	PHashFailed bool
}

// videos reports every available video location in the library with its
// blob, stored fingerprints and inspection state.
func (o *observer) videos(ctx context.Context, libraryID string) (map[string]*videoState, error) {
	rows, err := o.db.QueryContext(ctx, o.bind(`SELECT fl.relative_path, fl.blob_id, b.sha256, b.size_bytes,
			i.started_at, i.inspected_at
		FROM file_locations fl JOIN media_blobs b ON b.id=fl.blob_id
		LEFT JOIN media_inspections i ON i.blob_id=fl.blob_id
		WHERE fl.library_id=? AND fl.available=? AND fl.relative_path LIKE ?`), libraryID, true, "%.mp4")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := map[string]*videoState{}
	byBlob := map[string][]*videoState{}
	for rows.Next() {
		state := &videoState{}
		var started, inspected sql.NullString
		if err := rows.Scan(&state.Path, &state.BlobID, &state.SHA256, &state.Size, &started, &inspected); err != nil {
			return nil, err
		}
		state.InspectFrom, state.Inspected = parseStamp(started), parseStamp(inspected)
		states[state.Path] = state
		byBlob[state.BlobID] = append(byBlob[state.BlobID], state)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	prints, err := o.db.QueryContext(ctx, `SELECT blob_id, algorithm, fingerprint_value, observed_at FROM media_fingerprints`)
	if err != nil {
		return nil, err
	}
	defer prints.Close()
	for prints.Next() {
		var blob, algorithm, value string
		var observed sql.NullString
		if err := prints.Scan(&blob, &algorithm, &value, &observed); err != nil {
			return nil, err
		}
		for _, state := range byBlob[blob] {
			switch algorithm {
			case "phash":
				state.PHash, state.PHashStored = value, parseStamp(observed)
			case "oshash":
				state.OSHash = value
			}
		}
	}
	if err := prints.Err(); err != nil {
		return nil, err
	}
	failed, err := o.db.QueryContext(ctx, o.bind(`SELECT blob_id FROM generated_assets WHERE asset_type=? AND status=?`),
		"perceptual_fingerprint", "failed")
	if err != nil {
		return nil, err
	}
	defer failed.Close()
	for failed.Next() {
		var blob string
		if err := failed.Scan(&blob); err != nil {
			return nil, err
		}
		for _, state := range byBlob[blob] {
			state.PHashFailed = state.PHash == ""
		}
	}
	return states, failed.Err()
}

type phashAttempt struct {
	BlobID      string
	Executor    string
	Status      string
	AssetQueued time.Time
	JobStarted  time.Time
	Started     time.Time
	Completed   time.Time
}

func (o *observer) phashAttempts(ctx context.Context) ([]phashAttempt, error) {
	rows, err := o.db.QueryContext(ctx, o.bind(`SELECT a.blob_id, t.executor, t.status, a.created_at, j.started_at,
			t.started_at, t.completed_at
		FROM generated_asset_attempts t JOIN generated_assets a ON a.id=t.asset_id
		LEFT JOIN operational_jobs j ON j.id=t.job_id
		WHERE a.asset_type=? ORDER BY t.started_at`), "perceptual_fingerprint")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var attempts []phashAttempt
	for rows.Next() {
		var attempt phashAttempt
		var queued, jobStarted, started, completed sql.NullString
		if err := rows.Scan(&attempt.BlobID, &attempt.Executor, &attempt.Status, &queued, &jobStarted, &started, &completed); err != nil {
			return nil, err
		}
		attempt.AssetQueued, attempt.JobStarted = parseStamp(queued), parseStamp(jobStarted)
		attempt.Started, attempt.Completed = parseStamp(started), parseStamp(completed)
		attempts = append(attempts, attempt)
	}
	return attempts, rows.Err()
}

// fingerprintDigest hashes every stored fingerprint keyed by path, so two
// runs over the same fixtures must produce the same digest. Any change to a
// stored pHash, OSHash, MD5 or SHA-256 value or version changes it.
func (o *observer) fingerprintDigest(ctx context.Context, libraryID string) (string, int, error) {
	rows, err := o.db.QueryContext(ctx, o.bind(`SELECT fl.relative_path, 'sha256', 'velvet-blob', b.sha256
		FROM file_locations fl JOIN media_blobs b ON b.id=fl.blob_id WHERE fl.library_id=? AND fl.available=?
		UNION ALL
		SELECT fl.relative_path, f.algorithm, f.algorithm_version, f.fingerprint_value
		FROM file_locations fl JOIN media_fingerprints f ON f.blob_id=fl.blob_id WHERE fl.library_id=? AND fl.available=?`),
		libraryID, true, libraryID, true)
	if err != nil {
		return "", 0, err
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var path, algorithm, version, value string
		if err := rows.Scan(&path, &algorithm, &version, &value); err != nil {
			return "", 0, err
		}
		lines = append(lines, path+"\t"+algorithm+"\t"+version+"\t"+value)
	}
	if err := rows.Err(); err != nil {
		return "", 0, err
	}
	sort.Strings(lines)
	digest := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(digest[:]), len(lines), nil
}

func (o *observer) processingMode(ctx context.Context) string {
	var raw string
	err := o.db.QueryRowContext(ctx, o.bind(`SELECT value FROM server_settings WHERE key=?`), "background-processing.v1").Scan(&raw)
	if err != nil {
		return "standard (default)"
	}
	if strings.Contains(raw, `"paused":true`) {
		return raw
	}
	for _, mode := range []string{"low", "standard", "high"} {
		if strings.Contains(raw, `"`+mode+`"`) {
			return mode
		}
	}
	return raw
}

// sample is one observation of the running server.
type sample struct {
	At         time.Time
	Goroutines int
	Work       map[string]int64
}

type sampler struct {
	mutex   sync.Mutex
	samples []sample
	stop    func()
	done    chan struct{}
}

func startSampler(ctx context.Context, o *observer, interval time.Duration) *sampler {
	ctx, cancel := context.WithCancel(ctx)
	s := &sampler{stop: cancel, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			work, err := o.activeWork(ctx)
			if err == nil {
				s.mutex.Lock()
				s.samples = append(s.samples, sample{At: time.Now(), Goroutines: runtime.NumGoroutine(), Work: work})
				s.mutex.Unlock()
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return s
}

func (s *sampler) close() {
	s.stop()
	<-s.done
}

func (s *sampler) window(from, to time.Time) []sample {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	var result []sample
	for _, observation := range s.samples {
		if !observation.At.Before(from) && !observation.At.After(to) {
			result = append(result, observation)
		}
	}
	return result
}

// peaks returns the largest running count per kind and the goroutine peak.
func peaks(samples []sample) (map[string]int, int) {
	running := map[string]int{}
	goroutines := 0
	for _, observation := range samples {
		goroutines = max(goroutines, observation.Goroutines)
		for key, count := range observation.Work {
			if kind, found := strings.CutSuffix(key, " running"); found {
				running[kind] = max(running[kind], int(count))
			}
		}
	}
	return running, goroutines
}

// interval is one span of activity, a process launch or a pHash attempt.
type interval struct {
	Kind       string
	Start, End time.Time
}

// peakOverlap is the largest number of intervals of kind active at once
// within [from, to]. An empty kind matches every interval.
func peakOverlap(intervals []interval, kind string, from, to time.Time) int {
	type edge struct {
		at    time.Time
		delta int
	}
	var edges []edge
	for _, span := range intervals {
		if (kind != "" && span.Kind != kind) || span.End.Before(from) || span.Start.After(to) {
			continue
		}
		start, end := span.Start, span.End
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		edges = append(edges, edge{start, 1}, edge{end, -1})
	}
	// Ends sort before starts at the same instant, so back-to-back spans do
	// not count as overlapping.
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].at.Equal(edges[j].at) {
			return edges[i].delta < edges[j].delta
		}
		return edges[i].at.Before(edges[j].at)
	})
	active, peak := 0, 0
	for _, e := range edges {
		active += e.delta
		peak = max(peak, active)
	}
	return peak
}

// meanOverlap is the time-weighted mean number of active intervals of kind
// within [from, to].
func meanOverlap(intervals []interval, kind string, from, to time.Time) float64 {
	window := to.Sub(from)
	if window <= 0 {
		return 0
	}
	var busy time.Duration
	for _, span := range intervals {
		if span.Kind != kind {
			continue
		}
		start, end := span.Start, span.End
		if end.IsZero() {
			end = to
		}
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		if end.After(start) {
			busy += end.Sub(start)
		}
	}
	return float64(busy) / float64(window)
}

func attemptIntervals(attempts []phashAttempt, now time.Time) []interval {
	var spans []interval
	for _, attempt := range attempts {
		end := attempt.Completed
		if end.IsZero() {
			end = now
		}
		spans = append(spans, interval{Kind: "phash", Start: attempt.Started, End: end})
	}
	return spans
}

// launch is one process the shim recorded.
type launch struct {
	Tool, Class string
	Start, End  time.Time
	Exit        int
}

func readLaunches(path string) ([]launch, error) {
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var launches []launch
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), "\t")
		if len(fields) != 5 {
			continue
		}
		start, errStart := strconv.ParseInt(fields[1], 10, 64)
		end, errEnd := strconv.ParseInt(fields[2], 10, 64)
		code, errCode := strconv.Atoi(fields[3])
		if errStart != nil || errEnd != nil || errCode != nil {
			continue
		}
		launches = append(launches, launch{Tool: fields[0], Start: time.Unix(0, start), End: time.Unix(0, end), Exit: code, Class: fields[4]})
	}
	return launches, scanner.Err()
}

func launchIntervals(launches []launch) []interval {
	spans := make([]interval, 0, len(launches))
	for _, process := range launches {
		spans = append(spans, interval{Kind: process.Tool, Start: process.Start, End: process.End})
	}
	return spans
}

// launchesIn counts launches started within [from, to] by "tool class".
func launchesIn(launches []launch, from, to time.Time) map[string]int {
	counts := map[string]int{}
	for _, process := range launches {
		if !process.Start.Before(from) && !process.Start.After(to) {
			counts[process.Tool+" "+process.Class]++
		}
	}
	return counts
}

// countingReader records what fingerprint.ComputeCheap reads.
type countingReader struct {
	file  io.ReadSeeker
	bytes int64
	reads int64
	seeks int64
}

func (reader *countingReader) Read(buffer []byte) (int, error) {
	count, err := reader.file.Read(buffer)
	reader.bytes += int64(count)
	reader.reads++
	return count, err
}

func (reader *countingReader) Seek(offset int64, whence int) (int64, error) {
	reader.seeks++
	return reader.file.Seek(offset, whence)
}

type byteReplay struct {
	Bytes, Reads, Seeks, Size int64
}

// replayBytePass runs the production byte pass, exactly as the scanner calls
// it (internal/scanner/service.go: fingerprint.ComputeCheap on the opened
// file with its stat size and the MD5 setting), and counts what it reads.
// The returned hashes are checked against the stored values, which proves
// the replay matches the pass the server ran.
func replayBytePass(ctx context.Context, path string, includeMD5 bool) (byteReplay, fingerprint.CheapResult, error) {
	file, err := os.Open(path)
	if err != nil {
		return byteReplay{}, fingerprint.CheapResult{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return byteReplay{}, fingerprint.CheapResult{}, err
	}
	reader := &countingReader{file: file}
	result, err := fingerprint.ComputeCheap(ctx, reader, info.Size(), includeMD5)
	if err != nil {
		return byteReplay{}, fingerprint.CheapResult{}, fmt.Errorf("replay byte pass for %s: %w", path, err)
	}
	return byteReplay{Bytes: reader.bytes, Reads: reader.reads, Seeks: reader.seeks, Size: info.Size()}, result, nil
}
