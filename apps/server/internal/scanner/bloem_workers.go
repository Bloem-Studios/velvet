package scanner

import (
	"os"
	"strconv"
	"strings"
)

// Bloem: upstream hashes with min(GOMAXPROCS, 8) workers (at least 2). Hashing is bound by the reads, not the
// CPU, on network storage such as CephFS, where one stream is slow but parallel streams add up; there
// VELVET_BLOEM_SCAN_WORKERS sets the worker count directly (2-64). The processing budget's hashing permits
// (processing.VELVET_BLOEM_HIGH_PERMITS) must be raised with it, or the extra workers wait for permits.
const bloemScanWorkersEnv = "VELVET_BLOEM_SCAN_WORKERS"

func bloemScanWorkers(maxprocs int, override string) int {
	if n, err := strconv.Atoi(strings.TrimSpace(override)); err == nil {
		return min(max(n, 2), 64)
	}
	return min(max(maxprocs, 2), 8)
}

func scanWorkerCount(maxprocs int) int {
	return bloemScanWorkers(maxprocs, os.Getenv(bloemScanWorkersEnv))
}
