# CubeStack integration: ACK PoC first, native fallback

This plugin is the **fallback** for CubeStack. The installer must try the ACK
image first and switch to this repository only when the ACK path fails.

## Source switch

```bash
T_HEAD_PPU_PLUGIN_SOURCE="${T_HEAD_PPU_PLUGIN_SOURCE:-ack}"   # ack | native
T_HEAD_PPU_ACK_IMAGE="${T_HEAD_PPU_ACK_IMAGE:-registry-cn-wulanchabu.ack.aliyuncs.com/acs/ppu-device-plugin:v1.4.0-8a13b6d4-topology-aliyun}"
T_HEAD_PPU_NATIVE_IMAGE="${T_HEAD_PPU_NATIVE_IMAGE:-harbor.isuanova.com/suanova/t-head-ppu-device-plugin:v0.1.0}"
```

The installer must not run both sources on the same node. Both report the
`alibabacloud.com/ppu` resource family; duplicate registration causes
conflicting allocation. When switching:

1. delete the previous DaemonSet/RBAC;
2. wait until the device plugin sockets/resources are gone;
3. install the other source.

## Stage 1: ACK image PoC (default)

What the installer supplies:

- KMD on the host, matching the image's bundled `libuki`/`libhgml` ABI;
- `/dev/alixpu*` and `/proc/driver/alixpu`;
- `/var/lib/kubelet/device-plugins`;
- RBAC for the plugin's Kubernetes API use;
- optional `/var/run/cdi` if CDI is enabled;
- node label (`feature.node.kubernetes.io/pci-1ded.present=true` or an
  installer-managed label).

Start with the default flags (no `--enable-cdi`, no `--enable-topology`) and
verify whole-card allocation. Only then test CDI/topology/slices.

Failure criteria for switching to native:

- `failed to initialize NVML: Driver Not Loaded` after KMD is verified;
- repeated ioctl/ABI errors from `libuki`;
- the plugin cannot enumerate or allocate whole cards;
- the ACK DaemonSet/RBAC cannot be reconstructed reliably for the target
  cluster.

## Stage 2: native fallback

This repository's plugin:

- whole-card only;
- `alibabacloud.com/ppu`;
- no `lj-runtime`, xdm, RuntimeClass or kubelet 10255;
- device-node resolution by `index` / driver minor / minor-1 with `stat(2)`
  verification;
- best-effort severe health from `ppu-smi --query-ppu` CSV;
- NFD PCI label or installer-managed fallback label.

It is intentionally smaller than GPUStack's operator: no `.shared`, `.sliced`,
`.partitioned` families, no Kueue credits, no MIG, no HGGC slicing shim.

## Installer module layout

Suggested modules (numbers depend on the current tree):

```text
deployments/scripts/modules/03_addon/
├── 15_t_head_ppu_runtime.sh
│     KMD + SAIL SDK + kernel headers + device-node verification
│     + node labels (NFD PCI label and/or installer fallback)
├── 16_t_head_ppu_device_plugin.sh
│     T_HEAD_PPU_PLUGIN_SOURCE=ack|native
│     push image, apply vendored manifests, wait, verify
└── 24_verify_t_head_ppu.sh
      pods, registration, allocatable, smoke pod
```

`16` must clean up the other source before installing, and should record
`record_installed_component t_head_ppu`.

## Offline assets

```text
deployments/offline-files/t-head-ppu/
├── README.md
├── ack-ppu-device-plugin_v1.4.0-8a13b6d4-topology-aliyun.tar
├── t-head-ppu-device-plugin_v0.1.0.tar
├── ppu-driver-<version>-<kernel>.run
├── ppu_sail_sdk_<version>.run
└── linux-headers-<kernel>.deb
```

`images.manifest` group: `t-head-ppu`.

Vendored manifests:

```text
deployments/cubestack-addon/t-head-ppu/
├── ack/       # ACK PoC DS/RBAC
└── native/    # this repository's vendored deploy/
```

## Verification

```bash
kubectl get ds -n kube-system | grep -i ppu
kubectl describe node <ppu-node> | grep alibabacloud.com/ppu
kubectl get node <ppu-node> -o json | jq \
  '.status.allocatable | with_entries(select(.key|contains("alibabacloud.com")))'
kubectl apply -f <smoke-pod.yaml>
kubectl logs ppu-smoke
```

Expected:

- exactly one PPU device plugin DaemonSet;
- `alibabacloud.com/ppu: <card count>` (or ACK slice resources, if enabled);
- smoke pod sees only the allocated card.

## Rollback

```bash
kubectl delete -f deployments/cubestack-addon/t-head-ppu/<source>/
# switch T_HEAD_PPU_PLUGIN_SOURCE
# re-run: deploy-cluster.sh --steps t_head_ppu
```

Do not delete the KMD or SAIL SDK during a plugin-source switch.
