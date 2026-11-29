package problemreports

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Part names, in display order. Nothing else is accepted.
const (
	PartDevice     = "device"
	PartLogs       = "logs"
	PartErrors     = "errors"
	PartPlayback   = "playback"
	PartScreenshot = "screenshot"
)

// Parts lists every accepted part in display order.
var Parts = []string{PartDevice, PartLogs, PartErrors, PartPlayback, PartScreenshot}

// Limits from the design (fixed; only retention and quotas are settings).
const (
	MaxManifestBytes = 64 << 10
	// MaxTextBytes bounds the four JSON parts together, uncompressed.
	MaxTextBytes = 1 << 20
	// MaxScreenshotBytes bounds the screenshot after re-encoding.
	MaxScreenshotBytes = 2 << 20
	// MaxScreenshotUploadBytes bounds the screenshot as the client sends it.
	MaxScreenshotUploadBytes = 3 << 20
	MaxReportBytes           = 4 << 20
	// ChunkBytes is the largest upload request, under 1 MiB proxy caps.
	ChunkBytes            = 768 << 10
	MaxDescriptionRunes   = 2000
	MaxScreenshotLongEdge = 2560
	MaxLogEntries         = 2000
	MaxErrorEntries       = 50
	PerAccountBytes       = 40 << 20
	MaxJSONDepth          = 8
	maxJSONObjectKeys     = 200
)

// IsPart reports whether name is an accepted part.
func IsPart(name string) bool {
	for _, part := range Parts {
		if part == name {
			return true
		}
	}
	return false
}

// IsTextPart reports whether name is one of the JSON parts.
func IsTextPart(name string) bool { return IsPart(name) && name != PartScreenshot }

// MaxRecentSessions bounds playback.recentSessions.
const MaxRecentSessions = 5

// ErrInvalidPart reports a part that fails its schema or size checks.
var ErrInvalidPart = errors.New("invalid problem report part")

// SanitizedPart is a JSON part after validation against its schema.
type SanitizedPart struct {
	Content []byte
	// Redactions counts every value the schema dropped: a field it does not
	// list, a value of the wrong type, out of bounds, not in its enum or
	// format, or one a redaction rule would change.
	Redactions int
	// SessionIDs and RequestIDs are what the server snapshot may look up.
	SessionIDs []string
	RequestIDs []string
}

// PartOptions are what the server knows when it checks a part: its own
// names (no value naming them is kept), its own routes (a route is kept only
// as one of them; nil is DefaultRoutes) and the request ids it issued to the
// sender (a request id is kept only when it is one; nil checks the format
// alone, as a client does).
type PartOptions struct {
	Names          *ServerNames
	Routes         *RouteSet
	KnownRequestID func(string) bool
}

