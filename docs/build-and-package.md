# 编译与打包

本文档说明 Runtime 的源码编译、Docker 镜像、安装包和集成环境构建流程。正式构建会固定 PHP、FrankenPHP、Caddy、DuckDB、MySQL 和 ionCube 版本，并生成 manifest、SBOM、校验和及大小报告。

## 构建环境

通用依赖包括 Docker/BuildKit、Git 和 `jq`。Linux 构建需要能够运行 Docker 的环境；Runtime 使用 CGO 和 PHP Embed SAPI，正式构建应在目标平台的原生 Runner 上执行。

## Linux Runtime

在 Linux 主机上执行，脚本会根据主机架构自动选择 amd64 或 arm64：

```bash
scripts/native/build-linux.sh
```

产物位于 `dist/runtime-linux-amd64/` 或 `dist/runtime-linux-arm64/`。Linux Runtime 不做正式交叉编译；构建 arm64 时请在 arm64 Linux 主机或原生 arm64 Runner 上执行。构建脚本会使用 `packaging/runtime/Dockerfile` 生成 Runtime 制品并执行校验。

`dist/runtime-linux-<arch>/` 同时也是可运行的安装根目录（`bin/zentao serve`
可直接在该目录执行）。重新构建时脚本只替换 Runtime 自己的文件
（`bin/zentao`、`bin/zentao-daemon`、`bin/php/`、`config/php/`、`config/runtime.example.toml`），
并保留 Full 包的 `bin/mysql/` 和 `config/mysql/`。操作方放置的内容——
`config/runtime.toml`、
已安装的应用目录（`app/`、`apps/`）、`data/`、`logs/`、`run/`、
`tmp-local/`、`data/observability/`、`spool/`——会被保留。

`bin/zentao-daemon` 额外使用独立的兼容构建：amd64 和 arm64 都以 glibc 2.17
为最低基线，并从锁定 DuckDB 源码生成静态 C++ 依赖。构建结束后
`scripts/build/verify-artifact.sh` 会校验该二进制的最高 GLIBC 符号和动态
运行库依赖。每个 CPU 架构仍只有一个 daemon 二进制，不生成发行版专用变体。

如需覆盖 Go 代理或 Debian 镜像源：

```bash
GOPROXY=https://goproxy.cn,direct \
DEBIAN_MIRROR=http://deb.debian.org/debian \
scripts/native/build-linux.sh
```

也可以把这些设置写进仓库根目录的 `build.env`（本地文件，不入库），构建脚本会自动加载并导出：

```bash
# build.env —— 网络受限时给 Docker 构建配置出站代理
HTTPS_PROXY=socks5://10.0.0.8:3127
ALL_PROXY=socks5://10.0.0.8:3127
NO_PROXY=mirrors.ustc.edu.cn,goproxy.cn,www.php.net,downloads.ioncube.com,localhost,127.0.0.1
```

代理会作为预定义 build-arg 注入 Docker 构建（不影响构建缓存键）；`NO_PROXY` 中的 Debian 镜像、GOPROXY、PHP/ionCube 下载保持直连。Debian 镜像是 http 源，建议让它在 `NO_PROXY` 中直连（apt 对 socks5 代理支持有限）；只有镜像本身需要走代理时才额外设置 `HTTP_PROXY`。`build.env` 同样可以覆盖 `GOPROXY`、`DEBIAN_MIRROR` 等变量。

## Windows Runtime

在 Windows 原生环境执行 PowerShell，要求 Go、Visual Studio LLVM/Clang、Windows PHP 8.4 开发包、vcpkg 和网络下载依赖可用：

```powershell
Set-Location C:\path\to\runtime
.\scripts\windows\build.ps1
```

默认输出 `dist/runtime-windows-x64/`。脚本会校验锁定归档，编译 MSVC/COFF
DuckDB，构建 `bin\zentao.exe`，复制 PHP、扩展和 ionCube 到 `bin\php`，
并执行 PHP 与 Parquet 冒烟验证。仅在已有 DuckDB 缓存时才使用：

```powershell
.\scripts\windows\build.ps1 -SkipDuckDB
```

## Daemon 三平台发行包

`.github/workflows/daemon-compat.yml` 通过 GitHub Runner 构建 Linux amd64、
Linux arm64 和 Windows amd64 三个平台，并统一生成名为 `dist` 的 Actions 制品：

```text
dist/
  linux-amd64.zip       # 包含 daemon
  linux-arm64.zip       # 包含 daemon
  windows-amd64.zip     # 包含 daemon.exe
  SHA256SUMS
  README.md
```

Linux 继续使用 glibc 2.17 兼容构建。Windows 使用与 DuckDB 静态库 ABI
匹配的 WinLibs GCC 14.2 UCRT POSIX-SEH 工具链，并在 Windows Runner 上执行
`daemon.exe version`。三个 zip 内均只包含一个可执行文件。

发布自动化：

- `runtime/v*` tag 会调用同一套三平台构建，并把 `daemon/` 目录加入 Runtime
  GitHub Release。
- `daemon/v*` tag 会单独创建或更新 daemon GitHub Release。
- PR 和 `daemon-compat/**` 分支构建只上传 Actions 制品，不创建 Release。

本地组装已经构建好的三平台二进制：

```bash
scripts/build/package-daemon-dist.sh <artifact-root> dist
```

`artifact-root` 目录结构：

```text
artifact-root/
  linux-amd64/daemon
  linux-arm64/daemon
  windows-amd64/daemon.exe
```

## Docker 镜像与 Compose

直接校验 Compose 配置：

```bash
docker compose -f packaging/docker/compose.yaml config
docker compose -f packaging/docker/compose.yaml --profile full config
```

构建本地 Web 镜像（脚本会从 `versions.lock.json` 读取全部构建参数）：

```bash
RUNTIME_ARCH=amd64 bash -c 'source scripts/build/common.sh; build_runtime_image'
# 生成 zentao:runtime-linux-amd64
```

Docker 交付以 Linux amd64/arm64 原生 Runner 为基线；正式发布还应执行包校验、SBOM、签名和 Compose 冒烟测试。macOS 不是 Runtime 的正式交付目标；在 macOS 上请使用 Docker/BuildKit 构建 Linux 制品，或在 Linux 原生 Runner 上构建和验证。

开发者验证 Go Runtime Host 时使用：

```bash
scripts/ci/test-runtime-host.sh
```

该脚本会自动读取 PHP 头文件路径，并使用 `nowatcher` 构建标签关闭 FrankenPHP 的可选 Watcher C 扩展；生产构建也使用相同标签。

## Runtime / Full 安装包

Runtime staging 目录准备完成后：

```bash
scripts/package/assemble-runtime.sh <staging-dir> zentao-runtime-linux-amd64 dist/packages
scripts/package/assemble-full.sh <staging-dir> linux-amd64 zentao-full-linux-amd64 dist/packages
```

支持的 Full 平台参数为 `linux-amd64`、`linux-arm64` 和 `windows-x64`。脚本会从 `versions.lock.json` 下载并校验 MySQL 归档。

## 集成环境

准备应用包和 Runtime 制品后，可以生成一个自包含目录：

```bash
scripts/package/build-integrated-env.sh open /tmp/zentao-open
/tmp/zentao-open/run.sh
```

版本参数支持 `open`、`biz`、`max` 和 `ipd`。应用包默认从 `app-packages/` 查找，也可以通过 `ZENTAO_APP_PACKAGES_DIR` 指定目录。
