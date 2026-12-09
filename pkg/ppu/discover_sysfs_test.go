// SPDX-License-Identifier: Apache-2.0

package ppu

import (
	"os"
	"path/filepath"
	"testing"
)

// sysfsFixture writes a PCI device subtree with the given vendor/class.
func sysfsFixture(t *testing.T, root, bdf, vendor, class string) {
	t.Helper()
	dir := filepath.Join(root, "bus/pci/devices", bdf)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vendor"), []byte(vendor+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "class"), []byte(class+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestSysfsCrossValidateMismatchedSignature checks the AI Stack-style sysfs
// cross-validation: a ppu-smi BDF whose PCI signature disagrees with
// vendor 0x1ded / class 0x0302 is flagged (warn-only).
func TestSysfsCrossValidateMismatchedSignature(t *testing.T) {
	root := t.TempDir()
	sysfsFixture(t, root, "0000:00:12.0", "0x8086", "0x0300")

	devices := []Device{{ID: "GPU-1", BDF: "0000:00:12.0"}}
	result := CrossValidateSysfs(root, devices)
	if len(result.Mismatched) != 1 || result.Mismatched[0] != "0000:00:12.0" {
		t.Fatalf("expected mismatch for 0000:00:12.0, got %v", result.Mismatched)
	}
	if len(result.Missed) != 0 {
		t.Fatalf("expected no missed devices, got %v", result.Missed)
	}
}

// TestSysfsCrossValidateMissedDevice checks the reverse direction: a PPU PCI
// device visible in sysfs but absent from ppu-smi output is reported.
func TestSysfsCrossValidateMissedDevice(t *testing.T) {
	root := t.TempDir()
	sysfsFixture(t, root, "0000:00:12.0", "0x1ded", "0x030200")
	sysfsFixture(t, root, "0000:00:13.0", "0x1ded", "0x030200")

	devices := []Device{{ID: "GPU-1", BDF: "0000:00:12.0"}}
	result := CrossValidateSysfs(root, devices)
	if len(result.Missed) != 1 || result.Missed[0] != "0000:00:13.0" {
		t.Fatalf("expected missed 0000:00:13.0, got %v", result.Missed)
	}
	if len(result.Mismatched) != 0 {
		t.Fatalf("expected no mismatches, got %v", result.Mismatched)
	}
}

// TestSysfsCrossValidateCleanAndAbsent checks that matching signatures and a
// missing/empty sysfs both produce no findings.
func TestSysfsCrossValidateCleanAndAbsent(t *testing.T) {
	root := t.TempDir()
	sysfsFixture(t, root, "0000:00:12.0", "0x1DED", "0x030200")
	devices := []Device{{ID: "GPU-1", BDF: "0000:00:12.0"}}
	result := CrossValidateSysfs(root, devices)
	if len(result.Mismatched) != 0 || len(result.Missed) != 0 {
		t.Fatalf("expected clean result, got %+v", result)
	}

	// Empty sysfs (unit tests, restricted containers): silently skip.
	result = CrossValidateSysfs(t.TempDir(), devices)
	if len(result.Mismatched) != 0 || len(result.Missed) != 0 {
		t.Fatalf("expected clean result for absent sysfs, got %+v", result)
	}

	// BDF-less devices cannot be identity-checked, but the sysfs side still
	// counts against them: a PPU in sysfs with no matching discovery entry is
	// a missed device (here: no device carries the BDF at all).
	devices = []Device{{ID: "GPU-x", BDF: ""}}
	result = CrossValidateSysfs(root, devices)
	if len(result.Missed) != 1 || result.Missed[0] != "0000:00:12.0" {
		t.Fatalf("expected missed 0000:00:12.0, got %v", result.Missed)
	}
	// When sysfs has no PPUs, BDF-less devices produce no findings.
	result = CrossValidateSysfs(t.TempDir(), devices)
	if len(result.Mismatched) != 0 || len(result.Missed) != 0 {
		t.Fatalf("expected no findings for BDF-less devices on empty sysfs, got %+v", result)
	}
}
