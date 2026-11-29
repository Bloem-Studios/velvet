package extensions

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	wazerosys "github.com/tetratelabs/wazero/experimental/sys"
)

func TestRootedFileFlagsAndOffsetsStayBoundToOpenedFile(t *testing.T) {
	t.Parallel()
	if !rootedPlatformSupported {
		return
	} // Worker test asserts explicit refusal.
	root := t.TempDir()
	filesystem, err := openRootedFS(root)
	if err != nil {
		t.Fatal(err)
	}
	defer filesystem.Close()
	file, errno := filesystem.OpenFile("value", wazerosys.O_RDWR|wazerosys.O_CREAT|wazerosys.O_APPEND, 0o600)
	if errno != 0 {
		t.Fatal(errno)
	}
	defer file.Close()
	if _, errno := file.Readdir(1); errno != wazerosys.EBADF {
		t.Fatalf("regular file readdir: %v", errno)
	}
	if n, errno := file.Write([]byte("abc")); n != 3 || errno != 0 {
		t.Fatalf("write: %d %v", n, errno)
	}
	if errno := filesystem.Rename("value", "moved"); errno != 0 {
		t.Fatal(errno)
	}
	if err := os.WriteFile(filepath.Join(root, "value"), []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	if errno := file.SetAppend(false); errno != 0 || file.IsAppend() {
		t.Fatalf("disable append: %v", errno)
	}
	if n, errno := file.Pwrite([]byte("X"), 0); n != 1 || errno != 0 {
		t.Fatalf("positioned write after disabling append: %d %v", n, errno)
	}
	if errno := file.SetAppend(true); errno != 0 || !file.IsAppend() {
		t.Fatalf("enable append: %v", errno)
	}
	if n, errno := file.Write([]byte("Y")); n != 1 || errno != 0 {
		t.Fatalf("append: %d %v", n, errno)
	}
	if _, errno := file.Pwrite([]byte("bad"), 0); errno == 0 {
		t.Fatal("append-mode positioned write was accepted")
	}
	buf := make([]byte, 4)
	if n, errno := file.Pread(buf, 0); n != 4 || errno != 0 || string(buf) != "XbcY" {
		t.Fatalf("positioned read: %d %v %q", n, errno, buf)
	}
	if _, errno := file.Seek(0, io.SeekStart); errno != 0 {
		t.Fatal(errno)
	}
	if n, errno := file.Read(buf); n != 4 || errno != 0 || string(buf) != "XbcY" {
		t.Fatalf("read: %d %v %q", n, errno, buf)
	}
	if n, errno := file.Read(buf); n != 0 || errno != 0 {
		t.Fatalf("EOF: %d %v", n, errno)
	}
	if errno := file.Truncate(3); errno != 0 {
		t.Fatal(errno)
	}
	if errno := file.Sync(); errno != 0 {
		t.Fatal(errno)
	}
	if errno := file.Datasync(); errno != 0 {
		t.Fatal(errno)
	}
	if st, errno := file.Stat(); errno != 0 || st.Size != 3 {
		t.Fatalf("stat: %+v %v", st, errno)
	}
	if original, err := os.ReadFile(filepath.Join(root, "moved")); err != nil || string(original) != "Xbc" {
		t.Fatalf("opened file: %q %v", original, err)
	}
	if replacement, err := os.ReadFile(filepath.Join(root, "value")); err != nil || string(replacement) != "replacement" {
		t.Fatalf("descriptor operation reopened replaced path: %q %v", replacement, err)
	}
	if errno := file.Utimens(0, 0); errno != wazerosys.ENOSYS {
		t.Fatalf("unsupported descriptor timestamp mutation: %v", errno)
	}
	if errno := file.Close(); errno != 0 {
		t.Fatal(errno)
	}
	if _, errno := file.Read(buf); errno != wazerosys.EBADF {
		t.Fatalf("closed read: %v", errno)
	}
}

func TestRootedFilesystemConfinesEveryPathOperation(t *testing.T) {
	t.Parallel()
	if !rootedPlatformSupported {
		return
	} // Worker test asserts explicit refusal.
	scratch := t.TempDir()
	workspace := filepath.Join(scratch, "workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scratch, "sentinel"), []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(scratch, "outside-dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("sentinel", filepath.Join(scratch, "outside-link")); err != nil {
		t.Fatal(err)
	}
	filesystem, err := openRootedFS(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer filesystem.Close()
	if errno := filesystem.Symlink("..", "parent"); errno != 0 {
		t.Fatal(errno)
	}
	if err := os.WriteFile(filepath.Join(workspace, "inside"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		call func() wazerosys.Errno
	}{
		{"stat", func() wazerosys.Errno { _, errno := filesystem.Stat("parent/sentinel"); return errno }},
		{"lstat", func() wazerosys.Errno { _, errno := filesystem.Lstat("parent/sentinel"); return errno }},
		{"chmod", func() wazerosys.Errno { return filesystem.Chmod("parent/sentinel", 0o777) }},
		{"mkdir", func() wazerosys.Errno { return filesystem.Mkdir("parent/created", 0o700) }},
		{"rename-source", func() wazerosys.Errno { return filesystem.Rename("parent/sentinel", "stolen") }},
		{"rename-destination", func() wazerosys.Errno { return filesystem.Rename("inside", "parent/renamed") }},
		{"link-source", func() wazerosys.Errno { return filesystem.Link("parent/sentinel", "stolen") }},
		{"link-destination", func() wazerosys.Errno { return filesystem.Link("inside", "parent/hard") }},
		{"symlink-destination", func() wazerosys.Errno { return filesystem.Symlink("sentinel", "parent/soft") }},
		{"readlink", func() wazerosys.Errno { _, errno := filesystem.Readlink("parent/outside-link"); return errno }},
		{"rmdir", func() wazerosys.Errno { return filesystem.Rmdir("parent/outside-dir") }},
		{"unlink", func() wazerosys.Errno { return filesystem.Unlink("parent/sentinel") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if errno := tc.call(); errno == 0 {
				t.Fatal("path operation escaped the retained root")
			}
		})
	}
	if errno := filesystem.Symlink("/absolute", "absolute"); errno == 0 {
		t.Fatal("accepted absolute symlink target")
	}
	for _, name := range []string{"../sentinel", "/sentinel", "a/../../sentinel", "a\\b", "a\x00b", "C:sentinel"} {
		if file, errno := filesystem.OpenFile(name, wazerosys.O_RDWR|wazerosys.O_CREAT, 0o600); errno == 0 {
			_ = file.Close()
			t.Errorf("accepted unsupported path %q", name)
		}
	}
	if file, errno := filesystem.OpenFile("unknown-flags", wazerosys.Oflag(1<<31)|wazerosys.O_CREAT, 0o600); errno == 0 {
		_ = file.Close()
		t.Fatal("accepted unknown open flags")
	}
	if errno := filesystem.Symlink("inside", "soft"); errno != 0 {
		t.Fatal(errno)
	}
	if file, errno := filesystem.OpenFile("soft", wazerosys.O_NOFOLLOW, 0); errno == 0 {
		_ = file.Close()
		t.Fatal("ignored nofollow")
	}
	if file, errno := filesystem.OpenFile("inside", wazerosys.O_DIRECTORY, 0); errno != wazerosys.ENOTDIR {
		if file != nil {
			_ = file.Close()
		}
		t.Fatalf("ignored directory-only open: %v", errno)
	}
	if errno := filesystem.Chmod("inside", 0o400); errno != 0 {
		t.Fatalf("confined chmod: %v", errno)
	}
	directory, errno := filesystem.OpenFile(".", wazerosys.O_DIRECTORY, 0)
	if errno != 0 {
		t.Fatal(errno)
	}
	if errno := directory.SetAppend(true); errno != wazerosys.EISDIR {
		t.Errorf("directory append flags: %v", errno)
	}
	if errno := directory.Close(); errno != 0 {
		t.Fatal(errno)
	}
	if errno := filesystem.Utimens("inside", 0, 0); errno != wazerosys.ENOSYS {
		t.Fatalf("unsupported path timestamp mutation: %v", errno)
	}
	if data, err := os.ReadFile(filepath.Join(scratch, "sentinel")); err != nil || string(data) != "unchanged" {
		t.Fatalf("outside sentinel changed: %q %v", data, err)
	}
	if info, err := os.Stat(filepath.Join(scratch, "sentinel")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("outside metadata changed: %v %v", info, err)
	}
	if entries, err := os.ReadDir(scratch); err != nil || len(entries) != 4 {
		t.Fatalf("outside directory changed: %v %v", entries, err)
	}
}
