// SPDX-License-Identifier: Apache-2.0

package ppu

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

const samplePpuSmiL = `PPU 0: PPU-ZW810E (UUID: GPU-019ea108-c110-0828-0000-0000c07e1a46)
PPU 1: PPU-ZW810E (UUID: GPU-1a2b3c4d-c110-0828-0000-0000c07e1a47)
`

const samplePpuSmiCSV = `0,PPU-ZW810E,Beethoven,GPU-019ea108-c110-0828-0000-0000c07e1a46,0,00000000:00:12.0
1,PPU-ZW810E,Beethoven,GPU-1a2b3c4d-c110-0828-0000-0000c07e1a47,1,00000000:00:13.0
`

const samplePpuSmiCSVHealth = `0,PPU-ZW810E,Beethoven,GPU-019ea108-c110-0828-0000-0000c07e1a46,0,00000000:00:12.0,0,0,No,No,0,0,0
1,PPU-ZW810E,Beethoven,GPU-1a2b3c4d-c110-0828-0000-0000c07e1a47,1,00000000:00:13.0,3,0,No,No,0,0,0
2,PPU-ZW810E,Beethoven,GPU-2b3c4d5e-c110-0828-0000-0000c07e1a48,2,00000000:00:14.0,0,0,No,Yes,0,0,0
`

const samplePpuSmiQI = `==============PPU-SMI LOG==============

Attached PPUs                               : 1
PPU 00000000:00:12.0
    Product Name                            : alixpu
    PPU UUID                                : GPU-019ea108-c110-0828-0000-0000c07e1a46
    PCI
        Bus                                 : 0x00
        Device                              : 0x12
        Domain                              : 0x0000
    PCI Bus ID                              : 00000000:00:12.0
    Minor Number                            : 0
    NUMA ID                                 : 0
`

const samplePpuSmiQ = `==============PPU-SMI LOG==============

Attached PPUs                               : 2
PPU 00000000:00:12.0
    Product Name                            : alixpu
    PPU UUID                                : GPU-019ea108-c110-0828-0000-0000c07e1a46
    Minor Number                            : 0
    NUMA Node                               : 0

PPU 00000000:00:13.0
    Product Name                            : alixpu
    PPU UUID                                : GPU-1a2b3c4d-c110-0828-0000-0000c07e1a47
    Minor Number                            : 1
    NUMA Node                               : 1
`

const samplePPUProcInfo = `PPU UUID: GPU-019ea108-c110-0828-0000-0000c07e1a46
Device Minor: 4
Device Name: alixpu
`

func TestParsePpuSmiL(t *testing.T) {
	uuids := ParsePpuSmiL(samplePpuSmiL)
	if len(uuids) != 2 {
		t.Fatalf("expected 2 UUIDs, got %d: %v", len(uuids), uuids)
	}
	if uuids[0] != "GPU-019ea108-c110-0828-0000-0000c07e1a46" {
		t.Errorf("unexpected first UUID: %q", uuids[0])
	}
}

func TestParsePpuSmiCSV(t *testing.T) {
	devices, err := ParsePpuSmiCSV(samplePpuSmiCSV)
	if err != nil {
		t.Fatalf("ParsePpuSmiCSV returned error: %v", err)
	}
	if len(devices) != 2 {
		t.Fatalf("expected 2 devices, got %d", len(devices))
	}
	first := devices[0]
	if first.ID != "GPU-019ea108-c110-0828-0000-0000c07e1a46" {
		t.Errorf("unexpected first ID: %q", first.ID)
	}
	if first.BDF != "0000:00:12.0" {
		t.Errorf("unexpected first BDF: %q", first.BDF)
	}
	if first.Minor != 0 {
		t.Errorf("unexpected first minor: %d", first.Minor)
	}
	if first.Name != "PPU-ZW810E" || first.Arch != "Beethoven" {
		t.Errorf("unexpected first name/arch: %q/%q", first.Name, first.Arch)
	}
}

