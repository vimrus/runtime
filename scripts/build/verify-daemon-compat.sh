#!/usr/bin/env bash
set -Eeuo pipefail

if [[ $# -ne 3 ]]; then
    echo "usage: verify-daemon-compat.sh <daemon-binary> <amd64|arm64> <max-glibc>" >&2
    exit 2
fi

readonly binary="$1"
readonly target_arch="$2"
readonly max_glibc="$3"

fail() {
    echo "daemon compatibility check failed: $*" >&2
    exit 1
}

[[ -f "${binary}" ]] || fail "binary not found: ${binary}"
[[ -x "${binary}" ]] || fail "binary is not executable: ${binary}"

case "${target_arch}" in
    amd64)
        readelf -h "${binary}" | grep -q 'Machine:.*Advanced Micro Devices X86-64' \
            || fail "expected an x86-64 ELF binary"
        ;;
    arm64)
        readelf -h "${binary}" | grep -q 'Machine:.*AArch64' \
            || fail "expected an AArch64 ELF binary"
        ;;
    *)
        fail "unsupported target architecture: ${target_arch}"
        ;;
esac

observed_glibc="$(readelf --dyn-syms --wide "${binary}" \
    | grep -Eo 'GLIBC_[0-9]+(\.[0-9]+)+' \
    | sed 's/^GLIBC_//' \
    | sort -Vu \
    | tail -n1)"
[[ -n "${observed_glibc}" ]] || fail "could not determine the GLIBC symbol baseline"
highest="$(printf '%s\n%s\n' "${observed_glibc}" "${max_glibc}" | sort -V | tail -n1)"
[[ "${highest}" == "${max_glibc}" ]] \
    || fail "binary requires GLIBC ${observed_glibc}, above baseline ${max_glibc}"

if readelf --dyn-syms --wide "${binary}" | grep -Eq '@(GLIBCXX|CXXABI)_'; then
    fail "binary still has dynamic C++ runtime symbol requirements"
fi

needed="$(readelf -d "${binary}" | awk -F'[][]' '/NEEDED/ {print $2}')"
if grep -Eq '^libstdc\+\+\.so|^libgcc_s\.so' <<<"${needed}"; then
    fail "binary still dynamically depends on the C++ runtime: ${needed//$'\n'/ }"
fi

if command -v go >/dev/null 2>&1; then
    metadata="$(go version -m "${binary}")"
    grep -Eq '^[[:space:]]*build[[:space:]]+-tags=.*duckdb_use_static_lib' <<<"${metadata}" \
        || fail "binary was not built with duckdb_use_static_lib"
    grep -Eq "^[[:space:]]*build[[:space:]]+GOARCH=${target_arch}$" <<<"${metadata}" \
        || fail "binary GOARCH does not match ${target_arch}"

    if [[ "${target_arch}" == "amd64" ]]; then
        grep -Eq '^[[:space:]]*build[[:space:]]+GOAMD64=v1$' <<<"${metadata}" \
            || fail "amd64 binary was not built for the baseline GOAMD64=v1"
    else
        grep -Eq '^[[:space:]]*build[[:space:]]+GOARM64=v8\.0$' <<<"${metadata}" \
            || fail "arm64 binary was not built for the baseline GOARM64=v8.0"
    fi
else
    echo "daemon compatibility check: go command not found; skipping embedded build metadata checks" >&2
fi

echo "daemon compatibility verified: linux/${target_arch}, max GLIBC ${observed_glibc}, static C++ runtime" >&2
