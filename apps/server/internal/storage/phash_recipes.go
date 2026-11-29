package storage

import (
	"fmt"
	"strings"
	"sync/atomic"
)

// PHashRecipe is one Stash-compatible video pHash recipe: the algorithm
// version stored with each value it computes, and the generator version of the
// fingerprint asset that computes it. Both strings name the recipe for good: an
// upsert of the same (blob, algorithm, algorithm version) overwrites the stored
// value, so a changed recipe always gets new strings and old rows are never
// rewritten.
type PHashRecipe struct {
	AlgorithmVersion string
	GeneratorVersion string
}

// productionPHashRecipes are the recipes this build supports, preferred first.
// Adopting a new Stash recipe prepends it here: blobs then take it over one by
// one through fingerprint recovery while matching falls back to the newest
// recipe each blob already has.
var productionPHashRecipes = []PHashRecipe{
	{AlgorithmVersion: FingerprintPHashVersion, GeneratorVersion: fingerprintGeneratorVersion},
	{AlgorithmVersion: FingerprintPHashVersionStashV0311, GeneratorVersion: stashV0311FingerprintGeneratorVersion},
}

var activePHashRecipes atomic.Pointer[[]PHashRecipe]

func init() {
	recipes := mustValidPHashRecipes(productionPHashRecipes)
	activePHashRecipes.Store(&recipes)
}

func mustValidPHashRecipes(recipes []PHashRecipe) []PHashRecipe {
	if len(recipes) == 0 {
		panic("storage: at least one pHash recipe is required")
	}
	algorithms, generators := map[string]struct{}{}, map[string]struct{}{}
	for _, recipe := range recipes {
		algorithm, generator := strings.TrimSpace(recipe.AlgorithmVersion), strings.TrimSpace(recipe.GeneratorVersion)
		if algorithm == "" || generator == "" || algorithm != recipe.AlgorithmVersion ||
			generator != recipe.GeneratorVersion || len(algorithm) > 64 {
			panic(fmt.Sprintf("storage: pHash recipe %+v is invalid", recipe))
		}
		if _, reused := algorithms[algorithm]; reused {
			panic("storage: pHash algorithm version " + algorithm + " names two recipes")
		}
		if _, reused := generators[generator]; reused {
			panic("storage: pHash generator version " + generator + " names two recipes")
		}
		algorithms[algorithm], generators[generator] = struct{}{}, struct{}{}
	}
	return append([]PHashRecipe(nil), recipes...)
}

// OverridePHashRecipesForTest makes recipes, preferred first, the supported
// pHash recipes until the test ends. Production code never calls it; it lets
// tests rehearse a recipe transition without shipping a second recipe. Tests
// that call it must not run in parallel.
func OverridePHashRecipesForTest(t interface {
	Helper()
	Cleanup(func())
}, recipes ...PHashRecipe) {
	t.Helper()
	replacement := mustValidPHashRecipes(recipes)
	previous := activePHashRecipes.Swap(&replacement)
	t.Cleanup(func() { activePHashRecipes.Store(previous) })
}

// SupportedPHashRecipes returns every supported pHash recipe, preferred first.
func SupportedPHashRecipes() []PHashRecipe {
	return append([]PHashRecipe(nil), *activePHashRecipes.Load()...)
}

// PreferredPHashRecipe is the recipe fingerprint recovery backfills and new
// fingerprint work computes.
func PreferredPHashRecipe() PHashRecipe {
	return (*activePHashRecipes.Load())[0]
}

// PHashVersionPreference ranks a stored pHash algorithm version: 0 is the
// preferred recipe and larger ranks are older supported recipes. Unsupported
// versions, superseded or unknown, report false and are never sent or used.
func PHashVersionPreference(algorithmVersion string) (int, bool) {
	for rank, recipe := range *activePHashRecipes.Load() {
		if recipe.AlgorithmVersion == algorithmVersion {
			return rank, true
		}
	}
	return 0, false
}

