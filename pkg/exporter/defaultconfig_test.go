// SPDX-License-Identifier: Apache-2.0

package exporter

import "testing"

// TestDefaultWhitelistValid checks the embedded ppu-metrics.csv: it parses,
// passes alias validation, and enables exactly the families ppu-smi v1.29
// supplies per the AI Stack host sample (memory/util/temp/power/clocks/health).
func TestDefaultWhitelistValid(t *testing.T) {
	defs, err := ParseWhitelist(DefaultWhitelist)
	if err != nil {
		t.Fatalf("embedded whitelist does not parse: %v", err)
	}
	if err := ValidateWhitelist(defs); err != nil {
		t.Fatalf("embedded whitelist has unknown aliases: %v", err)
	}
	enabled := map[string]bool{}
	for _, def := range defs {
		if def.Type != "label" {
			enabled[def.Field] = true
		}
	}
	mustHave := []string{
		"DCGM_FI_DEV_FB_USED", "DCGM_FI_DEV_FB_FREE",
		"DCGM_FI_DEV_GPU_UTIL", "DCGM_FI_DEV_GPU_TEMP",
		"DCGM_FI_DEV_POWER_USAGE", "DCGM_FI_DEV_SM_CLOCK", "DCGM_FI_DEV_MEM_CLOCK",
		"DCGM_FI_DEV_ECC_DBE_VOL_TOTAL", "DCGM_FI_DEV_RETIRED_PENDING",
		"DCGM_FI_DEV_ROW_REMAP_FAILURE", "DCGM_FI_DEV_XID_ERRORS",
	}
	for _, field := range mustHave {
		if !enabled[field] {
			t.Errorf("default whitelist must enable %s", field)
		}
	}
	// Families without a ppu-smi source (PROF_*, NVLINK, PCIe, vGPU) stay
	// commented out; assert none of them crept in enabled.
	for _, field := range []string{
		"DCGM_FI_PROF_SM_ACTIVE", "DCGM_FI_DEV_NVLINK_BANDWIDTH_TOTAL",
		"DCGM_FI_DEV_PCIE_TX_THROUGHPUT", "DCGM_FI_DEV_VGPU_LICENSE_STATUS",
	} {
		if enabled[field] {
			t.Errorf("hardware-unsupported family %s must stay disabled by default", field)
		}
	}
}
