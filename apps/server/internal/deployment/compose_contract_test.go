package deployment

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/buildinfo"
)

func TestComposeKeepsMediaDataDatabaseAndRuntimeBoundariesSeparate(t *testing.T) {
	contents, err := os.ReadFile("../../compose.yaml")
	if err != nil {
		t.Fatalf("read compose contract: %v", err)
	}
	compose := string(contents)
	server := composeService(t, compose, "velvet-server")
	serverRequirements := []string{
		"source: ./data\n        target: /data",
		"target: /media\n        read_only: true",
		"create_host_path: false",
		"TMPDIR: /run/velvet",
		"VELVET_PLAYBACK_RUNTIME_DIR: /data/generated/.playback-runtime",
		"/run/velvet:size=256m,mode=1777",
		"\n    read_only: true\n    tmpfs:",
	}
	for _, fragment := range serverRequirements {
		if !strings.Contains(server, fragment) {
			t.Errorf("velvet-server contract is missing %q", fragment)
		}
	}
	postgres := composeService(t, compose, "postgres")
	if !strings.Contains(postgres, "velvet-postgres:/var/lib/postgresql/data") {
		t.Fatal("PostgreSQL does not own its separate managed volume")
	}
	valkey := composeService(t, compose, "valkey")
	if strings.Contains(valkey, "volumes:") || strings.Contains(server, "target: /data/velvet.db") {
		t.Fatal("ephemeral cache or database internals leaked into Velvet application persistence")
	}
	initializer := composeService(t, compose, "data-init")
	for _, fragment := range []string{"chmod 0750", "$$PUID:$$PGID", "- CHOWN", "- DAC_OVERRIDE", "- FOWNER"} {
		if !strings.Contains(initializer, fragment) {
			t.Errorf("data-init contract is missing %q", fragment)
		}
	}
}

func TestContainerSmokeUsesAReachableSelfContainedDatabase(t *testing.T) {
	payload, err := os.ReadFile("../../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(payload)
	// The image's default DSN names the "postgres" host (Core is
	// Postgres only), so the smoke gives it one on the server's network.
	for _, required := range []string{
		"--network velvet-smoke --network-alias postgres",
		"velvet-server-smoke --network velvet-smoke",
	} {
		if !strings.Contains(workflow, required) {
			t.Errorf("container smoke contract is missing %q", required)
		}
	}
}

func TestSelfHostedReleaseArtifactsAreOfflineAndOperatorInspectable(t *testing.T) {
	files := map[string][]string{
		"../../compose.offline.yaml": {
			"pull_policy: never",
			"internal: true",
		},
		"../../compose.rootless.yaml": {
			"user: \"0:0\"",
			"cap_add: !reset []",
			"Rootless Docker maps container UID 0",
		},
		"../../Dockerfile": {
			"org.opencontainers.image.licenses",
			"/usr/share/velvet/ffmpeg.lock.json",
			"/usr/share/licenses/velvet-server",
		},
		"../../deploy/systemd/velvet-server.service": {
			"ProtectSystem=strict",
			"ReadOnlyPaths=/media",
			"ReadWritePaths=/data /run/velvet",
			"ExecStart=/usr/local/bin/velvet-server",
		},
		"../../deploy/systemd/velvet-server.env.example": {
			"VELVET_DATABASE_DRIVER=postgres",
			"VELVET_GENERATED_ASSET_DIR=/data/generated",
			"VELVET_PLAYBACK_RUNTIME_DIR=/data/generated/.playback-runtime",
			"VELVET_MANAGED_MEDIA_ROOT=/data/velvet",
			"VELVET_RUNTIME_DIR=/run/velvet",
		},
		"../../deploy/compose/accelerator-vaapi.example.yaml": {
			"/dev/dri/renderD128:/dev/dri/renderD128:rw",
			"VELVET_RENDER_GID",
		},
		"../../../../.github/workflows/release-container.yml": {
			"sbom: true",
			"provenance: mode=max",
			"network=none",
			"run-offline-release-conformance.sh",
			"assert-offline-egress-trace.sh",
			"docker rm --force velvet-offline >/dev/null 2>&1 || true",
			"database -c \"INSERT INTO schema_migrations",
			"socket-postgres.sh start velvet-offline-postgres",
			"velvet-offline-bundle-${RELEASE_VERSION}",
			"backup list 00000000-0000-4000-8000-000000000001",
		},
		"../../../../.github/workflows/transcode-hardware-conformance.yml": {
			"deploy/compose/accelerator-vaapi.example.yaml",
			"PathOnHost",
			"softwareFallback",
		},
	}
	for name, fragments := range files {
		payload, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read deployment artifact %s: %v", name, err)
		}
		for _, fragment := range fragments {
			if !strings.Contains(string(payload), fragment) {
				t.Errorf("deployment artifact %s is missing %q", name, fragment)
			}
		}
	}
}

