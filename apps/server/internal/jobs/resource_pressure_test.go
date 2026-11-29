package jobs

import (
	"context"
	"strings"
	"testing"
)

func TestAdmissionReportsOnlyMeasuredResourcePressure(t *testing.T) {
	var readings []string
	check := ResourceAdmission(100, 100, func(value []string) { readings = value })
	check(context.Background())
	if len(readings) != 5 {
		t.Fatalf("expected timestamp and four resource measurements, got: %v", readings)
	}
	for index, label := range []string{"Sampled at", "memory stall time", "io stall time", "cpu stall time", "Container working-set estimate"} {
		if !strings.HasPrefix(readings[index], label) {
			t.Fatalf("expected %q reading, got %q", label, readings[index])
		}
	}
}

func TestPressureMetricsDistinguishUnknownAndZero(t *testing.T) {
	for _, input := range []string{"", "some avg10=invalid", "some avg10=NaN", "full avg10=42"} {
		if _, ok := pressureAverage(input); ok {
			t.Fatalf("invalid metric accepted: %q", input)
		}
	}
	if value, ok := pressureAverage("some avg10=0.00 avg60=12 total=99"); !ok || value != 0 {
		t.Fatal("zero pressure is known")
	}
	if value, ok := pressureAverage("some avg10=25.50 avg60=12"); !ok || value != 25.5 {
		t.Fatal("PSI stall percentage")
	}
	if _, ok := inactiveFileBytes(""); ok {
		t.Fatal("unknown cache is not zero")
	}
	if value, ok := inactiveFileBytes("anon 10\ninactive_file 4096\n"); !ok || value != 4096 {
		t.Fatal("reclaimable cache")
	}
}
