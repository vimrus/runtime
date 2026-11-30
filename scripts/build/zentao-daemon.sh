#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUTPUT="${1:-${ROOT}/dist/zentao-daemon}"
DAEMON_VERSION="${ZENTAO_DAEMON_VERSION:-1.0.0}"

mkdir -p "$(dirname "${OUTPUT}")"
cd "${ROOT}"

CGO_ENABLED=1 go build \
    -tags duckdb \
    -trimpath \
    -ldflags "-s -w -X main.version=${DAEMON_VERSION}" \
    -o "${OUTPUT}" \
    ./cmd/zentao-daemon

echo "built ${OUTPUT}"
