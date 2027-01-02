# SPEC：M3 公共 API / Worker 池 / 重连 / 批量 / 流式 / CLI

> **CLI 更名提示（2026-12-22，PRD-004）**：命令行工具已更名为 `loctl`，下文旧命令仅作历史记录，当前用法见 `README.md`、`docs/release.md` 与 `skills/loctl/SKILL.md`。

> 输入来源：`docs/prd/` PRD v1.2 文档族、`docs/spec/spec-001-m2-minimal-conversion.md`、`docs/decisions-and-open-questions.md`、官方 LibreOffice/core 源码基线 `34554daa75201720d66f503661ab6a6ea558eb73`。
> 文档状态：可实施；仅限 M3。生成日期：2026-11-15；前置条件：M2 已验收（spec-001 §9 全部通过）。
> **历史状态注记**：本规格为 M3 历史里程碑规格（约定 2026-11-15），已由后续里程碑落地取代；正文中的旧包路径、13 个哨兵与「不做任务级重试/LO 侧零落地流式」等均为当时基线。现行实现与公共契约见 [架构落地说明](../architecture.md)、[SDK 开发指南](../sdk-guide.md)、[SPEC-006 §12](../spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12)；原文保留为历史基线。

## 1. 概述

### 1.1 目标与范围

在 M2 已验证的 `uno` 底层之上交付 SDK 层：`converter` 公共 API（`New/Convert/ConvertBatch`、能力查询、流式接口）、`pool` 调度层（Worker 状态机、健康检查、失效隔离、可配置重连）、错误分类体系、输出校验与原子落盘、安全基线（目录白名单/大小上限/临时文件）、`cmd/lo-convert` CLI。

不在本轮：版本矩阵与 1000 次稳定性（M4/AC-019/020/030 基准报告）、README 与 CI 发布（M5）、任务级重试（FR-13，v1.0 不做）、LO 侧零落地流式（FR-18）。

### 1.2 关键设计决策

| 决策 | 选择 | 理由 | 状态 |
| --- | --- | --- | --- |
| 包分层 | `converter` → `pool` → `uno` → `urp` 四包；`converter` 可直接使用 `uno` 公开底层 API（实现记录 Q2 已定） | H7 分层互不越界 | 本规格定稿 |
| Worker 所有权 | 一个 Worker 绑定一个 endpoint，持有 `*uno.Session` 与不可变能力快照 | FR-08 / A2 | PRD 已定 |
| 摘除仲裁 | `Release` 只改状态；unhealthy Worker 由健康检查（10s 周期）统一仲裁：探活通过回 idle，失败计次后走重连 | FR-08「超时后保持 unhealthy，由健康检查判定」；避免多路径竞态 | 本规格定稿 |
| 重连触发 | 仅健康检查判定连接失效后触发；Acquire 等待重连结果（singleflight），不自行重连 | FR-09 / A7 / D2 | PRD 已定 |
| 「可接受新加载」探针 | 创建 Desktop（XDesktop）+ `getComponents()` 枚举计数必须为 0（XEnumeration 迭代） | 识别超时残留/close veto 泄漏的文档；官方 IDL 已核验 | 本规格定稿 |
| 错误映射 | `converter.Error{Op,Code,Source,Err}`；13 个哨兵与 Code 1:1（A13）；底层 `uno` 哨兵 1:1 映射，`urp` 错误分类见 §5 | spec-001 §11 要求统一映射 | 本规格定稿 |
| 加密文档 | 加载异常类型为 `task.*PasswordRequest` 族（已注册 6 个类型）→ `ErrEncryptedDocument`；不挂起等待交互 | FR-03/FR-12；MediaDescriptor.idl:232「no InteractionHandler → exception thrown」 | 本规格定稿 |
| 输出校验 | 内置静态签名表（PDF `%PDF-`；OOXML/ODF `PK\x03\x04`）；未注册格式降级「存在+非空」并在 `Result` 标注 | A10；签名数据不进能力表 | 本规格定稿 |
| 流式形态 | channel 接口：请求 chan → 结果 chan；同序产出；并发 ≤ MaxWorkers；预取窗 = in-flight ≤ MaxWorkers + 结果缓冲 = Prefetch | A18/A19；US-007 | 本规格定稿 |
| 数据通道 | 路径输入直通 LO（L1）；字节流输入先 staging（L2 内存 < SpillThreshold，L3 临时文件 ≥ 阈值），LO 侧仍 file:// URL | D5/§0.2；FR-20 | 本规格定稿 |

