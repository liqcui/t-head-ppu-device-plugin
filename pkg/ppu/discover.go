// SPDX-License-Identifier: Apache-2.0

package ppu

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"k8s.io/klog/v2"
)

// Discoverer enumerates whole PPU cards through ppu-smi.
type Discoverer struct {
	// PpuSmiPath is the ppu-smi binary. Defaults to "ppu-smi" when empty.
	PpuSmiPath string
	// DevRoot is the host device root. Defaults to "/dev" when empty.
	DevRoot string
	// ProcRoot is the host proc root. Defaults to "/proc" when empty.
	ProcRoot string
	// SysRoot is the host sys root. Defaults to "/sys" when empty.
	SysRoot string
	// LDLibraryPath is prepended to LD_LIBRARY_PATH for ppu-smi when non-empty.
	LDLibraryPath string
}

var (
	// ppu-smi -L line shape: "PPU 0: PPU-ZW810E (UUID: GPU-...)".
	reList = regexp.MustCompile(`^\s*PPU\s+(\d+):\s+(\S+)\s+\(UUID:\s*([0-9A-Za-z-]+)\)`)

	// ppu-smi -q starts each device block with "PPU <BDF>".
	reDeviceStart = regexp.MustCompile(`^\s*PPU\s+([0-9a-fA-F]{4,8}:[0-9a-fA-F]{2}:[0-9a-fA-F]{2}\.[0-7])\b`)
	reUUID        = regexp.MustCompile(`^\s*PPU UUID\s*:\s*(\S+)`)
	reMinor       = regexp.MustCompile(`^\s*Minor Number\s*:\s*(\d+)`)
	rePCI         = regexp.MustCompile(`^\s*(?:PCI Bus ID|Bus-Id)\s*:\s*([0-9A-Fa-f:.]+)`)
	reNUMA        = regexp.MustCompile(`^\s*(?:NUMA ID|PPU NUMA ID|NUMA Node|NUMA Affinity|NUMA)\s*:\s*(-?\d+)`)
)

// ppuCSVBaseFields is the stable query used for discovery. The health fields
// are appended best-effort: an SDK that does not know them rejects the whole
// query, so listCSV retries with the base fields and leaves health to the
// device-node check.
const (
	ppuCSVBaseFields   = "index,name,architecture,uuid,minor_number,pci.bus_id"
	ppuCSVHealthFields = "ecc.errors.uncorrected.volatile.dram," +
		"ecc.errors.uncorrected.aggregate.dram," +
		"retired_pages.pending," +
		"remapped_rows.failure," +
		"xid.correctable.ppu_reset," +
		"xid.correctable.os_reboot," +
		"xid.correctable.cold_reboot"
	ppuCSVFields = ppuCSVBaseFields + "," + ppuCSVHealthFields
)

// List discovers whole PPU cards.
//
// Preferred path: ppu-smi --query-ppu=... --format=csv,noheader,nounits.
// Fallbacks: ppu-smi -L + ppu-smi -q -i <UUID>, then a single ppu-smi -q.
func (d *Discoverer) List() ([]Device, error) {
	devRoot, procRoot, sysRoot := d.paths()

	if devices, err := d.listCSV(); err == nil && len(devices) > 0 {
		d.finishDevices(devices, devRoot, procRoot, sysRoot)
		return devices, nil
	} else if err != nil {
		klog.Warningf("ppu-smi --query-ppu failed, falling back: %v", err)
	}

	if out, err := d.run("-L"); err == nil {
		if uuids := ParsePpuSmiL(out); len(uuids) > 0 {
			devices, err := d.listByUUID(uuids)
			if err == nil && len(devices) > 0 {
				d.finishDevices(devices, devRoot, procRoot, sysRoot)
				return devices, nil
			}
			klog.Warningf("per-device ppu-smi query failed, falling back to ppu-smi -q: %v", err)
		}
	}

	out, err := d.run("-q")
	if err != nil {
		return nil, err
	}
	devices, err := ParsePpuSmiQ(out)
	if err != nil {
		return nil, err
	}
	d.finishDevices(devices, devRoot, procRoot, sysRoot)
	return devices, nil
}

func (d *Discoverer) paths() (devRoot, procRoot, sysRoot string) {
	devRoot, procRoot, sysRoot = d.DevRoot, d.ProcRoot, d.SysRoot
	if devRoot == "" {
		devRoot = "/dev"
	}
	if procRoot == "" {
		procRoot = "/proc"
	}
	if sysRoot == "" {
		sysRoot = "/sys"
	}
	return devRoot, procRoot, sysRoot
}

