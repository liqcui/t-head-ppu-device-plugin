# AI Stack (Alibaba) PPU Node — Reference Notes

Source: jump host `10.29.1.201` (mgmt-001) → `10.29.1.83` (m890-003), inspected 2026-12-07.
Node: Alibaba Cloud Linux V3 Pro, `/etc/aistack-os-release`, RPM `aioController-2.18.0`,
`aio-monitor-2.18.0`, `aiSynapse-2.18.0`, `vanilla-apes-2.16.0`. 8× ZW-M890P PPU
(vendor `0x1ded`, class `0x0302`, driver `alipci`, KMD device nodes `/dev/alixpu*`).
This node is **not Kubernetes-managed** — AI Stack runs containers directly via
containerd/nerdctl ("runD"), so there is **no kubelet device-plugin on this host**.
The device-plugin-equivalent functionality is split across `aioController` +
`ppu_runtime.py` + VFIO/runD; the kubelet-style DP API is only in the ACK product.

> Note (2026-12-09): the raw file tree copied from the host under
> `reference/aistack/` has been deleted after the actionable items were ported
> into this repository (discovery cross-validation, CSV parsing fixtures in
> `pkg/ppu/testdata`, and the exporter design in `pkg/exporter`). Binary/reD
> artifacts could not be redistributed (proprietary `libhgml` link) and remain
> re-fetchable from the source node. This document is the surviving analysis.

What the host tree contained:

```
ppu_runtime.py      # 2468 lines, the core "device manager" (aioController scripts)
gid_wrapper.sh      # RoCE v2 GID resolution wrapper (NCCL)
mapping_file*.json  # PromQL templates per vendor (pg/klx/ascend/dcu)
configure_rund_icn.py  # deprecated wrapper -> ppu_runtime.py
gpu_exporter.service       # exporter systemd unit
pg-metrics.csv         # DCGM-compatible field whitelist (MonitorV2)
run.sh                 # monitor stack bootstrap
config.yml / prometheus.yml / rules/
pg-exporter-live-snapshot.prom           # live /metrics snapshot (port 9410)
ppu-smi-query-sample.csv                 # ppu-smi selective CSV query output
```

## 1. PPU exporter (pg-exporter) — what is worth borrowing

`pg-exporter` is a **DCGM-exporter fork/rebuild** (Go, embeds k8s client-go) linked
against a **PG/HGML shim**: `libhgml.so` (vendor ML library, HGML = "Hanguang ML",
implements the NVML API surface over the T-Head PPU, incl. `hgmlPpu10/15*` GPM/ICN
paths) + `libdcgm.so.3.0.25` + `libnvidia-ml.so.1` stub. It is deployed two ways:

1. host systemd unit `gpu_exporter.service`: `pg-exporter -a 127.0.0.1:9410 -f pg-metrics.csv`
   (localhost + basic-auth via `config.yml` in the aio-monitor variant; scraped by
   platform Prometheus over 127.0.0.1 through gotty/aioChannel tunneling).
2. runD package `aio-gpu-exporter-pg-2.1.0` (`package.toml` stage=PreStart,
   `start.sh` uses its own bundled loader: `runtime/ld-linux-x86-64.so.2
   --library-path runtime:lib pg-exporter`) — self-contained glibc+libs so the
   exporter does not depend on host glibc version.

### Metric design (the interesting part)

- Metrics keep **DCGM names** (`DCGM_FI_DEV_GPU_UTIL`, `DCGM_FI_DEV_FB_USED`,
  `DCGM_FI_PROF_SM_ACTIVE`, ...). One binary serves NVIDIA (real DCGM), DCU, KGX,
  Ascend, Bingleng(Biren) PPU — dashboards and PromQL are vendor-agnostic.
- The **field whitelist is a CSV file** (`pg-metrics.csv`: `FIELD, type, help`),
  exactly DCGM-exporter's format. Comments document every field; label fields
  (`DCGM_FI_DRIVER_VERSION, label, ...`) become labels on all other metrics.
