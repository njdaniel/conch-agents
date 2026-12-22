#!/usr/bin/env bash
# Builds the mock and all four variants into build/. Needs go and uv.
set -euo pipefail
cd "$(dirname "$0")"
export GOTOOLCHAIN=go1.25.0 CGO_ENABLED=0
PY=${PY:-3.14.6}
mkdir -p build
(cd mock && go build -trimpath -o ../build/mock .)
(cd worker-go && go build -trimpath -o ../build/go-min . && go build -trimpath -tags sqlite -o ../build/go-real .)
# Runtime-only environments, so installed size excludes development tools.
[ -d build/venv-min ] || uv venv -q -p "$PY" build/venv-min
UV_PROJECT_ENVIRONMENT=$PWD/build/venv-real uv sync -q --project worker-py --frozen --no-dev -p "$PY"
for v in min real; do
  printf '#!/bin/sh\nWORKER_VARIANT=%s exec "%s/build/venv-%s/bin/python" "%s/worker-py/worker.py" "$@"\n' "$v" "$PWD" "$v" "$PWD" > "build/py-$v"
  chmod +x "build/py-$v"
done
