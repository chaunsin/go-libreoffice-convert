# 架构落地说明

> 本文是 `docs/design.md` 的**实现落地视图**：描述 v1.0 已实现的包职责、关键时序、状态机与约束，不写未来计划。设计决策流水见 `docs/decisions-and-open-questions.md`，协议细节见 [URP 协议与 UNO 类型](protocol.md)。

## 1. 包结构与依赖方向

```
cmd/loctl/ ────────→ loconvert（根包，公共 SDK）
                         │
        ┌────────────────┼──────────────────┐
        ▼                ▼                  ▼
 internal/runtime   internal/engine     transport/（公共）
   ├── standalone          │              TCP / Pipe / SSH / 自定义
   └── remote              ▼
                      internal/worker
                            │
                            ▼
                      internal/uno
                            │
                            ▼
                      internal/urp
                            │
                            ▼
                      internal/unotype
```

依赖方向严格单向（C3）：

- `cmd → loconvert → internal/runtime → transport`；`loconvert → internal/engine → internal/worker → internal/uno → internal/urp → internal/unotype`。
- `internal/unotype` 是协议无关的 UNO 类型系统底层包（D20），仅依赖标准库；`internal/urp` 依赖 `internal/unotype`，不反向依赖 `internal/uno`。
- `transport` 不导入任何 `internal/` 包；`internal/engine` 不导入 `internal/runtime`；`internal/worker` 不导入 `internal/engine`。
- 根包**不直接导入** `internal/worker`（C2）：引擎通过 `engine.WithTransportDial` 接收公共 `transport.Transport` 并在内部完成 UNO 会话构建。根包可直接依赖 `internal/platform` 导出的哨兵/纯值（如 `ErrNotFound`），在使用处用 `errors.Is` 直接分类，不再为隐藏该依赖添加单表达式包装函数（`AGENTS.md` 开发原则 12，决策记录 §6.22）；公共 API 仍不得暴露内部类型。
- 公共 API 不暴露 UNO 类型：`Capabilities` / `FilterView` / `RuntimeInfo` 都是根包自有视图（`type alias` 指向引擎的纯值结构），`uno.Object` / `unotype.Any` 只出现在内部包。

| 包 | 拥有的职责 | 明确不做 |
| --- | --- | --- |
| `internal/unotype` | UNO 类型词汇（TypeClass/Type/Any/Struct/Interface/Method）、类型注册表与有界解析（D20） | 不含线编码与业务逻辑 |
| `internal/container` | 有界 CFB/ZIP 容器解析、`Classify` 文档分类、`ProbeEncrypted` 加密兜底探测，共用目录链/边界骨架（D21/D22） | 不含 UNO 语义、不做 Filter 决策 |
| `internal/urp` | 连接与握手、消息帧、协议私有类型、编解码、回调队列、pending TTL | 不懂业务语义、不直接打日志 |
| `internal/uno` | 会话与对象引用、接口/方法表、能力快照、Filter 解析、`file://` URL、桌面探针 | 不做任务调度、不写业务输出 |
| `internal/worker` | 每 endpoint 一个 Worker、Acquire/Release、健康探针、失效隔离、重连 | 不组装转换请求 |
| `internal/engine` | 任务生命周期、错误分类、批量/流式、并发准入、输出校验、staging、指标、class hint→文档族映射（C7 缓存一致性，D22） | 不直接写 URP 字节流、不做底层容器字节解析 |
| `internal/runtime/{standalone,remote}` | 进程管理 / 隧道编排，输出 Transport 与 Endpoints | 不做转换 |
| `internal/platform` | 可执行文件发现、进程信号（仅 Standalone 使用） | 不含业务逻辑 |
| `transport` | `DialContext` 输出 `net.Conn` | 不懂 UNO 语义 |
| `loconvert`（根） | 公共 SDK 表面、Mode 分发、配置校验、错误映射 | 不暴露 UNO 类型 |
| `cmd/loctl` | 参数解析、退出码、交互日志 | 不重复实现批量/流式管道 |

## 2. 启动时序（`NewWithContext`）