func (d *Discoverer) listCSV() ([]Device, error) {
	out, err := d.run("--query-ppu="+ppuCSVFields, "--format=csv,noheader,nounits")
	if err != nil {
		// Older SDKs may not know the health columns. Discovery must still
		// work; health is then limited to node existence.
		out, err = d.run("--query-ppu="+ppuCSVBaseFields, "--format=csv,noheader,nounits")
	}
	if err != nil {
		return nil, err
	}
	return ParsePpuSmiCSV(out)
}

func (d *Discoverer) finishDevices(devices []Device, devRoot, procRoot, sysRoot string) {
	for i := range devices {
		device := &devices[i]
		if device.UUID == "" {
			device.UUID = device.ID
		}
		if device.ID == "" {
			device.ID = device.BDF
		}
		nodeMinor, path, nodeHealthy := resolveDeviceNode(devRoot, procRoot, device.UUID, device.Index, device.Minor)
		device.NodeMinor = nodeMinor
		device.DevPath = path
		// A driver health finding (uncorrected ECC, remap failure, reset
		// required) wins over node presence.
		device.Healthy = nodeHealthy && device.HealthIssue == ""
		if device.NUMA < 0 {
			device.NUMA = numaForBDF(sysRoot, device.BDF)
		}
	}
	// Cheap second opinion from the PCI database (AI Stack's discovery
	// path). Findings are warnings only.
	WarnCrossValidate(sysRoot, devices)
	sort.Slice(devices, func(i, j int) bool {
		if devices[i].NodeMinor != devices[j].NodeMinor {
			return devices[i].NodeMinor < devices[j].NodeMinor
		}
		return devices[i].Minor < devices[j].Minor
	})
}

func (d *Discoverer) listByUUID(uuids []string) ([]Device, error) {
	devices := make([]Device, 0, len(uuids))
	for _, uuid := range uuids {
		out, err := d.run("-q", "-i", uuid)
		if err != nil {
			klog.Warningf("ppu-smi -q -i %s failed: %v", uuid, err)
			continue
		}
		minor, bdf, numa, err := ParsePpuSmiQI(out)
		if err != nil {
			klog.Warningf("parse ppu-smi -q -i %s: %v", uuid, err)
			continue
		}
		devices = append(devices, Device{
			Index: -1,
			ID:    uuid,
			UUID:  uuid,
			BDF:   bdf,
			Minor: minor,
			NUMA:  numa,
		})
	}
	if len(devices) == 0 {
		return nil, fmt.Errorf("no queryable PPU devices")
	}
	return devices, nil
}

func (d *Discoverer) run(args ...string) (string, error) {
	ppuSmi := d.PpuSmiPath
	if ppuSmi == "" {
		ppuSmi = "ppu-smi"
	}
	cmd := exec.Command(ppuSmi, args...)
	if d.LDLibraryPath != "" {
		cmd.Env = append(os.Environ(), "LD_LIBRARY_PATH="+d.LDLibraryPath)
	}
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return string(out), fmt.Errorf("ppu-smi %s failed: %w: %s",
				strings.Join(args, " "), err, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return string(out), fmt.Errorf("ppu-smi %s failed: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

// resolveDeviceNode maps a UUID/minor to the real /dev/alixpu_ppu<N> node.
//
// ppu-smi's minor_number is the character-device minor; the node suffix is
// not guaranteed to equal it. GPUWorks observed minor-1 on real hardware, so
// both candidates are tried and the stat(2) Rdev minor is compared with the
// driver's Device Minor from /proc/driver/alixpu/ppus/*/information.
func resolveDeviceNode(devRoot, procRoot, uuid string, index, minor int) (nodeMinor int, path string, healthy bool) {
	return resolveDeviceNodeWith(devRoot, procRoot, uuid, index, minor, os.Stat)
}

func resolveDeviceNodeWith(devRoot, procRoot, uuid string, index, minor int, stat func(string) (os.FileInfo, error)) (nodeMinor int, path string, healthy bool) {
	driverMinor := -1
	if uuid != "" {
		if m, ok := lookupProcMinor(procRoot, uuid); ok {
			driverMinor = m
		}
	}

	candidates := candidateNodePaths(index, minor, driverMinor)
	if len(candidates) == 0 {
		return -1, "", false
	}

	for _, candidate := range candidates {
		candidatePath := filepath.Join(devRoot, fmt.Sprintf("alixpu_ppu%d", candidate))
		info, err := stat(candidatePath)
		if err != nil {
			continue
		}
		if driverMinor >= 0 {
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				if int(unixMinor(uint64(st.Rdev))) == driverMinor {
					return candidate, candidatePath, true
				}
			}
			continue
		}
		// No /proc mapping: trust the first existing candidate.
		return candidate, candidatePath, true
	}

	first := candidates[0]
	return first, filepath.Join(devRoot, fmt.Sprintf("alixpu_ppu%d", first)), false
}

// candidateNodePaths returns the possible node suffix values in priority
// order. GPUStack names the node after the card ordinal (index) and proves it
// with stat(2); GPUWorks observed minor-1; the T-Head docs spell it as the
// minor number. All are tried, and the stat Rdev check picks the right one.
func candidateNodePaths(index, minor, driverMinor int) []int {
	seen := make(map[int]bool)
	var out []int
	for _, candidate := range []int{index, driverMinor, driverMinor - 1, minor, minor - 1} {
		if candidate < 0 || seen[candidate] {
			continue
		}
		seen[candidate] = true
		out = append(out, candidate)
	}
	return out
}

// lookupProcMinor reads /proc/driver/alixpu/ppus/*/information and returns
// the driver Device Minor for uuid.
func lookupProcMinor(procRoot, uuid string) (int, bool) {
	files, err := filepath.Glob(filepath.Join(procRoot, "driver/alixpu/ppus/*/information"))
	if err != nil {
		return 0, false
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		fields := ParsePPUProcInfo(string(data))
		if fields["uuid"] != uuid {
			continue
		}
		minor, err := strconv.Atoi(fields["minor"])
		if err != nil || minor < 0 {
			continue
		}
		return minor, true
	}
	return 0, false
}

// ParsePPUProcInfo parses the UUID / Device Minor fields of
// /proc/driver/alixpu/ppus/*/information.
func ParsePPUProcInfo(out string) map[string]string {
	fields := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])
		switch key {
		case "PPU UUID":
			fields["uuid"] = value
		case "Device Minor":
			fields["minor"] = value
		}
	}
	return fields
}

