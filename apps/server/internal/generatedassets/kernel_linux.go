//go:build linux

package generatedassets

import (
	"context"
	"syscall"
)

// kernelIdentity is the running kernel's name and release, as `uname -sr`
// prints them ("Linux 6.12.48"), read with uname(2): the server image has no
// uname binary.
func kernelIdentity(context.Context) (string, bool) {
	var name syscall.Utsname
	if err := syscall.Uname(&name); err != nil {
		return "", false
	}
	return utsString(name.Sysname[:]) + " " + utsString(name.Release[:]), true
}

// utsString is a NUL-terminated utsname field as a string (its element type
// is int8 or uint8, depending on the architecture).
func utsString[T int8 | uint8](field []T) string {
	value := make([]byte, 0, len(field))
	for _, character := range field {
		if character == 0 {
			break
		}
		value = append(value, byte(character))
	}
	return string(value)
}
