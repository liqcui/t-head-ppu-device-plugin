// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"fmt"
	"strings"
)

// MetricDef is one entry of the DCGM-exporter style field whitelist:
// "DCGM FIELD, Prometheus metric type, help message".
type MetricDef struct {
	Field string
	Type  string // gauge | counter | label
	Help  string
}

// ParseWhitelist parses the three-column whitelist CSV used by DCGM-exporter
// and AI Stack's pg-metrics.csv. Lines starting with '#' are comments; type
// "label" entries are kept for compatibility (they have no ppu-smi source and
// are skipped when expanding metrics).
func ParseWhitelist(content string) ([]MetricDef, error) {
	var defs []MetricDef
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 2 {
			return nil, fmt.Errorf("malformed whitelist line %q: expected FIELD, type, help", line)
		}
		field := strings.TrimSpace(parts[0])
		typ := strings.ToLower(strings.TrimSpace(parts[1]))
		help := strings.TrimSpace(strings.Join(parts[2:], ","))
		switch typ {
		case "gauge", "counter", "label":
		default:
			return nil, fmt.Errorf("malformed whitelist line %q: unknown type %q", line, typ)
		}
		if field == "" {
			return nil, fmt.Errorf("malformed whitelist line %q: empty field", line)
		}
		defs = append(defs, MetricDef{Field: field, Type: typ, Help: help})
	}
	if len(defs) == 0 {
		return nil, fmt.Errorf("no metrics in whitelist")
	}
	return defs, nil
}