// PHashRecipeForGenerator finds the supported recipe a fingerprint asset's
// generator version computes.
func PHashRecipeForGenerator(generatorVersion string) (PHashRecipe, bool) {
	for _, recipe := range *activePHashRecipes.Load() {
		if recipe.GeneratorVersion == generatorVersion {
			return recipe, true
		}
	}
	return PHashRecipe{}, false
}

// usablePHashRowFilter holds when the media_fingerprints row aliased alias is
// a pHash that matching, dedupe and provider requests may use. The preferred
// recipe's value always is. An older supported recipe's value stands in for
// it unless a preferred-recipe fingerprint asset of the blob failed with a
// content-invalid outcome (contentInvalidFingerprintCodes: media_damaged or a
// reproduced media_undecodable), so a file the new recipe proved damaged loses
// its pHash. Every operational, infrastructure, cancellation or exhausted
// transient failure leaves the older value in use. Old rows are never
// rewritten; Retry failed reopens the fallback until the retried work fails
// or succeeds again.
func usablePHashRowFilter(alias string) (string, []any) {
	recipes := *activePHashRecipes.Load()
	args := []any{FingerprintStashVideoPHash, recipes[0].AlgorithmVersion}
	filter := `(` + alias + `.algorithm=? AND (` + alias + `.algorithm_version=?`
	if len(recipes) > 1 {
		for _, recipe := range recipes[1:] {
			args = append(args, recipe.AlgorithmVersion)
		}
		filter += ` OR (` + alias + `.algorithm_version IN (` +
			strings.TrimSuffix(strings.Repeat("?,", len(recipes)-1), ",") + `)
			AND NOT EXISTS (SELECT 1 FROM generated_assets concluded WHERE concluded.blob_id=` + alias + `.blob_id
				AND concluded.asset_type=? AND concluded.generator_version=? AND concluded.status='failed'
				AND concluded.error_code IN (?,?)))`
		args = append(append(args, SeekAssetFingerprint, recipes[0].GeneratorVersion), contentInvalidFingerprintCodes...)
	}
	return filter + `))`, args
}

// retiredPHashRowFilter holds when the media_fingerprints row aliased alias
// is an older supported recipe's pHash that no longer stands in for its blob,
// because the blob's preferred work concluded (see usablePHashRowFilter).
func retiredPHashRowFilter(alias string) (string, []any) {
	recipes := *activePHashRecipes.Load()
	if len(recipes) == 1 {
		return `(1=0)`, nil
	}
	args := []any{FingerprintStashVideoPHash}
	for _, recipe := range recipes[1:] {
		args = append(args, recipe.AlgorithmVersion)
	}
	args = append(append(args, SeekAssetFingerprint, recipes[0].GeneratorVersion), contentInvalidFingerprintCodes...)
	return `(` + alias + `.algorithm=? AND ` + alias + `.algorithm_version IN (` +
		strings.TrimSuffix(strings.Repeat("?,", len(recipes)-1), ",") + `)
		AND EXISTS (SELECT 1 FROM generated_assets concluded WHERE concluded.blob_id=` + alias + `.blob_id
			AND concluded.asset_type=? AND concluded.generator_version=? AND concluded.status='failed'
			AND concluded.error_code IN (?,?)))`, args
}

// usablePHashFilter holds when the blob in blobColumn has a usable pHash (see
// usablePHashRowFilter), which matching can use while the preferred recipe is
// still being backfilled.
func usablePHashFilter(blobColumn string) (string, []any) {
	usable, args := usablePHashRowFilter("usable_phash")
	return `EXISTS (SELECT 1 FROM media_fingerprints usable_phash WHERE usable_phash.blob_id=` + blobColumn + `
			AND ` + usable + `)`, args
}

func preferredPHashGenerator() string { return PreferredPHashRecipe().GeneratorVersion }
