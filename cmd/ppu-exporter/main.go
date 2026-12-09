// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/suanova/t-head-ppu-device-plugin/pkg/exporter"
	"github.com/suanova/t-head-ppu-device-plugin/pkg/ppu"
	"k8s.io/klog/v2"
)

var version = "dev"

func main() {
	var (
		listen             = flag.String("listen", "0.0.0.0:9400", "HTTP listen address for /metrics")
		metricsConfig      = flag.String("metrics-config", "", "metrics whitelist CSV (DCGM field format); empty uses the built-in ppu-metrics.csv")
		ppuSmiPath         = flag.String("ppu-smi", "ppu-smi", "path to the ppu-smi binary")
		devRoot            = flag.String("dev-root", "/dev", "device node root directory")
		procRoot           = flag.String("proc-root", "/proc", "host proc root directory")
		sysRoot            = flag.String("sys-root", "/sys", "host sys root directory")
		ldLibraryPath      = flag.String("ld-library-path", "", "LD_LIBRARY_PATH used when invoking ppu-smi")
		kubernetes         = flag.Bool("kubernetes", false, "add pod/namespace/container labels via the kubelet pod-resources API")
		resourceName       = flag.String("resource-name", "alibabacloud.com/ppu", "resource name for pod mapping")
		podResourcesSocket = flag.String("pod-resources-socket", "/var/lib/kubelet/pod-resources/kubelet.sock", "kubelet pod-resources socket")
		nodeName           = flag.String("node-name", os.Getenv("NODE_NAME"), "node name (Hostname label; defaults to the OS hostname)")
	)
	klog.InitFlags(nil)
	flag.Parse()

	whitelist := exporter.DefaultWhitelist
	if *metricsConfig != "" {
		data, err := os.ReadFile(*metricsConfig)
		if err != nil {
			klog.Fatalf("read --metrics-config: %v", err)
		}
		whitelist = string(data)
	}
	defs, err := exporter.ParseWhitelist(whitelist)
	if err != nil {
		klog.Fatalf("invalid metrics whitelist: %v", err)
	}
	if err := exporter.ValidateWhitelist(defs); err != nil {
		klog.Fatalf("invalid metrics whitelist: %v", err)
	}

	hostname := *nodeName
	if hostname == "" {
		if osHostname, err := os.Hostname(); err == nil {
			hostname = osHostname
		}
	}

	discoverer := &ppu.Discoverer{
		PpuSmiPath:    *ppuSmiPath,
		DevRoot:       *devRoot,
		ProcRoot:      *procRoot,
		SysRoot:       *sysRoot,
		LDLibraryPath: *ldLibraryPath,
	}

	var pods exporter.PodLister
	if *kubernetes {
		pods = exporter.NewKubeletPodLister(*podResourcesSocket, *resourceName, 5*time.Second)
		klog.Infof("pod mapping enabled: resource=%s socket=%s", *resourceName, *podResourcesSocket)
	}

	collector := exporter.NewCollector(defs, discoverer, ppuSmiRunner(*ppuSmiPath, *ldLibraryPath), hostname, pods)
	prometheus.MustRegister(collector)

	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "ok")
	})

	klog.Infof("PPU exporter %s listening on %s (metrics=%d families, node=%s)",
		version, *listen, len(defs), hostname)
	if err := http.ListenAndServe(*listen, mux); err != nil {
		klog.Fatalf("http server: %v", err)
	}
}

// ppuSmiRunner returns the Runner the collector uses for its metric queries.
func ppuSmiRunner(ppuSmiPath, ldLibraryPath string) exporter.Runner {
	return func(args ...string) ([]byte, error) {
		cmd := exec.Command(ppuSmiPath, args...)
		if ldLibraryPath != "" {
			cmd.Env = append(os.Environ(), "LD_LIBRARY_PATH="+ldLibraryPath)
		}
		out, err := cmd.Output()
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				return out, fmt.Errorf("ppu-smi %s failed: %w: %s",
					strings.Join(args, " "), err, strings.TrimSpace(string(exitErr.Stderr)))
			}
			return out, fmt.Errorf("ppu-smi %s failed: %w", strings.Join(args, " "), err)
		}
		return out, nil
	}
}
