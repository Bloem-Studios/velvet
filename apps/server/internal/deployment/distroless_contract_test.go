package deployment

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// dockerfileStage is the text of the Dockerfile stage named name, from its
// FROM line up to the next FROM.
func dockerfileStage(t *testing.T, dockerfile, name string) (from, body string) {
	t.Helper()
	for _, stage := range strings.Split(dockerfile, "\nFROM ")[1:] {
		header, rest, _ := strings.Cut(stage, "\n")
		if strings.HasSuffix(header, " AS "+name) {
			return strings.TrimSuffix(header, " AS "+name), rest
		}
	}
	t.Fatalf("the Dockerfile has no %s stage", name)
	return "", ""
}

// The shipped server image is distroless: the pinned distroless base,
// the Debian GPU runtimes with their whole library closure copied onto it, and
// no shell, package manager or coreutils. Nothing runs in the image while it is
// built: a Debian stage checks its root filesystem from outside, and the image
// copies that stage's output, so the checks cannot be skipped.
func TestServerImageIsDistrolessAndChecked(t *testing.T) {
	dockerfile := string(mustRead(t, "../../Dockerfile"))
	base, _ := dockerfileStage(t, dockerfile, "runtime-os")
	if !regexp.MustCompile(`^gcr\.io/distroless/cc-debian13@sha256:[0-9a-f]{64}$`).MatchString(base) {
		t.Errorf("runtime-os is %q, want gcr.io/distroless/cc-debian13 pinned by digest", base)
	}
	debian := "debian:trixie-slim@sha256:a29215f6a35e51e22adffa17f89e9d2ef06214e64a2bad10d765c46aea49f11f"
	for stage, want := range map[string]string{
		"runtime-libraries": debian,
		"runtime-rootfs":    "runtime-os",
		"runtime-check":     debian,
		"runtime-base":      "runtime-rootfs",
		"demo":              "runtime-base",
		"production":        "runtime-base",
	} {
		if from, _ := dockerfileStage(t, dockerfile, stage); from != want {
			t.Errorf("stage %s is FROM %s, want %s", stage, from, want)
		}
	}
	// No stage on the distroless base runs anything: it has no shell to run it.
	for _, stage := range []string{"runtime-rootfs", "runtime-base", "demo", "production"} {
		_, body := dockerfileStage(t, dockerfile, stage)
		if regexp.MustCompile(`(?m)^RUN `).MatchString(body) {
			t.Errorf("stage %s runs a command, but the distroless image has no shell", stage)
		}
	}
	_, libraries := dockerfileStage(t, dockerfile, "runtime-libraries")
	_, rootfsStage := dockerfileStage(t, dockerfile, "runtime-rootfs")
	_, check := dockerfileStage(t, dockerfile, "runtime-check")
	_, runtimeBase := dockerfileStage(t, dockerfile, "runtime-base")
	for _, fragment := range []struct{ stage, body, text string }{
		{"runtime-libraries", libraries, "COPY --from=runtime-os /var/lib/dpkg/status.d /tmp/base-status.d"},
		{"runtime-libraries", libraries, "RUN runtime-rootfs collect /tmp/base-status.d /out"},
		{"runtime-rootfs", rootfsStage, "COPY --from=runtime-libraries /out/ /"},
		{"runtime-rootfs", rootfsStage, "COPY --chown=65532:65532 --from=build /data /data"},
		{"runtime-check", check, "COPY --from=runtime-rootfs / /rootfs"},
		{"runtime-check", check, "RUN runtime-rootfs check /rootfs /out"},
		// The media contract runs the image's own FFmpeg, as the image's user.
		{"runtime-check", check, `exec chroot --userspec=65532:65532 /rootfs /opt/velvet-media/bin/%s`},
		{"runtime-check", check, "RUN ffmpeg=/usr/local/bin/ffmpeg"},
		{"runtime-check", check, `"$ffmpeg" -hide_banner -buildconf > /tmp/ffmpeg-buildconf`},
		{"runtime-check", check, "/usr/bin/nice -n 19 /usr/bin/ionice -c 3 -t /opt/velvet-media/bin/ffmpeg"},
		{"runtime-base", runtimeBase, "COPY --from=runtime-check /out/ /"},
		{"runtime-base", runtimeBase, "USER 65532:65532"},
		{"runtime-base", runtimeBase, `CMD ["/velvet-server", "healthcheck", "http://127.0.0.1:8080/readyz"]`},
	} {
		if !strings.Contains(fragment.body, fragment.text) {
			t.Errorf("stage %s is missing %q", fragment.stage, fragment.text)
		}
	}

	script := string(mustRead(t, "../../scripts/runtime-rootfs.sh"))
	for _, required := range []string{
		// The closure: the image's own dynamic linker on every ELF file in it.
		`listing=$(chroot "$rootfs" "/$loader" --list "$path" 2>&1) || status=$?`,
		`0:*"not found"* | 0:*"cannot open"* | 0:*"error while loading"* | [1-9]*)`,
		`[ "$checked" -gt 0 ] || { echo "$0: no dynamic ELF file was checked" >&2; exit 1; }`,
		// Every library the runtimes resolve is copied with its package.
		`resolved_libraries "$root"`,
		`ldconfig -r "$rootfs"`,
		`cp "$rootfs/etc/ld.so.cache" "$out/etc/ld.so.cache"`,
		// What the image redistributes carries its notice and its record.
		`cp -L "$notice" "$out$notice"`,
		`dpkg-query --status "$package" >"$out/var/lib/dpkg/status.d/$package"`,
		`[ -f "$notice" ] || { echo "$0: $package has no $notice" >&2; exit 1; }`,
		"apt-get upgrade -y --no-install-recommends",
	} {
		if !strings.Contains(script, required) {
			t.Errorf("runtime-rootfs.sh is missing %q", required)
		}
	}
	list, _, _ := strings.Cut(script[strings.Index(script, "for forbidden in ")+len("for forbidden in "):], "; do")
	refused := strings.Fields(strings.ReplaceAll(list, "\\\n", " "))
	for _, forbidden := range []string{"bin/sh", "usr/bin/sh", "usr/bin/apt", "usr/bin/apt-get", "usr/bin/dpkg", "usr/bin/busybox"} {
		if !slices.Contains(refused, forbidden) {
			t.Errorf("runtime-rootfs.sh does not refuse an image holding /%s", forbidden)
		}
	}
}
