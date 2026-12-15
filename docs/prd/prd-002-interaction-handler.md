# PRD-002 · UNO 交互处理器（InteractionHandler）能力

- 所属主文档: [`prd-001-go-libreoffice-uno-urp-converter.md`](prd-001-go-libreoffice-uno-urp-converter.md)
- 版本: v1.0（新建独立 PRD，编号续接 PRD-001）
- 最后更新: 2026-12-11
- 承载: FR-21~FR-26 功能需求、AC-031~AC-040 验收指标、三阶段交付顺序
- 编号约定: FR-01~FR-20 / AC-001~AC-030 / US-001~007 / D1~D5 / H1~H8 / A1~A22 / 里程碑 M0~M5 定义见 PRD-001；本 PRD 自 FR-21、AC-031、US-008、M6 起续接，不复用既有编号
- 状态: M6 已交付；26.8.x 与 26.2.7.2 均已完成支持矩阵和交互能力验证，发布就绪证据见 `docs/compatibility.md`
- 关联: [设计说明](../decisions-and-open-questions.md) §6.10（加密支持调研与偏差登记）、[SDK 指南](../sdk-guide.md) §5/§9（错误码与已知限制）；文档同步清单见 §7.1

---

## 1. 背景与目标

### 1.1 背景

PRD-001 v1.0 交付后，遗留一条已知限制：**legacy `.doc` 加载失败可能被容器嗅探误判为"加密"**（`internal/engine/sniff.go`）。根因是加密文档与损坏文档在 headless 且无 `InteractionHandler` 时都表现为 `loadComponentFromURL` 返回空引用，SDK 只能用"文件前 8 字节是否为 OLE2 复合文件签名"来猜测，而所有 legacy `.doc/.xls/.ppt` 都是 OLE2 容器，因此误判不可避免。

源码对照中，unoconv 和 unoserver 将密码作为加载属性传给 LibreOffice，空文档结果走各自的通用加载错误。JODConverter 在 `loadComponentFromURL` 的属性中注入 `XInteractionHandler`，并使用回调记录区分密码请求与一般加载失败。该回调机制是 §4.1 方案 C 的选型依据。源码版本、各项目行为与选型理由见 [M6 跨项目调研](../reports/m6-interaction-research.md)。

立项时 `internal/urp` 只支持由客户端发起业务调用。M6 先补齐客户端导出 UNO 对象与服务端回调，再将 `InteractionHandler` 接入转换链路。实测见 [M6 交付报告](../reports/m6-interaction-report.md)。

### 1.2 为什么现在做

1. **CLI 命令行诉求**：现有 CLI 的 `--password` 是静态单密码透传；批量场景 `--passwords` / `--password-file` 也无法区分"密码错误"与"文件损坏"。命令行用户需要一个能明确告知失败原因的机制，以及可编程的交互策略（自动拒绝、观察记录等）。
2. **为将来扩展打基础**：密码只是 InteractionHandler 的第一个使用者。按用户决策，本轮**先建成可扩展的通用能力模块**，而非为消除一个错误码写一次性补丁——即使这意味着短期产出效率低于直接改嗅探。
3. **依赖顺序**：能力模块（阶段一、二）必须先落地，密码误判修复（阶段三）作为第一个使用者接入，避免"先修 bug 后再重构"造成返工。

### 1.3 目标

- G1：URP 层具备**双向交互能力**——客户端可导出 UNO 服务对象，LibreOffice 可反向调用其方法并收到回复。
- G2：交付一个**独立、可扩展、符合架构分层**的交互处理器模块（`interaction`），承载请求语义翻译、策略抽象、生命周期与并发隔离，SDK 与 CLI 均可使用。"可扩展"的可验证含义见 AC-039：新增一种交互请求类型只需在类型清单增补描述，不改动 `urp` 解码逻辑（受连接建立前注册的既有约束，见 FR-22）。
- G3：SDK 暴露**可编程交互策略**（自定义回调实现），CLI 提供**交互策略参数**，用户能自主决定**首期覆盖范围内**（FR-22 最小集）每种交互请求的应答方式；范围外类型按未处理降级。
- G4：在 G1~G3 之上，消除"legacy `.doc` 误判为加密"，并修复已发现的 `codeOf` 错误分类优先级缺陷（见 §8 R2）。
- G5：全过程满足仓库约定的质量门（`AGENTS.md` §Code Quality Gates：覆盖率 ≥85%、`CGO_ENABLED=0` 纯 Go、0 lint、0 race，兼容性见 `docs/compatibility.md` §4），公共 API 向后兼容（唯一例外为 §1.4 已决策的错误码扩展）。覆盖率统计口径按 `AGENTS.md`：除 `examples/` 演示程序外的全部包。

### 1.4 非目标

