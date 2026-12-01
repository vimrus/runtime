#!/usr/bin/env bash
set -Eeuo pipefail

if [[ $# -ne 7 ]]; then
    echo "usage: build-daemon-compat.sh <go-archive> <source-root> <duckdb-dir> <output-dir> <arch> <daemon-version> <go-version>" >&2
    exit 2
fi

readonly go_archive="$1"
readonly source_root="$2"
readonly duckdb_dir="$3"
readonly output_dir="$4"
readonly target_arch="$5"
readonly daemon_version="$6"
readonly expected_go_version="$7"

# shellcheck source=compat-toolchain.sh
source "${source_root}/scripts/build/compat-toolchain.sh"
enable_compat_toolchain

toolchain_root="$(mktemp -d "${TMPDIR:-/tmp}/zentao-go.XXXXXX")"
cleanup_toolchain_root() {
    if [[ "${toolchain_root}" == "${TMPDIR:-/tmp}"/zentao-go.* ]]; then
        rm -rf -- "${toolchain_root}"
    fi
}
trap cleanup_toolchain_root EXIT

tar -xzf "${go_archive}" -C "${toolchain_root}"
export GOROOT="${toolchain_root}/go"
export PATH="${GOROOT}/bin:${PATH}"
export GOTOOLCHAIN=local
export GOENV=off
export HOME="${HOME:-/tmp/zentao-daemon-home}"
mkdir -p "${HOME}"

actual_go_version="$("${GOROOT}/bin/go" version | awk '{print $3}')"
[[ "${actual_go_version}" == "go${expected_go_version}" ]] || {
    echo "unexpected Go toolchain: expected go${expected_go_version}, got ${actual_go_version}" >&2
    exit 1
}

case "${target_arch}" in
    amd64) export GOARM64=; export GOAMD64=v1 ;;
    arm64) export GOAMD64=; export GOARM64=v8.0 ;;
    *) echo "unsupported target architecture: ${target_arch}" >&2; exit 1 ;;
esac

export CGO_ENABLED=1
export GOOS=linux
export GOARCH="${target_arch}"
export GOFLAGS=-mod=readonly
export CGO_CPPFLAGS=-DDUCKDB_STATIC_BUILD
export CPPFLAGS=-DDUCKDB_STATIC_BUILD
export CGO_LDFLAGS="-L${duckdb_dir} -lduckdb_bundle -Wl,-Bstatic -lstdc++ -lgcc -lgcc_eh -Wl,-Bdynamic -lm -ldl -lpthread -lrt"
export GOMODCACHE="${GOMODCACHE:-/gomodcache}"
export GOCACHE="${GOCACHE:-/gocache}"
echo "daemon compatibility build glibc: $(ldd --version | head -n1)" >&2

mkdir -p "${GOMODCACHE}" "${GOCACHE}" "${output_dir}"
cd "${source_root}"

echo "testing DuckDB ${target_arch} compatibility runtime" >&2
go test -count=1 \
    -tags "duckdb duckdb_use_static_lib" \
    -run '^TestDuckDB' \
    ./internal/olap

echo "building zentao-daemon ${daemon_version} for linux/${target_arch}" >&2
go build \
    -buildvcs=false \
    -tags "duckdb duckdb_use_static_lib" \
    -trimpath \
    -ldflags "-s -w -X main.version=${daemon_version}" \
    -o "${output_dir}/zentao-daemon" \
    ./cmd/zentao-daemon

chmod 0755 "${output_dir}/zentao-daemon"
