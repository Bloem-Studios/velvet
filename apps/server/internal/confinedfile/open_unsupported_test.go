//go:build !unix

package confinedfile

import (
	"errors"
	"testing"
)

func TestUnsupportedPlatformFailsClosed(t *testing.T) {
	if root, err := OpenRoot(t.TempDir()); root != nil || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("unsupported root open: root=%v err=%v", root, err)
	}
	if file, _, err := OpenRegular(nil, "image.jpg"); file != nil || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("unsupported file open: file=%v err=%v", file, err)
	}
}
