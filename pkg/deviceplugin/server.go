// SPDX-License-Identifier: Apache-2.0

package deviceplugin

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/suanova/t-head-ppu-device-plugin/pkg/ppu"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"k8s.io/klog/v2"
	pluginapi "k8s.io/kubelet/pkg/apis/deviceplugin/v1beta1"
)

// Config holds the device plugin configuration.
type Config struct {
	ResourceName     string
	PluginName       string
	DevicePluginPath string
	Discoverer       *ppu.Discoverer
	RescanInterval   time.Duration
	NodeName         string
	// EnvSpecs are optional --allocate-env templates injected into every
	// allocated container (parsed by ParseEnvSpecs; empty disables).
	EnvSpecs []EnvSpec
}

// Server implements the kubelet device plugin gRPC service.
type Server struct {
	pluginapi.UnimplementedDevicePluginServer

	cfg Config

	socketPath    string
	kubeletSocket string

	mu      sync.RWMutex
	devices []ppu.Device

	grpcServer *grpc.Server
	stopCh     chan struct{}
	stopOnce   sync.Once

	// statFunc is indirected for tests; production uses os.Stat.
	statFunc func(string) (os.FileInfo, error)
}

// NewServer creates a device plugin server.
func NewServer(cfg Config) *Server {
	if cfg.RescanInterval <= 0 {
		cfg.RescanInterval = 30 * time.Second
	}
	return &Server{
		cfg:           cfg,
		socketPath:    filepath.Join(cfg.DevicePluginPath, cfg.PluginName+".sock"),
		kubeletSocket: filepath.Join(cfg.DevicePluginPath, "kubelet.sock"),
		stopCh:        make(chan struct{}),
		statFunc:      os.Stat,
	}
}

// Start serves the device plugin and registers it with kubelet.
func (s *Server) Start() error {
	if devices, err := s.cfg.Discoverer.List(); err != nil {
		klog.Warningf("initial device discovery failed (will retry): %v", err)
	} else {
		s.setDevices(devices)
		klog.Infof("discovered %d PPU device(s): %s", len(devices), deviceSummary(devices))
	}

	_ = os.Remove(s.socketPath)
	listener, err := net.Listen("unix", s.socketPath)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.socketPath, err)
	}

	s.grpcServer = grpc.NewServer()
	pluginapi.RegisterDevicePluginServer(s.grpcServer, s)
	go func() {
		if err := s.grpcServer.Serve(listener); err != nil {
			klog.Errorf("gRPC server stopped: %v", err)
		}
	}()

	if err := s.register(); err != nil {
		s.grpcServer.Stop()
		_ = os.Remove(s.socketPath)
		return fmt.Errorf("register with kubelet: %w", err)
	}
	klog.Infof("registered %s with kubelet (socket=%s)", s.cfg.ResourceName, s.socketPath)
	return nil
}

// Stop stops the gRPC server and removes the socket.
func (s *Server) Stop() error {
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	if s.grpcServer != nil {
		s.grpcServer.Stop()
	}
	if err := os.Remove(s.socketPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s *Server) register() error {
	var lastErr error
	for attempt := 1; attempt <= 30; attempt++ {
		if err := s.registerOnce(); err == nil {
			return nil
		} else {
			lastErr = err
			klog.Warningf("kubelet registration attempt %d/30 failed: %v", attempt, err)
		}
		select {
		case <-s.stopCh:
			return fmt.Errorf("stopped before kubelet registration succeeded: %w", lastErr)
		case <-time.After(5 * time.Second):
		}
	}
	return fmt.Errorf("kubelet registration failed after 30 attempts: %w", lastErr)
}

func (s *Server) registerOnce() error {
	conn, err := grpc.NewClient(
		"unix://"+s.kubeletSocket,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return err
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err = pluginapi.NewRegistrationClient(conn).Register(ctx, &pluginapi.RegisterRequest{
		Version:      pluginapi.Version,
		Endpoint:     filepath.Base(s.socketPath),
		ResourceName: s.cfg.ResourceName,
	})
	return err
}

func (s *Server) setDevices(devices []ppu.Device) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices = append([]ppu.Device(nil), devices...)
}

func (s *Server) snapshot() []ppu.Device {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]ppu.Device(nil), s.devices...)
}

func (s *Server) pluginDevices() []*pluginapi.Device {
	devices := s.snapshot()
	out := make([]*pluginapi.Device, 0, len(devices))
	for _, d := range devices {
		health := pluginapi.Healthy
		if !d.Healthy {
			health = pluginapi.Unhealthy
		}
		device := &pluginapi.Device{ID: d.ID, Health: health}
		if d.NUMA >= 0 {
			device.Topology = &pluginapi.TopologyInfo{
				Nodes: []*pluginapi.NUMANode{{ID: int64(d.NUMA)}},
			}
		}
		out = append(out, device)
	}
	return out
}

