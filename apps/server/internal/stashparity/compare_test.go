package stashparity_test

import (
	"reflect"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/stashparity"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func stored(oshash, md5, phash string) []stashparity.StoredFingerprint {
	values := []stashparity.StoredFingerprint{
		{Algorithm: string(storage.FingerprintOSHash), Version: storage.FingerprintOSHashVersion, Value: oshash},
		{Algorithm: string(storage.FingerprintMD5), Version: storage.FingerprintMD5Version, Value: md5},
	}
	if phash != "" {
		values = append(values, stashparity.StoredFingerprint{Algorithm: string(storage.FingerprintStashVideoPHash),
			Version: storage.FingerprintPHashVersion, Value: phash, DurationMS: 1000})
	}
	return values
}

func TestCompareCountsMismatchesAndNamesTheirPaths(t *testing.T) {
	velvet := stashparity.VelvetRun{Files: []stashparity.VelvetFile{
		{RelativePath: "same.mp4", Fingerprints: stored("0000000000000001", "aa", "00000000000000ff")},
		{RelativePath: "phash.mp4", Fingerprints: stored("0000000000000002", "bb", "00000000000000fe")},
		{RelativePath: "missing-phash.mp4", Fingerprints: stored("0000000000000003", "cc", "")},
		{RelativePath: "stash-refused.mp4", Fingerprints: stored("0000000000000004", "dd", "")},
		{RelativePath: "cover.jpg", Fingerprints: stored("0000000000000005", "ee", "")},
		// A stale recipe version is not the current stored value.
		{RelativePath: "old-version.mp4", Fingerprints: []stashparity.StoredFingerprint{
			{Algorithm: "oshash", Version: storage.FingerprintOSHashVersion, Value: "0000000000000006"},
			{Algorithm: "md5", Version: storage.FingerprintMD5Version, Value: "ff"},
			{Algorithm: "phash", Version: "stash-v0.31.1", Value: "00000000000000fd", DurationMS: 1000}}},
	}}
	stash := stashparity.StashRun{
		Files: []stashparity.StashFile{
			{RelativePath: "same.mp4", OSHash: "0000000000000001", MD5: "aa", PHash: "ff", PHashHex16: "00000000000000ff"},
			{RelativePath: "phash.mp4", OSHash: "0000000000000002", MD5: "bb", PHash: "ff", PHashHex16: "00000000000000ff"},
			{RelativePath: "missing-phash.mp4", OSHash: "0000000000000003", MD5: "cc", PHash: "1", PHashHex16: "0000000000000001"},
			{RelativePath: "old-version.mp4", OSHash: "0000000000000006", MD5: "ff", PHash: "fd", PHashHex16: "00000000000000fd"},
			{RelativePath: "velvet-skipped.mp4", OSHash: "0000000000000007", MD5: "11"},
		},
		Rejected: []stashparity.StashRejection{
			{RelativePath: "stash-refused.mp4", Error: "calculating oshash: cannot calculate oshash"},
			{RelativePath: "both-refused.mp4", Error: "calculating oshash: cannot calculate oshash"},
		},
	}
	comparison := stashparity.Compare(velvet, stash)
	if comparison.Matched != 2 || comparison.Mismatched != 5 {
		t.Fatalf("matched %d, mismatched %d: %+v", comparison.Matched, comparison.Mismatched, comparison)
	}
	want := []string{"missing-phash.mp4", "old-version.mp4", "phash.mp4", "stash-refused.mp4", "velvet-skipped.mp4"}
	if !reflect.DeepEqual(comparison.MismatchedPaths, want) {
		t.Fatalf("mismatched paths = %v, want %v", comparison.MismatchedPaths, want)
	}
	if !reflect.DeepEqual(comparison.NotConsideredByStash, []string{"cover.jpg"}) {
		t.Fatalf("not considered = %v", comparison.NotConsideredByStash)
	}
	for _, file := range comparison.Files {
		if file.RelativePath == "phash.mp4" && !reflect.DeepEqual(file.Differences, []stashparity.Difference{
			{Algorithm: "phash", Velvet: "00000000000000fe", Stash: "00000000000000ff"}}) {
			t.Fatalf("pHash difference = %+v", file.Differences)
		}
	}
}
