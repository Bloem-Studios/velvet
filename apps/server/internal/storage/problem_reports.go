package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Problem reports are support artifacts a person sends to their
// own server on purpose. A report names its owner only by a keyed pseudonym
// (the caller derives it; see ProblemReportSecret) and its parts are stored
// redacted in problem_report_parts, so deleting a row deletes every byte of
// the report from the live database. Older backups, WAL and point-in-time
// recovery copies, and dead tuples until vacuum, still hold it until they age
// out (see docs/problem-reports.md).

var (
	ErrProblemReportNotFound = errors.New("problem report not found")
	ErrProblemReportInvalid  = errors.New("invalid problem report")
	// ErrProblemReportBusy: the account already has a report being received.
	ErrProblemReportBusy = errors.New("problem report already in flight for this account")
	// ErrProblemReportServerBusy: the server is receiving its maximum.
	ErrProblemReportServerBusy = errors.New("server is receiving its maximum problem reports")
	// ErrProblemReportNotReceiving: the report is finished or failed.
	ErrProblemReportNotReceiving = errors.New("problem report is not being received")
	// ErrProblemReportIncomplete: a declared part has not all its bytes.
	ErrProblemReportIncomplete = errors.New("problem report parts are incomplete")
)

// maxProblemReportsTotal is ProblemReportMaxReportsTotal; tests lower it.
var maxProblemReportsTotal = ProblemReportMaxReportsTotal

// ProblemReportOffsetError reports a chunk sent at the wrong offset; Received
// is where the next chunk must start.
type ProblemReportOffsetError struct{ Received int64 }

func (err *ProblemReportOffsetError) Error() string {
	return fmt.Sprintf("problem report chunk offset mismatch; %d bytes received", err.Received)
}

var (
	// ErrProblemReportExpired: the upload was not finished by its deadline;
	// it is deleted.
	ErrProblemReportExpired = errors.New("problem report upload expired")
	// ErrProblemReportChunkSize: every chunk but a part's last must be exactly
	// the chunk size, and none larger.
	ErrProblemReportChunkSize = errors.New("problem report chunk has the wrong size")
	// ErrProblemReportFinishing: another request is finishing the report.
	ErrProblemReportFinishing = errors.New("problem report is being finished")
	// ErrProblemReportReady: the report was already finished (a retried
	// finish); ProblemReport carries its receipt.
	ErrProblemReportReady = errors.New("problem report is already received")
	// ErrProblemReportFailed: the server failed the upload (its bytes are
	// gone); the person sends the report again as a new one.
	ErrProblemReportFailed = errors.New("problem report upload failed")
	// ErrProblemReportKeyMissing: the installation's problem report key is
	// gone while reports exist. Core never makes a replacement then (the
	// existing reports would lose their owners); an administrator puts the key
	// back.
	ErrProblemReportKeyMissing = errors.New("problem report key is missing")
	// ErrProblemReportKeyNotMade: no key yet, and no report (a read found
	// nothing to read; nothing was written).
	ErrProblemReportKeyNotMade = errors.New("no problem report key yet")
)

// ProblemReportClaimLease is how long a finish holds its claim. A finish that
// crashes or stalls loses it then: the next finish takes the report over, and
// the sweep (and startup) returns an abandoned one to receiving.
const ProblemReportClaimLease = 2 * time.Minute

// ProblemReportSettings are the administrator's choices.
type ProblemReportSettings struct {
	Enabled              bool  `json:"enabled"`
	RetentionDays        int   `json:"retentionDays"`
	MaxReportsPerAccount int   `json:"maxReportsPerAccount"`
	MaxTotalBytes        int64 `json:"maxTotalBytes"`
}

// Setting bounds from the design.
const (
	ProblemReportMinRetentionDays     = 1
	ProblemReportMaxRetentionDays     = 90
	ProblemReportMinReportsPerAccount = 5
	ProblemReportMaxReportsPerAccount = 100
	ProblemReportMinTotalBytes        = 100 << 20
	ProblemReportMaxTotalBytes        = 5 << 30
	// ProblemReportMaxReportsTotal bounds how many received reports the
	// server keeps, whatever their size; the oldest go first.
	ProblemReportMaxReportsTotal = 2000
	// ProblemReportMaxListLimit is the largest admin page; listing reads one
	// more row to know whether another page follows.
	ProblemReportMaxListLimit = 200
)

// DefaultProblemReportSettings: accepting reports, 14 days, 20 per account,
// 500 MiB in all.
func DefaultProblemReportSettings() ProblemReportSettings {
	return ProblemReportSettings{Enabled: true, RetentionDays: 14, MaxReportsPerAccount: 20, MaxTotalBytes: 500 << 20}
}

// Valid reports whether every value is inside its bounds.
func (settings ProblemReportSettings) Valid() bool {
	return settings.RetentionDays >= ProblemReportMinRetentionDays &&
		settings.RetentionDays <= ProblemReportMaxRetentionDays &&
		settings.MaxReportsPerAccount >= ProblemReportMinReportsPerAccount &&
		settings.MaxReportsPerAccount <= ProblemReportMaxReportsPerAccount &&
		settings.MaxTotalBytes >= ProblemReportMinTotalBytes && settings.MaxTotalBytes <= ProblemReportMaxTotalBytes
}

const (
	problemReportSettingsKey = "problem-reports.v1"
	problemReportSecretKey   = "problem-reports.key.v1"
)

// ProblemReportSettings reads the settings, or the defaults when none are set.
func (database *Database) ProblemReportSettings(ctx context.Context) (ProblemReportSettings, error) {
	settings := DefaultProblemReportSettings()
	raw, found, err := database.ServerSetting(ctx, problemReportSettingsKey)
	if err != nil {
		return settings, fmt.Errorf("read problem report settings: %w", err)
	}
	if !found {
		return settings, nil
	}
	stored := settings
	if json.Unmarshal([]byte(raw), &stored) != nil || !stored.Valid() {
		// A document that does not read as settings is ignored, never
		// trusted; the defaults apply until an administrator saves again.
		return settings, nil
	}
	return stored, nil
}

