# Design notes

## Goal

Expose whole T-Head Zhenwu PPU cards as `alibabacloud.com/ppu` so existing
AIStack/ACK-style manifests and the official `t-head/ppu-scheduler-action` keep
working when the ACK device plugin image cannot be used.

## Non-goals (v0.1)

- MIG (M890/M890P does not support hardware MIG).
- vGPU, TDM, compute/memory slicing.
- ICN/topology-aware scheduling.
- CDI.
- KMD or SAIL SDK installation.
## Discovery

The preferred path is the CSV query used by GPUWorks:

1. `ppu-smi --query-ppu=index,name,architecture,uuid,minor_number,pci.bus_id
   --format=csv,noheader,nounits` gives the card list.
2. `/proc/driver/alixpu/ppus/*/information` gives the driver's `Device Minor`
   for each UUID.
3. `/sys/bus/pci/devices/<BDF>/numa_node` gives the NUMA ID.

If `--query-ppu` is unsupported, the plugin falls back to
`ppu-smi -L` + `ppu-smi -q -i <UUID>`, then to the device blocks of a single
`ppu-smi -q`.

The plugin does not use the enumeration index as the device ID. Enumeration can
change after a reboot or a `ppu-smi drain -d`; UUID/BDF are stable.

### Device node resolution

`ppu-smi`'s `minor_number` is the character-device minor, while the
`/dev/alixpu_ppu<N>` suffix is not guaranteed to equal it. Three conventions
exist in the wild:

- GPUStack names the node after the card ordinal (index) and verifies it with
  stat(2);
- GPUWorks observed `Device Minor - 1`;
- the T-Head docs spell it as the minor number.

The plugin therefore tries, in order:

```text
index -> driver minor -> driver minor-1 -> ppu-smi minor -> ppu-smi minor-1
```

For each candidate it `stat(2)`s the node and compares the Rdev minor with
`Device Minor` from `/proc/driver/alixpu/ppus/*/information`. A candidate that
does not prove the driver minor is skipped; if `/proc` has no mapping, the
first existing candidate is used.

This survives VFIO renumbering and different KMD/SDK spellings.

### Health

The CSV query includes best-effort health columns. Severe findings mark the
card unhealthy:

- volatile uncorrected ECC > 0;
- `remapped_rows.failure` is yes/failure;
- XID `ppu_reset`, `os_reboot` or `cold_reboot` is present.

Historical counters (aggregate ECC, retired pages, replaced rows) do not mark a
card unhealthy. If the SDK rejects the health columns, discovery retries with
the base columns and health is limited to node existence.

If a card reports a NUMA ID, it is filled into
`pluginapi.Device.TopologyInfo.Nodes` so kubelet TopologyManager can use it.
ICN topology is not expressible through the device plugin API and is out of
scope for v0.1.

### sysfs cross-validation

Borrowed from AI Stack's `ppu_runtime.py`, which discovers PPUs from sysfs
alone (vendor `0x1ded`, class prefix `0x0302`). After every discovery the
plugin cross-checks the ppu-smi list against the PCI database:

- a listed BDF whose sysfs vendor/class disagrees is a warning;
- a sysfs PPU BDF missing from the list is a warning ("missed by ppu-smi").

Findings never veto discovery — ppu-smi stays the source of truth; sysfs is a
cheap second opinion that catches stale output and hot-unplugged cards.

If the SDK output format changes, update `pkg/ppu/discover.go` and its fixtures
in `pkg/ppu/discover_test.go`. The real M890P selective-query output (with
header line and unit suffixes) is kept in `pkg/ppu/testdata/` for regression
tests.

## Allocation

For each requested card:

```text
/dev/alixpu
/dev/alixpu_ctl
/dev/alixpu_ppu<minor>
```

The plugin stats the nodes again at Allocate time so a card removed or drained
after ListAndWatch is not mounted into a new container.

`DeviceSpec` entries are used, not CDI. This requires no containerd CDI
configuration.

### Env injection

AI Stack's per-vendor adapters inject `PPU_VISIBLE_DEVICES`-style variables so
in-container runtimes select the right card. This plugin supports the same
shape with `--allocate-env KEY=VALUE` (repeatable):

- `{INDICES}` → comma-joined enumeration indices of the allocated cards
  (fallbacks: device-node suffix, then ppu-smi minor);
