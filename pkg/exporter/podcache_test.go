// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"errors"
	"testing"
	"time"
)

// fakeLister counts calls and can be set to fail.
type fakeLister struct {
	calls   int
	fail    bool
	mapping map[string]PodInfo
}

func (f *fakeLister) List() (map[string]PodInfo, error) {
	f.calls++
	if f.fail {
		return nil, errors.New("kubelet socket unavailable")
	}
	return f.mapping, nil
}

// TestPodCacheCachesWithinTTL: repeated scrapes must not hammer kubelet.
func TestPodCacheCachesWithinTTL(t *testing.T) {
	inner := &fakeLister{mapping: map[string]PodInfo{
		"GPU-a": {Namespace: "ns", Pod: "train-0", Container: "main"},
	}}
	cache := NewPodCache(inner, time.Minute)
	for i := 0; i < 3; i++ {
		got := cache.Get()
		if got["GPU-a"].Pod != "train-0" {
			t.Fatalf("unexpected mapping: %+v", got)
		}
	}
	if inner.calls != 1 {
		t.Fatalf("expected 1 upstream call within TTL, got %d", inner.calls)
	}
}

// TestPodCacheRefreshesAfterTTL.
func TestPodCacheRefreshesAfterTTL(t *testing.T) {
	inner := &fakeLister{mapping: map[string]PodInfo{"GPU-a": {Pod: "p1"}}}
	cache := NewPodCache(inner, time.Nanosecond)
	time.Sleep(time.Millisecond)
	cache.Get()
	cache.Get()
	if inner.calls != 2 {
		t.Fatalf("expected refresh after TTL, got %d calls", inner.calls)
	}
}

// TestPodCacheDegradesToLastGood: kubelet failure keeps the previous mapping
// and never surfaces an error to the scrape path.
func TestPodCacheDegradesToLastGood(t *testing.T) {
	inner := &fakeLister{mapping: map[string]PodInfo{"GPU-a": {Pod: "p1"}}}
	cache := NewPodCache(inner, time.Nanosecond)
	time.Sleep(time.Millisecond)
	if got := cache.Get(); got["GPU-a"].Pod != "p1" {
		t.Fatalf("expected first mapping, got %+v", got)
	}
	inner.fail = true
	inner.mapping = nil
	time.Sleep(time.Millisecond)
	got := cache.Get()
	if got["GPU-a"].Pod != "p1" {
		t.Fatalf("expected degraded last-good mapping, got %+v", got)
	}
}

// TestPodCacheEmptyOnNeverSuccessful: before any successful list the cache is
// empty (scrape proceeds without pod labels).
func TestPodCacheEmptyOnNeverSuccessful(t *testing.T) {
	inner := &fakeLister{fail: true}
	cache := NewPodCache(inner, time.Nanosecond)
	if got := cache.Get(); len(got) != 0 {
		t.Fatalf("expected empty mapping, got %+v", got)
	}
}
