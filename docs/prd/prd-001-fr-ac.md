# PRD-001 · 子文档 A：功能需求与验收指标

> **CLI 更名提示（2026-12-22，PRD-004）**：命令行工具已更名为 `loctl`，下文旧命令仅作历史记录，当前用法见 `README.md`、`docs/release.md` 与 `skills/loctl/SKILL.md`。

- 所属主文档: [`prd-001-go-libreoffice-uno-urp-converter.md`](prd-001-go-libreoffice-uno-urp-converter.md)
- 版本: v1.2（由 v1.1 单文档拆分，内容未删减）
- 最后更新: 2026-11-15
- 承载: FR-01~FR-20 完整定义、FR-08 失败闭环映射表、AC-001~AC-030 验收指标表、追踪矩阵
- 引用约定: `D1~D5` / `H1~H8` / `A1~A22` / `US-001~007` / 里程碑 `M0~M5` 定义见主文档；`CR-x` / `R-x` / ADR 见 [附录](prd-001-appendix.md)

---

> 2026-12-12 维护者更新首次发布范围，FR-13、FR-18 和已登记的实现缺口纳入 v1.0。下文保留需求历史，以 [首发验收清单](../spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12) 为当前发布门槛。

## A. 功能需求（FR-01~FR-20）

> 原主文档 §3 的全部 FR 条目原样迁移；FR-18 之后的 FR-19 / FR-20 为 D5 补充后新增的 P0 需求，按补充顺序编号。

<a id="fr-01"></a>

### FR-01 [P0] URP 可行性门槛与最小协议客户端

**描述**: 建立 Go ↔ 真实 LibreOffice 的 URP 会话，完成握手、类型编解码、远程对象引用、接口查询、方法调用与异常还原。**这是全项目的准入门槛**。

**前置条件**: 已按部署契约启动指定版本 LO 并监听 URP endpoint。

**业务流程**: TCP 连接 → URP 握手/会话初始化 → 解析初始 `XComponentContext` → 获取 ServiceManager → 创建 Desktop → `queryInterface(XComponentLoader)`。

**规则边界**:
- **里程碑 M0 的统一通过标准**（全项目一票否决门槛）：Go 在真实 LO 服务端完成上述完整会话初始化，并成功调用**一次无参、简单返回值的 UNO 方法**，其返回值与官方 SDK 客户端在同一 Runtime 上的结果一致，且连接可正常关闭。结论须写入 M0 报告。
- **否决范围**：M0 未通过即停止 URP 路线后续开发（FR-03 起全部暂停），触发方案复评；任何替代路线（含 LOK）须独立提案，不得用不完整协议实现勉强推进。
- URP 消息结构、类型描述、远程引用标识、调用关联必须依据官方 `binaryurp` / `bridges` 源码与 UNO IDL；不确定的协议细节须显式标注并通过实验验证，不得虚构字段。
- 每种消息需独立编码/解码测试；固定测试向量须取自官方实现产出的参考字节流或与官方实现交叉验证，**禁止只用自编码自解码 round-trip 证明兼容**；若无法取得参考字节流，须在 M0 报告中说明替代验证方案，不得宣称已验证。
- 本 FR 为内部能力，不对外暴露 `ObjectRef` / `Any` 等协议类型。

**验收关联**: AC-001（里程碑 M0）。全仓库 `CGO_ENABLED=0` 构建约束见 AC-012（里程碑 M5），与本门槛无阶段绑定。

---

<a id="fr-02"></a>

### FR-02 [P0] 配置与 `New()` 阶段校验

**描述**: 通过 Option 模式配置 SDK，所有配置错误在 `New()` 返回，不推迟到首次转换。

**前置条件**: 无。

**配置项（最低集）**:

| 配置 | 说明 | 校验 |
| --- | --- | --- |
| `WithEndpoint(addr)` / `WithEndpoints([]string)` | URP endpoint；单端点为快捷方式 | 非空、格式合法、去重；两者互斥（A2） |
| `WithMaxWorkers(n)` | Worker 并发上限 | `n >= 1` 且 **不得超过可用 endpoint 数**；默认取 endpoint 数（A2） |
| `WithWorkerTimeout(d)` | L3 Worker 级超时（三层语义见 FR-12 / A9） | `d > 0`；默认 90s |
| `WithReconnectPolicy(p)` | 重连次数、初始间隔、退避倍数、间隔上限、总窗口 | 全部非负且合法，见 A7 |
| `Config.Retry.MaxAttempts` | 首次派发前的额外任务尝试次数 | 默认 0，最多 3 次，触发条件见 FR-13 |
| `WithLogger(*slog.Logger)` | 结构化日志注入 | 默认 `slog.Default()` |
| `WithLimits(...)` | 输入/输出大小上限、允许目录白名单 | 见 FR-12 |

**规则边界**:
- 阻塞操作必须接收 `context.Context`；连接必须有读写超时与显式关闭。
- 零值可用性：`New()` 未显式配置时使用文档化默认值并返回可用实例（前提是有默认 endpoint 或显式传入）。
- 不使用全局可变状态；`Close()` 幂等，关闭后调用返回 `ErrClosed`。

**验收关联**: AC-013。

---

<a id="fr-03"></a>

### FR-03 [P0] 单文件转换 `Convert`

**描述**: `Convert(ctx, Request) (Result, error)`，是 SDK 的主入口。

**前置条件**: `New()` 成功、至少一个健康 Worker、输入文件存在且可读、输出目录可写。

**业务流程**:
```
Acquire Worker → Validate Request → FileURL(Source/Destination)
  → LoadDocument(Hidden/ReadOnly) → Filter 解析(FR-04)
  → storeToURL(FilterName, Overwrite) → Close 文档
  → 校验输出(FR-06) → 原子落盘 → Release Worker
```

**状态说明**: 任务状态 `queued → running → succeeded | failed | timed_out`；`timed_out` **一律摘除 Worker 并标记不可复用**，不放回池（FR-08）；`failed` 按 FR-08「失败闭环映射表」判定。

**规则边界**:
- `Request` 字段：`Source`、`Destination`（本地路径，D3）、可选 `Format`（目标格式标识，如 `pdf`）、可选 `FilterName`（显式覆盖）、可选 `Options`（ReadOnly / Overwrite / Timeout / AutoDetectFilter）。
- 目标格式优先级：`FilterName` > `Format` > `Destination` 文件扩展名（2026-12-29 起，见 D23）。`FilterName` 为空时 `Destination` 带文件扩展名（如 `out.pdf`）可省略 `Format`，由后缀规范化推断；`Format` 与 `FilterName` 均为空且 `Destination` 无有效扩展名（含点文件 `.hidden`、尾点 `out.`、流模式无目标路径）→ `ErrInvalidRequest`。
- `FilterName` 为空且 `Format` 与 `Destination` 扩展名归一化后不一致（如 `Format=pdf` 配 `out.docx`，或 `jpeg` 配 `.jpg` 别名）→ `ErrInvalidRequest`；`FilterName` 非空时不从 `Destination` 回填 `Format`、不做冲突检查。
- `Format` 词法：大小写不敏感、忽略前导点（`.pdf` 与 `pdf` 等价）、去除首尾空白；**仅作为目标格式标识参与能力表匹配**，不得当作 Filter 名或文件扩展名硬编码（D4）。
- `AutoDetectFilter` 默认开启；显式关闭且 `FilterName` 为空时，即使 `Format` 非空也返回 `ErrInvalidRequest`（FR-04 解析表 2a）。
- `Result` 至少含：`Source`、`Destination`、`Format`、`FilterName`（本次实际使用）、`Duration`、`Size`、`Err`（A6：单项错误，`nil` 表示成功）。
- 不根据输入文件扩展名推断转换能力；输入类型检测交由 LO 完成（FR-04）。
- `FileURL()` 独立实现：相对转绝对、路径规范化、空格/中文/特殊字符编码，禁止简单字符串拼接；跨平台需测试。
- v1.0 **不支持带密码文档**：检测到密码/交互请求时返回 `ErrEncryptedDocument`，不得在 headless 下挂起等待交互（FR-07 / FR-12）。

