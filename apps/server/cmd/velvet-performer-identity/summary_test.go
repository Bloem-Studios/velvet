package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

var updateRepairSummary = flag.Bool("update-repair-summary", false, "rewrite testdata/*.golden.md")

// The golden documents are the review an administrator reads for the fixture previews.
// Every name in the fixtures is invented.
func TestRepairSummaryGolden(t *testing.T) {
	cases := []struct{ name, preview, base, golden string }{
		{"links", "repair-preview.json", "https://velvet.example.test/", "repair-summary.golden.md"},
		{"no links", "repair-preview.json", "", "repair-summary-nolinks.golden.md"},
		{"empty", "repair-preview-empty.json", "", "repair-summary-empty.golden.md"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			preview, err := readRepairPreview(filepath.Join("testdata", test.preview))
			if err != nil {
				t.Fatal(err)
			}
			base, err := performerPageBase(test.base)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := renderRepairSummary(&out, preview, filepath.Join("testdata", test.preview), base); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", test.golden)
			if *updateRepairSummary {
				if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if out.String() != string(want) {
				t.Fatalf("summary differs from %s (rerun with -update-repair-summary to accept):\n%s", path, out.String())
			}
		})
	}
}

// The document's promises: a new performer is never linked and its preview ID never shown, every
// existing performer it names is linked, data never carries HTML or a link of its own, and the
// sections with nothing to say are left out.
func TestRepairSummaryContent(t *testing.T) {
	preview, err := readRepairPreview(filepath.Join("testdata", "repair-preview.json"))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := renderRepairSummary(&out, preview, "performer-identity-repair.json", "https://velvet.example.test"); err != nil {
		t.Fatal(err)
	}
	document := out.String()
	for _, action := range preview.Actions {
		if action.Split == nil {
			continue
		}
		for _, id := range action.Split.NewEntities {
			if strings.Contains(document, id) {
				t.Errorf("the document names new performer %s, which does not exist until apply", id)
			}
		}
		if id := action.Split.Plan.EntityID; !strings.Contains(document, "(<https://velvet.example.test/performer/"+id+">)") {
			t.Errorf("existing performer %s is not linked", id)
		}
	}
	for _, section := range []string{"## New performers from one-word names", "## Review suggestions",
		"### Duplicate credits corrected (1 action)", "### Stale StashDB IDs detached (1 action)", "### Proposals closed"} {
		if !strings.Contains(document, section) {
			t.Errorf("missing section %q", section)
		}
	}
	for _, section := range []string{"### Splits", "### Provider IDs moved", "### Scene-rule credit folds",
		"### Performers left whole for review", "### Provider ID moves left for review", "majority"} {
		if strings.Contains(document, section) {
			t.Errorf("section %q has nothing to list but is in the document", section)
		}
	}
	for _, unsafe := range []string{"<b>", "<i>", "](http://evil", "\nsecond line", "| `x`"} {
		if strings.Contains(document, unsafe) {
			t.Errorf("data reached the document unescaped: %q", unsafe)
		}
	}
}

