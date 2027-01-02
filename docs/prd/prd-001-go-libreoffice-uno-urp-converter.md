# PRD: Go 版 LibreOffice 远程文档转换 SDK（Pure-Go UNO/URP Converter）

> **CLI 更名提示（2026-12-22，PRD-004）**：命令行工具已更名为 `loctl`，下文旧命令仅作历史记录，当前用法见 `README.md`、`docs/release.md` 与 `skills/loctl/SKILL.md`。

- 最后更新: 2026-11-15（v1.2 拆分版）
- 文档状态: v1.2 拆分定稿（A1~A22 已定稿；含 D5 流式处理补充）
- 模块: `go-libreoffice-convert` —— SDK 公共 API / CLI / Worker Pool / 流式管道 / UNO Client / URP Protocol
- 需求基线: 《Go 版 LibreOffice 远程文档转换 SDK：技术方案 v1.0》（用户提供）+ 本轮 5 项澄清结论（D1~D5）
- 关联仓库: `/Users/chaunsin/code/go-libreoffice-convert`（尚无 `go.mod` 与任何 `.go` 源码；已有 README / LICENSE(Apache-2.0) / .gitignore，本 PRD 位于 `docs/prd/`）
- 文档定位: 以 **做什么（What）与验收口径** 为主，同时保留不可协商的技术约束与已确认的架构边界；URP 消息编码、UNO 类型系统等 **怎么做（How）** 由后续 SPEC 承接。本文不对未验证的接口、协议字段或版本兼容结论做断言。
- 评审记录: 2026-11-15 由产品 / 技术 / 一致性三个独立视角评审并修订，详见 [附录 E](prd-001-appendix.md#adr-e)

> **历史状态与范围更新（2026-12-12 及后续）**：本文保留为 2026-11-15 v1.2 的历史需求基线，不逐条改写原文。后续 D14/D16/D19/D20 及 2026-12-12 维护者决定（[决策记录 §6.30](../decisions-and-open-questions.md)）修订或扩展了 D2/D3、第三方依赖（`golang.org/x/crypto`）、FR-13 任务重试、公共错误码 22、能力周期刷新、流式/传输及若干实现缺口；当前首次发布验收以 [SPEC-006 §12](../spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12) 与 [SDK 开发指南](../sdk-guide.md)、[架构落地说明](../architecture.md)、[兼容性记录](../compatibility.md) 为准。

**文档族导航（PRD v1.2 拆分版）**

| 文件 | 承载内容 | 定位 |
| --- | --- | --- |
| 本文 `prd-001-go-libreoffice-uno-urp-converter.md` | 决策 D1~D5、硬约束 H1~H8、目标与用户故事、分层与概念、关键决策、非功能性需求、里程碑、决策记录 A1~A22、移交 SPEC 项 | 主文档：做什么 / 为什么 / 验收边界 |
| [`prd-001-fr-ac.md`](prd-001-fr-ac.md) | FR-01~FR-20 完整定义、失败闭环映射表、AC-001~AC-030 验收指标表、FR↔AC↔US↔里程碑追踪矩阵 | 子文档 A：具体功能与判定口径 |
| [`prd-001-appendix.md`](prd-001-appendix.md) | 痛点与方案对照、最高风险与 R1~R8、矛盾消解 CR-1~CR-10、三份评审档案、官方参考与源码研究顺序 | 附录（ADR）：为什么这么定 |
| [`prd-002-interaction-handler.md`](prd-002-interaction-handler.md) | M6 交互处理器需求：FR-21~FR-26、AC-031~AC-040、Q1~Q4 定稿与文档同步清单 | 后续里程碑 PRD：双向交互能力 |

> **引用约定**：本文出现的 `FR-xx` / `AC-xxx` 定义见子文档 A；`CR-x` / `R-x` / ADR 章节见附录；`D/H/A/US/M/G` 编号定义见本文。三份文件共同构成完整 PRD v1.2，拆分只改变组织方式，**未删减任何需求、验收项或决策记录**。

---

## 0. 本轮澄清结论与硬约束

### 0.1 已确认决策（用户拍板，PRD 据此定稿）

| # | 决策项 | 结论 | 对范围的影响 |
| --- | --- | --- | --- |
| D1 | v1.0 交付形态 | **Go Module 库 + `cmd/lo-convert` CLI + `ConvertBatch`** | `ConvertBatch` 纳入 v1.0 公共接口；需定义部分失败语义、结果顺序与并发度；CLI 需定义子命令 |
| D2 | Runtime 崩溃后的处理 | **崩溃后进行连接重连尝试，重连策略可配置；彻底不可用后返回可分类错误** | SDK **不启动** LibreOffice 进程，只做连接级重连；进程重建仍由部署系统负责；需定义策略参数、上限与耗尽后的错误。任务级重试 v1.0 不实现（FR-13 仅登记口径） |
| D3 | 文件可见性 | **Go 进程与 LO Runtime 同主机、共享文件系统** | `Source`/`Destination` 为本地文件路径；跨主机 URP 明确列为 v1.0 已知限制，不得作为卖点宣传 |
| D4 | 格式范围与 Filter 策略 | **与 LibreOffice 运行时能力对齐：LO 当前安装支持哪些转换，SDK 就支持哪些转换** | 禁止硬编码支持格式白名单；由运行时 `FilterFactory`（联合 `TypeDetection`）能力表驱动格式解析；SDK 需提供能力查询能力 |
| D5 | 流式处理（本轮补充） | **转换工具支持流式处理**：大量文件转换时优先走流式数据通道，避免全量驻留内存或堆积临时文档；**无法流式时才回退**到内存缓冲或临时文件保存；缓冲区大小、临时文件大小阈值等可配置 | 新增 FR-19 / FR-20（P0）、US-007、AC-027~AC-030；§1.4 原「字节流接口不做」撤销；LO 侧仍经同主机 `file://` URL（D3 不变），**流式不等于 LO 内部零落地** |

### 0.2 技术硬约束（用户指令 + 原方案 §17，不可协商）

| # | 约束 | 验证方式 |
| --- | --- | --- |
| H1 | **Go 1.26+**（`go.mod` 声明 `go 1.26`）；不得使用 `go 1.26` 尚不提供、需更高版本才有的语言/标准库特性 | CI 用 Go 1.26 与当前稳定版双版本构建（本机记录值 `go1.27.4 darwin/arm64`，以 CI 配置为准） |
| H2 | **`CGO_ENABLED=0` 编译通过**，产物为可静态编译的纯 Go 二进制 | CI 对 Linux/macOS/Windows 交叉编译并断言无 cgo 依赖；`go list -deps` 检查 |
| H3 | 转换调用必须走 **UNO/URP 远程调用**，不得使用 `exec.Command` 启动 LibreOffice，不得经 Python / pyuno / Java / Node.js 中转 | 代码审计 + 集成测试 |
| H4 | 不得用 TCP + 自定义 JSON 协议伪装 URP；实现须以官方 `binaryurp` / `bridges` 源码与 UNO IDL 为依据 | 协议测试向量 + 真实 LO 服务端交叉验证 |
| H5 | 标准库优先；UNO 的 `Any` / `Sequence` / `Struct` / `Interface` / `Exception` 语义不得简化省略 | 单元测试 + 代码审计 |
| H6 | SDK 公共 API 不暴露 UNO 原生对象引用，不依赖版本号做业务分支 | API 评审 |
| H7 | 分层：`converter`(API) / `pool`(调度) / `uno`(客户端) / `urp`(协议) 互不越界；URP 层不含转换业务逻辑 | 包依赖检查 |
| H8 | 能力表的数据来源必须是**运行时实测**的 UNO 属性；官方 IDL 未列出的属性不得写成确定字段 | M0 PoC 实测 + 官方 IDL 复核（见 FR-04） |

> H3 与 D2 的边界说明：**"SDK 不启动进程"指运行时转换链路与 SDK 生命周期内不调用 `exec.Command` 启动 `soffice`**。重连仅指对已配置 endpoint 重新建立 TCP/URP 会话；LO 进程的拉起、重启、Profile 分配由外部部署系统承担。若后续要引入 SDK 内置进程管理，必须作为独立提案重新评审，不得在实现中默许放宽。**切换到 LibreOfficeKit（LOK）路线等同于产品定位变更，同样须独立提案重新评审，不属于本 PRD 的备选实施方案。**
>
> 重连能力边界：**重连成功 ≠ Runtime 干净**。`context` 超时无法中断 LO 内部正在执行的转换，重连到未重启的同一实例时，残留任务可能仍在运行。因此重连后必须通过「可接受新加载」健康检查才可重新入池；无法确认干净的实例保持摘除，交由部署系统 kill-restart（见 FR-09）。
>
> **流式处理边界（D5）**：`XComponentLoader.loadComponentFromURL` 与 `XStorable.storeToURL` 均为 **URL 语义**，v1.0 的 LO 侧仍经同主机 `file://` 文件（D3 不变）。因此本 PRD 的「流式」指 **SDK 侧任务流与数据管道**（逐项/逐块、背压、可配置缓冲、超阈值 spill 到临时文件），**不等于 LibreOffice 内部零落地**。若未来要求 LO 直接消费 Go 侧字节流（UNO `XInputStream` / `XOutputStream`），需要 URP **反向回调**——Go 进程作为 UNO 服务对象被 LO 回调读取，协议与对象生命周期复杂度显著上升，须在里程碑 M0 之后独立评估并单独提案，**v1.0 不得宣称支持**（FR-18）。
>
> **数据通道优先级**：流式（默认）→ 内存缓冲（未超阈值且未启用流式时）→ 临时文件（超过 `SpillThreshold` 或显式回退）。三者阈值与上限均可配置（FR-20 / A18~A22），且必须遵守 §0.2 的同主机文件边界与 FR-12 的临时文件安全要求。

---

## 1. 背景与目标

> 现状与痛点、竞品路径对比（原 §1.1）已迁至 [附录 A.1](prd-001-appendix.md#adr-a)；本文从 §1.2 起保留目标用户、目标、非目标与产品特色。

### 1.2 目标用户与使用场景

| 角色 | 场景 | 核心诉求 |
| --- | --- | --- |
| 后端服务开发者 | 业务系统把用户上传的 Office 文档转成 PDF 预览/归档 | 简单 Go API、`context` 超时、错误可分类、不阻塞主服务 |
| 平台 / SRE | 部署并维护一组 LibreOffice Headless Runtime | 部署系统拉起 LO 后 SDK 自动重连、无需改业务代码；健康检查、Worker 隔离、日志可观测 |
| 工具链开发者 | 用 CLI 验证部署、批量补跑历史文件、排查 Filter 问题 | 无需写 Go 代码即可转换 / 列出当前 LO 能力 / 健康检查 |
| 批量 / 流式处理服务 | 一次处理成千上万个文件，内存与磁盘资源受限 | 流式逐项产出与背压、缓冲/spill 阈值可配、峰值内存与临时文件总量可控 |
| SDK 维护者 | 适配不同 LO 版本与安装配置 | 能力探测而非版本硬编码、兼容性矩阵可回归 |

**部署前提（由使用方保证）**：同主机上已运行一个或多个 `soffice --headless --accept=socket,...;urp;` 实例，每个实例独立 UserInstallation Profile 与端口，且 Go 进程与 LO 能访问同一文件系统路径。SDK **不负责安装、启动、重启 LO**。

### 1.3 目标

- G1: 提供纯 Go、`CGO_ENABLED=0`、零跨语言依赖的 UNO/URP 客户端，连接已运行的 LibreOffice 完成文档转换。
- G2: 对外 API 小而稳定（`Converter` 接口 + Options），隐藏 UNO 对象模型；支持单文件与批量转换。
- G3: **转换能力由运行时 LibreOffice 实际具备的 Filter 决定**，SDK 不维护格式白名单，做到「LO 能转什么，SDK 就能转什么」。
- G4: 提供可配置的连接重连与健康检查策略；失效 Worker 隔离、耗尽后返回可分类错误，不把不可用连接放回池。
- G5: 提供 CLI 用于验证、批量、能力查询与健康检查。
- G6: 建立分层测试与多版本兼容性基线，让协议实现可被独立验证，避免业务功能建立在未验证的协议假设上。
- G7: **支持流式处理**（D5）：大批量转换时以带背压的流式数据通道逐项/逐块处理，优先不落盘、不全量驻留内存；无法流式时才回退内存缓冲或临时文件，且缓冲区大小、spill 阈值与临时文件大小/总量可配置。

### 1.4 非目标（v1.0 明确不做）

- Writer / Calc / Impress 文档内容编辑、预览、渲染、内容抽取 API。
- UNO 完整 IDL 编译器 / 代码生成器 / 全量服务与接口。
- LibreOffice 安装管理器、进程管理器、进程拉起与重启（D2 已明确归部署系统）。
- 跨主机文件搬运、共享存储适配（D3 已明确同主机）。**注：`io.Reader`/`io.Writer` 字节流接口因 D5 已纳入 v1.0，不再是非目标**，但仅限 SDK 侧流式管道；LO 侧零落地流式仍不做。
- LibreOffice 侧直接消费 Go 字节流的 UNO `XInputStream`/`XOutputStream` 反向回调（须独立提案，见 §0.2 / FR-18）。
- 分布式任务调度、云端对象存储集成、HTTP 转换服务、鉴权与任务队列。
- UNO pipe/named-pipe 传输、TLS、UNO 端口认证增强。
- 性能指标的激进优化：v1.0 只建立基准与阶段耗时，不做协议级性能特化。
- 格式白名单、格式保真度承诺、跨版本 PDF 二进制一致性比较。

### 1.5 产品特色与差异化

1. **纯 Go 单二进制**：无 cgo、无 Python/Java、无本地 LO 动态库加载，交叉编译友好。
2. **远程常驻会话**：直连 URP，复用已运行的 LO 实例，规避反复启动进程的开销与超时不可中断问题。
3. **能力驱动**：不写死"支持哪些格式"，以运行时 Filter 能力表为准，天然适配不同 LO 版本、安装组件与自定义 Filter。
4. **故障可隔离**：任务超时/协议异常 → Worker 摘除且不放回池；连接断开/Runtime 崩溃 → 按配置重连、健康检查通过后才重新入池；耗尽后明确报错，不静默复用坏连接。
5. **流式优先、资源可控**（D5）：大批量转换默认走带背压的流式管道，缓冲与 spill 策略可配，避免「一次 N 个文件 = N 份内存驻留 + N 个临时文档」；回退路径与上限显式可观测。

---

## 2. 用户故事

### US-001: 后端开发者把上传的 Office 文档转成 PDF

**描述**: 业务服务接到上传文件后需要生成 PDF，希望几行 Go 代码完成，且能用 `context` 控制超时。
**验收标准**:
- [ ] `New(...)` + `Convert(ctx, Request{Source, Destination, Format})` 能产出有效 PDF
- [ ] DOCX / XLSX / PPTX 三类输入均成功，无需用户指定 `FilterName`
- [ ] 中文、空格、特殊字符路径可被正确处理
- [ ] `ctx` 超时返回可判断的超时错误，且不留下可复用的坏 Worker

### US-002: 平台运维在 LO 崩溃/重启后无需人工介入恢复

**描述**: Runtime 崩溃或连接断开后，部署系统在原 endpoint 重新拉起 LO，SDK 能按配置重连；彻底不可用时给出清晰错误。SDK 自身不启动任何 LO 进程。
**验收标准**:
- [ ] 连接断开触发健康检查与重连尝试，次数/间隔/退避可配置
- [ ] 重连成功后全量重建会话、刷新能力表，且「可接受新加载」健康检查通过才重新入池
- [ ] 重连耗尽后返回 `ErrWorkerUnavailable` 等价错误，Worker 被移出池且不继续接收任务
- [ ] 全过程 SDK 未启动任何 `soffice` 进程

### US-003: 开发者查询「当前这套 LO 到底能转什么」

**描述**: 不同版本/安装组件的 Filter 不同，开发者需要列出实际可用能力，而不是猜格式名。
**验收标准**:
- [ ] `Capabilities()` 返回产品版本、BuildID 与实际可用 Filter 列表（含导入/导出标记、文档服务、Type，以及从 `TypeDetection` 关联的扩展名线索；扩展名以运行时实测为准）
- [ ] CLI 提供等价的能力列表输出
- [ ] 不在能力表内的目标格式返回 `ErrUnsupportedFormat`，错误信息包含已知可用目标格式提示

### US-004: 工具链开发者用 CLI 验证部署与批量补跑

**描述**: 不写 Go 代码即可转换单文件/批量文件、查健康状态。
**验收标准**:
- [ ] CLI 支持单文件转换、批量转换、能力查询、健康检查、版本信息
- [ ] CLI 不启动 LO，仅作为 URP 客户端
- [ ] 批量任务中单个文件失败不影响其余文件，结果顺序与输入一致

### US-005: 业务开发者批量转换文件列表

**描述**: 一次提交多个转换请求，希望明确的部分失败语义。
**验收标准**:
- [ ] `ConvertBatch` 返回与输入等长、同序的结果集
- [ ] 单项失败以单项错误呈现，其余项继续执行
- [ ] 并发度不超过 `MaxWorkers`，同一 Worker 同一时刻只执行一个任务

### US-006: SDK 维护者验证协议与版本兼容性

**描述**: 协议层必须可独立验证，不能只靠自编码自解码的 round-trip。
**验收标准**:
- [ ] 存在固定测试向量 / 与官方实现交叉验证的协议测试
- [ ] 真实 LO 服务端完成握手 → 获取 ComponentContext → 创建 Desktop → 接口查询的集成测试
- [ ] 版本矩阵测试结果被记录，未验证版本不被宣称为兼容

### US-007: 批量处理服务在大量文件转换时保持资源可控（D5）

**描述**: 一次提交成千上万个文件，希望不把全部输入/输出读进内存，也不在磁盘上堆积大量临时文档；缓冲与临时文件阈值可按部署资源调整。
**验收标准**:
- [ ] 提供流式转换接口，逐项/逐块产出结果，具备**背压**（生产速度受消费能力与 `MaxWorkers` 约束）
- [ ] 默认走流式通道；**仅在无法流式或超过 spill 阈值时**回退内存缓冲 / 临时文件，临时文件任务结束即清理且总量受配额限制
- [ ] 缓冲区大小、spill 阈值、单个临时文件大小上限、临时文件总量配额、预取数可配置，非法值在 `New()` 阶段报错
- [ ] 连续大批量转换时峰值内存与临时文件总量有可测上界，并写入基准报告
- [ ] 文件路径输入（D3 主路径）与字节流输入走同一套生命周期、校验与错误处理，不因流式而简化

---

## 3. 功能需求

### 3.0 功能全景与分层

```mermaid
flowchart TD
    APP[业务应用 / CLI] --> API[converter: SDK 公共 API + ConvertBatch]
    API --> POOL[pool: Worker 池 / 健康 / 重连]
    POOL --> UNO[uno: 最小 UNO 客户端 / 类型系统]
    UNO --> URP[urp: TCP / 会话 / 消息编解码]
    URP -->|UNO/URP over TCP| LO[LibreOffice Headless Runtime 外部部署]
    LO --> FF[FilterFactory + TypeDetection 能力表]
    FF -.能力探测.-> API
```

| 层 | 包 | 职责 | 边界 |
| --- | --- | --- | --- |
| SDK API | `converter` | 对外接口、配置、请求/结果、错误、能力、流式入口 | 不暴露 UNO 引用 |
| 调度层 | `pool` | Worker 池、并发上限、超时、健康检查、重连、摘除、**流式背压与预取** | 不实现协议编解码 |
| 数据通道 | `stream`（FR-20） | 缓冲、spill 阈值、临时文件配额与清理 | 不改变转换生命周期与错误语义 |
| UNO 客户端 | `uno` | 远程对象调用、接口查询、类型与异常 | 不依赖 pool |
| URP 协议 | `urp` | TCP、握手、消息、引用生命周期、请求响应关联 | 不含转换业务逻辑 |
| Runtime | 外部 | LO 进程、Profile、文档加载与导出 | 由部署系统负责 |

### 3.1 概念统一（全文用词）

| 统一用词 | 含义 | 不再使用的表述 |
| --- | --- | --- |
| Runtime | 已运行的 LibreOffice Headless 实例（含其 UNO 服务），**进程** | "Worker 进程"（Worker 不是进程） |
| Worker | SDK 内与**一个 endpoint / 一个 Runtime** 绑定的有状态连接单元 | — |
| Endpoint | `host:port` 的 URP 监听地址 | — |
| 能力探测 (Capability Discovery) | 连接后枚举 Filter 与类型配置、构建能力表的过程 | "版本判断" |
| 能力表 (Capability Table) | 运行时从 `FilterFactory` 并关联 `TypeDetection` 构建的可用 Filter 集合（不可变快照） | "格式白名单"、"版本分支" |
| Filter 解析 | 由 `Request` + 能力表 + 已加载文档服务推导 `FilterName` 的过程 | "格式映射硬编码" |
| 健康检查 (Health Check) | 判定 Worker 连接可用性及「可接受新加载」的探针 | — |
| 摘除 (Drain) | 把 Worker 移出可用池、不再派发新任务 | "重启"、"重建" |
| Runtime 干净 | 已确认无残留转换任务、可接受新文档加载的状态 | 与「连接已建立」混用 |
| 重连 (Reconnect) | 对既有 endpoint 重新建立 TCP/URP 会话并全量重建对象链 | "重启"、"重建 Worker 进程" |
| 任务重试 (Task Retry) | 失败任务换到健康 Worker 上重新执行（**v1.0 不实现**） | 与重连混用 |

---

### 3.2 功能需求索引（FR-01~FR-20）

> 完整定义（前置条件 / 业务流程 / 规则边界 / 验收关联）见 [子文档 A](prd-001-fr-ac.md)。优先级以标签为准，与编号顺序无关。

| 编号 | 优先级 | 名称 | 验收关联 | 详情 |
| --- | --- | --- | --- | --- |
| FR-01 | P0 | URP 可行性门槛与最小协议客户端 | AC-001 (里程碑 M0)。全仓库 `CGO_ENABLED=0` 构建约束见 AC-012 (里程碑 M5)，与本门槛无阶段绑定。 | [详情](prd-001-fr-ac.md#fr-01) |
| FR-02 | P0 | 配置与 `New()` 阶段校验 | AC-013。 | [详情](prd-001-fr-ac.md#fr-02) |
| FR-03 | P0 | 单文件转换 `Convert` | AC-002、AC-003、AC-004、AC-021。 | [详情](prd-001-fr-ac.md#fr-03) |
| FR-04 | P0 | 运行时能力探测与 Filter 解析（D4 落地，核心需求） | AC-005、AC-006、AC-007、AC-011、AC-022、AC-023。 | [详情](prd-001-fr-ac.md#fr-04) |
| FR-05 | P0 | 文档加载、导出与生命周期 | AC-004、AC-009、AC-024。 | [详情](prd-001-fr-ac.md#fr-05) |
| FR-06 | P0 | 输出有效性验证与落盘 | AC-008、AC-010。 | [详情](prd-001-fr-ac.md#fr-06) |
| FR-07 | P0 | 错误分类与错误链 | AC-007、AC-009、AC-010、AC-024。 | [详情](prd-001-fr-ac.md#fr-07) |
| FR-08 | P0 | Worker 池、健康检查与失效隔离 | AC-009、AC-014、AC-015、AC-024。 | [详情](prd-001-fr-ac.md#fr-08) |
| FR-09 | P0 | 连接重连与可配置重连策略（D2 落地） | AC-014、AC-015、AC-026。 | [详情](prd-001-fr-ac.md#fr-09) |
| FR-10 | P0 | 批量转换 `ConvertBatch`（D1） | AC-016、AC-025。 | [详情](prd-001-fr-ac.md#fr-10) |
| FR-11 | P0 | CLI `cmd/lo-convert`（D1） | AC-011、AC-017。 | [详情](prd-001-fr-ac.md#fr-11) |
| FR-12 | P0 | 安全基线 | AC-018、AC-021。 | [详情](prd-001-fr-ac.md#fr-12) |
| FR-13 | P1 | 任务级有限重试（**v1.0 不实现，仅登记口径**） | AC-026 (v1.0 仅验证「未启用任务重试」这一行为，不验证重试本身)。 | [详情](prd-001-fr-ac.md#fr-13) |
| FR-14 | P1 | `Runtime()` 与 `Capabilities()` 对外 | AC-005、AC-023。 | [详情](prd-001-fr-ac.md#fr-14) |
| FR-15 | P1 | 可观测性 | AC-026。 | [详情](prd-001-fr-ac.md#fr-15) |
| FR-16 | P1 | 多版本兼容与能力回归 | AC-019。 | [详情](prd-001-fr-ac.md#fr-16) |
| FR-17 | P1 | 压力与故障测试套件 | AC-020。 | [详情](prd-001-fr-ac.md#fr-17) |
| FR-18 | P2 | 后续候选（v1.0 不做，仅登记） | — | [详情](prd-001-fr-ac.md#fr-18) |
| FR-19 | P0 | 流式转换管道（D5 落地） | AC-027、AC-028、AC-030。 | [详情](prd-001-fr-ac.md#fr-19) |
| FR-20 | P0 | 数据通道策略、缓冲与临时文件配置（D5 落地） | AC-028、AC-029、AC-030。 | [详情](prd-001-fr-ac.md#fr-20) |

---

## 4. 产品方案与关键决策

> 方案对照表与备选路径取舍（原 §4.1）已迁至 [附录 A.2](prd-001-appendix.md#adr-a)；本文 §4.2 保留 10 条定稿结论，§4.3 为主调用链。

### 4.2 关键决策

1. **协议优先，业务后置**：里程碑 M0 的统一门槛（FR-01）未通过即停止 URP 路线后续开发并触发方案复评，不得实现转换 API。这是全项目最高风险，避免上层建立在未验证的协议假设上。
2. **能力驱动而非白名单**（D4）：格式支持范围由运行时 `FilterFactory` **联合 `TypeDetection`** 能力表决定；`Format` 只是规范化后的用户友好目标标识；`Format → FilterName` 走运行时反查，歧义时报错而非静默选择；能力表数据来源以 M0 实测为准（H8）。
3. **重连与进程管理分离**（D2）：SDK 只重连既有 endpoint 并全量重建对象链，进程生命周期归部署系统；**重连成功 ≠ Runtime 干净**，须通过「可接受新加载」探针；重连耗尽明确报错。
4. **同主机共享文件系统**（D3）：消除「远端 LO 读不到 Go 侧本地文件」的逻辑漏洞；跨主机列为已知限制，**不得作为 v1.0 卖点**。
5. **分层与稳定 API**：`converter` / `pool`（含流式管道）/ `uno` / `urp` 边界固定；公共 API 不暴露 UNO 对象；`ConvertBatch` 与流式接口纳入 v1.0（D1 / D5），但都保持与单文件同一生命周期。
6. **超时不复用**：`context` 超时不能中断 LO 内部转换，超时后 Worker **一律摘除、标记不可复用**；仅连接断开 / Runtime 崩溃才进入 FR-09 重连流程；不得只返回 `DeadlineExceeded` 后继续复用。
7. **标准库优先、零第三方运行时依赖**：不引入功能不明的 UNO 库；若未来引入需审计 cgo / Python / Java / 本地 SDK 动态库 / CLI 启动等项（A5）。
8. **能力表可验证**：官方 IDL 未列出的属性（如 `Extensions`）不得写成确定字段；`Flags` 位值、`Type` 内部名、`Format` 匹配算法均须 M0/M2 实测确认，未确认即记为已知限制（H8 / FR-04）。
9. **失败闭环**：所有失败路径统一由 FR-08 失败闭环映射表给出「错误 → Worker 复用 → 是否重连 → 输出清理」，清理失败不得静默返回成功。
10. **流式优先、资源可控**（D5）：大批量转换默认走带背压的流式管道；仅在无法流式或超过 `SpillThreshold` 时回退内存缓冲 / 临时文件；缓冲大小、spill 阈值、单文件大小上限与总量配额可配置且受观测。LO 侧仍经 `file://` URL，零落地流式另案评估（FR-19 / FR-20 / §0.2）。

### 4.3 主调用链

```
Application / CLI
  → converter.Convert / ConvertBatch / 流式接口
  → 流式管道(背压 + 预取 + 数据通道策略 FR-20)
  → pool.Acquire (健康 Worker)
  → 读取缓存能力表 → Filter 解析(FR-04)
  → uno.Client (loadComponentFromURL / storeToURL / close)
  → urp.Connection (TCP 会话)
  → LibreOffice Runtime (外部部署, 独立 Profile, 同主机文件)
  → 输出校验 + 原子落盘 + 临时文件清理 → Release Worker
```

---

## 5. 非功能性需求

### 5.1 性能

- v1.0 **先建立基准，不设激进优化目标**。必须可分别测量：进程/连接建立、URP 握手、文档加载、导出、关闭、端到端耗时，以及单 Worker 内存增长。
- 必须提供 Benchmark 与阶段性耗时记录；只测总耗时的基准不算达标。
- **流式资源指标（D5）**：大批量场景必须可测「峰值内存、在册临时文件数与总字节、spill 次数、缓冲用量、背压等待时长」，并给出「流式 vs 全量内存 vs 全量临时文件」的对照数据，证明流式路径的资源上界（FR-20 / AC-030）。
- 稳定性门槛归**里程碑 M4**（原稿误写 M2，已修正）：单 Worker 连续 1000 次转换，**SDK 侧无失败**（无 Worker/连接泄漏、无 panic、无协议错误、无临时文件残留）；LO 侧偶发失败单独归类记录；内存增长在报告中给出曲线与阈值结论，阈值于 M4 实测后写入兼容性记录（A17）。
- 吞吐随 Worker 数量变化的报告需交付，但不得以「最大并发」为 v1.0 卖点。

### 5.2 安全

见 FR-12。补充：LibreOffice 是复杂解析引擎，处理外部上传文档时应配合容器/OS 级内存与网络限制；SDK 文档需明确「SDK 提供限制开关，部署侧负责资源隔离」的责任划分。流式与 spill 路径同样受目录白名单、`0700` 临时目录、文件大小上限与总量配额约束，不得成为绕过限制的旁路。

### 5.3 兼容性

| 维度 | v1.0 要求 |
| --- | --- |
| Go | **1.26+**；CI 至少覆盖 1.26 与当前稳定版；`CGO_ENABLED=0` 全平台交叉编译通过 |
| 平台 | Linux amd64 / arm64、macOS arm64 / amd64 为主测；Windows 的原始 A4 基线为 `CGO_ENABLED=0` 编译校验。v1.0 发布就绪阶段另有阻断式 `windows-smoke` 真机冒烟，原子替换降级见 FR-06 |
| LibreOffice | 以**运行时能力探测**为主；稳定 UNO 接口为准；不做版本号业务分支 |
| LO 版本矩阵 | 据 [官网 Release Notes](https://www.libreoffice.org/release-notes/) 于 **2026-11-14 检索**：当前主线 **26.8.x**（26.8.3，2026-11-12）、企业稳定分支 **26.2.x**（26.2.7，2026-11-03；26.2 分支 2026-11-30 EOL）。原方案 24.2/24.8/25.2/25.8 已停止维护，**不纳入 v1.0 CI 矩阵**（A3）。上述数字须在 CI 可用官方发行包上复核；26.2 分支 EOL 后改以 26.8.x 单线为主或换下一稳定分支，替换策略写入兼容性记录；存量旧部署另立 issue，不阻塞 v1.0 |
| 未验证版本 | 文档必须标注「未验证」，不得宣称兼容；实际矩阵以 CI 可获得的官方发行包为准 |

### 5.4 可用性与降级

- 无可用 Worker 时快速失败并返回 `ErrWorkerUnavailable`，不无限排队。
- 重连耗尽后明确报错，等待外部编排恢复 Runtime（D2）。
- **能力探测失败 / 能力表为空 → 一律明确报错**，不进入「看似可用但能力不明」的降级态、不静默按空能力表继续转换（与 FR-04 / FR-14 / A14 统一）。
- 流式配额耗尽或缓冲超限时通过**背压等待**而非失败堆积，且可被 `ctx` 取消；不得 OOM 或无限堆积临时文档（FR-20）。
- `Close()` 幂等；关闭期间不再接收新任务；进行中任务按 `ctx` 收敛，所有临时文件在关闭路径上清理。

### 5.5 工程与质量

- 遵循 Effective Go / Go Code Review Comments；`errors.Is`/`errors.As`/`%w`；`log/slog`；小接口；避免无意义泛型与反射；并发竞态安全（`go test -race`）。
- 流式管道需额外验证：背压不死锁、取消可终止生产与消费、临时文件在所有失败路径上清理、配额并发安全（FR-19 / FR-20）。
- 测试分层：单元测试（不需要 LO，含固定协议测试向量）、协议集成测试（真实 LO 会话）、转换集成测试、压力与故障测试（含大批量流式）、兼容性测试、Benchmark。
- 每个功能交付：实现代码、单元测试、必要集成测试、API 文档、设计说明、已知限制。
- 文档至少含：架构、URP 协议实现记录、UNO 类型系统、兼容性记录、开发指南、流式处理与缓冲策略说明、部署契约（Runtime 启动参数、独立 Profile、端口与安全、临时目录与配额）。
- 许可证沿用仓库既有 **Apache-2.0**；发布为 Go Module，遵循语义化版本；CLI 随 SDK 同仓库同 tag 发布（A15）。

---

## 6. 里程碑与验收门槛

| 阶段 | 交付内容 | 验收门槛（硬） |
| --- | --- | --- |
| M0 可行性验证（**准入门槛**） | 搭建 Headless Runtime、研究 URP 握手、Go TCP 连接、**实测 Filter 属性集与能力表拼装路径** | 通过 FR-01 定义的**统一 M0 标准**（完整会话初始化 + 一次无参 UNO 调用，返回值与官方 SDK 客户端一致，AC-001）；M0 报告须记录能力表数据来源实测结论与固定测试向量来源 |
| M1 最小 UNO/URP 客户端 | 类型系统、远程引用、`Any`/`Sequence`/`PropertyValue`、异常、接口查询、生命周期 | 能调用 `XComponentLoader`；协议测试含固定向量 |
| M2 最小转换链路 | 加载 DOCX、导出 PDF、关闭文档；中文路径；能力表与 Filter 解析 | DOCX/XLSX/PPTX 三类文档均能按能力表推导 Filter 并成功转 PDF；AC-002～AC-007、AC-021～AC-023 |
| M3 SDK / Pool / CLI / Batch / 流式 | 公共 API、Worker 池、超时、重连策略、错误分类、`ConvertBatch`、**流式管道与缓冲配置（FR-19/FR-20）**、CLI、Runtime 信息 | 业务程序与 CLI 可稳定使用；AC-002～AC-011、AC-013～AC-018、AC-021～AC-029 通过 |
| M4 兼容性与稳定性 | 版本矩阵、压力/故障测试（含大批量流式）、Worker 摘除与重连、异常文档 | 矩阵与故障测试通过并记录；1000 次连续转换 **SDK 侧无失败**、无 Worker / 临时文件泄漏；AC-019、AC-020、AC-030 |
| M5 发布 | README、SDK/协议/兼容文档、流式与缓冲说明、CI、Go Module + CLI 发布 | 外部 Go 项目可 `import` 集成；`CGO_ENABLED=0` 与 Go 1.26 双版本 CI 通过；AC-012 |
| M6 交互处理器（子阶段 M6a/M6b/M6c） | M6a URP 双向基础设施（导出对象 / Method 表 / 入站队列）；M6b `internal/interaction` + SDK 策略注入 + CLI；M6c 密码误判修复与分类优先级 | W0 协议数值与 W8 CFB 兜底数据须实测回填（已回填，见 `docs/reports/m6-interaction-report.md`）；AC-031~AC-040；零策略注入行为与 v1.0 一致 |

> **M6 子阶段命名规则**：以「里程碑 + 小写字母」表示同一里程碑内的顺序子阶段（M6a → M6b → M6c），不另立里程碑编号。
>
> 里程碑门槛中的 AC 编号见 [子文档 A](prd-001-fr-ac.md#ac-table)。每阶段完成后更新开发文档与兼容性记录。**里程碑 M0 是全项目一票否决门槛**：未通过即停止 URP 路线后续开发并触发方案复评，不得用不完整协议实现勉强推进。任何替代路线（含 LibreOfficeKit、LO 侧零落地流式）均须独立提案重新评审（§0.2 / 子文档 A FR-18）。M0/M4 等里程碑编号与 附录 D 的矛盾记录编号（CR-1~CR-10）分属不同命名空间，引用时须带「里程碑」或「CR」限定。

---

## 7. 验收指标（AC-001~AC-030）

> 完整 Given/When/Then 表见 [子文档 A · §B](prd-001-fr-ac.md#ac-table)。本文 §6 里程碑门槛引用的 AC 编号，一律以子文档 A 的定义为准。

| 分组 | AC 范围 | 覆盖主题 |
| --- | --- | --- |
| 基础与主链路 | AC-001~AC-012 | M0 协议门槛、三类文档转 PDF、路径/能力/Filter/输出校验、超时、CLI、纯 Go 约束 |
| 故障与非功能 | AC-013~AC-020 | 配置校验、重连成功/耗尽、批量部分失败、安全限制、版本矩阵、稳定性 |
| 评审补充 | AC-021~AC-026 | Format 词法与密码文档、能力表数据来源与并发、探测失败、清理失败与 veto、批量取消、不干净 Runtime 与可观测性 |
| D5 流式 | AC-027~AC-030 | 流式背压、三级数据通道与配置、临时文件生命周期与配额、大批量资源上界基准 |

---

## 8. 风险与待决事项

> 最高风险与 M0 必验技术风险（R1~R8）见 [附录 C](prd-001-appendix.md#adr-c)；原方案矛盾消解记录（CR-1~CR-10）见 [附录 D](prd-001-appendix.md#adr-d)；三份独立评审档案见 [附录 E](prd-001-appendix.md#adr-e)。本文保留决策记录与移交 SPEC 清单。

### 8.3 决策记录（A1~A22 已定稿）

评审结论：**A1~A22 均可依据仓库事实、硬约束 H1~H8、D1~D5、FR 正文与 Go 最佳实践直接定稿，无需再次收集设计决策**。下表中的值即为 v1.0 定稿值；如用户后续修改，须同步更新正文与 AC。

| # | 决策项 | 定稿值 |
| --- | --- | --- |
| A1 | Go Module 路径 | `github.com/chaunsin/go-libreoffice-convert`（与仓库名一致）；原方案示例 `github.com/chaunsin/lo-convert` 标记为**已废弃示例**，统一所有 import |
| A2 | Endpoint / Worker 映射 | `WithEndpoints([]string)` 每 endpoint 一个 Worker；`WithEndpoint` 为单端点快捷方式；**两者互斥**；`MaxWorkers` 默认取 endpoint 数、允许更小、超出在 `New()` 报错 |
| A3 | LO 版本矩阵 | v1.0 CI = **26.8.x（主）+ 26.2.x（兼容下限）**；已停止维护的 24.x/25.x 不纳入、不宣称兼容；26.2 分支 EOL 后改 26.8.x 单线或换下一稳定分支；存量旧部署另立 issue；具体数字以 CI 可获得的官方发行包复核为准 |
| A4 | 平台矩阵 | Linux amd64/arm64、macOS arm64/amd64 主测；Windows 原始约束为 `CGO_ENABLED=0` 交叉编译校验。v1.0 发布就绪阶段另有阻断式 `windows-smoke` 真机冒烟，原子替换降级见 FR-06 |
| A5 | 依赖策略 | v1.0 允许纯 Go 的 `golang.org/x/crypto`（SSH transport）及其间接 `golang.org/x/sys`，禁止 cgo / Python / Java / 本地 SDK 动态库 / `soffice --convert-to`；纯 Go 约束以 `CGO_ENABLED=0` 构建通过为准 |
| A6 | `ConvertBatch` 返回形态 | `ConvertBatch(ctx, []Request) ([]Result, error)` + `Result.Err`（`nil` 成功），等长同序；整体 `error` 仅表达「整体不可用」；**不引入 `[]BatchResult` 第二套类型** |
| A7 | 重连策略默认值 | 3 次重试（**不含首次连接**）；初始 200ms、退避 2x、间隔上限 5s、总窗口 ≤ 30s；**次数与窗口任一先到即判耗尽**；返回 `ErrWorkerUnavailable` |
| A8 | 任务重试 | **v1.0 不实现**，`WithRetryPolicy` 仅预留配置位；v1.1 口径：默认关闭、仅连接类错误、最多 1 次、总尝试上限 = 重连次数 + 任务重试次数 |
| A9 | 超时与健康检查 | 三层 **L1 `ctx` / L2 `Options.Timeout` / L3 `WithWorkerTimeout`（默认 90s）**，有效超时取**最严格者**；健康检查周期 10s、单次超时 5s、连续失败 3 次判不健康；**超时一律摘除，不直接触发重连** |
| A10 | 输出有效性标准 | 存在 + 非空 + PDF `%PDF-`（可选 `%%EOF`）+ 按 `Format`/`Filter` 注册的可扩展校验器或内置签名表；**签名数据不来自能力表**；未注册格式降级为「存在 + 非空」并标注；不解析文档内容 |
| A11 | 安全默认值 | 目录白名单与大小上限**默认关闭**（保 `New()` 零值可用）；文档强制提示「面向不可信上传必须显式开启」；宏/外部资源策略由加载属性**显式设置**，可由 `Options` 覆盖 |
| A12 | 日志注入 | `WithLogger(*slog.Logger)`，默认 `slog.Default()`；底层 `urp` 包不打印日志 |
| A13 | 错误码枚举 | 与 13 个哨兵 **1:1**：`CLOSED` / `WORKER_UNAVAILABLE` / `UNSUPPORTED_FORMAT` / `FILTER_NOT_FOUND` / `INVALID_REQUEST` / `AMBIGUOUS_FILTER` / `TIMEOUT` / `PROTOCOL` / `CONNECTION` / `OUTPUT_INVALID` / `IO` / `ENCRYPTED_DOCUMENT` / `CLEANUP_FAILED`；`INTERNAL` 仅兜底码 / 日志用 |

> **实现状态补记（2027-01-01，A7）**：A7 原文「3 次重试（不含首次连接）」与当前实现口径不同——`ReconnectPolicy.MaxAttempts`（默认 3）是**单次重连的总 dial 次数（含首次立即拨号）**，默认参数下三次拨号时点约为 0/200/600ms（两次退避间隔依次为 200ms、400ms）。Standalone 的非 RSS 重连在进入拨号循环前先等托管进程就绪（首次进程就绪等待与 `MaxAttempts`/`TotalWindow` 分开计时），进入循环后每次后续拨号前还会复查一次进程就绪且不延长 `TotalWindow` 截止时间（复查本身不被窗口打断，窗口过期后不再拨号并按耗尽置 `removed`；监督永久停止则立即置 `removed`）；Remote 不注入进程就绪等待，仍立即计时。详见 `docs/decisions-and-open-questions.md` §6.38。
| A14 | 能力表刷新 | v1.0 仅「连接/重连成功后」+ 显式 `RefreshCapabilities()` 两个触发点，**不做周期性自动刷新**；空表/探测失败**明确报错**；不可变快照、原子替换、singleflight |
| A15 | CLI 子命令与发布 | `convert` / `batch` / `filters`（别名 `capabilities`）/ `health` / `version`；**随 SDK 同仓库同 tag 发布**，CI 产出多平台 `CGO_ENABLED=0` 二进制 |
| A16 | 多 Filter 命中 | 同一文档服务内依次按 `Flags` 含 DEFAULT 位、`TypeDetection.Preferred`、`Flags` 含 PREFERED 位消歧（仅非空且严格缩小时采用，2026-12-29 D23 修订）；仍多命中（如 `html`/`xml` 多方言）返回 `ErrAmbiguousFilter`，要求显式 `FilterName`，不硬编码静态 Filter 映射表 |
| A17 | 稳定性量化阈值 | 连续 1000 次、**SDK 侧无失败**、无 Worker / 临时文件泄漏；内存增长阈值在**里程碑 M4** 实测后写入兼容性记录，PRD 不预先虚构数字 |
| A18 | 流式接口形态（D5） | v1.0 提供**基于 channel 的流式接口**（请求通道 → 结果通道，逐项产出、背压、`ctx` 可取消）；保留 `Convert` / `ConvertBatch`；`iter.Seq2` 等形态由 SPEC 决定是否追加 |
| A19 | 缓冲区默认值（D5） | `StreamBufferSize` 默认 **64 KiB**、`MaxBufferSize` 默认 **8 MiB**（防误配 OOM）、`StreamPrefetch` 默认 `min(MaxWorkers, 2)`；均可配置，M2 基准后校准 |
| A20 | Spill 与临时文件默认值（D5） | `SpillThreshold` 默认 **8 MiB**、`MaxTempFileSize` 默认 **256 MiB**、`TempFileQuota` 默认 **1 GiB**；均可配置，超配额走背压等待而非失败堆积 |
| A21 | 临时目录与清理（D5） | 默认系统临时目录下 `0700` 子目录；临时输出与目标同目录同 FS + 随机后缀；生命周期绑定单任务，成功/失败/取消/超时**全路径清理**；配额并发安全 |
| A22 | 流式边界（D5） | **SDK 侧流式 + LO 侧同主机 `file://` URL**；「LO 内部零落地」不属于 v1.0，须在里程碑 M0 之后独立评估并单独提案（FR-18 / §0.2） |

### 8.4 移交 SPEC 定稿项与事实确认

**仍需用户确认的 2 项事实（非设计决策，不阻塞开发启动）**：
1. A1 的 owner 命名空间确为 `chaunsin`（影响发布路径与 import 示例）。
2. 是否存在**必须兼容的存量旧 LibreOffice 部署**（如 25.8）；若有，须增加 CI 版本与兼容性记录，仍以能力探测为准（A3）。

**明确不再作为开放问题**（评审指出与原 A 项重复，已在上表定稿）：CLI 是否随 SDK 发布（A15 已定「是」）、能力表是否周期性刷新（A14 已定「不做」）、批量返回形态（A6 已定）、目录白名单默认值（A11 已定「默认关闭 + 文档强制提示」）。

**移交 SPEC 定稿的实现细节**（PRD 不定义 How）：URP 消息编码与会话状态机、UNO 类型注册表、`close` veto 有限重试次数与 `dispose` 判定常量、`Flags` 位值常量、`Format` 匹配算法、流式接口具体签名与背压实现、签名校验器接口、`WithLimits` 具体字段、CLI flag 命名、错误码字符串常量值、能力表快照的并发原语选型。

## 9. 参考

> 官方参考文档、链接与源码研究顺序见 [附录 F](prd-001-appendix.md#adr-f)。本文保留术语与定义。

### 9.1 术语与定义

| 名词 | 说明 |
| --- | --- |
| UNO | Universal Network Objects，LibreOffice 组件对象模型 |
| URP | UNO Remote Protocol，连接不同 UNO 环境的二进制远程对象协议 |
| binaryurp / bridges | LibreOffice 官方源码中 URP 消息处理与远程对象桥接模块 |
| Filter | LibreOffice 中描述导入/导出格式能力的配置项，如 `writer_pdf_Export` |
| FilterFactory | `com.sun.star.document.FilterFactory`，实现 `XNameAccess`，`getByName` 返回 `sequence<PropertyValue>`；官方属性表**不含** `Extensions` |
| TypeDetection | `com.sun.star.document.TypeDetection`，提供类型条目与扩展名线索，与 FilterFactory 联合构建能力表 |
| 能力表 | 运行时从 FilterFactory 并关联 TypeDetection 构建的可用 Filter 集合（不可变快照） |
| `PropertyValue` | UNO 中传递加载/导出选项的结构，常以 `sequence<PropertyValue>` 传入 |
| `XComponentLoader` | 通用文档加载接口 `loadComponentFromURL`（**URL 语义**） |
| `XStorable` | 文档导出接口 `storeToURL`（**URL 语义**） |
| `XCloseable` / `XComponent` | 文档关闭与资源释放接口；`close(false)` 可能抛 `CloseVetoException`，`dispose()` 仅所有者可调用 |
| 流式处理 (Streaming) | SDK 侧任务流与数据管道：逐项/逐块、带背压、不全量驻留内存（**不等于 LO 内部零落地**） |
| 背压 (Backpressure) | 生产速度受消费能力与 `MaxWorkers` 约束的机制，防止内存/临时文件无限增长 |
| Spill | 数据量超过阈值时由内存缓冲转存临时文件的回退动作 |
| 缓冲 / 配额 | `StreamBufferSize`、`SpillThreshold`、`MaxTempFileSize`、`TempFileQuota` 等可配置资源上限（A19~A21） |
| 反向回调 | LO 侧调用 Go 侧 UNO 服务对象（如 `XInputStream`）的能力；v1.0 不支持，须独立提案 |
| Runtime / Worker / Endpoint / 健康检查 / 摘除 / Runtime 干净 | 见 §3.1 概念统一 |
| 决策记录 A1~A22 | §8.3 中已定稿的默认值与边界，不再是待确认假设 |

