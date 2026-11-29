package httpapi

import (
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/problemreports"
)

// The routes a report may name are Core's own API routes,
// published as problemreports.APIRoutes and in the shared schema fixture, so
// Web keeps exactly the routes Core keeps. Every one is a route pattern. When
// routes change, regenerate (see TestAPIErrorCodesAreTheServersOwn).
func TestReportableRoutesAreTheServersOwn(t *testing.T) {
	handler := &Handler{}
	seen := map[string]bool{}
	for _, entry := range handler.routeTable() {
		if strings.HasPrefix(entry.path, "/api/v1/") {
			seen[entry.pattern()] = true
		}
	}
	routes := make([]string, 0, len(seen))
	for route := range seen {
		routes = append(routes, route)
	}
	sort.Strings(routes)
	if os.Getenv("VELVET_WRITE_PROBLEM_REPORT_SCHEMA") == "1" {
		writeCodes(t, "api_routes.go", "APIRoutes", "Core's own API routes", routes)
		return
	}
	if got, want := strings.Join(problemreports.APIRoutes, ","), strings.Join(routes, ","); got != want {
		t.Fatalf("problemreports.APIRoutes is not Core's route table; regenerate it (see TestAPIErrorCodesAreTheServersOwn)")
	}
	for _, route := range routes {
		if got, ok := problemreports.DefaultRoutes.Canonical(route); !ok || got != route {
			t.Errorf("route %q is not reportable (%q, %v)", route, got, ok)
		}
	}
}