- 不实现 GUI 交互、弹窗、人工输入——v1.0「headless 下不弹窗、不等待人工输入」的约束（见 `prd-001-fr-ac.md` FR-03 / FR-12 与 `docs/decisions-and-open-questions.md` D15/D17）继续生效；本次新增的是**程序化自动应答**，与该约束不冲突。注意 FR-03 的标题是「单文件转换 `Convert`」，"绝不交互"只是其中的规则之一，本文不再以"FR-03"单独代指整条约束。
- 不在应用层做文档解密；密码仍由 LO 原生处理（延续 PRD-001 决策）。
- 不实现 PRD-001 中延期的任务级重试（FR-13）。
- 不承诺覆盖官方 IDL 中**全部**交互请求类型；首期覆盖密码族 + 最小通用集（见 FR-22），其余类型以可扩展注册方式预留。§1.1 列举的网络认证/证书/覆盖确认等为**后续扩展方向**，不在首期实现范围。
- **错误码决策（已定，偏离既有契约）**：为让 CLI/SDK 能区分"密码错误"与"加密无密码/损坏"，本 PRD **新增一个公共错误码 `WRONG_PASSWORD`**（引擎内部对应新增 `CodeWrongPassword` + sentinel `ErrWrongPassword`）；既有 21 个公共码的字符串值与含义**保持不变**，`DOCUMENT_LOAD_FAILED` 继续覆盖"加密无密码/损坏/通用加载失败"。这是对 A13「1 个内部 Code ↔ 1 个公共码」契约与 `decisions-and-open-questions.md` §6.10「不新增 Code/哨兵」的**显式偏离**，须在交付时同步登记；`ErrorCode` 常量总数由 21 增至 22，公共 API 此为唯一扩展点。

> **状态注记（2026-12-12 首发范围扩展）**：上文「不实现任务级重试（FR-13）」及「网络认证/证书/覆盖确认等不在首期实现范围」为 2026-12-11 时的范围基线。2026-12-12 决策已将任务级重试与网络认证、证书、覆盖确认三类程序化交互纳入首次发布，分别按 [SPEC-006 §12](../spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12) 第 02、09 项验收；当前实现口径见 `docs/sdk-guide.md` §3.2/§3.3 与根包 `InteractionEvent`/`InteractionResponse`。

---

## 2. 用户故事（US-008~US-010）

### US-008: SDK 开发者自定义交互策略

**描述**: 作为 Go SDK 使用者，我希望在转换时能注册自己的交互处理器，对 LibreOffice 发起的密码、宏确认等请求做出程序化应答或记录，以便在无界面环境下精确控制转换行为和获取诊断信息。

**验收标准**:
- [ ] 可通过 `loconvert` 公共 API 注入一个实现既定接口的交互策略
- [ ] 策略实现能收到请求类型、文档标识等结构化信息
- [ ] 不注入策略时行为与 v1.0 完全一致（向后兼容）
- [ ] 并发转换时各任务的策略实例互相隔离，不串扰

### US-009: CLI 用户明确失败原因

**描述**: 作为命令行用户，我希望加密/密码错误/损坏文件返回不同的、可脚本化的失败信息，而不都是笼统的 "could not be opened"。

**验收标准**:
- [ ] CLI 提供交互策略参数（如 `--interaction-policy`）
- [ ] 加密且未提供密码、`密码错误`、`普通损坏`三类场景输出可区分：密码错误为 `WRONG_PASSWORD`，另两类为 `DOCUMENT_LOAD_FAILED`（可再辅以错误文本/退出码细分）
- [ ] 批量转换中不同文件可用不同密码且失败原因互不污染

### US-010: 维护者获得诊断能力

**描述**: 作为项目维护者，我希望在不改代码的情况下观察到 LibreOffice 在加载/导出过程中发起的所有交互请求，用于诊断 headless 下被吞掉的决策点。

**验收标准**:
- [ ] 观察型策略能记录交互请求的类型序列，且不影响原有转换结果
- [ ] 日志/指标中可查询交互事件，敏感信息（密码）不落日志

---

## 3. 功能需求（FR-21~FR-26）

### FR-21 [P0] URP 双向回调基础设施

**描述**: 将 `internal/urp` 从单向调用栈升级为支持"客户端导出对象 + 服务端反向调用 + 客户端回复"的双向协议能力。这是所有交互处理的协议前提。

**前置条件**: URP 会话已握手完成；导出对象的 OID 在连接内唯一。

**业务流程**:
```
loadProps 注入 handler 的 Interface{OID, Type} → LO 在加载中对该 OID 发起 incoming request
→ readLoop 收包 → 按 OID 查导出对象表 → 分派到对应 handler 方法
→ 生成 Reply（同 TID）→ sendReply 回写 → LO 继续加载流程
```

