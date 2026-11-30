package processing

import "testing"

// Bloem: VELVET_BLOEM_HIGH_PERMITS raises the high mode's budget so more scan workers can hash at once.
func TestBloemHighBudget(t *testing.T) {
	upstream := budgets["high"]
	if got := bloemHighBudget(upstream, ""); got != upstream {
		t.Fatalf("no override changed the high budget: %+v", got)
	}
	if got := bloemHighBudget(upstream, "nope"); got != upstream {
		t.Fatalf("invalid override changed the high budget: %+v", got)
	}
	if got := bloemHighBudget(upstream, "6"); got != upstream {
		t.Fatalf("an override below upstream's 8 lowered the high budget: %+v", got)
	}
	got := bloemHighBudget(upstream, "16")
	if got.total != 16 || got.shares[Hashing].cap != 16 || got.shares[Hashing].reserve != 2 {
		t.Fatalf("hashing budget = %+v, want total 16, hashing cap 16 reserve 2", got)
	}
	for _, work := range []Work{Fingerprinting, Generation, Backfill} {
		if got.shares[work].cap != 8 {
			t.Fatalf("%v cap = %d, want half the budget (8)", work, got.shares[work].cap)
		}
	}
	if got.shares[Fingerprinting].reserve != upstream.shares[Fingerprinting].reserve {
		t.Fatalf("fingerprint reserve changed: %+v", got.shares[Fingerprinting])
	}
	if capped := bloemHighBudget(upstream, "1000"); capped.total != 64 {
		t.Fatalf("override not capped at 64: total %d", capped.total)
	}
}
