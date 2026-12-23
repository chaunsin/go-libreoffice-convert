# design.md 落地说明（v1.0）

> 日期：2026-11-15 | 基线：`docs/design.md`（v1.0 统一技术设计） | 决策：`docs/decisions-and-open-questions.md` D14
>
> 本文把 `docs/design.md` 的各节映射到当前实现，并**诚实列出偏差与延期项**。它不替代设计文档；如实现与设计冲突，先更新决策再改代码（design.md §22 结尾原则）。

> **历史快照状态（2026-12-15）**：本文记录 2026-11-15 首轮落地（D14/D15）时的对照结果，后续多项偏差已关闭或变更，不再代表当前实现。现行事实以 `docs/architecture.md`、`docs/sdk-guide.md`、`docs/compatibility.md` 与 `docs/spec/spec-006-v1.0-release-readiness.md` §12 为准，主要包括：
>
> **状态注记（2026-12-23）**：当前 `make check` 已移除独立 `vet` 目标，静态分析由仓库锁定版本的 `golangci-lint` 统一承担；`make test` 现执行 `go test -race ./...`，独立 `race` 步骤已合并。本文中的质量门命令保留为历史快照。
>
> - 公共 API 已在 §8 列出的方法之外增加 `NewWithContext`、`ConvertBatch`/`ConvertStream`/`ConvertIter`、`Runtime`/`RefreshCapabilities`/`Metrics`/`WritePrometheus`、`Preview`/`ExtractText`；`Config` 增加 `Limits`/`Stream`/`Health`/`Reconnect`/`Retry`/`CapabilityRefreshInterval`，`Endpoint` 支持独立 `Transport`（含 `pipe://` 地址）与 `Metadata`，`Standalone.Metadata`/`Endpoint.Metadata` 可回填 `BuildID`/`Platform`。
> - 公共 `ErrorCode` 为 22 个（含 `WRONG_PASSWORD`）；`Request.Options` 已移除，`Request.ReadOnly` 未设置时默认 `true`。
> - `PoolConfig.MaxMemoryBytes`（Standalone RSS 回收）已实现，Remote 拒绝非零值。
> - 任务重试（FR-13）默认关闭，`Config.Retry.MaxAttempts` 为每项额外尝试次数（0–3），仅文件路径任务在租到 Worker 后首次派发前确认连接断开且有空闲 Worker 时重试，所有尝试共享截止时间与执行槽位。
> - Windows 已实现 Job Object 进程树回收并经真机验证；`Request.DirectStream`、`Remote.TransferFiles` 与 `Remote.SharedPaths` 提供 UNO 流回调、SSH 文件传输与共享目录映射。
> - `examples/` 现有 15 个场景（`examples/README.md` 与 `examples/main_test.go` 同步）；§5.3 的「诚实边界」仅是当时本机默认套件的验证范围，后续首发扩展与复测证据见 `docs/compatibility.md` §7/§8 与 SPEC-006 §12。

## 1. 落地方式与三条绑定决策（D14）

本轮按用户三条决策实施，而非整体重写：

1. **进程管理以 design.md 为准**：新增 Standalone Runtime，按 §6 探测/启动/管理自有 LO 进程；同步修订 PRD H3/D2 与 AGENTS.md（转换路径仍禁止 `exec.Command` 转换与语言桥，Standalone 进程管理除外）。
2. **允许引入 `golang.org/x/crypto`**：用于 SSH Transport（§4），修订 A5。这是唯一第三方直接依赖（间接 `golang.org/x/sys`），纯 Go、无 cgo。
3. **完全按 §16 迁入 `internal/`，根包统一暴露**（后续绑定决策，取代最初「增量保留公共包」设想）：引擎四层 `converter`/`pool`/`uno`/`urp` 重命名并迁入 `internal/engine`/`internal/worker`/`internal/uno`/`internal/urp`；根包 `loconvert` 成为唯一公共 SDK 表面，统一暴露 design.md 新功能与旧功能（`ConvertBatch`/`ConvertStream`/`ConvertIter`、每请求密码、按文档类型的 `FilterData`/`LoadOptions`/`StoreOptions`/`PDFExportOptions`）；`transport/` 保持公共供自定义 Transport。这是对低层公共包的破坏性变更，README/SDK 指南/架构/CLI 引用已同步重写。

