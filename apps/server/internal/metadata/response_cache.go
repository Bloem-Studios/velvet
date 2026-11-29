package metadata

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

const maxCachedProviderBytes = 256 << 10

// ResponseCache stores successful provider search and lookup bodies.
// Keys are digests. Values expire with the configured TTL.
type ResponseCache interface {
	Get(context.Context, string) ([]byte, bool, error)
	Put(context.Context, string, []byte, time.Duration) error
}

func providerReadCacheKey(providerID string, outbound adapterRequest) (string, bool) {
	if len(outbound.body) == 0 || len(outbound.body) > maxCachedProviderBytes {
		return "", false
	}
	var request struct {
		OperationName string `json:"operationName"`
	}
	if json.Unmarshal(outbound.body, &request) != nil {
		return "", false
	}
	name := strings.TrimSpace(request.OperationName)
	if !strings.HasPrefix(name, "Search") && !strings.HasPrefix(name, "Find") {
		return "", false
	}
	digest := sha256.New()
	_, _ = digest.Write([]byte(providerID))
	_, _ = digest.Write([]byte{0})
	_, _ = digest.Write([]byte(name))
	_, _ = digest.Write([]byte{0})
	_, _ = digest.Write(outbound.body)
	return "velvet:metadata:v1:" + hex.EncodeToString(digest.Sum(nil)), true
}

type memoryCacheItem struct {
	value   []byte
	expires time.Time
}

type memoryResponseCache struct {
	mu    sync.Mutex
	items map[string]memoryCacheItem
	now   func() time.Time
}

func newMemoryResponseCache() *memoryResponseCache {
	return &memoryResponseCache{items: map[string]memoryCacheItem{}, now: time.Now}
}

func (cache *memoryResponseCache) Get(_ context.Context, key string) ([]byte, bool, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	item, ok := cache.items[key]
	if !ok || !cache.now().Before(item.expires) {
		delete(cache.items, key)
		return nil, false, nil
	}
	return append([]byte(nil), item.value...), true, nil
}

func (cache *memoryResponseCache) Put(_ context.Context, key string, value []byte, ttl time.Duration) error {
	if ttl <= 0 {
		return nil
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.items[key] = memoryCacheItem{value: append([]byte(nil), value...), expires: cache.now().Add(ttl)}
	return nil
}
