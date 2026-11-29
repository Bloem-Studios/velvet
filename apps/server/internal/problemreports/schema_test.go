package problemreports

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var schemaFixturePath = filepath.Join("..", "..", "api", "fixtures", "problem-report-schema.json")

// writeSchemaFixture regenerates the fixture's schema keys from Schema() and
// each case's expected output from the server's own sanitizing (review the
// diff!): VELVET_WRITE_PROBLEM_REPORT_SCHEMA=1 go test -run TestSchemaFixture.
var writeSchemaFixture = os.Getenv("VELVET_WRITE_PROBLEM_REPORT_SCHEMA") == "1"

type schemaCase struct {
	Name        string          `json:"name"`
	Part        string          `json:"part"`
	ServerHosts []string        `json:"serverHosts,omitempty"`
	Input       json.RawMessage `json:"input"`
	Expected    json.RawMessage `json:"expected,omitempty"`
	Redactions  int             `json:"redactions"`
	SessionIDs  []string        `json:"sessionIds"`
	RequestIDs  []string        `json:"requestIds"`
}

func readSchemaFixture(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile(schemaFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func canonical(t *testing.T, raw []byte) string {
	t.Helper()
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(value)
	return string(out)
}

// The schema clients follow is the one the server enforces: every schema key
// of the shared fixture is exactly Schema().
func TestSchemaFixtureMatchesTheServerSchema(t *testing.T) {
	fixture := readSchemaFixture(t)
	schema, err := json.Marshal(Schema())
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(schema, &keys)
	if writeSchemaFixture {
		for key, value := range keys {
			fixture[key] = value
		}
		var cases []schemaCase
		_ = json.Unmarshal(fixture["cases"], &cases)
		for index, item := range cases {
			part, err := SanitizeJSONPart(context.Background(), item.Part, item.Input,
				PartOptions{Names: NewServerNames(item.ServerHosts)})
			if err != nil {
				t.Fatalf("%s: %v", item.Name, err)
			}
			cases[index].Expected = part.Content
			cases[index].Redactions = part.Redactions
			cases[index].SessionIDs = nonEmpty(part.SessionIDs)
			cases[index].RequestIDs = nonEmpty(part.RequestIDs)
		}
		fixture["cases"], _ = json.Marshal(cases)
		out, _ := json.MarshalIndent(fixture, "", "  ")
		if err := os.WriteFile(schemaFixturePath, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	for key, value := range keys {
		if got, want := canonical(t, fixture[key]), canonical(t, value); got != want {
			t.Errorf("fixture %s differs from the server schema:\n got %s\nwant %s", key, got, want)
		}
	}
}

// Parts as clients could send them: only typed values stay. Web runs the
// same cases and must give the same bytes, counts and ids.
func TestPartSanitizingMatchesTheSharedSchemaCases(t *testing.T) {
	var cases []schemaCase
	if err := json.Unmarshal(readSchemaFixture(t)["cases"], &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 10 {
		t.Fatalf("only %d schema cases", len(cases))
	}
	for _, item := range cases {
		t.Run(item.Name, func(t *testing.T) {
			options := PartOptions{Names: NewServerNames(item.ServerHosts)}
			part, err := SanitizeJSONPart(context.Background(), item.Part, item.Input, options)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := canonical(t, part.Content), canonical(t, item.Expected); got != want {
				t.Errorf("\n got %s\nwant %s", got, want)
			}
			if part.Redactions != item.Redactions {
				t.Errorf("redactions = %d, want %d", part.Redactions, item.Redactions)
			}
			if strings.Join(nonEmpty(part.SessionIDs), ",") != strings.Join(item.SessionIDs, ",") ||
				strings.Join(nonEmpty(part.RequestIDs), ",") != strings.Join(item.RequestIDs, ",") {
				t.Errorf("ids = %v %v, want %v %v", part.SessionIDs, part.RequestIDs, item.SessionIDs, item.RequestIDs)
			}
			again, err := SanitizeJSONPart(context.Background(), item.Part, part.Content, options)
			if err != nil || again.Redactions != 0 || canonical(t, again.Content) != canonical(t, part.Content) {
				t.Errorf("sanitizing the output again changed it: %s (%d)", again.Content, again.Redactions)
			}
		})
	}
}

func nonEmpty(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

// No free text reaches a stored part, whatever a client puts where: the
// owner's own example, a console line full of secrets, is not stored at all.
func TestNoFreeTextReachesAStoredPart(t *testing.T) {
	line := "password=hunter2 at alice:pw@10.0.0.1"
	raw := []byte(`{"eventsVersion":1,"entries":[
		{"time":"2026-11-19T10:00:00Z","level":"error","source":"console","event":"console.error","message":"` + line + `","fields":{"count":1,"args":"` + line + `"}},
		{"time":"2026-11-19T10:00:01Z","level":"error","source":"console","event":"` + line + `"},
		{"time":"2026-11-19T10:00:02Z","level":"error","source":"app","event":"app.uncaught_error","fields":{"errorClass":"` + line + `"},"stack":"` + line + `"}]}`)
	part, err := SanitizeJSONPart(context.Background(), PartLogs, raw, PartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"hunter2", "alice", "10.0.0.1", "password", "pw@"} {
		if strings.Contains(string(part.Content), leaked) {
			t.Errorf("stored logs hold %q: %s", leaked, part.Content)
		}
	}
	errorsPart, err := SanitizeJSONPart(context.Background(), PartErrors, []byte(`{"entries":[
		{"time":"2026-11-19T10:00:00Z","source":"app","code":"uncaught_error","message":"`+line+`"}]}`), PartOptions{})
	if err != nil || strings.Contains(string(errorsPart.Content), "hunter2") || !strings.Contains(string(errorsPart.Content), "uncaught_error") {
		t.Errorf("errors = %s, %v", errorsPart.Content, err)
	}
}

func TestSanitizeJSONPartRefusesWhatTheSchemaCannotHold(t *testing.T) {
	for name, raw := range map[string]string{
		"not an object":   `["entries"]`,
		"two documents":   `{"entries":[]}{"entries":[]}`,
		"too many errors": `{"entries":[` + strings.Repeat(`{},`, MaxErrorEntries) + `{}]}`,
		"invalid utf8":    "{\"entries\":[\"\xff\"]}",
	} {
		if _, err := SanitizeJSONPart(context.Background(), PartErrors, []byte(raw), PartOptions{}); !errors.Is(err, ErrInvalidPart) {
			t.Errorf("%s: err = %v, want ErrInvalidPart", name, err)
		}
	}
	if _, err := SanitizeJSONPart(context.Background(), PartScreenshot, []byte(`{}`), PartOptions{}); !errors.Is(err, ErrInvalidPart) {
		t.Errorf("screenshot as JSON: err = %v", err)
	}
	// Shapes the schema does not have are dropped, not stored.
	part, err := SanitizeJSONPart(context.Background(), PartErrors,
		[]byte(`{"entries":[[[[[[[[[[[1]]]]]]]]]]],"cookies":"x"}`), PartOptions{})
	if err != nil || string(part.Content) != `{"entries":[]}` || part.Redactions != 2 {
		t.Errorf("content = %s (%d), %v", part.Content, part.Redactions, err)
	}
}

// A part stops being sanitized when its request ends.
func TestSanitizeJSONPartStopsWhenTheRequestEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := SanitizeJSONPart(ctx, PartLogs, []byte(`{"entries":[]}`), PartOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

// A route is kept only as one of the server's own, written as the server
// writes it, whatever the client named its parameters.
func TestRoutesAreKeptOnlyAsTheServersOwn(t *testing.T) {
	routes := NewRouteSet([]string{"GET /api/v1/scenes/{sceneId}", "POST /api/v1/problem-reports/{reportId}/finish", "/api/"})
	for route, want := range map[string]string{
		"GET /api/v1/scenes/{id}":                   "GET /api/v1/scenes/{sceneId}",
		"GET /api/v1/scenes/{sceneId}":              "GET /api/v1/scenes/{sceneId}",
		"POST /api/v1/problem-reports/{x}/finish":   "POST /api/v1/problem-reports/{reportId}/finish",
		"DELETE /api/v1/scenes/{sceneId}":           "",
		"GET /api/v1/scenes/0195f3a2":               "",
		"GET /api/v1/scenes/{sceneId}?token=abc":    "",
		"/api/":                                     "",
		"GET /api/v1/performers/alice@example.com/": "",
	} {
		got, ok := routes.Canonical(route)
		if got != want || ok != (want != "") {
			t.Errorf("Canonical(%q) = %q, %v; want %q", route, got, ok, want)
		}
	}
	// A nil set is Core's own published routes.
	var published *RouteSet
	if got, ok := published.Canonical("GET /api/v1/scenes/{id}"); !ok || got != "GET /api/v1/scenes/{sceneId}" {
		t.Errorf("a nil set is DefaultRoutes: %q %v", got, ok)
	}
	if _, ok := published.Canonical("GET /api/v1/anything/{id}"); ok {
		t.Error("a route Core does not serve was kept")
	}
}

// Every field type an event names exists, every event's source and level are
// known, and every schema string is an enum or a known format.
func TestTheSchemaIsClosed(t *testing.T) {
	for name, event := range Events {
		if !inSet(LogSources, event.Source) || !inSet(LogLevels, event.Level) || !strings.HasPrefix(name, event.Source+".") {
			t.Errorf("event %s: %+v", name, event)
		}
		for _, field := range event.Fields {
			if FieldTypes[field] == nil {
				t.Errorf("event %s names unknown field %s", name, field)
			}
		}
	}
	var walk func(path string, node *Node)
	walk = func(path string, node *Node) {
		switch node.Type {
		case "string":
			if node.Enum == nil && node.List == "" && Formats[node.Format] == "" {
				t.Errorf("%s is free text", path)
			}
		case "integer", "number":
			if node.Minimum == nil || node.Maximum == nil {
				t.Errorf("%s is unbounded", path)
			}
		case "array":
			if node.MaxItems < 1 {
				t.Errorf("%s has no item limit", path)
			}
			walk(path+"[]", node.Items)
		}
		for name, field := range node.Fields {
			walk(path+"."+name, field)
		}
		for _, alternative := range node.AnyOf {
			walk(path, alternative)
		}
	}
	for name, node := range PartSchemas {
		walk(name, node)
	}
	for name, node := range FieldTypes {
		walk("fieldTypes."+name, node)
	}
	for name, node := range ErrorCodes {
		walk("errorCodes."+name, node)
	}
}
