// SPDX-License-Identifier: Apache-2.0

package deviceplugin

import (
	"fmt"
	"sort"
	"strings"

	"github.com/suanova/t-head-ppu-device-plugin/pkg/ppu"
)

// EnvSpec is one parsed --allocate-env KEY=VALUE template. The value may
// contain {INDICES} and {UUIDS} placeholders, expanded per container
// allocation to the comma-joined enumeration indices and UUIDs of the
// allocated devices (the shape AI Stack's per-vendor adapters inject).
type EnvSpec struct {
	Key   string
	Value string
}

// ParseEnvSpecs validates and parses --allocate-env flag values.
func ParseEnvSpecs(vars []string) ([]EnvSpec, error) {
	specs := make([]EnvSpec, 0, len(vars))
	for _, v := range vars {
		key, value, found := strings.Cut(v, "=")
		key = strings.TrimSpace(key)
		if !found || key == "" {
			return nil, fmt.Errorf("invalid --allocate-env %q: expected KEY=VALUE", v)
		}
		specs = append(specs, EnvSpec{Key: key, Value: value})
	}
	return specs, nil
}

// expandEnvSpecs renders the env map for one container allocation.
func expandEnvSpecs(specs []EnvSpec, devices []ppu.Device) map[string]string {
	if len(specs) == 0 {
		return nil
	}
	indices := make([]string, 0, len(devices))
	uuids := make([]string, 0, len(devices))
	for _, d := range devices {
		indices = append(indices, fmt.Sprint(allocationOrdinal(d)))
		uuids = append(uuids, d.UUID)
	}
	envs := make(map[string]string, len(specs))
	for _, spec := range specs {
		value := strings.ReplaceAll(spec.Value, "{INDICES}", strings.Join(indices, ","))
		value = strings.ReplaceAll(value, "{UUIDS}", strings.Join(uuids, ","))
		envs[spec.Key] = value
	}
	return envs
}

// allocationOrdinal picks the number exposed via {INDICES}: the enumeration
// index when available, else the resolved device node suffix, else the
// ppu-smi minor.
func allocationOrdinal(d ppu.Device) int {
	switch {
	case d.Index >= 0:
		return d.Index
	case d.NodeMinor >= 0:
		return d.NodeMinor
	default:
		return d.Minor
	}
}

// sortDevicesForEnv keeps multi-device env values deterministic regardless of
// kubelet's request order.
func sortDevicesForEnv(devices []ppu.Device) []ppu.Device {
	sorted := append([]ppu.Device(nil), devices...)
	sort.Slice(sorted, func(i, j int) bool {
		return allocationOrdinal(sorted[i]) < allocationOrdinal(sorted[j])
	})
	return sorted
}
