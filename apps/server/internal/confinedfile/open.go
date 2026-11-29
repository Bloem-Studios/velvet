// Package confinedfile opens regular media files without waiting for a FIFO
// peer. Files remain confined to the opened root for their entire use.
package confinedfile

import (
	"errors"
	"github.com/Velvet-Project/velvet-server/internal/sourceroot"
	"os"
)

var ErrNotRegular = errors.New("media is not a regular file")

// OpenRegular returns the file and metadata from that same descriptor. Callers
// must close the file; no content is read before regularity is established.
func OpenRegular(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	file, err := openNonblocking(root, name)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = ErrNotRegular
	}
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

// ErrRootNotAbsolute refuses a root that is not an absolute local path: such
// a source locator is unresolved, and resolving it against the server's
// working directory would read an unrelated directory.
var ErrRootNotAbsolute = sourceroot.ErrSourceUnresolved
