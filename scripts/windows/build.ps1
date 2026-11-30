<#
.SYNOPSIS
Builds the ZenTao Runtime for Windows x86_64 using the locked PHP VS17 TS
artifacts and the self-maintained Go Host. Must run on a native Windows
runner with Visual Studio LLVM/Clang and Go installed.

.PARAMETER Staging
Output staging directory.

.PARAMETER SkipDuckDB
Skip the DuckDB source build (use only when a DuckDB cache already exists).
#>
param(
    [string]$Staging = "dist/runtime-windows-x64",
    [switch]$SkipDuckDB
)

$ErrorActionPreference = "Stop"
$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
$Lock = Get-Content (Join-Path $RepoRoot "versions.lock.json") -Raw | ConvertFrom-Json

if (-not $Lock.php.windows.runtime.url -or -not $Lock.php.windows.development.url) {
    throw "Windows PHP archives are not locked in versions.lock.json"
}
if (-not $Lock.ioncube.windows_x64.url) {
    throw "Windows ionCube Loader is not locked in versions.lock.json"
}
if (-not $Lock.apcu.windows_x64.url) {
    throw "Windows apcu extension is not locked in versions.lock.json"
}

$Work = Join-Path $RepoRoot ".cache\windows-build"
New-Item -ItemType Directory -Force -Path $Work, $Staging, (Join-Path $Staging "bin") | Out-Null
Remove-Item -Recurse -Force (Join-Path $Staging "bin\php") -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force -Path (Join-Path $Staging "bin\php") | Out-Null
Remove-Item -Recurse -Force (Join-Path $Staging "runtime") -ErrorAction SilentlyContinue
Remove-Item -Force (Join-Path $Staging "config\php.ini") -ErrorAction SilentlyContinue
Remove-Item -Recurse -Force (Join-Path $Staging "config\conf.d") -ErrorAction SilentlyContinue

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

$runtimeZip = Join-Path $Work "php-win.zip"
$develZip = Join-Path $Work "php-devel.zip"
$ioncubeZip = Join-Path $Work "ioncube-win.zip"
$apcuZip = Join-Path $Work "apcu-win.zip"
Get-VerifiedFile $Lock.php.windows.runtime.url $Lock.php.windows.runtime.sha256 $runtimeZip
Get-VerifiedFile $Lock.php.windows.development.url $Lock.php.windows.development.sha256 $develZip
Get-VerifiedFile $Lock.ioncube.windows_x64.url $Lock.ioncube.windows_x64.archive_sha256 $ioncubeZip
Get-VerifiedFile $Lock.apcu.windows_x64.url $Lock.apcu.windows_x64.archive_sha256 $apcuZip

Expand-Archive -Path $runtimeZip -DestinationPath (Join-Path $Work "php") -Force
Expand-Archive -Path $develZip -DestinationPath (Join-Path $Work "devel") -Force
Expand-Archive -Path $ioncubeZip -DestinationPath (Join-Path $Work "ioncube") -Force
Expand-Archive -Path $apcuZip -DestinationPath (Join-Path $Work "apcu") -Force

$phpRoot = Join-Path $Work "php"
$develRoot = (Get-ChildItem (Join-Path $Work "devel") -Directory | Select-Object -First 1).FullName
if (-not $develRoot) { $develRoot = Join-Path $Work "devel" }

# FrankenPHP's Windows C sources require pthread.h; upstream provides it via
# the vcpkg pthreads port. GitHub-hosted Windows images ship vcpkg.
$vcpkgRoot = if ($env:VCPKG_INSTALLATION_ROOT) { $env:VCPKG_INSTALLATION_ROOT } else { "C:\vcpkg" }
$vcpkgExe = Join-Path $vcpkgRoot "vcpkg.exe"
if (-not (Test-Path $vcpkgExe)) { throw "vcpkg not found at $vcpkgExe" }
& $vcpkgExe install pthreads --triplet x64-windows
if ($LASTEXITCODE -ne 0) { throw "vcpkg install pthreads failed" }
$vcpkgInclude = Join-Path $vcpkgRoot "installed\x64-windows\include"
$vcpkgLib = Join-Path $vcpkgRoot "installed\x64-windows\lib"

$loader = Get-ChildItem -Path (Join-Path $Work "ioncube") -Recurse -Filter $Lock.ioncube.windows_x64.loader -File | Select-Object -First 1
if (-not $loader) { throw "ionCube Loader missing in $(Join-Path $Work 'ioncube')" }
$loaderPath = $loader.FullName

