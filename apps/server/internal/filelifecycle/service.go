package filelifecycle

import (
	"context"
	"errors"
	"fmt"
	"github.com/Velvet-Project/velvet-server/internal/sourceroot"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	ConfirmMove     = "MOVE_FILE"
	ConfirmTrash    = "TRASH_MEDIA"
	ConfirmRecover  = "RECOVER_MEDIA"
	ConfirmDelete   = "DELETE_PHYSICAL_MEDIA"
	ConfirmMetadata = "REMOVE_METADATA_ONLY"
)

var (
	ErrInvalidConfirmation = errors.New("invalid physical action confirmation")
	ErrReadOnly            = errors.New("library source is read-only")
	ErrPathEscape          = errors.New("path escapes the approved source")
	ErrCollision           = errors.New("target path already exists")
	ErrSourceChanged       = errors.New("source changed since inventory")
	ErrCrossDevice         = errors.New("cross-device move is not supported")
	ErrPermission          = errors.New("physical operation permission denied")
)

type Store interface {
	GetFileLifecycleTarget(context.Context, string, string) (storage.FileLifecycleTarget, error)
	BeginFileLifecycleOperation(context.Context, storage.FileLifecycleTarget, string, string, string) (storage.FileLifecycleOperation, error)
	CompleteFileLifecycleMove(context.Context, string, string, bool) error
	CompleteFileLifecycleDelete(context.Context, string) error
	PrepareFileLifecycleDelete(context.Context, string) error
	FinishFileLifecycleOperation(context.Context, string, string, string) error
	FailFileLifecycleOperation(context.Context, string, string, bool) error
	LatestCompletedTrash(context.Context, string, string) (storage.FileLifecycleOperation, error)
	RemoveFileCatalogMetadata(context.Context, string, string) error
}
type Config struct{ WritableRoots []string }
type Service struct {
	store  Store
	roots  []string
	rename func(string, string) error
}

func New(store Store, config Config) (*Service, error) {
	roots := make([]string, 0, len(config.WritableRoots))
	for _, root := range config.WritableRoots {
		clean := filepath.Clean(strings.TrimSpace(root))
		if clean == "." || !filepath.IsAbs(clean) {
			return nil, ErrPathEscape
		}
		roots = append(roots, clean)
	}
	return &Service{store: store, roots: roots, rename: os.Rename}, nil
}
func (service *Service) SetRenameForTest(rename func(string, string) error) { service.rename = rename }

func (service *Service) Move(ctx context.Context, libraryID, locationID, toRelative, confirmation, actor string) (storage.FileLifecycleOperation, error) {
	if confirmation != ConfirmMove {
		return storage.FileLifecycleOperation{}, ErrInvalidConfirmation
	}
	target, _, sourcePath, targetPath, err := service.resolve(ctx, libraryID, locationID, toRelative, true)
	if err != nil {
		return storage.FileLifecycleOperation{}, err
	}
	if err := verifySource(sourcePath, target.Location); err != nil {
		return storage.FileLifecycleOperation{}, err
	}
	if _, err := os.Lstat(targetPath); err == nil {
		return storage.FileLifecycleOperation{}, ErrCollision
	} else if !errors.Is(err, fs.ErrNotExist) {
		return storage.FileLifecycleOperation{}, classify(err)
	}
	operation, err := service.store.BeginFileLifecycleOperation(ctx, target, "move", toRelative, actor)
	if err != nil {
		return operation, err
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o750); err != nil {
		_ = service.store.FailFileLifecycleOperation(ctx, operation.ID, errorCode(err), true)
		return operation, classify(err)
	}
	if err := service.rename(sourcePath, targetPath); err != nil {
		_ = service.store.FailFileLifecycleOperation(ctx, operation.ID, errorCode(err), true)
		return operation, classify(err)
	}
	if err := service.store.CompleteFileLifecycleMove(ctx, operation.ID, toRelative, true); err != nil {
		rollback := service.rename(targetPath, sourcePath)
		_ = service.store.FailFileLifecycleOperation(context.WithoutCancel(ctx), operation.ID, "database_update_failed", rollback == nil)
		return operation, fmt.Errorf("complete move: %w", err)
	}
	operation.Status = "completed"
	operation.ToRelativePath = toRelative
	return operation, nil
}

