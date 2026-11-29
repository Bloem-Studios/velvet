package deployment

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The Native SDKs workflow publishes only on a push that changes one of its
// paths, so those paths must cover every repository file the generator reads:
// a file it reads but the list misses would change the published SDKs without
// publishing them. The files are what
// scripts/generate-native-sdks.sh names under $repository_root (apps/server),
// its globs expanded against the tree, and the script itself. It catches a new
// input to the generator that the workflow does not watch. Reads the tree, a
// few milliseconds.
func TestNativeSDKPathsCoverEveryFileTheGeneratorReads(t *testing.T) {
	script := mustRead(t, "../../scripts/generate-native-sdks.sh")
	workflow := mustRead(t, "../../../../.github/workflows/native-sdk.yml")
	problems, err := nativeSDKPathProblems(script, workflow, "../..", "apps/server")
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range problems {
		t.Error(problem)
	}
}

// The contract reports a read file the paths miss, whether named directly or
// through a glob, and a glob that matches nothing.
func TestNativeSDKPathContractCatchesAnUnwatchedInput(t *testing.T) {
	workflow := func(paths ...string) []byte {
		return []byte("on:\n  push:\n    paths:\n      - " + strings.Join(paths, "\n      - ") + "\n")
	}
	script := []byte(". \"$repository_root/scripts/docker-host-path.sh\"\n" +
		"cp \"$repository_root/api/openapi.yaml\" x\n" +
		"cp \"$repository_root\"/sdk/generators/*.yaml x\n" +
		"git -C \"$repository_root\" status -- api\n")
	all := []string{"apps/server/scripts/generate-native-sdks.sh", "apps/server/scripts/docker-host-path.sh",
		"apps/server/api/openapi.yaml", "apps/server/sdk/generators/**"}
	for name, test := range map[string]struct {
		script   []byte
		paths    []string
		problems int
	}{
		"every read file watched":      {script, all, 0},
		"a directly named file missed": {script, []string{all[0], all[1], all[3]}, 1},
		"a globbed file missed":        {script, all[:3], 3},
		"the generator itself missed":  {script, all[1:], 1},
		"a glob that matches nothing": {append(script, []byte("cp \"$repository_root\"/sdk/none/*.txt x\n")...),
			all, 1},
	} {
		got, err := nativeSDKPathProblems(test.script, workflow(test.paths...), "../..", "apps/server")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got) != test.problems {
			t.Errorf("%s: %d problems %q, want %d", name, len(got), got, test.problems)
		}
	}
}

var generatorRead = regexp.MustCompile(`\$repository_root/([A-Za-z0-9_./*-]+)`)

// nativeSDKPathProblems lists the repository files the generator script reads
// that the workflow's push paths do not cover. root is the generator's
// repository root on disk and prefix its path in the repository.
func nativeSDKPathProblems(script, workflow []byte, root, prefix string) ([]string, error) {
	var parsed struct {
		On struct {
			Push struct {
				Paths []string `yaml:"paths"`
			} `yaml:"push"`
		} `yaml:"on"`
	}
	if err := yaml.Unmarshal(workflow, &parsed); err != nil {
		return nil, fmt.Errorf("parse the Native SDKs workflow: %w", err)
	}
	read := map[string]bool{prefix + "/scripts/generate-native-sdks.sh": true}
	var problems []string
	// Quotes split a path in two ("$repository_root/sdk/native/swift/"*.swift).
	for _, match := range generatorRead.FindAllStringSubmatch(strings.ReplaceAll(string(script), `"`, ""), -1) {
		relative := strings.TrimSuffix(match[1], "/")
		if !strings.Contains(relative, "*") {
			read[prefix+"/"+relative] = true
			continue
		}
		files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(relative)))
		if err != nil {
			return nil, err
		}
		if len(files) == 0 {
			problems = append(problems, fmt.Sprintf("the generator reads %s, which matches no file", relative))
		}
		for _, file := range files {
			inRoot, err := filepath.Rel(root, file)
			if err != nil {
				return nil, err
			}
			read[prefix+"/"+filepath.ToSlash(inRoot)] = true
		}
	}
	files := make([]string, 0, len(read))
	for file := range read {
		files = append(files, file)
	}
	sort.Strings(files)
	for _, file := range files {
		covered := false
		for _, pattern := range parsed.On.Push.Paths {
			if workflowPathMatches(pattern, file) {
				covered = true
				break
			}
		}
		if !covered {
			problems = append(problems, fmt.Sprintf("the generator reads %s, which no Native SDKs path covers", file))
		}
	}
	return problems, nil
}

// workflowPathMatches reports whether a GitHub workflow path pattern matches
// file: `**` matches any characters, `*` any but a slash.
func workflowPathMatches(pattern, file string) bool {
	var expression strings.Builder
	expression.WriteString("^")
	for index := 0; index < len(pattern); index++ {
		switch {
		case strings.HasPrefix(pattern[index:], "**"):
			expression.WriteString(".*")
			index++
		case pattern[index] == '*':
			expression.WriteString("[^/]*")
		default:
			expression.WriteString(regexp.QuoteMeta(pattern[index : index+1]))
		}
	}
	expression.WriteString("$")
	return regexp.MustCompile(expression.String()).MatchString(file)
}
