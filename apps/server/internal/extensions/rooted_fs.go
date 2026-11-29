package extensions

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"

	wazerosys "github.com/tetratelabs/wazero/experimental/sys"
	"github.com/tetratelabs/wazero/sys"
)

// These implement the complete wazero v1.12.0 experimental FS/File interfaces.
// Keep the assertions (without embedding defaults) so an interface change needs
// an explicit confinement review. No operation falls back to a pathname mount.
var (
	_ wazerosys.FS   = (*rootedFS)(nil)
	_ wazerosys.File = (*rootedFile)(nil)
)

type rootedFS struct{ root *os.Root }

func openRootedFS(path string) (*rootedFS, error) {
	if !rootedPlatformSupported {
		return nil, errors.New("confined extension filesystem is unsupported on this platform")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	return &rootedFS{root: root}, nil
}

func (f *rootedFS) Close() error { return f.root.Close() }

// WASI supplies slash-separated names relative to this mount. Root is the
// security boundary; validation additionally refuses ambiguous host syntax.
func rootedName(name string) bool {
	return fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00:")
}

func (f *rootedFS) OpenFile(name string, flag wazerosys.Oflag, perm fs.FileMode) (wazerosys.File, wazerosys.Errno) {
	if name == "" {
		name = "."
	}
	if !rootedName(name) {
		return nil, wazerosys.EINVAL
	}
	hostFlags, errno := rootedOpenFlags(flag)
	if errno != 0 {
		return nil, errno
	}
	file, err := rootedOpenFile(f.root, name, hostFlags, perm.Perm(), flag&wazerosys.O_NOFOLLOW != 0)
	if err != nil {
		return nil, wazerosys.UnwrapOSError(err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, wazerosys.UnwrapOSError(err)
	}
	if !info.Mode().IsRegular() && !info.IsDir() {
		_ = file.Close()
		return nil, wazerosys.ENOTSUP
	}
	if flag&wazerosys.O_DIRECTORY != 0 && !info.IsDir() {
		_ = file.Close()
		return nil, wazerosys.ENOTDIR
	}
	return &rootedFile{file: file, appendMode: flag&wazerosys.O_APPEND != 0}, 0
}

func (f *rootedFS) Lstat(name string) (sys.Stat_t, wazerosys.Errno) {
	if !rootedName(name) {
		return sys.Stat_t{}, wazerosys.EINVAL
	}
	info, err := f.root.Lstat(name)
	return rootedStat(info, err)
}
func (f *rootedFS) Stat(name string) (sys.Stat_t, wazerosys.Errno) {
	if !rootedName(name) {
		return sys.Stat_t{}, wazerosys.EINVAL
	}
	info, err := f.root.Stat(name)
	return rootedStat(info, err)
}
func rootedStat(info fs.FileInfo, err error) (sys.Stat_t, wazerosys.Errno) {
	if err != nil {
		return sys.Stat_t{}, wazerosys.UnwrapOSError(err)
	}
	return sys.NewStat_t(info), 0
}
func (f *rootedFS) Mkdir(name string, perm fs.FileMode) wazerosys.Errno {
	if !rootedName(name) {
		return wazerosys.EINVAL
	}
	return wazerosys.UnwrapOSError(f.root.Mkdir(name, perm.Perm()))
}
func (f *rootedFS) Chmod(name string, perm fs.FileMode) wazerosys.Errno {
	file, errno := f.OpenFile(name, wazerosys.O_RDONLY, 0)
	if errno != 0 {
		return errno
	}
	defer file.Close()
	return wazerosys.UnwrapOSError(file.(*rootedFile).file.Chmod(perm.Perm()))
}
func (f *rootedFS) Rename(from, to string) wazerosys.Errno {
	if !rootedName(from) || !rootedName(to) {
		return wazerosys.EINVAL
	}
	return wazerosys.UnwrapOSError(f.root.Rename(from, to))
}
func (f *rootedFS) Rmdir(name string) wazerosys.Errno  { return f.remove(name, true) }
func (f *rootedFS) Unlink(name string) wazerosys.Errno { return f.remove(name, false) }
func (f *rootedFS) remove(name string, directory bool) wazerosys.Errno {
	if !rootedName(name) {
		return wazerosys.EINVAL
	}
	return wazerosys.UnwrapOSError(rootedRemove(f.root, name, directory))
}
func (f *rootedFS) Link(from, to string) wazerosys.Errno {
	if !rootedName(from) || !rootedName(to) {
		return wazerosys.EINVAL
	}
	return wazerosys.UnwrapOSError(f.root.Link(from, to))
}
func (f *rootedFS) Symlink(target, name string) wazerosys.Errno {
	// Relative targets may contain ..; Root denies an escaping dereference.
	if !rootedName(name) || target == "" || strings.HasPrefix(target, "/") || strings.ContainsAny(target, "\\\x00:") {
		return wazerosys.EINVAL
	}
	return wazerosys.UnwrapOSError(f.root.Symlink(target, name))
}
func (f *rootedFS) Readlink(name string) (string, wazerosys.Errno) {
	if !rootedName(name) {
		return "", wazerosys.EINVAL
	}
	target, err := f.root.Readlink(name)
	return target, wazerosys.UnwrapOSError(err)
}

// Timestamp mutation is deliberately unsupported until it can be implemented
// through the retained descriptor at the precision WASI requires on each host.
func (f *rootedFS) Utimens(string, int64, int64) wazerosys.Errno { return wazerosys.ENOSYS }

type rootedFile struct {
	file       *os.File
	appendMode bool
}

// wasiFileOffset is an alias: wazero's Seek has an Errno result, intentionally
// differing from io.Seeker. The alias also distinguishes this ABI method for
// go vet's stdmethods check, without changing the interface's int64 parameter.
type wasiFileOffset = int64

func (f *rootedFile) Stat() (sys.Stat_t, wazerosys.Errno) {
	info, err := f.file.Stat()
	return rootedStat(info, err)
}
func (f *rootedFile) Dev() (uint64, wazerosys.Errno)    { st, err := f.Stat(); return st.Dev, err }
func (f *rootedFile) Ino() (sys.Inode, wazerosys.Errno) { st, err := f.Stat(); return st.Ino, err }
func (f *rootedFile) IsDir() (bool, wazerosys.Errno) {
	st, err := f.Stat()
	return st.Mode.IsDir(), err
}
func (f *rootedFile) IsAppend() bool { return f.appendMode }
func (f *rootedFile) SetAppend(enable bool) wazerosys.Errno {
	if isDir, errno := f.IsDir(); errno != 0 {
		return errno
	} else if isDir {
		return wazerosys.EISDIR
	}
	if errno := rootedSetAppend(f.file, enable); errno != 0 {
		return errno
	}
	f.appendMode = enable
	return 0
}
func (f *rootedFile) Read(buf []byte) (int, wazerosys.Errno) {
	n, err := f.file.Read(buf)
	return n, wazerosys.UnwrapOSError(err)
}
func (f *rootedFile) Pread(buf []byte, off int64) (int, wazerosys.Errno) {
	n, err := f.file.ReadAt(buf, off)
	return n, wazerosys.UnwrapOSError(err)
}
func (f *rootedFile) Seek(off wasiFileOffset, whence int) (int64, wazerosys.Errno) {
	if isDir, errno := f.IsDir(); errno != 0 {
		return 0, errno
	} else if isDir && (off != 0 || whence != io.SeekStart) {
		return 0, wazerosys.EINVAL
	}
	n, err := f.file.Seek(off, whence)
	return n, wazerosys.UnwrapOSError(err)
}
func (f *rootedFile) Readdir(n int) ([]wazerosys.Dirent, wazerosys.Errno) {
	if isDir, errno := f.IsDir(); errno != 0 {
		return nil, errno
	} else if !isDir {
		return nil, wazerosys.EBADF
	}
	// ReadDir obtains names/types from the open directory, without resolving
	// child names through os.File.Name (which may have been renamed).
	entries, err := f.file.ReadDir(n)
	dirents := make([]wazerosys.Dirent, len(entries))
	for i, entry := range entries {
		dirents[i] = wazerosys.Dirent{Name: entry.Name(), Type: entry.Type()}
	}
	return dirents, wazerosys.UnwrapOSError(err)
}
func (f *rootedFile) Write(buf []byte) (int, wazerosys.Errno) {
	n, err := f.file.Write(buf)
	return n, wazerosys.UnwrapOSError(err)
}
func (f *rootedFile) Pwrite(buf []byte, off int64) (int, wazerosys.Errno) {
	if f.appendMode {
		return 0, wazerosys.EINVAL
	}
	return rootedPwrite(f.file, buf, off)
}
func (f *rootedFile) Truncate(size int64) wazerosys.Errno {
	return wazerosys.UnwrapOSError(f.file.Truncate(size))
}
func (f *rootedFile) Sync() wazerosys.Errno                { return wazerosys.UnwrapOSError(f.file.Sync()) }
func (f *rootedFile) Datasync() wazerosys.Errno            { return f.Sync() }
func (f *rootedFile) Utimens(int64, int64) wazerosys.Errno { return wazerosys.ENOSYS }
func (f *rootedFile) Close() wazerosys.Errno               { return wazerosys.UnwrapOSError(f.file.Close()) }
