package deployment

import (
	"strings"
	"testing"
)

// parityGoldensRunOn reports, per architecture, whether a workflow runs the Stash parity goldens
// against the shipped image's own binaries: a job on that architecture's runner has a step named
// "Stash parity goldens..." that runs inside the runtime image (scripts/test-in-runtime-image.sh,
// directly or through a job-level IN_IMAGE), or whose VELVET_FFMPEG_PATH and VELVET_FFPROBE_PATH
// name binaries the same job copied out of the image it built.
func parityGoldensRunOn(workflow string) (amd64, arm64 bool) {
	jobsText, found := strings.CutPrefix(workflow, "jobs:\n")
	if !found {
		if _, jobsText, found = strings.Cut(workflow, "\njobs:\n"); !found {
			return false, false
		}
	}
	for _, job := range splitWorkflowJobs(jobsText) {
		if !jobRunsGoldensOnImageBinaries(job) {
			continue
		}
		for _, runner := range jobRunners(job) {
			switch {
			case strings.Contains(runner, "arm"):
				arm64 = true
			case runner == "ubuntu-latest" || strings.HasPrefix(runner, "ubuntu-24.04") || strings.HasPrefix(runner, "ubuntu-22.04"):
				amd64 = true
			}
		}
	}
	return amd64, arm64
}

// jobRunners lists the runners a job runs on: its runs-on label, or, for runs-on: ${{ matrix.<key> }},
// each value of that key's inline list (<key>: [a, b]) under the job's strategy.matrix.
func jobRunners(job string) []string {
	runner := jobRunner(job)
	key, found := strings.CutPrefix(runner, "${{ matrix.")
	if !found {
		return []string{runner}
	}
	key = strings.TrimSpace(strings.TrimSuffix(key, "}}"))
	for _, line := range strings.Split(job, "\n") {
		values, found := strings.CutPrefix(strings.TrimSpace(line), key+": [")
		if !found || !strings.HasSuffix(values, "]") {
			continue
		}
		runners := []string{}
		for _, value := range strings.Split(strings.TrimSuffix(values, "]"), ",") {
			runners = append(runners, strings.Trim(strings.TrimSpace(value), `'"`))
		}
		return runners
	}
	return nil
}

// splitWorkflowJobs splits the text under jobs: at each two-space-indented job key.
func splitWorkflowJobs(text string) []string {
	jobs := []string{}
	current := ""
	for _, line := range strings.SplitAfter(text, "\n") {
		if len(line) > 2 && line[:2] == "  " && line[2] != ' ' && strings.HasSuffix(strings.TrimSpace(line), ":") {
			if current != "" {
				jobs = append(jobs, current)
			}
			current = ""
		}
		current += line
	}
	if current != "" {
		jobs = append(jobs, current)
	}
	return jobs
}

func jobRunner(job string) string {
	for _, line := range strings.Split(job, "\n") {
		if runner, found := strings.CutPrefix(strings.TrimSpace(line), "runs-on: "); found {
			return strings.TrimSpace(runner)
		}
	}
	return ""
}

// jobSteps splits a job into its steps, each starting at "- name:" or "- uses:".
func jobSteps(job string) []string {
	steps := []string{}
	for _, part := range strings.Split(job, "\n      - ")[1:] {
		steps = append(steps, part)
	}
	return steps
}

func jobRunsGoldensOnImageBinaries(job string) bool {
	inImageAlias := strings.Contains(job, "IN_IMAGE: ./scripts/test-in-runtime-image.sh")
	copied := strings.Contains(job, `docker cp "$container:/opt/velvet-media/bin/ffmpeg" "${{ runner.temp }}/velvet-media/ffmpeg"`) &&
		strings.Contains(job, `docker cp "$container:/opt/velvet-media/bin/ffprobe" "${{ runner.temp }}/velvet-media/ffprobe"`)
	for _, step := range jobSteps(job) {
		if !strings.HasPrefix(step, "name: Stash parity goldens") {
			continue
		}
		if strings.Contains(step, "scripts/test-in-runtime-image.sh") || (inImageAlias && strings.Contains(step, "$IN_IMAGE")) {
			return true
		}
		if copied && strings.Contains(step, "VELVET_FFMPEG_PATH: ${{ runner.temp }}/velvet-media/ffmpeg") &&
			strings.Contains(step, "VELVET_FFPROBE_PATH: ${{ runner.temp }}/velvet-media/ffprobe") {
			return true
		}
	}
	return false
}