// SetProblemReportSettings saves valid settings.
func (database *Database) SetProblemReportSettings(ctx context.Context, settings ProblemReportSettings) error {
	if !settings.Valid() {
		return ErrProblemReportInvalid
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = database.sql.ExecContext(ctx, database.bind(`INSERT INTO server_settings (key,value,updated_at) VALUES (?,?,?)
		ON CONFLICT (key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`),
		problemReportSettingsKey, string(raw), formatTime(time.Now()))
	if err != nil {
		return fmt.Errorf("save problem report settings: %w", err)
	}
	return nil
}

// ProblemReportSecret is the installation's key for problem report
// pseudonyms (the stored owner and the administrator's account label). It is
// made once, at random, and kept for this purpose only; a report's owner can
// then not be joined to the principal digests other tables hold.
//
// Only a write makes it (create is true), and only while no report exists: a
// key missing beside existing reports is ErrProblemReportKeyMissing until an
// administrator restores it, never silently replaced. A read without a key
// and without reports is ErrProblemReportKeyNotMade, and leaves nothing behind
// (a visit to an empty Problem reports page adds no row).
func (database *Database) ProblemReportSecret(ctx context.Context, create bool) ([]byte, error) {
	raw, found, err := database.ServerSetting(ctx, problemReportSecretKey)
	if err != nil {
		return nil, fmt.Errorf("read problem report key: %w", err)
	}
	if !found {
		var existing int
		if err := database.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM problem_reports`).Scan(&existing); err != nil {
			return nil, fmt.Errorf("count problem reports: %w", err)
		}
		if existing > 0 {
			return nil, ErrProblemReportKeyMissing
		}
		if !create {
			return nil, ErrProblemReportKeyNotMade
		}
		if raw, err = database.makeProblemReportSecret(ctx); err != nil {
			return nil, err
		}
	}
	key, err := hex.DecodeString(raw)
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("problem report key is malformed")
	}
	return key, nil
}

// problemReportKeyLock serializes everything that chooses the problem report
// key or stores an owner made from it: creating the key, creating a report,
// and a restore adopting a backed-up key. So no report is ever stored under a
// key that is no longer the installation's.
const problemReportKeyLock = "problem-reports:create"

func lockProblemReportKey(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, problemReportKeyLock); err != nil {
		return fmt.Errorf("lock problem report key: %w", err)
	}
	return nil
}

// makeProblemReportSecret records a fresh key, under the key lock, only while
// no report exists (another key's reports would be orphaned otherwise).
func (database *Database) makeProblemReportSecret(ctx context.Context) (string, error) {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("begin problem report key: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockProblemReportKey(ctx, tx); err != nil {
		return "", err
	}
	var raw string
	err = tx.QueryRowContext(ctx, database.bind(`SELECT value FROM server_settings WHERE key=?`), problemReportSecretKey).Scan(&raw)
	if err == nil {
		return raw, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read problem report key: %w", err)
	}
	var existing int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM problem_reports`).Scan(&existing); err != nil {
		return "", fmt.Errorf("count problem reports: %w", err)
	}
	if existing > 0 {
		return "", ErrProblemReportKeyMissing
	}
	var fresh [32]byte
	if _, err := rand.Read(fresh[:]); err != nil {
		return "", err
	}
	raw = hex.EncodeToString(fresh[:])
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO server_settings (key,value,updated_at) VALUES (?,?,?)`),
		problemReportSecretKey, raw, formatTime(time.Now())); err != nil {
		return "", fmt.Errorf("record problem report key: %w", err)
	}
	return raw, tx.Commit()
}

// ErrProblemReportKeyChanged: the key the owner was made from is no longer the
// installation's (a restore adopted another in between); nothing was stored,
// and the caller makes the owner again from the current key.
var ErrProblemReportKeyChanged = errors.New("problem report key changed")

// ProblemReportPart is one part's bookkeeping (no content).
type ProblemReportPart struct {
	Name             string
	DeclaredBytes    int64
	ReceivedBytes    int64
	StoredBytes      int64
	ContentType      string
	ServerRedactions int
}

// ProblemReport is one report's row.
type ProblemReport struct {
	ID, ReferenceCode, OwnerDigest, State string
	Description, Platform, AppVersion     string
	TotalBytes                            int64
	ServerRedactions                      int
	SnapshotJSON, FailureCode             string
	Parts                                 []ProblemReportPart
	CreatedAt, CompletedAt, ExpiresAt     time.Time
	ReceiveBy                             time.Time
}

// ProblemReportLimits bound what an upload may declare and what the server
// stages at once.
type ProblemReportLimits struct {
	MaxPartBytes, MaxTextBytes, MaxReportBytes int64
	// MaxInFlightAll and MaxStagingBytes bound the unfinished uploads of the
	// whole server, by count and by declared bytes.
	MaxInFlightAll  int
	MaxStagingBytes int64
}

// CreateProblemReportParams starts a report. Parts maps each declared part to
// its byte count; TextParts names the parts MaxTextBytes covers.
type CreateProblemReportParams struct {
	ReferenceCode, OwnerDigest string
	// Key is the installation key OwnerDigest was made from; the report is
	// stored only while it is still the installation's key.
	Key                               []byte
	Description, Platform, AppVersion string
	DescriptionRedactions             int
	Parts                             map[string]int64
	TextParts                         map[string]bool
	Now                               time.Time
	ReceiveWindow                     time.Duration
	Limits                            ProblemReportLimits
}

// declaredTotals sums declared sizes with each one bounded first, so no sum
// can overflow.
func declaredTotals(params CreateProblemReportParams) (total, text int64, ok bool) {
	for name, size := range params.Parts {
		if size < 1 || size > params.Limits.MaxPartBytes {
			return 0, 0, false
		}
		total += size
		if params.TextParts[name] {
			text += size
		}
	}
	return total, text, total <= params.Limits.MaxReportBytes && text <= params.Limits.MaxTextBytes
}

// CreateProblemReport records a report in state receiving, to be finished by
// Now+ReceiveWindow. The account's own unfinished upload, if any, is replaced
// (the person is sending again); the server's unfinished uploads are bounded
// by count and by declared bytes. Creates are serialized so the bounds hold.
func (database *Database) CreateProblemReport(ctx context.Context, params CreateProblemReportParams) (ProblemReport, error) {
	total, _, sizesOK := declaredTotals(params)
	if !validLowerHex(params.OwnerDigest, 64) || params.ReferenceCode == "" || !sizesOK ||
		(len(params.Parts) == 0 && params.Description == "") || params.ReceiveWindow <= 0 {
		return ProblemReport{}, ErrProblemReportInvalid
	}
	id, err := newUUIDv7()
	if err != nil {
		return ProblemReport{}, err
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return ProblemReport{}, fmt.Errorf("begin problem report: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockProblemReportKey(ctx, tx); err != nil {
		return ProblemReport{}, err
	}
	var currentKey string
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT value FROM server_settings WHERE key=?`),
		problemReportSecretKey).Scan(&currentKey); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ProblemReport{}, fmt.Errorf("read problem report key: %w", err)
	}
	if decoded, err := hex.DecodeString(currentKey); err != nil || len(params.Key) == 0 || !bytes.Equal(decoded, params.Key) {
		return ProblemReport{}, ErrProblemReportKeyChanged
	}
	now := params.Now.UnixNano()
	var finishing int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM problem_reports
		WHERE owner_digest=? AND state='finishing' AND receive_by_unix_nano>? AND claim_until_unix_nano>?`),
		params.OwnerDigest, now, now).
		Scan(&finishing); err != nil {
		return ProblemReport{}, fmt.Errorf("count problem reports in flight: %w", err)
	}
	if finishing > 0 {
		return ProblemReport{}, ErrProblemReportBusy
	}
	// The account's unfinished upload (or an abandoned finish of it) is the
	// one it is sending again, and any upload past its deadline is gone.
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM problem_reports WHERE state IN ('receiving','finishing')
		AND (receive_by_unix_nano<=? OR (owner_digest=? AND (state='receiving' OR claim_until_unix_nano<=?)))`),
		now, params.OwnerDigest, now); err != nil {
		return ProblemReport{}, fmt.Errorf("clear replaced problem report: %w", err)
	}
	var inFlight int
	var staged int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(declared_bytes),0) FROM problem_reports
		WHERE state IN ('receiving','finishing')`).Scan(&inFlight, &staged); err != nil {
		return ProblemReport{}, fmt.Errorf("count problem reports in flight: %w", err)
	}
	if inFlight >= params.Limits.MaxInFlightAll || staged > params.Limits.MaxStagingBytes-total {
		return ProblemReport{}, ErrProblemReportServerBusy
	}
	receiveBy := params.Now.Add(params.ReceiveWindow).UnixNano()
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO problem_reports
		(id,reference_code,owner_digest,state,description,platform,app_version,declared_bytes,total_bytes,
		 server_redactions,created_unix_nano,receive_by_unix_nano,expires_unix_nano)
		VALUES (?,?,?,'receiving',?,?,?,?,0,?,?,?,?)`),
		id, params.ReferenceCode, params.OwnerDigest, params.Description, params.Platform, params.AppVersion, total,
		params.DescriptionRedactions, now, receiveBy, receiveBy); err != nil {
		if isUniqueConstraintError(err) {
			return ProblemReport{}, errProblemReportCodeTaken
		}
		return ProblemReport{}, fmt.Errorf("record problem report: %w", err)
	}
	for name, size := range params.Parts {
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO problem_report_parts
			(report_id,part,declared_bytes) VALUES (?,?,?)`), id, name, size); err != nil {
			return ProblemReport{}, fmt.Errorf("record problem report part: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return ProblemReport{}, fmt.Errorf("commit problem report: %w", err)
	}
	return database.problemReport(ctx, database.sql, id, params.OwnerDigest)
}

// errProblemReportCodeTaken is a reference code collision; the caller draws
// another code.
var errProblemReportCodeTaken = errors.New("problem report reference code taken")

// IsProblemReportCodeTaken reports a reference code collision.
func IsProblemReportCodeTaken(err error) bool { return errors.Is(err, errProblemReportCodeTaken) }

// expireProblemReport deletes an upload that missed its deadline, in tx.
func (database *Database) expireProblemReport(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM problem_reports WHERE id=?`), id); err != nil {
		return fmt.Errorf("expire problem report: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit problem report expiry: %w", err)
	}
	return ErrProblemReportExpired
}