**规则边界**:
- 导出对象表：`Conn` 增加受锁保护的 `exported map[string]ExportedObject`，提供 `Export(obj)` / `Unexport(oid)`；`serve()` 对已知 OID 分派、未知 OID 保持现有报错。客户端导出的 OID 须使用独立命名空间（如前缀 + UUID），避免与 LO 端 OID 冲突。
- **入参解码（可行性前置，不可跳过）**：现有 `reader.readRequestArgs`（`internal/urp/reader.go:181`）**硬编码只接受三类 incoming 调用**（协议属性协商、`queryInterface`、`release`），未知 FunctionID 直接返回错误并导致连接关闭。因此本 FR 不能只在 `serve()` 加"按 OID 分派"：必须先把 incoming 请求的解码从"特判列表"改为"按 `Iface` 类型 + FunctionID 查 `Method` 表解码入参"，使 `XInteractionHandler.handle` 等任意已注册方法的参数可被正确解码。**这项未完成前，后续分派与回调均不成立**。
- **线程模型（关键风险）**：`handleBlock`（`conn.go:333`）在 `c.mu` 持有期间调用 `serve()`。注意 `sendReply` 本身**不取锁**（`conn.go:405`，其调用的 `queueSpaceLocked`/`queueBody` 要求调用方已持锁）；真正的死锁点是回调处理中若调用 `Conn.Call`（`conn.go:146`，入口即 `c.mu.Lock()`）或任何需要 `c.mu` 的操作——在持锁的 readLoop 内同步执行必然自锁。因此：
  - 回调**必须异步派发**——readLoop 仅把请求入队到 handler 专属 goroutine，由该 goroutine 执行策略逻辑，并在 `c.mu` 保护下调用 `sendReply` 回写；readLoop 入队后立即返回，不等待回调完成。
  - 回调策略内部**禁止**发起新的 `Conn.Call`（如需额外 UNO 查询，须在调用 load 之前准备，或另开受控路径）。
  - MUSTREPLY 场景的阻塞语义在 SPEC 中按官方 `binaryurp` 明确，不得凭猜测实现。
- 回复必须回带原请求的 `TID`（`reader.readRequest` 已解析 TID，`Reply` 结构已具备）。writer 的 OID/Type/TID 缓存由 `c.mu` 串行化，`sendReply` 与 `Call` 的互斥时序须在 SPEC 时序图中显式画出。
- `queryInterface` / `release` 特殊函数（FuncQueryInterface / FuncRelease）对导出对象按 UNO 语义响应，不误当业务方法。
- 协议细节必须依据官方 `binaryurp` 源码与实测 wire capture；FunctionID 按 IDL 成员顺序推导，**不得猜测**（延续 FR-01 / H8 红线）。
- 零导出对象时行为与当前完全相同，确保对既有路径零回归。

**验收关联**: AC-031、AC-032。

---

### FR-22 [P0] Interaction 类型与请求模型

**描述**: 在 `internal/uno`（或新建 `internal/interaction`，见 FR-23）中定义交互请求的类型模型与编解码所需 Method/Type 描述，覆盖首期请求集。

**类型清单（首期最小集，均依据官方 IDL 实测确认后登记）**:

| 类别 | 类型 | 用途 |
| --- | --- | --- |
| 密码族 | `DocumentPasswordRequest` / `DocumentPasswordRequest2` / `DocumentMSPasswordRequest` / `DocumentMSPasswordRequest2` / `PasswordRequest` | 打开/修改密码、MS 加密、重输密码 |
| 宏确认 | `DocumentMacroConfirmationRequest` | 加载含宏文档的确认 |
| 通用错误 | `ErrorCodeRequest` / `ErrorCodeRequest2` / `InteractiveAugmentedIOException` | 带 ErrCode / Uri / ResourceName 的结构化错误 |
| 核心接口 | `XInteractionRequest` / `XInteractionHandler` / `XInteractionContinuation` 及 `XInteractionApprove` / `XInteractionDisapprove` / `XInteractionAbort` / `XInteractionRetry` | 请求-应答骨架 |

**规则边界**:
- 每个类型须登记 canonical UNO 名、字段顺序、FunctionID；通过 `Registry.Register` 注册，支持递归成员类型。
- **类型注册时机（既有代码约束）**：`internal/uno/interfaces.go` 要求所有类型在 `NewConn` 之前注册完毕；`Registry.Register/Lookup`（`internal/unotype/registry.go`，D20 前位于 `internal/urp/type.go`）无锁且 `Lookup` 存在懒写入，连接建立后并发追加会产生 data race。因此首期所有交互类型须在连接建立前**一次性注册**。"扩展性"指**在 `interfaces.go` 的类型清单中增补描述即可、无需改动 `urp` 解码逻辑**，而非运行时动态注册；若将来需要运行时追加，须先给 `Registry` 加锁并纳入 AC-032 的 race 验证范围。
- `getRequest()` 返回的 `any` 需能解出具体异常类型；`getContinuations()` 返回的 continuation 序列需可枚举类型。
- 未知请求类型不得 panic：降级为"未处理"，由调用方按无 handler 处理（延续官方 UCB 错误处理语义）。

**验收关联**: AC-033、AC-039。

---

