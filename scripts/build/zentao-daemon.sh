#!/usr/bin/env bash
set -Eeuo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUTPUT="${1:-${ROOT}/dist/zentao-daemon}"
DAEMON_VERSION="${ZENTAO_DAEMON_VERSION:-1.0.0}"
readonly ROOT OUTPUT DAEMON_VERSION
readonly VERSION_LOCK="${ROOT}/versions.lock.json"
readonly CACHE_ROOT="${ZENTAO_DAEMON_CACHE:-${ROOT}/.cache/zentao-daemon}"
readonly BUILD_JOBS="${ZENTAO_DAEMON_BUILD_JOBS:-$(getconf _NPROCESSORS_ONLN 2>/dev/null || printf '2')}"

die() {
    echo "zentao-daemon build: $*" >&2
    exit 1
}

for required in docker curl jq readelf sha256sum tar; do
    command -v "${required}" >/dev/null 2>&1 || die "required command not found: ${required}"
done

case "$(uname -m)" in
    x86_64|amd64) native_arch=amd64 ;;
    aarch64|arm64) native_arch=arm64 ;;
    *) die "unsupported Linux host architecture: $(uname -m)" ;;
esac
readonly native_arch
readonly target_arch="${ZENTAO_DAEMON_ARCH:-${native_arch}}"
case "${target_arch}" in
    amd64|arm64) ;;
    *) die "unsupported daemon target architecture: ${target_arch}" ;;
esac

if [[ "${target_arch}" != "${native_arch}" ]]; then
    echo "zentao-daemon build: cross-architecture build requested; Docker must provide linux/${target_arch} emulation" >&2
fi

lock_value() {
    jq --exit-status --raw-output "$1" "${VERSION_LOCK}"
}

readonly builder_image="$(lock_value ".daemon.linux_${target_arch}.builder")"
readonly glibc_baseline="$(lock_value ".daemon.linux_${target_arch}.glibc")"
readonly go_url="$(lock_value ".go.linux_${target_arch}.url")"
readonly go_sha256="$(lock_value ".go.linux_${target_arch}.sha256")"
readonly go_version="$(lock_value '.go.version')"
readonly duckdb_version="$(lock_value '.duckdb.version')"
readonly duckdb_commit="$(lock_value '.duckdb.commit')"
readonly duckdb_source_sha256="$(lock_value '.duckdb.source_sha256')"
readonly duckdb_extensions="$(jq --raw-output '.daemon.duckdb_extensions | join(";")' "${VERSION_LOCK}")"
readonly duckdb_source_url="https://codeload.github.com/duckdb/duckdb/tar.gz/${duckdb_commit}"

[[ "${builder_image}" == *"@sha256:"* ]] || die "daemon builder image is not digest-pinned"
[[ "${go_sha256}" =~ ^[0-9a-f]{64}$ ]] || die "locked Go archive SHA256 is invalid"
[[ "${duckdb_source_sha256}" =~ ^[0-9a-f]{64}$ ]] || die "locked DuckDB source SHA256 is invalid"

mkdir -p "${CACHE_ROOT}/downloads" "${CACHE_ROOT}/duckdb" "${CACHE_ROOT}/go-mod" "${CACHE_ROOT}/go-build"
cache_root="$(cd "${CACHE_ROOT}" && pwd)"
readonly cache_root
readonly go_archive="${cache_root}/downloads/go${go_version}.linux-${target_arch}.tar.gz"
readonly duckdb_source_archive="${cache_root}/downloads/duckdb-${duckdb_version}-${duckdb_commit}.tar.gz"
readonly builder_tag="${builder_image##*@}"
readonly duckdb_bundle="${cache_root}/duckdb/libduckdb_bundle-${duckdb_version}-${duckdb_commit}-linux-${target_arch}-glibc${glibc_baseline}-${builder_tag#sha256:}.a"

download_locked() {
    local url="$1"
    local destination="$2"
    local expected_sha256="$3"
    local actual_sha256
    local temporary

    if [[ -f "${destination}" ]]; then
        actual_sha256="$(sha256sum "${destination}" | awk '{print $1}')"
        [[ "${actual_sha256}" == "${expected_sha256}" ]] \
            || die "cached archive SHA256 mismatch: ${destination}"
        return
    fi

    echo "downloading $(basename "${destination}")" >&2
    temporary="$(mktemp "${cache_root}/downloads/.download.XXXXXX")"
    if ! curl --fail --location --retry 3 --retry-delay 2 --output "${temporary}" "${url}"; then
        rm -f "${temporary}"
        die "download failed: ${url}"
    fi
    actual_sha256="$(sha256sum "${temporary}" | awk '{print $1}')"
    if [[ "${actual_sha256}" != "${expected_sha256}" ]]; then
        rm -f "${temporary}"
        die "archive SHA256 mismatch for ${url}: expected ${expected_sha256}, got ${actual_sha256}"
    fi
    mv "${temporary}" "${destination}"
}