// workflowJob renders one job of a workflow for the fixtures below.
func workflowJob(name, runsOn, env string, steps ...string) string {
	job := "  " + name + ":\n    runs-on: " + runsOn + "\n"
	if env != "" {
		job += "    env:\n      " + env + "\n"
	}
	job += "    steps:\n"
	for _, step := range steps {
		job += "      - name: " + step + "\n"
	}
	return job
}

const (
	inImageEnv     = "IN_IMAGE: ./scripts/test-in-runtime-image.sh velvet-runtime-base:test"
	goldensInImage = "Stash parity goldens inside the shipped runtime image\n        run: $IN_IMAGE -count=1 ./internal/stashparity"
	buildImage     = "Build container image\n        run: docker build --tag velvet-server:test ."
	copyBinaries   = "Prepare packaged media runtime\n        run: |\n          container=$(docker create velvet-server:test)\n" +
		"          docker cp \"$container:/opt/velvet-media/bin/ffmpeg\" \"${{ runner.temp }}/velvet-media/ffmpeg\"\n" +
		"          docker cp \"$container:/opt/velvet-media/bin/ffprobe\" \"${{ runner.temp }}/velvet-media/ffprobe\""
	goldensOnCopies = "Stash parity goldens with the pinned FFmpeg\n        env:\n          VELVET_FFMPEG_PATH: ${{ runner.temp }}/velvet-media/ffmpeg\n" +
		"          VELVET_FFPROBE_PATH: ${{ runner.temp }}/velvet-media/ffprobe\n        run: go test ./internal/stashparity"
	goldensOnHost = "Stash parity goldens\n        env:\n          VELVET_FFMPEG_PATH: /usr/bin/ffmpeg\n          VELVET_FFPROBE_PATH: /usr/bin/ffprobe\n" +
		"        run: go test ./internal/stashparity"
)

// "Verified" needs the goldens step to use the image's binaries in the job that runs it: inside the
// runtime image, or on binaries that job copied out of the image it built (a
// substring check passed goldens run against any FFmpeg, in any job).
func TestParityIsVerifiedOnlyWhereTheGoldensUseTheImagesBinaries(t *testing.T) {
	for _, item := range []struct {
		name         string
		workflow     string
		amd64, arm64 bool
	}{
		{"inside the runtime image", "jobs:\n" + workflowJob("server-parity", "ubuntu-latest", inImageEnv, goldensInImage), true, false},
		{"on binaries the job copied from its image", "jobs:\n" + workflowJob("server", "ubuntu-latest", "", buildImage, copyBinaries, goldensOnCopies), true, false},
		{"on the host's FFmpeg", "jobs:\n" + workflowJob("server", "ubuntu-latest", "", goldensOnHost), false, false},
		{"copied in another job", "jobs:\n" + workflowJob("image", "ubuntu-latest", "", buildImage, copyBinaries) +
			workflowJob("server", "ubuntu-latest", "", goldensOnCopies), false, false},
		{"an arm runner that only builds", "jobs:\n" + workflowJob("server-parity", "ubuntu-latest", inImageEnv, goldensInImage) +
			workflowJob("arm-image", "ubuntu-24.04-arm", "", buildImage), true, false},
		{"goldens in the image on an arm runner", "jobs:\n" + workflowJob("arm-parity", "ubuntu-24.04-arm", inImageEnv, goldensInImage), false, true},
		{"goldens in the image on each runner of a matrix", "jobs:\n" + strings.Replace(
			workflowJob("container", "${{ matrix.runner }}", inImageEnv, goldensInImage), "    runs-on:",
			"    strategy:\n      matrix:\n        runner: [ubuntu-latest, ubuntu-24.04-arm]\n    runs-on:", 1), true, true},
		{"a matrix of amd64 runners only", "jobs:\n" + strings.Replace(
			workflowJob("container", "${{ matrix.runner }}", inImageEnv, goldensInImage), "    runs-on:",
			"    strategy:\n      matrix:\n        runner: [ubuntu-latest]\n    runs-on:", 1), true, false},
	} {
		t.Run(item.name, func(t *testing.T) {
			if amd64, arm64 := parityGoldensRunOn(item.workflow); amd64 != item.amd64 || arm64 != item.arm64 {
				t.Fatalf("amd64 %t arm64 %t, want %t %t", amd64, arm64, item.amd64, item.arm64)
			}
		})
	}
}