### FR-23 [P0] 交互处理器模块（可扩展、分层）

**描述**: 新建一个职责单一、高内聚的交互处理能力模块，作为协议层与业务层之间的边界，禁止把交互逻辑散落在 `task.go` / `sniff.go` 中。

**模块职责**:
- 定义公共交互策略接口（SDK 侧）
- 管理 handler 实例的生命周期：每个转换任务独立创建/销毁，杜绝跨任务共享可变状态（JODConverter 静态 handler 的并发隐患不重蹈）
- 将 LO 回调的底层请求翻译为稳定的结构化事件
- 提供内置策略：观察（observe）、自动拒绝（abort）、按类型自动应答

**规则边界**:
- 分层：`urp` 只负责字节与对象分派；`interaction`（或 `uno` 子包）负责类型语义与策略；`engine` 只消费策略结果。不得反向依赖。
- handler 实例与任务生命周期绑定，任务结束（含失败/取消/超时）必须 Unexport 并释放，纳入现有清理 defer 链与 FR-05 清理语义。
- REST：模块内部状态不得使用包级全局变量（PRD-001 FR-02「不使用全局可变状态」延续适用）。
- 纯 Go、零新增第三方依赖（AC-012）。

**验收关联**: AC-034、AC-035。

---

### FR-24 [P0] SDK 公共交互策略 API

**描述**: 在根包 `loconvert` 暴露可编程的交互策略注入点，用户可实现接口自定义应答。

**API 形态（设计意图，最终签名在 SPEC 定稿）**:
```go
type InteractionEvent struct {
    Type     string   // e.g. "com.sun.star.task.DocumentPasswordRequest"
    Document string   // 文档名/URL（如 LO 提供）
    Mode     string   // PASSWORD_ENTER / PASSWORD_REENTER 等（如适用）
}

type InteractionHandler interface {
    // Handle 返回对该请求的应答；返回 Abort 表示不处理，由引擎按默认策略处理
    Handle(ctx context.Context, ev InteractionEvent) InteractionResponse
}
```
- `Request.Options["interactionHandler"]` 或 `Config` 级 `WithInteractionHandler(...)` 注入（二者优先级在 SPEC 定）。
- 提供内置实现：`ObserveHandler`（只记录）、`AbortAllHandler`（默认拒绝，符合 FR-03）、`PasswordAwareHandler`（结合 `Request.Password` 与重输模式判断密码错误）。
- 不注入时使用与 v1.0 行为一致的内置默认策略。

**规则边界**:
- 接口设计遵循"小接口"原则，避免暴露 `unotype` / `urp` / `uno` 内部类型（延续 FR-01）。
- 策略回调执行时间计入任务 deadline；超时按 FR-12 三层超时语义处理。
- 不得在回调参数中出现密码明文日志；`InteractionEvent` 不含密码字段。

**验收关联**: AC-036。

---

### FR-25 [P0] CLI 交互策略参数与差异化输出

**描述**: CLI 增加交互策略参数，并让三类密码/损坏场景输出可区分的结果。

**参数形态（设计意图）**:
- `--interaction-policy <observe|abort|password>`（默认 `password`，保持现有行为）
- 可选 `--interaction-log <file>`：将观察到的交互事件写入日志（密码字段脱敏）
- `convert` / `batch` 子命令均支持；batch 与既有 `--passwords` / `--password-file` 协同。

**输出契约**:
- 密码错误 → 公共码 `WRONG_PASSWORD`；加密无密码 / 普通损坏 → `DOCUMENT_LOAD_FAILED`（CLI 可辅以更细的错误文本与退出码区分，具体退出码数值在 SPEC 定，须写入帮助文本）。既有 21 个公共码值不变，新增码见 §1.4 决策。
- 保持既有成功输出格式不变。

**验收关联**: AC-037。

---

### FR-26 [P0] 密码探测误判修复（阶段三，依赖 FR-21~FR-25）

**描述**: 在交互能力就位后，重构 load 失败分类，消除 legacy `.doc` 误判，并修复错误分类优先级缺陷。

