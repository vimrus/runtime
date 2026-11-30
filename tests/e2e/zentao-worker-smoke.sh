#!/usr/bin/env bash
#
# Joint worker-mode smoke test for a ZenTao package or direct source tree.
# It verifies worker startup, each configured worker entry, worker restart and
# the ionCube loader without requiring application database installation.
#
# Usage: zentao-worker-smoke.sh <app-package|app-dir>
# Optional: ZENTAO_WORKER_ENTRIES=index.php,api.php,bridge.php
# Optional: ZENTAO_WORKER_REQUEST_ROUNDS=3
# Optional: ZENTAO_WORKER_SOAK_ROUNDS=0
# Optional: ZENTAO_WORKER_SOAK_SECONDS=0
# Optional: ZENTAO_WORKER_SOAK_SAMPLE_SECONDS=30
# Optional: ZENTAO_WORKER_SOAK_INTERVAL_SECONDS=0
# Optional: ZENTAO_WORKER_RSS_LIMIT_MB=0
# Optional: ZENTAO_WORKER_CONCURRENCY=0
# Optional: ZENTAO_WORKER_SESSION_ISOLATION=0
# Optional: ZENTAO_WORKER_EXCEPTION_RECOVERY=0
# Optional: ZENTAO_WORKER_DIRECT_APP=0
# Optional: ZENTAO_WORKER_HOST_NETWORK=0
# Optional: ZENTAO_WORKER_PORT=8080
# Optional: ZENTAO_WORKER_EXTRA_PATHS="/index.php?m=user&f=login|/index.php?m=my&f=index"
# Optional: ZENTAO_WORKER_ALLOWED_STATUSES=200,301,302
# Optional: ZENTAO_WORKER_REQUIRE_CLEAN_LOG=0
# Optional: ZENTAO_WORKER_VERBOSE=0
# Optional: ZENTAO_WORKER_CODE_RELOAD=0
# Optional: ZENTAO_WORKER_HEADER_ISOLATION=0
# Optional: ZENTAO_WORKER_FILE_INTERCEPT_PROBE=0
# Optional: ZENTAO_WORKER_BENCHMARK=0
# Optional: ZENTAO_WORKER_PAGE_MATRIX=0
# Optional: ZENTAO_WORKER_LOGIN_ACCOUNT=admin
# Optional: ZENTAO_WORKER_LOGIN_PASSWORD=...
# Optional: ZENTAO_WORKER_URL_PREFIX=pms
# Optional: ZENTAO_WORKER_KEEP_DIAGNOSTICS=0

set -Eeuo pipefail