## 2. 分层与目录映射（§2 / §16）

| 层 | 设计意图 | 实现位置 |
| --- | --- | --- |
| 公共 SDK | 根包 `Converter`/`Config`/`Request`/`Result` | `convert.go`、`options.go`、`request.go`、`version.go`、`errors.go` |
| Runtime | Standalone / Remote 分离 | `internal/runtime/standalone/`、`internal/runtime/remote/`、接口 `internal/runtime/runtime.go` |
| Transport | TCP / Pipe / SSH / 自定义，输出 `net.Conn` | `transport/transport.go`、`transport/pipe.go`、`transport/ssh.go` |
| 转换引擎 | 任务生命周期 + 错误分类 + 批量/流式 | `internal/engine/`（原 `converter/`） |
| Worker Pool | 有界队列 + 回收 + 状态机 | `internal/worker/`（原 `pool/`） |
| UNO Bridge | 只依赖 `net.Conn` | `internal/uno/`（原 `uno/`） |
| URP 协议 | 纯 Go 二进制协议 | `internal/urp/`（原 `urp/`） |
| CLI | 既有入口 | `cmd/loctl/` |

**目录结构（§16）**：按决策 3 完全迁入 `internal/`，引擎四层不再公开；根包 `loconvert` 与 `transport/` 是仅有的公共表面。分层依赖方向与设计一致：`loconvert → internal/runtime → transport`，引擎侧 `loconvert → internal/engine → internal/worker → internal/uno → internal/urp`，UNO Bridge 不反向依赖 Transport（见 §5）。

> **状态注记（2026-11-23）**：UNO 类型系统已从 `internal/urp` 抽离为独立底层包 `internal/unotype`（D20），引擎侧依赖链现为 `loconvert → internal/engine → internal/worker → internal/uno → internal/urp → internal/unotype`。上文为 D15 落地时记录，保留原文。

## 3. 逐节落地映射

> **现行状态指针**：下表为 2026-11-15 快照；§8、§13、§19 等行的后续变化见文首「历史快照状态」及 `docs/architecture.md` / `docs/sdk-guide.md`。

