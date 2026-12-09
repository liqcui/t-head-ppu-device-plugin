// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFamiliesMatchPgExporterSnapshot guards DCGM-name compatibility against
// the ground truth: the live /metrics snapshot captured from AI Stack's
// pg-exporter on a real M890P host (deleted with reference/, kept here as a
// fixture). Every family our default whitelist enables must be a family
// pg-exporter also exported, so DCGM dashboards keep working with PPU data.
func TestFamiliesMatchPgExporterSnapshot(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "pg-exporter-live-snapshot.prom"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	snapshotFamilies := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "# TYPE ") {
			fields := strings.Fields(line)
			if len(fields) >= 3 {
				snapshotFamilies[fields[2]] = true
			}
		}
	}
	if len(snapshotFamilies) == 0 {
		t.Fatal("fixture has no families; is testdata/pg-exporter-live-snapshot.prom intact?")
	}

	defs, err := ParseWhitelist(DefaultWhitelist)
	if err != nil {
		t.Fatalf("ParseWhitelist: %v", err)
	}
	// Health families pg-exporter kept commented out in its own whitelist
	// (their pg-metrics.csv) but which ppu-smi v1.29 can query (ANALYSIS.md
	// §6) — enabled by us because they feed the plugin's health checks too.
	healthExtras := map[string]bool{
		"DCGM_FI_DEV_ECC_DBE_VOL_TOTAL": true,
		"DCGM_FI_DEV_ECC_DBE_AGG_TOTAL": true,
		"DCGM_FI_DEV_RETIRED_PENDING":   true,
	}
	for _, def := range defs {
		if def.Type == "label" || healthExtras[def.Field] {
			continue
		}
		if !snapshotFamilies[def.Field] {
			t.Errorf("whitelisted family %s is not exported by pg-exporter (snapshot)", def.Field)
		}
	}
}

// TestSnapshotLabelsShape pins the label keys pg-exporter used so our label
// set stays compatible (we intentionally replace DCGM_FI_DRIVER_VERSION with
// nothing and add pod labels only in --kubernetes mode).
func TestSnapshotLabelsShape(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "pg-exporter-live-snapshot.prom"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "DCGM_FI_DEV_GPU_UTIL{") {
			continue
		}
		for _, label := range []string{"gpu", "UUID", "device", "modelName", "Hostname"} {
			if !strings.Contains(line, label+`="`) {
				t.Errorf("pg-exporter GPU_UTIL series lacks label %s: %s", label, line)
			}
		}
		return
	}
	t.Fatal("no GPU_UTIL series in snapshot fixture")
}