// GetDevicePluginOptions reports that this plugin has no special options.
func (s *Server) GetDevicePluginOptions(context.Context, *pluginapi.Empty) (*pluginapi.DevicePluginOptions, error) {
	return &pluginapi.DevicePluginOptions{
		PreStartRequired:                false,
		GetPreferredAllocationAvailable: false,
	}, nil
}

// ListAndWatch sends the current device list and periodic rescans.
func (s *Server) ListAndWatch(_ *pluginapi.Empty, stream grpc.ServerStreamingServer[pluginapi.ListAndWatchResponse]) error {
	if err := stream.Send(&pluginapi.ListAndWatchResponse{Devices: s.pluginDevices()}); err != nil {
		return err
	}

	ticker := time.NewTicker(s.cfg.RescanInterval)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return nil
		case <-ticker.C:
			devices, err := s.cfg.Discoverer.List()
			if err != nil {
				klog.Warningf("device rescan failed: %v", err)
				continue
			}
			s.setDevices(devices)
			if err := stream.Send(&pluginapi.ListAndWatchResponse{Devices: s.pluginDevices()}); err != nil {
				return err
			}
		}
	}
}

// Allocate mounts the requested card and the common PPU control nodes.
func (s *Server) Allocate(_ context.Context, req *pluginapi.AllocateRequest) (*pluginapi.AllocateResponse, error) {
	byID := make(map[string]ppu.Device)
	for _, d := range s.snapshot() {
		byID[d.ID] = d
	}

	devRoot := s.cfg.Discoverer.DevRoot
	if devRoot == "" {
		devRoot = "/dev"
	}

	resp := &pluginapi.AllocateResponse{}
	for _, containerReq := range req.ContainerRequests {
		containerResp := &pluginapi.ContainerAllocateResponse{}
		if len(containerReq.DevicesIds) == 0 {
			resp.ContainerResponses = append(resp.ContainerResponses, containerResp)
			continue
		}

		seen := make(map[string]bool)
		addSpec := func(hostPath, containerPath string) {
			if seen[containerPath] {
				return
			}
			seen[containerPath] = true
			containerResp.Devices = append(containerResp.Devices, &pluginapi.DeviceSpec{
				HostPath:      hostPath,
				ContainerPath: containerPath,
				Permissions:   "rw",
			})
		}

		allocated := make([]ppu.Device, 0, len(containerReq.DevicesIds))
		for _, id := range containerReq.DevicesIds {
			device, ok := byID[id]
			if !ok {
				return nil, fmt.Errorf("unknown PPU device %q", id)
			}
			if !device.Healthy {
				return nil, fmt.Errorf("PPU device %s is unhealthy", id)
			}
			if _, err := s.statFunc(device.DevPath); err != nil {
				return nil, fmt.Errorf("PPU device node %s is unavailable: %w", device.DevPath, err)
			}

			// /dev/alixpu and /dev/alixpu_ctl are required by ppu-smi and
			// the PPU user-space API. Add them once per container.
			for _, name := range []string{"alixpu", "alixpu_ctl"} {
				hostPath := filepath.Join(devRoot, name)
				if _, err := s.statFunc(hostPath); err != nil {
					return nil, fmt.Errorf("required PPU device node %s is unavailable: %w", hostPath, err)
				}
				addSpec(hostPath, "/dev/"+name)
			}
			addSpec(device.DevPath, "/dev/"+filepath.Base(device.DevPath))
			allocated = append(allocated, device)
		}

		// Optional --allocate-env injection (default: none).
		containerResp.Envs = expandEnvSpecs(s.cfg.EnvSpecs, sortDevicesForEnv(allocated))

		resp.ContainerResponses = append(resp.ContainerResponses, containerResp)
	}
	return resp, nil
}

// GetPreferredAllocation is not implemented in v0.1.
func (s *Server) GetPreferredAllocation(context.Context, *pluginapi.PreferredAllocationRequest) (*pluginapi.PreferredAllocationResponse, error) {
	return &pluginapi.PreferredAllocationResponse{}, nil
}

// PreStartContainer is not needed for this plugin.
func (s *Server) PreStartContainer(context.Context, *pluginapi.PreStartContainerRequest) (*pluginapi.PreStartContainerResponse, error) {
	return &pluginapi.PreStartContainerResponse{}, nil
}

func deviceSummary(devices []ppu.Device) string {
	parts := make([]string, 0, len(devices))
	for _, d := range devices {
		parts = append(parts, fmt.Sprintf(
			"%s(minor=%d,node=%d,bdf=%s,healthy=%t,health_issue=%q)",
			d.ID, d.Minor, d.NodeMinor, d.BDF, d.Healthy, d.HealthIssue,
		))
	}
	return strings.Join(parts, ", ")
}