func TestRepairSummaryRefusesAnEditedPreview(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "repair-preview.json"))
	if err != nil {
		t.Fatal(err)
	}
	var preview map[string]any
	if err := json.Unmarshal(raw, &preview); err != nil {
		t.Fatal(err)
	}
	preview["top50"] = []any{}
	edited, _ := json.Marshal(preview)
	path := filepath.Join(t.TempDir(), "edited.json")
	if err := os.WriteFile(path, edited, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readRepairPreview(path); err == nil || !strings.Contains(err.Error(), "digest") {
		t.Fatalf("an edited preview was read: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"version":4,"surprise":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readRepairPreview(path); err == nil {
		t.Fatal("a preview with an unknown field was read")
	}
}

func TestMarkdownEscaping(t *testing.T) {
	for value, want := range map[string]string{
		"Plain Name":             "Plain Name",
		"A.J. O'Neil-Smith":      `A\.J\. O'Neil-Smith`,
		"a|b*c_d[e](f)`g`":       "a\\|b\\*c\\_d\\[e\\]\\(f\\)\\`g\\`",
		"<script>x</script> & y": "&lt;script&gt;x&lt;/script&gt; &amp; y",
		"line\nbreak\r\tend":     "line break end",
		"www.example.test":       `www\.example\.test`,
		"rtl‮evil":               "rtlevil",
		"":                       "(no name)",
		"# heading":              `\# heading`,
	} {
		if got := text(value); got != want {
			t.Errorf("text(%q) = %q, want %q", value, got, want)
		}
	}
	for value, want := range map[string]string{
		"0197-abc": "`0197-abc`",
		"a`b":      "``a`b``",
		"`edge":    "`` `edge ``",
		"x\ny":     "`x y`",
	} {
		if got := code(value); got != want {
			t.Errorf("code(%q) = %q, want %q", value, got, want)
		}
	}
	if got := shellQuote("it's"); got != `'it'\''s'` {
		t.Errorf("shellQuote = %q", got)
	}
}

func TestParseOptionsRepairSummary(t *testing.T) {
	opts, err := parseOptions([]string{"--repair-summary", "preview.json", "--base-url", "https://velvet.example.test/app/"})
	if err != nil || opts.repairSummary != "preview.json" || opts.baseURL != "https://velvet.example.test/app" {
		t.Fatalf("summary options = %+v, %v", opts, err)
	}
	if opts, err := parseOptions([]string{"--repair-summary", "preview.json"}); err != nil || opts.baseURL != "" {
		t.Fatalf("summary without a base URL = %+v, %v", opts, err)
	}
	for _, args := range [][]string{
		{"--repair-summary", "preview.json", "--library", "lib"},
		{"--repair-summary", "preview.json", "--apply"},
		{"--repair-summary", "preview.json", "--repair-preview"},
		{"--repair-summary", "preview.json", "--apply-repair-preview", "preview.json"},
		{"--repair-summary", "preview.json", "--undo-repair-event", "event"},
		{"--repair-summary", "preview.json", "--resume", "job"},
		{"--repair-summary", "preview.json", "--apply-dry-run", "job"},
		{"--repair-summary", ""},
		{"--base-url", "https://velvet.example.test"},
		{"--library", "lib", "--repair-preview", "--base-url", "https://velvet.example.test"},
		{"--repair-summary", "preview.json", "--base-url", "javascript:alert(1)"},
		{"--repair-summary", "preview.json", "--base-url", "https://velvet.example.test/?q=1"},
		{"--repair-summary", "preview.json", "--base-url", "velvet.example.test"},
		{"--repair-summary", "preview.json", "extra"},
	} {
		if _, err := parseOptions(args); err == nil {
			t.Errorf("parseOptions(%q) was accepted", args)
		}
	}
}

func TestParseOptionsExistingModes(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"--apply"},
		{"--library", "a", "--library", "b"},
		{"--library", "lib", "--apply-dry-run", "job"},
		{"--library", "lib", "--resume", "job"},
		{"--library", "lib", "--repair-preview"},
		{"--library", "lib", "--apply-repair-preview", "preview.json"},
		{"--library", "lib", "--undo-repair-event", "event"},
	} {
		if _, err := parseOptions(args); err != nil {
			t.Errorf("parseOptions(%q) = %v", args, err)
		}
	}
	for _, args := range [][]string{
		{"--repair-preview"},
		{"--library", "lib", "--repair-preview", "--apply"},
		{"--library", "lib", "--repair-preview", "--undo-repair-event", "event"},
		{"--apply-dry-run", "job"},
		{"--library", "lib", "--resume", "job", "--apply-dry-run", "job"},
		{"--library", "lib", "--resume", "job", "--apply"},
	} {
		if _, err := parseOptions(args); err == nil {
			t.Errorf("parseOptions(%q) was accepted", args)
		}
	}
}

// redigest seals a preview the way the preview writes it: the digest is the SHA-256 of the
// preview encoded with an empty digest.
func redigest(t *testing.T, preview storage.PerformerIdentityRepairPreview) storage.PerformerIdentityRepairPreview {
	t.Helper()
	preview.Digest = ""
	encoded, err := json.Marshal(preview)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(encoded)
	preview.Digest = hex.EncodeToString(sum[:])
	return preview
}

// A version 4 preview has no studio networks, so its apply would stop at the first networked
// studio; the summary refuses it as the apply does, even sealed with a matching digest.
func TestRepairSummaryRefusesAnOlderVersion(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "repair-preview.json"))
	if err != nil {
		t.Fatal(err)
	}
	var preview storage.PerformerIdentityRepairPreview
	if err := json.Unmarshal(raw, &preview); err != nil {
		t.Fatal(err)
	}
	preview.Version = 4
	older, _ := json.Marshal(redigest(t, preview))
	path := filepath.Join(t.TempDir(), "older.json")
	if err := os.WriteFile(path, older, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readRepairPreview(path); err == nil {
		t.Fatal("a version 4 preview was read")
	}
}

// The fixtures are sealed: rerun with -update-repair-summary after editing one to reseal it.
func TestRepairSummaryFixturesAreSealed(t *testing.T) {
	for _, name := range []string{"repair-preview.json", "repair-preview-empty.json"} {
		path := filepath.Join("testdata", name)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var preview storage.PerformerIdentityRepairPreview
		if err := json.Unmarshal(raw, &preview); err != nil {
			t.Fatal(err)
		}
		if sealed := redigest(t, preview); sealed.Digest != preview.Digest {
			if !*updateRepairSummary {
				t.Fatalf("%s is not sealed (rerun with -update-repair-summary)", name)
			}
			fixed := strings.Replace(string(raw), `"digest": "`+preview.Digest+`"`, `"digest": "`+sealed.Digest+`"`, 1)
			if err := os.WriteFile(path, []byte(fixed), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A preview of one-word detachments only still sums the credits they change.
func TestRepairSummaryCountsCreditsOfNameOnlyPreview(t *testing.T) {
	preview, err := readRepairPreview(filepath.Join("testdata", "repair-preview.json"))
	if err != nil {
		t.Fatal(err)
	}
	var kept []storage.PerformerRepairAction
	for _, action := range preview.Actions {
		if action.Kind == "name_only_detach" {
			kept = append(kept, action)
		}
	}
	if len(kept) == 0 {
		t.Fatal("the fixture has no one-word detachment")
	}
	preview.Actions = kept
	var out bytes.Buffer
	if err := renderRepairSummary(&out, preview, "performer-identity-repair.json", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "### Credit changes") {
		t.Fatalf("no credit changes in a one-word-only document:\n%s", out.String())
	}
}
