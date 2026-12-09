#!/bin/bash
set -eu

base_dir="$(pwd -P)"
loader="${base_dir}/runtime/ld-linux-x86-64.so.2"
library_path="${base_dir}/runtime:${base_dir}/lib"

exec "${loader}" --library-path "${library_path}" \
  "${base_dir}/pg-exporter" \
  -a 0.0.0.0:9410 \
  -f "${base_dir}/pg-metrics.csv" \
  >>/run/aio-gpu-exporter.log 2>&1
