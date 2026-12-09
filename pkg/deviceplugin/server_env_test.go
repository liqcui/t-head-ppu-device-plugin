// SPDX-License-Identifier: Apache-2.0

package deviceplugin

import (
	"context"
	"os"
	"testing"

	"github.com/suanova/t-head-ppu-device-plugin/pkg/ppu"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
)

// statOK is a fake stat that accepts every path (device nodes exist).
func statOK(string) (os.FileInfo, error) { return nil, nil }

// testServer builds a server with a permissive stat and the given devices.
func testServer(t *testing.T, specs []EnvSpec, devices []ppu.Device) *Server {
	t.Helper()
	s := NewServer(Config{
		ResourceName:   "alibabacloud.com/ppu",
		PluginName:     "ppu-test",
		Discoverer:     &ppu.Discoverer{},
		EnvSpecs:       specs,
		NodeName:       "test-node",
		RescanInterval: 1,
	})
	s.statFunc = statOK
	s.setDevices(devices)
	return s
}

func TestParseEnvSpecs(t *testing.T) {
	specs, err := ParseEnvSpecs([]string{"PPU_VISIBLE_DEVICES={INDICES}", "FOO=bar"})
	if err != nil {
		t.Fatalf("ParseEnvSpecs error: %v", err)
	}
	if len(specs) != 2 || specs[0].Key != "PPU_VISIBLE_DEVICES" || specs[0].Value != "{INDICES}" {
		t.Fatalf("unexpected specs: %+v", specs)
	}
	for _, bad := range []string{"NOEQUALS", "=value", ""} {
		if _, err := ParseEnvSpecs([]string{bad}); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestAllocateInjectsEnv(t *testing.T) {
	s := testServer(t,
		[]EnvSpec{
			{Key: "PPU_VISIBLE_DEVICES", Value: "{INDICES}"},
			{Key: "PPU_DEVICE_UUIDS", Value: "{UUIDS}"},
		},
		[]ppu.Device{{ID: "GPU-a", UUID: "GPU-a", DevPath: "/dev/alixpu_ppu3", Healthy: true, Index: 3, NodeMinor: 0}},
	)
	resp, err := s.Allocate(context.Background(), &pluginapi.AllocateRequest{
		ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIds: []string{"GPU-a"}}},
	})
	if err != nil {
		t.Fatalf("Allocate error: %v", err)
	}
	envs := resp.ContainerResponses[0].Envs
	if envs["PPU_VISIBLE_DEVICES"] != "3" {
		t.Errorf("PPU_VISIBLE_DEVICES = %q, want \"3\"", envs["PPU_VISIBLE_DEVICES"])
	}
	if envs["PPU_DEVICE_UUIDS"] != "GPU-a" {
		t.Errorf("PPU_DEVICE_UUIDS = %q, want \"GPU-a\"", envs["PPU_DEVICE_UUIDS"])
	}
}

func TestAllocateEnvOrdinalFallsBack(t *testing.T) {
	// Enumeration index unavailable (-1): the ordinal falls back to the
	// resolved device node suffix.
	s := testServer(t,
		[]EnvSpec{{Key: "PPU_VISIBLE_DEVICES", Value: "{INDICES}"}},
		[]ppu.Device{{ID: "GPU-b", UUID: "GPU-b", DevPath: "/dev/alixpu_ppu2", Healthy: true, Index: -1, NodeMinor: 2}},
	)
	resp, err := s.Allocate(context.Background(), &pluginapi.AllocateRequest{
		ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIds: []string{"GPU-b"}}},
	})
	if err != nil {
		t.Fatalf("Allocate error: %v", err)
	}
	if got := resp.ContainerResponses[0].Envs["PPU_VISIBLE_DEVICES"]; got != "2" {
		t.Errorf("PPU_VISIBLE_DEVICES = %q, want \"2\"", got)
	}
}

func TestAllocateWithoutEnvSpecs(t *testing.T) {
	s := testServer(t, nil,
		[]ppu.Device{{ID: "GPU-a", UUID: "GPU-a", DevPath: "/dev/alixpu_ppu0", Healthy: true, Index: 0}},
	)
	resp, err := s.Allocate(context.Background(), &pluginapi.AllocateRequest{
		ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIds: []string{"GPU-a"}}},
	})
	if err != nil {
		t.Fatalf("Allocate error: %v", err)
	}
	if len(resp.ContainerResponses[0].Envs) != 0 {
		t.Errorf("expected no env injection, got %+v", resp.ContainerResponses[0].Envs)
	}
}

func TestAllocateEnvMultipleDevicesJoined(t *testing.T) {
	s := testServer(t,
		[]EnvSpec{{Key: "PPU_VISIBLE_DEVICES", Value: "{INDICES}"}},
		[]ppu.Device{
			{ID: "GPU-a", UUID: "GPU-a", DevPath: "/dev/alixpu_ppu1", Healthy: true, Index: 1},
			{ID: "GPU-b", UUID: "GPU-b", DevPath: "/dev/alixpu_ppu4", Healthy: true, Index: 4},
		},
	)
	resp, err := s.Allocate(context.Background(), &pluginapi.AllocateRequest{
		ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIds: []string{"GPU-a", "GPU-b"}}},
	})
	if err != nil {
		t.Fatalf("Allocate error: %v", err)
	}
	if got := resp.ContainerResponses[0].Envs["PPU_VISIBLE_DEVICES"]; got != "1,4" {
		t.Errorf("PPU_VISIBLE_DEVICES = %q, want \"1,4\"", got)
	}
}
