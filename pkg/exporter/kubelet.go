// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	v1alpha1 "k8s.io/kubelet/pkg/apis/podresources/v1alpha1"
)

// kubeletPodLister maps device IDs to pods via the kubelet pod-resources API
// (the per-pod metric labels AI Stack only gets in the ACK product).
type kubeletPodLister struct {
	socketPath   string
	resourceName string
	timeout      time.Duration
}

// NewKubeletPodLister builds a PodLister against the kubelet pod-resources
// socket, restricted to one resource name.
func NewKubeletPodLister(socketPath, resourceName string, timeout time.Duration) PodLister {
	return &kubeletPodLister{
		socketPath:   socketPath,
		resourceName: resourceName,
		timeout:      timeout,
	}
}

// List dials the kubelet socket and returns deviceID → pod for the
// configured resource. The dial is per-call so kubelet restarts recover on
// their own.
func (k *kubeletPodLister) List() (map[string]PodInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), k.timeout)
	defer cancel()

	conn, err := grpc.NewClient(
		"unix://"+k.socketPath,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return nil, fmt.Errorf("pod-resources dial: %w", err)
	}
	defer conn.Close()

	resp, err := v1alpha1.NewPodResourcesListerClient(conn).List(ctx, &v1alpha1.ListPodResourcesRequest{})
	if err != nil {
		return nil, fmt.Errorf("pod-resources list: %w", err)
	}

	mapping := make(map[string]PodInfo)
	for _, pod := range resp.GetPodResources() {
		for _, container := range pod.GetContainers() {
			for _, device := range container.GetDevices() {
				if device.GetResourceName() != k.resourceName {
					continue
				}
				for _, id := range device.GetDeviceIds() {
					mapping[id] = PodInfo{
						Namespace: pod.GetNamespace(),
						Pod:       pod.GetName(),
						Container: container.GetName(),
					}
				}
			}
		}
	}
	return mapping, nil
}
