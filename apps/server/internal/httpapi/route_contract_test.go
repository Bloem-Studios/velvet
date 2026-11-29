package httpapi

import (
	"bufio"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// nonAPIRoutes are served but deliberately outside the published API
// contract.
var nonAPIRoutes = map[string]string{
	"GET /healthz":                          "process liveness probe for orchestrators",
	"GET /readyz":                           "process readiness probe for orchestrators",
	"GET /api/v1/admin/debug/pprof/":        "operator profiling, off unless VELVET_PPROF is set",
	"GET /api/v1/admin/debug/pprof/profile": "operator profiling, off unless VELVET_PPROF is set",
	"GET /api/v1/admin/debug/pprof/trace":   "operator profiling, off unless VELVET_PPROF is set",
	"GET /api/v1/admin/debug/pprof/symbol":  "operator profiling, off unless VELVET_PPROF is set",
	"POST /api/v1/admin/debug/pprof/symbol": "operator profiling, off unless VELVET_PPROF is set",
}

var (
	openAPIPathLine   = regexp.MustCompile(`^  (/[^:]*):\s*$`)
	openAPIMethodLine = regexp.MustCompile(`^    (get|head|post|put|patch|delete):`)
)

// publishedOperation is one operation in openapi.yaml.
type publishedOperation struct {
	pattern string
	// negotiated is true when the operation publishes a 426 response for an
	// unsupported Velvet-API-Version.
	negotiated bool
	// anonymous is true when the operation publishes `security: []`.
	anonymous bool
}

// openAPIOperations reads every operation in the published contract. The
// contract keeps paths at two spaces, methods at four, and responses at eight.
func openAPIOperations(t *testing.T) map[string]publishedOperation {
	t.Helper()
	file, err := os.Open(filepath.Join("..", "..", "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	operations := map[string]publishedOperation{}
	inPaths, path, current := false, "", ""
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "paths:":
			inPaths = true
		case inPaths && line != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "#"):
			inPaths = false
		case !inPaths:
		case openAPIPathLine.MatchString(line):
			path, current = openAPIPathLine.FindStringSubmatch(line)[1], ""
		case openAPIMethodLine.MatchString(line):
			current = strings.ToUpper(openAPIMethodLine.FindStringSubmatch(line)[1]) + " " + path
			operations[current] = publishedOperation{pattern: current}
		case current != "" && strings.HasPrefix(line, "        '426':"):
			operation := operations[current]
			operation.negotiated = true
			operations[current] = operation
		case current != "" && line == "      security: []":
			operation := operations[current]
			operation.anonymous = true
			operations[current] = operation
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(operations) == 0 {
		t.Fatal("no OpenAPI operations were read")
	}
	return operations
}

func TestRouteTableMatchesThePublishedContract(t *testing.T) {
	handler := NewTestHandler(t, Dependencies{PProf: true})
	served := map[string]bool{}
	for _, entry := range handler.routeTable() {
		if served[entry.pattern()] {
			t.Errorf("route %s is registered twice", entry.pattern())
		}
		served[entry.pattern()] = true
	}
	published := openAPIOperations(t)
	var unpublished, unserved []string
	for pattern := range served {
		if _, exempt := nonAPIRoutes[pattern]; !exempt {
			if _, ok := published[pattern]; !ok {
				unpublished = append(unpublished, pattern)
			}
		}
	}
	for operation := range published {
		if !served[operation] {
			unserved = append(unserved, operation)
		}
	}
	for pattern := range nonAPIRoutes {
		if !served[pattern] {
			t.Errorf("exempt route %s is not served; remove its exemption", pattern)
		}
		if _, ok := published[pattern]; ok {
			t.Errorf("exempt route %s is published; remove its exemption", pattern)
		}
	}
	slices.Sort(unpublished)
	slices.Sort(unserved)
	for _, pattern := range unpublished {
		t.Errorf("served but missing from openapi.yaml: %s", pattern)
	}
	for _, operation := range unserved {
		t.Errorf("published in openapi.yaml but not served: %s", operation)
	}
}

// A table route negotiates the API version exactly when its published
// operation documents the 426 answer.
func TestRouteVersionNegotiationMatchesThePublishedContract(t *testing.T) {
	published := openAPIOperations(t)
	if !slices.ContainsFunc(slices.Collect(maps.Values(published)),
		func(operation publishedOperation) bool { return operation.negotiated }) {
		t.Fatal("no published operation documents 426; the contract reader is broken")
	}
	for _, entry := range NewTestHandler(t, Dependencies{}).routeTable() {
		operation, ok := published[entry.pattern()]
		if !ok {
			continue
		}
		if bool(entry.negotiated) != operation.negotiated {
			t.Errorf("%s: route negotiates=%t, openapi.yaml publishes 426=%t",
				entry.pattern(), bool(entry.negotiated), operation.negotiated)
		}
	}
}

// Central authorization leaves alone exactly the operations the contract
// publishes without security requirements.
func TestRouteAuthorizationMatchesPublishedSecurity(t *testing.T) {
	published := openAPIOperations(t)
	if !slices.ContainsFunc(slices.Collect(maps.Values(published)),
		func(operation publishedOperation) bool { return operation.anonymous }) {
		t.Fatal("no published operation is anonymous; the contract reader is broken")
	}
	for _, entry := range NewTestHandler(t, Dependencies{}).routeTable() {
		operation, ok := published[entry.pattern()]
		if !ok {
			continue
		}
		if _, protected := entry.access.command(); protected == operation.anonymous {
			t.Errorf("%s: route protected=%t, openapi.yaml publishes security: []=%t",
				entry.pattern(), protected, operation.anonymous)
		}
	}
}