// unixMinor decodes the minor part of a Linux dev_t.
func unixMinor(dev uint64) uint64 {
	return (dev & 0xff) | ((dev >> 12) & 0xffffff00)
}

// numaForBDF reads the NUMA node of a PCI BDF from sysfs.
func numaForBDF(sysRoot, bdf string) int {
	bdf = NormalizeBDF(bdf)
	if bdf == "" {
		return -1
	}
	data, err := os.ReadFile(filepath.Join(sysRoot, "bus/pci/devices", bdf, "numa_node"))
	if err != nil {
		return -1
	}
	node, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || node < 0 {
		return -1
	}
	return node
}

// NormalizeBDF rewrites a PCI BDF to the sysfs spelling
// (4-digit domain, lowercase).
func NormalizeBDF(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	parts := strings.Split(value, ":")
	if len(parts) != 3 {
		return value
	}
	domain, err := strconv.ParseUint(parts[0], 16, 32)
	if err != nil {
		return value
	}
	bus, err := strconv.ParseUint(parts[1], 16, 8)
	if err != nil {
		return value
	}
	deviceFunction := strings.Split(parts[2], ".")
	if len(deviceFunction) != 2 {
		return value
	}
	if _, err := strconv.ParseUint(deviceFunction[0], 16, 8); err != nil {
		return value
	}
	if _, err := strconv.ParseUint(deviceFunction[1], 16, 8); err != nil {
		return value
	}
	return fmt.Sprintf("%04x:%02x:%s", domain, bus, parts[2])
}

// ParsePpuSmiCSV parses ppu-smi --query-ppu=... --format=csv,noheader,nounits
// output. When ppu-smi emits a header line anyway (observed on the M890P
// AI Stack host, where selective queries also omit columns such as
// minor_number), rows are mapped by column name; otherwise the legacy
// positional layout applies.
func ParsePpuSmiCSV(out string) ([]Device, error) {
	reader := csv.NewReader(strings.NewReader(out))
	reader.TrimLeadingSpace = true
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 && csvHeaderColumns(rows[0]) != nil {
		return parsePpuSmiCSVHeader(rows)
	}
	return parsePpuSmiCSVPositional(rows)
}

// csvHeaderColumns returns the normalized column names when the row is a
// ppu-smi header (e.g. "name, uuid, index, pci.bus_id, memory.total [MiB]"),
// else nil. Units like " [MiB]" are stripped; names are lowercased.
func csvHeaderColumns(row []string) []string {
	cols := make([]string, len(row))
	matched := false
	for i, cell := range row {
		name := strings.ToLower(strings.TrimSpace(cell))
		if idx := strings.IndexByte(name, '['); idx > 0 {
			name = strings.TrimSpace(name[:idx])
		}
		cols[i] = name
		if csvColumnIndex(name) >= 0 || ppuCSVHealthName(name) {
			matched = true
		}
	}
	if !matched {
		return nil
	}
	return cols
}