func (service *Service) Trash(ctx context.Context, libraryID, locationID, confirmation, actor string) (storage.FileLifecycleOperation, error) {
	if confirmation != ConfirmTrash {
		return storage.FileLifecycleOperation{}, ErrInvalidConfirmation
	}
	target, root, sourcePath, _, err := service.resolve(ctx, libraryID, locationID, targetPlaceholder, false)
	if err != nil {
		return storage.FileLifecycleOperation{}, err
	}
	if err := verifySource(sourcePath, target.Location); err != nil {
		return storage.FileLifecycleOperation{}, err
	}
	operation, err := service.store.BeginFileLifecycleOperation(ctx, target, "trash", "", actor)
	if err != nil {
		return operation, err
	}
	trashRelative := filepath.ToSlash(filepath.Join(".velvet-trash", operation.ID, target.Location.RelativePath))
	trashPath, err := sourceroot.Path(root, trashRelative)
	if err != nil || !contained(root, trashPath) {
		return operation, ErrPathEscape
	}
	if err := rejectSymlinkComponents(root, filepath.Dir(trashPath)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return operation, err
	}
	if err := os.MkdirAll(filepath.Dir(trashPath), 0o750); err != nil {
		_ = service.store.FailFileLifecycleOperation(ctx, operation.ID, errorCode(err), true)
		return operation, classify(err)
	}
	if err := service.rename(sourcePath, trashPath); err != nil {
		_ = service.store.FailFileLifecycleOperation(ctx, operation.ID, errorCode(err), true)
		return operation, classify(err)
	}
	if err := service.store.CompleteFileLifecycleMove(ctx, operation.ID, trashRelative, false); err != nil {
		rollback := service.rename(trashPath, sourcePath)
		_ = service.store.FailFileLifecycleOperation(context.WithoutCancel(ctx), operation.ID, "database_update_failed", rollback == nil)
		return operation, err
	}
	operation.Status = "completed"
	operation.ToRelativePath = trashRelative
	return operation, nil
}

func (service *Service) Recover(ctx context.Context, libraryID, locationID, confirmation, actor string) (storage.FileLifecycleOperation, error) {
	if confirmation != ConfirmRecover {
		return storage.FileLifecycleOperation{}, ErrInvalidConfirmation
	}
	trash, err := service.store.LatestCompletedTrash(ctx, libraryID, locationID)
	if err != nil {
		return storage.FileLifecycleOperation{}, err
	}
	target, root, trashPath, _, err := service.resolve(ctx, libraryID, locationID, targetPlaceholder, false)
	if err != nil {
		return storage.FileLifecycleOperation{}, err
	}
	if !safeRelativeAsWritten(trash.FromRelativePath) {
		return storage.FileLifecycleOperation{}, ErrPathEscape
	}
	destination, err := sourceroot.Path(root, trash.FromRelativePath)
	if err != nil || !contained(root, destination) {
		return storage.FileLifecycleOperation{}, ErrPathEscape
	}
	if err := rejectSymlinkComponents(root, filepath.Dir(destination)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return storage.FileLifecycleOperation{}, err
	}
	if _, err := os.Lstat(destination); err == nil {
		return storage.FileLifecycleOperation{}, ErrCollision
	} else if !errors.Is(err, fs.ErrNotExist) {
		return storage.FileLifecycleOperation{}, classify(err)
	}
	operation, err := service.store.BeginFileLifecycleOperation(ctx, target, "recover", trash.FromRelativePath, actor)
	if err != nil {
		return operation, err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o750); err != nil {
		_ = service.store.FailFileLifecycleOperation(ctx, operation.ID, errorCode(err), false)
		return operation, classify(err)
	}
	if err := service.rename(trashPath, destination); err != nil {
		_ = service.store.FailFileLifecycleOperation(ctx, operation.ID, errorCode(err), false)
		return operation, classify(err)
	}
	if err := service.store.CompleteFileLifecycleMove(ctx, operation.ID, trash.FromRelativePath, true); err != nil {
		_ = service.rename(destination, trashPath)
		_ = service.store.FailFileLifecycleOperation(context.WithoutCancel(ctx), operation.ID, "database_update_failed", false)
		return operation, err
	}
	operation.Status = "completed"
	return operation, nil
}