$env:CGO_ENABLED = "1"
$env:CC = "clang"
$env:CXX = "clang++"
$develInclude = Join-Path $develRoot "include"
$env:CGO_CFLAGS = "-DFRANKENPHP_VERSION=$($Lock.frankenphp.version) -I$vcpkgInclude -I$develInclude -I$develInclude\main -I$develInclude\TSRM -I$develInclude\Zend -I$develInclude\ext"
$develLib = Join-Path $develRoot "lib"
if (-not (Test-Path (Join-Path $develLib "php8ts.lib"))) {
    throw "php8ts.lib not found in devel pack: $develLib"
}

# Build the locked DuckDB from source with MSVC. The official Windows prebuilt
# archives are MinGW GNU archives (libstdc++), which cannot link against the
# clang/lld + MSVC PHP toolchain, so a COFF .lib build is produced instead.
$duckdbLibDir = Join-Path $RepoRoot ".cache\duckdb-windows\lib"
if (-not $SkipDuckDB) {
    # Run in a child process: build-duckdb.ps1 imports the MSVC developer
    # environment (INCLUDE/LIB/PATH), which must not leak into the Go link.
    & powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot "build-duckdb.ps1")
    if ($LASTEXITCODE -ne 0) { throw "DuckDB source build failed" }
}
if (-not (Test-Path (Join-Path $duckdbLibDir "duckdb_static.lib"))) {
    throw "DuckDB static library not found at $duckdbLibDir; run build-duckdb.ps1 first"
}

$env:CGO_LDFLAGS = "-L$vcpkgLib -L$phpRoot -L$develLib -L$duckdbLibDir " +
    "-lphp8ts -lphp8embed " +
    "-lduckdb_static -lduckdb_generated_extension_loader " +
    "-lcore_functions_extension -ljson_extension -lparquet_extension " +
    "-lws2_32 -lwsock32 -lrstrtmgr -lbcrypt"
$daemonVersion = if ($env:ZENTAO_DAEMON_VERSION) { $env:ZENTAO_DAEMON_VERSION } else { "1.0.0" }

Push-Location $RepoRoot
try {
    go build `
        -tags "duckdb duckdb_use_static_lib nobadger nomysql nopgx nowatcher nobrotli nomercure" `
        -ldflags "-s -w -X main.runtimeVersion=dev -X main.frankenPHPVersion=$($Lock.frankenphp.version) -X main.caddyVersion=$($Lock.caddy.version) -extldflags=-fuse-ld=lld" `
        -o (Join-Path $Staging "bin\zentao.exe") `
        .\cmd\zentao-runtime
    go build `
        -tags "duckdb duckdb_use_static_lib nobadger nomysql nopgx nowatcher nobrotli nomercure" `
        -ldflags "-s -w -X main.version=$daemonVersion -extldflags=-fuse-ld=lld" `
        -o (Join-Path $Staging "bin\zentao-daemon.exe") `
        .\cmd\zentao-daemon
} finally {
    Pop-Location
}
if ($LASTEXITCODE -ne 0) { throw "go build failed" }

# Validate the DuckDB COFF static library end to end: the test opens an
# in-memory database, writes Parquet through the writer and reads it back.
Push-Location $RepoRoot
try {
    & go test `
        -tags "duckdb duckdb_use_static_lib nobadger nomysql nopgx nowatcher nobrotli nomercure" `
        -ldflags "-extldflags=-fuse-ld=lld" `
        -run "TestDuckDBWriterProducesReadableParquet" `
        .\internal\observability\duckdb
} finally {
    Pop-Location
}
if ($LASTEXITCODE -ne 0) { throw "DuckDB Parquet smoke test failed" }