```
Config 校验（校验 ModeRemote 端点/传输与 MaxWorkers 上限；WithConfig 保留 WithLogger 与 WithInteractionHandler 注入）
  → buildRuntime：Standalone（发现/启动自有进程）或 Remote（校验 Transport）
  → rt.Start(ctx)                   启动可取消
  → buildEngine：engine.WithTransportDial(rt.Transport()) + 调优选项
  → engine.NewWithContext：并发 dial 全部 endpoint（上限一次 DialTimeout）
       任一失败 → 关闭已成功连接，errors.Join 汇总，Converter 不启动（全有或全无）
       全部成功 → worker pool + 健康检查 goroutine
  → eng.Capabilities(ctx)           首个能力快照（失败即关闭并报错，不降级）
  → Converter{engine, runtime, version}；version 为启动快照；显式 RefreshCapabilities 成功后同步刷新（A7）
```

- `New()` 委托 `NewWithContext(context.Background(), ...)`；需要绑定/取消启动的调用方使用后者。
- 并发拨号把最坏启动耗时从 `N × DialTimeout` 降为一次 `DialTimeout`；自定义 `WithDial` 必须可被并发调用。
- `Close()`：`errors.Join(engine.Close(), runtime.Close())`，幂等；首次关闭错误对后续所有调用返回（幂等且错误不丢失，A8）。

## 3. 单次转换时序（FR-03，`internal/engine/task.go`）

```
1  validateRequest   Format/Filter 规则、路径/流互斥、白名单、大小上限、Overwrite、源=目标（URP 前拒绝）
2  stage             SourceReader → 0700 私有临时文件（配额分块预留 + 背压）
3  并发准入          sem（MaxWorkers）+ 有界 queue（QueueSize），满则 QUEUE_FULL
4  Acquire           租借 Worker（健康/重连状态感知）
5  绑定能力快照      任务绑定发起时快照，运行中不受刷新影响
6  exportTemp        目标同目录同 FS 创建 0600 临时输出
7  Load              Desktop.loadComponentFromURL（Hidden/ReadOnly/禁宏/禁更新）
8  Filter 解析       先取加载文档 services，再按 Format/FilterName 解析 EXPORT Filter
9  Export            XStorable.storeToURL（FilterName + Overwrite=true）+ 导出看门狗（增长期 100ms 紧盯、稳定期指数退避至 1s）
10 Close             XCloseable.close(false)，CloseVetoException 有限重试 3 次
11 validateOutput    签名表（PDF `%PDF-` / OOXML、ODF `PK\x03\x04`）；未注册格式降级存在+非空
12 finalizeOutput    拒绝已存在目标（Overwrite=false）→ fsync 临时文件 → rename → fsync 父目录
13 success           释放 Worker，清理 staged 输入与临时输出；失败路径同样清理
```

- **三层期限**：调用方 `ctx`、`Request.Timeout`（L2）、引擎内部 `WorkerTimeout`（L3，对应公共配置 `Timeout.TaskTimeout` / `WithTaskTimeout`）取最严格者（`taskContext`）；`ConvertBatch` 的 `WithoutCancel` 后重新挂接调用方剩余 deadline。
- **结果语义**：`Result.Status` 暴露终态；`Unknown` 表示 `storeToURL` 派发后效果未确认，不盲目重试。
- **IO 契约**：`runIO` 在期限前返回；若 `io.Reader`/`io.Writer` 不合作而仍阻塞，无法强制终止 goroutine，但通过 `Metrics.IOLeaks` 与告警日志把违约变为可观测事件，不再静默泄漏。

## 4. 并发准入与批量/流式（FR-10 / FR-19 / B15）

并发准入收敛为**单层**，每条任务只经过一个门：

| 入口 | 唯一的准入点 | 说明 |
| --- | --- | --- |
| `Convert` | `Converter.sem` + `queue`（`runTask`） | 原地占用运行槽；无槽且有界队列满 → `QUEUE_FULL` |
| `ConvertBatch` | `min(len(requests), workerLimit)` 个执行 goroutine | 调用 `runAdmitted`（无 sem/queue），避免二次准入 |
| `ConvertStream` / `ConvertIter` | `workerLimit` 个执行 goroutine | `prefetch` 是执行并发度之外的预取队列深度（默认 2），不要求 `≤ MaxWorkers`；每条流在途上限为 `workerLimit + prefetch` |