// csvColumnIndex returns the legacy positional index of a known column name,
// or -1 when unknown.
func csvColumnIndex(name string) int {
	switch name {
	case "index":
		return 0
	case "name":
		return 1
	case "architecture":
		return 2
	case "uuid":
		return 3
	case "minor_number":
		return 4
	case "pci.bus_id":
		return 5
	}
	return -1
}

// ppuCSVHealthName reports whether a header name is one of the best-effort
// health columns.
func ppuCSVHealthName(name string) bool {
	switch name {
	case "ecc.errors.uncorrected.volatile.dram",
		"ecc.errors.uncorrected.aggregate.dram",
		"retired_pages.pending",
		"remapped_rows.failure",
		"xid.correctable.ppu_reset",
		"xid.correctable.os_reboot",
		"xid.correctable.cold_reboot":
		return true
	}
	return false
}

// parsePpuSmiCSVHeader maps rows by column name. Unknown columns (units,
// vendor extras) are ignored, and absent columns keep their zero values
// (Minor -1 so node resolution does not trust a phantom 0).
func parsePpuSmiCSVHeader(rows [][]string) ([]Device, error) {
	columns := csvHeaderColumns(rows[0])
	devices := make([]Device, 0, len(rows)-1)
	for _, fields := range rows[1:] {
		device := Device{Minor: -1, NUMA: -1}
		health := make(map[string]string)
		for i, name := range columns {
			if i >= len(fields) {
				break
			}
			value := strings.TrimSpace(fields[i])
			switch {
			case csvColumnIndex(name) == 0 && name == "index":
				if v, err := strconv.Atoi(value); err == nil {
					device.Index = v
				}
			case name == "name":
				device.Name = value
			case name == "architecture":
				device.Arch = value
			case name == "uuid":
				device.UUID = value
				device.ID = value
			case name == "minor_number":
				if v, err := strconv.Atoi(value); err == nil {
					device.Minor = v
				}
			case name == "pci.bus_id":
				device.BDF = NormalizeBDF(value)
			case ppuCSVHealthName(name):
				health[name] = value
			}
		}
		if device.UUID == "" && device.BDF == "" {
			continue
		}
		if device.ID == "" {
			device.ID = device.BDF
		}
		if device.UUID == "" {
			device.UUID = device.ID
		}
		device.HealthIssue = parsePPUHealthIssueColumns(health)
		devices = append(devices, device)
	}
	if len(devices) == 0 {
		return nil, fmt.Errorf("no PPU devices in ppu-smi --query-ppu output")
	}
	return devices, nil
}

// parsePPUHealthIssueColumns applies the same severe-health rules as the
// positional parser, driven by named columns.
func parsePPUHealthIssueColumns(health map[string]string) string {
	if ppuCount(health["ecc.errors.uncorrected.volatile.dram"]) > 0 {
		return "uncorrected ECC (volatile)=" + health["ecc.errors.uncorrected.volatile.dram"]
	}
	if ppuTrue(health["remapped_rows.failure"]) {
		return "remapped_rows.failure=" + health["remapped_rows.failure"]
	}
	for _, name := range []string{
		"xid.correctable.ppu_reset",
		"xid.correctable.os_reboot",
		"xid.correctable.cold_reboot",
	} {
		if ppuSignalPresent(health[name]) {
			return name + "=" + health[name]
		}
	}
	return ""
}

func parsePpuSmiCSVPositional(rows [][]string) ([]Device, error) {
	devices := make([]Device, 0, len(rows))
	for _, fields := range rows {
		if len(fields) < 6 {
			continue
		}
		index := -1
		if v, err := strconv.Atoi(strings.TrimSpace(fields[0])); err == nil {
			index = v
		}
		minor, _ := strconv.Atoi(strings.TrimSpace(fields[4]))
		uuid := strings.TrimSpace(fields[3])
		bdf := NormalizeBDF(fields[5])
		device := Device{
			Index: index,
			Name:  strings.TrimSpace(fields[1]),
			Arch:  strings.TrimSpace(fields[2]),
			ID:    uuid,
			UUID:  uuid,
			BDF:   bdf,
			Minor: minor,
			NUMA:  -1,
		}
		if len(fields) > 6 {
			device.HealthIssue = parsePPUHealthIssue(fields[6:])
		}
		if device.ID == "" {
			device.ID = bdf
		}
		devices = append(devices, device)
	}
	if len(devices) == 0 {
		return nil, fmt.Errorf("no PPU devices in ppu-smi --query-ppu output")
	}
	return devices, nil
}

