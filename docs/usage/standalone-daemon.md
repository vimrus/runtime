# 禅道后台守护进程

`zentao-daemon` 是面向 PHP-FPM/Apache 等经典部署的 Web 外常驻服务：

- 管理 OLAP Parquet 发布与 DuckDB 查询；
- 管理持久队列的 PHP scheduler/consumer runner；
- 统一提供本机控制入口、状态、日志和进程生命周期。

它不连接业务数据库。OLAP 数据由 PHP DAO 导出，队列状态与业务 Handler 仍由
PHP 和现有数据库适配层负责。

## 进程模型

```text
zentao-daemon manager
  ├── zentao-daemon olap serve
  │     -> HTTP/DuckDB query goroutines
  │     -> Parquet cleanup goroutine
  ├── PHP cron-runner --roles=scheduler × 1
  │     -> 定时扫描和租约回收
  └── PHP cron-runner --roles=consumer × N
        -> 队列领取、执行和心跳
```

OLAP 和队列 runner 使用独立子进程，Manager 负责启动、替换、健康检查、异常重启
和优雅停止。

## 命令

```text
zentao-daemon ensure
zentao-daemon status
zentao-daemon restart-queue
zentao-daemon stop
zentao-daemon olap serve
zentao-daemon olap status
zentao-daemon olap cleanup
zentao-daemon manager
```

典型部署只需要 PHP 调用 `ensure`。`manager`、`olap serve` 等内部命令由 Manager
自己使用。

## Ensure

```bash
bin/zentao-daemon ensure \
  --port 8049 \
  --data-root /var/lib/zentao-olap \
  --queue-enabled=true \
  --queue-workers 4 \
  --queue-sleep 5 \
  --app-root /opt/zentao \
  --php-binary /usr/bin/php
```

无参数等同于 `ensure`。默认值：

```text
port=8049
queue-enabled=true
queue-workers=4
queue-sleep=5
app-root=<zentao-daemon 所在目录的上级>
php-binary=$ZENTAO_PHP_CLI 或 PATH 中的 php
```

默认数据目录优先使用 `$ZT_DATA_ROOT/olap`；未设置时使用二进制所在禅道目录下的
`tmp/olap`。

PHP 每次保存分析引擎配置、打开分析引擎页面或执行同步前调用 `ensure`。Manager
把 OLAP 和队列配置应用到本机，并保持进程运行。

## 控制入口

Manager 的本机控制入口固定，不随 OLAP 端口或数据目录变化：

- Linux：临时目录下按安装二进制定位的 Unix Socket；
- Windows：按安装二进制定位的 Named Pipe。

```bash
zentao-daemon status
zentao-daemon stop
```

`status` 同时返回 OLAP 子进程和队列 runner 组的 PID、健康状态、启动时间及重启次数。
`restart-queue` 只替换 scheduler 和 consumer，OLAP 子进程保持运行。

## OLAP

```text
ZenTao cron
  -> PHP DAO reads the business database
  -> PHP writes 2000-row JSON chunks
  -> POST /v1/publish
  -> zentao-daemon olap serve converts staging to Parquet

ZenTao BI
  -> POST /v1/query
  -> embedded DuckDB
  -> Parquet
  -> JSON rows
```

OLAP 自动推导：

```text
<data-root>/dataset
<data-root>/staging
<data-root>/token
```

Token 首次启动时生成，权限为 `0640`。数据目录必须位于 Web 根目录之外。

## 持久队列

Manager 启动一个 scheduler 和 `queue-workers` 个 consumer：

```bash
php bin/php/cron-runner.php --roles=scheduler --sleep=5
php bin/php/cron-runner.php --roles=consumer --sleep=5
```

多个 runner 通过数据库中的 scheduler/consumer 租约、任务租约和 CAS 协调。
Manager 只负责进程生命周期，不直连业务数据库，也不执行业务 Handler。

已有 RoadRunner 定时任务部署仍可通过 `roadrunner/.rr.yaml` 使用同一持久队列，
但已标记为 deprecated。没有 `zentao-daemon` 和 RoadRunner 时，仍可使用
`cron/ajaxExec` 的 Web fallback。

## 构建

构建需要 Docker、curl、jq、readelf、sha256sum 和 tar。脚本会在固定的
manylinux 兼容镜像中编译锁定版本的 DuckDB 和 daemon，不会使用开发机的
glibc 或 C++ 运行库：

```bash
scripts/build/zentao-daemon.sh
```

兼容基线：

| 架构 | 最低 glibc | 其他目标限制 |
| --- | ---: | --- |
| amd64 | 2.17 | CPU 基线 `GOAMD64=v1` |
| arm64 | 2.17 | CPU 基线 `GOARM64=v8.0` |

构建必须使用 `duckdb` 和 `duckdb_use_static_lib`，DuckDB 在锁定的兼容镜像中
从源码生成静态 bundle，`libstdc++` 和 `libgcc` 静态链接。每个 CPU 架构只
生成一个二进制，通过较低 glibc 构建基线向上兼容新系统，不按发行版拆包。

首次构建会下载并缓存 Go、DuckDB 源码和静态 bundle；缓存位于
`.cache/zentao-daemon/`。集成到 Runtime 安装目录时仍使用：

```text
<zentao>/bin/zentao-daemon
<zentao>/bin/zentao-daemon.exe
```

独立的三平台 daemon 发行包通过 GitHub Actions 生成。Actions 制品名为
`dist`，下载后包含：

```text
linux-amd64.zip       # daemon
linux-arm64.zip       # daemon
windows-amd64.zip     # daemon.exe
SHA256SUMS
README.md
```

独立发行包中的可执行文件名是 `daemon` 或 `daemon.exe`；Go 源码入口和
Runtime 集成目录中的兼容名称仍为 `zentao-daemon`。

构建结束会在兼容镜像内执行 `daemon version`，并拒绝超过目标 glibc
基线或仍动态依赖 `libstdc++`/`libgcc_s` 的产物。

可选构建变量：

```text
ZENTAO_DAEMON_ARCH=amd64|arm64
ZENTAO_DAEMON_CACHE=<cache-root>
ZENTAO_DAEMON_BUILD_JOBS=<parallel-jobs>
GOPROXY=<go-module-proxy>
```

跨架构构建只有在 Docker 已配置对应模拟器时才可运行；正式 ARM64 构建应在
原生 ARM64 Runner 上执行。

## 环境变量

```text
ZENTAO_PHP_CLI=/usr/bin/php
ZENTAO_OLAP_PORT=8049
ZENTAO_OLAP_DATA_ROOT=/var/lib/zentao-olap
ZENTAO_NODE_ID=node-a
```

完整后台守护进程设计见
[《禅道后台守护进程》](../design/14-zentao-daemon.md)。