- Live labels: `gpu`, `UUID`, `device="ppu0..7"`, `modelName="ZW-M890P"`,
  `Hostname`, `DCGM_FI_DRIVER_VERSION`. Platform PromQL (mapping_file.json)
  strips volatile labels with `avg without (Hostname, DCGM_FI_DRIVER_VERSION)`.
- Exported set on PPU (from live snapshot, 200 series / 25 families × 8 GPUs):
  clocks (SM/mem), temps (GPU/mem), power, PCIe TX/RX (legacy + PROF bytes/s),
  util (GPU/memcopy/enc/dec), FB free/used, XID errors, NVLink bandwidth total,
  vGPU license status, remapped rows (correctable/uncorrectable/failure),
  PROF: SM_ACTIVE, DRAM_ACTIVE, NVLINK_TX/RX_BYTES, PCIE_TX/RX_BYTES.
- Aggregation layer (`mapping_file.json`) defines `aio_gpu_*` PromQL templates with
  `%gputarget%`/`%upjob%` placeholders and `avg_over_time(...[53s:])` windows —
  the platform never touches raw metric names.

### Borrowed into this repository

1. Adopt the DCGM-exporter **CSV field-config model** so users can add/remove
   metrics without recompiling; ship `ppu-metrics.csv` default. → `pkg/exporter`
2. Keep **DCGM-compatible metric names** for the common families so existing
   Grafana dashboards (DCGM dashboards) work with PPU data; add
   `modelName`/`device` labels like theirs. → `pkg/exporter`
3. One ppu-smi CSV call per scrape (their libhgml is the C source of truth;
   our code uses the same CSV interface). Plus a per-pod mapping collector
   (ListAndWatch → pod<->device) via the kubelet pod-resources API — the
   capability AI Stack only gets in the ACK product. → `--kubernetes`

Not applicable here: bundling libc+libs (our binary is CGO_ENABLED=0 static);
TLS/basic-auth (`config.yml`) is future work.

## 2. ppu_runtime.py — the "device plugin + more" on bare runD nodes

Canonical CLI (`aioController/scripts/ppu_runtime.py`):
`status | topology [generate] | migrate --to {vfio,host} --devices BDF,... |
icn plan|apply|reset --partitions 'BDF,BDF|BDF,BDF'`.

Design points worth borrowing:

- **Discovery by sysfs**, not ppu-smi: vendor `0x1ded` + class prefix `0x0302`
  from `/sys/bus/pci/devices/*/`{vendor,class} → BDF list. → cross-validation
  borrowed into `pkg/ppu/discover.go` (warn on mismatch, do not veto).
- **IOMMU-group integrity invariants** before any driver migration:
  `assert_complete_iommu_groups` (must take all PPUs in a group),
  `assert_partitions_do_not_split_iommu_groups` (a group must not straddle
  host/VFIO roles). Relevant only for VFIO pass-through — future work.
- **Transaction semantics**: snapshot drivers + services + state files → stop
  `aioController`+`gpu_exporter` → mutate → verify → publish state file →
  restore services; any failure rolls back drivers/masks/state; on crash the
  state file is kept absent so the system fails closed. `operation_lock` via
  `/run/lock/aistack-ppu-runtime.lock`, signal-interruption guard.
- **Occupancy check before mutation**: `fuser` on each `/dev/alixpu*` node →
  map PID → container (via `ctr -n k8s.io containers list` + `nerdctl inspect`)
  → refuse migration if a container holds the device; wait loop with timeout.
- **ICN (interconnect) partitioning**: reads topology via `ppudbg --topo_read`,
  programs per-device ICN masks (`ppudbg --micnop iso ...`), register
  `0xbe382`, verifies masks after programming, publishes only runD/VFIO
  partitions upward. Equivalent of MIG-like partitioning but at the ICN level.
- States published to `/usr/bin/aioController/icn-topology.json` (+ lock,
  durable rename). `status` renders a BDF/driver/IOMMU/role/holders table
  (what our `ppu-smi`-based health check shows, but with holders).