// AppendProblemReportPart stores chunk of a receiving report's part at
// offset, as its own row (nothing already stored is rewritten). Every chunk
// is exactly chunkBytes except a part's last, which ends the part. A chunk
// that repeats one already stored at its offset, byte for byte, is a retry
// and is accepted again. An upload past its deadline is deleted. It returns
// the bytes of the part received.
func (database *Database) AppendProblemReportPart(ctx context.Context, id, ownerDigest, part string,
	offset int64, chunk []byte, chunkBytes int, now time.Time) (int64, error) {
	if len(chunk) == 0 || offset < 0 || chunkBytes < 1 {
		return 0, ErrProblemReportInvalid
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin problem report chunk: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var state string
	var declared, received, receiveBy int64
	// The report, then its part: every writer locks in that order (a delete
	// locks the report and cascades to its parts), so none deadlocks.
	err = tx.QueryRowContext(ctx, database.bind(`SELECT state, receive_by_unix_nano FROM problem_reports
		WHERE id=? AND owner_digest=? FOR UPDATE`), id, ownerDigest).Scan(&state, &receiveBy)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrProblemReportNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("read problem report: %w", err)
	}
	err = tx.QueryRowContext(ctx, database.bind(`SELECT declared_bytes, received_bytes FROM problem_report_parts
		WHERE report_id=? AND part=? FOR UPDATE`), id, part).Scan(&declared, &received)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrProblemReportNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("read problem report part: %w", err)
	}
	switch state {
	case "receiving":
	case "failed":
		return 0, ErrProblemReportFailed
	default:
		return 0, ErrProblemReportNotReceiving
	}
	if receiveBy <= now.UnixNano() {
		return 0, database.expireProblemReport(ctx, tx, id)
	}
	end := offset + int64(len(chunk))
	if len(chunk) > chunkBytes || end > declared || (len(chunk) != chunkBytes && end != declared) {
		return 0, ErrProblemReportChunkSize
	}
	if offset != received {
		if offset < received {
			var matches bool
			if err := tx.QueryRowContext(ctx, database.bind(`SELECT content = ? FROM problem_report_chunks
				WHERE report_id=? AND part=? AND offset_bytes=?`), chunk, id, part, offset).
				Scan(&matches); err == nil && matches {
				return received, nil
			}
		}
		return 0, &ProblemReportOffsetError{Received: received}
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO problem_report_chunks (report_id,part,offset_bytes,content)
		VALUES (?,?,?,?)`), id, part, offset, chunk); err != nil {
		return 0, fmt.Errorf("store problem report chunk: %w", err)
	}
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE problem_report_parts SET received_bytes=?
		WHERE report_id=? AND part=?`), end, id, part); err != nil {
		return 0, fmt.Errorf("record problem report chunk: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit problem report chunk: %w", err)
	}
	return end, nil
}