func TestParsePpuSmiCSVHealth(t *testing.T) {
	devices, err := ParsePpuSmiCSV(samplePpuSmiCSVHealth)
	if err != nil {
		t.Fatalf("ParsePpuSmiCSV returned error: %v", err)
	}
	if len(devices) != 3 {
		t.Fatalf("expected 3 devices, got %d", len(devices))
	}
	if devices[0].HealthIssue != "" {
		t.Errorf("healthy card reported issue: %q", devices[0].HealthIssue)
	}
	if devices[1].HealthIssue == "" {
		t.Error("expected a health issue for volatile uncorrected ECC")
	}
	if devices[2].HealthIssue == "" {
		t.Error("expected a health issue for remapped_rows.failure")
	}
}

func TestParsePpuSmiQI(t *testing.T) {
	minor, bdf, numa, err := ParsePpuSmiQI(samplePpuSmiQI)
	if err != nil {
		t.Fatalf("ParsePpuSmiQI returned error: %v", err)
	}
	if minor != 0 {
		t.Errorf("unexpected minor: %d", minor)
	}
	if bdf != "0000:00:12.0" {
		t.Errorf("unexpected BDF: %q", bdf)
	}
	if numa != 0 {
		t.Errorf("unexpected NUMA: %d", numa)
	}
}

func TestParsePpuSmiQ(t *testing.T) {
	devices, err := ParsePpuSmiQ(samplePpuSmiQ)
	if err != nil {
		t.Fatalf("ParsePpuSmiQ returned error: %v", err)
	}
	if len(devices) != 2 {
		t.Fatalf("expected 2 devices, got %d", len(devices))
	}

	first := devices[0]
	if first.ID != "GPU-019ea108-c110-0828-0000-0000c07e1a46" {
		t.Errorf("unexpected first ID: %q", first.ID)
	}
	if first.BDF != "0000:00:12.0" {
		t.Errorf("unexpected first BDF: %q", first.BDF)
	}
	if first.Minor != 0 {
		t.Errorf("unexpected first minor: %d", first.Minor)
	}
	if first.NUMA != 0 {
		t.Errorf("unexpected first NUMA: %d", first.NUMA)
	}

	second := devices[1]
	if second.Minor != 1 {
		t.Errorf("unexpected second minor: %d", second.Minor)
	}
	if second.NUMA != 1 {
		t.Errorf("unexpected second NUMA: %d", second.NUMA)
	}
}

func TestParsePpuSmiQNoDevices(t *testing.T) {
	if _, err := ParsePpuSmiQ("Attached PPUs: 0\n"); err == nil {
		t.Fatal("expected an error when no devices are present")
	}
}

func TestParsePPUProcInfo(t *testing.T) {
	fields := ParsePPUProcInfo(samplePPUProcInfo)
	if fields["uuid"] != "GPU-019ea108-c110-0828-0000-0000c07e1a46" {
		t.Errorf("unexpected uuid: %q", fields["uuid"])
	}
	if fields["minor"] != "4" {
		t.Errorf("unexpected minor: %q", fields["minor"])
	}
}

func TestCandidateNodePaths(t *testing.T) {
	tests := []struct {
		index, minor, driverMinor int
		want                      []int
	}{
		{0, 4, 4, []int{0, 4, 3}},
		{7, 1, 1, []int{7, 1, 0}},
		{7, 5, -1, []int{7, 5, 4}},
		{0, 1, 1, []int{0, 1}},
		{-1, -1, -1, nil},
	}
	for _, tc := range tests {
		got := candidateNodePaths(tc.index, tc.minor, tc.driverMinor)
		if len(got) != len(tc.want) {
			t.Fatalf("index=%d minor=%d driver=%d: got %v want %v",
				tc.index, tc.minor, tc.driverMinor, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("index=%d minor=%d driver=%d: got %v want %v",
					tc.index, tc.minor, tc.driverMinor, got, tc.want)
			}
		}
	}
}

