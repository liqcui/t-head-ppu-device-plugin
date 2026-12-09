// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"fmt"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/suanova/t-head-ppu-device-plugin/pkg/ppu"
)

// Runner executes ppu-smi with the given arguments.
type Runner func(args ...string) ([]byte, error)

// IdentityProvider supplies the discovered devices (device-node resolution,
// health, minors). *ppu.Discoverer implements it.
type IdentityProvider interface {
	List() ([]ppu.Device, error)
}

// Metrics query field groups. The health fields are best-effort: SDKs that
// do not know them reject the whole query, so the collector retries with the
// base fields (same strategy as the device plugin's discovery).
const (
	metricsQueryBaseFields = "uuid,index,name,pci.bus_id," +
		"memory.total,memory.used,utilization.ppu,temperature.ppu,power.draw," +
		"clocks.current.cu,clocks.current.memory"
	metricsQueryHealthFields = "ecc.errors.uncorrected.volatile.dram," +
		"ecc.errors.uncorrected.aggregate.dram,retired_pages.pending," +
		"remapped_rows.failure,remapped_rows.uncorrectable,remapped_rows.correctable," +
		"xid.correctable.ppu_reset,xid.correctable.os_reboot,xid.correctable.cold_reboot"

	upMetric = "ppu_exporter_up"
)

// Collector implements prometheus.Collector: one ppu-smi CSV call per scrape.
type Collector struct {
	defs []MetricDef

	identities IdentityProvider
	run        Runner
	hostname   string
	pods       *PodCache // nil when pod mapping is disabled

	mu sync.Mutex
}

// NewCollector builds a collector. pods may be nil (no k8s labels); a
// non-nil PodLister is wrapped in a short TTL cache so scrapes do not hammer
// the kubelet socket.
func NewCollector(defs []MetricDef, identities IdentityProvider, run Runner, hostname string, pods PodLister) *Collector {
	c := &Collector{
		defs:       defs,
		identities: identities,
		run:        run,
		hostname:   hostname,
	}
	if pods != nil {
		c.pods = NewPodCache(pods, 5*time.Second)
	}
	return c
}

// Describe sends one descriptor per whitelist family plus the up metric.
func (c *Collector) Describe(ch chan<- *prometheus.Desc) {
	for _, def := range c.defs {
		ch <- prometheus.NewDesc(def.Field, def.Help, c.labelNames(), nil)
	}
	ch <- prometheus.NewDesc(upMetric,
		"Whether the last ppu-smi scrape succeeded.", []string{"hostname"}, nil)
}

// labelNames is the pg-exporter label set (gpu, UUID, device, modelName,
// Hostname) plus pod labels when the mapping is enabled.
func (c *Collector) labelNames() []string {
	names := []string{"gpu", "UUID", "device", "modelName", "hostname"}
	if c.pods != nil {
		names = append(names, "namespace", "pod", "container")
	}
	return names
}

// Collect runs one scrape. Errors are reported via ppu_exporter_up, never by
// panicking (prometheus.Collector contract).
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	defer c.mu.Unlock()

	upMetricDesc := prometheus.NewDesc(upMetric,
		"Whether the last ppu-smi scrape succeeded.", []string{"hostname"}, nil)

	rows, err := c.scrape()
	if err != nil {
		ch <- prometheus.MustNewConstMetric(upMetricDesc, prometheus.GaugeValue, 0, c.hostname)
		return
	}
	ch <- prometheus.MustNewConstMetric(upMetricDesc, prometheus.GaugeValue, 1, c.hostname)

	byUUID := map[string]ppu.Device{}
	if c.identities != nil {
		if devices, err := c.identities.List(); err == nil {
			for _, d := range devices {
				byUUID[d.UUID] = d
			}
		}
	}
	podMapping := map[string]PodInfo{}
	if c.pods != nil {
		podMapping = c.pods.Get()
	}

	helps := make(map[string]string, len(c.defs))
	for _, def := range c.defs {
		helps[def.Field] = def.Help
	}
	for _, row := range rows {
		labels := c.rowLabels(row, byUUID, podMapping)
		for _, sample := range ExpandMetrics(c.defs, row) {
			desc := prometheus.NewDesc(sample.Field, helps[sample.Field], c.labelNames(), nil)
			ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, sample.Value, labels...)
		}
	}
}

// rowLabels builds the label values for one device row.
func (c *Collector) rowLabels(row *MetricsRow, byUUID map[string]ppu.Device, pods map[string]PodInfo) []string {
	index := fmt.Sprintf("%d", row.Index)
	device := fmt.Sprintf("ppu%d", row.Index)
	model := row.Model
	if d, ok := byUUID[row.UUID]; ok {
		if d.Index >= 0 {
			index = fmt.Sprintf("%d", d.Index)
		}
		if d.NodeMinor >= 0 {
			device = fmt.Sprintf("ppu%d", d.NodeMinor)
		}
		if d.Name != "" {
			model = d.Name
		}
	}
	values := []string{index, row.UUID, device, model, c.hostname}
	if c.pods != nil {
		info := pods[row.UUID]
		values = append(values, info.Namespace, info.Pod, info.Container)
	}
	return values
}

// scrape queries ppu-smi once; when the health columns are rejected the query
// is retried without them.
func (c *Collector) scrape() ([]*MetricsRow, error) {
	out, err := c.run("--query-ppu="+metricsQueryBaseFields+","+metricsQueryHealthFields,
		"--format=csv,noheader,nounits")
	if err != nil {
		out, err = c.run("--query-ppu="+metricsQueryBaseFields, "--format=csv,noheader,nounits")
		if err != nil {
			return nil, err
		}
	}
	return ParseMetricsRows(string(out))
}
