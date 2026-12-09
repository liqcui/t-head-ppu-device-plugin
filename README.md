# T-Head PPU Device Plugin

A minimal Kubernetes Device Plugin for T-Head Zhenwu PPU cards, used as the
fallback for CubeStack clusters when the ACK `ppu-device-plugin` image cannot
be used. The repository also ships a **PPU metrics exporter**
(`ppu-exporter`) with DCGM-compatible metric names.

> Status: **v0.1 PoC / fallback**, not an official T-Head or Alibaba Cloud
> component. It only exposes whole cards (no MIG, no topology, no slicing).

## Scope

- Resource name: `alibabacloud.com/ppu` (same as the ACK plugin and the
  official `t-head/ppu-scheduler-action`, so existing manifests keep working).
- Device model: whole cards only.
- M890/M890P/M530: supported as whole cards. M890/M890P/M530 do **not** support
  hardware MIG. MIG is only available on 810/810E/610/610E and is out of scope
  for v0.1.
- No RuntimeClass, no `lj-runtime`, no xdm, no kubelet read-only port 10255.
- The plugin does **not** install the KMD. The kernel driver must already be
  loaded on the host.

## How it works

```text
kubelet <--gRPC--> ppu-device-plugin (DaemonSet)
                      |
                      +-- ppu-smi --query-ppu=... --format=csv  (primary)
                      +-- ppu-smi -L + ppu-smi -q -i <UUID>      (fallback)
                      +-- ppu-smi -q                             (last fallback)
                      +-- /proc/driver/alixpu/ppus/*/information
                      |     -> UUID + Device Minor
                      +-- /dev/alixpu_ppu<index|minor|minor-1>
                            -> stat(2) Rdev check
                      |
                      +-- Allocate -> /dev/alixpu
                                     /dev/alixpu_ctl
                                     /dev/alixpu_ppu<N>
```

Device ID is the PPU UUID (or PCI BDF when the UUID is unavailable). The
`ppu-smi` `minor_number` and the `/dev/alixpu_ppu<N>` suffix are **not assumed
to be equal**. GPUStack names the node after the card ordinal (index) and
proves it with stat(2); GPUWorks observed `minor-1`; the T-Head docs spell it
as the minor number. The plugin tries all of them:

```text
index -> driver minor -> driver minor-1 -> ppu-smi minor -> ppu-smi minor-1
```

and verifies the character-device Rdev with `stat(2)` against the driver's
`Device Minor` from `/proc/driver/alixpu/ppus/*/information`. This is the same
anti-VFIO-renumbering approach GPUStack/GPUWorks use.

The card's NUMA ID is read from sysfs (`/sys/bus/pci/devices/<BDF>/numa_node`)
and reported through `TopologyInfo.Nodes` when available. The CSV query also
reads best-effort health columns (volatile uncorrected ECC, remapped-row
failure, XID reset/reboot/power-cycle); a severe finding marks the card
unhealthy so kubelet stops allocating it. If the SDK does not support those
columns, the plugin falls back to the base query and node-existence health.
Discovery is additionally cross-checked against the sysfs PCI database
(vendor `0x1ded` + class `0x0302`, the AI Stack discovery path); mismatches
are warnings only. `/dev/alixpu_sep` is intentionally **not** injected: the
official docs list it but do not define its semantics.

### Optional env injection (`--allocate-env`)

`Allocate` can inject environment variables into every allocated container,
the way AI Stack's per-vendor adapters do:

```yaml
args:
  - --allocate-env=PPU_VISIBLE_DEVICES={INDICES}
  - --allocate-env=PPU_DEVICE_UUIDS={UUIDS}
```

`{INDICES}` expands to the comma-joined enumeration indices of the allocated
cards (falling back to the device-node suffix, then the minor) and `{UUIDS}`
to their UUIDs. The flag is repeatable; when unset nothing is injected.

## PPU metrics exporter

