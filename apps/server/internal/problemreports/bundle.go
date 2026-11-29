package problemreports

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// Snapshot sections, as an administrator picks them for a download.
const (
	SectionServer       = "server"
	SectionJobs         = "jobs"
	SectionServerErrors = "serverErrors"
	SectionSessions     = "sessions"
)

// SnapshotSections lists every section in bundle order.
var SnapshotSections = []string{SectionServer, SectionJobs, SectionServerErrors, SectionSessions}

// Snapshot is Core's own view of the moment a report arrived: ids, codes and
// counts, never paths or titles.
type Snapshot struct {
	CapturedAt   time.Time        `json:"capturedAt"`
	Server       *ServerSection   `json:"server,omitempty"`
	Jobs         *JobsSection     `json:"jobs,omitempty"`
	ServerErrors []ServerError    `json:"serverErrors"`
	Sessions     []SessionSection `json:"sessions"`
	// DroppedParts are parts the client sent that failed the server's
	// checks and were left out.
	DroppedParts []string `json:"droppedParts,omitempty"`
}

// ServerSection is the build and component health.
type ServerSection struct {
	Version string            `json:"version"`
	Commit  string            `json:"commit,omitempty"`
	Health  map[string]string `json:"health"`
	// PausedHardwareDevices counts GPUs the stall breaker holds right now.
	PausedHardwareDevices int `json:"pausedHardwareDevices"`
}

// JobsSection is the job queue: counts by type and status, the oldest
// queued job's age, the processing policy, and the last hour's failures.
type JobsSection struct {
	Paused             bool             `json:"paused"`
	Mode               string           `json:"mode"`
	Counts             []JobCount       `json:"counts"`
	OldestQueuedSecond int64            `json:"oldestQueuedSeconds"`
	FailedLastHour     []JobFailure     `json:"failedLastHour"`
	ResourcePressure   map[string]int64 `json:"resourcePressure,omitempty"`
}

// JobCount is how many jobs of one type are in one status.
type JobCount struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	Count  int64  `json:"count"`
}

// JobFailure is how many jobs of one type failed with one bounded code.
type JobFailure struct {
	Type  string `json:"type"`
	Code  string `json:"code"`
	Count int64  `json:"count"`
}

// SessionSection is one playback session the report named and the
// submitter owns.
type SessionSection struct {
	SessionID      string    `json:"sessionId"`
	Found          bool      `json:"found"`
	Status         string    `json:"status,omitempty"`
	Intent         string    `json:"intent,omitempty"`
	Executor       string    `json:"executor,omitempty"`
	ExecutorDevice string    `json:"executorDevice,omitempty"`
	FailureCode    string    `json:"failureCode,omitempty"`
	Width          int64     `json:"width,omitempty"`
	Height         int64     `json:"height,omitempty"`
	Bitrate        int64     `json:"bitrate,omitempty"`
	CreatedAt      time.Time `json:"createdAt,omitzero"`
}

// BundleReport is what a download is built from.
type BundleReport struct {
	ReferenceCode    string
	CreatedAt        time.Time
	Platform         string
	AppVersion       string
	Description      string
	ServerRedactions int
	// Parts holds each stored part's bytes; ScreenshotType its media type.
	Parts          map[string][]byte
	ScreenshotType string
	Snapshot       Snapshot
}

// BundleName is the download's file name.
func BundleName(referenceCode string) string {
	return "velvet-report-" + strings.ToLower(referenceCode) + ".zip"
}

// WriteBundle writes the zip: a README, the report's metadata and
// description, every stored part, and the snapshot sections chosen.
func WriteBundle(output io.Writer, report BundleReport, sections []string) error {
	archive := zip.NewWriter(output)
	modified := report.CreatedAt.UTC()
	add := func(name string, content []byte) error {
		writer, err := archive.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: modified})
		if err != nil {
			return err
		}
		_, err = writer.Write(content)
		return err
	}
	chosen := map[string]bool{}
	for _, section := range sections {
		chosen[section] = true
	}
	var included []string
	for _, part := range Parts {
		if _, ok := report.Parts[part]; ok {
			included = append(included, part)
		}
	}
	var serverIncluded []string
	for _, section := range SnapshotSections {
		if chosen[section] {
			serverIncluded = append(serverIncluded, section)
		}
	}
	if err := add("README.txt", []byte(bundleReadme(report, included, serverIncluded))); err != nil {
		return err
	}
	metadata, _ := json.MarshalIndent(map[string]any{
		"referenceCode":    report.ReferenceCode,
		"createdAt":        report.CreatedAt.UTC().Format(time.RFC3339),
		"platform":         report.Platform,
		"appVersion":       report.AppVersion,
		"parts":            included,
		"serverRedactions": report.ServerRedactions,
		"serverSections":   serverIncluded,
	}, "", "  ")
	if err := add("report.json", metadata); err != nil {
		return err
	}
	if report.Description != "" {
		if err := add("description.txt", []byte(report.Description+"\n")); err != nil {
			return err
		}
	}
	for _, part := range included {
		name := part + ".json"
		if part == PartScreenshot {
			name = "screenshot.jpg"
			if report.ScreenshotType == "image/png" {
				name = "screenshot.png"
			}
		}
		if err := add(name, report.Parts[part]); err != nil {
			return err
		}
		// The structured entries as a table, beside the JSON.
		if table := RenderEntries(part, report.Parts[part]); table != "" {
			if err := add(part+".txt", []byte(table)); err != nil {
				return err
			}
		}
	}
	sectionValues := map[string]any{
		SectionServer: report.Snapshot.Server, SectionJobs: report.Snapshot.Jobs,
		SectionServerErrors: report.Snapshot.ServerErrors, SectionSessions: report.Snapshot.Sessions,
	}
	for _, section := range serverIncluded {
		content, err := json.MarshalIndent(sectionValues[section], "", "  ")
		if err != nil {
			return err
		}
		if err := add("server/"+section+".json", content); err != nil {
			return err
		}
	}
	return archive.Close()
}

