//go:build !unix

package confinedfile

import (
	"errors"
	"github.com/Velvet-Project/velvet-server/internal/sourceroot"
	"os"
)

// Non-Unix platforms need a validated confined, nonblocking open primitive.
// Never fall back to an ordinary open followed by a racy type check.
func OpenRoot(path string) (*os.Root, error) {
	if err := sourceroot.Check(path); err != nil {
		return nil, &os.PathError{Op: "open confined root", Path: path, Err: err}
	}
	return nil, &os.PathError{Op: "open confined root", Path: path, Err: errors.ErrUnsupported}
}

func openNonblocking(_ *os.Root, name string) (*os.File, error) {
	return nil, &os.PathError{Op: "open confined file", Path: name, Err: errors.ErrUnsupported}
}
