#!/usr/bin/env bash
set -Eeuo pipefail

if [[ $# -ne 2 ]]; then
    echo "usage: build-daemon-duckdb.sh <duckdb-source> <output-dir>" >&2
    exit 2
fi

readonly source_root="$1"
readonly output_dir="$2"
readonly version="${DUCKDB_VERSION:?DUCKDB_VERSION is required}"
readonly extensions="${DUCKDB_EXTENSIONS:?DUCKDB_EXTENSIONS is required}"
readonly build_jobs="${CMAKE_BUILD_PARALLEL_LEVEL:-$(nproc)}"
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
readonly repo_root

# shellcheck source=compat-toolchain.sh
source "${repo_root}/scripts/build/compat-toolchain.sh"
enable_compat_toolchain
python="$(find_compat_python)" || {
    echo "compatibility DuckDB build: Python 3 was not found" >&2
    exit 1
}

mkdir -p "${output_dir}"
export CC=gcc CXX=g++ AR=ar CMAKE_BUILD_PARALLEL_LEVEL="${build_jobs}"
echo "DuckDB compatibility build glibc: $(ldd --version | head -n1)" >&2

cd "${source_root}"
make bundle-library \
    DUCKDB_PLATFORM=any \
    BUILD_EXTENSIONS="${extensions}" \
    PYTHON="${python}" \
    DISABLE_SHELL=1 \
    DISABLE_CPP_UNITTESTS=1 \
    DISABLE_SANITIZER=1 \
    EXTRA_CMAKE_VARIABLES="-DBUILD_UNITTESTS=0" \
    OVERRIDE_GIT_DESCRIBE="v${version}" \
    DUCKDB_EXPLICIT_VERSION="${version}"

install -m 0644 build/release/libduckdb_bundle.a "${output_dir}/libduckdb_bundle.a"