**变更点**:
1. `engine/task.go`：load 失败时不再无条件调用容器嗅探；改由 `interaction` 模块提供的"本次 load 是否收到密码请求"作为 `CodeEncryptedDocument` 的证据。仅对**模糊失败**（空引用 / load 阶段远程异常）走交互分类，显式排除 ctx 取消/超时、连接断开、EOF、`net.OpError`、已被 `isPasswordRequest` 明确识别的异常。
2. `engine/errors.go`：`codeOf` 中将 `context.*` / 连接类 / `OpLoad && ErrLoadAborted` 规则提到 `errEncryptedEvidence`（或替代证据）之前，防止超时/连接故障被误标为加密，从而错误地复用故障 Worker（FR-08 闭环）。
3. `engine/sniff.go`：**仅删除 OLE2 8 字节 magic 判定分支**（它是误判根源）；zip manifest 分支（ODF 加密证据）继续保留，是否并入交互模块在 SPEC 决策。`errEncryptedEvidence` sentinel 共 4 处引用（`errors.go:150`、`task.go:160`、`errors_test.go:61`、`password_test.go:70`）须逐点处理，`sniff_test.go` 中相关用例同步调整。注意：因 zip 分支保留，本 FR 不是"整文件删除 sniff.go"，而是"移除 OLE2 判定分支"。
4. 兼容性兜底（**设计参考，非既有实现，须先实现与实测**）：若交互通道不可用（旧 Runtime / 协商失败，判定条件见下），可采用 CFB 目录流名探测（查 `EncryptionInfo`/`EncryptedPackage` 两个 UTF-16LE 目录项名）替代 8 字节 magic，从根上避免把 legacy `.doc` 误判为加密。
   - **事实澄清**：现行 `sniff.go:55` 只读 8 字节 OLE2 magic，**从未实现** CFB 目录流名解析；"8472 B/次、≤8 KiB、与文件大小无关"来自本需求讨论期间的**会话内临时实验**（构造最小 CFB 样本的本地脚本），属设计参考数据，**不是项目既有事实、也无仓库内出处**，实现前必须以正式基准测试重新测定并写入报告，方可作为验收依据。
   - **降级触发条件**（待 SPEC 细化）：导出 handler 失败 / 首个回调在阈值时间内无响应 / 收到 `PROTOCOL` 类错误。
   - 降级路径须纳入验收（AC-038）：降级后转换不整体失败，且"损坏 `.doc` 不误判为加密"仍然成立。

**验收关联**: AC-038、AC-040。

---

## 4. 产品方案与关键决策

### 4.1 方案对照表

| 方案 | 优点 | 缺点 | 结论 |
| --- | --- | --- | --- |
| A. 仅修嗅探（CFB 目录流名探测） | 改动小、风险低、不动协议栈 | 治标不治本；无 CLI/SDK 可编程能力；无扩展性 | 否决作为主方案，保留为降级兜底（FR-26.4） |
| B. 文件后缀 + 文件头 | 实现最简单 | 流式输入无后缀、后缀不可信、误判面反转 | 否决 |
| **C. 完整 InteractionHandler 能力模块** | 根治、官方机制、可扩展、支撑 CLI 与未来场景 | URP 双向改造复杂、线程模型有风险、短期产出比低 | **采纳**（用户决策 1、2） |
| D. 维持现状 | 零成本 | 已知限制长期存在，CLI 诉求无法满足 | 否决 |

### 4.2 交付顺序（用户决策 3）

```
阶段一 M6a：FR-21 URP 双向基础设施 + FR-22 类型模型
阶段二 M6b：FR-23 交互模块 + FR-24 SDK API + FR-25 CLI
阶段三 M6c：FR-26 密码误判修复（作为交互能力的第一个使用者）
```
- **子阶段命名规则**：`M6a/M6b/M6c` 表示里程碑 M6 内按顺序推进的子阶段（主 PRD 既有里程碑为单一 M0~M5，此处为本次新增的细分约定）。
- 阶段三**不得**先于阶段一、二开始，避免"先修 bug 后重构"返工。
- 每个阶段独立可验证、可回滚；阶段一、二完成时既有转换行为零回归。

### 4.3 关键设计决策

- **线程模型**：回调异步派发，避免 readLoop 持锁重入（§FR-21）。这是最大的技术风险点，须在 SPEC 中给出明确的并发时序设计。
- **入参解码先行**：`reader.readRequestArgs` 的硬编码特判改为按 Method 表解码（§FR-21 S2 项），是分派与回调成立的可行性前置。
- **实例隔离**：每任务独立 handler，杜绝跨任务共享状态（§FR-23）。
- **类型真相归属**：`Type`/`Method`/`Registry` 由 `unotype` 持有（协议私有类型在 `urp`，业务类型注册清单在 `uno`；2026-11-23 前在 `urp`/`uno`，见 D20），`interaction` 只做语义翻译与策略（§FR-23 / I6），不重复定义。
- **向后兼容**：不注入策略时行为与 v1.0 完全一致；既有 21 个公共码值不变，**唯一扩展是新增 `WRONG_PASSWORD`**（§1.4 已决策并登记偏离）。
- **保真优先**：协议细节以官方源码 + wire capture 为准，不虚构（§FR-21 / H8）。

---

## 5. 非功能性需求

### 5.1 性能
- 交互回调引入的额外延迟：**readLoop 收到完整请求到 reply 入队的 p99 < 10 ms**（本地回环；以 `time.Since` 埋点测量，口径不含 LO 自身加载时间——端到端剥离 LO 时间不可靠，故采用此段内测量）。
- 内存：每任务 handler 开销固定（**以 heap alloc 计量**，目标 ≤ 16 KiB，非 RSS）；导出对象表按并发 Worker 数线性增长且有上界。CFB 流名探测兜底的内存上界须按 FR-26.4 实测后回填，不得引用会话实验数字。
- 无交互请求时，相对 v1.0 的转换耗时劣化 < 2%（在 M6 基准报告中与既有基准对比验证）。
- 上述指标无现成埋点，须在 M6 实现时新增计时并在报告中给出测量方法。

