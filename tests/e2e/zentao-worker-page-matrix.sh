#!/usr/bin/env bash
#
# Verify a logged-in ZenTao worker against the stable 12-page GET matrix.
#
# Usage: zentao-worker-page-matrix.sh <base-url> <cookie-jar>
# Optional: ZENTAO_PAGE_MATRIX_ROUNDS=1
# Optional: ZENTAO_PAGE_MATRIX_PATHS="/path?query|/path?query"
# Optional: ZENTAO_PAGE_MATRIX_MIN_BYTES=1000
# Optional: ZENTAO_PAGE_MATRIX_REQUIRE_ACCOUNT=1
# Optional: ZENTAO_PAGE_MATRIX_WARMUP=1
# Optional: ZENTAO_PAGE_MATRIX_VERBOSE=0
# Optional: ZENTAO_PAGE_MATRIX_BENCH_LOG=/path/to/worker-benchmark.jsonl

set -Eeuo pipefail

if [[ $# -ne 2 ]]; then
    echo "usage: zentao-worker-page-matrix.sh <base-url> <cookie-jar>" >&2
    exit 2
fi

readonly base_url="${1%/}"
readonly cookie_jar="$2"
readonly rounds="${ZENTAO_PAGE_MATRIX_ROUNDS:-1}"
readonly min_bytes="${ZENTAO_PAGE_MATRIX_MIN_BYTES:-1000}"
readonly require_account="${ZENTAO_PAGE_MATRIX_REQUIRE_ACCOUNT:-1}"
readonly warmup="${ZENTAO_PAGE_MATRIX_WARMUP:-1}"
readonly verbose="${ZENTAO_PAGE_MATRIX_VERBOSE:-0}"
readonly bench_log="${ZENTAO_PAGE_MATRIX_BENCH_LOG:-}"
readonly default_paths='/index.php?m=index&f=index|/index.php?m=product&f=browse&productID=1|/index.php?m=program&f=browse|/index.php?m=project&f=browse&projectID=2|/index.php?m=project&f=execution&projectID=2|/index.php?m=execution&f=task&executionID=3|/index.php?m=execution&f=bug&executionID=3|/index.php?m=project&f=bug&projectID=2|/index.php?m=project&f=build&projectID=2|/index.php?m=testcase&f=browse&productID=1|/index.php?m=testtask&f=browse&productID=1|/index.php?m=my&f=dynamic'
readonly paths_raw="${ZENTAO_PAGE_MATRIX_PATHS:-${default_paths}}"

if [[ ! -f "${cookie_jar}" ]]; then
    echo "cookie jar not found: ${cookie_jar}" >&2
    exit 2
fi
if [[ -n "${bench_log}" && ! -f "${bench_log}" ]]; then
    echo "benchmark log not found: ${bench_log}" >&2
    exit 2
fi
if [[ ! "${rounds}" =~ ^[1-9][0-9]*$ ]] ||
    [[ ! "${min_bytes}" =~ ^[0-9]+$ ]] ||
    [[ ! "${require_account}" =~ ^[01]$ ]] ||
    [[ ! "${warmup}" =~ ^[01]$ ]] ||
    [[ ! "${verbose}" =~ ^[01]$ ]]; then
    echo "rounds must be positive; min bytes non-negative; flags must be 0 or 1" >&2
    exit 2
fi

readonly work="$(mktemp -d)"
readonly request_cookies="${work}/cookies.txt"
cp "${cookie_jar}" "${request_cookies}"
cleanup() {
    find "${work}" -mindepth 1 -delete 2>/dev/null || true
    rmdir "${work}" 2>/dev/null || true
}
trap cleanup EXIT

IFS='|' read -r -a paths <<< "${paths_raw}"
if [[ ${#paths[@]} -eq 0 ]]; then
    echo "page matrix is empty" >&2
    exit 2
fi

requests=0
request_page() {
    local path="$1"
    local body="$2"
    local status bytes

    if [[ "${path}" != /* ]]; then
        echo "page path must start with /: ${path}" >&2
        exit 2
    fi

    status="$(curl --silent --show-error --max-time 30 \
        --cookie "${request_cookies}" \
        --cookie-jar "${request_cookies}" \
        --output "${body}" \
        --write-out '%{http_code}' \
        "${base_url}${path}")"
    bytes="$(wc -c < "${body}")"

    if [[ "${status}" != "200" ]]; then
        echo "page matrix request failed: ${path} returned HTTP ${status}" >&2
        exit 1
    fi
    if (( bytes < min_bytes )); then
        echo "page matrix response too small: ${path} returned ${bytes} bytes" >&2
        exit 1
    fi
    if [[ "${require_account}" == "1" ]] && ! grep -Eq '"account":"[^"]+"' "${body}"; then
        echo "page matrix request is not authenticated: ${path}" >&2
        exit 1
    fi

    requests=$((requests + 1))
    if (( verbose == 1 )); then
        echo "page ${path}: HTTP ${status}, ${bytes} bytes"
    fi
}

if (( warmup == 1 )); then
    for ((index = 0; index < ${#paths[@]}; index++)); do
        request_page "${paths[index]}" "${work}/warmup-${index}.html"
    done
    requests=0
fi

bench_start_line=0
if [[ -n "${bench_log}" ]]; then
    bench_start_line="$(wc -l < "${bench_log}")"
fi

for ((round = 1; round <= rounds; round++)); do
    for ((index = 0; index < ${#paths[@]}; index++)); do
        request_page "${paths[index]}" "${work}/page-${round}-${index}.html"
    done
done

echo "ZenTao worker page matrix passed: ${requests} authenticated requests across ${#paths[@]} pages"

if [[ -n "${bench_log}" ]]; then
    php -r '
$file  = $argv[1];
$start = (int)$argv[2];
$rows  = @file($file, FILE_IGNORE_NEW_LINES | FILE_SKIP_EMPTY_LINES) ?: array();
$pages = array();
$all   = array("createMs" => array(), "configMs" => array(), "langMs" => array(), "handlerMs" => array());
foreach(array_slice($rows, $start) as $line)
{
    $row = json_decode($line, true);
    if(!is_array($row) || empty($row["requestURI"])) continue;
    $uri = (string)$row["requestURI"];
    if(!isset($pages[$uri])) $pages[$uri] = array("createMs" => array(), "configMs" => array(), "langMs" => array(), "handlerMs" => array());
    foreach(array_keys($all) as $metric)
    {
        if(!isset($row[$metric]) || !is_numeric($row[$metric])) continue;
        $value = (float)$row[$metric];
        $pages[$uri][$metric][] = $value;
        $all[$metric][] = $value;
    }
}
if(!$pages)
{
    fwrite(STDERR, "page matrix benchmark has no new rows\n");
    exit(1);
}
$pct = static function(array $values, float $p): float {
    if(!$values) return 0.0;
    sort($values, SORT_NUMERIC);
    $index = (int)ceil((count($values) - 1) * $p);
    return $values[$index];
};
echo "page matrix benchmark pages=" . count($pages) . " rows=" . array_sum(array_map(fn($page) => max(array_map("count", $page)), $pages)) . PHP_EOL;
foreach($pages as $uri => $metrics)
{
    $count = max(array_map("count", $metrics));
    printf("%s requests=%d handler=%.2f/%.2fms create=%.2f/%.2fms config=%.2f/%.2fms lang=%.2f/%.2fms\n",
        $uri,
        $count,
        $pct($metrics["handlerMs"], 0.50), $pct($metrics["handlerMs"], 0.95),
        $pct($metrics["createMs"], 0.50), $pct($metrics["createMs"], 0.95),
        $pct($metrics["configMs"], 0.50), $pct($metrics["configMs"], 0.95),
        $pct($metrics["langMs"], 0.50), $pct($metrics["langMs"], 0.95)
    );
}
printf("overall requests=%d handler=%.2f/%.2fms create=%.2f/%.2fms config=%.2f/%.2fms lang=%.2f/%.2fms\n",
    max(array_map("count", $all)),
    $pct($all["handlerMs"], 0.50), $pct($all["handlerMs"], 0.95),
    $pct($all["createMs"], 0.50), $pct($all["createMs"], 0.95),
    $pct($all["configMs"], 0.50), $pct($all["configMs"], 0.95),
    $pct($all["langMs"], 0.50), $pct($all["langMs"], 0.95)
);
' "${bench_log}" "${bench_start_line}"
fi