- `{UUIDS}` → comma-joined UUIDs of the allocated cards.

Nothing is injected by default: the exact variable names the SAIL SDK honors
could not be confirmed from the reference (the adapter sources are not
redistributable), and a wrong guess could break otherwise-working jobs. Verify
the expected variable against the SDK before enabling.

## PPU metrics exporter

`cmd/ppu-exporter` is an optional standalone component with its own container
image (`Dockerfile.exporter`, `deploy/ppu-exporter-daemonset.yaml`). It
borrows AI Stack's exporter design (ANALYSIS.md §1) while replacing the
proprietary `libhgml.so` link with ppu-smi CSV queries:

- **DCGM-compatible metric names** (`DCGM_FI_DEV_*`) so DCGM Grafana
  dashboards and the platform PromQL templates work unchanged;
- **field whitelist CSV** in the exact DCGM-exporter three-column format
  (`FIELD, type, help`), embedded as `pkg/exporter/ppu-metrics.csv` and
  overridable with `--metrics-config`; unknown `DCGM_FI_*` aliases fail at
  startup (typo protection), non-DCGM names export raw ppu-smi columns;
- **one ppu-smi call per scrape** (plus the identity list for device-node
  labels); when the health columns are rejected the query retries with the
  base fields, mirroring the plugin's discovery;
- **pg-exporter label set**: `gpu`, `UUID`, `device` (`ppu<N>` from the same
  stat(2) node resolution), `modelName`, `hostname`;
- **pod mapping** (`--kubernetes`) through the kubelet pod-resources API adds
  `namespace`/`pod`/`container` labels — the capability AI Stack only gets in
  the ACK product; a 5s TTL cache backs off to the last-good mapping when
  kubelet is unreachable, so scrapes never hang;
- `ppu_exporter_up` reports scrape success.

Families without a ppu-smi v1.29 source (PROF_*, NVLink, PCIe throughput,
vGPU license, memory temperature, enc/dec utilization) stay commented out in
the default whitelist for future SDKs. TLS/basic-auth (their `config.yml`) is
future work.

## Health and rescan

The plugin runs the discovery every `--rescan-interval` (default 30s). A card
whose device node disappears or whose CSV health shows a severe finding is
reported as unhealthy. Kernel drain state is reflected by the device
disappearing from `ppu-smi`; a discovered card reappears after
`ppu-smi drain -d`.

v0.1 does not call `ppu-smi drain` or `ppu-smi -r` itself; it only observes and
reports. GPUStack-style automatic reset/reclaim is out of scope.

## Why not reuse LJ-RuntimeKit

LJ-RuntimeKit requires the closed-source Lingjun Runtime layer:

- `/run/amp/eKitC/xdm/sockets/`
- `/usr/local/harp/kitC/xpu-container-runtime`
- containerd `lj-runtime` handler and a RuntimeClass
- kubelet read-only port 10255

A standalone KMD installation does not provide any of these. The LJ plugin
would wait forever for xdm. This plugin intentionally depends only on KMD,
`/dev/alixpu*`, and the host SAIL SDK's `ppu-smi`.

## Why not reuse the ACK image as the long-term solution

The ACK image is an ACK-managed, proprietary component. It is useful as a PoC
because it bundles the PPU user-space libraries, but:

- it is not documented or supported for self-managed clusters;
- its bundled `libuki`/`libhgml` must match the host KMD ABI;
- its DaemonSet/RBAC manifests are not public;
- topology/slicing may depend on ACK's scheduler and annotations.

This plugin is the transparent, minimal fallback.

## Future work

- MIG for 810/810E/610/610E (not M890/M890P).
- Optional CDI mode.
- Node annotations for NUMA/BDF/ICN topology.
- Topology-aware scheduling integration.
- Health probing beyond device-node existence.
- VFIO pass-through mode with AI Stack's IOMMU-group integrity invariants
  (`assert_complete_iommu_groups`,
  `assert_partitions_do_not_split_iommu_groups`) and its transaction
  semantics (snapshot → stop services → mutate → verify → publish, fail
  closed on crash) plus occupancy checks via `fuser` before any mutation.
- Exporter TLS/basic-auth (AI Stack's `config.yml` model) and an
  aggregation-layer PromQL template file (`mapping_file.json`-style) so
  platforms never touch raw metric names.
- ICN partition reporting once `ppudbg` semantics are documented.
