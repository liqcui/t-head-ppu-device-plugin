// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/suanova/t-head-ppu-device-plugin/pkg/deviceplugin"
	"github.com/suanova/t-head-ppu-device-plugin/pkg/ppu"
	"k8s.io/klog/v2"
)

var version = "dev"

func main() {
	var (
		resourceName     = flag.String("resource-name", "alibabacloud.com/ppu", "Kubernetes extended resource name")
		pluginName       = flag.String("plugin-name", "ppu-device-plugin", "device plugin name (socket file base)")
		devicePluginPath = flag.String("device-plugin-path", "/var/lib/kubelet/device-plugins", "kubelet device plugin directory")
		ppuSmiPath       = flag.String("ppu-smi", "ppu-smi", "path to the ppu-smi binary")
		devRoot          = flag.String("dev-root", "/dev", "device node root directory")
		procRoot         = flag.String("proc-root", "/proc", "host proc root directory")
		sysRoot          = flag.String("sys-root", "/sys", "host sys root directory")
		ldLibraryPath    = flag.String("ld-library-path", "", "LD_LIBRARY_PATH used when invoking ppu-smi")
		rescanInterval   = flag.Duration("rescan-interval", 30*time.Second, "device rescan interval")
		allocateEnv      = flag.String("allocate-env", "", "env injected into allocated containers KEY=VALUE (repeatable, {INDICES}/{UUIDS} placeholders; comma-separated)")
		nodeName         = flag.String("node-name", os.Getenv("NODE_NAME"), "node name (used for logging)")
	)
	klog.InitFlags(nil)
	flag.Parse()

	if *resourceName == "" {
		klog.Fatal("--resource-name must not be empty")
	}
	if *devicePluginPath == "" {
		klog.Fatal("--device-plugin-path must not be empty")
	}
	envSpecs, err := deviceplugin.ParseEnvSpecs(splitAllocateEnv(*allocateEnv))
	if err != nil {
		klog.Fatalf("invalid --allocate-env: %v", err)
	}

	discoverer := &ppu.Discoverer{
		PpuSmiPath:    *ppuSmiPath,
		DevRoot:       *devRoot,
		ProcRoot:      *procRoot,
		SysRoot:       *sysRoot,
		LDLibraryPath: *ldLibraryPath,
	}

	srv := deviceplugin.NewServer(deviceplugin.Config{
		ResourceName:     *resourceName,
		PluginName:       *pluginName,
		DevicePluginPath: *devicePluginPath,
		Discoverer:       discoverer,
		RescanInterval:   *rescanInterval,
		NodeName:         *nodeName,
		EnvSpecs:         envSpecs,
	})

	if err := srv.Start(); err != nil {
		klog.Fatalf("failed to start device plugin: %v", err)
	}
	klog.Infof("PPU device plugin %s started: resource=%s node=%s", version, *resourceName, *nodeName)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigCh
	klog.Infof("received signal %s, shutting down", sig)
	if err := srv.Stop(); err != nil {
		klog.Errorf("stop failed: %v", err)
	}
}

// splitAllocateEnv splits a comma-separated --allocate-env value while
// ignoring commas inside the KEY=VALUE pairs' surrounding whitespace.
func splitAllocateEnv(v string) []string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(v, ",") {
		if strings.TrimSpace(part) != "" {
			out = append(out, strings.TrimSpace(part))
		}
	}
	return out
}