## 2. 架构设计

### 2.1 包结构

```
cmd/lo-convert/      CLI（main + 子命令），仅组装 converter.Options
converter/           公共 SDK：Options/Request/Result/Error、Convert 生命周期、
                     输出校验、安全限制、批量、流式、临时文件配额
pool/                Worker、Pool、健康检查、重连策略（注入 dial，可单测）
uno/                 仅新增：XDesktop/XEnumeration/密码请求异常链/桌面组件枚举探针
urp/                 不改动
```

依赖方向：`cmd → converter → {pool, uno}`，`pool → uno → urp`。

### 2.2 状态机（FR-08）

```
        Acquire                Release(reusable)
 idle ──────────→ busy ────────────────────────→ idle
  ↑                 │ Release(!reusable) 任意原因
  │                 ▼
  │             unhealthy（摘除，不接新任务）
  │      健康检查探针：通过 → idle；失败计次
  │                 │ 连续 3 次失败
  │                 ▼
  │   reconnecting（singleflight，A7 策略退避）
  │      成功+探针通过 → idle（重建会话+能力表）
  │      探针失败（残留任务）→ 保持 unhealthy，本轮不再重连
  │      耗尽 → removed（ErrWorkerUnavailable）
  └────────────────────────────────────────────
```

- `busy → unhealthy` 的释放原因只影响日志与错误分类，不改变仲裁路径（超时/协议/清理失败/连接错误统一由健康检查复核）。
- 超时任务（AC-009）：Worker 摘除（unhealthy），健康检查通过后方可复用；不直接触发重连。PRD 原文「由健康检查判定连接是否仍可用」。
- 连接错误（busy 期间检测到连接断开/Runtime 崩溃）：Release 为 unhealthy；健康检查探针失败 → 进入重连。

### 2.3 重连策略（A7 定稿）

`ReconnectPolicy{MaxAttempts:3, InitialInterval:200ms, BackoffFactor:2, MaxInterval:5s, TotalWindow:30s}`。次数与窗口任一先到即耗尽。重连成功：URP 握手 → ComponentContext → ServiceManager → Desktop → `DiscoverCapabilities` → 探针（Desktop+组件计数 0）→ 入池。任一失败按策略继续；探针失败保持摘除（不消耗次数？——不：探针失败视为本轮重连失败，计一次尝试，避免无限快循环）。等待中任务的三种结局（FR-09）由 Acquire 的 ctx 与 pool 状态信号实现。

> 实现状态补记（2027-01-01）：`MaxAttempts` 现行实现口径为**重连循环的总 dial 次数（含首次立即拨号）**，默认 `3` 对应约 0/200/600ms 三次拨号（退避间隔 200ms、400ms），与本节「次数与窗口任一先到」同时生效。重连进程就绪计时：计划内 RSS 重启先等 `restart(ctx)` 完成再起算 `TotalWindow`；Standalone 非 RSS 重连（`restart == nil`，含意外断连、健康检查失败与 `MaxTasksPerWorker`/`MaxWorkerLifetime` 连接级回收）在 `MaxAttempts`/`TotalWindow` 起算前先调内部 `ProcessReady`（`Runtime.WaitProcessReady`，进程已存活就绪立即返回），且进入循环后每次后续拨号前也复查一次（用外层 Pool ctx 等待、不延长 `TotalWindow` 固定 `deadline`，不消耗 `MaxAttempts`），Remote 不注入该钩子、行为不变。首次门控或循环内复查返回错误（如监督永久放弃 `w.supervising == false`）且 Pool `ctx.Err() == nil` 时使 Pool `failReconnect` 置 `removed`；循环内复查若耗尽了 `TotalWindow` 剩余时间，复查返回后不再拨号并按窗口超时收敛（含 `context.DeadlineExceeded`）；正常 `Pool.Close` 取消钩子 ctx（`ctx.Err() != nil`）则直接退出重连、不算恢复失败。详见 `docs/decisions-and-open-questions.md` §6.38。

### 2.4 健康检查（A9 定稿）