func (service *Service) DeletePhysical(ctx context.Context, libraryID, locationID, confirmation, actor string) (storage.FileLifecycleOperation, error) {
	if confirmation != ConfirmDelete {
		return storage.FileLifecycleOperation{}, ErrInvalidConfirmation
	}
	target, sourceRoot, path, _, err := service.resolve(ctx, libraryID, locationID, targetPlaceholder, false)
	if err != nil {
		return storage.FileLifecycleOperation{}, err
	}
	if err := verifySource(path, target.Location); err != nil {
		return storage.FileLifecycleOperation{}, err
	}
	// Retain the checked parent directory. A concurrent rename or symlink swap
	// must not redirect the later unlink to a different filesystem subtree.
	root, err := os.OpenRoot(sourceRoot)
	if err != nil {
		return storage.FileLifecycleOperation{}, classify(err)
	}
	defer root.Close()
	parentName := filepath.Dir(filepath.FromSlash(target.Location.RelativePath))
	parent, err := root.OpenRoot(parentName)
	if err != nil {
		return storage.FileLifecycleOperation{}, classify(err)
	}
	defer parent.Close()
	parentBefore, err := parent.Stat(".")
	if err != nil {
		return storage.FileLifecycleOperation{}, classify(err)
	}
	base := filepath.Base(path)
	fileBefore, err := parent.Lstat(base)
	if err != nil {
		return storage.FileLifecycleOperation{}, classify(err)
	}
	if !fileBefore.Mode().IsRegular() || fileBefore.Size() != target.Location.Size ||
		!sameTimestamp(fileBefore.ModTime(), target.Location.ModifiedAt) {
		return storage.FileLifecycleOperation{}, ErrSourceChanged
	}
	operation, err := service.store.BeginFileLifecycleOperation(ctx, target, "delete_physical", "", actor)
	if err != nil {
		return operation, err
	}
	if err := service.store.PrepareFileLifecycleDelete(ctx, operation.ID); err != nil {
		return operation, err
	}
	currentParent, err := root.OpenRoot(parentName)
	if err == nil {
		var parentNow, fileNow os.FileInfo
		parentNow, err = currentParent.Stat(".")
		if err == nil {
			fileNow, err = parent.Lstat(base)
		}
		if err == nil && (!os.SameFile(parentBefore, parentNow) || !os.SameFile(fileBefore, fileNow)) {
			err = ErrSourceChanged
		}
		_ = currentParent.Close()
	}
	if err == nil {
		err = parent.Remove(base)
	}
	if err != nil {
		_ = service.store.FinishFileLifecycleOperation(context.WithoutCancel(ctx), operation.ID, "failed", errorCode(err))
		return operation, classify(err)
	}
	if err := service.store.FinishFileLifecycleOperation(ctx, operation.ID, "completed", ""); err != nil {
		return operation, err
	}
	operation.Status = "completed"
	return operation, nil
}

func (service *Service) RemoveMetadata(ctx context.Context, libraryID, locationID, confirmation, actor string) (storage.FileLifecycleOperation, error) {
	if confirmation != ConfirmMetadata {
		return storage.FileLifecycleOperation{}, ErrInvalidConfirmation
	}
	target, _, _, _, err := service.resolve(ctx, libraryID, locationID, targetPlaceholder, false)
	if err != nil {
		return storage.FileLifecycleOperation{}, err
	}
	operation, err := service.store.BeginFileLifecycleOperation(ctx, target, "remove_metadata", "", actor)
	if err != nil {
		return operation, err
	}
	if err := service.store.RemoveFileCatalogMetadata(ctx, libraryID, locationID); err != nil {
		_ = service.store.FailFileLifecycleOperation(ctx, operation.ID, "metadata_update_failed", target.Location.Available)
		return operation, err
	}
	if err := service.store.CompleteFileLifecycleMove(ctx, operation.ID, target.Location.RelativePath, target.Location.Available); err != nil {
		return operation, err
	}
	operation.Status = "completed"
	return operation, nil
}

const targetPlaceholder = "."

