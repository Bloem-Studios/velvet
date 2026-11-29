//go:build unix

package confinedfile

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestOpenRegularKeepsOpenedRootConfinement(t *testing.T) {
	parent := t.TempDir()
	directory := filepath.Join(parent, "root")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "image.jpg"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "outside.jpg"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(directory, "nested", "deeper"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "nested", "image.jpg"), []byte("nested"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(directory, "fifo-parent"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"inside-link": "image.jpg", "outside-link": "../outside.jpg", "absolute-link": filepath.Join(parent, "outside.jpg"), "source-link": "root", "nested-link": "nested/deeper", "outside-parent": ".."} {
		base := directory
		if name == "source-link" {
			base = parent
		}
		if err := os.Symlink(target, filepath.Join(base, name)); err != nil {
			t.Fatal(err)
		}
	}
	root, err := OpenRoot(filepath.Join(parent, "source-link"))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Rename(directory, directory+".moved"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"image.jpg": "inside", "./image.jpg": "inside",
		"nested-link/../image.jpg": "nested", "nested-link/../../image.jpg": "inside",
	} {
		file, info, err := OpenRegular(root, name)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(file)
		_ = file.Close()
		if readErr != nil || string(body) != want || info.Size() != int64(len(want)) {
			t.Fatalf("opened root lost after rename: %q info=%v err=%v", body, info, readErr)
		}
	}
	for _, name := range []string{
		"inside-link", "nested-link/../../inside-link", "outside-link", "absolute-link",
		"../outside.jpg", filepath.Join(parent, "outside.jpg"), "outside-parent/outside.jpg",
		"nested-link/../../../outside.jpg", "fifo-parent/image.jpg", "nested", "nested-link",
		"", ".", "..", "nested/..", "image.jpg/..", "image.jpg/.", "image.jpg/", "image.jpg\x00suffix",
	} {
		file, _, err := OpenRegular(root, name)
		if file != nil {
			_ = file.Close()
		}
		if err == nil || file != nil {
			t.Fatalf("accepted symlink, nonregular or escaping path %q", name)
		}
		if name == "inside-link" && !errors.Is(err, unix.ELOOP) {
			t.Fatalf("final symlink rejection: %v", err)
		}
		if name == "." && !errors.Is(err, ErrNotRegular) {
			t.Fatalf("directory rejection: %v", err)
		}
	}
}

func TestOpenRootRejectsFIFO(t *testing.T) {
	if path := os.Getenv("VELVET_CONFINED_FIFO_ROOT"); path != "" {
		// Constant limits: Rlimit is uint64 on Linux and darwin, int64 on FreeBSD.
		for resource, limit := range map[int]syscall.Rlimit{syscall.RLIMIT_CPU: {Cur: 3, Max: 3},
			syscall.RLIMIT_NOFILE: {Cur: 128, Max: 128}, syscall.RLIMIT_FSIZE: {Cur: 16 << 20, Max: 16 << 20}} {
			if err := syscall.Setrlimit(resource, &limit); err != nil {
				t.Fatal(err)
			}
		}
		root, err := OpenRoot(path)
		if root != nil {
			_ = root.Close()
		}
		if root != nil || !errors.Is(err, unix.ENOTDIR) {
			t.Fatalf("FIFO root rejection: root=%v err=%v", root, err)
		}
		return
	}
	directory := t.TempDir()
	path := filepath.Join(directory, "fifo")
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOpenRootRejectsFIFO$", "-test.v")
	cmd.Env = []string{"VELVET_CONFINED_FIFO_ROOT=" + path, "TMPDIR=" + directory, "GOMAXPROCS=2"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child failed (watchdog=%v): %v\n%s", ctx.Err(), err, output)
	}
}

// legacyWorkingDirectory makes the working directory hold legacy/media/video.mp4,
// what a relative locator "legacy/media" would find if anything resolved it there.
func legacyWorkingDirectory(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "legacy", "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "legacy", "media", "video.mp4"), []byte("unrelated"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(base)
	return base
}

// OpenRoot refuses a relative root, even with the
// working directory holding a matching directory.
func TestOpenRootRefusesARelativeRoot(t *testing.T) {
	legacyWorkingDirectory(t)
	for _, root := range []string{"legacy/media", "./legacy/media", "legacy"} {
		if opened, err := OpenRoot(root); !errors.Is(err, ErrRootNotAbsolute) {
			if opened != nil {
				_ = opened.Close()
			}
			t.Fatalf("OpenRoot(%q) = %v; want it refused", root, err)
		}
	}
}