周期 10s；单次探针超时 5s；连续失败 3 次判不健康并触发重连。探针 = 创建 Desktop + getComponents 计数（空闲 Worker 应为 0；非 0 视为不干净，等价探针失败）。健康检查同时复核所有 unhealthy（非 removed）Worker：探活通过 → 回 idle。

### 2.5 converter 主调用链

```
Convert(ctx, req)
 1. 校验（Format 词法与选填推断/冲突检查、Source/Destination、白名单、大小上限）→ ErrInvalidRequest
    （FilterName 为空时 Format 可省略并由 Destination 扩展名推断；两者不一致或无扩展名且缺 Format/FilterName 报错；见 D23）
 2. 输入 staging（字节流 → L2/L3 数据通道，配额背压）
 3. 有效超时 = min(L1 ctx, L2 req.Timeout, L3 WorkerTimeout)（A9）
 4. pool.Acquire(ctx) → Worker + 发起时刻能力快照
 5. FileURL(Source) / 临时输出 = Destination 同目录 + 随机后缀
 6. loadComponentFromURL(Hidden/ReadOnly/MacroExecutionMode=0/UpdateDocMode=0)
    └ 密码请求异常族 → ErrEncryptedDocument（不挂起）
 7. 文档服务 → snapshot.ResolveFilter（FR-04 解析表）
 8. storeToURL(tempOut, FilterName, Overwrite=true)
 9. close(false)：CloseVetoException 有限重试 3 次（间隔 200ms），仍 veto → ErrCleanupFailed
10. 输出校验（存在/非空/签名/大小上限）→ ErrOutputInvalid
11. 原子替换目标（Windows 降级先删后移并文档化）
12. Release(reusable=true)；清理 staging 临时文件（全路径）
```

失败路径：清理临时输出与 staging；按 §5 分类并决定 Release 语义（v1.0 统一 unhealthy，由健康检查仲裁，简化且符合 FR-08 状态说明）。

## 3. 数据模型

### 3.1 公共类型（converter 包）

```go
type Request struct {
    Source, Destination string      // 本地路径（D3）；与 Reader/Writer 互斥
    Format, FilterName  string
    ReadOnly, Overwrite bool
    Timeout             time.Duration // L2
    AutoDetectFilter    bool          // 默认 true
    SourceReader        io.Reader     // 字节流输入（FR-19）
    DestinationWriter   io.Writer     // 字节流输出
}

type Result struct {
    Source, Destination, Format, FilterName string
    Duration, LoadDuration, ExportDuration  time.Duration
    Size                 int64
    OutputValidated      bool
    Err                  error // A6：nil 表示成功
}

type Error struct {
    Op     string // load/export/close/validate/cleanup/acquire/reconnect/stage
    Code   Code   // A13 枚举
    Source string
    Err    error
}
```

`Capabilities` 对外视图由 converter 包定义（不暴露 `uno` 类型）：`{ProductName, Version, BuildID, Endpoint, ConnectedAt, Filters []FilterView}`；`FilterView{Name, UIName, DocumentService, Type, Import, Export, Default bool, Extensions []string}`。与 FR-04 同一份底层快照（FR-14）。

### 3.2 配置（FR-02 / A2 / A7 / A9 / A19 / A20 / A21）

| Option | 默认 | 校验（New 阶段，AC-013） |
| --- | --- | --- |
| WithEndpoint / WithEndpoints | 无 | 非空、host:port 合法、去重；互斥 |
| WithMaxWorkers | endpoint 数 | ≥1 且 ≤ endpoint 数 |
| WithWorkerTimeout | 90s | >0 |
| WithReconnectPolicy | A7 默认 | 次数 ≥0；间隔 >0；退避 ≥1；上限 ≥ 初始；窗口 >0 |
| WithRetryPolicy | 占位不生效 | 非负即可（A8） |
| WithLogger | slog.Default() | 非 nil |
| WithLimits | 关闭 | MaxInputSize/MaxOutputSize ≥0（0=不限）；AllowedDirs 非空串 |
| WithStreamBufferSize | 64KiB | >0 且 ≤ MaxBufferSize |
| WithMaxBufferSize | 8MiB | ≥ StreamBufferSize |
| WithSpillThreshold | 8MiB | ≥ StreamBufferSize |
| WithMaxTempFileSize | 256MiB | >0 |
| WithTempFileQuota | 1GiB | >0 |
| WithTempDir | 系统临时目录下 0700 子目录 | 存在/可写/0700 |
| WithStreamPrefetch | min(MaxWorkers,2) | 1..MaxWorkers |