`ppu-exporter` (`cmd/ppu-exporter`) is an optional companion DaemonSet that
exports DCGM-compatible metrics (`DCGM_FI_DEV_FB_USED`, `DCGM_FI_DEV_GPU_UTIL`,
...) scraped from `ppu-smi` once per Prometheus scrape, so existing DCGM
Grafana dashboards work with PPU data. Metric families are configured by a
DCGM-exporter-style whitelist CSV (`pkg/exporter/ppu-metrics.csv`, embedded by
default, overridable with `--metrics-config`) — the same model AI Stack's
`pg-metrics.csv` uses.

- Labels mirror pg-exporter: `gpu`, `UUID`, `device`, `modelName`,
  `hostname`, plus `namespace`/`pod`/`container` when `--kubernetes` is set
  (pod mapping through the kubelet pod-resources API; degrades gracefully
  when kubelet is unreachable).
- `ppu_exporter_up` reports scrape success; failed scrapes never hang.
- Deploy with `kubectl apply -f deploy/ppu-exporter-daemonset.yaml` and
  build/push with `make build-exporter docker-exporter push-exporter`.

## Scheduling

This plugin only exposes `alibabacloud.com/ppu`; it does not provide a
scheduler. Whole-card Pods can use the default Kubernetes scheduler. For
multi-node gang scheduling, use the official `ppu-scheduler`
(scheduler-plugins PodGroup) or Volcano, matching the official
`t-head/ppu-scheduler-action`.

```yaml
resources:
  limits:
    alibabacloud.com/ppu: "8"
```

For the official action's per-card CPU/memory defaults, set the node label:

```bash
kubectl label node <node> board-type=ZW-M890P --overwrite
```

## Prerequisites

On every PPU node:

1. KMD installed and loaded: `ppu-smi -L` works.
2. Device nodes exist: `/dev/alixpu`, `/dev/alixpu_ctl`,
   `/dev/alixpu_ppu<N>`.
3. T-Head SAIL SDK installed (for `ppu-smi` and its libraries). The default
   path is `/usr/local/PPU_SDK`.
4. Node labeled so the DaemonSet only runs on PPU nodes. The DaemonSet accepts
   either the NFD PCI-presence label (GPUStack convention) or a fallback label:

   ```bash
   # Recommended: NFD labels the host automatically when NFD is installed.
   #   feature.node.kubernetes.io/pci-1ded.present=true
   # Fallback if NFD is not available:
   kubectl label node <node> ppu.example.com/device=true --overwrite
   ```

   For compatibility with the official `t-head/ppu-scheduler-action`, also set
   the official board label:

   ```bash
   kubectl label node <node> board-type=ZW-M890P --overwrite
   ```

   The official action uses `board-type` to pick per-card CPU/memory defaults
   (`ZW-M890P` = 31 cores / 256Gi per card; `OAM-810E` = 11 cores / 112Gi).

The plugin image only contains the Go binary. It reads `ppu-smi` and its
libraries from the host through the `/usr/local/PPU_SDK` mount. This avoids
packaging a large vendor SDK image and keeps the plugin image small.

## Build

```bash
make tidy      # go mod tidy (requires the Go toolchain)
make test
make build
make docker    # IMAGE_REGISTRY / IMAGE_NAME / VERSION can be overridden
make push
```

Default image:

```text
harbor.isuanova.com/suanova/t-head-ppu-device-plugin:v0.1.0
```

## Deploy

```bash
# 1. Adjust the image and the PPU SDK path in deploy/daemonset.yaml if needed.
# 2. Label PPU nodes (NFD does this automatically when installed).
kubectl label node <node> ppu.example.com/device=true --overwrite
# 3. Deploy.
kubectl apply -f deploy/daemonset.yaml
kubectl -n kube-system rollout status ds/ppu-device-plugin
```

## Verify