download_locked "${go_url}" "${go_archive}" "${go_sha256}"
download_locked "${duckdb_source_url}" "${duckdb_source_archive}" "${duckdb_source_sha256}"

output_dir="$(dirname "${OUTPUT}")"
mkdir -p "${output_dir}"
output_dir="$(cd "${output_dir}" && pwd)"
readonly output_path="${output_dir}/$(basename "${OUTPUT}")"

work_root="$(mktemp -d "${cache_root}/work.XXXXXX")"
readonly work_root
cleanup_work_root() {
    if [[ "${work_root}" == "${cache_root}"/work.* ]]; then
        rm -rf -- "${work_root}"
    fi
}
trap cleanup_work_root EXIT

if [[ ! -s "${duckdb_bundle}" ]]; then
    mkdir -p "${work_root}/duckdb-source" "${work_root}/duckdb-out"
    tar -xzf "${duckdb_source_archive}" --strip-components=1 -C "${work_root}/duckdb-source"
    echo "building DuckDB ${duckdb_version} for linux/${target_arch} on glibc ${glibc_baseline}" >&2
    docker run --rm \
        --platform "linux/${target_arch}" \
        --user "$(id -u):$(id -g)" \
        --entrypoint /bin/bash \
        -e HOME=/tmp/zentao-daemon-home \
        -e CMAKE_BUILD_PARALLEL_LEVEL="${BUILD_JOBS}" \
        -e DUCKDB_VERSION="${duckdb_version}" \
        -e DUCKDB_EXTENSIONS="${duckdb_extensions}" \
        -v "${ROOT}:/src:ro" \
        -v "${work_root}/duckdb-source:/duckdb-source" \
        -v "${work_root}/duckdb-out:/out" \
        "${builder_image}" \
        /src/scripts/build/build-daemon-duckdb.sh /duckdb-source /out
    [[ -s "${work_root}/duckdb-out/libduckdb_bundle.a" ]] || die "DuckDB static bundle was not produced"
    mv "${work_root}/duckdb-out/libduckdb_bundle.a" "${duckdb_bundle}"
fi

mkdir -p "${work_root}/daemon-out"
docker run --rm \
    --platform "linux/${target_arch}" \
    --user "$(id -u):$(id -g)" \
    --entrypoint /bin/bash \
    -e HOME=/tmp/zentao-daemon-home \
    -e GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}" \
    -v "${ROOT}:/src:ro" \
    -v "${go_archive}:/downloads/go.tar.gz:ro" \
    -v "${duckdb_bundle}:/duckdb/libduckdb_bundle.a:ro" \
    -v "${cache_root}/go-mod:/gomodcache" \
    -v "${cache_root}/go-build:/gocache" \
    -v "${work_root}/daemon-out:/out" \
    "${builder_image}" \
    /src/scripts/build/build-daemon-compat.sh \
    /downloads/go.tar.gz /src /duckdb /out \
    "${target_arch}" "${DAEMON_VERSION}" "${go_version}"

readonly built_binary="${work_root}/daemon-out/zentao-daemon"
"${ROOT}/scripts/build/verify-daemon-compat.sh" "${built_binary}" "${target_arch}" "${glibc_baseline}"

echo "testing daemon on the glibc ${glibc_baseline} build baseline" >&2
docker run --rm \
    --platform "linux/${target_arch}" \
    --entrypoint /bin/bash \
    -v "${built_binary}:/zentao-daemon:ro" \
    "${builder_image}" \
    -lc 'env -i PATH=/usr/bin:/bin HOME=/tmp /zentao-daemon version'

temporary_output="${output_path}.tmp.$$"
trap 'rm -f -- "${temporary_output}"; cleanup_work_root' EXIT
install -m 0755 "${built_binary}" "${temporary_output}"
mv -f "${temporary_output}" "${output_path}"

echo "built compatibility daemon: ${output_path}" >&2
echo "architecture: linux/${target_arch}, glibc baseline: ${glibc_baseline}, C++ runtime: static" >&2
