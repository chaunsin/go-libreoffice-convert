# 架构

> 对应 PRD §5.5「架构」；规格见 `docs/spec/spec-001~003`。本文描述 v1.0 已实现的结构，不写未来计划。

## 1. 分层包结构

```
cmd/lo-convert/        CLI：组装根包 loconvert 配置，不含协议逻辑
      │
loconvert（根包）      公共 SDK：Mode/Config/Request/Result/Error、
      │                Convert/ConvertBatch/ConvertStream/ConvertIter、
      │                HealthCheck/Version/Capabilities/Runtime/
      │                RefreshCapabilities/Metrics/Close、PDFExportOptions、
      │                Limits/Stream/Health/Reconnect 调优（With* 选项）
      ├── internal/runtime/{standalone,remote}   进程管理 / 隧道编排
      │         │
      │         └── transport/   TCP / SSH / 自定义，输出 net.Conn（公共包）
      │
      └── internal/engine/       转换引擎：任务生命周期、错误分类、批量/流式、
                │                资源与安全、能力快照视图、FilterData 编码
                └── internal/worker/   Worker 状态机、健康检查、失效隔离、重连
                      │
                      └── internal/uno/   UNO 会话、对象/接口查询、Filter 解析、
                                │         能力快照、桌面探针、FileURL
                                └── internal/urp/  URP 连接/握手、消息帧、类型注册表、编解码
```

依赖方向单向：`cmd → loconvert → internal/runtime → transport`，引擎侧 `loconvert → internal/engine → internal/worker → internal/uno → internal/urp`。UNO Bridge 不反向依赖 Transport（design.md §5）。**公共 API 不暴露 UNO 引用**（AGENTS.md）：根包 `loconvert` 的 `Capabilities`/`FilterView` 都是自有视图类型，`uno.Object`、`urp.Any` 等只出现在 `internal/uno`、`internal/urp` 与内部实现里。`transport/` 保持公共，供自定义 Transport；引擎四层按 design.md §16 迁入 `internal/`。

| 包 | 拥有的职责 | 明确不做 |
| --- | --- | --- |
| `internal/urp` | TCP 连接、握手、消息头/回复、类型描述与编解码 | 不懂业务语义、不打日志 |
| `internal/uno` | 会话对象链、接口/方法表、能力快照、Filter 解析、URL | 不做任务调度、不落盘业务输出 |
| `internal/worker` | 每 endpoint 一个 Worker、Acquire/Release、健康探针、重连 | 不组装转换请求 |
| `internal/engine` | 完整任务生命周期、错误分类、批量/流式、资源与安全 | 不直接写 URP 字节流 |
| `internal/runtime` | Standalone 进程管理 / Remote 隧道编排，输出 Transport 与 Endpoints | 不做转换 |
| `transport` | `DialContext` 输出 `net.Conn`；TCP/SSH/自定义 | 不懂 UNO 语义 |
| `loconvert`（根） | 公共 SDK 表面、Mode 分发、配置校验、错误映射 | 不暴露 UNO 类型 |
| `cmd` | 参数解析、退出码 | 不重复实现批量/流式管道 |

## 2. 转换生命周期（FR-03，`internal/engine/task.go`）

```
1  validateRequest   Format/Filter 规则、路径/流互斥、目录白名单、大小上限（URP 前拒绝）
2  stage             字节流输入写入 0700 私有临时目录（配额分块预留 + 背压）
3  Acquire           从 pool 租借 Worker（健康/重连状态感知）
4  绑定能力快照      任务绑定发起时快照，运行中不随刷新变化
5  exportTemp        目标同目录同 FS 创建 0600 临时输出
6  Load              Desktop.loadComponentFromURL（Hidden/ReadOnly/禁宏/禁更新）
7  Filter 解析       先取加载文档的 services，再按 Format/FilterName 解析 EXPORT Filter
8  Export            XStorable.storeToURL（FilterName + Overwrite=true）
9  Close             XCloseable.close(false)，CloseVetoException 有限重试 3 次
10 validateOutput    静态签名表（PDF `%PDF-`、OOXML/ODF `PK\x03\x04`）；未注册格式降级存在+非空
11 finalizeOutput    原子替换目标文件，或流式写入 DestinationWriter
12 success           释放 Worker、清理 staged 输入与临时输出（失败路径同样清理）
```

任何失败都返回 `*engine.Error`（`Op` + `Code` + `Source` + 保留 cause 的错误链），并按原因决定是否摘除 Worker：导出失败且输出目录不可写属可复用失败（回 idle），超时/断链/close veto 一律摘除，交给健康检查仲裁。根包 `loconvert` 再把它映射为公共 `*loconvert.Error`（字符串 `ErrorCode`）。

## 3. Worker 状态机与重连（FR-08/FR-09）

```
        Acquire                Release(reusable)
 idle ──────────→ busy ────────────────────────→ idle
  ↑                 │ Release(!reusable)
  │                 ▼
  │             unhealthy（摘除，不接新任务）
  │      健康检查探针：通过 → idle；连续 3 次失败
  │                 ▼
  │   reconnecting（singleflight，A7 退避策略）
  │      成功 + 「可接受新加载」探针通过 → idle（重建会话对象链 + 能力表）
  │      探针失败（残留文档）→ 保持 unhealthy，交部署系统 kill-restart
  │      次数/窗口任一耗尽 → removed（ErrWorkerUnavailable）
  └────────────────────────────────────────────
```