### 5.2 安全
- v1.0「headless 下不弹窗、不等待人工输入」约束保持（见 §1.4）；所有策略为程序化应答。本 PRD 引入的 UNO 交互请求指程序化回调，与该约束不冲突（见 §9.1 术语区分）。
- 密码及认证凭据不得出现在日志、指标、`InteractionEvent` 或错误字符串中（延续 `describeLoadProperties` 的 `***` 脱敏做法）。
- 回调参数做边界校验，恶意/畸形请求不得导致 panic 或越权调用。

### 5.3 兼容性
- 公共 API 向后兼容：既有 `Request` / `Result` / `Config` 零改动即可编译运行。
- 保留 CFB 流名探测兜底，兼容不支持导出对象协商的旧 Runtime（待验证版本区间写入 compatibility.md）；该兜底须先按 FR-26.4 实现与实测，不得视为既有能力。
- 纯 Go / CGO_ENABLED=0 / 六平台交叉编译（AC-012）保持。

### 5.4 可用性
- 交互通道协商失败或不可用时，自动降级到 CFB 流名探测兜底（触发条件见 FR-26.4），不使转换整体失败。
- 策略回调 panic 不得击穿 worker：按 FR-08 失败闭环分类处理并记录。
- 26.2.7.2 已在 CI 与本机补充实测中覆盖矩阵、交互回调、长稳、基准和破坏性用例，现作为 v1.0 兼容下限。24.x / 25.x 不在支持矩阵内，不承诺导出对象协商或降级兜底可用。

---

## 6. 验收指标（AC-031~AC-040）

| 场景 ID | 验收点 | 前置条件 (Given) | 触发动作 (When) | 预期结果 (Then) |
| --- | --- | --- | --- | --- |
| AC-031 | URP 导出对象往返 | 真实 LO 实例，已握手；选定基准客户端（JODConverter，密码场景） | 客户端导出测试 UNO 对象，LO 反向调用其方法；对比基准 | 客户端收到调用、返回正确回复；continuation 选择与加载结果与基准客户端一致；wire capture 留档 |
| AC-032 | 回调线程安全与队列边界 | 并发 N 个任务同时触发回调 + 人为制造队列溢出/高并发 | 运行 `make race` + 并发压测 + 单回调看门狗超时 + goroutine profile | 0 data race；无死锁（看门狗与 profile 佐证，race detector 不检死锁）；回调不占 readLoop 的锁、readLoop 不阻塞；队列满时不 panic 不挂起；回调级超时/取消按 §8 R5 策略处理 |
| AC-033 | 交互类型正确解码 | 准备加密文档、含宏文档、触发 `ErrorCodeRequest` 的损坏文档各一 | 分别加载并在 ObserveHandler 中采集解码结果 | 类型名、字段、continuation 序列与官方 IDL 一致；未知类型降级不 panic；所有类型在 `NewConn` 前注册完毕 |
| AC-034 | 模块分层与隔离 | 代码审查 + 并发转换 | 检查依赖方向、handler 生命周期 | `urp`/`interaction`/`engine` 单向依赖，`interaction` 不重复定义 `Type`/`Method`（仅依赖 `unotype`/`urp`/`uno` 类型描述）；每任务实例独立；任务结束全部 Unexport 无残留；Unexport 时机满足 §8 P4 顺序 |
| AC-035 | 质量门通过 | 全仓库 | 运行 `make check` + `make cover` + `make cross` | lint/build/vet/test/race 0 issues；覆盖率 ≥85%（除 `examples/`）；`CGO_ENABLED=0` 纯 Go、零新增第三方依赖；六平台交叉编译通过 |
| AC-036 | SDK 可编程策略 | 注入自定义 `InteractionHandler` | 转换含密码/宏的文档；另对既有无密码转换用例集回归 | 回调收到结构化事件；应答被正确执行；对既有用例集，`Result.Code`/输出字节/错误文本与 v1.0 基线一致；策略内调用 `Conn.Call` 被禁止且不死锁 |
| AC-037 | CLI 差异化输出 | CLI 连接真实 LO | 分别转换「加密无密码」「密码错误」「损坏文件」 | 密码错误输出 `WRONG_PASSWORD`，另两类输出 `DOCUMENT_LOAD_FAILED`（辅以退出码/文本细分）；`--interaction-policy` / `--interaction-log` 生效；密码脱敏 |
| AC-038 | 密码误判消除 + 优先级修复 | legacy `.doc` 损坏文件、超时、连接中断场景 | 触发加载失败 | 损坏 `.doc` 返回 `IO` 而非 `ENCRYPTED_DOCUMENT`；超时/连接故障不再被标为加密且故障 Worker 被正确摘除；加密 ODT/OOXML 回归仍正确分类；公共码新增 `WRONG_PASSWORD` 后既有 21 码不变 |
| AC-039 | 类型可扩展性（G2 核心） | 已完成 M6a 类型模型 | 在类型清单中增补一种新交互请求类型的描述与 FunctionID，不改动 `urp` 解码代码 | 新类型可被正确解码并派发到 handler；`make check` 通过；证明"扩展无需改协议层"的承诺（运行时动态注册不在本范围，见 FR-22） |
| AC-040 | 降级路径可用 | 人为令交互通道不可用（协商失败/回调无响应/PROTOCOL 错误） | 触发转换失败并观察分类 | 自动降级到 CFB 流名探测兜底（若已按 FR-26.4 实现与实测），转换不整体失败；损坏 `.doc` 仍不误判为加密；降级触发与结果写入报告 |

