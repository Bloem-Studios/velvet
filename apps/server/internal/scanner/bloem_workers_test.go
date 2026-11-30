package scanner

import "testing"

// Bloem: hashing reads CephFS, where each stream is slow but streams add up, so the scan worker count can be set
// above upstream's limit of 8 with VELVET_BLOEM_SCAN_WORKERS.
func TestBloemScanWorkers(t *testing.T) {
	for _, c := range []struct {
		name     string
		maxprocs int
		env      string
		want     int
	}{
		{"upstream default on 8 CPUs", 8, "", 8},
		{"upstream caps at 8", 32, "", 8},
		{"upstream floor of 2", 1, "", 2},
		{"override above 8", 8, "16", 16},
		{"override ignores CPU count", 4, "24", 24},
		{"override capped at 64", 8, "500", 64},
		{"override floor of 2", 8, "1", 2},
		{"invalid override keeps upstream", 8, "lots", 8},
		{"blank override keeps upstream", 8, " ", 8},
	} {
		if got := bloemScanWorkers(c.maxprocs, c.env); got != c.want {
			t.Errorf("%s: bloemScanWorkers(%d, %q) = %d, want %d", c.name, c.maxprocs, c.env, got, c.want)
		}
	}
}