// ProblemReportClaim is a finish's hold on a report: the report, each part's
// bytes assembled from its chunks, and the fencing token every later write of
// this finish names.
type ProblemReportClaim struct {
	Report   ProblemReport
	Contents map[string][]byte
	Token    string
}

// ClaimProblemReport takes a receiving report for finishing, atomically and
// for lease: a second finish is refused with ErrProblemReportFinishing while
// the first holds its lease, takes the report over once the lease has run
// out, and one after it is ErrProblemReportReady with the receipt (in
// Claim.Report). Every declared part must be complete before the deadline.
func (database *Database) ClaimProblemReport(ctx context.Context, id, ownerDigest string,
	now time.Time, lease time.Duration) (ProblemReportClaim, error) {
	if lease <= 0 {
		return ProblemReportClaim{}, ErrProblemReportInvalid
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return ProblemReportClaim{}, fmt.Errorf("begin problem report claim: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var state string
	var receiveBy, claimUntil int64
	err = tx.QueryRowContext(ctx, database.bind(`SELECT state, receive_by_unix_nano, claim_until_unix_nano
		FROM problem_reports WHERE id=? AND owner_digest=? FOR UPDATE`), id, ownerDigest).
		Scan(&state, &receiveBy, &claimUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return ProblemReportClaim{}, ErrProblemReportNotFound
	}
	if err != nil {
		return ProblemReportClaim{}, fmt.Errorf("read problem report: %w", err)
	}
	switch state {
	case "ready":
		report, err := database.problemReport(ctx, tx, id, ownerDigest)
		if err != nil {
			return ProblemReportClaim{}, err
		}
		return ProblemReportClaim{Report: report}, ErrProblemReportReady
	case "finishing":
		if claimUntil > now.UnixNano() {
			return ProblemReportClaim{}, ErrProblemReportFinishing
		}
		// The finish holding it stopped: this one continues.
	case "receiving":
	case "failed":
		return ProblemReportClaim{}, ErrProblemReportFailed
	default:
		return ProblemReportClaim{}, ErrProblemReportNotReceiving
	}
	if receiveBy <= now.UnixNano() {
		return ProblemReportClaim{}, database.expireProblemReport(ctx, tx, id)
	}
	var incomplete int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM problem_report_parts
		WHERE report_id=? AND received_bytes<>declared_bytes`), id).Scan(&incomplete); err != nil {
		return ProblemReportClaim{}, fmt.Errorf("read problem report parts: %w", err)
	}
	if incomplete > 0 {
		if state == "finishing" {
			// Only a complete upload is ever claimed; keep the bookkeeping honest.
			return ProblemReportClaim{}, ErrProblemReportNotReceiving
		}
		return ProblemReportClaim{}, ErrProblemReportIncomplete
	}
	token, err := newUUIDv7()
	if err != nil {
		return ProblemReportClaim{}, err
	}
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE problem_reports SET state='finishing',claim_token=?,
		claim_until_unix_nano=? WHERE id=?`), token, now.Add(lease).UnixNano(), id); err != nil {
		return ProblemReportClaim{}, fmt.Errorf("claim problem report: %w", err)
	}
	report, err := database.problemReport(ctx, tx, id, ownerDigest)
	if err != nil {
		return ProblemReportClaim{}, err
	}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT part, content FROM problem_report_chunks
		WHERE report_id=? ORDER BY part, offset_bytes`), id)
	if err != nil {
		return ProblemReportClaim{}, fmt.Errorf("read problem report chunks: %w", err)
	}
	contents := map[string][]byte{}
	for rows.Next() {
		var name string
		var content []byte
		if err := rows.Scan(&name, &content); err != nil {
			rows.Close()
			return ProblemReportClaim{}, fmt.Errorf("read problem report chunk: %w", err)
		}
		contents[name] = append(contents[name], content...)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ProblemReportClaim{}, err
	}
	if err := tx.Commit(); err != nil {
		return ProblemReportClaim{}, fmt.Errorf("commit problem report claim: %w", err)
	}
	return ProblemReportClaim{Report: report, Contents: contents, Token: token}, nil
}

// ReleaseProblemReportClaim hands a claimed report back to receiving (the
// finish could not run now, e.g. the server was busy decoding screenshots);
// the same upload can be finished again. Only the claim's holder releases it.
func (database *Database) ReleaseProblemReportClaim(ctx context.Context, id, ownerDigest, token string) error {
	result, err := database.sql.ExecContext(ctx, database.bind(`UPDATE problem_reports SET state='receiving',
		claim_token='',claim_until_unix_nano=0 WHERE id=? AND owner_digest=? AND state='finishing' AND claim_token=?`),
		id, ownerDigest, token)
	if err != nil {
		return fmt.Errorf("release problem report claim: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return ErrProblemReportNotReceiving
	}
	return nil
}

// RecoverProblemReportClaims returns every finish whose lease ran out to
// receiving (its chunks are still there), so a crashed finish never holds an
// account; run at startup and with each retention sweep.
func (database *Database) RecoverProblemReportClaims(ctx context.Context, now time.Time) (int64, error) {
	result, err := database.sql.ExecContext(ctx, database.bind(`UPDATE problem_reports SET state='receiving',
		claim_token='',claim_until_unix_nano=0 WHERE state='finishing' AND claim_until_unix_nano<=?`), now.UnixNano())
	if err != nil {
		return 0, fmt.Errorf("recover problem report claims: %w", err)
	}
	return result.RowsAffected()
}

// StoredProblemReportPart is a part as the server keeps it after checks.
type StoredProblemReportPart struct {
	Content     []byte
	ContentType string
	Redactions  int
}

// CompleteProblemReportParams finishes a report.
type CompleteProblemReportParams struct {
	ID, OwnerDigest string
	// ClaimToken fences the write: only the finish that holds the claim
	// completes the report.
	ClaimToken       string
	Parts            map[string]StoredProblemReportPart
	ServerRedactions int
	SnapshotJSON     string
	CompletedAt      time.Time
	ExpiresAt        time.Time
}

// CompleteProblemReport stores the checked parts of a claimed report, drops
// the raw chunks and marks it ready. Its size counts everything stored: the
// parts, the description and the snapshot.
func (database *Database) CompleteProblemReport(ctx context.Context, params CompleteProblemReportParams) (ProblemReport, error) {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return ProblemReport{}, fmt.Errorf("begin problem report completion: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// The report first, and its claim checked, before any part is touched:
	// a delete locks the report and then its parts, so this order never
	// deadlocks with it.
	var state, token string
	err = tx.QueryRowContext(ctx, database.bind(`SELECT state, claim_token FROM problem_reports
		WHERE id=? AND owner_digest=? FOR UPDATE`), params.ID, params.OwnerDigest).Scan(&state, &token)
	if errors.Is(err, sql.ErrNoRows) {
		return ProblemReport{}, ErrProblemReportNotFound
	}
	if err != nil {
		return ProblemReport{}, fmt.Errorf("read problem report: %w", err)
	}
	if state != "finishing" || token != params.ClaimToken {
		_ = tx.Rollback()
		return database.lostProblemReportClaim(ctx, params.ID, params.OwnerDigest)
	}
	total := int64(len(params.SnapshotJSON))
	for name, part := range params.Parts {
		if part.Content == nil {
			// A part left out keeps no bytes; nil would bind as NULL.
			part.Content = []byte{}
		}
		total += int64(len(part.Content))
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE problem_report_parts SET content=?,content_type=?,
			server_redactions=? WHERE report_id=? AND part=?`), part.Content, part.ContentType, part.Redactions,
			params.ID, name); err != nil {
			return ProblemReport{}, fmt.Errorf("store problem report part: %w", err)
		}
	}
	result, err := tx.ExecContext(ctx, database.bind(`UPDATE problem_reports SET state='ready',
		total_bytes=?+octet_length(description),server_redactions=server_redactions+?,snapshot_json=?,
		completed_unix_nano=?,expires_unix_nano=?,claim_token='',claim_until_unix_nano=0
		WHERE id=? AND owner_digest=? AND state='finishing' AND claim_token=?`),
		total, params.ServerRedactions, params.SnapshotJSON,
		params.CompletedAt.UnixNano(), params.ExpiresAt.UnixNano(), params.ID, params.OwnerDigest, params.ClaimToken)
	if err != nil {
		return ProblemReport{}, fmt.Errorf("complete problem report: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		// This finish no longer holds the claim: say what the report is now.
		_ = tx.Rollback()
		return database.lostProblemReportClaim(ctx, params.ID, params.OwnerDigest)
	}
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM problem_report_chunks WHERE report_id=?`), params.ID); err != nil {
		return ProblemReport{}, fmt.Errorf("drop problem report chunks: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return ProblemReport{}, fmt.Errorf("commit problem report completion: %w", err)
	}
	return database.problemReport(ctx, database.sql, params.ID, params.OwnerDigest)
}

// ErrProblemReportClaimLost: the finish outlived its lease and another took
// the report over (or it went back to receiving); finishing again continues
// it.
var ErrProblemReportClaimLost = errors.New("problem report claim lost")

// lostProblemReportClaim answers for a finish whose fenced write matched
// nothing: the receipt when the report was received meanwhile
// (ErrProblemReportReady), ErrProblemReportClaimLost while it is receiving or
// finishing under another claim, ErrProblemReportFailed when it failed.
func (database *Database) lostProblemReportClaim(ctx context.Context, id, ownerDigest string) (ProblemReport, error) {
	report, err := database.problemReport(ctx, database.sql, id, ownerDigest)
	if err != nil {
		return ProblemReport{}, err
	}
	switch report.State {
	case "ready":
		return report, ErrProblemReportReady
	case "failed":
		return ProblemReport{}, ErrProblemReportFailed
	default:
		return ProblemReport{}, ErrProblemReportClaimLost
	}
}

// FailProblemReport marks a claimed report failed with a bounded code and
// discards every byte of it; the sweep removes the row later. Only the
// claim's holder (token) fails it.
func (database *Database) FailProblemReport(ctx context.Context, id, ownerDigest, token, code string, at time.Time) error {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, database.bind(`UPDATE problem_reports SET state='failed',failure_code=?,
		completed_unix_nano=?,total_bytes=0,description='',claim_token='',claim_until_unix_nano=0
		WHERE id=? AND owner_digest=? AND state='finishing' AND claim_token=?`),
		truncate(code, 64), at.UnixNano(), id, ownerDigest, token)
	if err != nil {
		return fmt.Errorf("fail problem report: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return ErrProblemReportNotReceiving
	}
	for _, statement := range []string{
		`UPDATE problem_report_parts SET content=''::bytea WHERE report_id=?`,
		`DELETE FROM problem_report_chunks WHERE report_id=?`,
	} {
		if _, err := tx.ExecContext(ctx, database.bind(statement), id); err != nil {
			return fmt.Errorf("discard failed problem report: %w", err)
		}
	}
	return tx.Commit()
}

func truncate(value string, limit int) string {
	if len(value) > limit {
		return value[:limit]
	}
	return value
}

// EnforceProblemReportQuotas removes the oldest ready reports beyond the
// account's count and byte quotas, then beyond the server's bytes and count.
// Sizes count everything a report stores. It returns how many it removed.
func (database *Database) EnforceProblemReportQuotas(ctx context.Context, ownerDigest string,
	settings ProblemReportSettings, perAccountBytes int64) (int64, error) {
	var removed int64
	statements := []struct {
		query string
		args  []any
	}{
		{`DELETE FROM problem_reports WHERE id IN (SELECT id FROM (
			SELECT id, ROW_NUMBER() OVER (ORDER BY created_unix_nano DESC, id DESC) AS position,
				SUM(total_bytes) OVER (ORDER BY created_unix_nano DESC, id DESC) AS running
			FROM problem_reports WHERE owner_digest=? AND state='ready') ranked
			WHERE position>? OR running>?)`, []any{ownerDigest, settings.MaxReportsPerAccount, perAccountBytes}},
		{`DELETE FROM problem_reports WHERE id IN (SELECT id FROM (
			SELECT id, ROW_NUMBER() OVER (ORDER BY created_unix_nano DESC, id DESC) AS position,
				SUM(total_bytes) OVER (ORDER BY created_unix_nano DESC, id DESC) AS running
			FROM problem_reports WHERE state='ready') ranked WHERE running>? OR position>?)`,
			[]any{settings.MaxTotalBytes, maxProblemReportsTotal}},
	}
	for _, statement := range statements {
		result, err := database.sql.ExecContext(ctx, database.bind(statement.query), statement.args...)
		if err != nil {
			return removed, fmt.Errorf("enforce problem report quota: %w", err)
		}
		affected, _ := result.RowsAffected()
		removed += affected
	}
	return removed, nil
}

// OwnedPlaybackSessions returns those of ids that are playback sessions of
// principalDigest (any status), so a report names only its sender's own, and
// each with its own scene and rendition (what a report then names for it,
// whatever the client wrote).
func (database *Database) OwnedPlaybackSessions(ctx context.Context, principalDigest string,
	ids []string) (map[string]PlaybackSession, error) {
	owned := map[string]PlaybackSession{}
	if len(ids) == 0 || !validLowerHex(principalDigest, 64) {
		return owned, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := []any{principalDigest}
	for _, id := range ids {
		args = append(args, id)
	}
	// The media's duration is Core's own measurement (media_inspections), so a
	// report's playback position can be held to it.
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT session.id,session.scene_id,
		session.rendition_id,session.status,session.intent,session.executor,session.executor_device,
		session.failure_code,session.rendition_width,session.rendition_height,session.bitrate,session.created_at,
		COALESCE(inspection.duration_ms,0) FROM playback_sessions session
		LEFT JOIN media_inspections inspection ON inspection.blob_id = session.blob_id
		WHERE session.owner_subject_digest=? AND session.id IN (`+placeholders+`)`), args...)
	if err != nil {
		return nil, fmt.Errorf("read owned playback sessions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var session PlaybackSession
		var created string
		if err := rows.Scan(&session.ID, &session.SceneID, &session.RenditionID, &session.Status, &session.Intent,
			&session.Executor, &session.ExecutorDevice,
			&session.FailureCode, &session.RenditionWidth, &session.RenditionHeight, &session.Bitrate, &created,
			&session.MediaDurationMS); err != nil {
			return nil, fmt.Errorf("read owned playback session: %w", err)
		}
		session.CreatedAt, _ = parseTime(created)
		owned[session.ID] = session
	}
	return owned, rows.Err()
}

