<#
.SYNOPSIS
Builds the standalone Windows amd64 ZenTao daemon with the locked WinLibs
GCC 14.2 UCRT toolchain and the locked DuckDB Windows static libraries.

.PARAMETER Output
Destination path for daemon.exe.

.PARAMETER ToolchainRoot
Optional directory containing the GCC toolchain. When omitted, the locked
WinLibs toolchain is downloaded and verified.
#>
param(
    [string]$Output = "dist/daemon-windows-amd64/daemon.exe",
    [string]$ToolchainRoot = ""
)

$ErrorActionPreference = "Stop"
$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
$Lock = Get-Content (Join-Path $RepoRoot "versions.lock.json") -Raw | ConvertFrom-Json
$ToolchainConfig = $Lock.daemon.windows_amd64
if (-not $ToolchainConfig.url -or -not $ToolchainConfig.sha256_url) {
    throw "Windows GCC toolchain is not locked in versions.lock.json"
}

if (-not $ToolchainRoot) {
    $CacheRoot = Join-Path $RepoRoot ".cache\daemon-windows"
    $Archive = Join-Path $CacheRoot "$($ToolchainConfig.toolchain).zip"
    $ToolchainRoot = Join-Path $CacheRoot $ToolchainConfig.toolchain
    New-Item -ItemType Directory -Force -Path $CacheRoot | Out-Null

    if (-not (Test-Path $Archive)) {
        Invoke-WebRequest -UseBasicParsing -Uri $ToolchainConfig.url -OutFile $Archive
    }
    $ChecksumText = (Invoke-WebRequest -UseBasicParsing -Uri $ToolchainConfig.sha256_url).Content
    $ChecksumMatch = [regex]::Match([string]$ChecksumText, "(?i)\b[0-9a-f]{64}\b")
    if (-not $ChecksumMatch.Success) { throw "Could not parse the WinLibs SHA256 checksum" }
    $Actual = (Get-FileHash -Algorithm SHA256 $Archive).Hash.ToLowerInvariant()
    if ($Actual -ne $ChecksumMatch.Value.ToLowerInvariant()) {
        throw "WinLibs SHA256 mismatch: expected $($ChecksumMatch.Value) got $Actual"
    }

    $Compiler = Get-ChildItem -Path $ToolchainRoot -Recurse -Filter "gcc.exe" -File -ErrorAction SilentlyContinue |
        Select-Object -First 1
    if (-not $Compiler) {
        New-Item -ItemType Directory -Force -Path $ToolchainRoot | Out-Null
        Expand-Archive -Path $Archive -DestinationPath $ToolchainRoot -Force
        $Compiler = Get-ChildItem -Path $ToolchainRoot -Recurse -Filter "gcc.exe" -File |
            Select-Object -First 1
    }
    if (-not $Compiler) { throw "gcc.exe was not found in the WinLibs archive" }
    $ToolchainRoot = $Compiler.Directory.FullName
}

if (-not (Test-Path $ToolchainRoot)) { throw "Windows GCC toolchain directory not found: $ToolchainRoot" }
$env:PATH = "$ToolchainRoot;$env:PATH"
$env:CC = (Join-Path $ToolchainRoot "gcc.exe")
$env:CXX = (Join-Path $ToolchainRoot "g++.exe")
$env:AR = (Join-Path $ToolchainRoot "ar.exe")
$env:RANLIB = (Join-Path $ToolchainRoot "ranlib.exe")
$env:RC = (Join-Path $ToolchainRoot "windres.exe")
foreach ($tool in @($env:CC, $env:CXX, $env:AR, $env:RANLIB, $env:RC)) {
    if (-not (Test-Path $tool)) { throw "Required UCRT64 tool is missing: $tool" }
}

$env:CGO_ENABLED = "1"
$env:GOOS = "windows"
$env:GOARCH = "amd64"
$env:GOAMD64 = "v1"
$env:GOTOOLCHAIN = "local"
$env:GOFLAGS = "-mod=readonly"
$env:CGO_CPPFLAGS = "-DDUCKDB_STATIC_BUILD"

$Version = if ($env:ZENTAO_DAEMON_VERSION) { $env:ZENTAO_DAEMON_VERSION } else { "1.0.0" }
$OutputPath = if ([System.IO.Path]::IsPathRooted($Output)) { $Output } else { Join-Path $RepoRoot $Output }
New-Item -ItemType Directory -Force -Path (Split-Path -Parent $OutputPath) | Out-Null

Push-Location $RepoRoot
try {
    & go mod download
    if ($LASTEXITCODE -ne 0) { throw "go mod download failed" }

    $WindowsBindings = (& go list -f "{{.Dir}}" github.com/duckdb/duckdb-go-bindings/lib/windows-amd64 | Out-String).Trim()
    if ($LASTEXITCODE -ne 0 -or -not $WindowsBindings) {
        throw "Windows DuckDB static bindings were not found"
    }
    $DuckDBLibraries = @(
        "-lduckdb_static",
        "-lduckdb_generated_extension_loader",
        "-lautocomplete_extension",
        "-lcore_functions_extension",
        "-licu_extension",
        "-ljson_extension",
        "-lparquet_extension",
        "-ltpcds_extension",
        "-ltpch_extension",
        "-lduckdb_fastpforlib",
        "-lduckdb_fmt",
        "-lduckdb_fsst",
        "-lduckdb_hyperloglog",
        "-lduckdb_mbedtls",
        "-lduckdb_miniz",
        "-lduckdb_pg_query",
        "-lduckdb_re2",
        "-lduckdb_skiplistlib",
        "-lduckdb_utf8proc",
        "-lduckdb_yyjson",
        "-lduckdb_zstd"
    ) -join " "
    $env:CGO_LDFLAGS = "-L$WindowsBindings -Wl,--start-group $DuckDBLibraries -lstdc++ -lwinpthread -lmingwex -lmingw32 -Wl,--end-group -lws2_32 -lwsock32 -lrstrtmgr -lbcrypt -static -static-libgcc -static-libstdc++"

    & go build `
        -buildvcs=false `
        -tags "duckdb duckdb_use_static_lib" `
        -trimpath `
        -ldflags "-s -w -X main.version=$Version" `
        -o $OutputPath `
        ./cmd/zentao-daemon
    if ($LASTEXITCODE -ne 0) { throw "Windows daemon build failed" }
} finally {
    Pop-Location
}

$VersionOutput = (& $OutputPath version | Out-String).Trim()
if ($LASTEXITCODE -ne 0 -or $VersionOutput -ne $Version) {
    throw "Windows daemon smoke test failed: expected version $Version, got $VersionOutput"
}

$Objdump = Join-Path $ToolchainRoot "objdump.exe"
$Imports = (& $Objdump -p $OutputPath | Out-String)
if ($LASTEXITCODE -ne 0) { throw "objdump failed for $OutputPath" }
if ($Imports -notmatch "KERNEL32\.dll") { throw "daemon.exe does not import KERNEL32.dll" }
if ($Imports -match "(?i)(vcruntime|msvcp|libstdc\+\+|libgcc|libwinpthread)") {
    throw "daemon.exe has a non-system C/C++ runtime dependency"
}

Write-Host "Windows daemon built: $OutputPath"
Write-Host "Toolchain: $($ToolchainConfig.toolchain)"
Write-Host "Version: $VersionOutput"
