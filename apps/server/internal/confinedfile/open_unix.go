//go:build unix

package confinedfile

import (
	"github.com/Velvet-Project/velvet-server/internal/sourceroot"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// OpenRoot follows administrator-configured directory symlinks. OpenRoot(path)
// itself opens before checking directory type on Unix, so resolve the locator
// and open it relative to / with O_DIRECTORY traversal instead. The terminal
// "/." makes even the source directory an intermediate O_DIRECTORY component.
// A replacement FIFO at any component therefore cannot wait for a writer.
func OpenRoot(path string) (*os.Root, error) {
	if err := sourceroot.Check(path); err != nil {
		return nil, &os.PathError{Op: "open confined root", Path: path, Err: err}
	}
	canonical, err := sourceroot.Resolve(path)
	if err != nil {
		return nil, err
	}
	anchor, err := os.OpenRoot("/")
	if err != nil {
		return nil, err
	}
	defer anchor.Close()
	name := strings.TrimPrefix(canonical, "/")
	if name == "" {
		name = "."
	}
	return anchor.OpenRoot(name + "/.")
}

func openNonblocking(root *os.Root, name string) (*os.File, error) {
	// Do not clean the path: a symlink before ".." changes its meaning. Reject
	// special basenames so the final openat cannot traverse out of its parent.
	directory, base := filepath.Split(name)
	if filepath.IsAbs(name) || base == "" || strings.ContainsRune(name, 0) {
		return nil, &os.PathError{Op: "openat", Path: name, Err: os.ErrInvalid}
	}
	if base == "." || base == ".." {
		return nil, &os.PathError{Op: "openat", Path: name, Err: ErrNotRegular}
	}
	if directory == "" {
		directory = "."
	}
	// Root resolves parent symlinks within its confinement. O_DIRECTORY and
	// O_NONBLOCK also prevent a replaced parent from waiting on a FIFO peer.
	parent, err := root.OpenFile(directory, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	// Root.OpenFile follows contained symlinks even with O_NOFOLLOW supplied.
	// Open just the basename directly, retaining the parent through the syscall.
	var fd int
	for {
		fd, err = unix.Openat(int(parent.Fd()), base, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err != unix.EINTR {
			break
		}
	}
	if err != nil {
		return nil, &os.PathError{Op: "openat", Path: name, Err: err}
	}
	return os.NewFile(uintptr(fd), name), nil
}
