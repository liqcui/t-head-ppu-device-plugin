// SPDX-License-Identifier: Apache-2.0

package ppu

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestParsePpuSmiCSVHeader feeds the real ZW-M890P ppu-smi --query-ppu output
// saved from the AI Stack host (pkg/ppu/testdata/ppu-smi-query-sample.csv).
// ppu-smi emits a header line even when noheader is requested, and the
// selective query the exporter uses has no minor_number column at all, so
// parsing must map by column name and tolerate the missing column instead of
// misreading positional slots.
func TestParsePpuSmiCSVHeaderRealM890P(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "ppu-smi-query-sample.csv"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	devices, err := ParsePpuSmiCSV(string(data))
	if err != nil {
		t.Fatalf("ParsePpuSmiCSV returned error: %v", err)
	}
	if len(devices) != 8 {
		t.Fatalf("expected 8 devices, got %d", len(devices))
	}
	first := devices[0]
	if first.Name != "ZW-M890P" {
		t.Errorf("unexpected name: %q", first.Name)
	}
	if first.UUID != "GPU-11d42308-87e0-0810-0000-000000000000" {
		t.Errorf("unexpected uuid: %q", first.UUID)
	}
	if first.Index != 0 {
		t.Errorf("unexpected index: %d", first.Index)
	}
	if first.BDF != "0000:ed:00.0" {
		t.Errorf("unexpected BDF: %q", first.BDF)
	}
	// The query has no minor_number column: minor must stay -1 so node
	// resolution falls back to the other candidates instead of trusting 0.
	if first.Minor != -1 {
		t.Errorf("expected minor -1 when column absent, got %d", first.Minor)
	}
	last := devices[7]
	if last.UUID != "GPU-11d41318-4831-0b14-0000-000000000000" || last.Index != 7 {
		t.Errorf("unexpected last device: %q index=%d", last.UUID, last.Index)
	}
}

// TestParsePpuSmiCSVHeaderIgnoresUnknownColumns keeps unknown columns (units,
// vendor-specific fields) from breaking the header mapping.
func TestParsePpuSmiCSVHeaderIgnoresUnknownColumns(t *testing.T) {
	out := "uuid,pci.bus_id,frobnication.level,memory.total [MiB]\nGPU-aaaa,0000:12:00.0,7,4096 MiB\n"
	devices, err := ParsePpuSmiCSV(out)
	if err != nil {
		t.Fatalf("ParsePpuSmiCSV returned error: %v", err)
	}
	if len(devices) != 1 {
		t.Fatalf("expected 1 device, got %d", len(devices))
	}
	if devices[0].UUID != "GPU-aaaa" || devices[0].BDF != "0000:12:00.0" {
		t.Errorf("unexpected device: %+v", devices[0])
	}
}

// TestParsePpuSmiCSVHeaderMapsHealthColumns maps the best-effort health
// columns by name in header mode, same semantics as positional mode.
func TestParsePpuSmiCSVHeaderMapsHealthColumns(t *testing.T) {
	out := "index,name,uuid,minor_number,pci.bus_id,ecc.errors.uncorrected.volatile.dram,remapped_rows.failure,xid.correctable.ppu_reset,xid.correctable.os_reboot,xid.correctable.cold_reboot\n" +
		"0,PPU-ZW810E,GPU-h1,0,0000:00:12.0,0,No,0,0,0\n" +
		"1,PPU-ZW810E,GPU-h2,1,0000:00:13.0,3,No,0,0,0\n" +
		"2,PPU-ZW810E,GPU-h3,2,0000:00:14.0,0,Yes,0,0,0\n"
	devices, err := ParsePpuSmiCSV(out)
	if err != nil {
		t.Fatalf("ParsePpuSmiCSV returned error: %v", err)
	}
	if devices[0].HealthIssue != "" {
		t.Errorf("healthy row reported issue: %q", devices[0].HealthIssue)
	}
	if devices[1].HealthIssue == "" {
		t.Error("expected volatile uncorrected ECC issue")
	}
	if devices[2].HealthIssue == "" {
		t.Error("expected remapped_rows.failure issue")
	}
}

// TestParsePpuSmiCSVPositionalUnchanged keeps the noheader positional path
// compatible: header detection must not fire on data rows.
func TestParsePpuSmiCSVPositionalUnchanged(t *testing.T) {
	devices, err := ParsePpuSmiCSV(samplePpuSmiCSV)
	if err != nil {
		t.Fatalf("ParsePpuSmiCSV returned error: %v", err)
	}
	if len(devices) != 2 {
		t.Fatalf("expected 2 devices, got %d", len(devices))
	}
	if devices[0].Name != "PPU-ZW810E" || devices[0].Arch != "Beethoven" {
		t.Errorf("positional mapping changed: %+v", devices[0])
	}
}

// Guard: if a row set loses header detection, the error message should stay
// descriptive rather than producing phantom devices.
func TestParsePpuSmiCSVNoDevices(t *testing.T) {
	if _, err := ParsePpuSmiCSV(""); err == nil {
		t.Fatal("expected error on empty output")
	} else if !strings.Contains(err.Error(), "no PPU devices") {
		t.Errorf("unexpected error: %v", err)
	}
}