| 设计节 | 主题 | 实现证据 | 状态 |
| --- | --- | --- | --- |
| §3 | Transport 抽象 | `transport.Transport`（`DialContext(ctx, network, address) (net.Conn, error)`）；`TCPTransport`；资源所有权与错误哨兵 `ErrConfig`/`ErrSSHAuth`/`ErrSSHHostKey`/`ErrSSHForward` | 已实现 |
| §4 | Remote SSH 安全 | `transport/ssh.go`：`knownhosts.New` 校验、仅 `ssh.PublicKeys` 公钥认证、`HostKeyCallback`；无 `InsecureIgnoreHostKey`、无口令认证、不记录私钥/口令 | 已实现 |
| §5 | UNO Bridge 只依赖 net.Conn | `internal/uno` 不导入 `transport`/`internal/runtime`（grep 无命中）；`worker.NewUnoSessionConn(ctx, conn, log)` 接收 `net.Conn` | 已实现 |
| §6 | Standalone Runtime | `standalone/runtime.go`（探测/目录/端口/启动/关闭）、`process.go`（headless loopback 启动 + 就绪 polling + 信号关闭）、`profile.go`（独立 profile/tmp/logs）、`endpoint.go`（端口分配）、`supervise.go`（意外退出重启） | 已实现（含偏差，见 §4） |
| §7 | Remote Runtime | `remote/runtime.go`：Endpoint 管理、SSH/自定义互斥、无明文默认、`Close` 不终止远程进程；连接健康/摘除/重连由共享 pool 重跑 UNO 握手 | 已实现 |
| §8 | 公共 API | `Converter.New/Convert/HealthCheck/Version/Capabilities/Close`；`Mode`/`Config`/`StandaloneConfig`/`RemoteConfig`/`PoolConfig`/`TimeoutConfig`/`Request`/`Result`/`VersionInfo`/`Capabilities` | 已实现（现行完整 API 见文首横幅与 `docs/sdk-guide.md` §4） |
| §9 | 转换引擎 | `internal/engine`：XComponentLoader + XStorable；`internal/uno.FileURL` 标准库构建 file URL；FilterFactory 运行时发现；独立清理 Context 关闭文档 | 已实现 |
| §10 | Worker Pool / 并发 | `internal/worker`：单 Worker 单任务、FIFO 有界队列、队列满 `ErrQueueFull`、故障隔离、`MaxTasksPerWorker`/`MaxWorkerLifetime` 回收 | 已实现 |
| §11 | 生命周期状态机 | Runtime：New/Start/Close；Worker：`worker.State`（Idle/Busy/Unhealthy/Reconnecting/Removed）；Task：终态枚举 `loconvert.TaskStatus`/`engine.Status` 已落地（D19，只暴露终态，见 §4） | 部分（命名/粒度适配） |
| §12 | 超时与取消 | 建立阶段 Context 取消；UNO 同步调用不保证中断；导出中超时断开并隔离 Worker；SSH 建立阶段取消不自动关闭已建立连接 | 已实现 |
| §13 | 错误体系 | `errors.go`：21 个 `ErrorCode` 字符串值与设计一致（D19 新增 `INTERNAL_ERROR` 兜底，既有 20 码不变）；`Error{Code,Op,WorkerID,Message,Cause}` + `Is`/`Unwrap`；`ErrExecutionUnknown` 收窄为引擎无法分类的执行结果，远端效果不确定以 `Result.Status == TaskUnknown` 表达并据此**不盲目重试** | 已实现（历史快照；现行公共码为 22 个，含 `WRONG_PASSWORD`，见 `docs/sdk-guide.md` §5） |
| §14 | 安全要求 | 文件 URL 标准库构建；Standalone 仅 loopback、仅自有进程；SSH known_hosts + 公钥；不记录敏感信息/文档内容 | 已实现 |
| §15 | 兼容性 / 能力检测 | `internal/uno/capabilities.go` 运行时能力快照；`version.go` `parseVersion`；版本矩阵见 `docs/compatibility.md` | 已实现 |
| §19 | 性能与资源回收 | `MaxTasksPerWorker`/`MaxWorkerLifetime` 回收（连接级，复用 reconnect singleflight）；`MaxMemoryBytes` 延期（见 §4） | 部分（历史快照；现行：`PoolConfig.MaxMemoryBytes` Standalone RSS 回收已实现，见文首横幅与 §4 指针） |
| §8.6 / 旧功能 | 批量 / 流式 / 迭代器 | 根包 `ConvertBatch`（等长同序、单项 `Result.Err`、整体 error 仅表整体不可用）/`ConvertStream`（背压同序）/`ConvertIter`（`iter.Seq2`，break 取消），委托 `internal/engine` | 已实现 |
| 旧功能 | 每请求密码 | `Request.Password` → `MediaDescriptor.Password`；批量/流式混合明文/不同密码；ODF/OOXML 加密包 26.8.3.1 实测 | 已实现 |
| 个性化参数 | 按文档类型导出/加载 | `Request.FilterData`/`LoadOptions`/`StoreOptions`（动态 map 底座，Go 值类型→UNO 类型编码）+ 类型化助手 `PDFExportOptions`；CLI `--filter-data`/`--load-options`/`--store-options` | 已实现 |

## 4. 偏差与延期项（诚实记录）

> **现行状态指针**：下表为 2026-11-15 偏差快照；Windows 关闭方式、任务重试、RSS 回收等行已由后续变更关闭或修订，见文首「历史快照状态」与 `docs/compatibility.md` / `docs/sdk-guide.md`。