// resolve finds a location's file through the source resolver:
// the source's locator becomes its canonical root,
// its links followed as the kernel follows them, and every path is built
// under that root as written. A relative path containing "." or ".." is
// refused, never cleaned, since ".." after a symlink means that link's
// parent; symlink components below the root are refused too. It returns the
// target, the canonical root, the file's path and the move target's path.
func (service *Service) resolve(ctx context.Context, libraryID, locationID, toRelative string,
	validateTarget bool) (storage.FileLifecycleTarget, string, string, string, error) {
	target, err := service.store.GetFileLifecycleTarget(ctx, libraryID, locationID)
	if err != nil {
		return target, "", "", "", err
	}
	if target.Source.Kind != storage.LibrarySourceKindFilesystem || !target.Source.Enabled || !target.Source.Writable {
		return target, "", "", "", ErrReadOnly
	}
	root, err := sourceroot.Resolve(target.Source.Locator)
	if err != nil {
		if errors.Is(err, sourceroot.ErrSourceUnresolved) {
			return target, "", "", "", err
		}
		return target, "", "", "", classify(err)
	}
	if !service.allowed(root) {
		return target, "", "", "", ErrReadOnly
	}
	if !safeRelativeAsWritten(target.Location.RelativePath) {
		return target, "", "", "", ErrPathEscape
	}
	sourcePath, err := sourceroot.Path(root, target.Location.RelativePath)
	if err != nil || !contained(root, sourcePath) {
		return target, "", "", "", ErrPathEscape
	}
	if err := rejectSymlinkComponents(root, sourcePath); err != nil {
		return target, "", "", "", err
	}
	targetPath := ""
	if validateTarget {
		toRelative = filepath.ToSlash(strings.TrimSpace(toRelative))
		if !safeRelativeAsWritten(toRelative) {
			return target, "", "", "", ErrPathEscape
		}
		if targetPath, err = sourceroot.Path(root, toRelative); err != nil || !contained(root, targetPath) {
			return target, "", "", "", ErrPathEscape
		}
		if err := rejectSymlinkComponents(root, filepath.Dir(targetPath)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return target, "", "", "", err
		}
	}
	return target, root, sourcePath, targetPath, nil
}

// safeRelativeAsWritten reports a slash-separated relative path with no empty,
// "." or ".." component, so building it under a root needs no cleaning.
func safeRelativeAsWritten(value string) bool {
	if value == "" || strings.HasPrefix(value, "/") || filepath.IsAbs(filepath.FromSlash(value)) {
		return false
	}
	for _, component := range strings.Split(value, "/") {
		if component == "" || component == "." || component == ".." {
			return false
		}
	}
	return true
}

// allowed reports a canonical source root inside a writable root, each
// writable root compared with its own links resolved.
func (service *Service) allowed(canonical string) bool {
	for _, root := range service.roots {
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		if canonical == resolved || contained(resolved, canonical) {
			return true
		}
	}
	return false
}
func verifySource(path string, location storage.FileLocation) error {
	info, err := os.Lstat(path)
	if err != nil {
		return classify(err)
	}
	if !info.Mode().IsRegular() || info.Size() != location.Size || !sameTimestamp(info.ModTime(), location.ModifiedAt) {
		return ErrSourceChanged
	}
	return nil
}
func sameTimestamp(left, right time.Time) bool {
	return left.UTC().Truncate(time.Second).Equal(right.UTC().Truncate(time.Second))
}
func safeRelative(value string) bool {
	return value != "" && value != "." && !filepath.IsAbs(value) && value != ".." && !strings.HasPrefix(value, ".."+string(filepath.Separator))
}
func contained(root, path string) bool {
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && relative != "." && safeRelative(relative)
}
func rejectSymlinkComponents(root, path string) error {
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return ErrPathEscape
	}
	current := filepath.Clean(root)
	if info, err := os.Lstat(current); err != nil {
		return err
	} else if info.Mode()&os.ModeSymlink != 0 {
		return ErrPathEscape
	}
	for _, component := range strings.Split(relative, string(filepath.Separator)) {
		if component == "." || component == "" {
			continue
		}
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return ErrPathEscape
		}
	}
	return nil
}
func classify(err error) error {
	if errors.Is(err, syscall.EXDEV) {
		return fmt.Errorf("%w: %v", ErrCrossDevice, err)
	}
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("%w: %v", ErrPermission, err)
	}
	return err
}
func errorCode(err error) string {
	switch {
	case errors.Is(err, ErrSourceChanged):
		return "source_changed"
	case errors.Is(err, syscall.EXDEV):
		return "cross_device"
	case errors.Is(err, fs.ErrPermission):
		return "permission_denied"
	default:
		return "filesystem_failed"
	}
}
