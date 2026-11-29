//go:build windows

package inspector

import (
	"errors"
	"syscall"
)

// windowsMountErrnos are Windows' own codes for a network share that stopped
// answering: ERROR_BAD_NETPATH (53), ERROR_UNEXP_NET_ERR (59),
// ERROR_NETNAME_DELETED (64) and ERROR_SEM_TIMEOUT (121).
var windowsMountErrnos = []syscall.Errno{53, 59, 64, 121}

// platformMountError reports one of windowsMountErrnos.
func platformMountError(err error) bool {
	for _, errno := range windowsMountErrnos {
		if errors.Is(err, errno) {
			return true
		}
	}
	return false
}
