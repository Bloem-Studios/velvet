package deployment

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeCargo writes a cargo that prints one crate for cargo tree and exits with status for the
// aarch64 target.
func fakeCargo(t *testing.T, aarch64Status string) string {
	t.Helper()
	bin := t.TempDir()
	body := "#!/bin/sh\necho 'itoa v1.0.11|MIT OR Apache-2.0'\n" +
		"case \"$*\" in *aarch64*) exit " + aarch64Status + ";; esac\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "cargo"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func resolveCrates(t *testing.T, bin string, lock string) (string, error) {
	t.Helper()
	crate := t.TempDir()
	if err := os.WriteFile(filepath.Join(crate, "Cargo.lock"), []byte(lock), 0o644); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("sh", filepath.Join("..", "..", "scripts", "ffmpeg-rust-crates-resolve.sh"), "rav1e", crate)
	command.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	output, err := command.Output()
	return string(output), err
}

const itoaLock = "[[package]]\nname = \"itoa\"\nversion = \"1.0.11\"\nchecksum = \"49f1f14873335454500d59611f1cf4a4b0f786f9ac11f4312a78e4cf2566695b\"\n"

// The crate inventory fails when cargo tree fails for either target, or a crate has no pinned
// checksum, instead of printing a partial inventory and exiting 0 (a pipe under
// sh -e hid cargo tree's exit status).
func TestTheRustCrateInventoryFailsWhenCargoTreeFails(t *testing.T) {
	if output, err := resolveCrates(t, fakeCargo(t, "0"), itoaLock); err != nil ||
		!strings.Contains(output, `"name":"itoa","version":"1.0.11","license":"MIT OR Apache-2.0","checksum":"49f1f148`) {
		t.Fatalf("a clean inventory: %q %v", output, err)
	}
	if output, err := resolveCrates(t, fakeCargo(t, "101"), itoaLock); err == nil {
		t.Fatalf("cargo tree failed for aarch64, yet the inventory exited 0 with %q", output)
	}
	if output, err := resolveCrates(t, fakeCargo(t, "0"), "[[package]]\nname = \"other\"\n"); err == nil {
		t.Fatalf("a crate without a pinned checksum, yet the inventory exited 0 with %q", output)
	}
}
