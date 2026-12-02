<#
.SYNOPSIS
Builds the standalone Windows amd64 ZenTao daemon with the locked
LLVM-MinGW UCRT toolchain and the locked DuckDB Windows static libraries.

.PARAMETER Output
Destination path for daemon.exe.
#>
param(
    [string]$Output = "dist/daemon-windows-amd64/daemon.exe"
)

$ErrorActionPreference = "Stop"
$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
$Lock = Get-Content (Join-Path $RepoRoot "versions.lock.json") -Raw | ConvertFrom-Json
$Toolchain = $Lock.daemon.windows_amd64.llvm_mingw
if (-not $Toolchain.url -or -not $Toolchain.sha256) {
    throw "Windows LLVM-MinGW toolchain is not locked in versions.lock.json"
}

function Get-VerifiedFile {
    param([string]$Url, [string]$Sha256, [string]$Destination)

    if (-not (Test-Path $Destination)) {
        Invoke-WebRequest -UseBasicParsing -Uri $Url -OutFile $Destination
    }
    $actual = (Get-FileHash -Algorithm SHA256 $Destination).Hash.ToLowerInvariant()
    if ($actual -ne $Sha256.ToLowerInvariant()) {
        throw "SHA256 mismatch for ${Url}: expected $Sha256 got $actual"
    }
}

$CacheRoot = Join-Path $RepoRoot ".cache\daemon-windows"
$Archive = Join-Path $CacheRoot "llvm-mingw-$($Toolchain.version).zip"
$ToolchainRoot = Join-Path $CacheRoot "llvm-mingw-$($Toolchain.version)"
New-Item -ItemType Directory -Force -Path $CacheRoot | Out-Null
Get-VerifiedFile $Toolchain.url $Toolchain.sha256 $Archive

$Compiler = Get-ChildItem -Path $ToolchainRoot -Recurse -Filter "x86_64-w64-mingw32-clang.exe" -File -ErrorAction SilentlyContinue |
    Select-Object -First 1
if (-not $Compiler) {
    New-Item -ItemType Directory -Force -Path $ToolchainRoot | Out-Null
    Expand-Archive -Path $Archive -DestinationPath $ToolchainRoot -Force
    $Compiler = Get-ChildItem -Path $ToolchainRoot -Recurse -Filter "x86_64-w64-mingw32-clang.exe" -File |
        Select-Object -First 1
}
if (-not $Compiler) {
    throw "x86_64-w64-mingw32-clang.exe was not found after extracting LLVM-MinGW"
}

$ToolchainBin = $Compiler.Directory.FullName
$env:PATH = "$ToolchainBin;$env:PATH"
$env:CC = $Compiler.FullName
$env:CXX = (Join-Path $ToolchainBin "x86_64-w64-mingw32-clang++.exe")
$env:AR = (Join-Path $ToolchainBin "llvm-ar.exe")
$env:RANLIB = (Join-Path $ToolchainBin "llvm-ranlib.exe")
$env:RC = (Join-Path $ToolchainBin "llvm-windres.exe")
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

    & go build `
        -buildvcs=false `
        -tags "duckdb" `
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

$ReadObj = Join-Path $ToolchainBin "llvm-readobj.exe"
$Imports = (& $ReadObj --coff-imports $OutputPath | Out-String)
if ($LASTEXITCODE -ne 0) { throw "llvm-readobj failed for $OutputPath" }
if ($Imports -notmatch "KERNEL32\.dll") { throw "daemon.exe does not import KERNEL32.dll" }
if ($Imports -match "(?i)(vcruntime|msvcp|libstdc\+\+|libgcc|libwinpthread)") {
    throw "daemon.exe has a non-system C/C++ runtime dependency"
}

Write-Host "Windows daemon built: $OutputPath"
Write-Host "Toolchain: LLVM-MinGW $($Toolchain.version) UCRT"
Write-Host "Version: $VersionOutput"
