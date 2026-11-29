//go:build !linux && !darwin

package extensions

import (
	"errors"
	"os"
)

func openRecoveryNofollow(_ *os.Root, _ string) (*os.File, error) {
	return nil, errors.New("extension recovery nofollow is unsupported on this platform")
}