Copy-Item (Join-Path $phpRoot "php.exe") (Join-Path $Staging "bin\php\php.exe")
Copy-Item (Join-Path $phpRoot "php8ts.dll") (Join-Path $Staging "bin\php\php8ts.dll")
Copy-Item $loaderPath (Join-Path $Staging "bin\php\ioncube_loader_win_8.4.dll")
New-Item -ItemType Directory -Force -Path (Join-Path $Staging "bin\php\ext") | Out-Null
foreach ($extension in @("php_opcache.dll", "php_pdo_mysql.dll", "php_mysqli.dll", "php_pdo_pgsql.dll", "php_curl.dll", "php_gd.dll", "php_mbstring.dll", "php_openssl.dll", "php_intl.dll", "php_ldap.dll", "php_bcmath.dll", "php_sockets.dll", "php_zip.dll")) {
    $source = Join-Path (Join-Path $phpRoot "ext") $extension
    if (Test-Path $source) { Copy-Item $source (Join-Path $Staging "bin\php\ext") }
}
# apcu is not part of the official PHP zip; the locked PECL TS DLL is staged
# alongside the bundled extensions.
$apcuDll = Get-ChildItem -Path (Join-Path $Work "apcu") -Recurse -Filter $Lock.apcu.windows_x64.extension -File | Select-Object -First 1
if (-not $apcuDll) { throw "apcu DLL missing in $(Join-Path $Work 'apcu')" }
Copy-Item $apcuDll.FullName (Join-Path $Staging "bin\php\ext\php_apcu.dll")
Copy-Item (Join-Path $phpRoot "*.dll") (Join-Path $Staging "bin\php") -ErrorAction SilentlyContinue
Copy-Item (Join-Path $vcpkgRoot "installed\x64-windows\bin\*.dll") (Join-Path $Staging "bin\php") -ErrorAction SilentlyContinue

New-Item -ItemType Directory -Force -Path (Join-Path $Staging "config\php\conf.d"), (Join-Path $Staging "licenses"), (Join-Path $Staging "lib\php") | Out-Null
Copy-Item (Join-Path $RepoRoot "config\runtime.example.toml") (Join-Path $Staging "config\runtime.example.toml")
Copy-Item (Join-Path $RepoRoot "php\runtime-process.php") (Join-Path $Staging "lib\php\runtime-process.php")
& (Join-Path $Staging "bin\php\php.exe") -n -l (Join-Path $Staging "lib\php\runtime-process.php") | Out-Null
if ($LASTEXITCODE -ne 0) { throw "Process RPC SDK failed PHP syntax validation" }
$env:ZENTAO_TEST_PHP_BINARY = (Resolve-Path (Join-Path $Staging "bin\php\php.exe")).Path
$env:ZENTAO_TEST_PROCESS_SDK = (Resolve-Path (Join-Path $Staging "lib\php\runtime-process.php")).Path
Push-Location $RepoRoot
try {
    & go test ./internal/appprocess
} finally {
    Pop-Location
}
if ($LASTEXITCODE -ne 0) { throw "resident process Windows integration test failed" }
$iniRoot = $Staging.Replace('\', '/')
$phpIni = Get-Content (Join-Path $RepoRoot "packaging\runtime\php.ini") -Raw
$phpIni = $phpIni.Replace('/opt/zentao', $iniRoot)
$phpIni = $phpIni -replace '(?m)^zend_extension=.*ioncube_loader_lin_8\.4_ts\.so$', "zend_extension=$iniRoot/bin/php/ioncube_loader_win_8.4.dll"
$phpIni = $phpIni -replace '(?m)^zend_extension=.*opcache\.so$', "zend_extension=$iniRoot/bin/php/ext/php_opcache.dll"
$phpIni = $phpIni -replace '(?m)^extension=.*apcu\.so$', "extension=$iniRoot/bin/php/ext/php_apcu.dll"
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllText((Join-Path $Staging "config\php\php.ini"), $phpIni, $utf8NoBom)

& (Join-Path $Staging "bin\php\php.exe") -v | Out-Null
& (Join-Path $Staging "bin\php\php.exe") -r "exit(extension_loaded('Zend OPcache') ? 0 : 1);"
if ($LASTEXITCODE -ne 0) { throw "OPcache is not available in Windows PHP" }
$ioncubeDll = (Resolve-Path (Join-Path $Staging "bin\php\ioncube_loader_win_8.4.dll")).Path
& (Join-Path $Staging "bin\php\php.exe") -d "zend_extension=$ioncubeDll" -r "exit(extension_loaded('ionCube Loader') ? 0 : 1);"
if ($LASTEXITCODE -ne 0) { throw "ionCube Loader did not load on Windows PHP" }
$apcuStagedDll = (Resolve-Path (Join-Path $Staging "bin\php\ext\php_apcu.dll")).Path
& (Join-Path $Staging "bin\php\php.exe") -d "extension=$apcuStagedDll" -r "exit(extension_loaded('apcu') ? 0 : 1);"
if ($LASTEXITCODE -ne 0) { throw "apcu did not load on Windows PHP" }

Write-Host "Windows Runtime staged: $Staging"
