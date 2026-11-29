package stashparity

import (
	"sort"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Difference is one fingerprint whose Velvet and Stash values disagree. A
// missing value is the empty string.
type Difference struct {
	Algorithm string `json:"algorithm"`
	Velvet    string `json:"velvet"`
	Stash     string `json:"stash"`
}

// FileComparison is the verdict for one file Stash considered.
type FileComparison struct {
	RelativePath string       `json:"relativePath"`
	Matched      bool         `json:"matched"`
	Differences  []Difference `json:"differences,omitempty"`
	StashError   string       `json:"stashError,omitempty"`
	Velvet       *VelvetFile  `json:"velvet,omitempty"`
	Stash        *StashFile   `json:"stash,omitempty"`
}

// Comparison sets Velvet's stored fingerprints beside Stash's.
type Comparison struct {
	Matched         int              `json:"matched"`
	Mismatched      int              `json:"mismatched"`
	MismatchedPaths []string         `json:"mismatchedPaths"`
	Files           []FileComparison `json:"files"`
	// NotConsideredByStash lists files Velvet stored but Stash's scan did not
	// consider at all, such as images or extensions Stash does not treat as
	// video. They are not compared.
	NotConsideredByStash []string `json:"notConsideredByStash"`
}

// Compare compares every file Stash considered. A file matches only when
// Velvet stored exactly Stash's OSHash, MD5, and pHash (written %016x) at the
// current algorithm versions, or when both refused it.
func Compare(velvet VelvetRun, stash StashRun) Comparison {
	velvetFiles := make(map[string]*VelvetFile, len(velvet.Files))
	for index := range velvet.Files {
		velvetFiles[velvet.Files[index].RelativePath] = &velvet.Files[index]
	}
	considered := map[string]bool{}
	comparison := Comparison{MismatchedPaths: []string{}, NotConsideredByStash: []string{}}
	for index := range stash.Files {
		stashFile := &stash.Files[index]
		considered[stashFile.RelativePath] = true
		item := FileComparison{RelativePath: stashFile.RelativePath, Stash: stashFile, Velvet: velvetFiles[stashFile.RelativePath]}
		item.Differences = differences(item.Velvet, stashFile)
		item.Matched = len(item.Differences) == 0
		comparison.add(item)
	}
	for _, rejection := range stash.Rejected {
		if considered[rejection.RelativePath] {
			continue
		}
		considered[rejection.RelativePath] = true
		item := FileComparison{RelativePath: rejection.RelativePath, StashError: rejection.Error,
			Velvet: velvetFiles[rejection.RelativePath]}
		// Stash stored nothing, so Velvet must not have stored a value either.
		item.Differences = differences(item.Velvet, &StashFile{})
		item.Matched = len(item.Differences) == 0
		comparison.add(item)
	}
	for _, file := range velvet.Files {
		if !considered[file.RelativePath] {
			comparison.NotConsideredByStash = append(comparison.NotConsideredByStash, file.RelativePath)
		}
	}
	sort.Slice(comparison.Files, func(i, j int) bool {
		return comparison.Files[i].RelativePath < comparison.Files[j].RelativePath
	})
	sort.Strings(comparison.MismatchedPaths)
	return comparison
}

func (comparison *Comparison) add(item FileComparison) {
	comparison.Files = append(comparison.Files, item)
	if item.Matched {
		comparison.Matched++
		return
	}
	comparison.Mismatched++
	comparison.MismatchedPaths = append(comparison.MismatchedPaths, item.RelativePath)
}

func differences(velvet *VelvetFile, stash *StashFile) []Difference {
	stored := func(algorithm storage.FingerprintAlgorithm) string {
		if velvet == nil {
			return ""
		}
		value, _ := velvet.Fingerprint(algorithm)
		return value.Value
	}
	var result []Difference
	for _, pair := range []struct {
		algorithm storage.FingerprintAlgorithm
		stash     string
	}{
		{storage.FingerprintOSHash, stash.OSHash},
		{storage.FingerprintMD5, stash.MD5},
		{storage.FingerprintStashVideoPHash, stash.PHashHex16},
	} {
		if value := stored(pair.algorithm); value != pair.stash {
			result = append(result, Difference{Algorithm: string(pair.algorithm), Velvet: value, Stash: pair.stash})
		}
	}
	return result
}
