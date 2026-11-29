package deployment

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// debianJobImage is a job container the project rule accepts: a digest-pinned
// Debian image.
var debianJobImage = regexp.MustCompile(
	`^(debian:trixie-slim|node:26-trixie-slim|golang:[0-9.]+-trixie|swift:[0-9.]+-trixie)@sha256:[0-9a-f]{64}$`)

// debianJobExceptions are the jobs allowed to run on the runner itself, with
// the reason.
var debianJobExceptions = map[string]string{
	"release-container.yml/rootless": "the host's rootless Docker daemon",
}

// Every job of the GitHub-hosted workflows that builds, lints, tests or runs
// our code does so in a pinned Debian container: the Ubuntu host only checks out, caches, uploads
// artifacts and runs the Docker daemon. The workflows are parsed as YAML and
// every job is checked, whatever its runner label (ubuntu-latest,
// ubuntu-24.04, a list, a matrix or an expression); only debianJobExceptions
// may run without a container. A container job's steps run in bash: with no
// shell, GitHub runs `sh -e`, and trixie-slim's sh is dash, which rejects
// `set -o pipefail`. The self-hosted transcode-hardware-conformance.yml is out
// of scope.
func TestCIRunsOurCodeInPinnedDebianContainers(t *testing.T) {
	for _, workflow := range []string{"ci.yml", "perf.yml", "native-sdk.yml", "release-container.yml"} {
		problems, err := debianContainerProblems(workflow, mustRead(t, "../../../../.github/workflows/"+workflow))
		if err != nil {
			t.Fatal(err)
		}
		for _, problem := range problems {
			t.Error(problem)
		}
	}
}

// The contract fails every way a job can leave its pinned Debian container or
// its bash, however its runner is spelled.
func TestDebianContainerContractCatchesEveryRunnerSpelling(t *testing.T) {
	pinned := "debian:trixie-slim@sha256:" + strings.Repeat("a", 64)
	job := func(runsOn, rest string) string {
		return "jobs:\n  a:\n    runs-on: " + runsOn + "\n" + rest + "    steps:\n      - run: echo ok\n"
	}
	bash := "    defaults:\n      run:\n        shell: bash\n"
	for name, test := range map[string]struct {
		workflow string
		problems int
	}{
		"a pinned Debian container with bash": {job("ubuntu-latest", "    container:\n      image: "+pinned+"\n"+bash), 0},
		"the short container form":            {job("ubuntu-latest", "    container: "+pinned+"\n"+bash), 0},
		"bash as the workflow's default": {"defaults:\n  run:\n    shell: bash\n" +
			job("ubuntu-latest", "    container: "+pinned+"\n"), 0},
		"ubuntu-24.04 without a container": {job("ubuntu-24.04", ""), 1},
		"a removed container":              {job("ubuntu-latest", bash), 1},
		"a matrix runner": {job("${{ matrix.os }}",
			"    strategy:\n      matrix:\n        os: [ubuntu-24.04]\n"), 1},
		"a runner list":          {job("[ubuntu-24.04, x64]", ""), 1},
		"an unpinned Debian tag": {job("ubuntu-latest", "    container:\n      image: debian:trixie-slim\n"+bash), 1},
		"a non-Debian image": {job("ubuntu-latest",
			"    container:\n      image: ubuntu:24.04@sha256:"+strings.Repeat("b", 64)+"\n"+bash), 1},
		"pipefail under dash (no shell)": {"jobs:\n  a:\n    runs-on: ubuntu-latest\n    container: " + pinned +
			"\n    steps:\n      - run: |\n          set -o pipefail\n          true\n", 1},
		"a step back on sh": {"jobs:\n  a:\n    runs-on: ubuntu-latest\n    container: " + pinned + "\n" + bash +
			"    steps:\n      - shell: sh\n        run: echo ok\n", 1},
		"sudo on the runner": {"jobs:\n  a:\n    runs-on: ubuntu-latest\n    container: " + pinned + "\n" + bash +
			"    steps:\n      - run: sudo true\n", 1},
	} {
		got, err := debianContainerProblems("test.yml", []byte(test.workflow))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got) != test.problems {
			t.Errorf("%s: %d problems %q, want %d", name, len(got), got, test.problems)
		}
	}
	// The exception names one job; any other job of that workflow is held to
	// the rule, and the exception lapses once its job has a container.
	exception := "jobs:\n  rootless:\n    runs-on: ubuntu-latest\n    steps: []\n  other:\n    runs-on: ubuntu-latest\n    steps: []\n"
	if got, _ := debianContainerProblems("release-container.yml", []byte(exception)); len(got) != 1 ||
		!strings.Contains(got[0], "/other") {
		t.Errorf("exception workflow problems = %q, want only release-container.yml/other", got)
	}
	stale := "jobs:\n  rootless:\n    runs-on: ubuntu-latest\n    container: " + pinned + "\n    steps: []\n"
	if got, _ := debianContainerProblems("release-container.yml", []byte(stale)); len(got) != 1 {
		t.Errorf("a stale exception was not reported: %q", got)
	}
}

