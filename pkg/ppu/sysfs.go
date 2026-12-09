// SPDX-License-Identifier: Apache-2.0

package ppu

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"k8s.io/klog/v2"
)

// The PPU PCI signature used by AI Stack's ppu_runtime.py to discover PPUs
// from sysfs alone.
const (
	// PPUVendorID is the T-Head PPU PCI vendor ID.
	PPUVendorID = "0x1ded"
	// PPUClassPrefix is the display-controller class prefix of PPU cards.
	PPUClassPrefix = "0x0302"
)

// CrossValidateResult holds the findings of the sysfs cross-check.
type CrossValidateResult struct {
	// Mismatched lists BDFs that ppu-smi reported but whose sysfs PCI
	// signature does not match the PPU vendor/class.
	Mismatched []string
	// Missed lists BDFs that carry the PPU PCI signature in sysfs but were
	// not reported by ppu-smi.
	Missed []string
}

// Empty reports whether the cross-check found nothing.
func (r CrossValidateResult) Empty() bool {
	return len(r.Mismatched) == 0 && len(r.Missed) == 0
}

// CrossValidateSysfs compares ppu-smi discovery against the PCI database in
// sysfs (AI Stack's ppu_runtime.py discovers PPUs this way: vendor 0x1ded +
// class prefix 0x0302). Mismatches are findings only — ppu-smi stays the
// source of truth, sysfs is a cheap second opinion. A sysfs root without PCI
// devices yields an empty result so unit-test environments stay quiet.
func CrossValidateSysfs(sysRoot string, devices []Device) CrossValidateResult {
	ppuBDFs, ok := sysfsPPUDevices(sysRoot)
	if !ok {
		return CrossValidateResult{}
	}

	var result CrossValidateResult
	seen := make(map[string]bool, len(devices))
	for _, d := range devices {
		if d.BDF == "" {
			continue
		}
		seen[d.BDF] = true
		vendor, class, ok := sysfsDeviceIdentity(sysRoot, d.BDF)
		if !ok {
			continue
		}
		if vendor != PPUVendorID || !strings.HasPrefix(class, PPUClassPrefix) {
			result.Mismatched = append(result.Mismatched, d.BDF)
		}
	}
	for bdf := range ppuBDFs {
		if !seen[bdf] {
			result.Missed = append(result.Missed, bdf)
		}
	}
	sort.Strings(result.Mismatched)
	sort.Strings(result.Missed)
	return result
}

// WarnCrossValidate logs the findings of CrossValidateSysfs; findings are
// warnings and never veto discovery.
func WarnCrossValidate(sysRoot string, devices []Device) {
	result := CrossValidateSysfs(sysRoot, devices)
	for _, bdf := range result.Mismatched {
		vendor, class, _ := sysfsDeviceIdentity(sysRoot, bdf)
		klog.Warningf("ppu-smi device %s does not match the sysfs PPU PCI signature (vendor=%s class=%s, want %s/%s*)",
			bdf, vendor, class, PPUVendorID, PPUClassPrefix)
	}
	if len(result.Missed) > 0 {
		klog.Warningf("sysfs reports %d PPU PCI device(s) that ppu-smi did not list: %s",
			len(result.Missed), strings.Join(result.Missed, ", "))
	}
}

// sysfsPPUDevices returns the BDFs under <sysRoot>/bus/pci/devices carrying
// the PPU signature. ok is false when sysfs has no PCI device entries at all.
func sysfsPPUDevices(sysRoot string) (map[string]bool, bool) {
	entries, err := os.ReadDir(filepath.Join(sysRoot, "bus/pci/devices"))
	if err != nil || len(entries) == 0 {
		return nil, false
	}
	ppus := make(map[string]bool)
	for _, entry := range entries {
		bdf := NormalizeBDF(entry.Name())
		if vendor, class, ok := sysfsDeviceIdentity(sysRoot, bdf); ok &&
			vendor == PPUVendorID && strings.HasPrefix(class, PPUClassPrefix) {
			ppus[bdf] = true
		}
	}
	return ppus, true
}

// sysfsDeviceIdentity reads vendor and class for a BDF.
func sysfsDeviceIdentity(sysRoot, bdf string) (vendor, class string, ok bool) {
	bdf = NormalizeBDF(bdf)
	if bdf == "" {
		return "", "", false
	}
	base := filepath.Join(sysRoot, "bus/pci/devices", bdf)
	vendorData, err := os.ReadFile(filepath.Join(base, "vendor"))
	if err != nil {
		return "", "", false
	}
	classData, err := os.ReadFile(filepath.Join(base, "class"))
	if err != nil {
		return "", "", false
	}
	vendor = strings.ToLower(strings.TrimSpace(string(vendorData)))
	class = strings.ToLower(strings.TrimSpace(string(classData)))
	if vendor == "" || class == "" {
		return "", "", false
	}
	return vendor, class, true
}

// SummarizeCrossValidate renders findings for one-line logs.
func SummarizeCrossValidate(r CrossValidateResult) string {
	parts := make([]string, 0, 2)
	if len(r.Mismatched) > 0 {
		parts = append(parts, fmt.Sprintf("signature-mismatch=%s", strings.Join(r.Mismatched, ",")))
	}
	if len(r.Missed) > 0 {
		parts = append(parts, fmt.Sprintf("missed-by-ppu-smi=%s", strings.Join(r.Missed, ",")))
	}
	return strings.Join(parts, " ")
}