func TestOfflineEgressTraceAllowsOnlyExplicitIsolatedDestinations(t *testing.T) {
	root := t.TempDir()
	prefix := filepath.Join(root, "trace")
	allowed := `connect(3, {sa_family=AF_INET, sin_port=htons(8080), sin_addr=inet_addr("127.0.0.1")}, 16) = 0
connect(4, {sa_family=AF_INET6, sin6_port=htons(8080), sin6_addr=inet_pton(AF_INET6, "::1")}, 28) = 0
sendmsg(5, {msg_name={sa_family=AF_INET, sin_port=htons(8443), sin_addr=inet_addr("172.19.0.2")}}, 0) = 12
`
	if err := os.WriteFile(prefix+".100", []byte(allowed), 0o600); err != nil {
		t.Fatalf("write allowed trace: %v", err)
	}
	summary := filepath.Join(root, "summary.txt")
	command := exec.Command("../../scripts/assert-offline-egress-trace.sh", prefix, summary, "172.19.0.2")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("loopback trace was rejected: %s: %v", output, err)
	}
	payload, err := os.ReadFile(summary)
	if err != nil || !strings.Contains(string(payload), "external_network_attempts=0") ||
		!strings.Contains(string(payload), "observed_network_attempts=3") {
		t.Fatalf("zero-egress summary is missing: %q %v", payload, err)
	}

	denied := `sendmmsg(5, [{msg_hdr={msg_name={sa_family=AF_INET, sin_port=htons(8443), sin_addr=inet_addr("172.19.0.2")}}, msg_len=12}, {msg_hdr={msg_name={sa_family=AF_INET, sin_port=htons(443), sin_addr=inet_addr("203.0.113.10")}, msg_iov=[{iov_base="private-request-payload", iov_len=23}]}, msg_len=23}], 2, 0) = 2
`
	if err := os.WriteFile(prefix+".101", []byte(denied), 0o600); err != nil {
		t.Fatalf("write denied trace: %v", err)
	}
	command = exec.Command("../../scripts/assert-offline-egress-trace.sh", prefix, summary, "172.19.0.2")
	if output, err := command.CombinedOutput(); err == nil || !strings.Contains(string(output), "203.0.113.10") ||
		strings.Contains(string(output), "private-request-payload") {
		t.Fatalf("external egress was not rejected with evidence: %s: %v", output, err)
	}
	if err := os.Remove(prefix + ".101"); err != nil {
		t.Fatalf("remove external trace: %v", err)
	}
	dnsOnly := `sendto(6, "private-dns-query", 17, 0, {sa_family=AF_INET, sin_port=htons(53), sin_addr=inet_addr("127.0.0.11")}, 16) = 17
`
	if err := os.WriteFile(prefix+".102", []byte(dnsOnly), 0o600); err != nil {
		t.Fatalf("write DNS trace: %v", err)
	}
	command = exec.Command("../../scripts/assert-offline-egress-trace.sh", prefix, summary, "172.19.0.2")
	if output, err := command.CombinedOutput(); err == nil || !strings.Contains(string(output), "127.0.0.11") ||
		strings.Contains(string(output), "private-dns-query") {
		t.Fatalf("unapproved DNS attempt was not rejected safely: %s: %v", output, err)
	}
}