if [[ $# -ne 1 ]]; then
    echo "usage: zentao-worker-smoke.sh <app-package|app-dir>" >&2
    exit 2
fi

readonly repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
source "${repo_root}/scripts/build/common.sh"

readonly app_input="$1"
readonly runtime_binary="${ZENTAO_RUNTIME_BINARY:-}"
readonly work="$(mktemp -d)"
readonly container="zentao-worker-app-${RANDOM}-$$"
readonly direct_app="${ZENTAO_WORKER_DIRECT_APP:-0}"
readonly host_network="${ZENTAO_WORKER_HOST_NETWORK:-0}"
readonly worker_port="${ZENTAO_WORKER_PORT:-8080}"
readonly extra_paths_raw="${ZENTAO_WORKER_EXTRA_PATHS:-}"
readonly allowed_statuses_raw="${ZENTAO_WORKER_ALLOWED_STATUSES:-200,301,302}"
readonly require_clean_log="${ZENTAO_WORKER_REQUIRE_CLEAN_LOG:-0}"
readonly verbose="${ZENTAO_WORKER_VERBOSE:-0}"
readonly code_reload="${ZENTAO_WORKER_CODE_RELOAD:-0}"
readonly header_isolation="${ZENTAO_WORKER_HEADER_ISOLATION:-0}"
readonly file_intercept_probe="${ZENTAO_WORKER_FILE_INTERCEPT_PROBE:-0}"
readonly benchmark="${ZENTAO_WORKER_BENCHMARK:-0}"
readonly page_matrix="${ZENTAO_WORKER_PAGE_MATRIX:-0}"
readonly login_account="${ZENTAO_WORKER_LOGIN_ACCOUNT:-}"
readonly login_password="${ZENTAO_WORKER_LOGIN_PASSWORD:-}"
readonly url_prefix="${ZENTAO_WORKER_URL_PREFIX-pms}"
readonly keep_diagnostics="${ZENTAO_WORKER_KEEP_DIAGNOSTICS:-0}"
IFS=',' read -r -a allowed_statuses <<<"${allowed_statuses_raw}"
for status_code in "${allowed_statuses[@]}"; do
    if [[ ! "${status_code}" =~ ^[1-5][0-9][0-9]$ ]]; then
        echo "worker allowed status is invalid: ${status_code}" >&2
        exit 2
    fi
done
IFS=',' read -r -a worker_entry_list <<< "${ZENTAO_WORKER_ENTRIES:-index.php}"
worker_entries_toml=""
worker_threads_toml=""
expected_worker_threads=0
for entry in "${worker_entry_list[@]}"; do
    if [[ ! "${entry}" =~ ^(index|api|bridge)\.php$ ]]; then
        echo "unsupported worker entry: ${entry}" >&2
        exit 2
    fi
    worker_entries_toml+="\"${entry}\","
    worker_threads_toml+="\"${entry}\" = 1,"
    expected_worker_threads=$((expected_worker_threads + 1))
done
worker_entries_toml="${worker_entries_toml%,}"
worker_threads_toml="${worker_threads_toml%,}"
readonly request_rounds="${ZENTAO_WORKER_REQUEST_ROUNDS:-3}"
readonly soak_rounds="${ZENTAO_WORKER_SOAK_ROUNDS:-0}"
readonly soak_seconds="${ZENTAO_WORKER_SOAK_SECONDS:-0}"
readonly soak_sample_seconds="${ZENTAO_WORKER_SOAK_SAMPLE_SECONDS:-30}"
readonly soak_interval_seconds="${ZENTAO_WORKER_SOAK_INTERVAL_SECONDS:-0}"
readonly rss_limit_mb="${ZENTAO_WORKER_RSS_LIMIT_MB:-0}"
readonly concurrency="${ZENTAO_WORKER_CONCURRENCY:-0}"
readonly session_isolation="${ZENTAO_WORKER_SESSION_ISOLATION:-0}"
readonly exception_recovery="${ZENTAO_WORKER_EXCEPTION_RECOVERY:-0}"
if [[ ! "${request_rounds}" =~ ^[1-9][0-9]*$ ]] ||
    [[ ! "${soak_rounds}" =~ ^[0-9]+$ ]] ||
    [[ ! "${soak_seconds}" =~ ^[0-9]+$ ]] ||
    [[ ! "${soak_sample_seconds}" =~ ^[1-9][0-9]*$ ]] ||
    [[ ! "${soak_interval_seconds}" =~ ^[0-9]+$ ]] ||
    [[ ! "${rss_limit_mb}" =~ ^[0-9]+$ ]] ||
    [[ ! "${concurrency}" =~ ^[0-9]+$ ]] ||
    [[ ! "${session_isolation}" =~ ^[01]$ ]] ||
    [[ ! "${exception_recovery}" =~ ^[01]$ ]] ||
    [[ ! "${direct_app}" =~ ^[01]$ ]] ||
    [[ ! "${host_network}" =~ ^[01]$ ]] ||
    [[ ! "${require_clean_log}" =~ ^[01]$ ]] ||
    [[ ! "${verbose}" =~ ^[01]$ ]] ||
    [[ ! "${code_reload}" =~ ^[01]$ ]] ||
    [[ ! "${header_isolation}" =~ ^[01]$ ]] ||
    [[ ! "${file_intercept_probe}" =~ ^[01]$ ]] ||
    [[ ! "${benchmark}" =~ ^[01]$ ]] ||
    [[ ! "${page_matrix}" =~ ^[01]$ ]] ||
    [[ ! "${url_prefix}" =~ ^[a-zA-Z0-9_-]*$ ]] ||
    [[ ! "${keep_diagnostics}" =~ ^[01]$ ]] ||
    [[ ! "${worker_port}" =~ ^[1-9][0-9]*$ ]] ||
    (( worker_port > 65535 )); then
    echo "worker request/soak rounds, soak seconds, RSS limit and concurrency must be non-negative integers, with request rounds and sample seconds at least 1; flags must be 0 or 1; port must be 1-65535" >&2
    exit 2
fi
if [[ "${direct_app}" == "1" && "${code_reload}" == "1" ]]; then
    echo "worker code reload probe requires a writable staged package, not direct source mode" >&2
    exit 2
fi
if [[ "${direct_app}" == "1" && "${exception_recovery}" == "1" ]]; then
    echo "worker exception recovery probe requires a writable staged package, not direct source mode" >&2
    exit 2
fi
if [[ "${direct_app}" == "1" && "${file_intercept_probe}" == "1" ]]; then
    echo "worker file intercept probe requires a writable staged package, not direct source mode" >&2
    exit 2
fi
if [[ "${page_matrix}" == "1" ]]; then
    if [[ -z "${login_account}" || -z "${login_password}" ]]; then
        echo "worker page matrix requires ZENTAO_WORKER_LOGIN_ACCOUNT and ZENTAO_WORKER_LOGIN_PASSWORD" >&2
        exit 2
    fi
    if [[ "${host_network}" != "1" ]]; then
        echo "worker page matrix requires ZENTAO_WORKER_HOST_NETWORK=1" >&2
        exit 2
    fi
fi
cleanup() {
    if [[ "${keep_diagnostics}" == "1" ]]; then
        echo "kept worker diagnostics: container=${container} work=${work}" >&2
        return
    fi
    docker rm --force "${container}" >/dev/null 2>&1 || true
    find "${work}" -mindepth 1 -delete 2>/dev/null || true
    rmdir "${work}" 2>/dev/null || true
}
trap cleanup EXIT

if [[ -n "${runtime_binary}" && ! -x "${runtime_binary}" ]]; then
    echo "ZENTAO_RUNTIME_BINARY is not executable: ${runtime_binary}" >&2
    exit 2
fi

worker_curl() {
    if [[ "${host_network}" == "1" ]]; then
        curl "$@"
    else
        docker exec "${container}" curl "$@"
    fi
}

dump_worker_diagnostics() {
    docker logs "${container}" 2>&1 | tail -200 >&2 || true
    docker exec "${container}" sh -c '
        for log_file in /shared/logs/*; do
            [ -f "${log_file}" ] || continue
            echo "application log: ${log_file}" >&2
            tail -200 "${log_file}" >&2
        done
        for log_dir in /shared/data/apps/*/observability/raw-logs /shared/tmp-local/*/log /shared/app/*/tmp/log; do
            [ -d "${log_dir}" ] || continue
            for log_file in "${log_dir}"/*; do
                [ -f "${log_file}" ] || continue
                echo "application log: ${log_file}" >&2
                tail -200 "${log_file}" >&2
            done
        done
    ' 2>&2 || true
}

if [[ "${direct_app}" == "1" ]]; then
    staged_release="$(cd "${app_input}" && pwd)"
    web_root="${staged_release}/www"
    mkdir -p "${work}/shared/config" "${work}/shared/data" "${work}/shared/tmp-local" "${work}/shared/logs"
    if [[ ! -f "${web_root}/index.php" ]]; then
        echo "direct application is missing www/index.php: ${staged_release}" >&2
        exit 1
    fi
else
    web_root="$("${repo_root}/scripts/ci/stage-app-package.sh" "${app_input}" "${work}/app")"
    staged_release="$(dirname "${web_root}")"
    if [[ -f "${staged_release}/www/index.php" ]]; then
        "${repo_root}/scripts/ci/patch-classic-mode.sh" "${staged_release}" >/dev/null
    fi
fi

if [[ "${code_reload}" == "1" ]]; then
    printf '%s\n' "<?php return 'v1';" > "${web_root}/worker-code-version.php"
fi

if [[ "${exception_recovery}" == "1" ]]; then
    php -r '
$file    = $argv[1];
$source  = file_get_contents($file);
$probe   = "        if(isset(\$_GET[\"throw\"])) throw new RuntimeException(\"worker exception probe\");\n\n";
$anchor  = "\$app->setStartTime(getTime());";
if(str_contains($source, $anchor))
{
    $updated = str_replace($anchor, $anchor . "\n" . $probe, $source, $count);
}
else
{
    $updated = preg_replace("/(    try\\n    \\{\\n)/", "$1" . $probe, $source, 1, $count);
}
if($updated === null || $count !== 1 || file_put_contents($file, $updated) === false) exit(1);
' "${web_root}/index.php"
fi

cat > "${work}/runtime.toml" <<EOF
schemaVersion = 1

[runtime]
controlSocket = "/tmp/zentao.sock"
pidFile = "/tmp/zentao.pid"
drainTimeout = "10s"

[web]
listen = "127.0.0.1:${worker_port}"
threads = 4
maxWaitTime = "10s"
readHeaderTimeout = "10s"
idleTimeout = "30s"
maxHeaderBytes = 16384

[[apps]]
id = "zentao"
path = "/"
dir = "/shared/app/zentaopms"
webRoot = "www"
enabled = true
worker = true
workerEntries = [${worker_entries_toml}]
workerThreads = { ${worker_threads_toml} }

[queue]
enabled = false

[observability]
enabled = false

[olap]
enabled = false
EOF

runtime_args=()
if [[ -n "${runtime_binary}" ]]; then
    runtime_args+=(--volume "$(cd "$(dirname "${runtime_binary}")" && pwd)/$(basename "${runtime_binary}"):/tmp/zentao-current:ro")
fi

shared_args=(--volume "${work}/app:/shared:rw")
if [[ "${direct_app}" == "1" ]]; then
    shared_args=(
        --volume "${work}/shared:/shared:rw"
        --volume "${staged_release}:/shared/app/zentaopms:ro"
    )
fi

network_args=()
if [[ "${host_network}" == "1" ]]; then
    network_args=(--network host)
fi

docker run --detach --name "${container}" \
    "${network_args[@]}" \
    --entrypoint sh \
    "${shared_args[@]}" \
    --volume "${work}/runtime.toml:/runtime-config/runtime.toml:ro" \
    "${runtime_args[@]}" \
    "${RUNTIME_IMAGE}" \
    -c 'mkdir -p /shared/bin /shared/config/php /shared/data /shared/tmp-local /shared/logs; [ -e /shared/bin/php ] || ln -s /opt/zentao/bin/php /shared/bin/php; [ -e /shared/lib ] || ln -s /opt/zentao/lib /shared/lib; cp /runtime-config/runtime.toml /shared/config/runtime.toml && sed "s#\${ZENTAO_RUNTIME_PHP_ROOT}#/opt/zentao#g" /opt/zentao/config/php/php.ini > /shared/config/php/php.ini && if [ -x /tmp/zentao-current ]; then exec env LD_LIBRARY_PATH=/opt/zentao/bin/php/lib /tmp/zentao-current serve --install-root /shared; else exec zentao serve --install-root /shared; fi' >/dev/null

ready=0
for _ in $(seq 1 30); do
    if worker_curl --fail --silent "http://127.0.0.1:${worker_port}/_runtime/readiness" >/dev/null 2>&1; then
        ready=1
        break
    fi
    sleep 1
done
if [[ "${ready}" != "1" ]]
then
    echo "worker runtime did not become ready; container logs follow:" >&2
    dump_worker_diagnostics
    exit 1
fi

docker exec "${container}" zentao php-cli -- -r 'exit(extension_loaded("ionCube Loader") ? 0 : 1);'

check_worker_entries() {
    local entry path code extra_path
    for entry in "${worker_entry_list[@]}"; do
        path="/"
        if [[ "${entry}" != "index.php" ]]; then
            path="/${entry}"
        fi
        for _ in $(seq 1 "${request_rounds}"); do
            code="$(worker_curl --silent --output /dev/null --write-out '%{http_code}' "http://127.0.0.1:${worker_port}${path}")"
            if ! worker_status_allowed "${code}"; then
                echo "unexpected worker ${entry} status code at ${path}: ${code}" >&2
                dump_worker_diagnostics
                exit 1
            fi
            if (( verbose == 1 )); then
                echo "worker ${entry} ${path}: HTTP ${code}"
            fi
        done
    done

    if [[ -n "${extra_paths_raw}" ]]; then
        IFS='|' read -r -a extra_paths <<<"${extra_paths_raw}"
        for extra_path in "${extra_paths[@]}"; do
            if [[ "${extra_path}" != /* ]]; then
                echo "worker extra path must start with /: ${extra_path}" >&2
                exit 2
            fi
            code="$(worker_curl --silent --output /dev/null --write-out '%{http_code}' "http://127.0.0.1:${worker_port}${extra_path}")"
            if ! worker_status_allowed "${code}"; then
                echo "unexpected worker extra path status code at ${extra_path}: ${code}" >&2
                dump_worker_diagnostics
                exit 1
            fi
            if (( verbose == 1 )); then
                echo "worker extra path ${extra_path}: HTTP ${code}"
            fi
        done
    fi
}

worker_status_allowed() {
    local candidate="$1" allowed
    for allowed in "${allowed_statuses[@]}"; do
        if [[ "${candidate}" == "${allowed}" ]]; then
            return 0
        fi
    done
    return 1
}

check_worker_entries

if (( file_intercept_probe == 1 )); then
    probe_name="runtime-file-intercept-probe"
    probe_php="${web_root}/${probe_name}.php"
    probe_file="${web_root}/data/${probe_name}.bin"
    probe_body="${work}/${probe_name}.body"
    probe_headers="${work}/${probe_name}.headers"
    mkdir -p "$(dirname "${probe_file}")"
    printf 'runtime-file-intercept\000probe\n' > "${probe_file}"
    cat > "${probe_php}" <<'PHP'
<?php
require __DIR__ . '/../framework/server.class.php';
header('Content-Type: application/octet-stream');
requestServer::emitFile(array(
    'path'      => __DIR__ . '/data/runtime-file-intercept-probe.bin',
    'chunkSize' => 8192,
));
PHP
    worker_curl --silent --show-error \
        --dump-header "${probe_headers}" \
        --output "${probe_body}" \
        "http://127.0.0.1:${worker_port}/${probe_name}.php"
    cmp -s "${probe_file}" "${probe_body}"
    if grep -qi '^X-Zentao-Runtime-File:' "${probe_headers}"; then
        echo "worker file intercept private header leaked to the client" >&2
        exit 1
    fi
    echo "worker file intercept passed: Caddy streamed the original bytes"
fi

if (( header_isolation == 1 )); then
    if ! printf '%s\n' "${worker_entry_list[@]}" | grep -qx 'bridge.php'; then
        echo "worker header isolation requires bridge.php in workerEntries" >&2
        exit 2
    fi
    first_headers="$(worker_curl --silent --dump-header - --output /dev/null "http://127.0.0.1:${worker_port}/bridge.php")"
    second_headers="$(worker_curl --silent --dump-header - --output /dev/null --request POST "http://127.0.0.1:${worker_port}/bridge.php?endpoint=missing")"
    if ! grep -qi '^HTTP/.* 405' <<<"${first_headers}" || ! grep -qi '^Allow: POST' <<<"${first_headers}"; then
        echo "bridge header isolation probe did not receive 405 with Allow" >&2
        exit 1
    fi
    if ! grep -qi '^HTTP/.* 404' <<<"${second_headers}"; then
        echo "bridge header isolation follow-up did not receive 404" >&2
        exit 1
    fi
    if grep -qi '^Allow:' <<<"${second_headers}"; then
        echo "bridge Allow header leaked into the next request" >&2
        exit 1
    fi
    echo "worker header isolation passed: 405 Allow -> 404 without Allow"
fi

if (( code_reload == 1 )); then
    code_before="$(worker_curl --silent --show-error "http://127.0.0.1:${worker_port}/")"
    if ! grep -F '"codeVersion":"v1"' <<<"${code_before}" >/dev/null; then
        echo "worker did not load initial code version" >&2
        exit 1
    fi
    printf '%s\n' "<?php return 'v2';" > "${web_root}/worker-code-version.php"
    code_stale="$(worker_curl --silent --show-error "http://127.0.0.1:${worker_port}/")"
    if ! grep -F '"codeVersion":"v1"' <<<"${code_stale}" >/dev/null; then
        echo "worker unexpectedly reloaded code before restart" >&2
        exit 1
    fi
    echo "worker code reload probe staged: current=v1, disk=v2"
fi

if (( exception_recovery == 1 )); then
    failure_code="$(worker_curl --silent --output /dev/null --write-out '%{http_code}' "http://127.0.0.1:${worker_port}/?throw=1")"
    if [[ "${failure_code}" == "000" || "${failure_code}" == "200" ]]; then
        echo "worker exception probe returned unexpected status: ${failure_code}" >&2
        exit 1
    fi
    ready_after_failure=0
    for _ in $(seq 1 30); do
        if worker_curl --fail --silent "http://127.0.0.1:${worker_port}/_runtime/readiness" >/dev/null 2>&1; then
            ready_after_failure=1
            break
        fi
        sleep 1
    done
    if [[ "${ready_after_failure}" != "1" ]]; then
        echo "worker runtime did not recover after exception" >&2
        exit 1
    fi
    check_worker_entries
    echo "worker exception recovery passed: status ${failure_code}"
fi

session_a_jar="/tmp/zentao-worker-session-a.cookies"
session_b_jar="/tmp/zentao-worker-session-b.cookies"
check_worker_sessions() {
    local body
    body="$(worker_curl --silent --show-error --cookie "${session_a_jar}" --cookie-jar "${session_a_jar}" "http://127.0.0.1:${worker_port}/?sessionGet=1")"
    if ! grep -F '"session":"alpha"' <<<"${body}" >/dev/null; then
        echo "worker session A is missing or crossed after request/restart" >&2
        exit 1
    fi
    body="$(worker_curl --silent --show-error --cookie "${session_b_jar}" --cookie-jar "${session_b_jar}" "http://127.0.0.1:${worker_port}/?sessionGet=1")"
    if ! grep -F '"session":"beta"' <<<"${body}" >/dev/null; then
        echo "worker session B is missing or crossed after request/restart" >&2
        exit 1
    fi
}

if (( session_isolation == 1 )); then
    worker_curl --silent --show-error --cookie-jar "${session_a_jar}" "http://127.0.0.1:${worker_port}/?sessionSet=alpha" >/dev/null
    worker_curl --silent --show-error --cookie-jar "${session_b_jar}" "http://127.0.0.1:${worker_port}/?sessionSet=beta" >/dev/null
    check_worker_sessions
    echo "worker session isolation passed before restart"
fi

if (( page_matrix == 1 )); then
    url_base=""
    if [[ -n "${url_prefix}" ]]; then url_base="/${url_prefix}"; fi
    auth_cookie="${work}/authenticated.cookies"
    touch "${auth_cookie}"
    rand="$(worker_curl --silent --show-error --cookie "${auth_cookie}" --cookie-jar "${auth_cookie}" "http://127.0.0.1:${worker_port}${url_base}/index.php?m=user&f=refreshRandom")"
    rand="${rand//$'\r'/}"
    rand="${rand//$'\n'/}"
    rand="${rand//\"/}"
    if [[ -z "${rand}" ]]; then
        echo "worker page matrix could not obtain a login random value" >&2
        dump_worker_diagnostics
        exit 1
    fi

    password_md5="$(printf '%s' "${login_password}" | md5sum | awk '{print $1}')"
    password_hash="$(printf '%s' "${password_md5}${rand}" | md5sum | awk '{print $1}')"
    login_response="$(worker_curl --silent --show-error \
        --cookie "${auth_cookie}" \
        --cookie-jar "${auth_cookie}" \
        --referer "http://127.0.0.1:${worker_port}${url_base}/" \
        --header 'X-Requested-With: XMLHttpRequest' \
        --data-urlencode "account=${login_account}" \
        --data-urlencode "password=${password_hash}" \
        --data-urlencode "passwordStrength=4" \
        --data-urlencode "referer=/" \
        --data-urlencode "verifyRand=${rand}" \
        --data-urlencode "keepLogin=0" \
        --data-urlencode "captcha=" \
        "http://127.0.0.1:${worker_port}${url_base}/index.php?m=user&f=login")"
    if ! grep -F '"result":"success"' <<<"${login_response}" >/dev/null; then
        echo "worker page matrix login failed: ${login_response}" >&2
        dump_worker_diagnostics
        exit 1
    fi

    if ! bash "${repo_root}/tests/e2e/zentao-worker-page-matrix.sh" "http://127.0.0.1:${worker_port}${url_base}" "${auth_cookie}"; then
        dump_worker_diagnostics
        exit 1
    fi
fi

if (( concurrency > 0 )); then
    probe_pids=()
    for probe in $(seq 1 "${concurrency}"); do
        worker_curl --silent --show-error \
            "http://127.0.0.1:${worker_port}/?probe=${probe}&delay=10000" \
            > "${work}/probe-${probe}.json" &
        probe_pids+=("$!")
    done
    for pid in "${probe_pids[@]}"; do
        wait "${pid}"
    done
    for probe in $(seq 1 "${concurrency}"); do
        if ! grep -F "\"probe\":\"${probe}\"" "${work}/probe-${probe}.json" >/dev/null; then
            echo "worker concurrent response ${probe} crossed requests" >&2
            exit 1
        fi
    done
    echo "worker concurrency isolation passed: ${concurrency} interleaved requests"
fi

worker_rss_kb() {
    docker exec "${container}" awk '/^VmRSS:/{print $2}' /proc/1/status
}

if (( soak_rounds > 0 || soak_seconds > 0 )); then
    baseline_rss_kb="$(worker_rss_kb)"
    soak_started="$(date +%s)"
    last_sample="${soak_started}"
    soak_round=0
    while true; do
        soak_round=$((soak_round + 1))
        check_worker_entries
        now="$(date +%s)"
        if (( now - last_sample >= soak_sample_seconds )); then
            echo "worker soak round ${soak_round}, elapsed $((now - soak_started))s: $(worker_rss_kb) KiB RSS"
            last_sample="${now}"
        fi
        if (( soak_rounds > 0 && soak_round >= soak_rounds )); then
            break
        fi
        if (( soak_seconds > 0 && now - soak_started >= soak_seconds )); then
            break
        fi
        if (( soak_interval_seconds > 0 )); then
            sleep "${soak_interval_seconds}"
        fi
    done
    final_rss_kb="$(worker_rss_kb)"
    rss_growth_kb=$((final_rss_kb - baseline_rss_kb))
    soak_finished="$(date +%s)"
    echo "worker soak RSS growth: ${rss_growth_kb} KiB over ${soak_round} rounds and $((soak_finished - soak_started))s"
    if (( rss_limit_mb > 0 && rss_growth_kb > rss_limit_mb * 1024 )); then
        echo "worker soak RSS grew by ${rss_growth_kb} KiB, limit is $((rss_limit_mb * 1024)) KiB" >&2
        exit 1
    fi
fi

if [[ -n "${runtime_binary}" ]]; then
    restart_result="$(docker exec "${container}" env LD_LIBRARY_PATH=/opt/zentao/bin/php/lib /tmp/zentao-current worker-restart --control-socket /tmp/zentao.sock)"
else
    restart_result="$(docker exec "${container}" zentao worker-restart --control-socket /tmp/zentao.sock)"
fi
if ! grep -F '"restarted":true' <<<"${restart_result}" >/dev/null ||
    ! grep -F "\"workerThreads\":${expected_worker_threads}" <<<"${restart_result}" >/dev/null; then
    echo "unexpected worker restart result: ${restart_result}" >&2
    exit 1
fi

check_worker_entries

if (( code_reload == 1 )); then
    code_after="$(worker_curl --silent --show-error "http://127.0.0.1:${worker_port}/")"
    if ! grep -F '"codeVersion":"v2"' <<<"${code_after}" >/dev/null; then
        echo "worker did not reload code after restart" >&2
        exit 1
    fi
    echo "worker code reload after restart passed: current=v2"
fi

if (( session_isolation == 1 )); then
    check_worker_sessions
    echo "worker session persistence passed after restart"
fi

if (( benchmark == 1 )); then
    benchmark_samples=()
    for _ in $(seq 1 30); do
        for entry in "${worker_entry_list[@]}"; do
            path="/"
            if [[ "${entry}" != "index.php" ]]; then path="/${entry}"; fi
            benchmark_samples+=("$(worker_curl --silent --output /dev/null --write-out '%{time_total}' "http://127.0.0.1:${worker_port}${path}")")
        done
    done
    printf '%s\n' "${benchmark_samples[@]}" | php -r '
$values = array_map("floatval", array_filter(file("php://stdin", FILE_IGNORE_NEW_LINES | FILE_SKIP_EMPTY_LINES)));
sort($values, SORT_NUMERIC);
if(!$values) { fwrite(STDERR, "worker benchmark has no samples\n"); exit(1); }
$pct = static function(float $p) use ($values): float {
    return $values[(int)ceil((count($values) - 1) * $p)] * 1000;
};
printf("worker HTTP benchmark: requests=%d p50=%.2fms p95=%.2fms\n", count($values), $pct(0.50), $pct(0.95));
'
fi

if (( require_clean_log == 1 )); then
    worker_log="$(docker logs "${container}" 2>&1 || true)"
    if grep -E 'PHP (Fatal error|Parse error)|PHP Fatal error|Uncaught |(web|api) request failed:|bridge: |bridge close:' <<<"${worker_log}" >/dev/null; then
        echo "worker log contains request failures:" >&2
        grep -E 'PHP (Fatal error|Parse error)|PHP Fatal error|Uncaught |(web|api) request failed:|bridge: |bridge close:' <<<"${worker_log}" | tail -100 >&2
        exit 1
    fi
    application_error_log="$(docker exec "${container}" sh -c '
        find /shared/data/apps /shared/tmp-local -type f \( -name "error-*.jsonl" -o -name "error-*.log" -o -name "error-*.log.php" \) -print -exec cat {} \; 2>/dev/null
    ')"
    if grep -E '"level":"(error|warning)"|^.*(PHP Fatal error|Uncaught )' <<<"${application_error_log}" >/dev/null; then
        echo "worker application log contains errors or warnings:" >&2
        tail -200 <<<"${application_error_log}" >&2
        exit 1
    fi
    echo "worker log clean check passed"
fi

echo "ZenTao worker smoke passed: ${web_root}"