---

## 7. 交付与追踪矩阵

| 需求 | 优先级 | 验收 | 用户故事 | 阶段 |
| --- | --- | --- | --- | --- |
| FR-21 URP 双向基础设施 | P0 | AC-031、AC-032 | US-008 | M6a |
| FR-22 交互类型与请求模型 | P0 | AC-033、AC-039 | US-008、US-010 | M6a |
| FR-23 交互处理器模块 | P0 | AC-034、AC-035 | US-008、US-010 | M6b |
| FR-24 SDK 公共策略 API | P0 | AC-036 | US-008、US-010 | M6b |
| FR-25 CLI 参数与输出 | P0 | AC-037 | US-009、US-010 | M6b |
| FR-26 密码误判修复 | P0 | AC-038、AC-040 | US-009、US-010 | M6c |

### 7.1 文档同步清单（交付时必改）

本能力落地后，以下既有文档中的"无 InteractionHandler / 旧版 `.doc` 误判为加密 / 不新增错误码"陈述将失效，须逐项更新并登记偏离：

- `docs/sdk-guide.md` §5（错误码表新增 `WRONG_PASSWORD`，21→22）、§9（已知限制删除对应条目）
- `docs/decisions-and-open-questions.md` §6.5 / §6.10（偏差登记更新，显式记录对 A13 1:1 契约与"不新增 Code/哨兵"的偏离）、§4 变更记录加一条
- `README.md` 已知限制条目、`docs/protocol.md`、`docs/deployment.md`、`docs/compatibility.md` §4（质量门与兼容性口径）
- 跨项目源码对照、调研范围及选型依据见 [M6 跨项目调研](../reports/m6-interaction-research.md)。
- 文档体系衔接：`README.md` 文档索引、`prd-001` 主文档文档族导航表各加一行指向本 PRD；在主 PRD 里程碑表登记 M6（子阶段 M6a/M6b/M6c 命名规则：以里程碑 + 小写字母表示同一里程碑内的顺序子阶段）
- 新增错误码须同步 `errors.go` 的 `ErrorCode` 常量、`convertError` 映射、`errors_test.go`、SDK 文档与 CLI 帮助文本

---

## 8. 风险与待决事项

| 编号 | 风险/待决 | 影响 | 处理 |
| --- | --- | --- | --- |
| R1 | URP 回调线程模型：死锁点在哪、如何在持锁 readLoop 内异步回调 | 高——决定 FR-21 可行性 | SPEC 阶段给出明确异步时序设计（入参解码→入队→策略执行→持锁 sendReply）；先做 spike 验证 LO 可稳定回调 Go 导出对象。注意死锁点是回调内 `Conn.Call` 再取 `c.mu`，非 `sendReply`（见 FR-21） |
| R2 | `codeOf` 优先级：`errEncryptedEvidence` 位于 context/连接类之前 | 中——故障 Worker 可能被错误复用 | 纳入 FR-26 一并修复；阶段三前不得宣告密码问题已解决。既有文档未将其登记为"已确认缺陷"，交付时须补复现条件或据实登记（见 §7.1） |
| R3 | FunctionID / 类型字段需实测，不能猜 | 中——错误编号导致协议不兼容 | 以官方 IDL + wire capture 为准（H8）；每个类型独立解码测试 |
| R4 | 旧 Runtime 不支持导出对象协商 | 中——兼容性范围 | 保留 CFB 流名探测兜底（须先实现与实测）；版本区间实测后写入 compatibility.md |
| R5 | 在途回调与任务超时/取消的竞态 | 中——影响 Status 与 Worker 摘除 | 提升优先级：须定义回调级超时/取消策略——建议遇 ctx 取消/超时时回 `Abort` 并终止 LO 加载，避免 LO 继续加载已取消文档或挂起至连接超时；结果计入 A9 三层超时（对外码 `CONVERSION_TIMEOUT`），并明确对 `StatusUnknown`/Worker 摘除的影响。SPEC 定稿 |
| R6 | 短期产出比低（用户已知悉并接受） | 低（决策已定） | 以"完整能力模块"为目标，不写临时补丁；CFB 流名探测仅作降级 |
| R7 | Worker 重连/Close 与导出对象表 | 中——旧 OID 回调打到新 Conn 触发协议错误 | `worker/health.go` 重连会建新 Conn、旧导出表随之销毁；若在途回调未结束，LO 可能回调旧 OID 到新 Conn 的 `serve()` 报 `no exported object`。规定重连/Close 前完成本 Conn 所有 handler 的 Unexport，纳入 AC-032/038 |
| R8 | 公共错误码契约扩展 | 中——对外 API 变更 | 新增 `WRONG_PASSWORD`（21→22），显式偏离 A13 1:1 契约与 §6.10；按 §7.1 同步全部文档与测试 |
| Q1 | 交互策略注入点放 `Request.Options` 还是 `Config` 级、二者优先级 | 影响 FR-24 API | 待 SPEC 定稿；候选方案：二者皆支持且**请求级覆盖配置级**（此为候选，非已定结论） |
| Q2 | CLI 三类失败的具体退出码数值 | 影响 FR-25 输出契约 | 待 SPEC 阶段定稿并写入帮助文本 |
| Q3 | `interaction` 模块的包路径（`internal/interaction` 抑或并入 `internal/uno`） | 影响 FR-23 分层与命名 | 待 SPEC 定稿；原则：不重复定义 `unotype`/`urp`/`uno` 的 `Type`/`Method` |
| Q4 | `errEncryptedEvidence` sentinel 去留、zip manifest 分支归属 | 影响 FR-26 实现范围 | 待 SPEC 定稿；FR-26 已明确 OLE2 分支必删、zip 分支保留，剩此项为细节归属决策 |