type ciWorkflow struct {
	Defaults ciDefaults       `yaml:"defaults"`
	Jobs     map[string]ciJob `yaml:"jobs"`
}

type ciDefaults struct {
	Run struct {
		Shell string `yaml:"shell"`
	} `yaml:"run"`
}

type ciJob struct {
	RunsOn    yaml.Node   `yaml:"runs-on"`
	Container yaml.Node   `yaml:"container"`
	Defaults  ciDefaults  `yaml:"defaults"`
	Steps     []ciJobStep `yaml:"steps"`
}

type ciJobStep struct {
	Name  string `yaml:"name"`
	Uses  string `yaml:"uses"`
	Shell string `yaml:"shell"`
	Run   string `yaml:"run"`
}

// debianContainerProblems lists the ways a workflow breaks the rule.
func debianContainerProblems(workflow string, contents []byte) ([]string, error) {
	var parsed ciWorkflow
	if err := yaml.Unmarshal(contents, &parsed); err != nil {
		return nil, fmt.Errorf("parse %s: %w", workflow, err)
	}
	var problems []string
	names := make([]string, 0, len(parsed.Jobs))
	for name := range parsed.Jobs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		job := parsed.Jobs[name]
		id := workflow + "/" + name
		image := containerImage(job.Container)
		if reason, excepted := debianJobExceptions[id]; excepted {
			if image != "" {
				problems = append(problems, id+" is excepted ("+reason+") but has a job container; drop the exception")
			}
		} else {
			if !debianJobImage.MatchString(image) {
				problems = append(problems, fmt.Sprintf("%s (runs-on %s) does not run in a digest-pinned Debian container (image %q)",
					id, nodeText(job.RunsOn), image))
			}
			shell := job.Defaults.Run.Shell
			if shell == "" {
				shell = parsed.Defaults.Run.Shell
			}
			if image != "" && shell != "bash" {
				problems = append(problems, id+" has no bash default shell: its steps would run in dash (`sh -e`)")
			}
			for _, step := range job.Steps {
				if step.Shell != "" && step.Shell != "bash" {
					problems = append(problems, fmt.Sprintf("%s step %q runs in %s, not bash", id, step.Name, step.Shell))
				}
			}
		}
		for _, step := range job.Steps {
			for _, forbidden := range []string{"sudo ", `docker cp "$container:/opt/velvet-media/bin/ffmpeg" "${{ runner.temp }}`} {
				if strings.Contains(step.Run, forbidden) {
					problems = append(problems, fmt.Sprintf("%s step %q runs %q on the runner", id, step.Name, forbidden))
				}
			}
		}
	}
	return problems, nil
}

// containerImage returns a job's container image, in either form
// (`container: <image>` or `container:` with `image: <image>`), or "".
func containerImage(node yaml.Node) string {
	switch node.Kind {
	case yaml.ScalarNode:
		return node.Value
	case yaml.MappingNode:
		for index := 0; index+1 < len(node.Content); index += 2 {
			if node.Content[index].Value == "image" {
				return node.Content[index+1].Value
			}
		}
	}
	return ""
}

// nodeText renders a runs-on value (a label, a list or an expression).
func nodeText(node yaml.Node) string {
	if node.Kind == yaml.SequenceNode {
		labels := make([]string, 0, len(node.Content))
		for _, item := range node.Content {
			labels = append(labels, item.Value)
		}
		return "[" + strings.Join(labels, ", ") + "]"
	}
	return node.Value
}
