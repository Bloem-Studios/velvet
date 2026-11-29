package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// recordedReports records what a password check would print.
type recordedReports struct{ messages []string }

func (*recordedReports) Helper() {}

func (reports *recordedReports) Errorf(format string, args ...any) {
	reports.messages = append(reports.messages, fmt.Sprintf(format, args...))
}

// A password check that finds the synthetic
// password, or a DSN it was given, reports that the password appeared and
// which case it was, never the text it found it in: the DSN, the error and
// the child's output all carry it.
func TestThePasswordChecksNeverPrintThePassword(t *testing.T) {
	const secret = "synthetic_review_secret"
	const encoded = "synthetic%5Freview%5Fsecret"
	leak := errors.New("dial postgres://velvet:" + secret + "@127.0.0.1:1/postgres")
	output := []byte("--- FAIL: child with postgres://velvet:" + encoded + "@127.0.0.1:1/postgres and " + secret)
	for name, check := range map[string]func(*recordedReports){
		"throwaway error": func(reports *recordedReports) {
			checkThrowawayError(reports, 1, leak, secret)
		},
		"throwaway success": func(reports *recordedReports) {
			checkThrowawayError(reports, 1, nil, secret)
		},
		"write counter error":    func(reports *recordedReports) { checkWriteCounterError(reports, leak, secret) },
		"isolation output":       func(reports *recordedReports) { checkIsolationOutput(reports, 1, output, leak, secret, encoded) },
		"isolation child passed": func(reports *recordedReports) { checkIsolationOutput(reports, 1, output, nil, secret, encoded) },
	} {
		reports := &recordedReports{}
		check(reports)
		if len(reports.messages) == 0 {
			t.Errorf("%s: the check reported nothing", name)
		}
		for _, message := range reports.messages {
			for _, spelling := range []string{secret, encoded} {
				if strings.Contains(message, spelling) {
					t.Errorf("%s: the check printed the password: a message of %d bytes carries it", name, len(message))
				}
			}
		}
	}
}