## 4. 接口与交互契约

### 4.1 pool 包（导出最小面）

```go
type Pool struct { /* 私有 */ }
func New(endpoints []string, opts ...Option) (*Pool, error)
func (p *Pool) Acquire(ctx context.Context) (*Worker, error)
func (p *Pool) Release(w *Worker)           // 复用回池（仅 busy→idle 合法）
func (p *Pool) Drain(w *Worker)             // 摘除（busy→unhealthy）
func (p *Pool) Close() error                // 幂等；关闭所有会话
func (p *Pool) Capabilities(ctx) (*uno.Capabilities, error) // 任一健康 Worker 快照
func (p *Pool) Stats() Stats                // 可观测：状态计数/在册临时文件/重连次数

type Worker struct {
    Endpoint() string
    Session() *uno.Session     // 仅 converter 层使用
    Capabilities() *uno.Capabilities
}
```

`New` 阶段即建立全部会话并完成首次能力探测；任一失败 New 返回错误（AC-023：探测失败明确报错，不建「能力不明」实例）。

### 4.2 converter 包

```go
func New(opts ...Option) (*Converter, error)
func (c *Converter) Convert(ctx, Request) (Result, error)
func (c *Converter) ConvertBatch(ctx, []Request) ([]Result, error)
func (c *Converter) ConvertStream(ctx, <-chan Request) <-chan Result
func (c *Converter) Capabilities(ctx) (*Capabilities, error)
func (c *Converter) Runtime(ctx) (*RuntimeInfo, error)
func (c *Converter) RefreshCapabilities(ctx) error
func (c *Converter) Close() error   // 幂等；ErrClosed 语义
```

## 5. 错误处理与分类（FR-07 / A13）

Code 枚举（字符串常量）：`CLOSED / WORKER_UNAVAILABLE / UNSUPPORTED_FORMAT / FILTER_NOT_FOUND / INVALID_REQUEST / AMBIGUOUS_FILTER / TIMEOUT / PROTOCOL / CONNECTION / OUTPUT_INVALID / IO / ENCRYPTED_DOCUMENT / CLEANUP_FAILED / INTERNAL`（兜底）。哨兵与 Code 1:1（INTERNAL 无哨兵）。

映射规则（`classify(op, source, err)`）：

| 底层错误 | Code / 哨兵 | Worker 处置 |
| --- | --- | --- |
| `uno.ErrInvalidRequest` 等 4 个解析哨兵 | 同名映射 | 可复用（健康检查仲裁后回 idle） |
| `context.DeadlineExceeded` / 有效超时 | TIMEOUT | 摘除（不直接重连） |
| `urp.ErrClosed` / net 错误 / io.EOF 链 | CONNECTION | 摘除 → 健康检查 → 重连 |
| `*urp.RemoteError` 类型=`CloseVetoException`（重试耗尽） | CLEANUP_FAILED | 摘除 |
| `*urp.RemoteError` 类型=`DisposedException` | CONNECTION | 同上 |
| `*urp.RemoteError` 类型 ∈ 密码请求族 6 型 | ENCRYPTED_DOCUMENT | 可复用 |
| `*urp.RemoteError` 类型=`IOException`（load/store） | IO | 可复用 |
| 其他 URP 解码/编码异常 | PROTOCOL | 摘除 |
| 输出校验失败 | OUTPUT_INVALID | 可复用 |
| os 文件错误（staging/落盘） | IO | 可复用 |
| 重连耗尽 / 无可用 Worker | WORKER_UNAVAILABLE | removed |
| 其余 | INTERNAL（日志） | 摘除 |

错误链保留 `%w` 与 LO 异常类型名（`RemoteError.Type.Name`）。

## 6. 安全设计（FR-12 / A11）

- 目录白名单：规范化 + `filepath.EvalSymlinks` 后前缀比较（Source/Destination 均查）；默认关闭。
- 大小上限：输入 stat、输出校验阶段；超限拒绝/判失败并清理。
- 加载属性显式 `MacroExecutionMode=0`、`UpdateDocMode=0`；可由 Request 级覆盖（文档化）。
- 临时目录 0700；临时输出与目标同目录随机后缀；staging 临时文件受配额与单文件上限约束，全路径清理。
- `Close()` 幂等；关闭后所有入口返回 `ErrClosed`（CLOSED）。