| 项 | 设计要求 | 当前实现 | 理由 / 影响 |
| --- | --- | --- | --- |
| 可执行文件版本探测（§6.1-2 / §6.2） | 通过实际可执行文件探测版本 | 版本取自 UNO 能力快照（`caps.Version`/`BuildID`），未单独运行 `soffice --version` | UNO 上报的是**正在运行**实例的权威版本，比二进制自报更准确；避免为探测额外启动进程。`VersionInfo` 仍正确填充 |
| 优雅关闭方式（§6.7） | 先「通过 UNO 请求 LO 退出」再等待，超时强杀 | `process.stop` 用 `GracefulSignal`（SIGTERM）+ 超时 `Kill`；UNO Client/连接已在 `Converter.Close` 中先关闭 | Runtime 拥有进程而非 UNO 会话；SIGTERM 触发 LO  graceful 退出，语义等价。未单独发 UNO terminate。**现行状态**：Windows 已实现 Job Object 进程树回收与 UNO 请求退出并经真机验证，见文首横幅与 `docs/compatibility.md` §7 |
| Task 状态枚举（§11.3） | `TaskState`（Queued/Running/Succeeded/Failed/Canceled/Unknown） | **已落地（D19，2026-11-18）**：根包 `loconvert.TaskStatus`（`TaskUnknown` 零值/`TaskSucceeded`/`TaskFailed`/`TaskCanceled`）+ `Result.Status`，引擎 `engine.Status` 1:1 映射；Unknown 口径为「`storeToURL` 即将派发后未确认」（标志在调用前置位，偏保守），优先于 Canceled/Failed | 只暴露终态：Queued/Running 在同步 Convert/Batch/Stream 语义下不可观测，不实现（YAGNI）；无任务重试（FR-13 延后 v1.1）。`EXECUTION_UNKNOWN` 兜底拆分为 `INTERNAL_ERROR`（21 码）；`Metrics.TasksUnknown` 为 `TasksFailed` 子集。design.md §11.3/§13 已更新为落地基线，决策见 D19。**现行状态**：2026-12-12 起任务重试已纳入 v1.0（默认关闭，`Config.Retry.MaxAttempts` 0–3），公共码为 22 个，见文首横幅、§6.30 与 SPEC-006 §12 |
| RSS 内存回收（§19） | `RecyclingConfig.MaxMemoryBytes`，监控 LO 进程 RSS | 未实现；`MaxTasksPerWorker`/`MaxWorkerLifetime` 已实现 | §19 明确「建议支持」「初期可选配置，不预设未经压测参数」；RSS 监控延期，避免引入未经压测的阈值。**现行状态**：`PoolConfig.MaxMemoryBytes` 已于 2026-12-12 纳入首发并实现（仅 Standalone，Remote 拒绝非零值），见文首横幅、§6.30 与 `docs/compatibility.md` §7 |
| Worker 接口/状态命名（§10.2 / §11.2） | `Worker` 接口 + `WorkerState` 细粒度状态 | `internal/worker.Worker` 为具体类型 + `State` 精简枚举（Idle/Busy/Unhealthy/Reconnecting/Removed） | 复用既有引擎（迁入 `internal/worker`）；状态机覆盖调度/故障/回收所需迁移，命名与粒度为适配差异 |
| `Request` 参数形态（§8.6） | `Request.Options map[string]any` | 已移除 `Request.Options`；6 个核心参数采用强类型字段（`Password`/`FilterName`/`Timeout`/`ReadOnly`/`Overwrite`/`InteractionHandler`），开放扩展由 `LoadOptions`/`StoreOptions`/`FilterData` 承担 | 原 `Options` 仅为封闭 6 键白名单，并不透传 LibreOffice；改为分层强类型 + 开放式 `MediaDescriptor`/过滤器 map 后既消除双通道歧义又保留跨版本扩展性（详见 `decisions-and-open-questions.md` §6.28） |

