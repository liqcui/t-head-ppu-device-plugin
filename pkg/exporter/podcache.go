// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"sync"
	"time"
)

// PodInfo is the Kubernetes identity of the container holding a device.
type PodInfo struct {
	Namespace string
	Pod       string
	Container string
}

// PodLister reports which pod/container holds each device ID. Implementations
// come from the kubelet pod-resources API (prod) and tests.
type PodLister interface {
	List() (map[string]PodInfo, error)
}

// PodCache wraps a PodLister with a TTL so each scrape does not hit the
// kubelet socket, and degrades to the last-good mapping when kubelet is
// unavailable (ANALYSIS.md §6: scraping must never fail because the mapping
// source is down).
type PodCache struct {
	inner PodLister
	ttl   time.Duration

	mu      sync.Mutex
	last    map[string]PodInfo
	fetched time.Time
}

// NewPodCache builds a TTL cache over a PodLister.
func NewPodCache(inner PodLister, ttl time.Duration) *PodCache {
	return &PodCache{inner: inner, ttl: ttl}
}

// Get returns the device→pod mapping, refreshing from the inner lister when
// the TTL expired. Errors keep the previous mapping.
func (c *PodCache) Get() map[string]PodInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last != nil && time.Since(c.fetched) < c.ttl {
		return c.last
	}
	mapping, err := c.inner.List()
	if err != nil {
		if c.last == nil {
			c.last = map[string]PodInfo{}
			c.fetched = time.Now()
		}
		return c.last
	}
	c.last = mapping
	c.fetched = time.Now()
	return c.last
}
