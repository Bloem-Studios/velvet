package mediaruntime

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A binary that answers -version and then fails a later command is not reported as a clean
// identification: the error says which command failed, what was learned is kept, and a flag the
// failed command would have settled is unknown (null), not false.
func TestALaterCommandFailureIsReportedAndLeavesItsFlagsUnknown(t *testing.T) {
	for _, item := range []struct {
		name, body, wantError, buildConfiguration string
		nonfree, fdkAac                           string
	}{
		{name: "-buildconf floods", wantError: "-buildconf", nonfree: "null", fdkAac: "null",
			body: `for a in "$@"; do last=$a; done; case "$last" in -version) echo 'ffmpeg version 8.1';; -buildconf) yes '--enable-gpl';; *) echo ok;; esac`},
		{name: "-encoders exits non-zero", wantError: "-encoders", buildConfiguration: "--enable-gpl", nonfree: "false", fdkAac: "null",
			body: `for a in "$@"; do last=$a; done; case "$last" in -version) echo 'ffmpeg version 8.1';; -buildconf) echo '  configuration:'; echo '    --enable-gpl';; -encoders) echo partial; exit 3;; *) echo ok;; esac`},
		{name: "-decoders hangs past the deadline", wantError: "timed out", buildConfiguration: "--enable-gpl", nonfree: "false", fdkAac: "null",
			body: `for a in "$@"; do last=$a; done; case "$last" in -version) echo 'ffmpeg version 8.1';; -buildconf) echo '  configuration:'; echo '    --enable-gpl';; -decoders) sleep 30;; *) echo ok;; esac`},
	} {
		t.Run(item.name, func(t *testing.T) {
			withLimits(t, 2*time.Second, 200*time.Millisecond, 256<<20)
			dir := t.TempDir()
			ffmpeg := script(t, dir, "ffmpeg", item.body)
			ffprobe := fakeFFmpeg(t, dir, "ffprobe", "8.1", "--enable-gpl", "")
			identity := identifyWithin(t, 5*time.Second, ffmpeg, ffprobe)
			if identity.Version != "8.1" || identity.BuildConfiguration != item.buildConfiguration {
				t.Fatalf("version %q configuration %q, want the results learned before the failure", identity.Version,
					identity.BuildConfiguration)
			}
			if !strings.Contains(identity.Error, item.wantError) {
				t.Fatalf("error %q, want it to name %s", identity.Error, item.wantError)
			}
			encoded, _ := json.Marshal(identity)
			for field, want := range map[string]string{"nonfree": item.nonfree, "fdkAac": item.fdkAac} {
				if !strings.Contains(string(encoded), `"`+field+`":`+want) {
					t.Fatalf("%s: want %s in %s", field, want, encoded)
				}
			}
		})
	}
}
