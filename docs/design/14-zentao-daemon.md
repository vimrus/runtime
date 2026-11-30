# 禅道后台守护进程

## 1. 定位

`zentao-daemon` 是 Web 请求之外的本机常驻服务。它统一管理不需要跟随
HTTP 请求生命周期运行的后台能力：

- OLAP Parquet 发布与受控 DuckDB 查询；
- 持久队列的定时扫描、任务领取、执行和租约回收；
- 本机服务状态、日志、健康检查和生命周期。

`zentao-runtime` 仍是包含 Caddy、FrankenPHP、PHP、队列和 OLAP 的一体化
运行环境。`zentao-daemon` 面向 PHP-FPM/Apache 等经典部署，替代 RoadRunner
承担 Web 之外的常驻进程管理职责。已有 RoadRunner 定时任务部署在兼容期内继续
可用，但标记为 deprecated。

## 2. 进程模型

```text
zentao-daemon manager
  ├── zentao-daemon olap serve
  ├── PHP cron scheduler × 1
  └── PHP cron consumer × N
```

Manager 是唯一的本机控制入口。OLAP 与队列执行进程分别运行，避免 DuckDB
查询、OLAP 同步和业务任务互相影响。Manager 负责：

- 根据 PHP 提交的期望配置启动或替换子进程；
- 子进程异常退出后自动重启；
- 在配置替换失败时恢复上一份有效配置；
- 汇总整体状态并在停止时优雅终止全部子进程。

队列第一阶段复用 PHP 的 `bin/php/cron-runner.php`。Manager 分别启动一个
scheduler 和 `maxConsumer` 个 consumer，多进程通过数据库中的
scheduler/consumer 租约、任务租约和 CAS 协调，不依赖 RoadRunner。
daemon 使用独立的 `daemon` 执行模式，阻止 Web fallback 同时领取任务；
Runtime 仍以更高优先级接管 daemon。
后续迁移到 Go Queue Bridge Engine 时，Manager 和命令边界保持不变。

## 3. 命令

```text
zentao-daemon ensure
zentao-daemon status
zentao-daemon restart-queue
zentao-daemon stop
zentao-daemon olap serve
zentao-daemon olap cleanup
zentao-daemon manager
```

`manager`、`olap serve` 等内部命令主要供 PHP 和运维脚本调用。普通用户只需要
理解“禅道后台守护进程正在运行”。

## 4. 命名边界

- `zentao-daemon`：顶层后台守护进程；
- `zentao-daemon manager`：本机服务管理器；
- `olap serve`：OLAP 数据面子服务；
- `cron-runner`：当前持久队列的 PHP 执行进程；
- `FrankenPHP worker`：PHP Web 请求工作线程。

顶层程序不使用 `worker`，避免与 FrankenPHP Worker Mode 混淆。
