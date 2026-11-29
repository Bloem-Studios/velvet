package devicecredential

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
)

// The code alphabet leaves out look-alike characters (i, l, o, 0, 1), as the
// gateway credentials did, so a code can be read off a screen and typed on a
// remote. Twelve characters carry about 59 bits.
const (
	codeAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	CodeLength   = 12
)

// Domain-separation labels for every keyed value derived from the server key.
const (
	digestLabel   = "velvet-device-credential\x00digest\x00v1\x00"
	sealLabel     = "velvet-device-credential\x00seal\x00v1\x00"
	usernameLabel = "velvet-device-credential\x00username\x00v1\x00"
	throttleLabel = "velvet-device-credential\x00throttle\x00v1\x00"

	// Paired players.
	tokenDigestLabel        = "velvet-device-credential\x00token-digest\x00v1\x00"
	tokenSealLabel          = "velvet-device-credential\x00token-seal\x00v1\x00"
	pairingCodeLabel        = "velvet-device-credential\x00pairing-code\x00v1\x00"
	quickConnectCodeLabel   = "velvet-device-credential\x00quick-connect-code\x00v1\x00"
	quickConnectSecretLabel = "velvet-device-credential\x00quick-connect-secret\x00v1\x00"
	pairingSealLabel        = "velvet-device-credential\x00pairing-seal\x00v1\x00"
)

var errSeal = errors.New("device credential owner seal is invalid")

// newCode returns a uniformly random code of CodeLength characters.
func newCode() (string, error) {
	var builder strings.Builder
	limit := big.NewInt(int64(len(codeAlphabet)))
	for range CodeLength {
		index, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		builder.WriteByte(codeAlphabet[index.Int64()])
	}
	return builder.String(), nil
}

// FormatCode groups a code in fours for display (abcd-efgh-jkmn).
func FormatCode(code string) string {
	var groups []string
	for start := 0; start < len(code); start += 4 {
		groups = append(groups, code[start:min(start+4, len(code))])
	}
	return strings.Join(groups, "-")
}

// NormalizeCode folds case and drops the spaces and dashes people type
// between groups. It reports false for anything that is not a code.
func NormalizeCode(value string) (string, bool) {
	var builder strings.Builder
	for _, character := range strings.ToLower(value) {
		switch {
		case character == ' ' || character == '-' || character == '\t':
			continue
		case strings.ContainsRune(codeAlphabet, character):
			builder.WriteRune(character)
		default:
			return "", false
		}
		if builder.Len() > CodeLength {
			return "", false
		}
	}
	code := builder.String()
	return code, len(code) == CodeLength
}

// NormalizeUsername trims and folds case; usernames are Core-chosen
// lower-case handles, and players differ in what they preserve.
func NormalizeUsername(value string) (string, bool) {
	username := strings.ToLower(strings.TrimSpace(value))
	if username == "" || len(username) > 64 {
		return "", false
	}
	for _, character := range username {
		if character < 0x21 || character == 0x7f || character == ':' {
			return "", false
		}
	}
	return username, true
}

func keyed(key []byte, label string, parts ...string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(label))
	for index, part := range parts {
		if index > 0 {
			mac.Write([]byte{0})
		}
		mac.Write([]byte(part))
	}
	return mac.Sum(nil)
}

// codeDigest is the stored lookup key: HMAC-SHA256 under the server key of
// the normalized username and code.
func codeDigest(key []byte, username, code string) string {
	return hex.EncodeToString(keyed(key, digestLabel, username, code))
}

// username is the handle Core gives every credential of an account. It is
// stable for the account (all its devices share it) and reveals nothing about
// the owner's identity.
func username(key []byte, accountID string) string {
	sum := keyed(key, usernameLabel, accountID)
	var builder strings.Builder
	builder.WriteString("velvet-")
	for _, value := range sum[:6] {
		builder.WriteByte(codeAlphabet[int(value)%len(codeAlphabet)])
	}
	return builder.String()
}

// sealOwner encrypts the owner's issuer and subject with AES-256-GCM under a
// key derived from the server key, the username and the code, bound to the
// credential id. Only a request presenting the code can open it.
func sealOwner(key []byte, id, username, code, issuer, subject string) (string, error) {
	return sealUnder(keyed(key, sealLabel, username, code), id, issuer, subject)
}

func openOwner(key []byte, id, username, code, sealed string) (issuer, subject string, err error) {
	return openUnder(keyed(key, sealLabel, username, code), id, sealed)
}

// sealUnder encrypts issuer and subject with AES-256-GCM under sealKey,
// bound to id.
func sealUnder(sealKey []byte, id, issuer, subject string) (string, error) {
	aead, err := gcm(sealKey)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, []byte(issuer+"\x00"+subject), []byte(id))
	return base64.RawStdEncoding.EncodeToString(sealed), nil
}

func openUnder(sealKey []byte, id, sealed string) (issuer, subject string, err error) {
	raw, err := base64.RawStdEncoding.DecodeString(sealed)
	if err != nil {
		return "", "", errSeal
	}
	aead, err := gcm(sealKey)
	if err != nil {
		return "", "", err
	}
	if len(raw) < aead.NonceSize()+aead.Overhead() {
		return "", "", errSeal
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], []byte(id))
	if err != nil {
		return "", "", errSeal
	}
	issuer, subject, found := strings.Cut(string(plain), "\x00")
	if !found || subject == "" {
		return "", "", errSeal
	}
	return issuer, subject, nil
}

func gcm(sealKey []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(sealKey)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