const problemReportColumns = `id,reference_code,owner_digest,state,description,platform,app_version,total_bytes,
	server_redactions,snapshot_json,failure_code,created_unix_nano,completed_unix_nano,expires_unix_nano,
	receive_by_unix_nano`

type problemReportQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func scanProblemReport(row interface{ Scan(...any) error }) (ProblemReport, error) {
	var report ProblemReport
	var created, completed, expires, receiveBy int64
	if err := row.Scan(&report.ID, &report.ReferenceCode, &report.OwnerDigest, &report.State, &report.Description,
		&report.Platform, &report.AppVersion, &report.TotalBytes, &report.ServerRedactions, &report.SnapshotJSON,
		&report.FailureCode, &created, &completed, &expires, &receiveBy); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ProblemReport{}, ErrProblemReportNotFound
		}
		return ProblemReport{}, fmt.Errorf("read problem report: %w", err)
	}
	report.CreatedAt = time.Unix(0, created).UTC()
	if completed > 0 {
		report.CompletedAt = time.Unix(0, completed).UTC()
	}
	report.ExpiresAt = time.Unix(0, expires).UTC()
	report.ReceiveBy = time.Unix(0, receiveBy).UTC()
	return report, nil
}

// problemReport reads one report and its parts; ownerDigest empty reads any
// owner's (administrators).
func (database *Database) problemReport(ctx context.Context, querier problemReportQuerier, id, ownerDigest string) (ProblemReport, error) {
	query := `SELECT ` + problemReportColumns + ` FROM problem_reports WHERE id=?`
	args := []any{id}
	if ownerDigest != "" {
		query += ` AND owner_digest=?`
		args = append(args, ownerDigest)
	}
	report, err := scanProblemReport(querier.QueryRowContext(ctx, database.bind(query), args...))
	if err != nil {
		return ProblemReport{}, err
	}
	parts, err := database.problemReportParts(ctx, querier, []string{report.ID})
	if err != nil {
		return ProblemReport{}, err
	}
	report.Parts = parts[report.ID]
	return report, nil
}

