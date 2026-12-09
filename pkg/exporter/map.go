// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"fmt"
	"strings"
)

// Sample is one computed metric value for a device row.
type Sample struct {
	Field string
	Value float64
}

// dcgmSources maps DCGM-compatible families to their ppu-smi source column.
// "FB_FREE" is computed (total - used) and "XID_ERRORS" aggregates the
// xid.correctable.* columns, mirroring the pg-exporter families whose ppu-smi
// counterparts differ in semantics (documented in ppu-metrics.csv help text).
var dcgmSources = map[string]string{
	"DCGM_FI_DEV_FB_USED":                     "memory.used",
	"DCGM_FI_DEV_GPU_UTIL":                    "utilization.ppu",
	"DCGM_FI_DEV_GPU_TEMP":                    "temperature.ppu",
	"DCGM_FI_DEV_POWER_USAGE":                 "power.draw",
	"DCGM_FI_DEV_SM_CLOCK":                    "clocks.current.cu",
	"DCGM_FI_DEV_MEM_CLOCK":                   "clocks.current.memory",
	"DCGM_FI_DEV_MEMORY_TEMP":                 "temperature.memory",
	"DCGM_FI_DEV_ENC_UTIL":                    "utilization.enc",
	"DCGM_FI_DEV_DEC_UTIL":                    "utilization.dec",
	"DCGM_FI_DEV_MEM_COPY_UTIL":               "utilization.mem",
	"DCGM_FI_DEV_ECC_DBE_VOL_TOTAL":           "ecc.errors.uncorrected.volatile.dram",
	"DCGM_FI_DEV_ECC_DBE_AGG_TOTAL":           "ecc.errors.uncorrected.aggregate.dram",
	"DCGM_FI_DEV_RETIRED_PENDING":             "retired_pages.pending",
	"DCGM_FI_DEV_ROW_REMAP_FAILURE":           "remapped_rows.failure",
	"DCGM_FI_DEV_UNCORRECTABLE_REMAPPED_ROWS": "remapped_rows.uncorrectable",
	"DCGM_FI_DEV_CORRECTABLE_REMAPPED_ROWS":   "remapped_rows.correctable",
}

// computedFamilies lists families whose value is derived, not read from one
// column.
const (
	dcgmFBFree   = "DCGM_FI_DEV_FB_FREE"
	dcgmXIDError = "DCGM_FI_DEV_XID_ERRORS"
)

// xidColumns are aggregated into DCGM_FI_DEV_XID_ERRORS.
var xidColumns = []string{
	"xid.correctable.ppu_reset",
	"xid.correctable.os_reboot",
	"xid.correctable.cold_reboot",
}

// ValidateWhitelist checks that every whitelist field is either a known
// DCGM family or a raw ppu-smi column name. Unknown DCGM_FI_* aliases fail
// fast so typos surface at startup, not as silently missing metrics.
func ValidateWhitelist(defs []MetricDef) error {
	var unknown []string
	for _, def := range defs {
		if def.Type == "label" {
			continue
		}
		if strings.HasPrefix(def.Field, "DCGM_FI_") {
			if _, ok := dcgmSources[def.Field]; def.Field != dcgmFBFree && def.Field != dcgmXIDError && !ok {
				unknown = append(unknown, def.Field)
			}
			continue
		}
		// Raw passthrough: must look like a ppu-smi column name.
		if !strings.ContainsAny(def.Field, ".") {
			unknown = append(unknown, def.Field)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("whitelist contains unknown fields (no DCGM mapping and no raw ppu-smi column): %s",
			strings.Join(unknown, ", "))
	}
	return nil
}

// ExpandMetrics computes the whitelist samples for one ppu-smi row. Families
// whose source column is missing from this query are skipped, except the
// XID aggregate which is 0 when its columns are present-but-zero and skipped
// when absent entirely.
func ExpandMetrics(defs []MetricDef, row *MetricsRow) []Sample {
	samples := make([]Sample, 0, len(defs))
	for _, def := range defs {
		if def.Type == "label" {
			continue
		}
		if value, ok := expandField(def.Field, row); ok {
			samples = append(samples, Sample{Field: def.Field, Value: value})
		}
	}
	return samples
}

func expandField(field string, row *MetricsRow) (float64, bool) {
	switch field {
	case dcgmFBFree:
		total, okTotal := row.Value("memory.total")
		used, okUsed := row.Value("memory.used")
		if okTotal && okUsed {
			return total - used, true
		}
		return 0, false
	case dcgmXIDError:
		present := false
		hit := false
		for _, col := range xidColumns {
			if v, ok := row.Value(col); ok {
				present = true
				if v > 0 {
					hit = true
				}
			}
		}
		if !present {
			return 0, false
		}
		if hit {
			return 1, true
		}
		return 0, true
	default:
		column, ok := dcgmSources[field]
		if !ok {
			column = field // raw passthrough
		}
		return row.Value(column)
	}
}
