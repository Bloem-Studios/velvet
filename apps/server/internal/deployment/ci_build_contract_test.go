package deployment

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// buildxScripts build images through buildx; a job that runs one (directly
// or through a script that does) must install docker-buildx, which Debian's
// docker-cli only recommends.
var buildxScripts = map[string][]string{
	"generate-native-sdks.sh":            nil,
	"check-native-sdk-generation.sh":     nil,
	"egress-trace.sh":                    nil,
	"run-offline-release-conformance.sh": nil,
	"run-demo-release-conformance.sh":    nil,
}

// Images reach the engine. Once a job selects a buildx builder
// (docker/setup-buildx-action, a docker-container driver), a plain `docker
// build` leaves its image in BuildKit's cache, so the next `docker run`
// fails; every build there must be a buildx build that loads (or outputs)
// its result. Without buildx Docker falls back to the legacy builder, which
// rejects ADD --checksum and --chmod, so the scripts that build require it
// and the jobs that run them install it.
func TestImageBuildsUseBuildxAndLoadIntoTheEngine(t *testing.T) {
	for _, workflow := range []string{"ci.yml", "perf.yml", "native-sdk.yml", "release-container.yml"} {
		problems, err := imageBuildProblems(workflow, mustRead(t, "../../../../.github/workflows/"+workflow))
		if err != nil {
			t.Fatal(err)
		}
		for _, problem := range problems {
			t.Error(problem)
		}
	}
	for _, script := range []string{"generate-native-sdks.sh", "egress-trace.sh"} {
		contents := string(mustRead(t, "../../scripts/"+script))
		for _, required := range []string{"docker buildx version >/dev/null 2>&1 ||", "docker buildx build --load"} {
			if !strings.Contains(contents, required) {
				t.Errorf("%s is missing %q", script, required)
			}
		}
		if regexp.MustCompile(`docker build `).MatchString(withoutComments(contents)) {
			t.Errorf("%s runs a plain docker build", script)
		}
	}
}

func TestImageBuildContractCatchesUnloadedBuilds(t *testing.T) {
	buildx := "      - uses: docker/setup-buildx-action@x\n"
	for name, test := range map[string]struct {
		workflow string
		problems int
	}{
		"buildx build with --load":        {"jobs:\n  a:\n    steps:\n" + buildx + "      - run: docker buildx build --load -t x -\n", 0},
		"plain build before buildx":       {"jobs:\n  a:\n    steps:\n      - run: docker build -t x .\n" + buildx, 0},
		"plain build after buildx":        {"jobs:\n  a:\n    steps:\n" + buildx + "      - run: docker build -t x -\n", 1},
		"buildx build without --load":     {"jobs:\n  a:\n    steps:\n" + buildx + "      - run: docker buildx build -t x -\n", 1},
		"generator without docker-buildx": {"jobs:\n  a:\n    steps:\n      - run: apt-get install -y docker-cli\n      - run: ./scripts/check-native-sdk-generation.sh\n", 1},
		"generator with docker-buildx":    {"jobs:\n  a:\n    steps:\n      - run: apt-get install -y docker-cli docker-buildx\n      - run: ./scripts/check-native-sdk-generation.sh\n", 0},
	} {
		got, err := imageBuildProblems("test.yml", []byte(test.workflow))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got) != test.problems {
			t.Errorf("%s: %d problems %q, want %d", name, len(got), got, test.problems)
		}
	}
}

func imageBuildProblems(workflow string, contents []byte) ([]string, error) {
	var parsed ciWorkflow
	if err := yaml.Unmarshal(contents, &parsed); err != nil {
		return nil, fmt.Errorf("parse %s: %w", workflow, err)
	}
	plainBuild := regexp.MustCompile(`(?m)\bdocker build\b`)
	buildxBuild := regexp.MustCompile(`(?m)\bdocker buildx build\b[^\n]*`)
	var problems []string
	for name, job := range parsed.Jobs {
		id := workflow + "/" + name
		builder, installsBuildx, runsBuildxScript := false, false, false
		for _, step := range job.Steps {
			if strings.HasPrefix(step.Uses, "docker/setup-buildx-action@") {
				builder = true
			}
			if strings.Contains(step.Run, "apt-get install") && strings.Contains(step.Run, "docker-buildx") {
				installsBuildx = true
			}
			for script := range buildxScripts {
				if strings.Contains(step.Run, script) {
					runsBuildxScript = true
				}
			}
			commands := withoutComments(step.Run)
			if builder && plainBuild.MatchString(commands) {
				problems = append(problems, fmt.Sprintf("%s step %q runs a plain docker build after selecting a buildx builder", id, step.Name))
			}
			for _, build := range buildxBuild.FindAllString(commands, -1) {
				if !strings.Contains(build, "--load") && !strings.Contains(build, "--output") && !strings.Contains(build, "--push") {
					problems = append(problems, fmt.Sprintf("%s step %q builds with buildx without --load: %s", id, step.Name, build))
				}
			}
		}
		if runsBuildxScript && !installsBuildx && !builder {
			problems = append(problems, id+" runs a script that builds through buildx but does not install docker-buildx")
		}
	}
	return problems, nil
}

// withoutComments drops shell comment lines, so prose about a command does
// not count as running it.
func withoutComments(script string) string {
	lines := strings.Split(script, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}
