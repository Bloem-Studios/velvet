package problemreports

import (
	"crypto/rand"
	"errors"
	"strings"
)

// Reference codes look like VLV-7K2M-9QXD: eight Crockford Base32 characters
// (40 random bits). A code is a handle the user quotes to their administrator,
// not a secret; it never authorizes anything by itself.
const (
	referencePrefix = "VLV-"
	crockford       = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

// ErrInvalidReference reports text that is not a reference code.
var ErrInvalidReference = errors.New("invalid problem report reference code")

// NewReferenceCode returns a fresh random reference code.
func NewReferenceCode() (string, error) {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	var code [8]byte
	for index, value := range random {
		code[index] = crockford[int(value)&31]
	}
	return referencePrefix + string(code[:4]) + "-" + string(code[4:]), nil
}

// ParseReferenceCode accepts a code as people type it: any case, with or
// without the prefix and dashes, and with the look-alikes Crockford folds
// (O for 0, I and L for 1). It returns the canonical form.
func ParseReferenceCode(raw string) (string, error) {
	value := strings.ToUpper(strings.TrimSpace(raw))
	value = strings.TrimPrefix(value, "VLV")
	var builder strings.Builder
	for _, character := range value {
		switch character {
		case '-', ' ':
			continue
		case 'O':
			character = '0'
		case 'I', 'L':
			character = '1'
		}
		if !strings.ContainsRune(crockford, character) {
			return "", ErrInvalidReference
		}
		builder.WriteRune(character)
	}
	code := builder.String()
	if len(code) != 8 {
		return "", ErrInvalidReference
	}
	return referencePrefix + code[:4] + "-" + code[4:], nil
}
