#!/usr/bin/env bash

set -Eeuo pipefail

readonly REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

# Optional local build settings (not committed). Proxy values here make the
# Docker build reach external download hosts on restricted networks, and the
# file may also override GOPROXY/DEBIAN_MIRROR for local mirrors.
if [[ -f "${REPO_ROOT}/build.env" ]]; then
    set -a
    # shellcheck disable=SC1091
    source "${REPO_ROOT}/build.env"
    set +a
fi

readonly VERSION_LOCK="${REPO_ROOT}/versions.lock.json"
readonly RUNTIME_ARCH="${RUNTIME_ARCH:-${POC_ARCH:-amd64}}"
readonly RUNTIME_IMAGE="zentao:runtime-linux-${RUNTIME_ARCH}"
readonly RUNTIME_GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
readonly RUNTIME_DEBIAN_MIRROR="${DEBIAN_MIRROR:-http://mirrors.ustc.edu.cn/debian}"
readonly RUNTIME_DEBIAN_SECURITY_MIRROR="${DEBIAN_SECURITY_MIRROR:-http://mirrors.ustc.edu.cn/debian-security}"
# Compatibility aliases for existing integration scripts.
readonly POC_ARCH="${RUNTIME_ARCH}"
readonly POC_IMAGE="${RUNTIME_IMAGE}"

lock_value() {
    jq --exit-status --raw-output "$1" "${VERSION_LOCK}"
}

verify_lock() {
    local patch_path patch_sha256 actual_sha256

    jq --exit-status '
        .schema == 1 and
        (.go.version | type == "string" and length > 0) and
        (.go.linux_amd64.url | startswith("https://")) and
        (.go.linux_amd64.sha256 | test("^[0-9a-f]{64}$")) and
        (.go.linux_arm64.url | startswith("https://")) and
        (.go.linux_arm64.sha256 | test("^[0-9a-f]{64}$")) and
        (.daemon.linux_amd64.builder | test("@sha256:[0-9a-f]{64}$")) and
        (.daemon.linux_amd64.glibc | type == "string" and length > 0) and
        (.daemon.linux_arm64.builder | test("@sha256:[0-9a-f]{64}$")) and
        (.daemon.linux_arm64.glibc | type == "string" and length > 0) and
        (.daemon.windows_amd64.llvm_mingw.version | type == "string" and length > 0) and
        (.daemon.windows_amd64.llvm_mingw.url | startswith("https://")) and
        (.daemon.windows_amd64.llvm_mingw.sha256 | test("^[0-9a-f]{64}$")) and
        (.daemon.duckdb_extensions | type == "array" and length > 0) and
        (.images.builder | startswith("mcr.microsoft.com/")) and
        (.images.runtime | startswith("mcr.microsoft.com/")) and
        (.php.version | type == "string" and length > 0) and
        (.php.api | test("^[0-9]{8}$")) and
        (.php.patch.path | type == "string" and length > 0) and
        (.php.patch.sha256 | test("^[0-9a-f]{64}$")) and
        (.php.url | startswith("https://")) and
        (.php.sha256 | test("^[0-9a-f]{64}$")) and
        (.php.windows.runtime.url | startswith("https://")) and
        (.php.windows.runtime.sha256 | test("^[0-9a-f]{64}$")) and
        (.php.windows.development.url | startswith("https://")) and
        (.php.windows.development.sha256 | test("^[0-9a-f]{64}$")) and
        (.frankenphp.version | type == "string" and length > 0) and
        (.frankenphp.commit | test("^[0-9a-f]{40}$")) and
        (.caddy.version | type == "string" and length > 0) and
        (.ioncube.linux_amd64.url | startswith("https://")) and
        (.ioncube.linux_amd64.archive_sha256 | test("^[0-9a-f]{64}$")) and
        (.ioncube.linux_amd64.loader_sha256 | test("^[0-9a-f]{64}$")) and
        (.ioncube.linux_arm64.url | startswith("https://")) and
        (.ioncube.linux_arm64.archive_sha256 | test("^[0-9a-f]{64}$")) and
        (.ioncube.linux_arm64.loader_sha256 | test("^[0-9a-f]{64}$")) and
        (.ioncube.windows_x64.url | startswith("https://")) and
        (.ioncube.windows_x64.archive_sha256 | test("^[0-9a-f]{64}$")) and
        (.ioncube.windows_x64.loader_sha256 | test("^[0-9a-f]{64}$")) and
        (.duckdb.go_binding.version | type == "string" and length > 0) and
        (.duckdb.commit | test("^[0-9a-f]{40}$")) and
        (.phpredis.commit | test("^[0-9a-f]{40}$")) and
        (.phpredis.archive_sha256 | test("^[0-9a-f]{64}$")) and
        (.apcu.commit | test("^[0-9a-f]{40}$")) and
        (.apcu.archive_sha256 | test("^[0-9a-f]{64}$")) and
        (.apcu.windows_x64.url | startswith("https://")) and
        (.apcu.windows_x64.archive_sha256 | test("^[0-9a-f]{64}$")) and
        (.dm8.version | type == "string" and length > 0) and
        (.dm8.php | type == "string" and length > 0) and
        (.dm8.required_api == .php.api) and
        (.dm8.packaging_enabled | type == "boolean") and
        (if .dm8.packaging_enabled then .dm8.api == .php.api else true end) and
        (.dm8.linux_amd64.pdo_driver_sha256 | test("^[0-9a-f]{64}$")) and
        (.dm8.linux_amd64.dpi_sha256 | test("^[0-9a-f]{64}$")) and
        (.dm8.linux_amd64.client_components | type == "number" and . >= 18) and
        (.dm8.linux_amd64.checksum_file | type == "string" and length > 0) and
        (.dm8.linux_arm64.pdo_driver_sha256 | test("^[0-9a-f]{64}$")) and
        (.dm8.linux_arm64.dpi_sha256 | test("^[0-9a-f]{64}$")) and
        (.dm8.linux_arm64.client_components | type == "number" and . >= 18) and
        (.dm8.linux_arm64.checksum_file | type == "string" and length > 0) and
        (.mysql.linux_amd64.url | startswith("https://")) and
        (.mysql.linux_amd64.archive_sha256 | test("^[0-9a-f]{64}$")) and
        (.mysql.linux_arm64.url | startswith("https://")) and
        (.mysql.linux_arm64.archive_sha256 | test("^[0-9a-f]{64}$")) and
        (.mysql.windows_x64.url | startswith("https://")) and
        (.mysql.windows_x64.archive_sha256 | test("^[0-9a-f]{64}$")) and
        (.php.extensions | type == "array" and length > 0)
    ' "${VERSION_LOCK}" >/dev/null

    patch_path="$(lock_value '.php.patch.path')"
    patch_sha256="$(lock_value '.php.patch.sha256')"
    if [[ ! -f "${REPO_ROOT}/${patch_path}" ]]; then
        echo "locked PHP patch is missing: ${patch_path}" >&2
        return 1
    fi
    actual_sha256="$(sha256sum "${REPO_ROOT}/${patch_path}" | awk '{print $1}')"
    if [[ "${actual_sha256}" != "${patch_sha256}" ]]; then
        echo "PHP patch SHA256 mismatch: expected ${patch_sha256}, got ${actual_sha256}" >&2
        return 1
    fi
}