## 3. gid_wrapper.sh — container entrypoint for RoCE v2 NCCL

Borrowed idea if we ever wire RDMA multi-rail for PPU pods: entrypoint wrapper
that, inside the container netns, polls sysfs for `hnet*` GID entries filtered
to RoCE v2 + IPv4-mapped, resolves GID index per rail, enforces cross-rail
consistency (NCCL_IB_GID_INDEX is a single value applied to all NCCL_IB_HCA),
narrows to first rail on inconsistency, caps tracks via HN_MAX_NCCL_TRACKS,
respects pre-set user env, fail-fast on missing sysfs. Original command passed
via `__HN_ORIG_CMD` env + `exec bash -c` to preserve PID-1 signal semantics.

## 4. AI Stack container-side device injection (equivalent of device plugin)

No kubelet DP on runD nodes. aioController's Go binary (`aistack` module,
deps `gitlab.alibaba-inc.com/aistack.io/{accelerator, runtimex,
aistack-biren-adapter, aistack-klx-adapter, ascend-common, dcu-dcgm, nerdctl/v2}`)
does the equivalent: per-vendor **adapter** modules (one per accelerator family)
decide device nodes + env, then `nerdctl run` injects:
- devices: `/dev/alixpu`, `/dev/alixpu_ctl`, `/dev/alixpu_ppu<N>` (matches our
  plugin's Allocate list; `/dev/alixpu_sep` exists on host but is not injected);
- vGPU: `tools/vgpu/{apg,nvidia}/libvgpu.so` LD_PRELOADed for fractional cards;
- env: `PPU_VISIBLE_DEVICES`-style vars (adapter-specific), NCCL via gid_wrapper;
- capability nodes `/dev/alixpu-caps/alixpu-cap{1,2}` and IMEX channels
  `/dev/alixpu-caps-imex-channels/channel0` exist on host (nvlink-style peer
  mem channels) — not injected by default.

Per-vendor **adapter library** pattern (accelerator + *-adapter repos) is the
same shape as our `pkg/ppu` discovery module; the takeaway is keeping vendor
logic in one adapter package with a small interface (discover / allocate /
health / metrics hints), not spread over the DP server.

Borrowed into this repository: `--allocate-env KEY=VALUE` (repeatable) with
`{INDICES}`/`{UUIDS}` placeholders, default off — the adapter-injection shape
without guessing adapter-specific values.

## 5. Monitoring stack wiring

- `run.sh` bootstraps node_exporter (127.0.0.1:19101, basic-auth config.yml),
  gpu_exporter, pushgateway, prometheus — all bound to localhost; scraping is
  done by the platform via aio channel, not a node-local Prometheus. Rules:
  `rules/node-cpu.rules.yml` records `cluster:node_cpu_usage:ratio2m`.
- Alerting/mapping JSONs are per-vendor templates with `%gputarget%`
  substitution — a clean way to keep PromQL out of code.
- systemd unit is trivial (`DCU_EXPORTER_LISTEN=9410` env, Restart=always,
  logs appended under /var/log/gpu_exporter/).

Not borrowed: the monitor bootstrap is platform plumbing, not plugin scope.

## 6. Not applicable / traps

- pg-exporter links a proprietary `libhgml.so` (not redistributable); we cannot
  reuse the binary — only the interface/metric design.
- Their exporter labels lack a per-pod mapping (no k8s pod labels on this node
  because it is not k8s; ACK's ppu-device-plugin adds pod/pod-namespace labels
  via the DP API+collector). → covered by our `--kubernetes` pod-mapping.
- `ppu-smi` v1.29 supports selective CSV queries incl. health fields
  (`ecc.errors.*`, `remapped_rows.*`, `xid.correctable.*`, throttle reasons,
  fabric state, addressing_mode HMM/ATS) — same list we already use in
  pkg/ppu/discover.go; the CSV sample is saved for regression tests. →
  `pkg/ppu/testdata/ppu-smi-query-sample.csv`, and the live snapshot copy at
  `pkg/exporter/testdata/pg-exporter-live-snapshot.prom`.
