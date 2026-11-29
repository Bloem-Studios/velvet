package deployment

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// pathFilteredWorkflows are the workflows whose jobs run only when their
// inputs changed (docs/ci.md), with the jobs that run on every
// push.
var pathFilteredWorkflows = map[string][]string{
	"ci.yml":   {"workflows", "monorepo"},
	"perf.yml": nil,
}

// ciAreas are the areas scripts/ci/changed-areas.mjs decides.
var ciAreas = map[string]bool{"server": true, "web": true, "native": true, "perf_server": true, "perf_web": true}

var areaCondition = regexp.MustCompile(`^needs\.changes\.outputs\.([a-z_]+) == 'true'$`)

// A path filter must never drop a check silently. In each filtered workflow
// a newer push cancels the run it supersedes; `changes` decides the areas;
// every other job either always runs or runs exactly when its area changed
// and depends on `changes`; and `result`, the check a branch protection
// requires, runs whatever happened, needs every other job, and verifies each
// against the same area its condition names. It catches a job added without a
// condition, a job left out of the result (so no longer required), a
// condition and a verification that disagree, and a lost cancellation. In
// memory, a few milliseconds.
func TestPathFiltersNeverDropACheckSilently(t *testing.T) {
	for workflow, always := range pathFilteredWorkflows {
		problems, err := pathFilterProblems(workflow, mustRead(t, "../../../../.github/workflows/"+workflow), always)
		if err != nil {
			t.Fatal(err)
		}
		for _, problem := range problems {
			t.Error(problem)
		}
	}
}

