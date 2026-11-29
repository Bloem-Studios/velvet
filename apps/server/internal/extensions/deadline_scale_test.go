package extensions

import (
	"os"
	"strconv"
	"sync"
	"time"
)

// sharedMachineSlowdown stretches success-path deadlines on a slow or shared
// machine, as raceSlowdown does under -race. Each test that runs a worker
// compiles its WASM module cold under such a deadline; on a 4-vCPU CI runner
// that also runs other packages' tests, a 5 s user-data deadline expired
// before the module was ready. VELVET_TEST_DEADLINE_SCALE (1-10, default 1)
// sets it; failure-path deadlines, which tests set explicitly, are unchanged.
var sharedMachineSlowdown = sync.OnceValue(func() int {
	scale, err := strconv.Atoi(os.Getenv("VELVET_TEST_DEADLINE_SCALE"))
	if err != nil || scale < 1 {
		return 1
	}
	return min(scale, 10)
})

// successDeadline is a success-path deadline stretched for -race and for a
// slow or shared machine.
func successDeadline(deadline time.Duration) time.Duration {
	return deadline * raceSlowdown * time.Duration(sharedMachineSlowdown())
}
