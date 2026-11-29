//go:build !linux && !darwin

package extensions

import (
	"os"

	wazerosys "github.com/tetratelabs/wazero/experimental/sys"
)

const rootedPlatformSupported = false

func rootedOpenFile(*os.Root, string, int, os.FileMode, bool) (*os.File, error) {
	return nil, wazerosys.ENOSYS
}
func rootedRemove(*os.Root, string, bool) error { return wazerosys.ENOSYS }

func rootedPwrite(*os.File, []byte, int64) (int, wazerosys.Errno) { return 0, wazerosys.ENOSYS }

func rootedOpenFlags(wazerosys.Oflag) (int, wazerosys.Errno) { return 0, wazerosys.ENOSYS }
func rootedSetAppend(*os.File, bool) wazerosys.Errno         { return wazerosys.ENOSYS }