// The contract fails each way a filtered workflow can drop a check.
func TestPathFilterContractCatchesEveryGap(t *testing.T) {
	container := "    container: debian:trixie-slim\n"
	workflow := func(test, result, verify string, extraJobs string) string {
		return "concurrency:\n  group: ${{ github.workflow }}-${{ github.event_name }}-${{ github.ref }}\n" +
			"  cancel-in-progress: " + supersededRunsCancelled + "\n" +
			"jobs:\n  changes:\n    runs-on: ubuntu-latest\n" + container + "    steps: []\n" +
			"  test:\n    runs-on: ubuntu-latest\n" + test + container + "    steps: []\n" +
			"  lint:\n    runs-on: ubuntu-latest\n" + container + "    steps: []\n" + extraJobs +
			"  result:\n    runs-on: ubuntu-latest\n" + result + container +
			"    steps:\n      - run: >-\n          node scripts/ci/changed-areas.mjs --verify\n          " + verify + "\n"
	}
	gated := "    needs: changes\n    if: needs.changes.outputs.server == 'true'\n"
	result := "    if: always()\n    needs: [changes, test, lint]\n"
	verify := "test=server lint=always"
	for name, test := range map[string]struct {
		workflow string
		problems int
	}{
		"every job gated or always, all verified": {workflow(gated, result, verify, ""), 0},
		"a job without a condition":               {workflow("    needs: changes\n", result, verify, ""), 1},
		"a condition on an unknown area": {workflow("    needs: changes\n    if: needs.changes.outputs.servr == 'true'\n",
			result, verify, ""), 1},
		"a gated job that does not need changes": {workflow("    if: needs.changes.outputs.server == 'true'\n",
			result, verify, ""), 1},
		"a job the result does not need": {workflow(gated, "    if: always()\n    needs: [changes, test]\n",
			"test=server", ""), 2},
		"a result that does not always run": {workflow(gated, "    needs: [changes, test, lint]\n", verify, ""), 1},
		"verified under another area":       {workflow(gated, result, "test=web lint=always", ""), 1},
		"a job not verified":                {workflow(gated, result, "lint=always", ""), 1},
		"a new ungated job": {workflow(gated, "    if: always()\n    needs: [changes, test, lint, extra]\n",
			verify+" extra=always", "  extra:\n    runs-on: ubuntu-latest\n"+container+"    steps: []\n"), 1},
	} {
		got, err := pathFilterProblems("test.yml", []byte(test.workflow), []string{"lint"})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got) != test.problems {
			t.Errorf("%s: %d problems %q, want %d", name, len(got), got, test.problems)
		}
	}
	base := workflow(gated, result, verify, "")
	for name, broken := range map[string]string{
		"a run a newer push does not cancel": strings.Replace(base, "cancel-in-progress: "+supersededRunsCancelled,
			"cancel-in-progress: false", 1),
		"a manual run a push can cancel": strings.Replace(base, "cancel-in-progress: "+supersededRunsCancelled,
			"cancel-in-progress: true", 1),
		"a manual run in the push's group": strings.Replace(base, "-${{ github.event_name }}", "", 1),
	} {
		if got, _ := pathFilterProblems("test.yml", []byte(broken), []string{"lint"}); len(got) != 1 {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// supersededRunsCancelled is the only cancellation a filtered workflow may
// use: a push or a pull request cancels the run it supersedes, and a manual
// full run is never cancelled.
const supersededRunsCancelled = "${{ github.event_name != 'workflow_dispatch' }}"

type pathFilteredWorkflow struct {
	Concurrency struct {
		Group            string `yaml:"group"`
		CancelInProgress string `yaml:"cancel-in-progress"`
	} `yaml:"concurrency"`
	Jobs map[string]struct {
		Needs yaml.Node `yaml:"needs"`
		If    string    `yaml:"if"`
		Steps []struct {
			Run string `yaml:"run"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

func pathFilterProblems(name string, content []byte, always []string) ([]string, error) {
	var workflow pathFilteredWorkflow
	if err := yaml.Unmarshal(content, &workflow); err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	var problems []string
	if workflow.Concurrency.CancelInProgress != supersededRunsCancelled ||
		!strings.Contains(workflow.Concurrency.Group, "github.ref") {
		problems = append(problems, name+": a newer push to the same ref does not cancel the run it supersedes")
	}
	// A push and a manual run on the same branch share a group unless the
	// event is part of it, and the push would cancel the manual full run.
	if !strings.Contains(workflow.Concurrency.Group, "github.event_name") {
		problems = append(problems, name+": a push can cancel a manual full run (the event is not in the group)")
	}
	if _, ok := workflow.Jobs["changes"]; !ok {
		return append(problems, name+": no changes job"), nil
	}
	result, ok := workflow.Jobs["result"]
	if !ok {
		return append(problems, name+": no result job"), nil
	}
	alwaysJob := map[string]bool{}
	for _, job := range always {
		alwaysJob[job] = true
	}
	areas := map[string]string{}
	for job, definition := range workflow.Jobs {
		if job == "changes" || job == "result" {
			continue
		}
		if alwaysJob[job] {
			areas[job] = "always"
			if definition.If != "" {
				problems = append(problems, fmt.Sprintf("%s/%s: runs on every push, but has a condition %q", name, job, definition.If))
			}
			continue
		}
		match := areaCondition.FindStringSubmatch(strings.TrimSpace(definition.If))
		if match == nil || !ciAreas[match[1]] {
			problems = append(problems, fmt.Sprintf("%s/%s: runs for no known area (if: %q)", name, job, definition.If))
			continue
		}
		areas[job] = match[1]
		if !nodeNames(definition.Needs)["changes"] {
			problems = append(problems, fmt.Sprintf("%s/%s: its condition reads changes, which it does not need", name, job))
		}
	}
	if strings.TrimSpace(result.If) != "always()" {
		problems = append(problems, fmt.Sprintf("%s/result: does not run whatever the other jobs did (if: %q)", name, result.If))
	}
	needed := nodeNames(result.Needs)
	verified := map[string]string{}
	for _, step := range result.Steps {
		fields := strings.Fields(step.Run)
		for index, field := range fields {
			if field != "--verify" {
				continue
			}
			for _, pair := range fields[index+1:] {
				job, area, _ := strings.Cut(pair, "=")
				verified[job] = area
			}
		}
	}
	var jobs []string
	for job := range areas {
		jobs = append(jobs, job)
	}
	sort.Strings(jobs)
	for _, job := range jobs {
		if !needed[job] {
			problems = append(problems, fmt.Sprintf("%s/result: does not need %s, so its result is not required", name, job))
		}
		if verified[job] != areas[job] {
			problems = append(problems, fmt.Sprintf("%s/result: verifies %s as %q, but it runs for %q", name, job, verified[job], areas[job]))
		}
	}
	if !needed["changes"] {
		problems = append(problems, name+"/result: does not need changes")
	}
	return problems, nil
}

// nodeNames reads a job's needs, a name or a list of names.
func nodeNames(node yaml.Node) map[string]bool {
	names := map[string]bool{}
	switch node.Kind {
	case yaml.ScalarNode:
		names[node.Value] = true
	case yaml.SequenceNode:
		for _, item := range node.Content {
			names[item.Value] = true
		}
	}
	return names
}
