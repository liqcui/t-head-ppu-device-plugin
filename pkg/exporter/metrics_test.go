// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"os"
	"path/filepath"
	"testing"
)

// TestParseMetricsRowsRealFixture feeds the real M890P ppu-smi selective
// query output (with header, unit suffixes like "147456 MiB"). Values must
// come out numeric despite the units ("punct" tolerance borrowed from the
// AI Stack exporter's environment).
func TestParseMetricsRowsRealFixture(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "ppu-smi-query-sample.csv"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	rows, err := ParseMetricsRows(string(data))
	if err != nil {
		t.Fatalf("ParseMetricsRows error: %v", err)
	}
	if len(rows) != 8 {
		t.Fatalf("expected 8 rows, got %d", len(rows))
	}
	r0 := rows[0]
	if r0.UUID != "GPU-11d42308-87e0-0810-0000-000000000000" || r0.Index != 0 ||
		r0.BDF != "0000:ed:00.0" || r0.Model != "ZW-M890P" {
		t.Fatalf("unexpected identity: %+v", r0)
	}
	// Column names normalized (units stripped from header).
	if v, ok := r0.Value("memory.total"); !ok || v != 147456 {
		t.Errorf("memory.total = %v ok=%v, want 147456", v, ok)
	}
	if v, ok := r0.Value("memory.used"); !ok || v != 1 {
		t.Errorf("memory.used = %v ok=%v, want 1", v, ok)
	}
	if v, ok := r0.Value("power.draw"); !ok || v != 215.01 {
		t.Errorf("power.draw = %v ok=%v, want 215.01", v, ok)
	}
	if v, ok := r0.Value("temperature.ppu"); !ok || v != 38 {
		t.Errorf("temperature.ppu = %v ok=%v, want 38", v, ok)
	}
	// Percentage column keeps its number.
	if v, ok := r0.Value("utilization.ppu"); !ok || v != 0 {
		t.Errorf("utilization.ppu = %v ok=%v, want 0", v, ok)
	}
}

// TestParseMetricsRowsNoheader checks the nounits-style bare output where the
// first row is data, not a header: the caller-provided field order maps
// positionally.
func TestParseMetricsRowsNoheader(t *testing.T) {
	fields := []string{"index", "uuid", "memory.used", "compute_mode"}
	out := "3,GPU-abc,42,Default\n"
	rows, err := ParseMetricsRowsWithFields(out, fields)
	if err != nil {
		t.Fatalf("ParseMetricsRowsWithFields error: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if v, ok := rows[0].Value("memory.used"); !ok || v != 42 {
		t.Errorf("memory.used = %v ok=%v, want 42", v, ok)
	}
	if rows[0].UUID != "GPU-abc" || rows[0].Index != 3 {
		t.Errorf("unexpected identity: %+v", rows[0])
	}
}

// TestParseMetricsRowsBooleans maps Yes/No/Failure booleans and bare text
// columns to numbers or strings without crashing.
func TestParseMetricsRowsBooleans(t *testing.T) {
	out := "remapped_rows.failure,ecc.errors.uncorrected.volatile.dram,compute_mode\n" +
		"Yes,0,Default\n" +
		"No,3,Default\n"
	rows, err := ParseMetricsRows(out)
	if err != nil {
		t.Fatalf("ParseMetricsRows error: %v", err)
	}
	if v, _ := rows[0].Value("remapped_rows.failure"); v != 1 {
		t.Errorf("Yes should map to 1, got %v", v)
	}
	if v, _ := rows[1].Value("remapped_rows.failure"); v != 0 {
		t.Errorf("No should map to 0, got %v", v)
	}
	if v, _ := rows[1].Value("ecc.errors.uncorrected.volatile.dram"); v != 3 {
		t.Errorf("ecc count = %v, want 3", v)
	}
	// Non-numeric non-boolean text is retrievable as string.
	if s, ok := rows[0].String("compute_mode"); !ok || s != "Default" {
		t.Errorf("compute_mode string = %q ok=%v", s, ok)
	}
}

// TestParseMetricsRowsMissingColumn tolerates rows shorter than the header.
func TestParseMetricsRowsMissingColumn(t *testing.T) {
	out := "uuid,memory.used\nGPU-x,7\nGPU-y\n"
	rows, err := ParseMetricsRows(out)
	if err != nil {
		t.Fatalf("ParseMetricsRows error: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
	if _, ok := rows[1].Value("memory.used"); ok {
		t.Error("row without the column should not report a value")
	}
}
