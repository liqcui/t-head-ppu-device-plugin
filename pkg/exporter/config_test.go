// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"strings"
	"testing"
)

// TestParseWhitelist checks the DCGM-exporter three-column whitelist format
// (FIELD, type, help) with comments, as used by AI Stack's pg-metrics.csv.
func TestParseWhitelist(t *testing.T) {
	out := `# Format: DCGM FIELD, Prometheus metric type, help message
DCGM_FI_DEV_SM_CLOCK, gauge, SM clock frequency (in MHz).
DCGM_FI_DEV_FB_USED, gauge, Framebuffer memory used (in MiB).
# DCGM_FI_DEV_FB_FREE, gauge, commented out line
DCGM_FI_DRIVER_VERSION, label, Driver Version
`
	defs, err := ParseWhitelist(out)
	if err != nil {
		t.Fatalf("ParseWhitelist error: %v", err)
	}
	if len(defs) != 3 {
		t.Fatalf("expected 3 defs (comment skipped), got %d: %+v", len(defs), defs)
	}
	if defs[0].Field != "DCGM_FI_DEV_SM_CLOCK" || defs[0].Type != "gauge" ||
		defs[0].Help != "SM clock frequency (in MHz)." {
		t.Errorf("unexpected def: %+v", defs[0])
	}
	if defs[2].Type != "label" {
		t.Errorf("label type not preserved: %+v", defs[2])
	}
}

// TestParseWhitelistRejectsGarbage rejects lines without the three columns.
func TestParseWhitelistRejectsGarbage(t *testing.T) {
	if _, err := ParseWhitelist("JUSTONETOKEN\n"); err == nil {
		t.Fatal("expected error for malformed line")
	}
	if _, err := ParseWhitelist(""); err == nil || !strings.Contains(err.Error(), "no metrics") {
		t.Fatalf("expected 'no metrics' error, got %v", err)
	}
}