var problemReportPartOrder = map[string]int{"device": 0, "logs": 1, "errors": 2, "playback": 3, "screenshot": 4}

func (database *Database) problemReportParts(ctx context.Context, querier problemReportQuerier, ids []string) (map[string][]ProblemReportPart, error) {
	result := map[string][]ProblemReportPart{}
	if len(ids) == 0 {
		return result, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for index, id := range ids {
		args[index] = id
	}
	rows, err := querier.QueryContext(ctx, database.bind(`SELECT report_id,part,declared_bytes,received_bytes,
		octet_length(content),content_type,server_redactions FROM problem_report_parts
		WHERE report_id IN (`+placeholders+`)`), args...)
	if err != nil {
		return nil, fmt.Errorf("read problem report parts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var reportID string
		var part ProblemReportPart
		if err := rows.Scan(&reportID, &part.Name, &part.DeclaredBytes, &part.ReceivedBytes, &part.StoredBytes,
			&part.ContentType, &part.ServerRedactions); err != nil {
			return nil, fmt.Errorf("read problem report part: %w", err)
		}
		result[reportID] = append(result[reportID], part)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for id, parts := range result {
		sortProblemReportParts(parts)
		result[id] = parts
	}
	return result, nil
}

func sortProblemReportParts(parts []ProblemReportPart) {
	for index := 1; index < len(parts); index++ {
		for cursor := index; cursor > 0 &&
			problemReportPartOrder[parts[cursor].Name] < problemReportPartOrder[parts[cursor-1].Name]; cursor-- {
			parts[cursor], parts[cursor-1] = parts[cursor-1], parts[cursor]
		}
	}
}

func (database *Database) listProblemReports(ctx context.Context, where string, args []any, limit int) ([]ProblemReport, error) {
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT `+problemReportColumns+` FROM problem_reports
		WHERE `+where+` ORDER BY created_unix_nano DESC, id DESC LIMIT ?`), append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list problem reports: %w", err)
	}
	defer rows.Close()
	var reports []ProblemReport
	var ids []string
	for rows.Next() {
		report, err := scanProblemReport(rows)
		if err != nil {
			return nil, err
		}
		reports = append(reports, report)
		ids = append(ids, report.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	parts, err := database.problemReportParts(ctx, database.sql, ids)
	if err != nil {
		return nil, err
	}
	for index := range reports {
		reports[index].Parts = parts[reports[index].ID]
	}
	return reports, nil
}

// ListOwnProblemReports lists the account's finished reports, newest first.
func (database *Database) ListOwnProblemReports(ctx context.Context, ownerDigest string) ([]ProblemReport, error) {
	if !validLowerHex(ownerDigest, 64) {
		return nil, ErrProblemReportInvalid
	}
	return database.listProblemReports(ctx, `owner_digest=? AND state='ready'`, []any{ownerDigest},
		ProblemReportMaxReportsPerAccount)
}

// DeleteOwnProblemReport deletes the account's report by reference code.
func (database *Database) DeleteOwnProblemReport(ctx context.Context, ownerDigest, referenceCode string) error {
	result, err := database.sql.ExecContext(ctx, database.bind(`DELETE FROM problem_reports
		WHERE owner_digest=? AND reference_code=?`), ownerDigest, referenceCode)
	if err != nil {
		return fmt.Errorf("delete problem report: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrProblemReportNotFound
	}
	return nil
}

// ProblemReportCursor is where an administrator's page ends: the last
// report's creation time and id. It is self-contained, so a page still
// continues after that report was deleted.
type ProblemReportCursor struct {
	CreatedUnixNano int64
	ID              string
}

// ListProblemReports lists ready and failed reports for administrators,
// newest first, after the cursor when one is given.
func (database *Database) ListProblemReports(ctx context.Context, after *ProblemReportCursor, limit int) ([]ProblemReport, error) {
	// One row past the largest page tells the caller another page follows.
	if limit < 1 || limit > ProblemReportMaxListLimit+1 {
		return nil, ErrProblemReportInvalid
	}
	where, args := `state IN ('ready','failed')`, []any{}
	if after != nil {
		where += ` AND (created_unix_nano, id) < (?, ?)`
		args = append(args, after.CreatedUnixNano, after.ID)
	}
	return database.listProblemReports(ctx, where, args, limit)
}

// GetProblemReport reads any report by id (administrators).
func (database *Database) GetProblemReport(ctx context.Context, id string) (ProblemReport, error) {
	return database.problemReport(ctx, database.sql, id, "")
}

// ProblemReportPartContent reads one stored part of a ready report.
func (database *Database) ProblemReportPartContent(ctx context.Context, id, part string) (StoredProblemReportPart, error) {
	var stored StoredProblemReportPart
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT part.content, part.content_type, part.server_redactions
		FROM problem_report_parts part JOIN problem_reports report ON report.id=part.report_id
		WHERE part.report_id=? AND part.part=? AND report.state='ready'`), id, part).
		Scan(&stored.Content, &stored.ContentType, &stored.Redactions)
	if errors.Is(err, sql.ErrNoRows) {
		return stored, ErrProblemReportNotFound
	}
	if err != nil {
		return stored, fmt.Errorf("read problem report part: %w", err)
	}
	return stored, nil
}

// DeleteProblemReport deletes one report and its parts.
func (database *Database) DeleteProblemReport(ctx context.Context, id string) error {
	result, err := database.sql.ExecContext(ctx, database.bind(`DELETE FROM problem_reports WHERE id=?`), id)
	if err != nil {
		return fmt.Errorf("delete problem report: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrProblemReportNotFound
	}
	return nil
}

// DeleteAllProblemReports deletes every report and returns how many.
func (database *Database) DeleteAllProblemReports(ctx context.Context) (int64, error) {
	result, err := database.sql.ExecContext(ctx, `DELETE FROM problem_reports`)
	if err != nil {
		return 0, fmt.Errorf("delete problem reports: %w", err)
	}
	return result.RowsAffected()
}

// ProblemReportUsage is how many ready reports and bytes the server holds.
type ProblemReportUsage struct {
	Reports int64
	Bytes   int64
}

// ProblemReportUsage counts ready reports and their bytes.
func (database *Database) ProblemReportUsage(ctx context.Context) (ProblemReportUsage, error) {
	var usage ProblemReportUsage
	err := database.sql.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(total_bytes),0) FROM problem_reports WHERE state='ready'`).
		Scan(&usage.Reports, &usage.Bytes)
	if err != nil {
		return usage, fmt.Errorf("count problem reports: %w", err)
	}
	return usage, nil
}

// PruneProblemReports deletes ready reports past their retention, uploads
// not finished by their deadline (receiving, or a finish that never ended),
// and failed reports older than failedBefore. Chunks and parts go with their
// rows. It returns how many rows it deleted.
func (database *Database) PruneProblemReports(ctx context.Context, now, failedBefore time.Time) (int64, error) {
	if _, err := database.RecoverProblemReportClaims(ctx, now); err != nil {
		return 0, err
	}
	result, err := database.sql.ExecContext(ctx, database.bind(`DELETE FROM problem_reports WHERE
		(state='ready' AND expires_unix_nano<=?) OR
		(state IN ('receiving','finishing') AND receive_by_unix_nano<=?) OR
		(state='failed' AND completed_unix_nano<=?)`), now.UnixNano(), now.UnixNano(), failedBefore.UnixNano())
	if err != nil {
		return 0, fmt.Errorf("prune problem reports: %w", err)
	}
	return result.RowsAffected()
}

// JobQueueSnapshot is the job queue at one moment, for a problem report.
type JobQueueSnapshot struct {
	Policy         ProcessingPolicy
	Counts         []JobQueueCount
	OldestQueuedAt time.Time
	FailedSince    []JobQueueFailure
}

// JobQueueCount is how many jobs of one type are in one status.
type JobQueueCount struct {
	Type, Status string
	Count        int64
}

// JobQueueFailure is how many jobs of one type failed with one code.
type JobQueueFailure struct {
	Type, Code string
	Count      int64
}

// SnapshotJobQueue reads queued and running counts by type, the oldest
// queued job, and failures since failedSince by type and error code.
func (database *Database) SnapshotJobQueue(ctx context.Context, failedSince time.Time) (JobQueueSnapshot, error) {
	var snapshot JobQueueSnapshot
	policy, err := database.GetProcessingPolicy(ctx)
	if err != nil && !errors.Is(err, ErrProcessingPolicyInvalid) {
		return snapshot, err
	}
	snapshot.Policy = policy
	rows, err := database.sql.QueryContext(ctx, `SELECT job_type, status, COUNT(*) FROM operational_jobs
		WHERE status IN ('queued','running','cancelling') GROUP BY job_type, status ORDER BY job_type, status LIMIT 200`)
	if err != nil {
		return snapshot, fmt.Errorf("count jobs: %w", err)
	}
	for rows.Next() {
		var count JobQueueCount
		if err := rows.Scan(&count.Type, &count.Status, &count.Count); err != nil {
			rows.Close()
			return snapshot, err
		}
		snapshot.Counts = append(snapshot.Counts, count)
	}
	rows.Close()
	var oldest sql.NullString
	if err := database.sql.QueryRowContext(ctx, `SELECT MIN(created_at) FROM operational_jobs WHERE status='queued'`).
		Scan(&oldest); err != nil {
		return snapshot, fmt.Errorf("read oldest queued job: %w", err)
	}
	if oldest.Valid {
		if parsed, err := parseTime(oldest.String); err == nil {
			snapshot.OldestQueuedAt = parsed
		}
	}
	rows, err = database.sql.QueryContext(ctx, database.bind(`SELECT job_type, COALESCE(error_code,''), COUNT(*)
		FROM operational_jobs WHERE status='failed' AND completed_at>=? GROUP BY job_type, COALESCE(error_code,'')
		ORDER BY COUNT(*) DESC LIMIT 50`), formatTime(failedSince))
	if err != nil {
		return snapshot, fmt.Errorf("count failed jobs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var failure JobQueueFailure
		if err := rows.Scan(&failure.Type, &failure.Code, &failure.Count); err != nil {
			return snapshot, err
		}
		snapshot.FailedSince = append(snapshot.FailedSince, failure)
	}
	return snapshot, rows.Err()
}