func bundleReadme(report BundleReport, parts, sections []string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "Velvet problem report %s\n", report.ReferenceCode)
	fmt.Fprintf(&builder, "Sent %s from %s %s.\n\n", report.CreatedAt.UTC().Format(time.RFC3339),
		valueOr(report.Platform, "an unknown client"), report.AppVersion)
	builder.WriteString("A person sent this report on purpose to their own Velvet server. Its parts\n")
	builder.WriteString("hold only typed values: event codes, ids, states, counts and versions, never\n")
	builder.WriteString("a log message. The description is the only free text; it was redacted on\n")
	builder.WriteString("their device and again by the server, so tokens, credentials, email\n")
	builder.WriteString("addresses, hostnames and IP addresses read as placeholders such as [token],\n")
	builder.WriteString("[email] and [host]. It names the account only by an anonymous digest, never\n")
	builder.WriteString("a name or email.\n\n")
	if report.ServerRedactions > 0 {
		fmt.Fprintf(&builder, "The server removed %d more item(s) the client should have left out.\n\n",
			report.ServerRedactions)
	}
	builder.WriteString("Contents:\n")
	builder.WriteString("  report.json      reference code, time, client, parts\n")
	if report.Description != "" {
		builder.WriteString("  description.txt  what the person said happened\n")
	}
	for _, part := range parts {
		fmt.Fprintf(&builder, "  %-16s %s\n", partFileName(part, report.ScreenshotType), partSummary(part))
		if RenderEntries(part, report.Parts[part]) != "" {
			fmt.Fprintf(&builder, "  %-16s the same, as a table\n", part+".txt")
		}
	}
	for _, section := range sections {
		fmt.Fprintf(&builder, "  server/%s.json  the server's %s when the report arrived\n", section, sectionSummary(section))
	}
	builder.WriteString("\nVelvet never sends this bundle anywhere. Sharing it is your choice.\n")
	return builder.String()
}

func partFileName(part, screenshotType string) string {
	if part != PartScreenshot {
		return part + ".json"
	}
	if screenshotType == "image/png" {
		return "screenshot.png"
	}
	return "screenshot.jpg"
}

func partSummary(part string) string {
	switch part {
	case PartDevice:
		return "device and app"
	case PartLogs:
		return "recent app events (codes and typed fields)"
	case PartErrors:
		return "recent errors"
	case PartPlayback:
		return "what was playing (ids only, never titles)"
	default:
		return "the app's own view"
	}
}

func sectionSummary(section string) string {
	switch section {
	case SectionServer:
		return "version and component health"
	case SectionJobs:
		return "job queue"
	case SectionServerErrors:
		return "errors for this client"
	default:
		return "playback sessions for this report"
	}
}

func valueOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// RenderEntries is a logs or errors part as a table (time, event, details),
// or "" for any other part or one that does not read. Every value in it is
// typed, so the table holds no free text either.
func RenderEntries(part string, content []byte) string {
	if part != PartLogs && part != PartErrors {
		return ""
	}
	var document struct {
		Entries []map[string]any `json:"entries"`
	}
	if json.Unmarshal(content, &document) != nil {
		return ""
	}
	rows := [][3]string{{"time", "event", "details"}}
	for _, entry := range document.Entries {
		at, _ := entry["time"].(string)
		var event string
		details := map[string]any{}
		if part == PartLogs {
			event, _ = entry["event"].(string)
			if level, _ := entry["level"].(string); level != "" {
				event = level + " " + event
			}
			if fields, ok := entry["fields"].(map[string]any); ok {
				details = fields
			}
		} else {
			source, _ := entry["source"].(string)
			code, _ := entry["code"].(string)
			event = source + " " + code
			for key, value := range entry {
				if key != "time" && key != "source" && key != "code" {
					details[key] = value
				}
			}
		}
		rows = append(rows, [3]string{at, event, renderDetails(details)})
	}
	widths := [2]int{}
	for _, row := range rows {
		widths[0], widths[1] = max(widths[0], len(row[0])), max(widths[1], len(row[1]))
	}
	var builder strings.Builder
	for _, row := range rows {
		fmt.Fprintf(&builder, "%-*s  %-*s  %s\n", widths[0], row[0], widths[1], row[1], row[2])
	}
	return builder.String()
}

// renderDetails is name=value pairs in name order.
func renderDetails(fields map[string]any) string {
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	pairs := make([]string, 0, len(names))
	for _, name := range names {
		pairs = append(pairs, fmt.Sprintf("%s=%v", name, fields[name]))
	}
	return strings.Join(pairs, " ")
}
