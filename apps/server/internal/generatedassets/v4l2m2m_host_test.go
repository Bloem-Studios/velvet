package generatedassets

import "testing"

// The packaged FFmpeg (BtbN's static build) has v4l2m2m codecs on amd64 as well as
// ARM. A /dev/video node on an x86 host is a webcam or capture card, not a memory-to-memory codec,
// so v4l2m2m is sensed only on Linux ARM, where SoC codecs live.
func TestV4L2M2MIsSensedOnlyOnLinuxARM(t *testing.T) {
	for _, testCase := range []struct {
		goos, goarch string
		want         bool
	}{
		{"linux", "arm64", true},
		{"linux", "arm", true},
		{"linux", "amd64", false},
		{"linux", "386", false},
		{"darwin", "arm64", false},
		{"windows", "arm64", false},
	} {
		if got := v4l2m2mHost(testCase.goos, testCase.goarch); got != testCase.want {
			t.Errorf("v4l2m2mHost(%q, %q) = %v, want %v", testCase.goos, testCase.goarch, got, testCase.want)
		}
	}
}
