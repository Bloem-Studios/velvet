package personalizationpin

import (
	"crypto/subtle"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestNewKeepsOnlyAKeyedDigest(t *testing.T) {
	pin, err := New(" 2468\n")
	if err != nil {
		t.Fatal(err)
	}
	if !pin.Configured() {
		t.Fatal("a configured PIN reports none")
	}
	if rendered := fmt.Sprintf("%v %+v %#v", pin, pin, pin); strings.Contains(rendered, "2468") {
		t.Fatalf("the PIN value is reachable from its holder: %s", rendered)
	}
	other, err := New("2468")
	if err != nil {
		t.Fatal(err)
	}
	if pin.digest == other.digest {
		t.Fatal("two loads of the same PIN share a digest; the key is not per process")
	}
	for candidate, want := range map[string]bool{"2468": true, " 2468 ": true, "2469": false, "246": false,
		"24680": false, "": false} {
		if got := pin.Matches(candidate); got != want {
			t.Errorf("Matches(%q) = %t, want %t", candidate, got, want)
		}
	}
}

func TestNewRejectsPINsClientsCannotEnter(t *testing.T) {
	for name, value := range map[string]string{
		"empty":         "",
		"blank":         " \n\t",
		"too long":      strings.Repeat("7", MaxLength+1),
		"control":       "12\x0034",
		"invalid UTF-8": "12\xff34",
	} {
		if _, err := New(value); err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), value) && value != "" {
			t.Errorf("%s: the error repeats the value: %v", name, err)
		}
	}
	if _, err := New(strings.Repeat("é", MaxLength)); err != nil {
		t.Fatalf("a %d-character PIN was rejected: %v", MaxLength, err)
	}
}

func TestNoPINMatchesNothing(t *testing.T) {
	var none PIN
	if none.Configured() {
		t.Fatal("the zero PIN reports configured")
	}
	for _, candidate := range []string{"", "0", "0000"} {
		if none.Matches(candidate) {
			t.Fatalf("an unconfigured PIN matched %q", candidate)
		}
	}
}

// The MAC input has one length for every candidate: a length prefix and the
// PIN zero-padded to the longest PIN in bytes.
func TestTheMACInputHasOneFixedLength(t *testing.T) {
	if got, want := reflect.TypeOf(PIN.sum).In(1), reflect.TypeOf(&[macInputSize]byte{}); got != want {
		t.Fatalf("the MAC takes %v, want %v", got, want)
	}
	if macInputSize != 2+4*MaxLength {
		t.Fatalf("the MAC input is %d bytes, want %d", macInputSize, 2+4*MaxLength)
	}
	seen := map[[macInputSize]byte]string{}
	for _, candidate := range []string{"", "1", "1\x00", "1\x00\x00", "12", strings.Repeat("9", MaxLength),
		strings.Repeat("é", MaxLength), strings.Repeat("🦊", MaxLength)} {
		input := fixedInput(candidate)
		if len(input) != macInputSize || int(input[0])<<8|int(input[1]) != len(candidate) {
			t.Fatalf("%q: input of %d bytes with prefix %d", candidate, len(input), int(input[0])<<8|int(input[1]))
		}
		if other, collides := seen[input]; collides {
			t.Fatalf("%q and %q share a MAC input", candidate, other)
		}
		seen[input] = candidate
	}
	tooLong := fixedInput(strings.Repeat("9", 4*MaxLength+1))
	if tooLong[0] != 0xFF || tooLong[1] != 0xFF || tooLong[2] != 0 {
		t.Fatalf("an oversized candidate is not marked: % x", tooLong[:4])
	}
	pin, err := New(strings.Repeat("9", MaxLength))
	if err != nil {
		t.Fatal(err)
	}
	if pin.Matches(strings.Repeat("9", 4*MaxLength+1)) || !pin.Matches(strings.Repeat("9", MaxLength)) {
		t.Fatal("oversized candidates must never match, and the longest PIN must")
	}
}

// Every verification compares two fixed-length digests through the
// constant-time comparison, whatever the candidate's length.
func TestMatchesComparesFixedLengthDigestsInConstantTime(t *testing.T) {
	if reflect.ValueOf(compareDigests).Pointer() != reflect.ValueOf(subtle.ConstantTimeCompare).Pointer() {
		t.Fatal("verification does not use subtle.ConstantTimeCompare")
	}
	pin, err := New("1357")
	if err != nil {
		t.Fatal(err)
	}
	var lengths [][2]int
	compareDigests = func(left, right []byte) int {
		lengths = append(lengths, [2]int{len(left), len(right)})
		return subtle.ConstantTimeCompare(left, right)
	}
	t.Cleanup(func() { compareDigests = subtle.ConstantTimeCompare })
	candidates := []string{"1", "1357", "13579", strings.Repeat("9", MaxLength)}
	for _, candidate := range candidates {
		pin.Matches(candidate)
	}
	if len(lengths) != len(candidates) {
		t.Fatalf("compared %d times for %d verifications", len(lengths), len(candidates))
	}
	for _, pair := range lengths {
		if pair != [2]int{32, 32} {
			t.Fatalf("compared digests of lengths %v, want 32 and 32", pair)
		}
	}
}
