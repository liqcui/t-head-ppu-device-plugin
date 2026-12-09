// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"errors"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/suanova/t-head-ppu-device-plugin/pkg/ppu"
)

// fakeIdentity is a canned IdentityProvider.
type fakeIdentity struct{ devices []ppu.Device }

func (f fakeIdentity) List() ([]ppu.Device, error) { return f.devices, nil }

// fakeRunner answers every ppu-smi invocation with the same output.
func fakeRunner(out string) Runner {
	return func(args ...string) ([]byte, error) { return []byte(out), nil }
}

func testWhitelist(t *testing.T) []MetricDef {
	t.Helper()
	defs, err := ParseWhitelist(`DCGM_FI_DEV_FB_USED, gauge, Framebuffer memory used (in MiB).
DCGM_FI_DEV_FB_FREE, gauge, Framebuffer memory free (in MiB).
`)
	if err != nil {
		t.Fatalf("ParseWhitelist: %v", err)
	}
	return defs
}

const collectorFixture = `uuid,index,name,memory.total,memory.used,utilization.ppu
GPU-a,0,ZW-M890P,147456 MiB,10 MiB,37 %
`

// TestCollectorCollect checks the full scrape path: ppu-smi rows + identity
// (device node resolution) + pod mapping become DCGM-named series with the
// pg-exporter label set (gpu, UUID, device, modelName, Hostname) plus
// pod/namespace/container.
func TestCollectorCollect(t *testing.T) {
	c := NewCollector(
		testWhitelist(t),
		fakeIdentity{devices: []ppu.Device{{
			ID: "GPU-a", UUID: "GPU-a", DevPath: "/dev/alixpu_ppu3",
			Index: 0, NodeMinor: 3, Healthy: true,
		}}},
		fakeRunner(collectorFixture),
		"test-node",
		&fakeLister{mapping: map[string]PodInfo{
			"GPU-a": {Namespace: "ai", Pod: "train-0", Container: "main"},
		}},
	)
	expected := `
# HELP DCGM_FI_DEV_FB_USED Framebuffer memory used (in MiB).
# TYPE DCGM_FI_DEV_FB_USED gauge
DCGM_FI_DEV_FB_USED{UUID="GPU-a",container="main",device="ppu3",gpu="0",hostname="test-node",modelName="ZW-M890P",namespace="ai",pod="train-0"} 10
# HELP DCGM_FI_DEV_FB_FREE Framebuffer memory free (in MiB).
# TYPE DCGM_FI_DEV_FB_FREE gauge
DCGM_FI_DEV_FB_FREE{UUID="GPU-a",container="main",device="ppu3",gpu="0",hostname="test-node",modelName="ZW-M890P",namespace="ai",pod="train-0"} 147446
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(expected),
		"DCGM_FI_DEV_FB_USED", "DCGM_FI_DEV_FB_FREE"); err != nil {
		t.Fatalf("CollectAndCompare: %v", err)
	}
}

// TestCollectorWithoutPodMapping omits the k8s labels entirely when the pod
// lister is disabled (--kubernetes=false).
func TestCollectorWithoutPodMapping(t *testing.T) {
	c := NewCollector(testWhitelist(t), fakeIdentity{devices: nil},
		fakeRunner(collectorFixture), "test-node", nil)
	expected := `
# HELP DCGM_FI_DEV_FB_USED Framebuffer memory used (in MiB).
# TYPE DCGM_FI_DEV_FB_USED gauge
DCGM_FI_DEV_FB_USED{UUID="GPU-a",device="ppu0",gpu="0",hostname="test-node",modelName="ZW-M890P"} 10
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(expected), "DCGM_FI_DEV_FB_USED"); err != nil {
		t.Fatalf("CollectAndCompare: %v", err)
	}
}

// TestCollectorQueryFallback: a ppu-smi that rejects the health columns gets
// retried with the reduced query, and the scrape still succeeds.
func TestCollectorQueryFallback(t *testing.T) {
	var calls [][]string
	runner := func(args ...string) ([]byte, error) {
		calls = append(calls, args)
		if len(calls) == 1 {
			return nil, errors.New("unknown field ecc.errors.uncorrected.volatile.dram")
		}
		return []byte(collectorFixture), nil
	}
	c := NewCollector(testWhitelist(t), fakeIdentity{devices: nil}, runner, "n", nil)
	if n := testutil.CollectAndCount(c, "DCGM_FI_DEV_FB_USED"); n != 1 {
		t.Fatalf("expected 1 series after fallback, got %d", n)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 ppu-smi calls (full then reduced), got %d", len(calls))
	}
	if strings.Contains(calls[1][0], "ecc.errors") {
		t.Errorf("reduced query still contains health fields: %s", calls[1][0])
	}
}

// TestCollectorUpMetric: a failing ppu-smi marks ppu_exporter_up 0 and does
// not emit device families.
func TestCollectorUpMetric(t *testing.T) {
	runner := func(args ...string) ([]byte, error) { return nil, errors.New("boom") }
	c := NewCollector(testWhitelist(t), fakeIdentity{devices: nil}, runner, "n", nil)
	if n := testutil.CollectAndCount(c, "ppu_exporter_up"); n != 1 {
		t.Fatalf("expected exactly one up series, got %d", n)
	}
	expected := `
# HELP ppu_exporter_up Whether the last ppu-smi scrape succeeded.
# TYPE ppu_exporter_up gauge
ppu_exporter_up{hostname="n"} 0
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(expected), "ppu_exporter_up"); err != nil {
		t.Fatalf("CollectAndCompare: %v", err)
	}
}