// SanitizeJSONPart validates a JSON part against its schema (PartSchemas)
// and re-encodes it canonically: every value it keeps is typed, so nothing is
// redacted, only kept or dropped. It stops when ctx ends, between values.
func SanitizeJSONPart(ctx context.Context, part string, raw []byte, options PartOptions) (SanitizedPart, error) {
	schema, ok := PartSchemas[part]
	if !ok || !utf8.Valid(raw) {
		return SanitizedPart{}, ErrInvalidPart
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var document map[string]any
	if err := decoder.Decode(&document); err != nil || document == nil {
		return SanitizedPart{}, ErrInvalidPart
	}
	if decoder.More() {
		return SanitizedPart{}, ErrInvalidPart
	}
	walker := schemaWalker{ctx: ctx, options: options}
	cleaned, keep, err := walker.value(schema, document, "", 0, nil)
	if err != nil {
		return SanitizedPart{}, err
	}
	if !keep {
		cleaned = map[string]any{}
	}
	content, err := json.Marshal(cleaned)
	if err != nil {
		return SanitizedPart{}, ErrInvalidPart
	}
	return SanitizedPart{Content: content, Redactions: walker.dropped,
		SessionIDs: uniqueSorted(walker.sessionIDs), RequestIDs: uniqueSorted(walker.requestIDs)}, nil
}

type schemaWalker struct {
	ctx                    context.Context
	options                PartOptions
	dropped                int
	sessionIDs, requestIDs []string
}

// value cleans value against node; key is its field name and siblings the
// object it is in (an event's fields and an error's code depend on them). It
// reports false when the value is dropped.
func (walker *schemaWalker) value(node *Node, value any, key string, depth int, siblings map[string]any) (any, bool, error) {
	if err := walker.ctx.Err(); err != nil {
		return nil, false, err
	}
	if depth > MaxJSONDepth {
		return nil, false, fmt.Errorf("%w: nested too deeply", ErrInvalidPart)
	}
	switch node.Type {
	case "object":
		typed, ok := value.(map[string]any)
		if !ok {
			return walker.drop()
		}
		return walker.object(node, typed, depth)
	case "array":
		typed, ok := value.([]any)
		if !ok {
			return walker.drop()
		}
		if len(typed) > node.MaxItems {
			return nil, false, fmt.Errorf("%w: more than %d items", ErrInvalidPart, node.MaxItems)
		}
		cleaned := make([]any, 0, len(typed))
		for _, item := range typed {
			next, keep, err := walker.value(node.Items, item, "", depth+1, nil)
			if err != nil {
				return nil, false, err
			}
			if keep {
				cleaned = append(cleaned, next)
			}
		}
		return cleaned, true, nil
	case "anyOf":
		for _, alternative := range node.AnyOf {
			trial := *walker
			if next, keep, err := trial.value(alternative, value, key, depth, siblings); err == nil && keep {
				*walker = trial
				return next, true, nil
			}
		}
		return walker.drop()
	case "eventFields":
		name, _ := siblings["event"].(string)
		event, known := Events[name]
		typed, ok := value.(map[string]any)
		if !known || !ok {
			return walker.drop()
		}
		fields := make(map[string]*Node, len(event.Fields))
		for field, kind := range event.Fields {
			fields[field] = FieldTypes[kind]
		}
		return walker.object(&Node{Type: "object", Fields: fields}, typed, depth)
	case "errorCode":
		source, _ := siblings["source"].(string)
		codes, known := ErrorCodes[source]
		if !known {
			return walker.drop()
		}
		return walker.value(codes, value, key, depth, siblings)
	case "string":
		typed, ok := value.(string)
		if ok && node.List != "" && node.Fallback != "" && typed != node.Fallback && !InList(node.List, typed) {
			// A code not on its closed list is "other", whatever it said.
			walker.dropped++
			return node.Fallback, true, nil
		}
		if !ok || !walker.validString(node, key, typed) {
			return walker.drop()
		}
		if node.Format == "routePattern" {
			canonical, known := walker.options.Routes.Canonical(typed)
			if !known {
				return walker.drop()
			}
			typed = canonical
		}
		return typed, true, nil
	case "integer", "number":
		typed, ok := value.(json.Number)
		if !ok {
			return walker.drop()
		}
		if node.Type == "integer" {
			// Any finite, mathematically integral value in bounds, whatever its
			// JSON form (1000, 1000.0, 1e3), and never one of an address's size.
			parsed, err := strconv.ParseFloat(typed.String(), 64)
			if err != nil || math.IsInf(parsed, 0) || parsed != math.Trunc(parsed) || !within(node, parsed) ||
				math.Abs(parsed) >= numberCeiling {
				return walker.drop()
			}
			return int64(parsed), true, nil
		}
		parsed, err := typed.Float64()
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || !within(node, parsed) {
			return walker.drop()
		}
		return parsed, true, nil
	case "boolean":
		if typed, ok := value.(bool); ok {
			return typed, true, nil
		}
		return walker.drop()
	}
	return walker.drop()
}

// object keeps only node's fields, the ones that depend on a sibling after
// the others; it drops the object when a required field did not survive or
// its check fails.
func (walker *schemaWalker) object(node *Node, value map[string]any, depth int) (any, bool, error) {
	if len(value) > maxJSONObjectKeys {
		return nil, false, fmt.Errorf("%w: object has too many fields", ErrInvalidPart)
	}
	names := make([]string, 0, len(value))
	for name := range value {
		names = append(names, name)
	}
	// Independent fields first, in a fixed order, so the dropped count and
	// the ids collected never depend on map order.
	sort.SliceStable(names, func(i, j int) bool {
		return !dependent(node.Fields[names[i]]) && dependent(node.Fields[names[j]]) ||
			dependent(node.Fields[names[i]]) == dependent(node.Fields[names[j]]) && names[i] < names[j]
	})
	cleaned := make(map[string]any, len(value))
	for _, name := range names {
		field, listed := node.Fields[name]
		if !listed {
			// Not this object's field: the name could itself be a value.
			walker.dropped++
			continue
		}
		next, keep, err := walker.value(field, value[name], name, depth+1, cleaned)
		if err != nil {
			return nil, false, err
		}
		if keep {
			cleaned[name] = next
		}
	}
	for _, name := range node.Required {
		if _, ok := cleaned[name]; !ok {
			return walker.drop()
		}
	}
	if node.Check == "event" {
		event := Events[cleaned["event"].(string)]
		if cleaned["source"] != event.Source || cleaned["level"] != event.Level {
			return walker.drop()
		}
	}
	return cleaned, true, nil
}

func dependent(node *Node) bool {
	return node != nil && (node.Type == "eventFields" || node.Type == "errorCode")
}

func (walker *schemaWalker) drop() (any, bool, error) {
	walker.dropped++
	return nil, false, nil
}

func within(node *Node, value float64) bool {
	return (node.Minimum == nil || value >= *node.Minimum) && (node.Maximum == nil || value <= *node.Maximum)
}

// validString reports whether value is node's: one of its enum, or in its
// format and left exactly as it is by every redaction rule, the server's own
// names included (fail closed). It collects session and request ids.
func (walker *schemaWalker) validString(node *Node, key, value string) bool {
	if node.Enum != nil {
		for _, allowed := range node.Enum {
			if value == allowed {
				return true
			}
		}
		return false
	}
	if node.List != "" {
		return InList(node.List, value) || (node.Fallback != "" && value == node.Fallback)
	}
	if !ValidFormat(node.Format, value) {
		return false
	}
	if node.Format != "routePattern" {
		redacted, _ := redact(value, redactOptions{names: walker.options.Names, versionPath: node.Format == "version"})
		if redacted != value {
			return false
		}
	}
	switch {
	case node.Format == "uuid" && key == "sessionId":
		walker.sessionIDs = append(walker.sessionIDs, value)
	case node.Format == "requestId":
		// Only an id Core itself issued to the sender is kept: one the client
		// chose names nothing on the server and could carry anything.
		if walker.options.KnownRequestID != nil && !walker.options.KnownRequestID(value) {
			return false
		}
		walker.requestIDs = append(walker.requestIDs, value)
	}
	return true
}

// TypedString is value when it is in format and no redaction rule, names
// included, would change it; otherwise "". The server snapshot holds its own
// strings to the same rule.
func TypedString(format, value string, names *ServerNames) string {
	if !ValidFormat(format, value) {
		return ""
	}
	if redacted, _ := redact(value, redactOptions{names: names, versionPath: format == "version"}); redacted != value {
		return ""
	}
	return value
}

// SanitizeDescription bounds and redacts the user's "What happened?" text
// (names are the user's own server's).
func SanitizeDescription(text string, names *ServerNames) (string, int, error) {
	if !utf8.ValidString(text) {
		return "", 0, ErrInvalidPart
	}
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) > MaxDescriptionRunes {
		return "", 0, fmt.Errorf("%w: description is longer than %d characters", ErrInvalidPart, MaxDescriptionRunes)
	}
	redacted, count := RedactWith(text, names)
	return redacted, count, nil
}

func uniqueSorted(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	sort.Strings(values)
	out := values[:1]
	for _, value := range values[1:] {
		if value != out[len(out)-1] {
			out = append(out, value)
		}
	}
	return out
}
