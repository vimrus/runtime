#!/usr/bin/env bash

set -Eeuo pipefail

if [[ $# -ne 1 ]]; then
    echo "usage: verify-artifact.sh <artifact-root>" >&2
    exit 2
fi

readonly artifact_root="$1"
readonly repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
readonly runtime_bin="${artifact_root}/bin/zentao"
readonly daemon_bin="${artifact_root}/bin/zentao-daemon"
readonly php_bin="${artifact_root}/bin/php/bin/php"
readonly libphp="${artifact_root}/bin/php/lib/libphp.so"
readonly loader="${artifact_root}/bin/php/lib/ioncube/ioncube_loader_lin_8.4_ts.so"
readonly config_template="${artifact_root}/config/runtime.example.toml"
readonly process_sdk="${artifact_root}/lib/php/runtime-process.php"

for required in "${runtime_bin}" "${daemon_bin}" "${php_bin}" "${libphp}" "${loader}" "${artifact_root}/config/php/php.ini" "${config_template}" "${process_sdk}"; do
    if [[ ! -f "${required}" ]]; then
        echo "missing artifact file: ${required}" >&2
        exit 1
    fi
done

for removed in \
    "${artifact_root}/bin/php/bin/phpdbg" \
    "${artifact_root}/bin/php/bin/phpize" \
    "${artifact_root}/bin/php/bin/php-config" \
    "${artifact_root}/bin/php/include" \
    "${artifact_root}/bin/php/lib/php/build" \
    "${artifact_root}/php" \
    "${artifact_root}/config/php.ini" \
    "${artifact_root}/config/conf.d"; do
    if [[ -e "${removed}" ]]; then
        echo "unexpected or development-only artifact is present: ${removed}" >&2
        exit 1
    fi
done

# Applications are pluggable: a Runtime artifact must never embed application
# code, otherwise the delivered "clean" Runtime would silently pin one
# application and its data layout again.
for app_dir in "${artifact_root}/app" "${artifact_root}/apps"; do
    if [[ -d "${app_dir}" ]] && find "${app_dir}" -type f -name '*.php' -print -quit | grep -q .; then
        echo "runtime artifact must not embed application code: ${app_dir}" >&2
        exit 1
    fi
done

actual=$(nm -D "${libphp}" | awk '$3 ~ /^zend_signal_(globals_id|globals_offset|handler_unblock)$/ {print $3}' | sort -u)
case "${RUNTIME_ARCH:-$(basename "${artifact_root}")}" in
    amd64|*-amd64|*-amd64.*)
        expected=$(printf '%s\n' zend_signal_globals_id zend_signal_globals_offset zend_signal_handler_unblock)
        ;;
    arm64|*-arm64|*-arm64.*)
        expected=""
        ;;
    *)
        echo "cannot determine target architecture from artifact root: ${artifact_root}" >&2
        exit 1
        ;;
esac
if [[ "${actual}" != "${expected}" ]]; then
    echo "libphp zend_signal ABI symbols do not match the ionCube contract" >&2
    diff -u <(printf '%s\n' "${expected}") <(printf '%s\n' "${actual}") || true
    exit 1
fi

runpath=$(readelf -d "${runtime_bin}" | awk -F'[][]' '/(RPATH|RUNPATH)/ {print $2}')
case "${runpath}" in
    *'$ORIGIN/php/lib'*) ;;
    *)
    echo "runtime binary must use a relative PHP library RUNPATH" >&2
    echo "found library path: ${runpath:-<none>}" >&2
    exit 1
    ;;
esac

php_runpath=$(readelf -d "${php_bin}" | awk -F'[][]' '/(RPATH|RUNPATH)/ {print $2}')
case "${php_runpath}" in
    *'$ORIGIN/../lib'*) ;;
    *)
        echo "PHP CLI must use a relative library RPATH" >&2
        echo "found library path: ${php_runpath:-<none>}" >&2
        exit 1
        ;;
esac

"${repo_root}/scripts/package/verify-no-db-driver.sh" "${runtime_bin}"

case "${RUNTIME_ARCH:-$(basename "${artifact_root}")}" in
    amd64|*-amd64|*-amd64.*)
        daemon_arch=amd64
        daemon_glibc=2.17
        ;;
    arm64|*-arm64|*-arm64.*)
        daemon_arch=arm64
        daemon_glibc=2.17
        ;;
    *)
        echo "cannot determine daemon compatibility target from artifact root: ${artifact_root}" >&2
        exit 1
        ;;
esac
"${repo_root}/scripts/build/verify-daemon-compat.sh" "${daemon_bin}" "${daemon_arch}" "${daemon_glibc}"

echo "artifact verified: ${artifact_root}"
