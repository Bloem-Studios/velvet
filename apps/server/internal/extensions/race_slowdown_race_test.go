//go:build race

package extensions

// raceSlowdown stretches success-path deadlines under -race, where the
// re-executed extension worker compiles WASM roughly ten times slower.
const raceSlowdown = 10