## 7. 流式与数据通道（FR-19 / FR-20）

- `ConvertStream`：dispatcher 从输入 chan 读取（in-flight ≤ MaxWorkers + Prefetch 预取窗），执行并发 = MaxWorkers；结果按输入序经 reorder 缓冲产出；结果 chan 容量 = Prefetch（背压）；ctx 取消 → 停止读取、在途任务随 ctx 失败、drain 后关闭结果 chan。
- `ConvertBatch` 基于同一 `convertOne`；并发 ≤ MaxWorkers；等长同序；单项失败继续；整体不可用返回整体 error；ctx 取消停止派发，未派发项标记 context 错误。
- CLI `batch` 走 `ConvertStream`（FR-19 要求同一管道）。
- staging：字节流输入按 `StreamBufferSize` 分块读；累计 < SpillThreshold 驻留内存并写入 staging 临时文件（最终 LO 需 file 路径——L2/L3 均落 staging 文件，L2 与 L3 的差别在写入时机与配额占用时点；M3 实测以文档记录）；超 MaxTempFileSize 判失败。字节流输出：LO 导出至目标同目录临时文件，校验后流式拷贝至 Writer 并清理。
- 配额：`TempFileQuota` 全局计数，超限 Acquire 式等待（chan + ctx）；所有在册文件任务结束注销。

> 说明（诚实边界）：因 LO 侧加载/导出均为 URL 语义（D3），字节流输入必须完整 staging 为同主机文件后才能 load；「L2 内存缓冲」指 staging 完成前不全量双份驻留——流式复制到文件过程中峰值内存 ≈ StreamBufferSize。该边界写入交付文档，不宣称 LO 内部零落地（FR-18 另案）。

## 8. CLI（FR-11 / A15）

`lo-convert <subcommand>`，全局 flag：`--endpoint`（默认 `127.0.0.1:2002`，可用 `LO_ENDPOINT` 覆盖）、`--timeout`（默认 90s）。

> 实现状态补记（2026-11-22）：本段保留为 M3 决策基线。当前 CLI 默认 `ModeStandalone`（自行发现/启动本地 LibreOffice），新增全局 `--remote` 才连接已运行实例；`-e/--endpoint` 与 `LO_ENDPOINT` 仅在 `--remote` 下生效。详见 `docs/decisions-and-open-questions.md` §6.21 与 `docs/prd/prd-001-fr-ac.md` C.3。

> **版本查询更新（2026-12-30）**　下表中的 Runtime 版本查询属于 M3 历史行为。当前 `loctl version`、`loctl -v` 和 `loctl --version` 均离线显示 CLI 构建信息。查看 LibreOffice 实例版本可用 `loctl health`。见[决策记录 §6.37](../decisions-and-open-questions.md)。

| 子命令 | 行为 | 退出码 |
| --- | --- | --- |
| `convert SRC DST [--format F] [--filter N]` | 单文件转换；优先级 `--filter` > `--format` > `DST` 扩展名（`--format` 与 `DST` 扩展名不一致或 `DST` 无扩展名且缺 `--format`/`--filter` 时报用法错，退出 1） | 0 成功；1 参数/配置错；2 转换失败（错误码 stderr 输出） |
| `batch --format F [--outdir D] FILE...` | 基于 ConvertStream 逐项输出 `OK/FAIL src -> dst (err)`；仍要求 `--format` 或 `--filter` 至少其一（不从文件名推断批量格式） | 全部成功 0；任一失败 3；整体不可用 2 |
| `filters`（别名 `capabilities`） | 输出 Runtime 信息 + Filter 表（Name/UIName/Service/Type/Flags/Extensions） | 0/2 |
| `health` | 探测 + 能力非空校验 | 0 健康；4 不健康（1 为用法错误） |
| `version` | SDK 版本 +（--endpoint 时）Runtime 版本 | 0/2 |


