// Package trivyexceptions checks the Trivy exception files (apps/server/.trivyignore.yaml,
// apps/web/.trivyignore.yaml and each third-party image's scripts/deps/trivyignore/<repository>.yaml)
// the way Trivy reads them: as YAML, whatever the key order or style.
//
// The release vulnerability gate (scripts/deps/scan-images.sh, through cmd/velvet-trivy-exceptions)
// and TestTrivyExceptionsAreNarrowAndExpire both run Check, so the rules live here once. An entry
// may skip a finding only when it names exactly one CVE or GHSA, explains itself, expires on a
// real calendar date within 60 days, and has no wildcard path. Trivy stops applying an expired
// entry but never fails on it, and applies an entry with no expiry forever, so the gate fails on
// both. Anything this package does not understand (another section, an unknown key, a second
// document, a quoted or timestamped expiry) fails too, rather than being skipped while Trivy
// applies it.
package trivyexceptions

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// MaxLife bounds how far ahead an exception may expire, so an unfixable finding is looked at
// again rather than forgotten.
const MaxLife = 60 * 24 * time.Hour

// file is the only shape the gate accepts: the vulnerabilities section, nothing else. The gate
// scans vulnerabilities only, so another Trivy section would be an exception nobody checks.
type file struct {
	Vulnerabilities *[]entry `yaml:"vulnerabilities"`
}

// entry is one Trivy IgnoreFinding. ExpiredAt stays a node so its exact YAML form is checked:
// Trivy reads it as a time, so it must be a plain YAML date.
type entry struct {
	ID        yaml.Node `yaml:"id"`
	ExpiredAt yaml.Node `yaml:"expired_at"`
	Statement yaml.Node `yaml:"statement"`
	Paths     []string  `yaml:"paths"`
	PURLs     []string  `yaml:"purls"`
}

var (
	vulnerabilityID = regexp.MustCompile(`^(CVE-\d{4}-\d{4,}|GHSA(-[23456789cfghjmpqrvwx]{4}){3})$`)
	calendarDate    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// Check returns every problem with one exception file's contents, judged on today's UTC date.
// An entry expires on its expired_at day, as in Trivy: from that day on it is a problem.
func Check(contents []byte, now time.Time) []string {
	decoder := yaml.NewDecoder(bytes.NewReader(contents))
	decoder.KnownFields(true)
	var parsed file
	if err := decoder.Decode(&parsed); err != nil {
		if errors.Is(err, io.EOF) {
			return []string{"empty file; write `vulnerabilities: []` for no exceptions"}
		}
		return []string{"not an exception file the gate understands: " + err.Error()}
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return []string{"more than one YAML document; Trivy reads only the first"}
	}
	if parsed.Vulnerabilities == nil {
		return []string{"no vulnerabilities list; write `vulnerabilities: []` for no exceptions"}
	}
	// Decoding drops a null list item without a word, so the items are counted from the nodes.
	if problems := entryShapes(contents); len(problems) > 0 {
		return problems
	}

	y, m, d := now.UTC().Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	var problems []string
	for index, item := range *parsed.Vulnerabilities {
		problems = append(problems, item.problems(index, today)...)
	}
	return problems
}

func (e entry) problems(index int, today time.Time) []string {
	name := fmt.Sprintf("entry %d", index+1)
	if id, ok := plainString(e.ID); ok && vulnerabilityID.MatchString(id) {
		name = id
	}
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, name+": "+fmt.Sprintf(format, args...)) }

	if id, ok := plainString(e.ID); !ok || !vulnerabilityID.MatchString(id) {
		add("id %q is not exactly one CVE or GHSA identifier", e.ID.Value)
	}
	if statement, ok := plainString(e.Statement); !ok || strings.TrimSpace(statement) == "" {
		add("no statement of why it cannot be fixed and why it does not reach Velvet")
	}
	switch expires, problem := expiry(e.ExpiredAt); {
	case problem != "":
		add("%s", problem)
	case !expires.After(today):
		add("expired on %s; renew it with a fresh reason or remove it", e.ExpiredAt.Value)
	case expires.After(today.Add(MaxLife)):
		add("expires on %s, more than 60 days ahead; review it sooner", e.ExpiredAt.Value)
	}
	// Trivy matches paths as doublestar patterns, where {a,b} is a set of alternatives.
	for _, path := range e.Paths {
		if strings.TrimSpace(path) == "" || strings.ContainsAny(path, "*?[{") {
			add("path %q is empty or a pattern; name the exact file", path)
		}
	}
	// A purl without a version matches every version of that package, and Trivy skips the purl
	// constraint for a finding that has no package URL, so purls must carry a version and come
	// with at least one exact path.
	for _, purl := range e.PURLs {
		// Qualifiers (?arch=…) and a subpath (#…) follow the name and version.
		base, _, _ := strings.Cut(purl, "?")
		base, _, _ = strings.Cut(base, "#")
		_, version, hasVersion := strings.Cut(base, "@")
		if strings.TrimSpace(base) == "" || strings.ContainsAny(base, "*[{") || !hasVersion || strings.TrimSpace(version) == "" {
			add("purl %q is empty, a pattern or has no version; name the exact package version", purl)
		}
	}
	if len(e.PURLs) > 0 && len(e.Paths) == 0 {
		add("purls need at least one exact path too, or a finding without a package URL is ignored by id alone")
	}
	return problems
}

// entryShapes reports every vulnerabilities item that is not a mapping. Check has already
// decoded the file, so it is one mapping document with a vulnerabilities sequence.
func entryShapes(contents []byte) []string {
	var document yaml.Node
	if err := yaml.Unmarshal(contents, &document); err != nil || len(document.Content) != 1 {
		return []string{"not an exception file the gate understands"}
	}
	root := document.Content[0]
	var problems []string
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "vulnerabilities" {
			continue
		}
		list := root.Content[i+1]
		if list.Kind == yaml.AliasNode {
			list = list.Alias
		}
		for index, item := range list.Content {
			if item.Kind == yaml.AliasNode {
				item = item.Alias
			}
			if item.Kind != yaml.MappingNode {
				problems = append(problems, fmt.Sprintf("entry %d is not a mapping of id, expired_at and statement", index+1))
			}
		}
	}
	return problems
}

// plainString is a scalar node's text, or false for a missing key, null, list or mapping.
func plainString(node yaml.Node) (string, bool) {
	if node.Kind != yaml.ScalarNode || node.ShortTag() == "!!null" {
		return "", false
	}
	return node.Value, true
}

// expiry is the day an entry expires. It must be an unquoted YAML date (YYYY-MM-DD) that exists
// in the calendar: Trivy reads expired_at as a time, so anything else is either a date Trivy
// reads differently or one it cannot read.
func expiry(node yaml.Node) (time.Time, string) {
	if node.Kind == 0 || node.ShortTag() == "!!null" {
		return time.Time{}, "no expired_at date (YYYY-MM-DD); an entry without one never expires"
	}
	if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!timestamp" || !calendarDate.MatchString(node.Value) {
		return time.Time{}, fmt.Sprintf("expired_at %q is not an unquoted calendar date (YYYY-MM-DD)", node.Value)
	}
	expires, err := time.Parse(time.DateOnly, node.Value)
	if err != nil {
		return time.Time{}, fmt.Sprintf("expired_at %q is not a calendar date: %v", node.Value, err)
	}
	return expires, ""
}
