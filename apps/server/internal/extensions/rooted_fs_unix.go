//go:build linux || darwin

package extensions

import (
	"os"
	"path"
	"strings"

	wazerosys "github.com/tetratelabs/wazero/experimental/sys"
	"golang.org/x/sys/unix"
)

const rootedPlatformSupported = true

func rootedParent(root *os.Root, name string, operation func(int, string) error) error {
	parent, base := path.Split(name)
	parent = strings.TrimSuffix(parent, "/")
	if parent == "" {
		parent = "."
	}
	directory, err := root.OpenFile(parent, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer directory.Close()
	raw, err := directory.SyscallConn()
	if err != nil {
		return err
	}
	var operationErr error
	if err := raw.Control(func(fd uintptr) { operationErr = operation(int(fd), base) }); err != nil {
		return err
	}
	return operationErr
}

func rootedOpenFile(root *os.Root, name string, flags int, perm os.FileMode, nofollow bool) (*os.File, error) {
	if !nofollow {
		return root.OpenFile(name, flags, perm)
	}
	// Root.OpenFile follows even when O_NOFOLLOW is supplied. Resolve the
	// parent through Root, then atomically refuse a symlink at the last name.
	var opened int
	err := rootedParent(root, name, func(parent int, base string) error {
		var err error
		opened, err = unix.Openat(parent, base, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC, uint32(perm))
		return err
	})
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(opened), name), nil
}

func rootedRemove(root *os.Root, name string, directory bool) error {
	flags := 0
	if directory {
		flags = unix.AT_REMOVEDIR
	}
	return rootedParent(root, name, func(parent int, base string) error { return unix.Unlinkat(parent, base, flags) })
}

func rootedOpenFlags(flag wazerosys.Oflag) (int, wazerosys.Errno) {
	const supported = wazerosys.O_RDWR | wazerosys.O_WRONLY | wazerosys.O_APPEND | wazerosys.O_CREAT | wazerosys.O_DIRECTORY | wazerosys.O_DSYNC | wazerosys.O_EXCL | wazerosys.O_NOFOLLOW | wazerosys.O_NONBLOCK | wazerosys.O_RSYNC | wazerosys.O_SYNC | wazerosys.O_TRUNC
	if flag & ^supported != 0 || flag&3 == 3 {
		return 0, wazerosys.EINVAL
	}
	if flag&wazerosys.O_DIRECTORY != 0 && flag&(wazerosys.O_RDWR|wazerosys.O_WRONLY|wazerosys.O_CREAT|wazerosys.O_TRUNC) != 0 {
		return 0, wazerosys.EISDIR
	}
	// Nonblocking prevents a replaced regular file from hanging open on a FIFO.
	flags := unix.O_NONBLOCK
	switch flag & 3 {
	case wazerosys.O_RDWR:
		flags |= os.O_RDWR
	case wazerosys.O_WRONLY:
		flags |= os.O_WRONLY
	}
	for _, pair := range []struct {
		wasi wazerosys.Oflag
		host int
	}{
		{wazerosys.O_APPEND, os.O_APPEND}, {wazerosys.O_CREAT, os.O_CREATE},
		{wazerosys.O_DIRECTORY, unix.O_DIRECTORY}, {wazerosys.O_DSYNC, os.O_SYNC},
		{wazerosys.O_EXCL, os.O_EXCL}, {wazerosys.O_NOFOLLOW, unix.O_NOFOLLOW},
		{wazerosys.O_RSYNC, os.O_SYNC}, {wazerosys.O_SYNC, os.O_SYNC}, {wazerosys.O_TRUNC, os.O_TRUNC},
	} {
		if flag&pair.wasi != 0 {
			flags |= pair.host
		}
	}
	return flags, 0
}

func rootedSetAppend(file *os.File, enable bool) wazerosys.Errno {
	raw, err := file.SyscallConn()
	if err != nil {
		return wazerosys.UnwrapOSError(err)
	}
	var controlErr error
	err = raw.Control(func(fd uintptr) {
		flags, e := unix.FcntlInt(fd, unix.F_GETFL, 0)
		if e != nil {
			controlErr = e
			return
		}
		if enable {
			flags |= unix.O_APPEND
		} else {
			flags &^= unix.O_APPEND
		}
		_, controlErr = unix.FcntlInt(fd, unix.F_SETFL, flags)
	})
	if err != nil {
		return wazerosys.UnwrapOSError(err)
	}
	return wazerosys.UnwrapOSError(controlErr)
}

func rootedPwrite(file *os.File, buf []byte, offset int64) (int, wazerosys.Errno) {
	if offset < 0 {
		return 0, wazerosys.EINVAL
	}
	// os.File remembers append mode from OpenFile even after F_SETFL changes
	// it. Use the retained descriptor so toggling append does not require a
	// pathname reopen and positioned writes follow the current WASI flags.
	raw, err := file.SyscallConn()
	if err != nil {
		return 0, wazerosys.UnwrapOSError(err)
	}
	var n int
	var writeErr error
	err = raw.Control(func(fd uintptr) { n, writeErr = unix.Pwrite(int(fd), buf, offset) })
	if err != nil {
		return 0, wazerosys.UnwrapOSError(err)
	}
	return max(n, 0), wazerosys.UnwrapOSError(writeErr)
}
