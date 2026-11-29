//go:build linux || darwin

package extensions

import (
	"golang.org/x/sys/unix"
	"os"
	"path"
)

func openRecoveryNofollow(root *os.Root, name string) (*os.File, error) {
	directory, err := root.Open(path.Dir(name))
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	raw, err := directory.SyscallConn()
	if err != nil {
		return nil, err
	}
	var fd int
	var openErr error
	err = raw.Control(func(parent uintptr) {
		fd, openErr = unix.Openat(int(parent), path.Base(name), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	})
	if err != nil {
		return nil, err
	}
	if openErr != nil {
		return nil, openErr
	}
	return os.NewFile(uintptr(fd), name), nil
}
