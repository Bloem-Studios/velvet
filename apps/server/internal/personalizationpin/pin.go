// Package personalizationpin holds the deployment-wide personalization PIN.
//
// Clients ask for the PIN before they switch personalization back on, so a
// casual viewer on a shared screen cannot reveal viewing history with one tap.
// It is a client deterrent, not an access boundary: every signed-in principal
// that can read the catalog can still read its own history and preferences
// through the API without it, and the server never checks it anywhere else.
//
// Only a keyed digest of the PIN stays in memory after load. The key is random
// per process, so the digest is useless outside it and nothing about the PIN
// is ever persisted.
package personalizationpin

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxLength is the longest PIN, in characters, that clients may send and
// operators may configure.
const MaxLength = 64

// ErrInvalid reports a configured PIN that clients could never enter. Its
// text never includes the value.
var ErrInvalid = errors.New("the personalization PIN must be 1 to 64 printable characters")

// compareDigests is the constant-time comparison every verification uses.
// It is a variable only so a test can prove each verification goes through it.
var compareDigests = subtle.ConstantTimeCompare

// PIN is the configured personalization PIN, or none. The zero value is "no
// PIN configured". It holds a random per-process key and the keyed digest of
// the PIN, never the PIN itself.
type PIN struct {
	key        [32]byte
	digest     [32]byte
	configured bool
}

// New derives a PIN from its configured value. Surrounding whitespace is not
// part of a PIN (a trailing newline in a secret file, for example).
func New(value string) (PIN, error) {
	value = strings.TrimSpace(value)
	if !valid(value) {
		return PIN{}, ErrInvalid
	}
	var pin PIN
	if _, err := rand.Read(pin.key[:]); err != nil {
		return PIN{}, errors.New("generate the personalization PIN key")
	}
	input := fixedInput(value)
	pin.digest = pin.sum(&input)
	clear(input[:])
	pin.configured = true
	return pin, nil
}

// maxPINBytes is the longest PIN in UTF-8 bytes: MaxLength characters of at
// most four bytes each.
const maxPINBytes = 4 * MaxLength

// macInputSize is the one length every MAC input has: a two-byte length
// prefix and the PIN zero-padded to maxPINBytes. The prefix keeps PINs that
// differ only in trailing zero bytes apart.
const macInputSize = 2 + maxPINBytes

// oversized marks a candidate longer than any PIN; no configured PIN carries
// it, so such a candidate never matches.
const oversized = 0xFFFF

// fixedInput pads value to the fixed MAC input, so the MAC does the same work
// for every candidate whatever its length.
func fixedInput(value string) [macInputSize]byte {
	var input [macInputSize]byte
	length := len(value)
	if length > maxPINBytes {
		length = oversized
	} else {
		copy(input[2:], value)
	}
	binary.BigEndian.PutUint16(input[:2], uint16(length))
	return input
}

// Configured reports whether a PIN is configured. Clients skip the prompt
// when none is.
func (pin PIN) Configured() bool { return pin.configured }

// Matches reports whether candidate is the configured PIN, comparing
// fixed-length digests in constant time so the answer time does not depend on
// how much of the candidate matches. Surrounding whitespace is ignored, as at
// configuration. Without a configured PIN nothing matches.
func (pin PIN) Matches(candidate string) bool {
	input := fixedInput(strings.TrimSpace(candidate))
	digest := pin.sum(&input)
	clear(input[:])
	return compareDigests(digest[:], pin.digest[:]) == 1 && pin.configured
}

// sum MACs one fixed-length input; its type admits no other length.
func (pin PIN) sum(input *[macInputSize]byte) [32]byte {
	mac := hmac.New(sha256.New, pin.key[:])
	_, _ = mac.Write(input[:])
	var digest [32]byte
	copy(digest[:], mac.Sum(nil))
	return digest
}

func valid(value string) bool {
	if value == "" || !utf8.ValidString(value) || utf8.RuneCountInString(value) > MaxLength {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return false
		}
	}
	return true
}