**验收关联**: AC-002、AC-003、AC-004、AC-021。

---

<a id="fr-04"></a>

### FR-04 [P0] 运行时能力探测与 Filter 解析（D4 落地，核心需求）

**描述**: **不硬编码任何"支持格式列表"**。SDK 的转换能力 = 当前连接的 LibreOffice 安装实际具备的导出能力。

**前置条件**: URP 会话建立成功；`FilterFactory` 与 `TypeDetection` 服务可访问。

**能力表构建（数据来源经官方文档复核，H8）**:
- 官方 `FilterFactory` 实现 `XNameAccess`，`getByName` 返回 `sequence<PropertyValue>`；官方属性表为 `Name`、`UIName`、`UINames`、`Type`、`DocumentService`、`FilterService`、`Flags`、`UserData`、`FileFormatVersion`、`TemplateName`。**官方属性表未列出 `Extensions`**；扩展名线索位于 `TypeDetection` 的类型条目中，`Type` 也是内部类型名（如 `pdf_Portable_Document_Format`）而非 `pdf` 这类友好标识。
- 因此能力表 = `FilterFactory` 的 Filter 记录 **联合** `com.sun.star.document.TypeDetection` 的类型条目构建。每条记录至少含 `Name`、`UIName`、`DocumentService`、`Type`、`Flags`，以及**经关联得到并标注来源**的扩展名线索（允许部分缺失）。
- `Flags` 的 IMPORT / EXPORT / DEFAULT / PREFERED 位值与常量须查官方源码确认跨版本稳定性，**PRD 不指定具体数值**，由 SPEC 定稿。`TypeDetection` 类型条目的 `Preferred` 布尔属性同时关联到对应 Filter 记录，作为导出后缀/格式消歧依据之一。
- **M0 PoC 必验项**：实测目标版本 `getByName` 运行时返回的完整属性集，确认扩展名线索的实际获取路径；若运行时确实返回扩展名类属性，以实测结果为准并写入兼容性记录。**不得把官方 IDL 未列出的属性写成确定字段**。
- 能力表同时采集 `ProductName`、`Version`、`BuildID`，供 FR-14 使用。
- **并发口径**：能力表为不可变快照，刷新时原子替换；任务绑定其发起时刻的快照；重连刷新采用 singleflight 避免惊群；Worker 状态转换互斥（`go test -race` 无竞争）。
- **刷新触发点**（2026-12-12 首发范围更新）：连接/重连成功后必须重建；调用方显式 `RefreshCapabilities()`；可选周期性刷新由 `Config.CapabilityRefreshInterval` 启用（默认 0 关闭；正数按间隔后台刷新，刷新失败保留上一次有效快照并记录告警，关闭时停止）。不做逐次转换自动刷新；首次构建或显式刷新时能力表为空或探测失败一律**明确报错**，不静默按空表继续转换（见 §5.4）。

**Filter 解析顺序**（无格式白名单，只有解析规则）:

| 优先级 | 条件 | 行为 |
| --- | --- | --- |
| 1 | `Request.FilterName` 非空 | 校验能力表中存在、具备 EXPORT 能力、且与已加载文档服务匹配；通过后直接使用 |
| 2a | `FilterName` 空、`AutoDetectFilter=false` | `ErrInvalidRequest`（即使 `Format` 非空），要求显式指定 `FilterName` |
| 2 | `FilterName` 空、`Format` 非空、`AutoDetectFilter=true` | 在能力表中筛 **EXPORT + `DocumentService` 匹配当前已加载文档 + `Format` 与扩展名线索/`Type` 语义匹配**，推导 `FilterName`。匹配采用**运行时反查能力表**，不设静态 `Format→FilterName` 映射；具体匹配算法由 SPEC 定义 |
| 3 | 唯一命中 | 使用该 Filter，`Result.FilterName` 回填实际值；同一文档服务内多命中时依次按 `Flags` 含 DEFAULT 位 → `TypeDetection.Preferred` → `Flags` 含 PREFERED 位逐级收窄（仅当子集非空且严格小于当前候选集时采用），收窄到 1 个即采用，仍多命中转 4（见 D23） |
| 4 | 多个命中 | `ErrAmbiguousFilter`，要求调用方显式指定 `FilterName`（不静默选错，见 A16） |
| 5 | 零命中 | `ErrUnsupportedFormat`，错误上下文附当前可用的目标格式线索 |
| 6 | `FilterName` 为空且 `Format`（含 `Destination` 后缀推断结果）为空 | `ErrInvalidRequest` |

**规则边界**:
- 「LO 支持哪些我就支持哪些」的准确含义：**导出侧**由能力表决定；**导入侧**由 LO 自身类型检测决定，SDK 不维护输入格式白名单。
- **顺序**：必须先加载文档、确定其 `DocumentService`，再做导出 Filter 解析，以防 `Format` 跨文档服务误判（例如同为 pdf 却选中 writer/calc/impress 中错误的一个）。
- 能力表中存在某 Filter **不等于**转换一定成功：仍需检查 EXPORT 能力、文档服务匹配，并在失败时保留 LO 返回的异常上下文。
- `Format` 是规范化后的用户友好目标标识，不是 UNO Filter 名称、也不是文件扩展名硬编码；桥梁是运行时能力表反查。
- 不允许以 LibreOffice 版本号作为能力判断依据；版本号只用于日志、诊断与兼容性记录。
- `FilterName` 显式指定但能力表中不存在 → `ErrFilterNotFound`；存在但无 EXPORT 能力 → `ErrUnsupportedFormat`。
- 能力表数据来源、Flags 位值、`Format` 匹配算法若无法在 M0/M2 实测确认，须记录为已知限制，**不得虚构属性或声称已完成能力探测**。

**验收关联**: AC-005、AC-006、AC-007、AC-011、AC-022、AC-023。

---

<a id="fr-05"></a>

### FR-05 [P0] 文档加载、导出与生命周期

**描述**: 通过 `XComponentLoader.loadComponentFromURL` 加载、`XStorable.storeToURL` 导出、`XCloseable.close(false)` 关闭。

**前置条件**: Desktop 服务与 `XComponentLoader` 已获取。

**规则边界**:
- 加载属性至少含 `Hidden`、`ReadOnly`；宏与外部资源策略必须真正落到加载属性（如 `MacroExecutionMode` / `UpdateDocMode`，具体常量由 SPEC 依官方 IDL 定稿）：默认禁止自动执行不可信宏、禁止不必要的外部资源更新，且可由 `Options` 覆盖并文档化。不得把这些策略只写成文档声明。
- 输入路径转 UNO URL 后传入；目标 URL 同样处理。
- 无论成功或失败，都必须尝试清理已加载的文档对象；**清理错误不得覆盖原始转换错误**，只记录日志。
- **主流程成功但清理失败**：不得静默返回成功。须返回可分类的清理错误（`CLEANUP_FAILED`）并摘除 Worker，避免 LO 侧文档对象泄漏被当成转换成功（见 FR-07 / AC-024）。
- 优先 `XCloseable.close(false)`。官方 IDL 为 `close(boolean DeliverOwnership) raises (CloseVetoException)`：`false` 时调用方**始终保留所有权**，遇 veto 应做**有限次重试或稍后再试**，不得无限重试；有限重试后仍 veto 或状态不确定，判定为「状态不确定 → 摘除 Worker」（FR-08）。`XComponent.dispose()` 仅作为受控兜底、且仅对象所有者可调用；**「不得无条件重复释放」指 `dispose()` 之后不再对该对象调用释放，而非禁止 `close()` 的有限重试**。
- `context` 超时后不得假设远程关闭接口仍可安全调用；LO 内部转换无法被 `context` 中断，连接失效或残留任务未清时按 FR-08 / FR-09 处理，Worker 不得直接复用。
- 单次转换封装为明确生命周期，Worker 释放必须在所有路径上执行。

