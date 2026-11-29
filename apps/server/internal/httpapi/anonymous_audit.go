package httpapi

import (
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	anonymousAuditBurst      = 5
	anonymousAuditRefill     = time.Minute
	maxAnonymousAuditClients = 10_000
	// The global budget bounds writes when a flood spreads across many
	// addresses: at most this many anonymous denials per minute, sustained.
	anonymousAuditGlobalBurst = 120
)

type anonymousAuditSampler struct {
	mu                sync.Mutex
	clients           map[string]anonymousAuditClient
	globalTokens      float64
	globalLastRefill  time.Time
	globalInitialized bool
}

type anonymousAuditClient struct {
	tokens     float64
	lastRefill time.Time
	lastSeen   time.Time
	suppressed int
}

func newAnonymousAuditSampler() *anonymousAuditSampler {
	return &anonymousAuditSampler{clients: make(map[string]anonymousAuditClient)}
}

func (sampler *anonymousAuditSampler) allow(remoteAddress string, now time.Time) (bool, int) {
	if sampler == nil {
		return true, 0
	}
	client := anonymousAuditClientID(remoteAddress)
	sampler.mu.Lock()
	defer sampler.mu.Unlock()

	entry, exists := sampler.clients[client]
	if !exists {
		if len(sampler.clients) >= maxAnonymousAuditClients {
			sampler.evictOldest()
		}
		entry = anonymousAuditClient{tokens: anonymousAuditBurst, lastRefill: now}
	}
	elapsed := now.Sub(entry.lastRefill)
	if elapsed > 0 {
		entry.tokens = min(float64(anonymousAuditBurst), entry.tokens+float64(elapsed)/float64(anonymousAuditRefill))
		entry.lastRefill = now
	}
	entry.lastSeen = now
	if !sampler.globalInitialized {
		sampler.globalTokens, sampler.globalLastRefill, sampler.globalInitialized = anonymousAuditGlobalBurst, now, true
	}
	if elapsed := now.Sub(sampler.globalLastRefill); elapsed > 0 {
		sampler.globalTokens = min(float64(anonymousAuditGlobalBurst),
			sampler.globalTokens+float64(anonymousAuditGlobalBurst)*float64(elapsed)/float64(anonymousAuditRefill))
		sampler.globalLastRefill = now
	}
	if entry.tokens < 1 || sampler.globalTokens < 1 {
		entry.suppressed++
		sampler.clients[client] = entry
		return false, 0
	}
	sampler.globalTokens--
	entry.tokens--
	suppressed := entry.suppressed
	entry.suppressed = 0
	sampler.clients[client] = entry
	return true, suppressed
}

func (sampler *anonymousAuditSampler) evictOldest() {
	var oldestClient string
	var oldest time.Time
	for client, entry := range sampler.clients {
		if oldestClient == "" || entry.lastSeen.Before(oldest) {
			oldestClient, oldest = client, entry.lastSeen
		}
	}
	delete(sampler.clients, oldestClient)
}

func anonymousAuditClientID(remoteAddress string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddress))
	if err == nil && host != "" {
		// One IPv6 subscriber typically controls a whole /64; bucket it as one client.
		if address, parseErr := netip.ParseAddr(host); parseErr == nil && address.Unmap().Is6() {
			prefix, _ := address.Prefix(64)
			return prefix.String()
		}
		return host
	}
	if remoteAddress = strings.TrimSpace(remoteAddress); remoteAddress != "" {
		return remoteAddress
	}
	return "unknown"
}
