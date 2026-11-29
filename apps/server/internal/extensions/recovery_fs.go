package extensions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

func invocationName(id string) string {
	return path.Join("installed", id, "runtime", "invocation.json")
}
func protectedRestoreName(id string) string {
	return path.Join("installed", id, "runtime", "protected-restore.json")
}

// The configured registry root is trusted and host-only. Every descendant
// parent must be a real directory. Root operations additionally confine all
// names; this is not a multi-process or hostile-directory-writer protocol.
func (registry *Registry) openRecoveryRoot() (*os.Root, error) { return os.OpenRoot(registry.root) }

func recoveryParents(root *os.Root, name string) error {
	parent := path.Dir(name)
	if parent == "." {
		return nil
	}
	current := ""
	for _, component := range strings.Split(parent, "/") {
		current = path.Join(current, component)
		info, err := root.Lstat(current)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return ErrRecoveryConflict
		}
	}
	return nil
}

func recoveryEntryExists(root *os.Root, name string) (bool, error) {
	if err := recoveryParents(root, name); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	_, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func openRecoveryRegular(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	if err := recoveryParents(root, name); err != nil {
		return nil, nil, err
	}
	before, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, ErrRecoveryConflict
	}
	file, err := openRecoveryNofollow(root, name)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err == nil && (!info.Mode().IsRegular() || !os.SameFile(before, info)) {
		err = ErrRecoveryConflict
	}
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

func (registry *Registry) readRecoveryFile(name string, limit int64) ([]byte, error) {
	root, err := registry.openRecoveryRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, _, err := openRecoveryRegular(root, name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	payload, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err == nil && int64(len(payload)) > limit {
		err = ErrInvalid
	}
	return payload, err
}

func syncRecoveryDirectory(root *os.Root, name string) error {
	if err := recoveryParents(root, path.Join(name, ".sync")); err != nil {
		return err
	}
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

func makeRecoveryDirectory(root *os.Root, name string) error {
	current := ""
	for _, component := range strings.Split(name, "/") {
		parent := current
		if parent == "" {
			parent = "."
		}
		current = path.Join(current, component)
		err := root.Mkdir(current, 0700)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		info, statErr := root.Lstat(current)
		if statErr != nil {
			return statErr
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return ErrRecoveryConflict
		}
		// Retry parent durability too, including directories a failed attempt made.
		if err := syncRecoveryDirectory(root, parent); err != nil {
			return err
		}
	}
	return syncRecoveryDirectory(root, name)
}

func hashRecoveryFile(ctx context.Context, file *os.File) (string, error) {
	hash := sha256.New()
	if _, err := copyExtensionContext(ctx, hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