- 默认健康检查：10s 周期 / 5s 超时 / 3 次失败；默认重连 `MaxAttempts=3, InitialInterval=200ms, BackoffFactor=2, MaxInterval=5s, TotalWindow=30s`。
- 「可接受新加载」探针通过 `XDesktop.getComponents()` 的 `XEnumeration` 计数必须为 0，识别超时残留或 close veto 泄漏的文档。
- 重连由健康检查统一触发（Acquire 等待结果，不自行重连），singleflight 避免并发重连风暴。
- **v1.0 不启用任务级重试**（FR-13）；等待任务只有三种结局：重连后完成、显式错误、`ctx` 取消收敛。

## 4. 能力快照（FR-04 / FR-14 / AC-022）

- `internal/uno.DiscoverCapabilities` 从 `FilterFactory`（`getElementNames` / `getByName`）取 Filter 属性，再用 `TypeDetection` 关联出扩展名，构造**不可变快照**；访问器深拷贝，防止调用方篡改。
- 属性只取官方 IDL 列出的字段（`Name`/`UIName`/`DocumentService`/`Type`/`Flags` 等），**不虚构** `Extensions` 等运行时不存在的属性。
- 探测失败或返回空集 → 明确报错，不进入降级态（AC-023）。
- 刷新只在显式 `RefreshCapabilities()` 或重连成功后发生；任务绑定发起时的快照。
- `Format` 匹配走规范化精确匹配（大小写/前导点/空白），歧义返回 `ErrAmbiguousFilter` 并列出候选；显式 `FilterName` 优先。
- `RuntimeInfo` 读 `/org.openoffice.Setup/Product` 的 `ooName` / `ooSetupVersionAboutBox`；**BuildID 与 Platform 恒空**（无稳定远程 UNO 来源；references 裁剪树不含 officecfg/Setup.xcs，不用客户端本地事实冒充远端真相，PRD H8）。根包 `Runtime(ctx)` 对外暴露该视图（FR-14）。

## 5. 错误分类（FR-07 / A13）

`engine.Error{Op, Code, Source, Err}` 与 15 个 `Code` / 14 个哨兵 1:1（`CodeInternal` 为仅日志兜底、无业务哨兵）；底层 `internal/uno` 哨兵、`internal/urp` 异常、`*net.OpError` / `*os.PathError`、`ctx` 超时按固定优先级映射。用 `errors.Is` 判断，`Error()` 保留完整 cause 链。根包 `loconvert` 将其映射为 21 个字符串 `ErrorCode`（design.md §13，D19 新增 `INTERNAL_ERROR` 兜底「非引擎错误 / 未识别引擎码」，`EXECUTION_UNKNOWN` 收窄为引擎无法分类的执行结果），CLI 也只输出这 21 个公共码。任务终态经 `Result.Status`（`TaskStatus`：Unknown 零值/Succeeded/Failed/Canceled）暴露，Unknown 表示导出派发点之后效果未确认、不盲目重试；`Metrics.TasksUnknown` 为 `TasksFailed` 的子集。完整映射表见 [SDK 开发指南](sdk-guide.md#错误码)。

## 6. 关键设计约束

- **H2/H3（D14 修订）**：纯 Go、cgo-free；转换路径从不启动 `soffice`，Standalone Runtime 可管理自有 LO 进程（仅 loopback）；`scripts/check-purego.sh` 检查转换路径无 `os/exec`。
- **D3/D5**：LO 只接受 `file://` URL，字节流输入必须先 staging；「流式」指调用方数据与结果逐项产出，**不等于 LO 内部零落地**。
- **A5（D14 修订）**：第三方依赖仅限 `golang.org/x/crypto`（SSH transport），测试只用标准库 `testing`。
- **FR-15**：`log/slog` 由 `WithLogger` 注入，关键字段含 `op/source/destination/filter/duration/error_code/task_status`；底层协议包不直接打印日志。Standalone 进程监管事件（重启失败/次数耗尽）同样走注入的 logger。
- **FR-12**：SDK 提供限制开关（根包 `WithLimits`/`StreamConfig` 等），部署侧负责容器/OS 级资源隔离（见 [部署契约](deployment.md)）。

### 6.1 安全加固（代码审查修复落地）

| 层 | 加固点 |
| --- | --- |
| `internal/urp` | wire 驱动的类型解析有界（深度 ≤8 / 名长 ≤4096 / 注册表条目 ≤4096）；sequence 解码预分配收紧为 `min(n, 1024)` 随校验增长；写侧缓存事务化（失败消息不留缓存副作用）；pending 表项 TTL 30s；写队列上限 1024（`ErrQueueFull`）；TCP dial 默认 10s。详见 [URP 协议](protocol.md) |
| `internal/uno` | 远程引用全部 `defer Release`（会话/配置/能力/桌面/加载路径），错误路径不泄漏对象引用 |
| `internal/worker` | 初始 dial 由 `DialTimeout`（默认 15s）兜底，`context.Background` 也不会无界挂起 |
| `internal/engine` | staging 拷贝 ctx 感知（每块检查 + `runIO` 期限兜底）；白名单在文件操作前**再解析**规范路径（防 TOCTOU 符号链接替换）；`LoadOptions` 拒绝重复 `Password`/`ReadOnly` 键；导出看门狗超限提前中止并把导出 temp 计入配额；zip 嗅探条目 ≤10000、中央目录 ≤16MiB |
| `internal/runtime/standalone` | 子进程独立进程组（`Setpgid`），SIGTERM→超时升级 SIGKILL 均按 `kill(-pgid)` 回收整组；RuntimeDir/ProfileDir 基目录强制 `0700`；监管日志走注入 `slog` |

## 7. 决策索引

实现决策与实测记录的完整流水见 `docs/decisions-and-open-questions.md` §5（M0）、§6（M2~M5）；协议层细节见 [URP 协议与 UNO 类型](protocol.md)，性能与资源数据见 [AC-030 基准报告](reports/m4-bench-report.md)。