> **实现状态补记（2026-11-24）**：Q3 已定——`internal/interaction` 保持独立包，不并入 `uno`/`urp`；`Type`/`Method` 真值源在 `unotype`/`uno`，`interaction` 不重复定义（本轮把最后的 `setPasswordMethod` 上收为 `uno.SetPassword`，AC-034 就此完全兑现）。加密兜底探测迁至 `internal/container`（不再是 `interaction/probe.go`）。依据见 `docs/decisions-and-open-questions.md` D21。

---

## 9. 参考

### 9.1 术语与定义

| 名词 | 说明 |
| --- | --- |
| InteractionHandler | 客户端实现的 UNO 对象（`XInteractionHandler`），接收 LibreOffice 发起的交互请求 |
| InteractionRequest | LO 发起的请求，内含一个异常（描述"是什么"）与一组 continuation（描述"可怎么答"） |
| Continuation | 对交互请求的应答方式，如 Approve / Disapprove / Abort / Retry / Password |
| 导出对象（exported object） | 客户端暴露给 LO、可供其反向调用的 UNO 对象，以 OID 标识 |
| CFB 流名探测兜底 | 读取 CFB 目录流名 `EncryptionInfo`/`EncryptedPackage` 判断加密的降级探测法；本 PRD 提出、尚未实现，数据须实测（见 FR-26.4）|
| 观察型策略 | 只记录交互事件、不做应答的策略，用于诊断 |
| 人工交互 vs UNO 交互请求 | 前者指弹窗/等待人工输入（v1.0 禁止）；后者指 LO 通过 `XInteractionHandler` 发起的程序化请求（本 PRD 引入），二者不冲突 |
| A9 三层超时 | L1 `context` / L2 `Request.Timeout`（实现命名 `Options["timeout"]`）/ L3 `WithWorkerTimeout`；对外超时码为 `CONVERSION_TIMEOUT` |

### 9.2 参考文档

**官方规范（实现依据，须以实测校验）**
- LibreOffice IDL：`com.sun.star.task.XInteractionHandler` / `XInteractionRequest` / `PasswordRequest` 系列 / `com.sun.star.ucb.AuthenticationRequest` 等（`api.libreoffice.org`）
- LibreOffice 内置 `InteractionHandler` 服务文档（内置处理的请求清单）
- UCB 错误处理概念规范（`api.libreoffice.org` 对应页面；旧 `openoffice.org/ucb/docs/errorhandling.html` 链接可能失效，引用前须验证）：未处理请求的降级语义

**外部实现参考**
- JODConverter、unoconv 和 unoserver 的固定版本源码入口见 [M6 跨项目调研](../reports/m6-interaction-research.md)。

**本项目**
- `docs/decisions-and-open-questions.md` §6.5 / §6.10、`docs/prd/prd-001-fr-ac.md`（FR-03/FR-07/FR-08、A13 错误码）、`docs/sdk-guide.md` §5/§9
- `internal/engine/{sniff,task,errors}.go`、`errors.go`（公共码）、`internal/urp/{conn,reader,type}.go`、`internal/unotype/{typeclass,type,registry}.go`、`internal/uno/interfaces.go`