- `workerLimit` 来自 `Options.MaxWorkers`（默认 endpoint 数）；手工构造的测试 Converter 回退到 `cap(sem)`。
- `prefetch` 不再校验 `<= MaxWorkers`：它是执行并发度之外的预取队列深度，与 `MaxWorkers` 解耦；零值使用默认 2。
- `engine.RunStream` 统一调度根 SDK 的 `ConvertStream` / `ConvertIter` 流式请求。调度器按输入顺序编号，只有发出下一个结果才释放一个名额。排队、执行中和等待前序结果的请求合计最多 `workerLimit + prefetch` 项。根包校验失败也占一个名额，跳过转换、计数和日志。
- 取消时调度器停止读取和派发，执行 goroutine 可以放弃投递并退出。调度器等待它们结束后关闭结果通道。

## 5. Worker 状态机与重连（FR-08/FR-09）

```
        Acquire                 Release(reusable)
 idle ─────────→ busy ───────────────────────────→ idle
  ↑               │ Release(!reusable)
  │               ▼
  │           unhealthy（摘除，不接新任务）
  │    健康检查探针：通过 → idle；连续 3 次失败
  │               ▼
  │     reconnecting（singleflight，A7 退避策略）
  │       成功 + 「可接受新加载」探针通过 → idle（重建会话链 + 能力表）
  │       探针失败（残留文档）→ 关闭新会话，按剩余预算重试
  │       次数/窗口耗尽 → removed（WORKER_UNAVAILABLE）
  └────────────────────────────────────────────
```

