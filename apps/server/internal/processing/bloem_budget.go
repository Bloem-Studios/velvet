package processing

import (
	"os"
	"strconv"
	"strings"
)

// Bloem: VELVET_BLOEM_HIGH_PERMITS (9-64) raises the high mode's permit budget above upstream's 8, so that more
// scan workers (scanner.VELVET_BLOEM_SCAN_WORKERS) can hash at once on storage where parallel reads add up.
// Hashing may use the whole budget with upstream's reserve of 2; the other kinds keep upstream's rule that no
// background kind holds more than half, and their reserves. Values of 8 or less leave upstream's budget.
const bloemHighPermitsEnv = "VELVET_BLOEM_HIGH_PERMITS"

func init() { budgets["high"] = bloemHighBudget(budgets["high"], os.Getenv(bloemHighPermitsEnv)) }

func bloemHighBudget(upstream budget, override string) budget {
	n, err := strconv.Atoi(strings.TrimSpace(override))
	if err != nil || n <= upstream.total {
		return upstream
	}
	n = min(n, 64)
	raised := upstream
	raised.total = n
	raised.shares[Hashing].cap = n
	for _, work := range []Work{Fingerprinting, Generation, Backfill} {
		raised.shares[work].cap = n / 2
	}
	return raised
}
