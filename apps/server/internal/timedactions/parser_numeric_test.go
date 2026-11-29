package timedactions

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseExactDecimalActions(t *testing.T) {
	tests := []struct {
		token string
		want  int64
		valid bool
	}{
		{"1e2", 100, true},
		{"100e-2", 1, true},
		{"1.0", 1, true},
		{"1.2300e2", 123, true},
		{"0.000001e6", 1, true},
		{"10e0000000000000000000000000000000000000000000", 10, true},
		{"9007199254740993.0", 9007199254740993, true},
		{"9.007199254740993e15", 9007199254740993, true},
		{"9223372036854775807.0", math.MaxInt64, true},
		{"9.223372036854775807e18", math.MaxInt64, true},
		{"92233720368547758070e-1", math.MaxInt64, true},
		{"9223372036854775808", 0, false},
		{"9.223372036854775808e18", 0, false},
		{"9223372036854775806.9999999999999999999", 0, false},
		{"1.0000000000000000001", 0, false},
		{"100.0000000000000000001", 0, false},
		{"0.99999999999999999999", 0, false},
		{"1e-40", 0, false},
		{"1e40", 0, false},
		{"-1.0", 0, false},
		{"-9223372036854775808.0", 0, false},
		{"-0.000e-9223372036854775808", 0, true},
		{"0e9223372036854775807", 0, true},
		{"0e1000001", 0, true},
		{"0e-1000001", 0, true},
		{"0e9223372036854775808", 0, false},
		{"0e-9223372036854775809", 0, false},
		{"1e9223372036854775807", 0, false},
		{"1.0e-9223372036854775808", 0, false},
		{"1e1000001", 0, false},
		{"1e-1000001", 0, false},
		{"1" + strings.Repeat("0", 65535) + "e-65535", 1, true},
		{"0." + strings.Repeat("0", 65535) + "1e65536", 1, true},
	}
	for index, test := range tests {
		t.Run(strconv.Itoa(index), func(t *testing.T) {
			for _, field := range []string{"at", "pos"} {
				maximum := int64(math.MaxInt64)
				if field == "pos" {
					maximum = 100
				}
				assertParsedNumber(t, field, test.token, test.want, test.valid && test.want <= maximum)
			}
		})
	}
}

// The former converter is an independent exact oracle on this bounded corpus.
// Large nonzero powers belong only in the killable allocation regression below.
func TestParseDecimalActionsMatchRationalConversion(t *testing.T) {
	for _, mantissa := range []string{"0", "-0", "1", "-1", "10", "101", "1.0", "0.01", "1.2300", "100.001", "9007199254740993", "9223372036854775807", "9223372036854775808"} {
		for exponent := -24; exponent <= 24; exponent++ {
			token := mantissa + fmt.Sprintf("e%+d", exponent)
			rational, ok := new(big.Rat).SetString(token)
			valid := ok && rational.IsInt() && rational.Num().IsInt64()
			var want int64
			if valid {
				want = rational.Num().Int64()
			}
			for _, field := range []string{"at", "pos"} {
				maximum := int64(math.MaxInt64)
				if field == "pos" {
					maximum = 100
				}
				assertParsedNumber(t, field, token, want, valid && want >= 0 && want <= maximum)
			}
		}
	}
}

func assertParsedNumber(t *testing.T, field, token string, want int64, valid bool) {
	t.Helper()
	at, position := "1", "50"
	if field == "at" {
		at = token
	} else {
		position = token
	}
	body := `{"actions":[{"at":` + at + `,"pos":` + position + `}]}`
	result, err := Parse(strings.NewReader(body), Limits{MaxBytes: 128 << 10, MaxActions: 1}, 0)
	if !valid {
		code := "timestamp_invalid"
		if field == "pos" {
			code = "position_invalid"
		}
		if err == nil || DiagnosticCode(err) != code {
			t.Fatalf("%s=%.80s: want %s, got result=%+v error=%v", field, token, code, result, err)
		}
		return
	}
	wantAction := Action{AtMS: 1, Position: 50}
	if field == "at" {
		wantAction.AtMS = want
	} else {
		wantAction.Position = int(want)
	}
	if err != nil || result.Status != StatusPlayable || len(result.Actions) != 1 || result.Actions[0] != wantAction {
		t.Fatalf("%s=%.80s: want %+v, got result=%+v error=%v", field, token, wantAction, result, err)
	}
}

func TestParseNumericAllocation(t *testing.T) {
	tests := []struct {
		name  string
		token string
		want  int64
		code  string
	}{
		{"large_positive", "1e1000000", 0, "timestamp_invalid"},
		{"large_negative", "1e-1000000", 0, "timestamp_invalid"},
		{"dependency_limit", "1e1000001", 0, "timestamp_invalid"},
		{"integer", "1", 1, ""},
		{"exponent", "1e2", 100, ""},
		{"cancellation", "100e-2", 1, ""},
		{"decimal", "1.0", 1, ""},
		{"zero", "0e1000000", 0, ""},
		{"maximum", "9223372036854775807", math.MaxInt64, ""},
		{"long_cancellation", "1" + strings.Repeat("0", 65535) + "e-65535", 1, ""},
	}
	const probeVariable = "VELVET_TIMEDACTIONS_ALLOCATION_PROBE"
	if probe := os.Getenv(probeVariable); probe != "" {
		for _, test := range tests {
			if test.name != probe {
				continue
			}
			body := `{"actions":[{"at":` + test.token + `,"pos":50}]}`
			reader := strings.NewReader(body)
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			result, err := Parse(reader, Limits{MaxBytes: 128 << 10, MaxActions: 1}, 0)
			runtime.ReadMemStats(&after)
			if test.code != "" {
				if err == nil || DiagnosticCode(err) != test.code {
					t.Fatalf("want %s, got %v", test.code, err)
				}
			} else if err != nil || len(result.Actions) != 1 || result.Actions[0] != (Action{AtMS: test.want, Position: 50}) {
				t.Fatalf("want exact timestamp %d, got %+v, %v", test.want, result.Actions, err)
			}
			// Allow cold JSON initialization plus linear payload/decoder storage.
			// This is a regression budget, not a production service memory policy.
			budget := uint64(64<<10 + 16*len(body))
			allocated := after.TotalAlloc - before.TotalAlloc
			t.Logf("%s: payload=%d allocated=%d budget=%d", test.name, len(body), allocated, budget)
			if allocated > budget {
				t.Fatalf("numeric conversion allocated %d bytes, budget %d", allocated, budget)
			}
			return
		}
		t.Fatalf("unknown allocation probe %q", probe)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, executable, "-test.run=^TestParseNumericAllocation$", "-test.v", "-test.timeout=4s")
			command.Env = append(os.Environ(), probeVariable+"="+test.name)
			output, err := command.CombinedOutput()
			t.Logf("%s", output)
			if err != nil {
				t.Fatalf("allocation subprocess: %v (watchdog: %v)", err, ctx.Err())
			}
		})
	}
}
