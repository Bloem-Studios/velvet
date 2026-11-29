//go:build !linux && !darwin

package inspector

import "errors"

// listMountPoints is not available here: each source locator stands for its
// own mount.
func listMountPoints() ([]string, error) {
	return nil, errors.New("mount table is not available on this platform")
}
