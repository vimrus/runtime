#!/usr/bin/env bash
# This file is sourced by compatibility build helpers running in manylinux.

enable_compat_toolchain() {
    local -a candidates=()
    local candidate
    local nounset_enabled=0

    case "$-" in
        *u*) nounset_enabled=1 ;;
    esac

    shopt -s nullglob
    candidates=(/opt/rh/gcc-toolset-*/enable /opt/rh/devtoolset-*/enable)
    shopt -u nullglob

    if ((${#candidates[@]})); then
        while IFS= read -r candidate; do
            if [[ -f "${candidate}" ]]; then
                set +u
                # shellcheck disable=SC1090
                source "${candidate}"
                if ((nounset_enabled)); then
                    set -u
                fi
                return
            fi
        done < <(printf '%s\n' "${candidates[@]}" | sort -rV)
    fi

    command -v gcc >/dev/null 2>&1 || {
        echo "compatibility build: no C compiler found" >&2
        return 1
    }
}

find_compat_python() {
    local candidate
    for candidate in /opt/python/cp*/bin/python /usr/local/bin/python3* /usr/bin/python3; do
        if [[ -x "${candidate}" ]]; then
            printf '%s\n' "${candidate}"
            return
        fi
    done
    return 1
}