func TestOfflineConformanceInitializesFailureEvidenceInAFreshWorkRoot(t *testing.T) {
	workRoot := filepath.Join(t.TempDir(), "fresh", "nested")
	command := exec.Command("../../scripts/run-offline-release-conformance.sh",
		"missing-image", workRoot, filepath.Join(workRoot, "missing-helper"))
	output, commandErr := command.CombinedOutput()
	if commandErr == nil {
		t.Fatalf("conformance unexpectedly accepted a missing helper: %s", output)
	}
	payload, err := os.ReadFile(filepath.Join(workRoot, "offline-egress-summary.txt"))
	if err != nil || !strings.Contains(string(payload), "status=started\n") ||
		!strings.Contains(string(payload), "failure_stage=initialization\n") {
		t.Fatalf("fresh-root failure evidence was not initialized: %q %v", payload, err)
	}
	if !strings.Contains(string(output), "offline conformance failed during stage: initialization") {
		t.Fatalf("failure did not identify its safe conformance stage: %s", output)
	}
}

func TestOfflineConformanceDiagnosesRequiredWorkflowFieldsAndShutdown(t *testing.T) {
	payload, err := os.ReadFile("../../scripts/run-offline-release-conformance.sh")
	if err != nil {
		t.Fatalf("read offline conformance script: %v", err)
	}
	contents := string(payload)
	for _, required := range []string{
		"required_workflow_string()",
		"offline workflow omitted required field",
		"offline server exited with status",
		"{{.HostConfig.NetworkMode}}",
		"offline backup command was not network-isolated",
		"stage=backup-create-response",
		"stage=backup-create-artifact",
		"--entrypoint /conformance",
		"dst=/data,readonly",
		"offline encrypted backup omitted its format marker",
		"failure_stage=%s",
	} {
		if !strings.Contains(contents, required) {
			t.Fatalf("offline conformance omits safe failure diagnostic %q", required)
		}
	}
}

func TestNativeSwiftGenerationKeepsPlatformImportsCapabilityGated(t *testing.T) {
	payload, err := os.ReadFile("../../scripts/generate-native-sdks.sh")
	if err != nil {
		t.Fatalf("read native SDK generator: %v", err)
	}
	contents := string(payload)
	for _, required := range []string{
		"fix-generated-swift.mjs",
		"#if canImport(FoundationNetworking)",
		"#if canImport(MobileCoreServices)",
		"URLSessionImplementations.swift",
		"grep -F",
	} {
		if !strings.Contains(contents, required) {
			t.Fatalf("native Swift generator omits Linux-safe import guard %q", required)
		}
	}
}

func TestAcceleratorOverrideIsLeastPrivilege(t *testing.T) {
	payload, err := os.ReadFile("../../deploy/compose/accelerator-vaapi.example.yaml")
	if err != nil {
		t.Fatalf("read accelerator override: %v", err)
	}
	contents := string(payload)
	for _, forbidden := range []string{"privileged: true", "/dev:/dev", "cap_add:"} {
		if strings.Contains(contents, forbidden) {
			t.Fatalf("accelerator override grants excessive access through %q", forbidden)
		}
	}
}

