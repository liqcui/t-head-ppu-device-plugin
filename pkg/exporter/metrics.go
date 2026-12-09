// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"

	"github.com/suanova/t-head-ppu-device-plugin/pkg/ppu"
)

// MetricsRow is one ppu-smi device row of a selective CSV query. Column
// names are normalized ("memory.total [MiB]" -> "memory.total"); values keep
// both the numeric view (units stripped) and the raw string.
type MetricsRow struct {
	UUID  string
	Index int
	BDF   string
	Model string

	columns []string
	values  []cellValue
}

type cellValue struct {
	num    float64
	hasNum bool
	str    string
}

// Value returns the numeric value of a column (units/booleans resolved).
func (r *MetricsRow) Value(column string) (float64, bool) {
	i := r.columnIndex(column)
	if i < 0 {
		return 0, false
	}
	return r.values[i].num, r.values[i].hasNum
}

// String returns the raw string of a column.
func (r *MetricsRow) String(column string) (string, bool) {
	i := r.columnIndex(column)
	if i < 0 {
		return "", false
	}
	return r.values[i].str, true
}

func (r *MetricsRow) columnIndex(column string) int {
	for i, c := range r.columns {
		if c == column {
			return i
		}
	}
	return -1
}

// normalizeColumn strips unit suffixes (" [MiB]") and lowercases.
func normalizeColumn(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if idx := strings.IndexByte(name, '['); idx > 0 {
		name = strings.TrimSpace(name[:idx])
	}
	return name
}

// punct extracts the leading number from a cell, tolerating unit suffixes
// like "147456 MiB", "38 C", "215.01 W", "1300 MHz" (ppu-smi may keep units
// even with nounits, mirroring the AI Stack exporter's tolerance).
func punct(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	// Find the longest numeric prefix.
	end := 0
	dot := false
	for i, ch := range s {
		switch {
		case ch >= '0' && ch <= '9':
			end = i + 1
		case ch == '.' && !dot && i+1 < len(s) && isDigit(s[i+1]):
			dot = true
			end = i + 1
		case ch == '-' && i == 0:
		default:
			goto done
		}
	}
	end = len(s)
done:
	if end == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(s[:end], 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func isDigit(ch byte) bool { return ch >= '0' && ch <= '9' }

// boolToNum maps ppu-smi booleans (Yes/No/Failure) to 1/0.
func boolToNum(s string) (float64, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "yes", "true", "failure", "failed", "enabled":
		return 1, true
	case "no", "false", "ok", "disabled", "success":
		return 0, true
	}
	return 0, false
}

// readCSVRows splits CSV output into raw rows.
func readCSVRows(out string) ([][]string, error) {
	reader := csv.NewReader(strings.NewReader(out))
	reader.TrimLeadingSpace = true
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// isHeaderRow reports whether the first row is a header (any cell names a
// known-style column: identifier or dot/underscore metric name, no number).
func isHeaderRow(row []string) bool {
	for _, cell := range row {
		name := normalizeColumn(cell)
		if name == "" {
			continue
		}
		if _, err := strconv.ParseFloat(name, 64); err != nil {
			if strings.ContainsAny(name, ".") || name == "uuid" || name == "name" ||
				name == "index" || name == "pci.bus_id" || name == "compute_mode" {
				return true
			}
		}
	}
	return false
}

// buildRow assembles a MetricsRow from columns and raw cells.
func buildRow(columns, cells []string) *MetricsRow {
	row := &MetricsRow{Index: -1, columns: columns, values: make([]cellValue, len(columns))}
	for i, name := range columns {
		var raw string
		if i < len(cells) {
			raw = strings.TrimSpace(cells[i])
		}
		cell := cellValue{str: raw}
		if v, ok := punct(raw); ok {
			cell.num, cell.hasNum = v, true
		} else if v, ok := boolToNum(raw); ok {
			cell.num, cell.hasNum = v, true
		}
		row.values[i] = cell
		switch name {
		case "uuid":
			row.UUID = raw
		case "index":
			if v, ok := punct(raw); ok {
				row.Index = int(v)
			}
		case "pci.bus_id":
			row.BDF = ppu.NormalizeBDF(raw)
		case "name":
			row.Model = raw
		}
	}
	return row
}

// ParseMetricsRows parses ppu-smi selective CSV output, auto-detecting a
// header line. Data starts at row 0 when there is no header.
func ParseMetricsRows(out string) ([]*MetricsRow, error) {
	rows, err := readCSVRows(out)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("no rows in ppu-smi output")
	}
	start := 0
	var columns []string
	if isHeaderRow(rows[0]) {
		columns = make([]string, len(rows[0]))
		for i, c := range rows[0] {
			columns[i] = normalizeColumn(c)
		}
		start = 1
	} else {
		return nil, fmt.Errorf("ppu-smi output has no header; use ParseMetricsRowsWithFields")
	}
	return rowsFromColumns(rows[start:], columns)
}

// ParseMetricsRowsWithFields parses header-less ppu-smi CSV output against a
// caller-provided field list (the --query-ppu order).
func ParseMetricsRowsWithFields(out string, fields []string) ([]*MetricsRow, error) {
	rows, err := readCSVRows(out)
	if err != nil {
		return nil, err
	}
	columns := make([]string, len(fields))
	for i, f := range fields {
		columns[i] = normalizeColumn(f)
	}
	return rowsFromColumns(rows, columns)
}

func rowsFromColumns(rows [][]string, columns []string) ([]*MetricsRow, error) {
	var out []*MetricsRow
	for _, cells := range rows {
		if len(cells) == 0 {
			continue
		}
		out = append(out, buildRow(columns, cells))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no device rows in ppu-smi output")
	}
	return out, nil
}
