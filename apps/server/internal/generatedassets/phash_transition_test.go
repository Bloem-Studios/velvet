package generatedassets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// nextPHashRecipe stands in for a future Stash recipe; it is never shipped and
// this generator has no implementation of it.
var nextPHashRecipe = storage.PHashRecipe{AlgorithmVersion: "stash-v9.99.0-transition-test-v2",
	GeneratorVersion: "stash-video-phash-transition-test-v2"}

var shippedPHashRecipe = storage.PHashRecipe{AlgorithmVersion: storage.FingerprintPHashVersion,
	GeneratorVersion: perceptualFingerprintVersion}

func writeFingerprintDocument(t *testing.T, recipe storage.PHashRecipe) (string, []byte) {
	t.Helper()
	payload, err := json.Marshal(perceptualFingerprintDocument{Version: recipe.GeneratorVersion,
		StashVideo: stashVideoFingerprintDocument{Algorithm: storage.FingerprintStashVideoPHash,
			AlgorithmVersion: recipe.AlgorithmVersion, Value: "fedcba9876543210", DurationMS: 60_000}})
	if err != nil {
		t.Fatalf("encode fingerprint document: %v", err)
	}
	path := filepath.Join(t.TempDir(), "fingerprint.json")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatalf("write fingerprint document: %v", err)
	}
	return path, payload
}

func TestFingerprintValidationAcceptsOnlySupportedRecipePairs(t *testing.T) {
	shipped, _ := writeFingerprintDocument(t, shippedPHashRecipe)
	next, _ := writeFingerprintDocument(t, nextPHashRecipe)
	crossed, _ := writeFingerprintDocument(t, storage.PHashRecipe{AlgorithmVersion: nextPHashRecipe.AlgorithmVersion,
		GeneratorVersion: perceptualFingerprintVersion})
	if err := validateFingerprint(shipped); err != nil {
		t.Fatalf("the shipped recipe was rejected: %v", err)
	}
	if validateFingerprint(next) == nil || validateFingerprint(crossed) == nil {
		t.Fatal("an unsupported recipe was accepted")
	}
	storage.OverridePHashRecipesForTest(t, nextPHashRecipe, shippedPHashRecipe)
	if validateFingerprint(shipped) != nil || validateFingerprint(next) != nil {
		t.Fatal("a supported recipe was rejected during a transition")
	}
	if validateFingerprint(crossed) == nil {
		t.Fatal("a value labelled with another recipe's version was accepted")
	}
}

func fingerprintRun(t *testing.T, generatorVersion string, payload []byte) (*generatedAssetRepositoryStub, error) {
	t.Helper()
	sourceRoot, generatedRoot, runtimeRoot := t.TempDir(), t.TempDir(), t.TempDir()
	contents := []byte("pHash transition source")
	if err := os.WriteFile(filepath.Join(sourceRoot, "source.mp4"), contents, 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	digest := sha256.Sum256(contents)
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "fingerprint-asset", BlobID: "blob-1",
			Type: string(storage.SeekAssetFingerprint), GeneratorVersion: generatorVersion,
			Parameters: []byte(`{"durationMs":60000,"intervalMs":10000}`)},
		Locations:  []storage.InspectionLocation{{SourceRoot: sourceRoot, RelativePath: "source.mp4"}},
		StorageKey: "fingerprint-asset.json", SourceSHA256: hex.EncodeToString(digest[:]),
	}}
	service := NewWithGenerator(repository, Config{PersistentRoot: generatedRoot, RuntimeRoot: runtimeRoot,
		Timeout: time.Second}, generatedAssetGeneratorStub{raw: true, payload: payload})
	_, err := service.Run(context.Background(), "fingerprint-asset", "job-1")
	return repository, err
}

func TestFingerprintWorkForARecipeThisServerCannotComputeFailsWithoutStoringAValue(t *testing.T) {
	storage.OverridePHashRecipesForTest(t, nextPHashRecipe, shippedPHashRecipe)
	// Even output that claims the requested recipe is never stored, because no
	// generator here computes it.
	_, payload := writeFingerprintDocument(t, nextPHashRecipe)
	repository, err := fingerprintRun(t, nextPHashRecipe.GeneratorVersion, payload)
	if err == nil || repository.completed || len(repository.fingerprints) != 0 || !repository.failed ||
		repository.failedAssetCode != "invalid_parameters" || len(repository.executors) != 0 {
		t.Fatalf("unimplemented recipe: err=%v completed=%t failed=%t code=%q executors=%v fingerprints=%v",
			err, repository.completed, repository.failed, repository.failedAssetCode, repository.executors,
			repository.fingerprints)
	}
}

func TestFingerprintOutputMustBeTheRecipeTheAssetRequested(t *testing.T) {
	storage.OverridePHashRecipesForTest(t, nextPHashRecipe, shippedPHashRecipe)
	_, payload := writeFingerprintDocument(t, nextPHashRecipe)
	repository, err := fingerprintRun(t, perceptualFingerprintVersion, payload)
	if err == nil || repository.completed || len(repository.fingerprints) != 0 {
		t.Fatalf("another recipe's output was stored for a %s asset: err=%v fingerprints=%v",
			perceptualFingerprintVersion, err, repository.fingerprints)
	}
}

func TestShippedFingerprintWorkIsUnchangedDuringATransition(t *testing.T) {
	storage.OverridePHashRecipesForTest(t, nextPHashRecipe, shippedPHashRecipe)
	_, payload := writeFingerprintDocument(t, shippedPHashRecipe)
	repository, err := fingerprintRun(t, perceptualFingerprintVersion, payload)
	if err != nil || !repository.completed || len(repository.fingerprints) != 1 ||
		repository.fingerprints[0] != (storage.MediaFingerprintInput{Algorithm: storage.FingerprintStashVideoPHash,
			AlgorithmVersion: storage.FingerprintPHashVersion, Value: "fedcba9876543210", DurationMS: 60_000}) {
		t.Fatalf("shipped recipe work = %v, %#v", err, repository.fingerprints)
	}
}
