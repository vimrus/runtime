#!/usr/bin/env bash
set -Eeuo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
fixture="$(mktemp -d "${TMPDIR:-/tmp}/daemon-dist-input.XXXXXX")"
output_parent="$(mktemp -d "${TMPDIR:-/tmp}/daemon-dist-output.XXXXXX")"
output="${output_parent}/dist"
cleanup() {
    rm -rf -- "${fixture}" "${output_parent}"
}
trap cleanup EXIT

mkdir -p "${fixture}/linux-amd64" "${fixture}/linux-arm64" "${fixture}/windows-amd64"
printf 'linux-amd64\n' > "${fixture}/linux-amd64/daemon"
printf 'linux-arm64\n' > "${fixture}/linux-arm64/daemon"
printf 'windows-amd64\n' > "${fixture}/windows-amd64/daemon.exe"
chmod 0755 "${fixture}/linux-amd64/daemon" "${fixture}/linux-arm64/daemon"

(cd "${output_parent}" && ZENTAO_DAEMON_VERSION=test "${repo_root}/scripts/build/package-daemon-dist.sh" "${fixture}" dist)

test -f "${output}/linux-amd64.zip"
test -f "${output}/linux-arm64.zip"
test -f "${output}/windows-amd64.zip"
test -f "${output}/SHA256SUMS"
test -f "${output}/README.md"
test "$(unzip -Z1 "${output}/linux-amd64.zip")" = "daemon"
test "$(unzip -Z1 "${output}/linux-arm64.zip")" = "daemon"
test "$(unzip -Z1 "${output}/windows-amd64.zip")" = "daemon.exe"

(cd "${output}" && sha256sum -c SHA256SUMS)
echo "daemon dist packaging test passed"
