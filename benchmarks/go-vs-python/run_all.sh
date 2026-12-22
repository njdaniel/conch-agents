#!/usr/bin/env bash
# The full measured run: about an hour of timed cells, then a 30-minute soak.
set -euo pipefail
cd "$(dirname "$0")"
python3 harness/conformance.py
{
  date -u +%FT%TZ; uname -srm; lscpu | grep -E 'Model name|^CPU\(s\)|L3'; free -m | sed -n 2p
  cat /sys/devices/system/cpu/cpu2/cpufreq/scaling_governor /sys/kernel/mm/transparent_hugepage/enabled
  GOTOOLCHAIN=go1.25.0 go version; build/venv-min/bin/python -VV
  echo "GOGC/GOMEMLIMIT: defaults; Python GC: defaults, GIL build"
  sha256sum build/go-* build/mock worker-py/*.py worker-py/uv.lock
  stat -c '%s %n' build/go-*; du -sbL build/venv-real/lib | sed 's/$/ (packages only)/'
  du -sb "$(dirname "$(dirname "$(readlink -f build/venv-min/bin/python)")")" | sed 's/\t.*/ Python runtime/'
} > results/environment.txt
for p in start idle sat rate ingest edge procs soak; do python3 harness/bench.py $p; done