> 以上偏差均为**实现表达/可选项**层面，未改变设计的核心架构原则（§22）：转换与通信分离、Runtime 与 Transport 分离、Transport 与 UNO Bridge 分离、UNO 只依赖 `net.Conn`、SSH 全在 Transport 层、两模式共享引擎、Worker 独立生命周期、资源明确所有权、纯 Go 无 CGO。

## 5. 验收证据（§18）

### 5.1 工程验收（§18.6）— 本机已通过

| 命令 | 结果 |
| --- | --- |
| `make check`（lint-config/build/vet/test/race/cover-check/lint） | PASS，0 issues |
| `make cross`（六平台 `CGO_ENABLED=0` 交叉编译） | PASS |

AC-012 记录见 `docs/reports/ac-012-purego.md`（D14 修订：第三方依赖仅限 `golang.org/x/crypto`；转换路径不启动 LO，Standalone Runtime 除外）。**状态注记（2026-12-15）**：已删除静态检查脚本与 `make purego`，纯 Go 约束以 `CGO_ENABLED=0` 构建通过为准，`make cross` 仅执行六平台交叉编译。

### 5.2 单元 / 契约验收 — 无需 LibreOffice

| 设计节 | 验收点 | 测试 |
| --- | --- | --- |
| §18.1 | Transport 契约（双向读写/失败明确/Context 取消/Close/重复 Close/Deadline） | `transport/transport_test.go`、`transport/ssh_test.go` |
| §18.2 | SSH 公钥认证/Host Key 校验/错误 Host Key 拒绝/认证失败/Forwarding 拒绝/Close 释放/无明文降级 | `transport/ssh_test.go`（`TestSSHTunnelEndToEnd`、`TestSSHHostKeyMismatch`、`TestSSHAuthFailure`、`TestSSHForwardRefused` 等） |
| §18.3 | UNO Bridge 只依赖 net.Conn、不导入 Transport/SSH、Mock conn 可测 | `internal/uno`/`internal/urp` 协议单元测试 + grep 验证无 transport 导入 |
| §18.4 | Standalone 探测/独立 profile/独立端口/意外退出检测/失败 Worker 恢复 | `standalone/runtime_test.go`、`standalone/supervise_test.go`（`TestSuperviseRestartsExitedProcess`、`TestSuperviseHonorsRestartLimit`，用 testdata/fakelo  stand-in，无需真实 LO） |
| §18.5 | Remote Endpoint/安全 Transport 互斥/无明文默认/Close 不终止远程进程 | `remote/runtime_test.go` |
| §13 | 错误码一一对应、执行不确定不重试 | `internal/engine/errors_test.go`、根包错误映射测试 |

### 5.3 需真实 LibreOffice 的集成验收 — 默认单元套件不覆盖

以下验收点**必须**在真实 LO 环境验证，由 `LO_TEST_ENDPOINT` 门控的集成测试与 CI LO 矩阵（26.8.x 与 26.2.x 双硬门禁）执行，本机默认 `go test ./...` 不触达：

- §18.4：实际转换 DOCX/XLSX/PPTX、UNO Ready 验证。
- §18.5：公网经 SSH 隧道完成转换、公网无法直连 UNO 端口、SSH 断开摘除 Worker、服务器恢复重连、远端文件路径可访问。
- §18.6：各平台实际安装 LO 的集成测试。

**诚实边界**：本轮在本机验证了工程门禁与全部无需 LO 的单元/契约测试；真实 LO 转换与公网 SSH 转换的端到端验收依赖 CI 矩阵或本地 LO，未在本机默认套件中宣称通过。（历史快照；后续首发扩展与复测证据见 `docs/compatibility.md` §7/§8 与 SPEC-006 §12。）

## 6. 示例

`examples/modes.go` 提供 `sceneStandalone`（ModeStandalone，SDK 启动 LO）与 `sceneRemote`（ModeRemote，经 Transport 连接 endpoint）；场景表见 `examples/README.md`，与 `examples/main_test.go` 同步。运行 `go run ./examples <scene>`。（2026-12-15：场景表现有 15 个场景，仍以 `examples/README.md` 与 `examples/main_test.go` 为准。）
