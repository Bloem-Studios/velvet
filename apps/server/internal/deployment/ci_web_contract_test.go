package deployment

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// No Web check is ever skipped: each check step runs, and
// reports, whatever an earlier check did, so a failing bundle budget cannot
// hide perf:react, nor a failing test the build and lint.
func TestEveryWebCheckRunsWhateverAnEarlierOneDid(t *testing.T) {
	checks := map[string]map[string][]string{
		"ci.yml":   {"web": {"Verify generated Server SDK consumer", "Test", "Build", "Lint"}},
		"perf.yml": {"web-bundle-and-renders": {"React component renders"}},
	}
	for workflow, jobs := range checks {
		var parsed struct {
			Jobs map[string]struct {
				Steps []struct {
					Name string `yaml:"name"`
					If   string `yaml:"if"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(mustRead(t, "../../../../.github/workflows/"+workflow), &parsed); err != nil {
			t.Fatal(err)
		}
		for job, names := range jobs {
			for _, name := range names {
				found := false
				for _, step := range parsed.Jobs[job].Steps {
					if step.Name != name {
						continue
					}
					found = true
					if strings.ReplaceAll(step.If, " ", "") != "${{!cancelled()}}" {
						t.Errorf("%s/%s step %q is skipped when an earlier check fails (if: %q)", workflow, job, name, step.If)
					}
				}
				if !found {
					t.Errorf("%s/%s has no step %q", workflow, job, name)
				}
			}
		}
	}
}