func TestOfflineBundlePinsOverrideOperatorDefaultsAndAreChecksummed(t *testing.T) {
	script, err := os.ReadFile("../../scripts/create-offline-bundle.sh")
	if err != nil {
		t.Fatalf("read offline bundle script: %v", err)
	}
	contents := string(script)
	if !strings.Contains(contents, "sha256sum images.tar images.env") {
		t.Fatal("offline image selection manifest is not covered by bundle checksums")
	}
	docs, err := os.ReadFile("../../docs/deployment.md")
	if err != nil {
		t.Fatalf("read deployment guide: %v", err)
	}
	load := "set -a; . ./.env; . ./images.env; set +a"
	if !strings.Contains(string(docs), load) {
		t.Fatal("offline bundle pins must be loaded after operator defaults")
	}
}

// The packaged media runtime is BtbN FFmpeg-Builds' static GPL build of FFmpeg
// release/8.1, downloaded, never compiled. The Dockerfile pins exactly the lock's per-architecture
// artifacts and checks the shipped binary against the lock's licence contract.
func TestContainerMediaManifestMatchesPinnedSource(t *testing.T) {
	lock, err := os.ReadFile("../buildinfo/ffmpeg.lock.json")
	if err != nil {
		t.Fatalf("read FFmpeg lock: %v", err)
	}
	dockerfile, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	contents := string(dockerfile)
	var manifest struct {
		Version   string `json:"version"`
		Artifacts map[string]struct {
			URL    string `json:"url"`
			SHA256 string `json:"sha256"`
		} `json:"artifacts"`
		BuildRecipe struct {
			Repository string `json:"repository"`
			Commit     string `json:"commit"`
		} `json:"buildRecipe"`
		License          string `json:"license"`
		LicenseProfile   string `json:"licenseProfile"`
		Nonfree          bool   `json:"nonfree"`
		NetworkProtocols bool   `json:"networkProtocols"`
		NonfreeCheck     struct {
			Absent []string `json:"absent"`
		} `json:"nonfreeCheck"`
		Libraries []struct {
			Name     string `json:"name"`
			License  string `json:"license"`
			Revision string `json:"revision"`
			Recipe   string `json:"recipe"`
		} `json:"libraries"`
	}
	if err := json.Unmarshal(lock, &manifest); err != nil {
		t.Fatalf("decode FFmpeg lock: %v", err)
	}
	for _, architecture := range []string{"amd64", "arm64"} {
		artifact := manifest.Artifacts[architecture]
		if artifact.URL == "" || len(artifact.SHA256) != 64 {
			t.Fatalf("FFmpeg lock has no pinned %s artifact: %#v", architecture, artifact)
		}
		for _, fragment := range []string{artifact.URL, "--checksum=sha256:" + artifact.SHA256,
			"FROM scratch AS media-download-" + architecture} {
			if !strings.Contains(contents, fragment) {
				t.Errorf("Dockerfile diverges from FFmpeg lock: missing %s", fragment)
			}
		}
	}
	if manifest.License != "GPL-3.0-or-later" || manifest.LicenseProfile != "gpl-compatible" || manifest.Nonfree {
		t.Errorf("FFmpeg lock licence = %q/%q nonfree=%v, want GPL-3.0-or-later without nonfree parts",
			manifest.License, manifest.LicenseProfile, manifest.Nonfree)
	}
	if manifest.BuildRecipe.Repository != "https://github.com/BtbN/FFmpeg-Builds" || len(manifest.BuildRecipe.Commit) != 40 {
		t.Errorf("FFmpeg lock does not pin the build recipe: %#v", manifest.BuildRecipe)
	}
	// Nothing on upstream FFmpeg's nonfree list ships: the lock says so, the library table agrees,
	// and the image checks the shipped binary.
	for _, nonfree := range []string{"libfdk_aac", "decklink", "libtls", "libnpp"} {
		if !slices.Contains(manifest.NonfreeCheck.Absent, nonfree) {
			t.Errorf("FFmpeg lock does not record %s as absent", nonfree)
		}
	}
	if len(manifest.Libraries) < 50 {
		t.Fatalf("FFmpeg lock lists only %d libraries", len(manifest.Libraries))
	}
	for _, library := range manifest.Libraries {
		lower := strings.ToLower(library.Name + " " + library.Recipe)
		if strings.Contains(lower, "fdk") || strings.Contains(lower, "decklink") || strings.Contains(lower, "npp") {
			t.Errorf("FFmpeg lock lists nonfree library %q", library.Name)
		}
		if library.License == "" || library.Revision == "" {
			t.Errorf("FFmpeg lock library %q has no licence or revision", library.Name)
		}
	}
	// Each listing is written to a file and must exit 0 (`! ffmpeg ... | grep`
	// passed when ffmpeg failed and printed nothing), and the build configuration and listings are
	// checked for the lock's whole absent list.
	for _, listing := range []string{"version", "buildconf", "encoders", "decoders", "filters", "hwaccels", "devices"} {
		if !strings.Contains(contents, `"$ffmpeg" -hide_banner -`+listing+` > /tmp/ffmpeg-`+listing) {
			t.Errorf("Dockerfile does not keep ffmpeg -%s in a file it checks", listing)
		}
	}
	for _, absent := range manifest.NonfreeCheck.Absent {
		if !strings.Contains(contents, absent) {
			t.Errorf("Dockerfile does not check that %s is absent", absent)
		}
	}
	// Every absent entry is looked for in every listing, in its hyphen and underscore spellings
	// (a hand-written pattern missed libnpp and cuda-nvcc).
	const listingLoop = "for name in "
	start := strings.Index(contents, listingLoop)
	if start < 0 {
		t.Fatal("Dockerfile has no listing loop over the absent entries")
	}
	loop, _, _ := strings.Cut(contents[start+len(listingLoop):], "; do")
	names := strings.Fields(loop)
	for _, absent := range manifest.NonfreeCheck.Absent {
		for _, spelling := range []string{strings.ReplaceAll(absent, "_", "-"), strings.ReplaceAll(absent, "-", "_")} {
			if !slices.Contains(names, spelling) {
				t.Errorf("the listing loop does not look for %s (from absent %s)", spelling, absent)
			}
		}
	}
	if !strings.Contains(contents, `! grep -q -i -F -- "${name}" /tmp/ffmpeg-encoders /tmp/ffmpeg-decoders /tmp/ffmpeg-filters /tmp/ffmpeg-devices /tmp/ffmpeg-hwaccels || exit 1;`) {
		t.Error("the listing loop does not search every listing file for each name")
	}
	for _, fragment := range []string{
		"for flag in --enable-nonfree --enable-libfdk-aac --enable-decklink --enable-libtls --enable-libnpp --enable-cuda-nvcc; do",
		"! grep -q -- \"${flag}\" /tmp/ffmpeg-buildconf || exit 1;",
		"! grep -q -i -E 'fdk|decklink|libtls|_npp|cuda_nvcc' /tmp/ffmpeg-encoders /tmp/ffmpeg-decoders /tmp/ffmpeg-filters /tmp/ffmpeg-devices",
		"grep -q -- '--disable-libfdk-aac' /tmp/ffmpeg-buildconf",
		"grep -q '^ffmpeg version " + manifest.Version + "' /tmp/ffmpeg-version",
		"grep -q ' png ' /tmp/ffmpeg-decoders",
		"grep -q ' libdav1d ' /tmp/ffmpeg-decoders",
		"grep -q ' mjpeg ' /tmp/ffmpeg-encoders",
		"grep -q ' libx264 ' /tmp/ffmpeg-encoders",
		"for filter in alimiter pan aformat scale zscale tonemap hwupload hwdownload scale_vaapi scale_cuda ${gpufilters}; do",
		`amd64) hwaccels="vaapi qsv cuda"; encoders="h264_vaapi h264_qsv h264_nvenc"; gpufilters="vpp_qsv scale_qsv" ;;`,
		"-c:v libx264 -pix_fmt yuv420p -f mp4 /tmp/encoder-smoke.mp4",
		"LIBVA_DRIVERS_PATH=/opt/velvet-media/dri",
		"VELVET_FFMPEG_PATH=/opt/velvet-media/bin/ffmpeg",
		"VELVET_FFPROBE_PATH=/opt/velvet-media/bin/ffprobe",
	} {
		if !strings.Contains(contents, fragment) {
			t.Errorf("Dockerfile diverges from FFmpeg lock: missing %s", fragment)
		}
	}
	// The image's GPU runtimes and the record of every package copied with them
	// (scripts/runtime-rootfs.sh, which the runtime-libraries stage runs).
	rootfs := string(mustRead(t, "../../scripts/runtime-rootfs.sh"))
	for _, fragment := range []string{
		// Intel's stack is built from source (intel_media_stack_contract_test.go); Debian's
		// GPU packages are Mesa's alone.
		`amd64) gpu="mesa-va-drivers" ;;`,
		`arm64) gpu="mesa-va-drivers" ;;`,
		"dpkg-query -W -f '${Package}=${Version}\\n' \"$package\"",
		`>"$out/usr/share/velvet/runtime-packages.txt"`,
		// LIBVA_DRIVERS_PATH is one directory: Mesa's drivers linked in, iHD beside them.
		`ln -s "$driver" "$out$built/dri/$(basename "$driver")"`,
	} {
		if !strings.Contains(rootfs, fragment) {
			t.Errorf("runtime-rootfs.sh diverges from the media runtime: missing %s", fragment)
		}
	}
	// FFmpeg is never compiled in the image, and VAAPI picks each device's own driver.
	for _, forbidden := range []string{"AS media-build", "./configure", "ffmpeg-8.1.2", "LIBVA_DRIVER_NAME"} {
		if strings.Contains(contents, forbidden) {
			t.Errorf("Dockerfile still contains %q", forbidden)
		}
	}
	// The media-download stage is picked by FROM media-download-${TARGETARCH}. BuildKit already defines
	// TARGETARCH in the global scope; under dockerfile:1.7 a bare global ARG TARGETARCH redefines it as
	// empty, and the build fails with `failed to parse stage name "media-download-"`.
	globalScope, _, _ := strings.Cut(contents, "\nFROM ")
	if strings.Contains(globalScope, "ARG TARGETARCH") {
		t.Errorf("Dockerfile redeclares TARGETARCH before its first FROM, which empties it in FROM media-download-${TARGETARCH}")
	}
	previousPackageType := buildinfo.PackageType
	buildinfo.PackageType = "container"
	t.Cleanup(func() { buildinfo.PackageType = previousPackageType })
	runtime := buildinfo.MediaRuntime()
	if runtime.Version != manifest.Version || runtime.SourceSHA256 != manifest.Artifacts[goruntime.GOARCH].SHA256 ||
		runtime.LicenseProfile != manifest.LicenseProfile || runtime.Nonfree == nil ||
		*runtime.Nonfree != manifest.Nonfree || runtime.NetworkProtocolsEnabled == nil ||
		*runtime.NetworkProtocolsEnabled != manifest.NetworkProtocols {
		t.Fatalf("system diagnostics diverge from FFmpeg lock: runtime=%#v lock=%#v", runtime, manifest)
	}
}

func composeService(t *testing.T, compose, name string) string {
	t.Helper()
	lines := strings.Split(compose, "\n")
	marker := "  " + name + ":"
	start := -1
	for index, line := range lines {
		if line == marker {
			start = index
			break
		}
	}
	if start < 0 {
		t.Fatalf("compose service %q is missing", name)
	}
	end := len(lines)
	for index := start + 1; index < len(lines); index++ {
		line := lines[index]
		if line != "" && !strings.HasPrefix(line, "    ") {
			end = index
			break
		}
	}
	return strings.Join(lines[start:end], "\n")
}
