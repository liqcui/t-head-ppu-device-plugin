// SPDX-License-Identifier: Apache-2.0

package ppu

// Device describes one whole PPU card exposed to Kubernetes.
//
// ID is the PPU UUID (preferred) or the PCI BDF when the UUID is unavailable.
// Minor is the ppu-smi minor_number (the character-device minor). NodeMinor
// is the suffix actually used by /dev/alixpu_ppu<NodeMinor>; GPUWorks observed
// it as Minor-1 on real hardware, so it is resolved by stat(2), not assumed.
type Device struct {
	Index       int
	Name        string
	Arch        string
	ID          string
	UUID        string
	BDF         string
	Minor       int
	NodeMinor   int
	NUMA        int
	DevPath     string
	Healthy     bool
	HealthIssue string
}
