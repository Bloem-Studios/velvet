package trivyexceptions

import (
	"strings"
	"testing"
	"time"
)

const statement = "Debian has no fixed package yet; the code is unreachable."

func TestCheck(t *testing.T) {
	today := time.Date(2026, 11, 26, 15, 0, 0, 0, time.UTC)
	for name, test := range map[string]struct {
		file string
		want []string // substrings, one per expected problem; none means it passes
	}{
		"a narrow, explained, expiring entry": {
			file: "vulnerabilities:\n  - id: CVE-2026-6653\n    expired_at: 2026-12-18\n    statement: >-\n      " + statement + "\n",
		},
		"a GHSA with exact paths and purls": {
			file: "vulnerabilities:\n  - id: GHSA-c2qf-rxjj-qqgw\n    expired_at: 2026-12-01\n    statement: " + statement +
				"\n    paths: [usr/lib/x.so]\n    purls: ['pkg:deb/debian/libx@1.0']\n",
		},
		"no exceptions": {file: "vulnerabilities: []\n"},
		"a null list":   {file: "vulnerabilities:\n", want: []string{"no vulnerabilities list"}},
		"any key order": {
			file: "vulnerabilities:\n  - statement: not checked\n    id: CVE-2024-9999\n",
			want: []string{"CVE-2024-9999: no expired_at date"},
		},
		"flow style": {
			file: "vulnerabilities:\n  - {id: CVE-2024-9998, statement: flow}\n",
			want: []string{"CVE-2024-9998: no expired_at date"},
		},
		"flow style, complete": {
			file: "{vulnerabilities: [{expired_at: 2026-12-18, statement: flow, id: CVE-2024-9998}]}\n",
		},
		"an empty expiry": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at:\n    statement: x\n",
			want: []string{"no expired_at date"},
		},
		"a date that is not in the calendar": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 9999-99-99\n    statement: x\n",
			want: []string{`expired_at "9999-99-99" is not an unquoted calendar date`},
		},
		"the 30th of February": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2027-02-30\n    statement: x\n",
			want: []string{`expired_at "2027-02-30" is not`},
		},
		"a quoted date": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: \"2026-12-18\"\n    statement: x\n",
			want: []string{"is not an unquoted calendar date"},
		},
		"a timestamp rather than a date": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-12-18T00:00:00Z\n    statement: x\n",
			want: []string{"is not an unquoted calendar date"},
		},
		"words for a date": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: soon\n    statement: x\n",
			want: []string{`expired_at "soon"`},
		},
		"expired yesterday": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-11-25\n    statement: x\n",
			want: []string{"CVE-2024-9999: expired on 2026-11-25"},
		},
		"expires today": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-11-26\n    statement: x\n",
			want: []string{"expired on 2026-11-26"},
		},
		"expires tomorrow": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-11-27\n    statement: x\n",
		},
		"expires exactly 60 days ahead": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2027-01-25\n    statement: x\n",
		},
		"expires 61 days ahead": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2027-01-26\n    statement: x\n",
			want: []string{"more than 60 days ahead"},
		},
		"no statement": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-12-18\n",
			want: []string{"no statement"},
		},
		"a blank statement": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-12-18\n    statement: \"  \"\n",
			want: []string{"no statement"},
		},
		"an empty folded statement": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-12-18\n    statement: >-\n",
			want: []string{"no statement"},
		},
		"a statement that is a list": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-12-18\n    statement: [a]\n",
			want: []string{"no statement"},
		},
		"a wildcard path": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-12-18\n    statement: x\n    paths: ['**']\n",
			want: []string{`path "**" is empty or a pattern`},
		},
		"a brace path": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-12-18\n    statement: x\n    paths: ['usr/lib/{liba.so,libb.so}']\n",
			want: []string{`path "usr/lib/{liba.so,libb.so}" is empty or a pattern`},
		},
		"a wildcard purl": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-12-18\n    statement: x\n    paths: [usr/lib/x.so]\n    purls: ['pkg:deb/*']\n",
			want: []string{`purl "pkg:deb/*"`},
		},
		"a purl without a version": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-12-18\n    statement: x\n    paths: [usr/lib/x.so]\n    purls: ['pkg:deb/debian/libx?arch=amd64']\n",
			want: []string{`purl "pkg:deb/debian/libx?arch=amd64" is empty, a pattern or has no version`},
		},
		"purls without a path": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-12-18\n    statement: x\n    purls: ['pkg:deb/debian/libx@1.0?arch=amd64']\n",
			want: []string{"purls need at least one exact path"},
		},
		"not a vulnerability ID": {
			file: "vulnerabilities:\n  - id: libxml2\n    expired_at: 2026-12-18\n    statement: x\n",
			want: []string{`id "libxml2" is not exactly one CVE or GHSA`},
		},
		"two IDs in one": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999 CVE-2024-9998\n    expired_at: 2026-12-18\n    statement: x\n",
			want: []string{"is not exactly one CVE or GHSA"},
		},
		"no ID": {
			file: "vulnerabilities:\n  - expired_at: 2026-12-18\n    statement: x\n",
			want: []string{`entry 1: id ""`},
		},
		"an empty entry": {
			file: "vulnerabilities:\n  -\n",
			want: []string{"entry 1 is not a mapping"},
		},
		"an unknown key": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-12-18\n    statement: x\n    expires: 2026-12-01\n",
			want: []string{"field expires not found"},
		},
		"an unknown section": {
			file: "vulnerabilities: []\nmisconfigurations:\n  - id: AVD-DS-0002\n",
			want: []string{"field misconfigurations not found"},
		},
		"a top-level list": {
			file: "- id: CVE-2024-9999\n",
			want: []string{"not an exception file the gate understands"},
		},
		"an entry that is a string": {
			file: "vulnerabilities:\n  - CVE-2024-9999\n",
			want: []string{"not an exception file the gate understands"},
		},
		"a repeated key": {
			file: "vulnerabilities:\n  - id: CVE-2024-9999\n    id: CVE-2024-9998\n    expired_at: 2026-12-18\n    statement: x\n",
			want: []string{"not an exception file the gate understands"},
		},
		"a second document": {
			file: "vulnerabilities: []\n---\nvulnerabilities:\n  - id: CVE-2024-9999\n",
			want: []string{"more than one YAML document"},
		},
		"an empty file":          {file: "", want: []string{"empty file"}},
		"no vulnerabilities key": {file: "{}\n", want: []string{"no vulnerabilities list"}},
		"every entry is checked, not only the first": {
			file: "vulnerabilities:\n  - id: CVE-2026-0001\n    expired_at: 2026-12-18\n    statement: x\n" +
				"  - id: CVE-2026-0002\n    expired_at: 2026-11-01\n    statement: x\n",
			want: []string{"CVE-2026-0002: expired on 2026-11-01"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := Check([]byte(test.file), today)
			if len(got) != len(test.want) {
				t.Fatalf("problems %q, want %d matching %q", got, len(test.want), test.want)
			}
			for i, want := range test.want {
				if !strings.Contains(got[i], want) {
					t.Errorf("problem %d is %q, want it to contain %q", i, got[i], want)
				}
			}
		})
	}
}

// The day is UTC's: late on the 25th in a zone west of UTC is already the 26th.
func TestCheckJudgesTheUTCDay(t *testing.T) {
	file := []byte("vulnerabilities:\n  - id: CVE-2024-9999\n    expired_at: 2026-11-26\n    statement: x\n")
	west := time.FixedZone("UTC-5", -5*60*60)
	if got := Check(file, time.Date(2026, 11, 25, 20, 0, 0, 0, west)); len(got) != 1 {
		t.Fatalf("problems %q, want the entry expired on the UTC day", got)
	}
	if got := Check(file, time.Date(2026, 11, 25, 18, 0, 0, 0, west)); len(got) != 0 {
		t.Fatalf("problems %q, want none the UTC day before", got)
	}
}
