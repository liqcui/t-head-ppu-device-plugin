// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	v1alpha1 "k8s.io/kubelet/pkg/apis/podresources/v1alpha1"
)

// fakePodResourcesServer serves a canned ListPodResources response.
type fakePodResourcesServer struct {
	v1alpha1.UnimplementedPodResourcesListerServer
}

func (f *fakePodResourcesServer) List(context.Context, *v1alpha1.ListPodResourcesRequest) (*v1alpha1.ListPodResourcesResponse, error) {
	return &v1alpha1.ListPodResourcesResponse{
		PodResources: []*v1alpha1.PodResources{
			{
				Name:      "train-0",
				Namespace: "ai",
				Containers: []*v1alpha1.ContainerResources{{
					Name: "main",
					Devices: []*v1alpha1.ContainerDevices{{
						ResourceName: "alibabacloud.com/ppu",
						DeviceIds:    []string{"GPU-a", "GPU-a2"},
					}},
				}},
			},
			{
				Name:      "other-1",
				Namespace: "default",
				Containers: []*v1alpha1.ContainerResources{{
					Name: "c",
					Devices: []*v1alpha1.ContainerDevices{{
						ResourceName: "nvidia.com/gpu",
						DeviceIds:    []string{"GPU-b"},
					}},
				}},
			},
		},
	}, nil
}

// TestKubeletPodLister spins a fake pod-resources gRPC server on a unix
// socket and checks that only the configured resource's devices are mapped.
func TestKubeletPodLister(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "kubelet.sock")
	lis, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	v1alpha1.RegisterPodResourcesListerServer(srv, &fakePodResourcesServer{})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	lister := NewKubeletPodLister(socket, "alibabacloud.com/ppu", 5*time.Second)
	mapping, err := lister.List()
	if err != nil {
		t.Fatalf("List error: %v", err)
	}
	want := map[string]PodInfo{
		"GPU-a":  {Namespace: "ai", Pod: "train-0", Container: "main"},
		"GPU-a2": {Namespace: "ai", Pod: "train-0", Container: "main"},
	}
	if len(mapping) != len(want) {
		t.Fatalf("mapping = %+v, want %+v", mapping, want)
	}
	for id, info := range want {
		if mapping[id] != info {
			t.Errorf("mapping[%s] = %+v, want %+v", id, mapping[id], info)
		}
	}
	if _, ok := mapping["GPU-b"]; ok {
		t.Error("device from another resource must not be mapped")
	}
}

// TestKubeletPodListerUnavailable degrades to an error (the cache layer
// handles it), not a hang.
func TestKubeletPodListerUnavailable(t *testing.T) {
	lister := NewKubeletPodLister(filepath.Join(t.TempDir(), "missing.sock"),
		"alibabacloud.com/ppu", 300*time.Millisecond)
	if _, err := lister.List(); err == nil {
		t.Fatal("expected error for missing socket")
	}
}
