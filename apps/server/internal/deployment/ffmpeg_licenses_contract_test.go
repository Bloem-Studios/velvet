package deployment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The packaged FFmpeg ships the license texts and copyright notices of itself and of everything
// its build puts in the binary: BSD, MIT, zlib and
// Apache-2.0 require the texts with the binary, and GPL and LGPL their license texts. That covers
// every lock entry whose code is linked or compiled in from headers, including the sub-dependencies
// the recipes fetch themselves and the Rust crates rav1e and librsvg link. Build-only and unlinked
// entries ship nothing. The texts are vendored at each entry's pinned revision (a crate from its
// .crate file, pinned by SHA-256) by scripts/vendor-ffmpeg-licenses.mjs, keep their original paths,
// are verified by the image build and installed read-only at
// /usr/share/licenses/velvet-server/ffmpeg/<library>/.
func TestEveryLinkedLibraryShipsItsLicenceTexts(t *testing.T) {
	var lock struct {
		Upstream struct {
			Repository string `json:"repository"`
			Commit     string `json:"commit"`
		} `json:"upstream"`
		Libraries []struct {
			Name       string `json:"name"`
			Repository string `json:"repository"`
			Revision   string `json:"revision"`
			Checksum   string `json:"checksum"`
			Use        string `json:"use"`
		} `json:"libraries"`
	}
	readJSON(t, "../buildinfo/ffmpeg.lock.json", &lock)
	var manifest struct {
		Libraries []struct {
			Name       string `json:"name"`
			Repository string `json:"repository"`
			Revision   string `json:"revision"`
			Checksum   string `json:"checksum"`
			Directory  string `json:"directory"`
			Files      []struct {
				Path   string `json:"path"`
				SHA256 string `json:"sha256"`
			} `json:"files"`
		} `json:"libraries"`
		NotShipped []struct {
			Name string `json:"name"`
			Use  string `json:"use"`
		} `json:"notShipped"`
		Missing []string `json:"missing"`
	}
	readJSON(t, "../../media/ffmpeg-licenses.lock.json", &manifest)
	const root = "../../media/licenses"

	type pin struct{ name, repository, revision, checksum, use string }
	want := []pin{{"FFmpeg", lock.Upstream.Repository, lock.Upstream.Commit, "", "linked"}}
	for _, library := range lock.Libraries {
		use := library.Use
		if use == "" {
			use = "linked" // an entry without a use is linked
		}
		want = append(want, pin{library.Name, library.Repository, library.Revision, library.Checksum, use})
	}
	shipped := map[string]int{}
	for index, library := range manifest.Libraries {
		shipped[library.Name] = index
	}
	notShipped := map[string]string{}
	for _, entry := range manifest.NotShipped {
		notShipped[entry.Name] = entry.Use
	}
	directories := map[string]bool{}
	recorded := map[string]bool{}
	var sums []string
	for _, expected := range want {
		inBinary := expected.use == "linked" || expected.use == "headers"
		if !inBinary {
			if expected.use != "build-only" && expected.use != "not-linked" {
				t.Errorf("%s: unknown use %q", expected.name, expected.use)
			}
			if _, ok := shipped[expected.name]; ok {
				t.Errorf("%s is %s, nothing of it is in the binary, but its texts ship", expected.name, expected.use)
			}
			if notShipped[expected.name] != expected.use {
				t.Errorf("%s (%s) is not recorded as not shipped", expected.name, expected.use)
			}
			continue
		}
		index, ok := shipped[expected.name]
		if !ok {
			t.Errorf("%s is in ffmpeg.lock.json but ships no license texts; run scripts/vendor-ffmpeg-licenses.mjs", expected.name)
			continue
		}
		library := manifest.Libraries[index]
		if library.Repository != expected.repository || library.Revision != expected.revision || library.Checksum != expected.checksum {
			t.Errorf("%s license texts come from %s@%s (%s), but the lock pins %s@%s (%s)", expected.name,
				library.Repository, library.Revision, library.Checksum, expected.repository, expected.revision, expected.checksum)
		}
		if len(library.Files) == 0 {
			t.Errorf("%s ships no license file", expected.name)
		}
		directories[library.Directory] = true
		for _, file := range library.Files {
			relative := filepath.ToSlash(filepath.Join(library.Directory, file.Path))
			recorded[relative] = true
			sums = append(sums, file.SHA256+"  "+relative)
			payload, err := os.ReadFile(filepath.Join(root, relative))
			if err != nil {
				t.Errorf("%s: %v", expected.name, err)
				continue
			}
			if digest := sha256.Sum256(payload); hex.EncodeToString(digest[:]) != file.SHA256 {
				t.Errorf("%s differs from the text recorded at the pinned revision", relative)
			}
			if pointer.Match(payload) {
				t.Errorf("%s is only a pointer to another file (%q), not a license text", relative, strings.TrimSpace(string(payload)))
			}
		}
	}
	if len(manifest.Libraries)+len(manifest.NotShipped) != len(want) {
		t.Errorf("media/ffmpeg-licenses.lock.json records %d shipped and %d unshipped entries; FFmpeg and the lock name %d",
			len(manifest.Libraries), len(manifest.NotShipped), len(want))
	}
	if len(manifest.Missing) != 0 {
		t.Errorf("libraries without license texts: %v", manifest.Missing)
	}
	// Nothing in the installed directory is outside the lock and the manifest.
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		relative, _ := filepath.Rel(root, path)
		relative = filepath.ToSlash(relative)
		if relative == "SHA256SUMS" {
			return nil
		}
		if !directories[strings.SplitN(relative, "/", 2)[0]] {
			t.Errorf("media/licenses/%s belongs to no shipped library in ffmpeg.lock.json", relative)
		} else if !recorded[relative] {
			t.Errorf("media/licenses/%s is not recorded in media/ffmpeg-licenses.lock.json", relative)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The image build verifies against SHA256SUMS; it must say exactly what the manifest says.
	checksums, err := os.ReadFile(filepath.Join(root, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	listed := strings.Split(strings.TrimSpace(string(checksums)), "\n")
	slices.Sort(listed)
	slices.Sort(sums)
	if !slices.Equal(listed, sums) {
		t.Errorf("media/licenses/SHA256SUMS does not match media/ffmpeg-licenses.lock.json")
	}

	dockerfile, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{
		"AS ffmpeg-licenses",
		"COPY media/licenses /tmp/ffmpeg-licenses",
		"sha256sum --check --strict --quiet SHA256SUMS",
		`test "$(find . -type f ! -name SHA256SUMS | wc -l)" -eq "$(wc -l < SHA256SUMS)"`,
		"find /out/ffmpeg -type d -exec chmod 0555 {} +",
		"find /out/ffmpeg -type f -exec chmod 0444 {} +",
		"COPY --from=ffmpeg-licenses /out/ /usr/share/licenses/velvet-server/",
	} {
		if !strings.Contains(string(dockerfile), fragment) {
			t.Errorf("Dockerfile does not install the verified license texts: missing %q", fragment)
		}
	}
	notice, err := os.ReadFile("../../media/NOTICE.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(notice), "/usr/share/licenses/velvet-server/ffmpeg/") {
		t.Error("media/NOTICE.md does not point at the installed license texts")
	}
}

// pointer matches a file that only names another file, as a git symlink flattened to its target
// path reads (for example "../COPYING" or "LICENSES/LGPL-2.1-or-later.txt").
var pointer = regexp.MustCompile(`\A\s*(\.\./|\./)?[\w.+-]+(/[\w.+-]+)*\s*\z`)

func readJSON(t *testing.T, path string, value any) {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(payload, value); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}