```bash
# Plugin logs: expect discovered devices and a kubelet registration message.
kubectl -n kube-system logs ds/ppu-device-plugin

# Node resources.
kubectl describe node <node> | grep alibabacloud.com/ppu
kubectl get node <node> -o json | jq \
  '.status.allocatable | with_entries(select(.key|contains("alibabacloud.com")))'

# Smoke pod.
kubectl apply -f deploy/pod-smoke.yaml
kubectl logs ppu-smoke
# Expect ppu-smi -L to show only the allocated card.
```

## Limitations

- Whole-card allocation only.
- No MIG (M890/M890P has no hardware MIG; MIG is only on 810/810E/610/610E).
- No GPUStack-style resource families (`.shared`, `.sliced`, `.partitioned`) and
  no Kueue credit accounting.
- No logical-slicing shim (GPUStack's `libvppu`/HGGC quota); a card is never
  split among Pods.
- No topology-aware scheduling or ICN affinity beyond NUMA reporting.
- No CDI; devices are injected with `DeviceSpec` entries.
- No `/dev/alixpu_sep` injection (undocumented semantics).
- Health is best-effort: node existence plus severe CSV findings (volatile
  uncorrected ECC, remapped-row failure, XID reset/reboot/power-cycle). Full
  GPUStack-style grading, recheck commands and automatic reset are not
  implemented.
- No KMD/SDK installation; use the CubeStack `t_head_ppu_runtime` module for
  that.
- `ppu-smi --query-ppu`, `-L`, `-q` and `/proc/driver/alixpu` formats are based
  on the T-Head SAIL SDK. If a different SDK version changes them, update
  `pkg/ppu/discover.go` and its test fixtures.

## CubeStack integration priority

CubeStackInstaller uses an explicit two-stage strategy:

```text
T_HEAD_PPU_PLUGIN_SOURCE=ack      # default: ACK image PoC
T_HEAD_PPU_PLUGIN_SOURCE=native   # fallback: this repository
```

| Stage | Source | Scope |
|---|---|---|
| 1 | ACK `ack-ppu-device-plugin:v1.4.0-8a13b6d4-topology-aliyun` | Preferred PoC; richer ACK resource model; needs KMD ABI validation |
| 2 | `t-head-ppu-device-plugin` | Fallback when the ACK PoC fails; whole-card only; transparent and small |

Do not run both on the same node: both report `alibabacloud.com/ppu`, causing
duplicate/conflicting allocation. The installer should switch the source
explicitly and clean up the previous DaemonSet before installing the other.

The installer-side design is in
[`docs/cubestack-integration.md`](docs/cubestack-integration.md).

## Relation to the ACK image

The ACK image is the first choice:

```text
registry-cn-wulanchabu.ack.aliyuncs.com/acs/ppu-device-plugin:v1.4.0-8a13b6d4-topology-aliyun
```

Use this repository only if that PoC fails (KMD ABI mismatch, unsupported
manifest, etc.).

## Offline packaging

In CubeStackInstaller, the image and host artifacts belong to the
`t-head-ppu` group:

```text
deployments/offline-files/t-head-ppu/
├── README.md
├── t-head-ppu-device-plugin_v0.1.0.tar
├── ppu-driver-<version>-<kernel>.run
├── ppu_sail_sdk_<version>.run
└── linux-headers-<kernel>.deb
```

Vendor the manifests from `deploy/` into
`deployments/cubestack-addon/t-head-ppu/` at release time.

## Repository layout

```text
cmd/ppu-device-plugin/   # device plugin main
cmd/ppu-exporter/        # metrics exporter main
pkg/ppu/                 # ppu-smi discovery and parsing
pkg/deviceplugin/        # device plugin gRPC server
pkg/exporter/            # metrics exporter (DCGM-compatible whitelist model)
deploy/                  # DaemonSets (plugin + exporter) and smoke pod
docs/design.md           # design notes
docs/aistack-analysis.md # notes distilled from the AI Stack reference node
```

## License

Apache-2.0. Replace `LICENSE` with your organization's approved license text
before publishing if required.