> 实现状态补记（2027-01-01）：上表保留 M3 基线。当前 `loctl batch` 接受 `--format` 或 `--filter` 至少其一，实际退出码由 `cmd/loctl/batch.go` 的 `batchExitCode` 决定：全部成功为 `0`、全部文件失败或流中断（`seen < total`）为 `2`、部分失败为 `3`；每个文件的 `OK`/`FAIL` 行及公开错误码写在 **stdout**（非 stderr）。`loctl filters` 已支持筛选参数与 `-o table|csv|json`，参数非法（含已移除的 `plain`）退出 `1`，详见 `docs/prd/prd-001-fr-ac.md` §C.4。另上文中 `lo-convert` 命令名已更名为 `loctl`（不保留旧别名），全局默认启动本地 Standalone 实例、`-e/--endpoint` 仅配合 `--remote` 生效。`loctl batch` 仅传 `--filter` 时，输出扩展名取自该过滤器在实时能力快照中的首个 TypeDetection 扩展名（不再仅剥离源扩展名）；`--format` 与 `--filter` 同传时须与过滤器的 `Type` 或扩展名匹配，冲突、过滤器不存在或不可导出均按用法错退出 `1`（`resolveBatchFormat`）。

CLI 不启动 soffice；与库共用 Options/错误码。

## 9. 测试与验证

### 9.1 无 LO 单测

- Options 全量校验矩阵（AC-013）；Format 词法（AC-021 前两项在 converter 层的规范化）。
- classify 映射全表（含 RemoteError 各异常类型）。
- 输出校验器（签名/降级标注）；原子替换（含已存在目标覆盖、失败清理）。
- 白名单路径判定（含符号链接、`..`、大小超限）。
- 配额管理（并发 acquire/release、超限背压、ctx 取消）。
- ConvertBatch：等长同序、部分失败、并发上限、ctx 取消语义（注入 fake 执行器）。
- ConvertStream：同序、背压（慢消费）、取消、单项错误不中断（注入 fake 执行器）。
- pool 状态机：fake dial（net.Pipe 上的脚本 peer 或注入 error）模拟连接断开→重连成功/耗尽（AC-014/015 语义层）。

### 9.2 真实 Runtime 集成（LO_TEST_ENDPOINT，LibreOffice 26.8.3.1）

1. Convert：DOCX/XLSX/PPTX → PDF，中文/空格/`#` 路径，Result 各字段断言（AC-002/003/008/021）。
2. 加密文档：用 `storeToURL` + `Password` 属性现场生成加密 DOCX，Convert 断言 `ErrEncryptedDocument` 且不挂起（AC-021）。
3. 不支持格式：`Format=xyz` → `ErrUnsupportedFormat` 且含线索、无输出文件（AC-007）。
4. 输出目录不可写 → `ErrIO`、无残留（AC-010）。
5. Capabilities/Runtime 与 CLI `filters` 等价输出（AC-005/011）。
6. 重连：独立 scratch 实例（测试自行拉起/终止，不触碰既有进程）kill -9 → 健康检查发现 → 按策略重连；respawn 后重连成功（对象链重建+能力表重建）；不 respawn 则耗尽 → `ErrWorkerUnavailable`（AC-014/015）。
7. ConvertBatch：3 项含 1 损坏文件 → 2 成 1 败（AC-016）。
8. ConvertStream：100+ 项慢消费，断言逐项产出与背压（处理中 ≤ MaxWorkers+Prefetch）。

### 9.3 需求映射与未覆盖

| AC | 本轮 | 剩余 |
| --- | --- | --- |
| AC-002~011、AC-013~018、AC-021~029 | §9.1+§9.2 | — |
| AC-012 | 本地 `CGO_ENABLED=0 go build ./...` + `go list -deps` 无 cgo | CI 双版本交叉编译（M5） |
| AC-019/020/030 | — | M4 版本矩阵/稳定性/基准报告 |
| AC-022 race | `go test -race` 覆盖 pool/converter/stream | 重连刷新 singleflight 多任务并发 race（M4 压力） |

## 10. 未决问题与风险

- BuildID 仍无稳定远程来源（沿用 M2 结论，RuntimeInfo.BuildID 为空）。
- 健康检查 10s 周期意味着摘除后复用存在 ≤10s+ 仲裁延迟；压力场景下由 M4 评估是否缩短（A9 已定默认值，本轮不改）。
- 重连成功但 Runtime 不干净的判定依赖组件枚举：若 LO 内部存在非文档组件（如启动框架自身持有），探针可能误报；本机 26.8.3.1 实测验证。
- Windows 原子替换降级仅编译校验（A4）。