// parsePPUHealthIssue maps the severe health columns of ppu-smi's CSV query
// to a human-readable issue. Historical counters (aggregate ECC, retired
// pages, replaced rows) are deliberately not treated as unhealthy; only
// errors since the last reset and a failed repair stop allocation, matching
// GPUWorks' and GPUStack's approach.
//
// Column order: volatile uncorrected ECC, aggregate uncorrected ECC,
// retired_pages.pending, remapped_rows.failure, XID ppu_reset,
// XID os_reboot, XID cold_reboot.
func parsePPUHealthIssue(fields []string) string {
	if len(fields) < 7 {
		return ""
	}
	if ppuCount(fields[0]) > 0 {
		return "uncorrected ECC (volatile)=" + fields[0]
	}
	if ppuTrue(fields[3]) {
		return "remapped_rows.failure=" + fields[3]
	}
	for i, name := range []string{
		"xid.correctable.ppu_reset",
		"xid.correctable.os_reboot",
		"xid.correctable.cold_reboot",
	} {
		if ppuSignalPresent(fields[4+i]) {
			return name + "=" + fields[4+i]
		}
	}
	return ""
}

func ppuCount(value string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func ppuTrue(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "yes", "true", "1", "failure", "failed":
		return true
	default:
		return false
	}
}

func ppuSignalPresent(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	return value != "" && value != "0" && value != "no" && value != "n/a" && value != "[n/a]"
}

// ParsePpuSmiL extracts UUIDs from ppu-smi -L output.
func ParsePpuSmiL(out string) []string {
	var uuids []string
	for _, line := range strings.Split(out, "\n") {
		if m := reList.FindStringSubmatch(line); m != nil {
			uuids = append(uuids, m[3])
		}
	}
	return uuids
}

// ParsePpuSmiQI extracts Minor Number, PCI BDF and NUMA ID from
// ppu-smi -q -i <UUID> output.
func ParsePpuSmiQI(out string) (minor int, bdf string, numa int, err error) {
	minor = -1
	numa = -1
	for _, line := range strings.Split(out, "\n") {
		if minor < 0 {
			if m := reMinor.FindStringSubmatch(line); m != nil {
				if v, convErr := strconv.Atoi(m[1]); convErr == nil {
					minor = v
				}
				continue
			}
		}
		if bdf == "" {
			if m := rePCI.FindStringSubmatch(line); m != nil {
				bdf = NormalizeBDF(m[1])
				continue
			}
		}
		if numa < 0 {
			if m := reNUMA.FindStringSubmatch(line); m != nil {
				if v, convErr := strconv.Atoi(m[1]); convErr == nil {
					numa = v
				}
			}
		}
	}
	if minor < 0 {
		return 0, "", -1, fmt.Errorf("no Minor Number in ppu-smi -q output")
	}
	return minor, bdf, numa, nil
}

// ParsePpuSmiQ parses the device blocks of a single ppu-smi -q output.
func ParsePpuSmiQ(out string) ([]Device, error) {
	var (
		devices []Device
		current *Device
	)

	flush := func() {
		if current != nil {
			devices = append(devices, *current)
			current = nil
		}
	}

	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		line := scanner.Text()

		if m := reDeviceStart.FindStringSubmatch(line); m != nil {
			flush()
			current = &Device{Index: -1, BDF: NormalizeBDF(m[1]), Minor: -1, NUMA: -1}
			continue
		}
		if current == nil {
			continue
		}

		if m := reUUID.FindStringSubmatch(line); m != nil {
			current.UUID = m[1]
			current.ID = m[1]
			continue
		}
		if m := reMinor.FindStringSubmatch(line); m != nil {
			if v, err := strconv.Atoi(m[1]); err == nil {
				current.Minor = v
			}
			continue
		}
		if m := reNUMA.FindStringSubmatch(line); m != nil {
			if v, err := strconv.Atoi(m[1]); err == nil {
				current.NUMA = v
			}
		}
	}
	flush()

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(devices) == 0 {
		return nil, fmt.Errorf("no PPU device blocks found in ppu-smi -q output")
	}

	for i := range devices {
		if devices[i].ID == "" {
			devices[i].ID = devices[i].BDF
		}
		if devices[i].Minor < 0 {
			return nil, fmt.Errorf("device %s has no Minor Number", devices[i].BDF)
		}
	}

	sort.Slice(devices, func(i, j int) bool {
		return devices[i].Minor < devices[j].Minor
	})
	return devices, nil
}
