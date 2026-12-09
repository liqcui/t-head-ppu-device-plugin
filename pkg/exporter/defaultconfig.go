// SPDX-License-Identifier: Apache-2.0

package exporter

import _ "embed"

// DefaultWhitelist is the built-in metrics whitelist (ppu-metrics.csv), used
// when --metrics-config is not given. Overriding the file lets users add or
// remove families without recompiling (the pg-metrics.csv model).
//
//go:embed ppu-metrics.csv
var DefaultWhitelist string