docker_build_args() {
    local ioncube_key="linux_amd64"
    local php_libdir="lib/x86_64-linux-gnu"
    if [[ "${RUNTIME_ARCH}" == "arm64" ]]; then
        ioncube_key="linux_arm64"
        php_libdir="lib/aarch64-linux-gnu"
    fi
    printf '%s\n' \
        --build-arg "GO_VERSION=$(lock_value '.go.version')" \
        --build-arg "GOPROXY=${RUNTIME_GOPROXY}" \
        --build-arg "DEBIAN_MIRROR=${RUNTIME_DEBIAN_MIRROR}" \
        --build-arg "DEBIAN_SECURITY_MIRROR=${RUNTIME_DEBIAN_SECURITY_MIRROR}" \
        --build-arg "BUILDER_IMAGE=$(lock_value '.images.builder')" \
        --build-arg "RUNTIME_IMAGE=$(lock_value '.images.runtime')" \
        --build-arg "PHP_VERSION=$(lock_value '.php.version')" \
        --build-arg "PHP_API=$(lock_value '.php.api')" \
        --build-arg "PHP_URL=$(lock_value '.php.url')" \
        --build-arg "PHP_SHA256=$(lock_value '.php.sha256')" \
        --build-arg "PHP_LIBDIR=${php_libdir}" \
        --build-arg "FRANKENPHP_VERSION=$(lock_value '.frankenphp.version')" \
        --build-arg "CADDY_VERSION=$(lock_value '.caddy.version')" \
        --build-arg "IONCUBE_VERSION=$(lock_value '.ioncube.version')" \
        --build-arg "IONCUBE_URL=$(lock_value ".ioncube.${ioncube_key}.url")" \
        --build-arg "IONCUBE_ARCHIVE_SHA256=$(lock_value ".ioncube.${ioncube_key}.archive_sha256")" \
        --build-arg "IONCUBE_LOADER=$(lock_value ".ioncube.${ioncube_key}.loader")" \
        --build-arg "IONCUBE_LOADER_SHA256=$(lock_value ".ioncube.${ioncube_key}.loader_sha256")" \
        --build-arg "LOADER_ARCH=${RUNTIME_ARCH}" \
        --build-arg "PHPREDIS_COMMIT=$(lock_value '.phpredis.commit')" \
        --build-arg "PHPREDIS_ARCHIVE_SHA256=$(lock_value '.phpredis.archive_sha256')" \
        --build-arg "APCU_COMMIT=$(lock_value '.apcu.commit')" \
        --build-arg "APCU_ARCHIVE_SHA256=$(lock_value '.apcu.archive_sha256')"

    # Forward configured proxies into the build so download steps (GitHub
    # archives, ionCube, ...) can be routed through them on restricted
    # networks. Predefined proxy build args do not affect cache keys.
    local proxy_args=()
    for name in HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY; do
        if [[ -n "${!name:-}" ]]; then
            proxy_args+=(--build-arg "${name}=${!name}")
        fi
    done
    if [[ ${#proxy_args[@]} -gt 0 ]]; then
        printf '%s\n' "${proxy_args[@]}"
    fi
}

build_runtime_image() {
    verify_lock
    mapfile -t args < <(docker_build_args)
    local platform_args=()
    if [[ -n "${ZENTAO_BUILDX_PLATFORM:-}" ]]; then
        platform_args=(--platform "${ZENTAO_BUILDX_PLATFORM}")
    fi
    docker buildx build \
        --file "${REPO_ROOT}/packaging/runtime/Dockerfile" \
        --target runtime \
        --tag "${RUNTIME_IMAGE}" \
        "${platform_args[@]}" \
        "${args[@]}" \
        "${REPO_ROOT}"
}

build_poc_image() { build_runtime_image; }
