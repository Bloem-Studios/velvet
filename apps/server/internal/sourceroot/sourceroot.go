// Package sourceroot is the one place a library source's locator becomes a
// path on disk. Every reader of a source
// goes through it, so a rule about locators holds everywhere at once; a guard
// test keeps it that way.
//
// A filesystem locator that is not an absolute local path (one saved relative
// by an earlier version and never converted, or a URL such as smb://...) is
// unresolved: it is never resolved against the working directory, and nothing
// on disk is touched for it. A locator is never cleaned before its links are
// resolved: ".." after a symlink means that link target's parent, as the
// kernel resolves it. Managed object stores are not paths; their readers take
// their own path (assetstore) before reaching this package.
package sourceroot

import (
	"errors"
	"path/filepath"
	"strings"
)

// ErrSourceUnresolved refuses a locator that is not an absolute local path.
var ErrSourceUnresolved = errors.New("source locator is not an absolute local path")

// Resolved reports a locator that is an absolute local path.
func Resolved(locator string) bool {
	return filepath.IsAbs(locator)
}

// Check refuses an unresolved locator, touching nothing.
func Check(locator string) error {
	if !Resolved(locator) {
		return ErrSourceUnresolved
	}
	return nil
}

// Absolute returns an absolute locator as written, for a reader that walks it
// itself one component at a time (the inspector's mount walk, which must not
// resolve it in one call that a stalled mount could hang); it refuses an
// unresolved locator, touching nothing.
func Absolute(locator string) (string, error) {
	if err := Check(locator); err != nil {
		return "", err
	}
	return locator, nil
}

// Resolve returns the directory an absolute locator leads to, every symlink
// resolved component by component as the kernel resolves it, the locator
// never cleaned first.
func Resolve(locator string) (string, error) {
	if err := Check(locator); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(locator)
}

// Path puts relative (slash-separated) under root with exactly one separator
// and nothing cleaned, for the kernel to resolve as written.
func Path(root, relative string) (string, error) {
	if err := Check(root); err != nil {
		return "", err
	}
	separator := string(filepath.Separator)
	return strings.TrimRight(root, separator) + separator +
		strings.TrimLeft(filepath.FromSlash(relative), separator), nil
}
