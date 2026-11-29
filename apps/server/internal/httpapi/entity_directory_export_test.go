package httpapi

// EntityDirectoryCacheKeys lists the entity-directory cache keys, so external tests can check
// that no key holds user data.
func (handler *Handler) EntityDirectoryCacheKeys() []string {
	return handler.entityDirectory.keys()
}

// EntityDirectoryCacheStats is the cache's counted bytes and entries and the bytes its entries
// hold.
func (handler *Handler) EntityDirectoryCacheStats() (counted, entries, held int) {
	return handler.entityDirectory.stats()
}

// ClearEntityDirectoryCache drops every cached entry, as eviction or a restart does.
func (handler *Handler) ClearEntityDirectoryCache() {
	handler.entityDirectory.clear()
}

// EntityDirectoryCacheLimits are the cache's byte and entry bounds.
func EntityDirectoryCacheLimits() (bytes, entries int) {
	return directoryCacheBytes, directoryCacheEntries
}

// ExpireEntityDirectorySnapshots ages every cached snapshot past its life, leaving first-page
// bodies in place, as LRU eviction or the TTL can.
func (handler *Handler) ExpireEntityDirectorySnapshots() {
	cache := &handler.entityDirectory
	cache.mu.Lock()
	defer cache.mu.Unlock()
	for _, element := range cache.entries {
		entry := element.Value.(*directoryCacheEntry)
		if entry.snapshot != nil {
			entry.expires = entry.expires.Add(-directorySnapshotTTL)
		}
	}
}