func TestNormalizeBDF(t *testing.T) {
	tests := map[string]string{
		"00000000:00:12.0": "0000:00:12.0",
		"00000001:C9:00.0": "0001:c9:00.0",
		"0000:7e:00.0":     "0000:7e:00.0",
		"":                 "",
	}
	for in, want := range tests {
		if got := NormalizeBDF(in); got != want {
			t.Errorf("NormalizeBDF(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNUMAForBDF(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "bus/pci/devices/0000:00:12.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "numa_node"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := numaForBDF(root, "00000000:00:12.0"); got != 1 {
		t.Fatalf("numaForBDF = %d, want 1", got)
	}
	if got := numaForBDF(root, "0000:00:99.0"); got != -1 {
		t.Fatalf("missing BDF numaForBDF = %d, want -1", got)
	}
}

type fakeFileInfo struct {
	rdev uint64
}

func (f fakeFileInfo) Name() string       { return "fake" }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) Mode() os.FileMode  { return os.ModeDevice | 0o660 }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return &syscall.Stat_t{Rdev: f.rdev} }

func TestResolveDeviceNodeUseMinorMinusOne(t *testing.T) {
	procRoot := t.TempDir()
	infoDir := filepath.Join(procRoot, "driver/alixpu/ppus/p0")
	if err := os.MkdirAll(infoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(infoDir, "information"), []byte(samplePPUProcInfo), 0o644); err != nil {
		t.Fatal(err)
	}

	// The driver reports Device Minor 4; the node observed on real hardware
	// is alixpu_ppu3 with stat Rdev minor 4.
	stat := func(path string) (os.FileInfo, error) {
		if filepath.Base(path) == "alixpu_ppu3" {
			return fakeFileInfo{rdev: 4}, nil
		}
		return nil, os.ErrNotExist
	}

	nodeMinor, path, healthy := resolveDeviceNodeWith("/dev", procRoot,
		"GPU-019ea108-c110-0828-0000-0000c07e1a46", 0, 4, stat)
	if nodeMinor != 3 || path != "/dev/alixpu_ppu3" || !healthy {
		t.Fatalf("resolveDeviceNodeWith = %d %q %v, want 3 /dev/alixpu_ppu3 true", nodeMinor, path, healthy)
	}
}

func TestResolveDeviceNodePrefersIndexWhenItMatches(t *testing.T) {
	procRoot := t.TempDir()
	infoDir := filepath.Join(procRoot, "driver/alixpu/ppus/p0")
	if err := os.MkdirAll(infoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(infoDir, "information"), []byte(samplePPUProcInfo), 0o644); err != nil {
		t.Fatal(err)
	}

	stat := func(path string) (os.FileInfo, error) {
		switch filepath.Base(path) {
		case "alixpu_ppu0":
			return fakeFileInfo{rdev: 4}, nil
		case "alixpu_ppu3":
			return fakeFileInfo{rdev: 4}, nil
		default:
			return nil, os.ErrNotExist
		}
	}

	// Index 0 is the GPUStack-style ordinal; it must be chosen when its
	// character-device minor proves the same driver minor.
	nodeMinor, path, healthy := resolveDeviceNodeWith("/dev", procRoot,
		"GPU-019ea108-c110-0828-0000-0000c07e1a46", 0, 4, stat)
	if nodeMinor != 0 || path != "/dev/alixpu_ppu0" || !healthy {
		t.Fatalf("resolveDeviceNodeWith = %d %q %v, want 0 /dev/alixpu_ppu0 true", nodeMinor, path, healthy)
	}
}

func TestResolveDeviceNodeWithoutProcMapping(t *testing.T) {
	stat := func(path string) (os.FileInfo, error) {
		if filepath.Base(path) == "alixpu_ppu5" {
			return fakeFileInfo{rdev: 5}, nil
		}
		return nil, os.ErrNotExist
	}
	nodeMinor, path, healthy := resolveDeviceNodeWith("/dev", t.TempDir(), "GPU-unknown", 7, 5, stat)
	if nodeMinor != 5 || path != "/dev/alixpu_ppu5" || !healthy {
		t.Fatalf("resolveDeviceNodeWith = %d %q %v, want 5 /dev/alixpu_ppu5 true", nodeMinor, path, healthy)
	}
}