- 默认健康检查 10s / 5s / 3 次；默认重连 `MaxAttempts=3, InitialInterval=200ms, BackoffFactor=2, MaxInterval=5s, TotalWindow=30s`。
- 「可接受新加载」探针要求 `XDesktop.getComponents()` 枚举计数为 0，识别超时残留/close veto 泄漏的文档。
- 每个 Worker 同时只有一次恢复流程。首次拨号立即执行，再次拨号前依次等待初始间隔及其倍增值，最大为 `MaxInterval`。进程就绪后的拨号、健康探测和间隔等待共用 `TotalWindow`：进程就绪等待单独计算——既包括计划内 RSS 回收，也包括 Standalone 非 RSS 重连的**首次**门控（意外断连、健康检查失败、连接级回收时进程未存活/未就绪先等监督拉起，进程本已就绪立即返回；进入拨号循环后每次后续拨号前还会复查就绪，该复查消耗固定 `TotalWindow` 的剩余时间、不续期截止时间）；Remote 不注入进程就绪等待，立即计时（详见[部署契约 §4](deployment.md#4-健康检查摘除与恢复fr-08fr-09d2)）。只有通过探针且仍在窗口内的新会话可以回池。
- `Acquire` 等待恢复。所有 Worker 下线时，返回的错误同时保留 `worker.ErrExhausted` 与最后一次恢复失败的原因。独立的任务重试（FR-13）默认关闭，开启条件见 [SDK 指南](sdk-guide.md)。
- `Pool.Close` 用 `errors.Join` 汇总所有会话关闭错误，不在持锁状态下关闭会话。

## 6. 能力快照（FR-04 / FR-14 / AC-022）

- `uno.DiscoverCapabilities` 从 `FilterFactory`（`getElementNames` / `getByName`）读取 Filter 属性，用 `TypeDetection` 关联扩展名（`Extensions`）与类型首选标记（`Preferred` → `Filter.TypePreferred`），构造**不可变快照**；访问器深拷贝（`NewCapabilities` 也深拷贝输入，供测试脚本注入）。纯函数 `ResolveFilter` 多命中时依次按 `DEFAULT` 位、`TypePreferred`、`PREFERED` 位消歧（不硬编码 Filter 映射表），仍歧义报 `ErrAmbiguousFilter`。
- 属性只取运行时真实存在的属性，不虚构属性：Filter 属性取自官方 IDL 字段，`TypeDetection` 的 `Extensions` 为 IDL 字段、`Preferred` 为其运行时配置布尔属性（`filtercache.cxx` `sTypeProps`，未列于 `TypeDetection.idl` 文档字段表，实测属性集见 [决策 Q4](decisions-and-open-questions.md)）；探测失败或空集明确报错，不降级为空表（AC-023）。
- 支持 `RefreshCapabilities()`、重连刷新及通过 `CapabilityRefreshInterval` 启用的定时刷新。显式刷新并发遍历所有未移除 Worker 并用 `errors.Join` 汇总失败。每项任务绑定发起时的快照。
- `RuntimeInfo` 读 `/org.openoffice.Setup/Product` 的 `ooName` / `ooSetupVersionAboutBox`；BuildID 与 Platform 缺失时，SDK 使用对应 Worker 的部署元数据，未配置时保留空值。
- 协议边界错误统一由 `urp.MarkProtocol` / `uno` 标记，`codeOf` 只看类型与哨兵，不依赖 `"urp: "` / `"uno: "` 文本前缀。
- UNO 会话按内容类缓存文档服务名列表（class hint 来自本地内容嗅探，非扩展名），命中时跳过远程服务名查询；随能力刷新（`DiscoverCapabilities`）/重连（新 Session）/关闭失效（`servicecache` 带 `epoch` 防护消除重置期间的过期写回竞态），上限 16 条。hint 仅作缓存 key，Filter 仍由运行时 `DocumentService` 决定（见 decisions §6.25）。带自定义 MediaDescriptor `LoadOptions` 的请求直接跳过 `container.Classify` 嗅探与服务名缓存：LoadOptions 可改变加载出的文档类型，此时 hint 不可信，直接走权威查询且不写缓存。

## 7. 错误分类（FR-07 / A13）

`engine.Error{Op, Code, Source, Err}`：**16 个 Code / 15 个哨兵**（`CodeInternal` 为仅日志兜底，无业务哨兵）。映射顺序：特定哨兵 → 远程异常类型 → 类型化 Go 错误（`context`、`net`、`os`、`urp.RemoteError`、`ErrProtocol`）→ 内部。根包映射为 **22 个公共 `ErrorCode`**（D19 增 `INTERNAL_ERROR`；M6c 增 `WRONG_PASSWORD`），CLI 只输出公共码。

- 启动校验使用 `engine.ErrInvalidConfig` 或 `transport.ErrConfig` 标记配置错误。根包根据错误链映射公共码，错误消息中的路径和端点文字不参与分类。
- `errors.Is` / `errors.As` 贯穿整条链，保留原始 cause；`Error()` 含 `Op/Source/Code/cause`。
- `Result.Status`（`TaskStatus`）：Unknown 零值 / Succeeded / Failed / Canceled。`Metrics.TasksUnknown` 是 `TasksFailed` 的子集。
- 完整映射表见 [SDK 开发指南](sdk-guide.md#5-错误码)。

## 8. 设计约束与安全加固

- **H2/H3（D14）**：纯 Go、cgo-free；转换路径从不执行 `soffice --convert-to`；Standalone Runtime 仅管理自有进程（loopback）；以 `CGO_ENABLED=0` 构建验证。
- **D3/D5 实现补充**（2026-12-13） 默认文件通道沿用 `file://` 和暂存目录。`DirectStream` 和 `Remote.TransferFiles` 使用 UNO 流回调，内存与配额边界见[流式处理](streaming.md)。
- **A5（D14）**：第三方依赖仅 `golang.org/x/crypto`（SSH transport），测试只用标准库 `testing`。
- **FR-15**：`log/slog` 由 `WithLogger` 注入；关键字段含 `op/source/destination/filter/duration/error_code/task_status`；协议包不直接打日志。
- **FR-12**：SDK 提供限制开关，部署侧负责容器/OS 级隔离（见 [部署契约](deployment.md)）。

| 层 | 加固点 |
| --- | --- |
| `internal/unotype` | 类型解析有界（深度 ≤8 / 名长 ≤4096 / 注册表 ≤4096） |
| `internal/urp` | sequence 预分配收紧；写缓存基于 `cacheUndo` 日志事务化回滚；pending TTL 30s；写队列上限 1024；TCP dial 10s；`frame` 缓冲用 `sync.Pool` 复用（写入后归还，超大帧 `>64 KiB` 丢弃）；`modeInit` 消除 `readLoop`/握手竞态 |
| `internal/uno` | 远程引用全部 `defer Release`（含枚举探针逐项立即释放）；`NewCapabilities` 深拷贝；协议形状违约统一 `urp.MarkProtocol` 标记；服务名缓存带 `epoch` 防 ABA 过期写回 |
| `internal/worker` | dial 由 `DialTimeout` 兜底；并发启动拨号；`Close` 用 `errors.Join` 并以 `stopContext()` 取消在途探针/重连；`w.state` 单一状态源原子转入重连；能力刷新并发化；`WorkerStats()` 暴露逐 Worker 状态 |
| `internal/engine` | staging `runIO` 无缓冲 channel + `abandoned` 清理防超时泄漏、ctx 感知 + `IOLeaks` 可观测；白名单在文件操作前再解析（TOCTOU）；读侧加载前 `sourceRef` + `verifySource`（`Lstat/Stat/SameFile` + 白名单再解析）复核符号链接/inode 替换，复核点紧贴 `LoadComponent`（残余窗口见 `decisions-and-open-questions.md` §6.19）；`ValidatePropertyMaps` 校验 `FilterData`/`LoadOptions`/`StoreOptions` 的空白键、标量类型与安全/保留键（根包 `toConverterRequest` 同时通过 `maps.Clone` 隔离调用方 map 并前置执行，非法属性直接以 `INVALID_CONFIG` 拒绝、不进入引擎指标）；导出看门狗增长期紧盯/稳定期退避；zip 嗅探入口与解压大小双重有界；`Overwrite=false` 用 `os.Lstat` 双重检查；fsync 持久化；Metrics 增准入/Worker/导出耗时维度；成功日志 Debug、失败 Warn |
| `internal/runtime/standalone` | 独立进程组，SIGTERM→SIGKILL 按 `kill(-pgid)` 回收（`Pid<=0` 防护）；`RuntimeDir`/`ProfileDir` 强制 `0700` 且将 `dirs.tmp` 注入子进程 `TMPDIR`/`TEMP`/`TMP`。自有进程在 `waitReady` 阶段提前退出时，根包将 `ErrProcessExited` 映射为 `ErrProcessExit`（`PROCESS_EXITED`）。 |

- **Standalone 端口冒充残余风险（C14，已接受）**：`allocPort` 先绑定 `127.0.0.1:0` 取端口再关闭，关闭与 LO 重新绑定之间存在 TOCTOU 窗口，同主机具备 loopback 绑定权限的进程可抢占并冒充 LO。无 portable 修复（LO 自管 acceptor，TCP loopback 不提供可校验监听方 PID 的对端凭证）。缓解体现在检测而非阻止：`waitReady` 端口探测只能证明有进程监听，身份/协议校验依赖引擎后续的 UNO/URP 握手（协议属性协商 + `StarOffice.ComponentContext` 解析）——不实现 URP 的占位进程会在会话建立时失败，但能实现 URP 并提供组件上下文的本地攻击者仍可冒充。因此 Standalone 仅建议在受信任的单租户主机使用（design.md §6.6、deployment.md §1）。

## 9. 决策索引

实现决策与实测记录见 `docs/decisions-and-open-questions.md` D20（UNO 类型系统抽离为 `internal/unotype`）、§5（M0）、§6（M2~M6）、§6.14~§6.25（架构复核 Phase 0/1/2/3 与后续审查修复，含 P3 遗留项修复 §6.24 与 C7 连接级服务名缓存 §6.25；SSH 复用评估结论见 `deployment.md` §1.1）；协议层细节见 [URP 协议与 UNO 类型](protocol.md)，性能与资源数据见 [AC-030 基准报告](reports/m4-bench-report.md)（M4 基线）。

2026-11-24 至 2026-11-25 的审查修复、进程退出映射与交互接口注册见 [实现决策 §6.26](decisions-and-open-questions.md#review-2026-11-25)。

2026-12-11 至 2026-12-15 的决策与实测记录见 §6.27~§6.32：§6.27 [26.2.7.2 实测回填与 A3 EOL 门禁](decisions-and-open-questions.md#compat-262-2026-12-11)、§6.28 [覆盖率自动门禁与架构复核 A4/A5/A2](decisions-and-open-questions.md#gate-a4-a5-2026-12-11)、§6.29 [v1.0 发布就绪收口](decisions-and-open-questions.md#release-readiness-2026-12-11)、§6.30 首次发布范围、§6.31 流式背压、重连窗口与错误分类、§6.32 [纯 Go 检查简化](decisions-and-open-questions.md#purego-simplification-2026-12-15)；发布验收清单见 [SPEC-006 §12](spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12)，资源上界基准、首发扩展与并发资源实测见[兼容性记录 §3](compatibility.md#3-资源上界基准ac-030)、[§7](compatibility.md#7-首发扩展范围本机验证2026-12-12) 与 [§8](compatibility.md#8-并发与资源复测2026-12-13)。
