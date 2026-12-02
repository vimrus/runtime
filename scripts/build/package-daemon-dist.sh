#!/usr/bin/env bash
set -Eeuo pipefail

if [[ $# -ne 2 ]]; then
    echo "usage: package-daemon-dist.sh <artifact-root> <output-dir>" >&2
    exit 2
fi

artifact_root="$1"
output_dir="$2"
readonly version="${ZENTAO_DAEMON_VERSION:-1.0.0}"

for required in zip unzip sha256sum; do
    command -v "${required}" >/dev/null 2>&1 || {
        echo "package-daemon-dist: required command not found: ${required}" >&2
        exit 1
    }
done

artifact_root="$(cd "${artifact_root}" && pwd)"
mkdir -p "${output_dir}"
output_dir="$(cd "${output_dir}" && pwd)"
readonly artifact_root output_dir
rm -f \
    "${output_dir}/linux-amd64.zip" \
    "${output_dir}/linux-arm64.zip" \
    "${output_dir}/windows-amd64.zip" \
    "${output_dir}/SHA256SUMS" \
    "${output_dir}/README.md"

package_artifact() {
    local platform="$1"
    local binary="$2"
    local source_path="${artifact_root}/${platform}/${binary}"

    [[ -f "${source_path}" ]] || {
        echo "package-daemon-dist: missing artifact: ${source_path}" >&2
        exit 1
    }

    (
        cd "${artifact_root}/${platform}"
        zip -q -9 "${output_dir}/${platform}.zip" "${binary}"
    )

    local entries
    entries="$(unzip -Z1 "${output_dir}/${platform}.zip" | sed '/^$/d' | sort)"
    [[ "${entries}" == "${binary}" ]] || {
        echo "package-daemon-dist: ${platform}.zip must contain only ${binary}, got: ${entries}" >&2
        exit 1
    }
}

package_artifact linux-amd64 daemon
package_artifact linux-arm64 daemon
package_artifact windows-amd64 daemon.exe

(
    cd "${output_dir}"
    sha256sum linux-amd64.zip linux-arm64.zip windows-amd64.zip > SHA256SUMS
)

cat > "${output_dir}/README.md" <<EOF
# ZenTao daemon distribution

Version: \`${version}\`

| Archive | Platform | Executable |
| --- | --- | --- |
| \`linux-amd64.zip\` | Linux x86_64 | \`daemon\` |
| \`linux-arm64.zip\` | Linux AArch64 | \`daemon\` |
| \`windows-amd64.zip\` | Windows x86_64 | \`daemon.exe\` |

Linux binaries use glibc 2.17 as the compatibility baseline and statically link the C++ runtime.
The Windows binary uses the UCRT and has no MinGW DLL, libc++, or Visual C++ runtime DLL dependency.
EOF

echo "daemon distribution created: ${output_dir}" >&2
