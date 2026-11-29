package httpapi

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Snapshot builds in flight count against the cache's byte bound: each reserves the most a kept
// snapshot can hold while it runs, so concurrent builds of different queries cannot together hold
// more than the bound (they sat outside it).
func TestSnapshotBuildsInFlightCountAgainstTheBound(t *testing.T) {
	var cache catalogEntityDirectoryCache
	release := make(chan struct{})
	var running, most atomic.Int64
	var wait sync.WaitGroup
	builds := 6
	for index := range builds {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, _, _ = cache.snapshot("snapshot\x00"+strconv.Itoa(index), time.Now(), func() (*directorySnapshot, error) {
				now := running.Add(1)
				for {
					seen := most.Load()
					if now <= seen || most.CompareAndSwap(seen, now) {
						break
					}
				}
				<-release
				running.Add(-1)
				return &directorySnapshot{ids: []string{"a"}}, nil
			})
		}()
	}
	time.Sleep(200 * time.Millisecond)
	counted, _, _ := cache.stats()
	if limit := int64(directoryCacheBytes / directoryEntryBytes); most.Load() > limit || counted > directoryCacheBytes {
		t.Fatalf("%d builds ran at once holding %d counted bytes; the bound allows %d builds and %d bytes",
			most.Load(), counted, limit, directoryCacheBytes)
	}
	close(release)
	wait.Wait()
	if counted, entries, _ := cache.stats(); entries != builds || counted > directoryCacheBytes {
		t.Fatalf("after the builds: %d entries, %d bytes", entries, counted)
	}
}
