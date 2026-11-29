package pluginsources

import (
	"regexp"
	"strings"
)

var semanticVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

// CompareVersions compares SemVer precedence, including prereleases, ignoring build metadata.
func CompareVersions(a, b string) (int, bool) {
	left, right := semanticVersion.FindStringSubmatch(strings.TrimPrefix(a, "v")), semanticVersion.FindStringSubmatch(strings.TrimPrefix(b, "v"))
	if len(a) > 80 || len(b) > 80 || left == nil || right == nil {
		return 0, false
	}
	for _, parts := range [][]string{left, right} {
		for _, part := range strings.Split(parts[4], ".") {
			if numeric(part) && len(part) > 1 && part[0] == '0' {
				return 0, false
			}
		}
	}
	for i := 1; i <= 3; i++ {
		if comparison := compareNumber(left[i], right[i]); comparison != 0 {
			return comparison, true
		}
	}
	if left[4] == right[4] {
		return 0, true
	}
	if left[4] == "" {
		return 1, true
	}
	if right[4] == "" {
		return -1, true
	}
	l, r := strings.Split(left[4], "."), strings.Split(right[4], ".")
	for i := 0; i < len(l) && i < len(r); i++ {
		if l[i] == r[i] {
			continue
		}
		ln, rn := numeric(l[i]), numeric(r[i])
		if ln && rn {
			return compareNumber(l[i], r[i]), true
		}
		if ln {
			return -1, true
		}
		if rn {
			return 1, true
		}
		return strings.Compare(l[i], r[i]), true
	}
	if len(l) < len(r) {
		return -1, true
	}
	return 1, true
}
func numeric(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
func compareNumber(a, b string) int {
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return strings.Compare(a, b)
}
