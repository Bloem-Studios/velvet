package deployment

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Two things a GitHub-hosted container job needs that a local run never shows:
//
//   - The checked-out workspace belongs to the runner's user while the job
//     container runs as root, so git refuses it ("detected dubious ownership")
//     unless the job marks $GITHUB_WORKSPACE safe. Every container job that
//     installs git does so in the same step.
//   - actions/setup-node downloads a Node binary that links libatomic.so.1,
//     which debian:trixie-slim does not ship. A slim job that uses setup-node
//     installs libatomic1.
func TestContainerJobsCanUseGitAndSetupNode(t *testing.T) {
	for _, workflow := range []string{"ci.yml", "perf.yml", "native-sdk.yml", "release-container.yml"} {
		problems, err := containerRuntimeProblems(workflow, mustRead(t, "../../../../.github/workflows/"+workflow))
		if err != nil {
			t.Fatal(err)
		}
		for _, problem := range problems {
			t.Error(problem)
		}
	}
}

func TestContainerRuntimeContractCatchesMissingSetup(t *testing.T) {
	slim := "debian:trixie-slim@sha256:" + strings.Repeat("a", 64)
	job := func(image, steps string) string {
		return "jobs:\n  a:\n    runs-on: ubuntu-latest\n    container:\n      image: " + image + "\n    steps:\n" + steps
	}
	install := func(packages string, safe bool) string {
		run := "      - run: |\n          apt-get install -y " + packages + "\n"
		if safe {
			run += "          git config --global --add safe.directory \"$GITHUB_WORKSPACE\"\n"
		}
		return run
	}
	node := "      - uses: actions/setup-node@v6\n"
	for name, test := range map[string]struct {
		workflow string
		problems int
	}{
		"git marked safe":               {job(slim, install("git", true)), 0},
		"git not marked safe":           {job(slim, install("git", false)), 1},
		"setup-node with libatomic1":    {job(slim, install("libatomic1 git", true)+node), 0},
		"setup-node without libatomic1": {job(slim, install("git", true)+node), 1},
		"setup-node in a full image":    {job("node:26-trixie-slim@sha256:"+strings.Repeat("b", 64), node), 0},
		"no git, no setup-node":         {job(slim, "      - run: echo ok\n"), 0},
	} {
		got, err := containerRuntimeProblems("test.yml", []byte(test.workflow))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got) != test.problems {
			t.Errorf("%s: %d problems %q, want %d", name, len(got), got, test.problems)
		}
	}
}

func containerRuntimeProblems(workflow string, contents []byte) ([]string, error) {
	var parsed ciWorkflow
	if err := yaml.Unmarshal(contents, &parsed); err != nil {
		return nil, fmt.Errorf("%s: %w", workflow, err)
	}
	var problems []string
	for name, job := range parsed.Jobs {
		image := containerImage(job.Container)
		if image == "" {
			continue
		}
		var installsGit, marksSafe, setupNode, libatomic bool
		for _, step := range job.Steps {
			for _, line := range strings.Split(step.Run, "\n") {
				if strings.Contains(line, "apt-get install") {
					for _, field := range strings.Fields(line) {
						installsGit = installsGit || field == "git"
						libatomic = libatomic || field == "libatomic1"
					}
				}
				marksSafe = marksSafe || (strings.Contains(line, "safe.directory") && strings.Contains(line, "GITHUB_WORKSPACE"))
			}
			setupNode = setupNode || strings.HasPrefix(step.Uses, "actions/setup-node@")
		}
		if installsGit && !marksSafe {
			problems = append(problems, fmt.Sprintf("%s/%s installs git but never marks $GITHUB_WORKSPACE safe", workflow, name))
		}
		if setupNode && strings.HasPrefix(image, "debian:trixie-slim") && !libatomic {
			problems = append(problems, fmt.Sprintf("%s/%s uses setup-node in %s without libatomic1", workflow, name, strings.SplitN(image, "@", 2)[0]))
		}
	}
	sort.Strings(problems)
	return problems, nil
}