**验收关联**: AC-004、AC-009、AC-024。

---

<a id="fr-06"></a>

### FR-06 [P0] 输出有效性验证与落盘

**描述**: 导出完成后验证输出，避免把不完整文件当作成功结果返回。

**规则边界**:
- 至少校验：目标文件存在、非空、具备目标格式签名。PDF 校验 `%PDF-` 起始（可选 `%%EOF` 结束）；其他格式通过**按 `Format`/`Filter` 注册的可扩展校验器**或内置静态签名表校验。**签名数据不来自能力表**——官方 Filter 属性集不含签名字段（H8）；未注册格式降级为「存在 + 非空」并在结果中标注，不解析文档内容（A10）。
- 临时输出文件必须与**目标同目录、同文件系统**并使用随机后缀，成功后原子替换目标；失败时清理。独立临时目录仅用于其他中间产物且权限 `0700`（FR-12），不得因跨文件系统导致 `os.Rename` 失败。
- **Windows 降级**：标准库 `os.Rename` 无法原子覆盖已存在目标，v1.0 在 Windows 降级为「先删后移」或明确不支持覆盖并文档化；A4 已定 Windows 仅做编译校验，不做运行时功能验证。

> **v1.0 发布状态注记（2026-12-11）**：上文保留 PRD-001 的原始 A4 基线。发布就绪 PRD-003 将 Windows 验证提升为阻断式真机冒烟，`windows-smoke` CI 已完成真实转换、覆盖已有目标、staging 清理和关闭生命周期验证。Windows 进程树不回收、`GracefulSignal = Kill` 与目录项 `fsync` 缺失仍是已知限制。
>
> **状态更新（2026-12-12 首发范围）**：SPEC-006 §12 第 03 项已将 Windows Job Object 进程树回收纳入首次发布并完成真机验证，上文「Windows 进程树不回收、`GracefulSignal = Kill`」限制已被取代；现行 Windows 生命周期见 [SDK 开发指南 §9](../sdk-guide.md#9-已知限制) 与 [兼容性记录 §7](../compatibility.md#7-首发扩展范围本机验证2026-12-12)。
- 输出大小超过 `WithLimits` 上限时判为失败并清理。
- `Result.Size` 为最终落盘文件字节数；`Duration` 为端到端耗时（并记录加载/导出阶段耗时供基准使用）。

**验收关联**: AC-008、AC-010。

---

<a id="fr-07"></a>

### FR-07 [P0] 错误分类与错误链

**描述**: 上层业务通过 `errors.Is` / `errors.As` 判断错误类别，不解析 LO 原始错误字符串。

**规则边界**:
- 定义可判断的哨兵错误（与 A13 的 `Code` 枚举 **1:1 对应**）：`ErrClosed`、`ErrWorkerUnavailable`、`ErrUnsupportedFormat`、`ErrFilterNotFound`、`ErrInvalidRequest`、`ErrAmbiguousFilter`、`ErrTimeout`、`ErrProtocol`、`ErrConnection`、`ErrOutputInvalid`、`ErrIO`、`ErrEncryptedDocument`、`ErrCleanupFailed`。`INTERNAL` 仅为兜底码 / 日志用，不设业务哨兵。
- `Error{Op, Code, Source, Err}` 支持 `Unwrap()`；`Code` 使用文档化的枚举常量（见 A13），不接受随意字符串。
- 错误必须保留阶段上下文（`load` / `export` / `close` / `reconnect` / `validate` / `cleanup`）与 LO 异常类型。
- 错误分类决定是否可重试、以及 Worker 处置（完整闭环见 FR-08 失败闭环映射表）：

| 类别 | 示例 | 默认重试 | Worker 处置 |
| --- | --- | --- | --- |
| 参数/格式/Filter 错误 | 输入不存在、格式不支持、Filter 歧义/缺失、密码文档 | 否 | 可复用 |
| 协议错误 | URP 编解码异常 | 否 | 摘除 |
| 连接错误 | LO 退出、TCP 断开 | 触发 FR-09 重连；任务级重试（FR-13）默认关闭，开启后仅文件路径任务在租到 Worker 后首次派发前确认连接已断开且有空闲健康 Worker 时换 Worker（见 FR-13） | 进入重连流程 |
| 超时错误 | 任务超过期限 | **不默认重试** | **一律摘除** |
| 资源/输出错误 | 磁盘不足、目录不可写 | 否 | 可复用（IO 类） |
| 清理失败 | `close` 被 veto、文档对象未释放 | 否 | 摘除（状态不确定） |
| Worker 不可用 | 重连耗尽 | 否，直接返回 | `removed` |

**验收关联**: AC-007、AC-009、AC-010、AC-024。

---

<a id="fr-08"></a>

### FR-08 [P0] Worker 池、健康检查与失效隔离

**描述**: 一个 Worker 对应一个 endpoint / 一个 LO Runtime，同一时刻只执行一个转换任务。

**状态说明**: `idle → busy → idle | draining → unhealthy → removed`。**仅**「连接断开 / Runtime 崩溃 / 健康检查判定连接失效」的 `unhealthy` 进入 FR-09 重连流程；**任务超时一律摘除并标记不可复用**，超时后保持 `unhealthy`，由健康检查判定连接是否仍可用，不得直接对存活 endpoint 发起重连（D2 / §0.2 边界说明）。

**规则边界**:
- `Acquire(ctx)` 受 `MaxWorkers` 与 `ctx` 约束；`Release(worker, reusable)` 由 `reusable` 决定是否回池；无可用 Worker 时快速失败返回 `ErrWorkerUnavailable`，不无限排队（§5.4）。
- **必须标记不可复用并摘除**：URP 连接断开、协议编解码异常、LO 进程退出、**任务超时（无条件）**、文档关闭失败 / `close` 被 veto 导致状态不确定、健康检查失败。
- 健康检查：周期 10s、单次检查超时 5s、连续失败 3 次判为不健康（A9）；探针须包含「可接受新加载」判定，以识别 LO 侧残留转换任务。
- 摘除后不得把失效连接放回可用池；资源回收与 Runtime 重启由部署系统负责（D2）。
- Worker 独立 Profile 与端口由部署契约保证，SDK 不创建、不共享。
- 状态转换互斥；重连刷新采用 singleflight，避免多任务同时发现失效引发惊群（FR-04）。

**失败闭环映射表**（统一全文失败路径口径）:

| 失败类别 | 错误 | Worker 复用 | 是否重连 | 输出清理 |
| --- | --- | --- | --- | --- |
| 参数 / 格式 / Filter / 密码 | `ErrInvalidRequest` 等 | 可复用 | 否 | 清理临时文件 |
| IO / 输出目录不可写 | `ErrIO` | **可复用（`idle`）** | 否 | 清理临时文件，不残留 |
| 输出校验失败 / 超限 | `ErrOutputInvalid` | 可复用 | 否 | 清理临时文件 |
| 协议编解码异常 | `ErrProtocol` | 摘除 | 视连接是否失效 | 清理临时文件 |
| 连接断开 / Runtime 崩溃 | `ErrConnection` | 摘除 | **是（FR-09）** | 清理临时文件 |
| 任务超时 | `ErrTimeout` | **一律摘除** | 否（健康检查后另行判定） | 清理临时文件 |
| 文档清理失败 / veto | `ErrCleanupFailed` | 摘除 | 否 | 清理临时文件 |
| 重连耗尽 | `ErrWorkerUnavailable` | `removed` | 停止 | 清理临时文件 |

**验收关联**: AC-009、AC-014、AC-015、AC-024。

---

<a id="fr-09"></a>

### FR-09 [P0] 连接重连与可配置重连策略（D2 落地）

**描述**: 连接断开或 Runtime 崩溃后，SDK 对**既有 endpoint** 按可配置策略尝试重新建立 URP 会话；彻底不可用后返回可分类错误。

**前置条件**: Worker 因「连接断开 / Runtime 崩溃 / 健康检查判定连接失效」被标记 `unhealthy`；部署系统可能已在原 endpoint 重新拉起 LO。

**业务流程**:
```
检测到失效 → 从可用池摘除 → singleflight 按策略退避重连
  → 成功: 全量重建会话对象链 + 重建能力表(FR-04)
          + 「可接受新加载」健康检查通过 → 重新入池
  → 探针失败(残留任务): 保持摘除，交部署系统 kill-restart
  → 耗尽: Worker 置 removed → ErrWorkerUnavailable（含尝试次数、末次错误）
```

**规则边界**:
- **重连 ≠ 启动进程**：全过程不得调用 `exec.Command` 启动 `soffice`（H3 / D2）。
- 策略参数可配置：最大尝试次数、初始间隔、退避倍数、间隔上限、总重连时间窗口；默认值见 A7（3 次重试**不含**首次连接；次数与总窗口**任一先到**即判定耗尽）。
- 重连成功后必须**全量重建对象链**：URP 握手 → 初始 `XComponentContext` → ServiceManager → Desktop → 接口查询；旧会话中的远程引用（Desktop、文档 OID、bridge 缓存）全部失效，不得复用。同时重建能力表（FR-04）。
- **重连成功 ≠ Runtime 干净**：`context` 超时无法中断 LO 内部转换，重连到未重启的同一实例时可能有残留任务。必须通过「可接受新加载」探针；探针失败时 Worker 保持摘除，交部署系统 kill-restart，不得放行新任务（§0.2 边界说明）。
- **等待中任务的三种结局**（重连期间该 Worker 不派发新任务）：① 重连成功且探针通过、任务 `ctx` 未到期 → 继续派发；② `ctx` 或任务超时先到 → 该任务返回 `ErrTimeout` / context 错误，由调用方决定是否重提（不静默丢弃）；③ 重连耗尽 → 等待任务统一返回 `ErrWorkerUnavailable`。三者均不得无限挂起。
- 重连耗尽后返回 `ErrWorkerUnavailable`，错误链保留末次连接错误；**不无限重试、不静默丢弃任务**。
- 任务级重试（FR-13）默认关闭。开启后只尝试另一个空闲健康 Worker，沿用任务原有的截止时间。

**验收关联**: AC-014、AC-015、AC-026。

> 实现状态补记（2027-01-01）：上文「3 次重试不含首次连接」与当前实现口径不同——`ReconnectPolicy.MaxAttempts`（默认 3）是**单次重连的总 dial 次数（含首次立即拨号）**，默认参数下三次拨号时点约为 0/200/600ms（两次退避间隔依次为 200ms、400ms）。此外，Standalone 的非 RSS 重连（意外断连、健康检查连续失败、`MaxTasksPerWorker`/`MaxWorkerLifetime` 连接级回收）在进入拨号循环前先等托管进程就绪（进程本已存活且端口就绪立即返回，不额外等待），**首次**进程就绪等待时间与 `MaxAttempts`/`TotalWindow` 分开计时；进入循环后每次后续拨号前还会复查一次进程就绪（存活立即返回、二次崩溃则等监督拉起），循环内复查不延长 `TotalWindow` 截止时间（复查耗完窗口剩余时间仍按窗口耗尽置 `removed`，监督永久停止则立即置 `removed`）；Remote 不注入进程就绪等待，仍立即计时。Pool 不自行 `exec.Command` 启动 `soffice` 的边界不变（Standalone 由 Runtime 监督负责拉起进程，Pool 只等待）。

---

<a id="fr-10"></a>

### FR-10 [P0] 批量转换 `ConvertBatch`（D1）

**描述**: `ConvertBatch(ctx, []Request) ([]Result, error)`，一次提交多个转换请求。

**规则边界**（A6 已定稿）:
- 返回切片与输入**等长、同序**；`Result.Err` 承载单项错误（`nil` 表示成功），便于定位失败项。不引入 `[]BatchResult` 等第二套返回类型。
- **允许部分失败**：单项失败不影响其余项继续执行；**整体 `error` 仅表达「整体不可用」**（SDK 已关闭 `ErrClosed`、无可用 Worker `ErrWorkerUnavailable`），此情形下不保证结果集可用。
- 并发度不超过 `MaxWorkers`；同一 Worker 同一时刻仍只执行一个任务（FR-08）。
- `ctx` 取消时停止派发新任务；已运行任务按各自超时收敛，结果集仍返回已完成任务的状态，未派发项标记 context 错误，不得静默丢弃。
- 批量的每项都走与 `Convert` **完全相同**的生命周期与校验（FR-03～FR-07、FR-12），不得有简化路径。

**验收关联**: AC-016、AC-025。

---

<a id="fr-11"></a>

### FR-11 [P0] CLI `cmd/lo-convert`（D1）

**描述**: 交付可独立编译的命令行工具，作为 URP 客户端使用，**不得启动 LibreOffice**。

**子命令最低集**（见 A15）:

| 子命令 | 用途 |
| --- | --- |
| `convert` | 单文件转换，参数：源、目标、可选 `--format`（目标路径无扩展名且未指定 `--filter` 时必填）、可选 `--filter`、endpoint、超时 |
| `batch` | 批量转换，输入为文件/清单，输出逐项结果 |
| `filters`（别名 `capabilities`） | 列出当前 LO 运行时支持的转换能力（D4 可发现性） |
| `health` | 健康检查，返回可判断的退出码（0 健康；4 不健康；1 为用法错误） |
| `version` | 输出 SDK 版本与连接的 Runtime 版本信息 |

> **2026-12-30 更新**　`loctl version`、`-v` 和 `--version` 统一为离线查询 CLI 构建信息。上表的 Runtime 版本探测已移除，查看 LibreOffice 版本可用 `loctl health`。见[决策记录 §6.37](../decisions-and-open-questions.md)。

**规则边界**:
- CLI 与库共用同一套配置、错误码与能力解析，不重复实现业务逻辑。
- 错误以非零退出码 + 结构化信息表达；批量时逐项输出结果。
- CLI 二进制须满足 `CGO_ENABLED=0` 静态编译（H2）；**随 SDK 同仓库、同 tag 发布**，CI 产出多平台二进制（A15 已定稿）。

**验收关联**: AC-011、AC-017。

---

<a id="fr-12"></a>

### FR-12 [P0] 安全基线

**描述**: 文档视为不可信输入；SDK 提供基础限制能力，部署侧承担资源与网络隔离。

| 项目 | v1.0 要求 |
| --- | --- |
| 输入/输出路径 | 提供可选目录白名单（`WithLimits`），默认关闭、由调用方开启（A11）；比较须基于**规范化并解析符号链接后的绝对路径**，防 `..` 穿越与 TOCTOU；面向不可信上传场景，文档必须强制提示「显式开启白名单 + 大小上限」 |
| 输入/输出大小 | 提供最大文件大小上限，超限拒绝 |
| 执行时间 | 三层超时：L1 `ctx` / L2 `Options.Timeout` / L3 `WithWorkerTimeout`（默认 90s）；**有效超时取三者中最严格者**（A9）；每个任务必须有超时 |
| 并发 | 限制 Worker 数量（FR-08） |
| 宏 | 默认禁止自动执行不可信宏：加载属性须**显式设置**宏执行策略（如 `MacroExecutionMode`，常量由 SPEC 依 IDL 定稿），可由 `Options` 覆盖并文档化；不得只停留在文档声明 |
| 外部资源 | 加载属性须限制不必要的外部资源更新（如 `UpdateDocMode`）；远程图片/链接/OLE 的 SSRF 风险由部署侧网络策略兜底并在文档明示 |
| 密码文档 | v1.0 不支持：检测到密码 / 交互请求返回 `ErrEncryptedDocument`，不得在 headless 下挂起等待交互（FR-03 / FR-07） |
| 临时文件 | 独立临时目录权限 `0700`；转换临时输出与目标同目录 + 随机后缀（FR-06）；任务结束清理 |
| 网络 | endpoint 默认绑定 `127.0.0.1`；跨主机部署不在 v1.0 支持范围（D3）；UNO 端口不得暴露公网、不视为具备认证能力 |
| 用户 URL | 不允许将用户提供的任意 URL 无限制传给 LO（FR-03 `FileURL`） |

**验收关联**: AC-018、AC-021。

---

<a id="fr-13"></a>

### FR-13 [P1] 任务级有限重试

`Config.Retry.MaxAttempts` 默认为 0，最多允许 3 次额外尝试。使用文件路径的任务租到 Worker 后，若在首次派发前确认连接已断开，可换另一空闲健康 Worker。所有尝试共享原执行槽位和截止时间，重连和任务重试独立计数。

验收包括默认关闭时的 AC-026，以及显式开启后的触发、取消、错误链、计数和单次提交，见 [SPEC-006 §12 第 02 项](../spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12)。原延期原因见 [PRD-003 v0.5](prd-003-v1.0-release-readiness.md)。

---

<a id="fr-14"></a>

### FR-14 [P1] `Runtime()` 与 `Capabilities()` 对外

**描述**: 对外暴露 `RuntimeInfo`（ProductName / Version / BuildID / Platform / Endpoint / ConnectedAt）与 `Capabilities`（Filters 列表，含 Import/Export 标记、DocumentService、Type 及经 `TypeDetection` 关联的扩展名线索）。

**规则边界**: 与 FR-04 使用**同一份能力表**（不可变快照），不设第二套真相；刷新触发点为「连接/重连成功后」与「显式 `RefreshCapabilities()`」，并可由 `Config.CapabilityRefreshInterval` 启用可选周期刷新（2026-12-12 首发范围更新；默认 0 关闭，正数按间隔后台刷新，刷新失败保留上一次有效快照并记录告警，关闭时停止）；首次构建或显式刷新探测失败、能力表为空**一律明确报错**，不进入「看似可用但能力不明」的降级态（§5.4）。

**验收关联**: AC-005、AC-023。

---

<a id="fr-15"></a>

### FR-15 [P1] 可观测性

**描述**: `log/slog` 结构化日志，底层协议包不直接打印日志。

**规则边界**: 日志由 `WithLogger` 注入；关键字段至少含 `op`、`source`、`destination`、`filter`、`worker`、`duration`、`error_code`；记录加载/导出/关闭阶段耗时；错误用 `%w` 包装保留错误链；不使用 `panic` 处理普通协议错误；不使用全局可变状态。

**验收关联**: AC-026。

---

<a id="fr-16"></a>

### FR-16 [P1] 多版本兼容与能力回归

**描述**: 以能力探测 + 稳定 UNO 接口为主，版本号只做记录；建立版本测试矩阵。

**规则边界**: 每个版本至少验证：URP 连接、ComponentContext、Desktop、接口查询、DOCX/XLSX/PPTX 加载与 PDF 导出、文档关闭后重复执行；**不得直接比较不同版本导出的 PDF 二进制**，改用文件有效性、页数、文本抽取、图片数量、耗时与内存；若使用渲染差异指标，必须固定同一 CI 机器与同一字体集，否则改用不依赖字体的指标（§1.4 已把保真度列为非目标）。未通过矩阵验证的版本不得宣称为兼容。矩阵范围见 A3 与 §5.3。

**验收关联**: AC-019。

---

<a id="fr-17"></a>

### FR-17 [P1] 压力与故障测试套件

**描述**: 覆盖连续 1000 次转换、多 Worker 并发、损坏文件、超大文件、密码保护文件（验证返回 `ErrEncryptedDocument` 且不挂起）、输出目录不可写、**Runtime 被强制终止**、转换中 TCP 断开、超时后残留任务、内存持续增长、同一输入反复转换。

**规则边界**: 测试结论需记录到兼容性/稳定性记录文档；不得把「未跑过的场景」写成已验证；稳定性门槛归里程碑 M4。

**验收关联**: AC-020。

---

<a id="fr-18"></a>

### FR-18 [P2] 纳入 v1.0 的原后续候选

> 编号说明：FR-19 / FR-20 是 D5「流式处理」补充后新增的 **P0** 需求，按补充顺序编号；优先级一律以 `[P0]/[P1]/[P2]` 标签为准，与编号顺序无关。

跨主机文件搬运和共享存储、UNO IDL 生成器、pipe 传输、Prometheus/OpenTelemetry 指标、HTTP 服务、文档预览与内容抽取、任务级重试（FR-13）、周期性能力表刷新和 UNO 无暂存流式回调均按 [SPEC-006 §12](../spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12) 验收。转换通道与 LibreOffice 过滤器内部临时文件的边界见[流式处理](../streaming.md)。LibreOfficeKit 路线须独立提案。

---

<a id="fr-19"></a>

### FR-19 [P0] 流式转换管道（D5 落地）

**描述**: 在保留 `Convert` / `ConvertBatch`（小批量便利接口）之外，提供**流式转换接口**用于大批量场景；结果逐项/逐块产出，不要求一次性构造完整请求切片或把全部输出驻留内存。

**前置条件**: `New()` 成功；调用方以流式方式提供输入（请求通道 / 迭代器）并消费输出（结果通道 / 迭代器）；文件路径输入与字节流输入均受支持。

**业务流程**:
```
输入流(带背压) → 预取(≤ Prefetch) → Acquire Worker
  → 数据通道策略(流式 / 内存缓冲 / spill) → 转换 → 输出流逐项产出
  → 清理临时文件 → Release Worker
```

**规则边界**:
- 流式接口形态（channel / `iter.Seq2` 等）由 SPEC 定稿，但必须满足：结果**逐项产出**、具备**背压**、`ctx` 取消可终止生产与消费、错误随对应项返回而非中断整个流（整体不可用除外）。
- 结果与输入**同序或携带可关联的任务标识**；单项失败不影响后续项（与 FR-10 语义一致）。
- 每个流式任务都走与 `Convert` **完全相同**的生命周期、Filter 解析（FR-04）、输出校验（FR-06）与错误处理（FR-07），不得因流式而简化。
- 并发度不超过 `MaxWorkers`；同一 Worker 同一时刻只执行一个任务（FR-08）。
- CLI `batch` 子命令必须基于**同一套流式管道**实现，不得另起「先全部读入再转换」的简化路径。
- **LO 侧边界**：文档加载/导出仍经同主机 `file://` URL（D3 / §0.2）；本 FR 不承诺 LO 内部零落地。

**验收关联**: AC-027、AC-028、AC-030。

---

<a id="fr-20"></a>

### FR-20 [P0] 数据通道策略、缓冲与临时文件配置（D5 落地）

**描述**: 定义「流式优先、内存缓冲/临时文件回退」的三级数据通道，并把缓冲区大小、spill 阈值、临时文件大小与总量等暴露为可配置项。

**三级策略（优先级从高到低）**:

| 级别 | 触发条件 | 行为 |
| --- | --- | --- |
| L1 流式（默认） | 调用方提供可流式输入/输出 | 边读边写、带背压逐块传递，不全量驻留内存，不产生中间临时文档 |
| L2 内存缓冲 | 无法流式（如调用方仅给出完整字节）且数据量 < `SpillThreshold` | 在受 `StreamBufferSize` 约束的内存缓冲中处理 |
| L3 临时文件 spill | 数据量 ≥ `SpillThreshold`，或显式要求回退 | 落到临时文件，受单文件大小上限与总量配额约束；任务结束立即清理 |

**可配置项（最低集，默认值见 A18~A22）**:

| 配置 | 含义 | 校验 |
| --- | --- | --- |
| `WithStreamBufferSize(n)` | 单个流式通道的缓冲区大小 | `n > 0`，且受 `MaxBufferSize` 约束 |
| `WithSpillThreshold(n)` | 超过该字节数由内存缓冲转临时文件 | `n > 0` 且 ≥ 缓冲区大小 |
| `WithTempDir(path)` | 临时文件目录 | 存在、可写、权限 `0700`（FR-12） |
| `WithMaxTempFileSize(n)` | 单个临时文件大小上限 | `n > 0`；超限判失败并清理 |
| `WithTempFileQuota(n)` | 同时在册临时文件总字节配额 | `n > 0`；超配额时**背压等待**而非无限增长 |
| `WithStreamPrefetch(n)` | 流式预取任务数 | `1 <= n <= MaxWorkers` |

**规则边界**:
- 所有配置错误在 `New()` 返回（FR-02），不得推迟到首个任务。
- 回退路径必须与流式路径**行为一致**（相同 Filter 解析、输出校验、错误分类与清理），仅数据承载方式不同。
- 临时输出文件与目标**同目录、同文件系统**并使用随机后缀，成功后原子替换（FR-06）；spill 文件同样受 `0700` 与配额约束。
- 临时文件生命周期绑定到**单个任务**，任务成功 / 失败 / 取消 / 超时**所有路径**都必须清理；清理失败按 FR-05 处理，不得静默泄漏。
- 配额耗尽或缓冲超限时通过背压让生产者等待，并可被 `ctx` 取消；**不得 OOM 或无限堆积临时文档**。
- 必须可观测：当前缓冲用量、spill 次数、在册临时文件数与字节数、峰值内存（FR-15 / §5.1）。
- 大批量场景的资源上界由 A18~A22 与基准报告共同定义，PRD 不虚构具体性能数字。

**验收关联**: AC-028、AC-029、AC-030。

---


---

<a id="ac-table"></a>

## B. 验收指标（AC-001~AC-030）

| 场景 ID | 验收点 | Given（前置） | When（触发） | Then（预期） |
| --- | --- | --- | --- | --- |
| AC-001 | URP 门槛（里程碑 M0） | 指定版本 LO 已监听 URP | Go 执行 FR-01 定义的完整会话初始化并调用一次无参 UNO 方法 | 握手成功、返回值与官方 SDK 客户端一致、连接可正常关闭；M0 报告记录能力表数据来源实测结论与固定向量来源 |
| AC-002 | 三类文档转 PDF | 健康 Worker，能力表已构建 | `Convert` DOCX / XLSX / PPTX，`Format=pdf`，不传 `FilterName` | 按 FR-04 运行时反查自动解析出对应 pdf Export Filter，产出有效 PDF，`Result.FilterName` 正确回填 |
| AC-003 | 中文与特殊字符路径 | 输入路径含中文/空格/`#` | 执行转换 | `FileURL` 正确编码，输出文件落在目标路径 |
| AC-004 | 文档生命周期 | 转换成功或导出失败 | 检查远程文档对象 | 所有路径都尝试关闭；清理错误只记日志、不覆盖原始错误；**主流程成功但清理失败**时按 AC-024 处理 |
| AC-005 | 能力查询 | 连接成功 | 调用 `Capabilities()` / CLI `filters` | 返回实际可用 Filter 列表与版本信息；与 FR-04 同一份能力表快照，扩展名线索标注来源 |
| AC-006 | 显式 Filter 覆盖与歧义 | `FilterName` 指定；或能力表存在多个匹配 EXPORT Filter | 执行转换 | 显式指定时校验存在 + EXPORT + 文档服务匹配后使用；不存在 → `ErrFilterNotFound`，无 EXPORT → `ErrUnsupportedFormat`；未指定且同一服务内多命中 → 依次按 `DEFAULT` 位、`TypeDetection.Preferred`、`PREFERED` 位消歧，仍多命中 → `ErrAmbiguousFilter` |
| AC-007 | 不支持的目标格式 | 能力表不含该目标格式 | `Convert` 传入未知 `Format` | 返回 `ErrUnsupportedFormat`，错误含可用目标格式线索，不写入任何输出文件 |
| AC-008 | 输出校验与落盘 | 导出正常完成 | 校验输出 | 文件存在、非空、签名正确（PDF `%PDF-`）；临时文件与目标同目录 + 随机后缀、成功后原子替换；`Result.Size` 与落盘一致；Windows 降级行为已文档化 |
| AC-009 | 任务超时 | 转换超过任务期限 | `ctx` 或 `Options.Timeout` 到期（三层取最严格者） | 返回 `ErrTimeout`；该 Worker **一律摘除、标记不可复用**；超时任务不默认重试；不直接对存活 endpoint 发起重连 |
| AC-010 | 导出失败清理（可判定） | 输出目录不可写 | 执行转换 | 返回 `ErrIO`；无残留临时文件；文档对象已清理；**Worker 回池 `idle`、保持可复用**（FR-08 失败闭环表） |
| AC-011 | CLI 能力可发现性 | LO 已启动 | `lo-convert filters` | 输出当前安装支持的 Filter；`lo-convert convert` 能完成一次转换；CLI 未启动任何 `soffice` |
| AC-012 | 纯 Go 约束（里程碑 M5） | 全仓库代码 | `CGO_ENABLED=0 go build ./...` + 交叉编译 | 全部通过；无 cgo 依赖、无 `exec.Command` 启动 LO、无跨语言中转 |
| AC-013 | 配置校验 | 非法配置（空 endpoint、`MaxWorkers<1`、负超时、非法重连策略、非法缓冲/spill 阈值） | 调用 `New()` | 在 `New()` 阶段返回错误，不推迟到首次转换 |
| AC-014 | 连接断开重连成功 | 重连策略已配置，LO 在原 endpoint 被外部拉起 | 强制断开 TCP | 按策略退避重连；**全量重建会话对象链 + 重建能力表**、「可接受新加载」探针通过后才重新入池；后续转换成功；全过程 SDK 未启动 `soffice` |
| AC-015 | 重连耗尽 | LO 长时间不可用 | 重连次数或总窗口**任一先到** | 返回 `ErrWorkerUnavailable`（含尝试次数与末次错误）；Worker 置 `removed`；等待任务按 FR-09 三种结局处理，不无限挂起、不静默丢弃 |
| AC-016 | 批量部分失败 | 3 个请求，其中 1 个为损坏文件 | `ConvertBatch` | 返回等长同序结果；2 成功 1 失败；失败项由 `Result.Err` 承载；并发度不超过 `MaxWorkers` |
| AC-017 | CLI 批量与健康 | CLI 与库共用配置 | `batch` / `health` | 逐项输出结果且基于同一流式管道；健康异常时返回退出码 4（用法错误为 1） |
| AC-018 | 安全限制 | 开启目录白名单与大小上限 | 传入白名单外路径、符号链接穿越或超大文件 | 在 URP 调用前拒绝，返回 `ErrInvalidRequest`；不向 LO 传递任意用户 URL；临时目录权限 `0700` |
| AC-019 | 版本矩阵（里程碑 M4） | 矩阵内每个 LO 版本 | 跑 FR-16 用例 | 结果记录到兼容性文档；未验证版本明确标注，不得宣称兼容；渲染类指标固定同一机器与字体集 |
| AC-020 | 稳定性（里程碑 M4） | 单 Worker | 连续 1000 次转换 | **SDK 侧无失败**（无 Worker/连接泄漏、无 panic、无协议错误、无临时文件残留），LO 侧失败单独归类；内存增长有实测报告；`go test -race` 无数据竞争 |
| AC-021 | Format 词法 / 自动探测开关 / 密码文档 | 能力表已构建 | 传 `.PDF` / ` PDF `；`AutoDetectFilter=false` 且未给 `FilterName`；输入加密文档 | 前两者大小写/前导点/空白被规范化；关闭自动探测返回 `ErrInvalidRequest`；加密文档返回 `ErrEncryptedDocument` 且**不挂起等待交互** |
| AC-022 | 能力表数据来源与并发 | M0 实测报告可用；多任务并发 | 构建能力表并同时 `Capabilities()` / `Convert` / 重连刷新 | 能力表仅使用官方 IDL 列出的属性 + `TypeDetection` 关联，不虚构 `Extensions` 等字段；不可变快照原子替换、任务绑定发起时快照、重连 singleflight；`go test -race` 无竞争 |
| AC-023 | 能力探测失败不静默 | `FilterFactory` / `TypeDetection` 不可用或返回空集 | 建立连接并触发能力构建 | **明确报错**，不进入降级态、不按空能力表继续转换；错误含失败原因与阶段上下文 |
| AC-024 | 清理失败与 close veto | 主流程成功但 `close(false)` 抛 `CloseVetoException` | 执行有限重试后仍 veto | 返回 `ErrCleanupFailed` 且**不静默返回成功**；Worker 摘除（状态不确定）；「不重复释放」指 `dispose()` 后不再释放，而非禁止 close 有限重试 |
| AC-025 | 批量整体不可用 / 取消 | SDK 已关闭、无可用 Worker；或流式中途 `ctx` 取消 | `ConvertBatch` | 整体不可用返回整体 `error`（`ErrClosed` / `ErrWorkerUnavailable`）；取消时停止派发、结果集返回已完成任务状态、未派发项标记 context 错误；每项生命周期与 `Convert` 一致 |
| AC-026 | 不干净 Runtime / 等待任务 / 可观测性 | 超时后重连到**未重启**的同一 LO，重连期间有等待任务 | 观察探针、等待任务结局与日志 | 「可接受新加载」探针失败时 Worker 保持摘除，Remote 由部署系统重启实例，Standalone 回收自有进程。等待任务按 FR-09 三结局收敛，日志含 `op/source/filter/worker/duration/error_code`，默认关闭任务级重试 |
| AC-027 | 流式接口与背压（D5） | 提交 1000+ 个转换请求 | 使用流式接口并放慢消费速度 | 结果**逐项产出**、不一次性构造全量请求/结果；生产受背压与 `MaxWorkers` 约束；`ctx` 取消可终止生产与消费；单项错误随对应项返回且不中断整个流 |
| AC-028 | 三级数据通道与配置（D5） | 分别提供流式输入、完整字节（小于/大于阈值） | 执行转换并观察数据通道 | 默认走 L1 流式；无法流式且 < `SpillThreshold` 走 L2 内存缓冲；≥ 阈值走 L3 临时文件 spill；三条路径行为一致（Filter/校验/错误/清理）；`WithStreamBufferSize` / `WithSpillThreshold` / `WithMaxTempFileSize` / `WithTempFileQuota` / `WithStreamPrefetch` 生效，非法值在 `New()` 报错 |
| AC-029 | 临时文件生命周期与配额（D5） | 并发大批量 + 人为触发超时/取消/失败 + 逼近配额 | 检查在册临时文件 | 所有路径任务结束即清理、无残留；临时目录 `0700`、随机后缀、与目标同目录同 FS；超配额时**背压等待**而非无限增长，可被 `ctx` 取消；不出现 OOM |
| AC-030 | 大批量资源上界基准（里程碑 M4） | 单/多 Worker，大批量流式转换 | 运行流式 vs 全量内存 vs 全量临时文件对照基准 | 报告给出峰值内存、在册临时文件数与总字节、spill 次数、缓冲用量、背压等待时长；证明流式路径存在可测资源上界；结论写入稳定性记录 |

> 实现状态补记（2027-01-01，AC-015）：「重连次数或总窗口任一先到」中的次数与总窗口均指进程就绪后的重连拨号阶段（`MaxAttempts` 为含首次立即拨号在内的总 dial 次数，`TotalWindow` 从首次拨号前起算）；Standalone 非 RSS 重连在起算前先等托管进程就绪（Remote 立即起算）。除次数/总窗口耗尽外，Standalone 进程监督永久放弃时（非 RSS 重连：`RestartLimit` 累计耗尽，`ProcessReady`/`WaitProcessReady` 返回错误；RSS 计划内回收：单次重启尝试失败或事件取消，2027-01-02 起 RSS 单事件由最多 `RestartLimit` 次收敛为 1 次，由回收 action `restart(ctx)` 直接返回错误而不经 `WaitProcessReady`），Pool 在非关闭状态下同样把 Worker 终态置 `removed`，等待任务按 FR-09 结局③收敛为 `ErrWorkerUnavailable`（公共码 `WORKER_UNHEALTHY`），不无限挂起；正常关闭路径（`Converter.Close` 先关 Pool 再关 Runtime）中的取消不触发误判 `removed`。详见 `docs/decisions-and-open-questions.md` §6.38。

---


---

## C. 追踪矩阵（FR ↔ AC ↔ US ↔ 里程碑）

| FR | 优先级 | AC（验收关联原文） | 用户故事 | 里程碑 |
| --- | --- | --- | --- | --- |
| FR-01 | P0 | AC-001（里程碑 M0）。全仓库 `CGO_ENABLED=0` 构建约束见 AC-012（里程碑 M5），与本门槛无阶段绑定。 | US-006 | M0 |
| FR-02 | P0 | AC-013。 | US-001 | M3 |
| FR-03 | P0 | AC-002、AC-003、AC-004、AC-021。 | US-001 | M2 / M3 |
| FR-04 | P0 | AC-005、AC-006、AC-007、AC-011、AC-022、AC-023。 | US-003 | M2 |
| FR-05 | P0 | AC-004、AC-009、AC-024。 | US-001 | M2 |
| FR-06 | P0 | AC-008、AC-010。 | US-001 | M2 / M3 |
| FR-07 | P0 | AC-007、AC-009、AC-010、AC-024。 | US-001 | M3 |
| FR-08 | P0 | AC-009、AC-014、AC-015、AC-024。 | US-002 | M3 |
| FR-09 | P0 | AC-014、AC-015、AC-026。 | US-002 | M3 |
| FR-10 | P0 | AC-016、AC-025。 | US-005 | M3 |
| FR-11 | P0 | AC-011、AC-017。 | US-004 | M3 |
| FR-12 | P0 | AC-018、AC-021。 | US-001 | M3 |
| FR-13 | P1 | AC-026 默认关闭、SPEC-006 §12 第 02 项显式重试 | — | v1.0 |
| FR-14 | P1 | AC-005、AC-023。 | US-003 | M3 |
| FR-15 | P1 | AC-026。 | US-002 | M3 |
| FR-16 | P1 | AC-019。 | US-006 | M4 |
| FR-17 | P1 | AC-020。 | US-006 | M4 |
| FR-18 | P2 | SPEC-006 §12 第 02、06–08、10–14 项 | — | v1.0 |
| FR-19 | P0 | AC-027、AC-028、AC-030。 | US-007 | M3 |
| FR-20 | P0 | AC-028、AC-029、AC-030。 | US-007 | M3 / M4 |

> 追踪矩阵用于评审与变更影响分析；AC 编号的完整语义见 §B 表，里程碑门槛见主文档 §6。

### C.1 实现状态补记（2026-11-16，代码审查修复轮）

> PRD 正文保留为决策时基线（D15）；本补记只登记根公共 API 的实现状态，不改写需求语义。决策依据见 `docs/decisions-and-open-questions.md` D16~D18 与 §6.11。

| 项 | 状态 |
| --- | --- |
| FR-12 / AC-018（安全基线） | **根公共 API 已满足**：`WithLimits`（目录白名单 + 输入/输出大小上限，`MaxOutputSize` 默认 512MiB、0 显式关闭）、`WithTaskTimeout` 三层超时、staging 0700/配额背压均可从根包配置并由引擎执行；白名单在文件操作前再解析规范路径（防 TOCTOU），导出看门狗超限提前中止 |
| FR-14（Runtime/Capabilities 对外） | **根公共 API 已满足**：`Runtime(ctx)` / `Capabilities(ctx)` / `RefreshCapabilities(ctx)`；UNO 层 `BuildID`/`Platform` 保持为空，根包在未探测到时可由 `Standalone.Metadata` 或远端 `Endpoint.Metadata` 回填，未配置时才为空（`convert.go:409-430`、`options.go:97,126-133`；D18 修订/SPEC-006 §12 第 11 项） |
| FR-20（数据通道与配置） | **根公共 API 已满足**：`WithStreamBufferSize`/`WithSpillThreshold`/`WithMaxTempFileSize`/`WithTempFileQuota`/`WithStreamPrefetch`/`WithTempDir`；`Request.SourceReader`/`DestinationWriter` 字节流 IO（与路径互斥） |
| AC-030（Metrics 可观测） | **根公共 API 已满足**：`Converter.Metrics()` 返回纯值 `loconvert.Metrics`，`Close` 后仍可读 |
| FR-13（任务级重试） | **已落地（2026-12-12 首发范围扩展，SPEC-006 §12 第 02 项）**：`Config.Retry.MaxAttempts` 默认 0（关闭），取值 0–3；文件路径任务租到 Worker 后，若首次派发前确认连接已断开，可换空闲健康 Worker；所有尝试共享原执行槽位与截止时间，重连与任务重试独立计数（见 FR-13 与 `docs/sdk-guide.md` §3.2）。原 v1.1 延期口径已被取代 |
| design §19 RSS/`MaxMemoryBytes` | **已落地（2026-12-12 首发范围扩展，SPEC-006 §12 第 04 项）**：仅 Standalone 支持 `PoolConfig.MaxMemoryBytes`（自管进程树 RSS 上限，0 关闭），超限排空并重启进程后重连恢复；Remote 模式非零值在 `New` 以 `INVALID_CONFIG` 拒绝（`options.go:145-147`、`options.go:352-354`、`convert.go:570-579`、`docs/sdk-guide.md` §9）。回收仍支持 `PoolConfig.MaxTasksPerWorker`/`MaxWorkerLifetime` 两个阈值 |

### C.2 实现状态补记（2026-11-18，任务终态枚举与错误码扩展）

> PRD 正文保留为决策时基线；本补记只登记实现状态，不改写既有 FR/AC 编号与原始验收文本。决策依据见 `docs/decisions-and-open-questions.md` D19。

| 项 | 状态 |
| --- | --- |
| FR-03 状态说明（`queued → running → succeeded \| failed \| timed_out`） | **终态枚举已落地**：根包 `loconvert.TaskStatus`（`Result.Status`）——`TaskUnknown`（零值）/`TaskSucceeded`/`TaskFailed`/`TaskCanceled`，`Err == nil` 必为 `TaskSucceeded`。只暴露终态：Queued/Running 在同步 Convert/Batch/Stream 语义下不可观测，不实现，无回调/任务查询 API。原 `timed_out` 由 `CONVERSION_TIMEOUT` 错误码表达；`storeToURL` 派发点之后未确认的超时/连接/协议/清理失败终态为 Unknown（优先于 Canceled/Failed），Worker 仍一律摘除（FR-08 不变） |
| FR-07 / A13（错误分类） | **公共码 20 → 21 → 22**：先新增 `INTERNAL_ERROR`（`ErrInternal`）接管「非引擎错误 / 未识别引擎码」兜底，后由 M6 新增 `WRONG_PASSWORD`（`ErrWrongPassword`）区分交互通道确认的密码错误；既有 21 个码字符串值不变。`EXECUTION_UNKNOWN` 收窄为引擎无法分类的执行结果（`CodeIO` 落在 load/export/finalize 之外的 op，如 stage/acquire）。「远端效果不确定」由 `Result.Status == TaskUnknown` 表达，调用方不应盲目重试，应先检查目标路径 |
| FR-15 / AC-030（可观测性） | `Metrics.TasksUnknown` 新增，为 `TasksFailed` 的**子集**（既有计数语义不变）；任务结果日志新增 `task_status` 字段（`unknown`/`succeeded`/`failed`/`canceled`） |
| FR-13（任务级重试） | **已落地（2026-12-12 首发范围扩展，SPEC-006 §12 第 02 项）**：`Config.Retry.MaxAttempts` 默认 0（取值 0–3）；终态枚举不引入重试 API，Unknown 任务仍明确不建议盲目重试 |

### C.3 实现状态补记（2026-11-22，CLI 默认 standalone）

> PRD 正文保留为决策时基线（D1 / FR-11）；本补记登记 CLI 运行模式的实现状态，不改写 FR-11 的需求语义与 AC 编号。决策依据见 `docs/decisions-and-open-questions.md` §6.21。

| 项 | 状态 |
| --- | --- |
| FR-11「CLI 不得启动 LibreOffice」 | **约束收窄为 `--remote` 路径**：CLI 默认 `ModeStandalone`，自行发现/启动/管理本地 LO（`internal/runtime/standalone`，D14 已允许 SDK 自启）；显式 `--remote` 时仍为 remote-TCP-only，只连接已运行实例、从不启动 LO。这与 D14 后 `design.md` 的 Standalone 进程管理口径一致 |
| FR-11「endpoint / 超时参数」 | `-e/--endpoint`（默认 `127.0.0.1:2002`，`LO_ENDPOINT` 可覆盖）与 `--remote` 配套；standalone 下该参数不生效（运行时自分配 loopback 端口） |
| 兼容性 | 默认行为变更：原先需要预先启动 headless 实例的脚本现在直接自启本地 LO；依赖旧行为的调用需显式加 `--remote` |

### C.4 实现状态补记（2026-12-29，CLI filters 筛选与多格式输出）

> PRD 正文保留为决策时基线；本补记只登记 CLI 行为演进，不改写 FR-11/AC-005/AC-011 编号与原始验收文本。依据：`docs/prd/prd-005-loctl-filters.md`、`docs/spec/spec-008-loctl-filters.md`。

| 项 | 状态 |
| --- | --- |
| FR-11 / AC-005 / AC-011（`loctl filters` / `capabilities`） | **已增强为筛选与多格式输出**：新增 `--name`/`-n`、`--service`/`-s`、`--ext`/`-x`、`--import`/`-i`、`--export`/`-E`、`--default`/`-d` 6 组筛选参数（跨维度 AND、同维度逗号 OR）与 `-o`/`--output` 三种格式（`table`/`csv`/`json`，默认 `table` 列对齐表格；实施时精简移除原 PRD-005/SPEC-008 中的 `plain`）；stdout 仅输出所选格式的纯数据，Runtime、匹配数与实际输出格式摘要输出到 stderr（重定向到普通文件且未显式传 `-o` 时在 stderr 提示默认写入 `table` 格式及扩展名不一致风险），原生支持 `>` 重定向导出纯净 JSON/CSV 文件；退出码保持 0/1/2 不变（含 0 匹配退出 `0`，stdout 写失败退出 `2`）。 |
