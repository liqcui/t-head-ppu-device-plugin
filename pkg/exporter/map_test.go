// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"strings"
	"testing"
)

func testDefs(t *testing.T) []MetricDef {
	t.Helper()
	defs, err := ParseWhitelist(`DCGM_FI_DEV_FB_USED, gauge, Framebuffer memory used (in MiB).
DCGM_FI_DEV_FB_FREE, gauge, Framebuffer memory free (in MiB).
DCGM_FI_DEV_GPU_UTIL, gauge, GPU utilization (in %).
DCGM_FI_DEV_XID_ERRORS, gauge, Value of the last XID error encountered.
DCGM_FI_DEV_ROW_REMAP_FAILURE, gauge, Whether remapping of rows has failed.
`)
	if err != nil {
		t.Fatalf("ParseWhitelist: %v", err)
	}
	return defs
}

// TestExpandMetrics checks the DCGM-family value computation: FB_USED from
// memory.used, FB_FREE computed as total-used, GPU_UTIL from utilization.ppu.
func TestExpandMetrics(t *testing.T) {
	row := buildRow(
		[]string{"uuid", "memory.total", "memory.used", "utilization.ppu"},
		[]string{"GPU-a", "147456 MiB", "10 MiB", "37 %"},
	)
	samples := ExpandMetrics(testDefs(t), row)
	got := map[string]float64{}
	for _, s := range samples {
		got[s.Field] = s.Value
	}
	if got["DCGM_FI_DEV_FB_USED"] != 10 {
		t.Errorf("FB_USED = %v, want 10", got["DCGM_FI_DEV_FB_USED"])
	}
	if got["DCGM_FI_DEV_FB_FREE"] != 147446 {
		t.Errorf("FB_FREE = %v, want 147446 (total-used)", got["DCGM_FI_DEV_FB_FREE"])
	}
	if got["DCGM_FI_DEV_GPU_UTIL"] != 37 {
		t.Errorf("GPU_UTIL = %v, want 37", got["DCGM_FI_DEV_GPU_UTIL"])
	}
	// XID source columns absent: the aggregate stays at 0 (explicit, not skipped).
	if got["DCGM_FI_DEV_XID_ERRORS"] != 0 {
		t.Errorf("XID_ERRORS = %v, want 0", got["DCGM_FI_DEV_XID_ERRORS"])
	}
	// ROW_REMAP_FAILURE has no source column: skipped entirely.
	if _, ok := got["DCGM_FI_DEV_ROW_REMAP_FAILURE"]; ok {
		t.Error("ROW_REMAP_FAILURE should be skipped when its column is absent")
	}
}

// TestExpandMetricsXIDAggregate aggregates the xid.correctable.* columns into
// DCGM_FI_DEV_XID_ERRORS.
func TestExpandMetricsXIDAggregate(t *testing.T) {
	row := buildRow(
		[]string{"uuid", "xid.correctable.ppu_reset", "xid.correctable.os_reboot", "xid.correctable.cold_reboot"},
		[]string{"GPU-a", "0", "2", "0"},
	)
	samples := ExpandMetrics(testDefs(t), row)
	for _, s := range samples {
		if s.Field == "DCGM_FI_DEV_XID_ERRORS" && s.Value != 1 {
			t.Errorf("XID_ERRORS = %v, want 1 when xid.correctable hits", s.Value)
		}
	}

	row = buildRow(
		[]string{"uuid", "xid.correctable.ppu_reset", "xid.correctable.os_reboot", "xid.correctable.cold_reboot"},
		[]string{"GPU-a", "0", "0", "0"},
	)
	samples = ExpandMetrics(testDefs(t), row)
	for _, s := range samples {
		if s.Field == "DCGM_FI_DEV_XID_ERRORS" && s.Value != 0 {
			t.Errorf("XID_ERRORS = %v, want 0 when all xid columns are 0", s.Value)
		}
	}
}

// TestExpandMetricsRawPassthrough exports non-DCGM whitelist fields straight
// from their ppu-smi column.
func TestExpandMetricsRawPassthrough(t *testing.T) {
	defs, err := ParseWhitelist("memory.used, gauge, Raw memory.used column.\n")
	if err != nil {
		t.Fatalf("ParseWhitelist: %v", err)
	}
	row := buildRow([]string{"uuid", "memory.used"}, []string{"GPU-a", "9 MiB"})
	samples := ExpandMetrics(defs, row)
	if len(samples) != 1 || samples[0].Field != "memory.used" || samples[0].Value != 9 {
		t.Errorf("unexpected passthrough samples: %+v", samples)
	}
}

// TestValidateWhitelist rejects unknown DCGM aliases (typo protection) but
// accepts known families and raw column names.
func TestValidateWhitelist(t *testing.T) {
	if err := ValidateWhitelist(testDefs(t)); err != nil {
		t.Fatalf("known families rejected: %v", err)
	}
	raw, err := ParseWhitelist("memory.total, gauge, raw column.\n")
	if err != nil {
		t.Fatalf("ParseWhitelist: %v", err)
	}
	if err := ValidateWhitelist(raw); err != nil {
		t.Fatalf("raw column rejected: %v", err)
	}
	unknown, err := ParseWhitelist("DCGM_FI_DEV_NOT_A_THING, gauge, typo.\n")
	if err != nil {
		t.Fatalf("ParseWhitelist: %v", err)
	}
	err = ValidateWhitelist(unknown)
	if err == nil || !strings.Contains(err.Error(), "DCGM_FI_DEV_NOT_A_THING") {
		t.Fatalf("expected unknown-alias error naming the field, got %v", err)
	}
}
