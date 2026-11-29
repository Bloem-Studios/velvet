package deployment

import (
	"regexp"
	"strings"
	"testing"
)

type intelMediaLock struct {
	Architectures []string `json:"architectures"`
	Components    []struct {
		Name         string `json:"name"`
		Version      string `json:"version"`
		Tag          string `json:"tag"`
		Commit       string `json:"commit"`
		Repository   string `json:"repository"`
		URL          string `json:"url"`
		SHA256       string `json:"sha256"`
		Archive      string `json:"archive"`
		License      string `json:"license"`
		LicenseFiles []struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
		} `json:"licenseFiles"`
		Ships []string `json:"ships"`
	} `json:"components"`
}

// Intel's media stack is built from pinned upstream source on amd64, not taken from
// Debian: every archive is the upstream release the lock records, pinned by SHA-256 in the
// Dockerfile, with nothing mirrored; the driver is the free-kernel build (Intel's closed kernels ship
// without source); every component ships its licence texts; and the image records the stack it ships.
func TestIntelMediaStackIsPinnedFreeAndNoticed(t *testing.T) {
	var lock intelMediaLock
	readJSON(t, "../../media/intel-media-stack.lock.json", &lock)
	if strings.Join(lock.Architectures, ",") != "amd64" {
		t.Errorf("the Intel stack is built for %v, want amd64 only", lock.Architectures)
	}
	dockerfile := string(mustRead(t, "../../Dockerfile"))
	_, sources := dockerfileStage(t, dockerfile, "intel-media-sources")
	want := map[string]bool{"gmmlib": true, "libva": true, "media-driver": true, "vpl-gpu-rt": true}
	sha := regexp.MustCompile(`^[0-9a-f]{64}$`)
	commit := regexp.MustCompile(`^[0-9a-f]{40}$`)
	for _, component := range lock.Components {
		if !want[component.Name] {
			t.Errorf("unexpected component %q", component.Name)
			continue
		}
		delete(want, component.Name)
		if component.Repository != "https://github.com/intel/"+component.Name {
			t.Errorf("%s comes from %s, want Intel's upstream repository", component.Name, component.Repository)
		}
		if !strings.HasPrefix(component.URL, component.Repository+"/") || !strings.Contains(component.URL, component.Tag) {
			t.Errorf("%s's archive %s is not its upstream release %s", component.Name, component.URL, component.Tag)
		}
		if !strings.Contains(component.Tag, component.Version) || !commit.MatchString(component.Commit) {
			t.Errorf("%s pins tag %q, version %q and commit %q", component.Name, component.Tag, component.Version, component.Commit)
		}
		if !sha.MatchString(component.SHA256) || component.License == "" || len(component.Ships) == 0 {
			t.Errorf("%s has no SHA-256, licence or shipped files", component.Name)
		}
		add := "ADD --checksum=sha256:" + component.SHA256 + " \\\n    " + component.URL + " /" + component.Archive + "\n"
		if !strings.Contains(sources, add) {
			t.Errorf("the intel-media-sources stage does not ADD %s as the lock pins it:\n%s", component.Name, add)
		}
		if len(component.LicenseFiles) == 0 {
			t.Errorf("%s ships no licence text", component.Name)
		}
		for _, file := range component.LicenseFiles {
			if !sha.MatchString(file.SHA256) || file.Path == "" || strings.Contains(file.Path, "..") {
				t.Errorf("%s licence file %+v", component.Name, file)
			}
		}
	}
	for missing := range want {
		t.Errorf("the lock has no %s", missing)
	}
	if strings.Count(sources, "ADD ") != len(lock.Components) {
		t.Errorf("the intel-media-sources stage adds %d archives, the lock records %d", strings.Count(sources, "ADD "), len(lock.Components))
	}

	// amd64 builds the stack; arm64, for which Intel ships no driver, gets an empty tree.
	if from, _ := dockerfileStage(t, dockerfile, "intel-media"); from != "intel-media-${TARGETARCH}" {
		t.Errorf("stage intel-media is FROM %s", from)
	}
	_, amd64 := dockerfileStage(t, dockerfile, "intel-media-amd64")
	_, arm64 := dockerfileStage(t, dockerfile, "intel-media-arm64")
	_, libraries := dockerfileStage(t, dockerfile, "runtime-libraries")
	_, rootfs := dockerfileStage(t, dockerfile, "runtime-rootfs")
	_, check := dockerfileStage(t, dockerfile, "runtime-check")
	for _, fragment := range []struct{ stage, body, text string }{
		{"intel-media-amd64", amd64, "RUN build-intel-media /tmp/intel-media-stack.lock.json /tmp/intel-media-stack.cdx.json /tmp/intel-media-sources /out"},
		{"intel-media-arm64", arm64, "RUN mkdir /out"},
		{"runtime-libraries", libraries, "COPY --from=intel-media /out/ /"},
		{"runtime-rootfs", rootfs, "COPY --from=intel-media /out/ /"},
		{"runtime-check", check, "Intel iHD driver for Intel(R) Gen Graphics - 26.3.5"},
		{"runtime-check", check, "readelf --dyn-syms --wide /rootfs/opt/velvet-media/lib/libmfx-gen.so.1.2"},
		// FFmpeg's static libva looks up __vaDriverInit_1_<minor> from its own minor down, so the
		// driver must export one at or below it, not merely some minor.
		{"runtime-check", check, `if [ "$minor" -le "$ffmpeg_va_minor" ]; then usable=$minor; fi`},
	} {
		if !strings.Contains(fragment.body, fragment.text) {
			t.Errorf("stage %s is missing %q", fragment.stage, fragment.text)
		}
	}
	for _, component := range lock.Components {
		if component.Name == "media-driver" && !strings.Contains(check, "- "+component.Version+"'") {
			t.Errorf("runtime-check does not check the driver is version %s", component.Version)
		}
	}
	// ffmpeg_va_minor is the VA-API minor of the libva FFmpeg links (libva's meson.build at the
	// revision ffmpeg.lock.json pins): an FFmpeg bump that moves that revision must revisit it.
	var ffmpegLock struct {
		Libraries []struct {
			Name     string `json:"name"`
			Revision string `json:"revision"`
		} `json:"libraries"`
	}
	readJSON(t, "../../internal/buildinfo/ffmpeg.lock.json", &ffmpegLock)
	libva := 0
	for _, library := range ffmpegLock.Libraries {
		if strings.HasPrefix(library.Name, "libva ") {
			libva++
			if !strings.Contains(check, "ffmpeg_va_minor=25") || library.Revision != "f052e984e0c8bf10784198cc311b23c567b1367f" ||
				!strings.Contains(dockerfile, "libva "+library.Revision[:8]+": VA-API 1.25") {
				t.Errorf("FFmpeg's libva is %s; check ffmpeg_va_minor in runtime-check and the comment naming its revision", library.Revision)
			}
		}
	}
	if libva != 1 {
		t.Errorf("ffmpeg.lock.json names %d libva libraries, want one", libva)
	}

	script := string(mustRead(t, "../../scripts/build-intel-media.sh"))
	for _, required := range []string{
		"-DENABLE_KERNELS=ON",
		"-DENABLE_NONFREE_KERNELS=OFF",
		"-DBUILD_KERNELS=OFF",
		"-DMFX_ENABLE_AENC=OFF",
		"grep -qx 'ENABLE_NONFREE_KERNELS:BOOL=OFF'",
		"grep -qx 'MFX_ENABLE_AENC:BOOL=OFF'",
		"sha256sum --check --strict --quiet",
		`-Ddriverdir="$prefix/dri"`,
		`echo "$prefix/lib" >"$out/etc/ld.so.conf.d/velvet-media.conf"`,
		`ln -s "$prefix/lib/libmfx-gen.so.1.2" "$out/usr/lib/x86_64-linux-gnu/libmfx-gen.so.1.2"`,
		`ln -s "$prefix/lib/libmfx-gen" "$out/usr/lib/x86_64-linux-gnu/libmfx-gen"`,
		`licences=$out/usr/share/licenses/velvet-server/intel-media`,
		`install_licences "$name" "$work/$name" "$licences/$name"`,
		"dpkg-buildflags --get CFLAGS",
		"dpkg-buildflags --get CPPFLAGS",
		"export DEB_CFLAGS_MAINT_STRIP=-g DEB_CXXFLAGS_MAINT_STRIP=-g",
		// Debian's default LDFLAGS have -z relro but not -z now.
		"export DEB_BUILD_MAINT_OPTIONS=hardening=+bindnow",
		"strip --strip-unneeded",
		// CMake seeds its flags from CFLAGS and CXXFLAGS only, never CPPFLAGS, so Debian's
		// _FORTIFY_SOURCE reaches gmmlib, iHD and the VPL runtime only through them; the linker
		// flags are passed for every kind of target.
		`CFLAGS="$CFLAGS $CPPFLAGS" CXXFLAGS="$CXXFLAGS $CPPFLAGS"`,
		`-DCMAKE_SHARED_LINKER_FLAGS="$LDFLAGS"`,
		`-DCMAKE_MODULE_LINKER_FLAGS="$LDFLAGS"`,
		`-DCMAKE_EXE_LINKER_FLAGS="$LDFLAGS"`,
		"-DCMAKE_EXPORT_COMPILE_COMMANDS=ON",
		// The driver's own hardening flags come after Debian's and are weaker.
		"-DMEDIA_BUILD_HARDENING=OFF",
		// The build fails unless the flags took effect.
		`check_compile_flags "$work/$name/build" "$fortify"`,
		`check_compile_flags "$work/libva/build" "$fortify"`,
		`check_stripped "$work/shipped"`,
		`check_hardened "$work/shipped"`,
		`check_fortify_imports "$work/fortified"`,
		"for library in dri/iHD_drv_video.so lib/libva.so.2 lib/libmfx-gen.so.1.2; do",
		"grep -q -w GNU_RELRO",
		"BIND_NOW",
	} {
		if !strings.Contains(script, required) {
			t.Errorf("build-intel-media.sh is missing %q", required)
		}
	}
	for _, forbidden := range []string{"ENABLE_NONFREE_KERNELS=ON", "MFX_ENABLE_AENC=ON", "MEDIA_BUILD_HARDENING=ON", "curl ", "wget ", "git clone"} {
		if strings.Contains(script, forbidden) {
			t.Errorf("build-intel-media.sh contains %q", forbidden)
		}
	}
	// No loop reads a pipe: dash has no pipefail, so a failing producer would feed it nothing and
	// the build would pass (TestIntelMediaBuildLoopsFailTheBuild runs each loop's failures).
	code := regexp.MustCompile(`(?m)^\s*#.*$`).ReplaceAllString(script, "")
	if pipe := regexp.MustCompile(`\|\s*(\\\n\s*)?while\b`); pipe.MatchString(code) {
		t.Errorf("build-intel-media.sh pipes into a while loop: %q", pipe.FindString(code))
	}

	// Debian's Intel packages never ship beside the built ones, and the image never forces a driver.
	rootfsScript := string(mustRead(t, "../../scripts/runtime-rootfs.sh"))
	if !strings.Contains(rootfsScript, `debian_forbidden="intel-media-va-driver intel-media-va-driver-non-free libigdgmm12 libva2 libva-drm2 libmfx-gen1.2"`) {
		t.Error("runtime-rootfs.sh does not refuse Debian's Intel media packages")
	}
	// The image check verifies every licence text the lock lists, by path and SHA-256, not just
	// that a component's directory holds something.
	for _, text := range []string{
		`.licenseFiles[] | "\(.sha256)  \($name)/\(.path)"`,
		`sha256sum --check --strict --quiet) <"$expected"`,
	} {
		if !strings.Contains(rootfsScript, text) {
			t.Errorf("runtime-rootfs.sh check is missing %q", text)
		}
	}
	if !strings.Contains(check, "apt-get install -y --no-install-recommends binutils jq") {
		t.Error("runtime-check does not install jq, which runtime-rootfs.sh check reads the lock with")
	}
	if strings.Contains(dockerfile, "LIBVA_DRIVER_NAME") || strings.Contains(dockerfile, "intel-media-va-driver-non-free") {
		t.Error("the Dockerfile forces a VA-API driver or installs the non-free one")
	}

	doc := string(mustRead(t, "../../docs/intel-media-stack.md"))
	for _, component := range lock.Components {
		if !strings.Contains(doc, component.Tag) || !strings.Contains(doc, component.SHA256) {
			t.Errorf("docs/intel-media-stack.md does not record %s %s and its SHA-256", component.Name, component.Tag)
		}
	}
	notice := string(mustRead(t, "../../media/NOTICE.md"))
	if !strings.Contains(notice, "/usr/share/licenses/velvet-server/intel-media/") {
		t.Error("media/NOTICE.md does not say where the Intel stack's licence texts are")
	}
}

// scripts/media/hw-smoke.sh runs only the image's own FFmpeg as its entrypoint, in throwaway
// containers with one render node, the render group and a read-only media mount: the image has no
// shell, so the script never needs one in it.
func TestHardwareSmokeNeedsNoShellInTheImage(t *testing.T) {
	script := string(mustRead(t, "../../../../scripts/media/hw-smoke.sh"))
	for _, required := range []string{
		"--entrypoint /opt/velvet-media/bin/ffmpeg",
		"--device \"$device\"",
		"--group-add \"$render_gid\"",
		",readonly",
		"-init_hw_device vaapi",
		"-hwaccel qsv",
		"-skip_frame nokey",
		"--rm",
		"-xerror",
		"-progress pipe:1",
		"grep -qx 'progress=end'",
		`-skip_frame nokey $decode -t "$seconds"`,
	} {
		if !strings.Contains(script, required) {
			t.Errorf("hw-smoke.sh is missing %q", required)
		}
	}
	for _, forbidden := range []string{"docker exec", "--entrypoint sh", "--entrypoint /bin/sh", "--entrypoint bash", "--privileged"} {
		if strings.Contains(script, forbidden) {
			t.Errorf("hw-smoke.sh uses %q", forbidden)
		}
	}
}
