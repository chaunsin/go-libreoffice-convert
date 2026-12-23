# SPEC：M6 UNO 交互处理器（InteractionHandler）能力

> **CLI 更名提示（2026-12-22，PRD-004）**：命令行工具已更名为 `loctl`，下文旧命令仅作历史记录，当前用法见 `README.md`、`docs/release.md` 与 `skills/loctl/SKILL.md`。

> 输入来源：`docs/prd/prd-002-interaction-handler.md`（v1.0，2026-11-19）；关联 `docs/decisions-and-open-questions.md` §6.10、`docs/sdk-guide.md` §5/§9、`docs/compatibility.md` §4、`AGENTS.md` 质量门。
> 文档状态：M6 已交付；本文件保留分阶段设计和历史前置条件。FR-21/22 的协议数值（FunctionID、字段顺序、wire 形态）与 FR-26.4 的 CFB 兜底数据已完成实测回填；Q1~Q4 已由本规格按 PRD 授权定稿。
> **状态注记（2026-12-11）**：26.2.7.2 已于 2026-12-10 CI 运行 `48538321165` 实测通过并升级为硬门禁（见 `docs/compatibility.md` §1.2），本规格中"26.2.x 未验证/待 CI / 观测态"的原文保留为历史快照；R4 已收口为「24.x/25.x 不支持、不承诺」。
> **状态注记（2026-12-23）**：当前 `make test` 执行 `go test -race ./...`，独立 `make race` 入口已删除。本文验收表中的 `make race` 保留为历史规格记录。
> 生成日期：2026-11-19 | 目标分支：master | 已检查提交：841fd77

## 1. 概述

### 1.1 目标与范围

把 URP 从单向调用栈升级为支持"客户端导出对象 + LibreOffice 反向回调 + 客户端程序化应答"的双向能力，并以此消除 legacy `.doc` 加载失败被误判为"加密"的已知限制，同时向 SDK/CLI 暴露可编程交互策略。

实施范围（对应 PRD 目标 G1~G5、需求 FR-21~FR-26、验收 AC-031~AC-040、故事 US-008~US-010）：

1. **协议层（M6a）**：`internal/urp` 增加导出对象表与反向请求分派；`reader.readRequestArgs` 从"三类特判"改为"按 `Iface`+FunctionID 查 `Method` 表解码"；建立交互请求类型模型并在 `NewConn` 前一次性注册。
2. **能力层（M6b）**：新建 `internal/interaction` 模块（类型语义翻译、策略抽象、生命周期与并发隔离）；根包暴露 `InteractionHandler` 策略注入 API 与内置策略；CLI 增加 `--interaction-policy` / `--interaction-log` 与差异化输出。
3. **修复层（M6c）**：以交互通道提供的"本次 load 是否收到密码请求"作为加密证据，替换 OLE2 8 字节 magic 嗅探；修复 `codeOf` 的错误分类优先级缺陷；提供 CFB 流名探测兜底。

非目标（延续 PRD §1.4）：不做 GUI/人工交互；不在应用层解密；不做任务级重试（FR-13）；不承诺覆盖官方 IDL 全部交互类型；除新增 `WRONG_PASSWORD` 外不改动既有 21 个公共错误码。

分阶段交付顺序与回滚策略见 §10：M6a → M6b → M6c，阶段三不得先于一、二开始。

### 1.2 输入来源与追溯

| 来源 | 类型 | 版本或决策状态 | 相关内容 |
| --- | --- | --- | --- |
| `docs/prd/prd-002-interaction-handler.md` | PRD | v1.0 / 2026-11-19 | FR-21~26、AC-031~040、US-008~010、R1~R8、Q1~Q4 |
| `docs/prd/prd-001-*` 文档族 | PRD | v1.0 | FR-01/02/03/05/08/12/13、A9 三层超时、A13 错误码 1:1 契约 |
| `docs/decisions-and-open-questions.md` | ADR 记录 | §6.10 / §6.5 | 加密调研、"不新增 Code/哨兵"旧决策（本规格显式偏离） |
| `internal/urp/{conn,reader,message,type}.go` | 源码 | 提交 841fd77 | 单向协议现状、锁模型、解码特判、注册表 |
| `internal/engine/{sniff,task,errors}.go`、`errors.go`、`cmd/lo-convert/*` | 源码 | 提交 841fd77 | 嗅探、分类、公共码映射、CLI 约定 |

| 来源引用 | 需求、决策或约束 | 确认状态 | 对应 SPEC 章节 |
| --- | --- | --- | --- |
| FR-21 / AC-031 / AC-032 / R1 / R3 | URP 双向回调基础设施 | PRD 已定（协议数值待实测） | §2.3、§5.1、§11.1 |
| FR-22 / AC-033 / AC-039 / R3 | 交互类型与请求模型 | PRD 已定（实测登记） | §3.2、§4.2、§9.4 |
| FR-23 / AC-034 / AC-035 / Q3 | 交互处理器模块与分层 | 包路径由本规格定稿（Q3） | §2.2、§2.4、§10 |
| FR-24 / AC-036 / Q1 | SDK 公共策略 API | 注入点由本规格定稿（Q1） | §4.1、§4.2 |
| FR-25 / AC-037 / Q2 | CLI 参数与差异化输出 | 退出码由本规格定稿（Q2） | §4.1、§4.3、§6.1 |
| FR-26 / AC-038 / AC-040 / R2/R4/Q4 | 密码误判修复与降级 | sentinel/分支归属由本规格定稿（Q4） | §5.1、§6.3 |
| US-008 / US-010 | SDK 可编程策略、维护者诊断 | PRD 已定 | §4、§9 |
| US-009 | CLI 明确失败原因 | PRD 已定 | §4.3、§6.1 |
| A13 / §6.10 | 错误码 1:1 契约、"不新增哨兵" | 已确认（本规格显式偏离） | §1.3、§4.4、§6.1 |
| A9 / FR-12 | 三层超时、对外 `CONVERSION_TIMEOUT` | PRD 已定 | §5.4（R5）、§6.2 |
| R5 / R7 / R8 | 回调超时竞态、重连 OID、公共码扩展 | PRD 已定（策略本规格定稿） | §5.3、§5.4、§11.2 |
| R6 | 短期产出比低（用户已知悉并接受） | PRD 已定（低风险，无待决） | §10.3（以完整能力模块为目标、不写临时补丁；CFB 仅作降级）|
| G1 / G2 / G3 / G4 / G5 | 双向能力 / 可扩展模块 / 可编程策略 / 消除误判 / 质量门 | PRD 已定 | G1→FR-21/§2.3；G2→FR-22+AC-039/§3.2；G3→FR-24+FR-25/§4；G4→FR-26/§5.1；G5→AC-035/§9.4 |

无用户故事编号缺口；FR/AC/US 编号沿用 PRD-002，不复用 PRD-001 既有编号。需去重的陈述：§6.10 的"不新增 Code/哨兵"与 §1.4 的新增 `WRONG_PASSWORD` 决策冲突，以后者（已定决策）为准，并在交付时按 **PRD-002 §7.1**（文档同步清单，非本规格 §7「安全设计」）更新前者。本规格下文凡指代"文档同步清单"处均写全"PRD-002 §7.1"，以消除与本规格自身 §7.1「身份与权限」的歧义。

### 1.3 关键设计决策

| 决策 | 选择 | 理由与依据 | 状态 |
| --- | --- | --- | --- |
| 回调线程模型（R1） | 异步派发：`serve()` 仅解码并入队，立即返回；handler 专属 goroutine 执行策略；回写时由该 goroutine 持 `c.mu` 调 `sendReply` | `handleBlock` 在 `c.mu` 下调用 `serve`（conn.go:334/355）；`sendReply` 不取锁且要求调用方持锁（conn.go:405/419/431）。`Call` 在 172 行 unlock 后才等待 reply（conn.go:151–172），故持锁回写不会与 `Call` 的等待冲突。禁用回调内 `Conn.Call` 有两点依据：①若策略在持锁的 `serve()` 上下文内同步执行，`Conn.Call`（conn.go:151 Lock）会与 readLoop 的 `c.mu` 重入自锁（PRD R1 原始风险）；②在 §2.3 异步设计下策略不持锁，此时 `Conn.Call` 不死锁但会**自等待**——阻塞等 reply 时无法处理同队列后续回调，导致 MUSTREPLY 场景挂起。两种情形均禁止 | PRD 已定 + 本规格细化（审查发现 I7）|
| 入参解码先行 | `readRequestArgs` 由"三类特判"改为"按 `Iface`+FunctionID 查 `Method` 表解码入参" | reader.go:181–214 现仅接受协议协商/`FuncQueryInterface`/`FuncRelease`；不做此改造则 `XInteractionHandler.handle` 参数无法解码，分派与回调均不成立 | PRD 强制前置 |
| 类型真相归属 | `Type`/`Method`/`Registry` 仍由 `urp`/`uno` 持有；`interaction` 只做语义翻译与策略，不重复定义 | FR-23 / I6；`interfaces.go:337–339` 明确要求 `NewConn` 前注册完毕，`Registry.Register/Lookup` 无锁且 `Lookup` 懒写入（type.go:142/193），连接后并发追加会 race | PRD 已定 |
| 实例隔离 | 每任务独立创建/销毁 handler；任务结束（成功/失败/取消/超时）Unexport | US-008 并发隔离；规避 JODConverter 静态 handler 并发隐患；纳入现有清理 defer 链（FR-05） | PRD 已定 |
| 导出对象解耦 | `urp` 定义最小 `ExportedObject` 接口（入站调用→回复），`interaction` 实现它；`urp` 不 import `interaction` | 保证依赖方向单向：`engine → interaction → urp/uno`；避免 urp 反向依赖能力层 | 本规格定稿 |
| **Q1 注入点** | 请求级 `Request.Options["interactionHandler"]` **覆盖** Config 级 `WithInteractionHandler(h)`；二者皆支持；均未注入用内置默认策略（`AbortAllHandler` 语义） | 与现有 Options 覆盖模式一致（password/timeout 均请求级优先）；请求级注入天然满足 US-008 每任务不同实例的隔离要求；Config 级作进程默认 | 本规格定稿（依 PRD 授权） |
| **Q2 退出码** | 三类失败统一返回 `exitFailed=2`；靠 stderr 的公共错误码文本区分（`WRONG_PASSWORD` vs `DOCUMENT_LOAD_FAILED`），**不新增退出码数值**；帮助文本 0/1/2/3 不变，补一行说明（后续补记：`health` 不健康码改为 **4**，help 文本已同步；转换相关 0/1/2/3 不变） | 既有 0/1/2/3 契约稳定（main.go:39–45），新增数值会破坏脚本；FR-25 称"可辅以退出码细分"为可选项，文本细分已满足"可脚本化" | 本规格定稿（依 PRD 授权） |
| **Q3 包路径** | 新建 `internal/interaction` 独立包 | FR-23 要求职责单一、高内聚、不散落在 `task.go`/`sniff.go`；独立包以编译期依赖强制分层边界；不重复定义类型 | 本规格定稿（依 PRD 授权） |
| **Q4 sentinel / 分支归属** | 保留单一 sentinel（语义泛化为"确认的加密证据"），位置由 `sniff.go` 移入 `internal/engine/errors.go`；删除 OLE2 8 字节 magic 判定；ODF zip manifest 探测迁入 `interaction/probe.go` 作兜底；`interaction` 返回**三态证据枚举**（`EvidenceNone`/`EvidenceEncrypted`/`EvidenceWrongPassword`）+ 来源，`task.go` 据此在 engine 内构造对应的 `chainedError`（证据枚举见 §3.2 / §5.1(2)） | FR-26 明确 OLE2 分支必删、zip 分支保留；sentinel 4 处引用全在 engine（`errors.go`/`task.go`/2 处测试），sentinel 留在 engine 改动最小且符合"engine 只消费策略结果"；**布尔证据不足以区分"密码错误"与"仅加密"两态**，故定为枚举 | 本规格定稿（依 PRD 授权） |
| 错误码扩展 | 新增 engine `CodeWrongPassword` + 哨兵 `ErrWrongPassword` + 公共码 `WRONG_PASSWORD`（21→22）；既有 21 码字符串值与含义不变 | §1.4 已定决策；显式偏离 A13 1:1 契约与 §6.10"不新增哨兵"，交付时登记（PRD-002 §7.1） | PRD 已定（偏离登记） |
| R5 回调取消/超时 | 遇 ctx 取消/超时回 `Abort` continuation 并终止 LO 加载；计入 A9 三层超时，对外 `CONVERSION_TIMEOUT`；避免 LO 继续加载已取消文档或挂起至连接超时 | PRD R5 建议策略，本规格采纳 | 本规格定稿 |
| 协议保真 | FunctionID 按 IDL 成员顺序推导并以官方 `binaryurp` 源码 + wire capture 校验，**不得猜测**；每个类型独立解码测试 | FR-21 / R3 / H8 红线 | PRD 强制门禁 |
| 26.2.x 兼容 | ~~维持 A3 标注"未验证/待 CI"，不得宣称兼容~~ → **状态注记（2026-12-11）**：26.2.7.2 已在 CI 实测通过并升级为硬门禁（`docs/compatibility.md` §1.2） | M5 结论延续 | PRD 已定 |

**PRD 引用勘误（已对照提交 841fd77 核实，实施按"实际"列）**：

| PRD 引用位置 | PRD 描述 | 实际代码事实 | 影响 |
| --- | --- | --- | --- |
| FR-21 "Reply 结构" | 隐含在 `conn.go` | `Reply` 定义于 `internal/urp/message.go:48–54` | 低：改文件定位 |
| FR-21 "FunctionID 常量" | 隐含在 `reader.go` | 定义于 `internal/urp/message.go:7–13`（`FuncQueryInterface=0`、`funcReserved=1`、`FuncRelease=2`、`FuncRequestChange=4`、`FuncCommitChange=5`） | 低 |
| FR-26 "`errors.go:150`" | `codeOf` 函数 | `codeOf` 定义于 `internal/engine/errors.go:135`；150 行是其 `errEncryptedEvidence` case | 中：优先级修复定位 |
| FR-26 "`task.go:160`" | errEncryptedEvidence | 使用于 `task.go:160`，定义于 `sniff.go:22` | 低：区分定义/使用 |
| §7.1 "`convertError` 映射" | 函数名 | 无此函数；实为 `mapConverterError`（根 errors.go:86）+ `converterCode`（:96） | 中：映射改造定位 |
| FR-21 "`serve()` 对非协议 OID 报错" | 一律报错 | `FuncRelease` 例外：`serve()` 静默返回 nil（conn.go:384–386） | 中：导出对象实现须遵循该语义 |
| FR-21 "`Call` 入口即 Lock" | 函数首条语句 | 147–149 行本地初始化后，151 行才 Lock | 低：时序描述精确化 |
| FR-21 "readRequestArgs 三类" | 平铺三类 | 协议属性协商类内部再按 `FuncRequestChange`/`FuncCommitChange` 二次分发；且 `FuncQueryInterface` 仅在此被解析，`serve()` 并未实现（仍报 no exported object） | 中：导出对象须补 `queryInterface`/`release` 语义 |

## 2. 架构设计

### 2.1 系统上下文

本次改动位于"LibreOffice ↔ URP ↔ 本项目分层"的边界，新增一条反向控制通道：

```
┌────────────────┐   loadComponentFromURL(loadProps[InteractionHandler=Interface{OID,Type}])   ┌────────────────┐
│  LibreOffice   │ ────────────────────────────────────────────────────────────────────────▶ │   Go 客户端     │
│  (headless UNO)│ ◀─────────────────────────────────────────────────────────────────────── │  (本 SDK/CLI)   │
└────────────────┘   incoming request(对该 OID，如 handle(XInteractionRequest)) → Reply      └────────────────┘
                                      （双向：新增能力）
```

- 正向（既有）：SDK/CLI → `engine` → `worker` → `uno` → `urp` → LO。
- 反向（新增）：LO 在加载/导出中回调客户端导出的 `XInteractionHandler`，客户端按策略选择 continuation（Approve/Disapprove/Abort/Retry/Password）并回写 Reply。
- 外部依赖：协议形态须对照官方 `binaryurp` 源码、IDL 与 wire capture；基准对照客户端为 JODConverter（密码场景，AC-031）。

### 2.2 组件与模块

| 组件 | 位置 | 职责 | 复用/新增 |
| --- | --- | --- | --- |
| 导出对象表 + 分派 | `internal/urp/conn.go` | `Conn.exported map[string]ExportedObject`；`Export`/`Unexport`；`serve()` 对已知 OID 分派、未知保持 "no exported object"；`FuncRelease` 保持静默 | 扩展现有 `Conn` |
| 入参解码 | `internal/urp/reader.go` | 按 `Iface`+FunctionID 查 `Method` 表解码任意已注册方法入参；保留协议属性协商的二次分发 | 改造现有限制 |
| 导出对象接口 | `internal/urp/export.go`（新增） | 最小接口（如 `Handle(*IncomingCall) (*Reply, error)`、`QueryInterface`/`Release` 语义）；OID 命名空间生成（前缀+UUID，纯 Go，`crypto/rand`） | 新增，urp 不依赖 interaction |
| 类型清单 | `internal/uno/interfaces.go` + `internal/interaction/types.go` | 首期交互类型（FR-22 四类）在 `NewConn` 前一次性注册；`interaction` 引用 `urp`/`uno` 类型描述，不重复定义 | 扩展注册清单 |
| 交互处理器 | `internal/interaction/`（新增） | 实现 `ExportedObject`；底层请求→结构化事件翻译；策略抽象；生命周期与并发隔离；内置策略；兜底探测 `probe.go` | 新增（Q3） |
| 失败分类 | `internal/engine/{task,errors}.go` | 消费交互证据替换嗅探；`codeOf` 优先级修复；新增 `CodeWrongPassword`/`ErrWrongPassword`/`errEncryptedEvidence` | 扩展 |
| SDK 注入 API | 根包 `loconvert` | `InteractionEvent`/`InteractionResponse`/`InteractionHandler`；`Request.Options` 与 `Config` 注入；内置策略导出 | 新增 |
| CLI | `cmd/lo-convert/` | `--interaction-policy` / `--interaction-log`；三类失败差异化输出；帮助文本 | 扩展 |

依赖方向严格单向：`engine → interaction → urp/uno`，`urp` 不 import `interaction`；不得反向依赖（AC-034）。

### 2.3 模块协作

**双向回调主时序（R1 核心，须由 spike 验证）**：

```
[任务准备] engine 创建 handler 实例 → conn.Export(handler) 得到 OID(前缀+UUID)
          → 记入 Conn.exported（受 c.mu 保护）
[发起 load] engine → Call(loadComponentFromURL, loadProps[InteractionHandler=Interface{OID,Type}])
          → conn.Call 持 c.mu 发送并登记 pending/waiters，172 行 unlock 后等待 reply（不持锁）
[LO 回调]  readLoop.handleBlock 持 c.mu → readRequest 解析 TID/OID/Iface/FunctionID
          → readRequestArgs 按 Method 表解码入参  → serve() 按 OID 命中 ExportedObject
          → 入队到 handler 专属 goroutine（非阻塞；队列满按 §5.4 处理）→ serve 返回，readLoop 释放锁
[策略执行] handler goroutine（不持 c.mu）执行策略 → 得到 continuation → 构造 Reply(回带原 TID)
[回写]     handler goroutine 取 c.mu → sendReply（要求持锁：queueSpaceLocked/queueBody）→ 释放锁
[继续]     LO 收到 Reply 继续加载；原 Call 的 reply 经 deliver 唤醒等待方
[清理]     任务结束（成功/失败/取消/超时）→ conn.Unexport(OID) → handler 释放
```

要点：
1. `Call` 在等待 reply 期间**不持锁**（conn.go:172），这是持锁回写不与正向调用互相阻塞的前提。
2. 死锁边界：`serve()` 在持锁上下文中**只做解码+入队**，绝不执行策略；handler goroutine 执行策略时**禁止调用 `Conn.Call`** 或任何需 `c.mu` 的操作。
3. 回复必须回带原请求 TID（`readRequest` 已解析，`Reply` 结构已具备）；writer 的 OID/Type/TID 缓存由 `c.mu` 串行化，`sendReply` 与 `Call`/`Release` 在锁上互斥。
4. MUSTREPLY 语义（请求必须收到回复，否则 LO 挂起）按官方 `binaryurp` 明确，不得猜测。

### 2.4 文件结构

标记：`＋新增` `～修改` `×删除/迁出`。

```
internal/urp/
  conn.go            ～ 加 exported 表、Export/Unexport、serve 分派、锁时序注释
  reader.go          ～ readRequestArgs 改为按 Method 表解码入参
  export.go          ＋ ExportedObject 接口、OID 命名空间、入站调用/回复类型
  message.go         ～ 视实测扩展 Reply/FunctionID（定义已在 48–54 / 7–13 行）
internal/uno/
  interfaces.go      ～ 在 NewConn 前注册交互类型清单
internal/interaction/ ＋
  handler.go         ＋ 导出对象实现、请求→事件翻译、生命周期
  types.go           ＋ 交互类型清单（引用 urp/uno 类型描述）
  policy.go          ＋ ObserveHandler / AbortAllHandler / PasswordAwareHandler
  probe.go           ＋ CFB 流名探测 + ODF zip manifest 兜底（FR-26.4，数据待实测）
  *_test.go          ＋
internal/engine/
  sniff.go           × 删除 OLE2 分支；zip 逻辑迁 interaction/probe.go；sentinel 迁 errors.go（Q4）
  task.go            ～ load 失败改用交互证据；按证据构造 chainedError
  errors.go          ～ codeOf 优先级修复；新增 CodeWrongPassword/ErrWrongPassword/errEncryptedEvidence
  {sniff,task,errors,password}_test.go ～ 对应用例调整
errors.go（根包）      ～ 新增 ErrWrongPassword/WRONG_PASSWORD；改 mapConverterError/converterCode
cmd/lo-convert/
  {convert,batch,main}.go ～ 新参数、差异化输出、帮助文本（Exit Codes 转换相关保持 0/1/2/3；后续补记：health 不健康→4，help 已同步）
docs/                 ～ PRD-002 §7.1 文档同步清单（逐项见 §10.2 W9：sdk-guide / decisions / README / protocol / deployment / compatibility + 文档体系衔接）
docs/spec/spec-005-m6-interaction-handler.md ＋ 本文件
```

## 3. 数据模型

本模块无数据库/持久化存储；"数据模型"指内存对象结构与错误码枚举。

### 3.1 存储结构变化

不适用（无表、字段、索引变更）。所有新增状态均为连接/任务作用域的内存对象，随 `Conn`/任务销毁而释放（见 §3.4、§5.3）。

### 3.2 实体定义

**公共 API（根包 `loconvert`）**：

| 实体 | 字段/签名（设计意图，最终以实施定稿） | 约束 |
| --- | --- | --- |
| `InteractionEvent` | `Type string`（如 `com.sun.star.task.DocumentPasswordRequest`）、`Document string`、`Mode string`（PASSWORD_ENTER / PASSWORD_REENTER 等） | **不含密码字段**；字段为值类型、可安全跨 goroutine 传递 |
| `InteractionResponse` | 表达 continuation 选择（如 Approve / Disapprove / Abort / Retry / Password）；提供便捷构造器 | 须能表达"未处理→交引擎默认策略"（对应 PRD `Handle` 返回 Abort 的语义） |
| `InteractionHandler` | `Handle(ctx context.Context, ev InteractionEvent) InteractionResponse` | 小接口；不暴露 `urp`/`uno` 内部类型；回调执行计入任务 deadline |

**内部实体（非公共）**：

| 实体 | 位置 | 说明 |
| --- | --- | --- |
| `ExportedObject` 接口 | `internal/urp/export.go` | 入站调用→回复；含 `queryInterface`/`release` 按 UNO 语义响应；`urp` 只依赖此接口 |
| `Conn.exported` | `internal/urp/conn.go` | `map[string]ExportedObject`，受 `c.mu` 保护；OID 独立命名空间（前缀+UUID）避免与 LO OID 冲突 |
| `IncomingCall` / `Reply` | `internal/urp/export.go` / `message.go` | 承载 TID、OID、Iface、FunctionID、解码后入参与返回值；`Reply` 已存在（message.go:48–54） |
| 交互类型清单 | `internal/interaction/types.go` | 首期四类（下表），登记 canonical UNO 名、字段顺序、FunctionID；经 `Registry.Register` 注册，支持递归成员类型 |
| `errEncryptedEvidence` | `internal/engine/errors.go` | 单一 sentinel（原 `sniff.go:22` 迁入），语义泛化为"确认的加密证据"；**非导出**（小写），勿误写为 `ErrEncryptedEvidence` |
| 交互证据枚举 `InteractionEvidence` | `internal/interaction` | 三态：`EvidenceNone`（未收到密码请求）/ `EvidenceEncrypted`（收到密码请求但未应答或无密码 → 加密）/ `EvidenceWrongPassword`（重输模式 `PASSWORD_REENTER` 或已提供密码仍被拒 → 密码错误）。由 `interaction` 返回，`engine` 据此分类。**布尔证据无法区分后两态**，故定为枚举（关联 Q4 / §5.1(2)）。`PASSWORD_REENTER` 语义见 `interfaces.go:101-119`（`PasswordRequestMode`）|

**首期交互类型清单（FR-22，字段/FunctionID 须实测确认后登记）**：

| 类别 | 类型 |
| --- | --- |
| 密码族 | `DocumentPasswordRequest` / `DocumentPasswordRequest2` / `DocumentMSPasswordRequest` / `DocumentMSPasswordRequest2` / `PasswordRequest` |
| 宏确认 | `DocumentMacroConfirmationRequest` |
| 通用错误 | `ErrorCodeRequest` / `ErrorCodeRequest2` / `InteractiveAugmentedIOException` |
| 核心接口 | `XInteractionRequest` / `XInteractionHandler` / `XInteractionContinuation` 及 `XInteractionApprove` / `XInteractionDisapprove` / `XInteractionAbort` / `XInteractionRetry` |

**注册现状（对照源码修正，审查发现 I4）**：`PasswordRequest` 系列异常类型**已在** `interfaces.go:366-372` 注册（`PasswordRequestMode`、`ClassifiedInteractionRequest`、`PasswordRequest`、`DocumentPasswordRequest(2)`、`DocumentMSPasswordRequest(2)`）；真正待新增的是 `XInteraction*` 系列接口及其方法、`ErrorCodeRequest(2)`、`DocumentMacroConfirmationRequest` 等类型描述。清单列出的是"首期需覆盖"全集，实施时按已注册/待新增分别处理，避免重复注册。

`Registry` 只注册 `Type`（type.go:127-138），`Method` 目前为硬编码全局变量（message.go:58-89、interfaces.go:328-333）；而 reply 编码依赖 `Reply.Method`（writer.go:169/173）。故入参解码的 Method 表机制须明确（审查发现 I5）：`readRequestArgs` 按 `Iface`+FunctionID 定位 `Method` 时，数据来源、归属与注册时机须在 M6a 定义，并与类型注册同样在 `NewConn` 前就绪；具体方案列入 §11.1。

`getRequest()` 返回的 `any` 须能解出具体异常类型；`getContinuations()` 返回的序列须可枚举类型。未知请求类型降级为"未处理"，不得 panic（AC-033）。

### 3.3 数据关系

- 一个 `Conn` 持有 0..N 个导出对象（`exported`）；每个导出对象属于且仅属于一个转换任务。
- 一个 `interaction` handler 实例对应一个任务、一个 OID；任务结束即 Unexport 并释放，无跨任务共享可变状态。
- 每个 incoming 请求以 TID 关联 Reply；continuation 序列决定 `InteractionResponse` 的取值域。
- 类型关系由 `urp`/`uno` 的 `Registry` 单一持有；`interaction` 仅引用，不复制定义。所有交互类型在 `NewConn` 前一次性注册完毕（FR-22 / AC-033）。

### 3.4 迁移方案

无数据迁移。兼容性迁移要点：

- **类型注册时机**：新增类型必须加入 `internal/uno/interfaces.go` 的注册清单（在 `NewConn` 之前），不得在连接建立后动态追加；否则触发 `Registry` 无锁 `Lookup` 的 data race（AC-032）。"可扩展性"的可验证含义 = 在清单增补描述即可、不改 `urp` 解码代码（AC-039）。
- **错误码扩展**：21→22 公共码，既有常量值不变；按 §4.4 与 PRD-002 §7.1 同步 SDK 文档、CLI 帮助与测试。
- **旧路径回归**：零导出对象 / 未注入策略时行为与 v1.0 完全一致（AC-036）。

## 4. 接口与交互契约

### 4.1 接口清单

| 接口或操作 | 类型 | 职责 | 调用方 | 输入 | 输出 |
| --- | --- | --- | --- | --- | --- |
| `Handle(ctx, ev)` | 公共 Go 接口方法 | 对交互事件做程序化应答 | SDK 用户实现；engine 调用 | `InteractionEvent` | `InteractionResponse` |
| `WithInteractionHandler(h)` | Config 级 Go 方法 | 设置进程默认策略 | SDK 用户 | `InteractionHandler` | Config |
| `Request.Options["interactionHandler"]` | 请求级 option | 覆盖 Config 级，提供每任务实例 | SDK 用户 | `any`（断言 `InteractionHandler`） | — |
| `ObserveHandler` / `AbortAllHandler` / `PasswordAwareHandler` | 内置公共类型 | 观察记录 / 默认拒绝 / 结合密码与重输模式判错 | SDK/CLI | 同上接口 | 同上 |
| `Conn.Export(obj)` / `Unexport(oid)` | 内部 Go 方法 | 注册/注销导出对象 | interaction / engine | `ExportedObject` / oid | oid / error |
| `--interaction-policy` | CLI flag（convert/batch） | 选择内置策略 | CLI 用户 | `observe|abort|password`（默认 `password`） | — |
| `--interaction-log <file>` | CLI flag（可选） | 写观察事件（脱敏） | CLI 用户 | 文件路径 | — |
| 公共码 `WRONG_PASSWORD` | 错误码 | 区分"密码错误" | SDK/CLI | — | `ErrWrongPassword` |

CLI 参数落地位置：`newConvertFlagSet`/`newBatchFlagSet` 的 `StringVar`（convert.go:59/batch.go:61）、子命令帮助文本（`convert.go:30-46`、`batch.go:30-46`，为 const raw string 而非函数）、`main.go` 全局 usage 函数（:150–199，Exit Codes 在 :197）三处同步；退出码说明在 0/1/2/3 前提下补一行文本类别区分（Q2；后续补记：`health` 不健康码改为 4，help 文本已同步）。新参数与既有 `--passwords`/`--password-file` 协同（batch 按文件顺序一一对应，见 batch.go:252–306）。

### 4.2 输入与输出

- `InteractionEvent`：结构化、只含类型/文档标识/模式，**无密码字段**；`Document` 取 LO 提供值，缺失时为空。
- `InteractionResponse`：以 continuation 表达应答；提供"未处理"取值交引擎默认策略；不暴露 `urp` 内部类型。
- CLI 输出：成功输出格式不变（向后兼容）。失败时 stderr 输出公共错误码文本 + 错误说明（脱敏）；退出码见 §4.3。
- 策略回调执行时间计入任务 deadline；超时按 A9 三层超时语义处理（§5.4 / §6.2）。

### 4.3 错误契约

| 场景 | 引擎 Code / 哨兵 | 公共码（stderr 文本） | CLI 退出码 |
| --- | --- | --- | --- |
| 密码错误（重输/被拒） | `CodeWrongPassword` / `ErrWrongPassword` | `WRONG_PASSWORD` | `exitFailed=2` |
| 加密无密码 | `CodeEncryptedDocument` / `ErrEncryptedDocument` | `DOCUMENT_LOAD_FAILED` | `exitFailed=2` |
| 普通损坏 / 加载失败 | `CodeIO` / `ErrIO` | `DOCUMENT_LOAD_FAILED` | `exitFailed=2` |
| 参数/配置错误 | `CodeInvalidRequest` 等 | `INVALID_CONFIG` 等 | `exitUsage=1`（既有语义） |

映射链路：`engine.Error` → `mapConverterError`（根 errors.go:86）→ `converterCode`（:96）→ 公共 `ErrorCode`。`CodeEncryptedDocument` 与 `CodeIO(load)` 均映射到 `ErrDocumentLoad`（DOCUMENT_LOAD_FAILED）；新增 `CodeWrongPassword` 映射到 `ErrWrongPassword`（WRONG_PASSWORD）。

### 4.4 兼容性变化

- 公共 API 向后兼容：`Request`/`Result`/`Config` 零改动即可编译运行；零注入策略时行为与 v1.0 一致（AC-036）。
- 唯一公共扩展：新增 `WRONG_PASSWORD`（21→22）；既有 21 码字符串值与含义不变。
- 显式偏离登记：新增 Code/哨兵偏离 A13「1 Code ↔ 1 公共码」1:1 契约与 §6.10「不新增 Code/哨兵」；交付时按 PRD-002 §7.1 更新 `decisions-and-open-questions.md`（§6.5/§6.10 + §4 变更记录）与 `sdk-guide.md` §5/§9。
- CLI 退出码 0/1/2/3 不变；仅补充错误文本类别说明。（后续补记：`health` 不健康码改为 4，help 文本已同步；转换相关码不变。）

## 5. 业务逻辑

### 5.1 核心流程与算法

**(1) URP 双向回调**（时序见 §2.3）：关键顺序为"解码 → 入队 → 异步策略 → 持锁回写"。入参解码改造是可行性前置：`readRequestArgs` 对已知导出 OID 的 incoming 调用，按 `req.Iface` + `req.FunctionID` 查 `Method` 表逐参数解码；`FuncQueryInterface`/`FuncRelease` 按 UNO 语义处理，不误当业务方法；未知 FunctionID 返回错误而非 panic。

**(2) 密码分类（M6c 核心）**：

```
load 失败 → 判定是否为"模糊失败"（空引用 / load 阶段远程异常）
  ├─ 否（ctx 取消/超时、连接断开、EOF、net.OpError、已由 isPasswordRequest 识别的异常）
  │    → 走既有分类，不查交互证据
  └─ 是 → 查询本次 load 的交互证据（三态 InteractionEvidence）
         ├─ EvidenceWrongPassword（重输模式/已给密码仍被拒） → CodeWrongPassword / WRONG_PASSWORD
         ├─ EvidenceEncrypted（收到密码请求但未应答/无密码） → CodeEncryptedDocument / DOCUMENT_LOAD_FAILED
         ├─ EvidenceNone 且兜底探测确认加密（EncryptionInfo/EncryptedPackage） → CodeEncryptedDocument / DOCUMENT_LOAD_FAILED
         └─ EvidenceNone 且兜底探测无证据 → CodeIO / DOCUMENT_LOAD_FAILED
```

- `task.go:159–161` 现为"失败即嗅探"；改为"模糊失败才取交互证据"，并仅据证据构造 `chainedError{sentinel: errEncryptedEvidence, cause: err}`（`EvidenceWrongPassword` 用 `ErrWrongPassword` sentinel，其余用 `errEncryptedEvidence`）。
- `errEncryptedEvidence` 语义泛化：既代表"交互通道确认加密"，也代表"兜底探测确认加密"（§6.3）。兜底探测仅在交互通道不可用/降级时启用（§6.3），不参与正常三态判定。

**(3) R2 修复（分两层，注意与 PRD 措辞的偏离）**：

PRD FR-26 第 2 点要求"把 `context.*` / 连接类 / `OpLoad && ErrLoadAborted` 规则提到 `errEncryptedEvidence` 之前"。**其中 `ErrLoadAborted` 一项不可照搬**——实测 `internal/engine/password_test.go:64-75` 与 `errors_test.go:59-63` 表明：带证据的 null load 其 `cause` 正是 `uno.ErrLoadAborted`（另加 IllegalArgumentException），若把它提前，该组合会先命中 `op==OpLoad && ErrLoadAborted → CodeIO`，使 `errors_test.go:59-63` 与 `password_test.go:70` 立即失败，AC-038"加密分类仍正确"不成立。正确拆分为两层：

- **主修复（task.go，证据采集门控）**：`task.go:152-161` 现对所有 `err != nil` 无条件 `sniffEncryptedEvidence`，这才是 R2 根因——超时/连接故障若发生在加密容器源文件上会被误包证据。改为 §5.1(2) 的"仅模糊失败取证据，显式排除 ctx 取消/超时、连接断开、EOF、`net.OpError`、已被 `isPasswordRequest` 识别的异常"。从源头杜绝故障被标为加密，故障 Worker 不再错误回池（FR-08）。
- **纵深防御（codeOf，顺序微调）**：仅把 `context.DeadlineExceeded/Canceled`（errors.go:154）、连接类（`worker.ErrClosed`:156、`urp.ErrClosed`:160、`DisposedException`:164、`net.OpError`:174、`io.EOF`:178）提前到 `errEncryptedEvidence` case（150–151）之前；**保留 `op==OpLoad && ErrLoadAborted`（152–153）在证据 case 之后**。若 cs 证据已改为三态枚举（§3.2），则 `errEncryptedEvidence` case 需扩展为按证据分派：`EvidenceWrongPassword → CodeWrongPassword`、`EvidenceEncrypted → CodeEncryptedDocument`，并保留 `ErrLoadAborted` 在其后。

修复后不变量（既有测试须保持通过）：裸 `uno.ErrLoadAborted` → CodeIO；`chainedError{errEncryptedEvidence, ErrLoadAborted}` → CodeEncryptedDocument；ctx/连接类 + 证据（若同时出现）→ 各自超时/连接码（AC-038）。**此为对 PRD FR-26 措辞的有依据偏离，交付时按 PRD-002 §7.1 登记。**

**(4) CFB 兜底探测（FR-26.4，须先实现+实测）**：交互通道不可用时，读取 CFB 目录流名，匹配 UTF-16LE 的 `EncryptionInfo`/`EncryptedPackage` 目录项判断加密，替代 8 字节 magic。**禁止引用会话内临时实验数据**（"8472 B/次、≤8 KiB"）；须以正式基准实测并写入报告后方可作为验收依据（§8.1 / §11.1）。

### 5.2 校验规则

- 导出 OID 使用独立命名空间（前缀+UUID），须验证与 LO 端 OID 不冲突。
- 回调入参做边界校验（长度、类型、字段数），恶意/畸形请求不得 panic 或越权调用（§7.2）。
- 未知交互请求类型：降级为"未处理"，交引擎默认策略；记录可观测事件，不得 panic（AC-033）。
- 首期覆盖范围外类型（网络认证/证书/覆盖确认等）：按未处理降级（PRD §1.4）。

### 5.3 状态与生命周期

| 阶段 | 操作 | 守卫/约束 |
| --- | --- | --- |
| 创建 | 每任务新建 handler，`conn.Export` 分配 OID | 实例隔离，无包级可变全局状态（FR-02 延续） |
| 在途 | handler goroutine 执行策略 | 禁止 `Conn.Call`；回调级超时/取消受控（§5.4） |
| 清理 | 任务结束（成功/失败/取消/超时）Unexport 并释放 | 纳入现有 defer 清理链（FR-05）；须在 `Conn.Close()`/重连前完成（R7） |

R7（重连/Close 与 OID）：`worker/health.go:reconnect`（125–215）会新建 Conn 并 `old.Close()`。规定在重连/Close 前完成本 Conn 所有 handler 的 Unexport，确保无在途回调打到新 Conn 的 `serve()` 报 "no exported object"（纳入 AC-032/038）。

### 5.4 边缘情况

| 场景 | 处理规则 |
| --- | --- |
| 入站任务队列满（handler 专属 goroutine） | 非阻塞入队；丢弃并尝试回 `Abort` Reply，**不 panic 不挂起**；事件计数入指标（AC-032）。此队列容量须在 M6a 定义（与出站写队列区分，见 §8.2）|
| 出站写队列满（`Conn.queue`，`ErrQueueFull`） | `sendReply` 经 `queueSpaceLocked`（conn.go:424）在写队列满时返回 `ErrQueueFull`——**此时连 `Abort` Reply 也写不出**，MUSTREPLY 请求会使 LO 挂起。故回写失败须有退避重试或触发 §6.3 降级/连接摘除，不可静默丢弃；该场景纳入 AC-032 队列溢出压测 |
| 回调级超时/看门狗（R5） | 单回调超阈值回 `Abort` 并终止 LO 加载；计入 A9 三层超时，对外 `CONVERSION_TIMEOUT`；明确对 `StatusUnknown`/Worker 摘除的影响 |
| ctx 取消与在途回调竞态 | 取消时回 `Abort`、Unexport、终止加载；避免 LO 继续加载已取消文档或挂起至连接超时 |
| 重连/Close 时有在途回调 | 按 §5.3 R7：先 Unexport 完毕再切换 Conn |
| 策略实现 panic | 不击穿 worker：按 FR-08 失败闭环分类处理并记录；该 Worker 回池或摘除遵循现有规则 |
| 未知类型 / 范围外类型 | 降级"未处理"，默认策略处理；不 panic |
| 交互通道协商失败 / 回调无响应 / PROTOCOL 错误 | 触发降级路径（§6.3） |
| 26.2.x | ~~维持未验证标注，不宣称兼容~~ → **状态注记（2026-12-11）**：26.2.7.2 已在 CI 实测通过并升级为硬门禁 |

## 6. 错误处理

### 6.1 错误分类

| 错误码或类型 | 传播方式 | 触发条件 | 用户可见结果 |
| --- | --- | --- | --- |
| `CodeWrongPassword` / `ErrWrongPassword` | engine→根包→公共码 | 密码重输被拒 / LO 明确报密码错误 | `WRONG_PASSWORD`，退出码 2 |
| `CodeEncryptedDocument` / `ErrEncryptedDocument` | 同上 | null load + 证据"加密/无密码" | `DOCUMENT_LOAD_FAILED`，退出码 2 |
| `CodeIO` / `ErrIO` | 同上 | 损坏文件 / 裸 `ErrLoadAborted` / 无证据模糊失败 | `DOCUMENT_LOAD_FAILED`，退出码 2 |
| `CodeTimeout` / `ErrTimeout` | 同上 | ctx / 三层超时（修复后优先于证据判定） | `CONVERSION_TIMEOUT` |
| 连接类 Code | 同上 | 断链 / EOF / OpError（修复后优先于证据判定） | 对应连接类公共码 |
| 未知交互类型 | 降级为"未处理" | 收到未注册/范围外请求 | 默认策略处理，不 panic |

代码落点：新增 `CodeWrongPassword`/`ErrWrongPassword` 于 `internal/engine/errors.go`；新增公共 `ErrWrongPassword`/`WRONG_PASSWORD` 与 `converterCode`/`mapConverterError` 映射于根 `errors.go`；同步 `errors_test.go`（`TestErrorSentinelsOnePerCode` 需登记 1:1 契约偏离）与 CLI 帮助文本。

### 6.2 重试与恢复

- 不引入任务级重试（FR-13 延期）。
- FR-08 失败闭环：请求级失败（密码/格式/IO/输出校验）Worker 立即回池；协议/连接/超时/清理失败才摘除。R2 修复保证"超时/连接故障"不再被误标为加密，避免故障 Worker 被错误复用（AC-038）。
- 回调级恢复：超时/取消回 `Abort` 并终止加载，Unexport 释放（§5.4）。

### 6.3 依赖失败与降级

- 降级触发条件（须在 SPEC 实施时定稿阈值并实测）：导出 handler 失败 / 首个回调在阈值时间内无响应 / 收到 `PROTOCOL` 类错误。
- 降级路径：切到 CFB 流名探测兜底（`interaction/probe.go`），转换不整体失败；"损坏 `.doc` 不误判为加密"仍成立（AC-038 / AC-040）。
- 兜底实现与数据须按 FR-26.4 实测后回填，触发条件与结果写入报告；旧 Runtime 兼容版本区间实测后写入 `docs/compatibility.md`（R4）。**状态注记（2026-12-11）**：R4 已收口为范围外声明——24.x/25.x 不在支持矩阵内，不承诺导出对象协商，也不承诺降级兜底可用。

## 7. 安全设计

### 7.1 身份与权限

库内部能力，无外部身份/权限模型；不适用传统鉴权。导出对象仅在单一 `Conn` 内可见，OID 独立命名空间防止跨连接误用（§5.2）。

### 7.2 输入安全

回调入参（来自 LO 的 incoming 请求）做长度/类型/字段数边界校验；畸形请求不得 panic 或越权调用；未知 FunctionID/类型走降级而非崩溃（AC-033）。

### 7.3 数据保护

密码及认证凭据不得出现在日志、指标、`InteractionEvent` 或错误字符串中，延续 `describeLoadProperties` 的 `***` 脱敏做法；`--interaction-log` 写入前脱敏。headless 不弹窗/不等待人工输入约束保持（FR-03/FR-12、D15/D17）。

## 8. 性能设计

### 8.1 负载与目标

| 指标 | 目标 | 口径与来源 |
| --- | --- | --- |
| 回调延迟 | readLoop 收完整请求 → reply 入队 p99 < 10 ms | 本地回环；`time.Since` 埋点，不含 LO 加载时间（PRD §5.1） |
| 每任务 handler 开销 | heap alloc ≤ 16 KiB | 非 RSS；go benchmark `ReportAllocs` |
| 无交互请求时劣化 | 相对 v1.0 < 2% | 在 M6 基准报告与既有基准对比验证 |
| 导出对象表 | 按并发 Worker 数线性增长且有上界 | — |
| CFB 兜底内存上界 | 须按 FR-26.4 实测后回填 | 不得引用会话实验数字 |

上述指标无现成埋点，须在 M6 实现时新增计时并在基准报告中给出测量方法。

### 8.2 实现策略

异步入队解耦 readLoop，避免持锁阻塞；handler 专属 goroutine 使每任务策略执行互不干扰；零交互请求时走原路径， overhead 限于导出对象表查找。**两个队列须区分**（审查发现 I2）：①出站写队列 `Conn.queue`，已有上界 `maxQueueLen`（conn.go:424），由 `sendReply`/`sendRequest` 共用；②入站回调任务队列（handler 专属 goroutine 的 channel），为本能力新增、容量需在 M6a 定义（按并发 Worker 数有界）。两者溢出策略不同，见 §5.4；不得用 `maxQueueLen` 论证入站队列上界。

### 8.3 数据访问

不适用（无数据库/查询）。状态访问为受 `c.mu` 保护的 map 读写，遵循现有串行化模型。

## 9. 测试与验证

### 9.1 单元测试

- `reader.readRequestArgs`：按 Method 表解码各类型入参；协议属性协商二次分发；未知 FunctionID 返回错误不 panic。
- 类型解码（每个 FR-22 类型独立用例）：类型名、字段、continuation 序列与官方 IDL 一致；未知类型降级不 panic；全部类型在 `NewConn` 前注册。
- `codeOf` 分类表：超时/连接类优先于 `errEncryptedEvidence`；带证据 null load → CodeEncryptedDocument；新增 `WRONG_PASSWORD` 映射；`TestErrorSentinelsOnePerCode` 登记 1:1 偏离。
- 内置策略：`ObserveHandler`/`AbortAllHandler`/`PasswordAwareHandler`（含重输模式判错）行为；脱敏断言。

### 9.2 集成测试

| 场景 | 方法 | 验收 |
| --- | --- | --- |
| URP 导出对象往返 | 真实 LO（独立 profile/端口 2002），客户端导出测试对象，LO 反向调用；对比 JODConverter 密码场景；wire capture 留档 | 收到调用、正确回复，continuation 选择与加载结果与基准一致（AC-031） |
| 三类解码 | 加密文档 / 含宏文档 / 触发 `ErrorCodeRequest` 的损坏文档各一 | ObserveHandler 采集结果与官方 IDL 一致（AC-033） |
| SDK 策略注入 | 注入自定义 handler 转换含密码/宏文档；另跑既有无密码用例集回归 | 事件/应答正确；`Result.Code`/输出字节/错误文本与 v1.0 基线一致（AC-036） |
| CLI 差异化 | 真实 LO 分别转「加密无密码/密码错误/损坏文件」 | 文本区分 `WRONG_PASSWORD`/`DOCUMENT_LOAD_FAILED`；`--interaction-policy`/`--interaction-log` 生效；脱敏（AC-037） |
| 误判消除 | legacy `.doc` 损坏 + 超时/连接中断 + 加密 ODT/OOXML 回归 | 损坏 `.doc` 返回 IO；超时/连接不标加密且故障 Worker 摘除；加密分类仍正确（AC-038） |
| 降级路径 | 人为令通道不可用（协商失败/无响应/PROTOCOL 错误） | 自动降级兜底、转换不整体失败、不误判；触发与结果写入报告（AC-040） |

### 9.3 异常与边界测试

并发 N 任务同时触发回调 + 队列溢出/高并发（含看门狗超时 + goroutine profile）；在途回调遇 ctx 取消/超时；重连/Close 与在途回调竞态；策略 panic 不击穿 worker；未知/范围外类型降级；零导出对象零回归。验证 0 data race、无死锁、队列满不 panic 不挂起（AC-032）。

### 9.4 需求与决策验证映射

| 来源引用 | 验收标准或约束 | 验证方式 | 预期结果 | 确认状态 |
| --- | --- | --- | --- | --- |
| AC-031 / FR-21 | 导出对象往返与基准一致 | 真实 LO 集成 + wire capture 对比 | 调用/回复正确、结果与 JODConverter 一致 | 待确认（spike 前置） |
| AC-032 / FR-21 | 线程安全与队列边界 | `make race` + 并发压测 + 看门狗 + profile | 0 race、无死锁、队列满不挂起 | 待确认 |
| AC-033 / FR-22 | 类型正确解码 | 三类文档 + 逐类型解码测试 | IDL 一致、未知降级不 panic | 待确认（数值待实测） |
| AC-034 / FR-23 | 分层与隔离 | 代码审查 + 并发转换 | 单向依赖、每任务独立、Unexport 无残留 | 待确认 |
| AC-035 / G5 | 质量门 | `make check` + `make cover` + `make cross` | 0 issues、覆盖 ≥85%（**除 `examples/`**）、纯 Go、六平台通过 | 待确认 |
| AC-036 / FR-24 / Q1 | SDK 可编程策略 + 向后兼容 | 注入用例 + 既有用例集回归 | 事件/应答正确、基线一致、不死锁 | 待确认 |
| AC-037 / FR-25 / Q2 | CLI 差异化输出 | 真实 LO 三类失败 | 文本区分、参数生效、脱敏 | 待确认 |
| AC-038 / FR-26 / R2 | 误判消除 + 优先级修复 | 损坏/超时/断链/加密回归 | 分类正确、故障 Worker 摘除、21 码不变 | 待确认。**状态注记（2026-12-11）**：公共码现为 **22 个**（M6c 新增 `WRONG_PASSWORD`），既有 21 码的字符串值与 `errors.Is` 语义不变 |
| AC-039 / FR-22 | 类型可扩展性 | 增补一类描述，不改 urp 解码 | 新类型可解码派发、`make check` 通过 | 待确认 |
| AC-040 / FR-26.4 | 降级路径可用 | 人为令通道不可用 | 兜底生效、不整体失败、不误判 | ~~待确认（兜底待实测）~~ → **状态注记（2026-12-11）：通过（范围外版本不承诺）**。兜底已在 26.8.3.1 / 26.2.7.2 实测；R4 固化为「24.x/25.x 不在支持矩阵内，不承诺导出对象协商，也不承诺降级兜底可用」 |

保留 PRD 全部 AC 标准；涉及协议数值与兜底数据的项标注"待确认"，其前置实测列入 §11.1。

## 10. 实施计划

### 10.1 阶段与依赖

```
[前置] spike：验证 LO 可稳定回调 Go 导出对象；wire capture + 官方 binaryurp/IDL 推导 FunctionID 与字段顺序
   ↓
M6a（FR-21 + FR-22）：urp 双向基础设施 + 类型模型   → AC-031/032/033/039
   ↓
M6b（FR-23 + FR-24 + FR-25）：interaction 模块 + SDK API + CLI → AC-034/035/036/037
   ↓
M6c（FR-26）：密码误判修复 + codeOf 优先级 + 兜底探测 → AC-038/040
```

阶段三不得先于一、二开始；每阶段独立可验证、可回滚；M6a/M6b 完成时既有转换行为零回归。

### 10.2 工作项映射

| 工作项 | SPEC 章节 | 优先级 | 依赖 |
| --- | --- | --- | --- |
| W0：协议 spike + wire capture + FunctionID/字段推导 | §2.3、§11.1 | 高（门禁） | — |
| W1：`ExportedObject` 接口 + `Conn.exported`/Export/Unexport/serve 分派 | §2.2、§5.1 | 高 | W0 |
| W2：`readRequestArgs` 按 Method 表解码改造 | §5.1 | 高 | W0 |
| W3：交互类型清单 + 注册（FR-22） | §3.2、§3.4 | 高 | W0、W2 |
| W4：`internal/interaction` handler + 策略 + 生命周期 | §2.2、§5.3 | 高 | W1~W3 |
| W5：SDK 注入 API + 内置策略 | §4.1、§4.2 | 高 | W4 |
| W6：CLI 参数 + 差异化输出 + 帮助文本 | §4.1、§4.3 | 高 | W5 |
| W7：任务/错误分类改用三态交互证据 + R2 两层修复（含测试不变量保真，§5.1(2)(3)） | §5.1、§6.1 | 高 | W4~W6 |
| W8：CFB 兜底探测 + 实测 + 报告 | §6.3、§8.1 | 中 | W7 |
| W9：文档同步（PRD-002 §7.1 逐项）+ 质量门 | §9.4 | 高 | W1~W8 |

**W9 文档同步逐项清单（源自 PRD-002 §7.1，交付时必改）**：

1. `docs/sdk-guide.md` §5 错误码表新增 `WRONG_PASSWORD`（21→22）、§9 删除"无交互密码/旧版 `.doc` 误判"对应限制条目。
2. `docs/decisions-and-open-questions.md` §6.5 / §6.10 更新偏差登记（显式记录对 A13 1:1 契约与"不新增 Code/哨兵"的偏离，含 §5.1(3) 对 FR-26 措辞的偏离）、§4 变更记录加一条。
3. `README.md` 已知限制条目、`docs/protocol.md`、`docs/deployment.md`、`docs/compatibility.md` §4 更新。
4. 文档体系衔接：`README.md` 文档索引、`docs/prd/prd-001-go-libreoffice-uno-urp-converter.md` 文档族导航表各加一行指向 PRD-002；主 PRD 里程碑表登记 M6（子阶段 M6a/M6b/M6c 命名规则：以里程碑 + 小写字母表示同一里程碑内顺序子阶段）。
5. 新增错误码同步 `internal/engine/errors.go`（`CodeWrongPassword`/`ErrWrongPassword`）、根 `errors.go`（`ErrWrongPassword` + `converterCode`/`mapConverterError` 映射）、`errors_test.go`（`TestErrorSentinelsOnePerCode` 登记 1:1 偏离）、CLI 帮助文本。

### 10.3 增量交付

每阶段以零回归为交付门槛：M6a/M6b 不注入策略/零导出对象时行为与 v1.0 一致；M6c 引入唯一公共码扩展。兜底探测（W8）数据已完成实测并进入验收口径；26.2.7.2 已升级为 v1.0 兼容下限硬门禁。发布动作（tag/push/Release）仍需维护者触发，不在本规格执行范围。

> **状态注记（2026-12-11）**：26.2.7.2 已实测并升级为硬门禁（§9.4 备注与 `docs/compatibility.md` §1.2）；W8 兜底数据已实测回填（`docs/reports/m6-interaction-report.md` §5/§6）。

## 11. 未决问题与风险

### 11.1 未决问题

| 问题或冲突 | 来源引用 | 影响章节 | 所需决策及阻塞影响 |
| --- | --- | --- | --- |
| FunctionID、字段顺序、wire 形态须以官方 `binaryurp`+IDL+wire capture 实测确认，禁止猜测 | FR-21 / R3 / H8 | §2.3、§3.2、§5.1 | 阻塞 M6a 定稿；须 W0 spike 完成后回填，回填前不得实现分派/解码 |
| MUSTREPLY 语义细节以官方源码为准 | FR-21 | §2.3、§5.4 | 阻塞 M6a 回写/超时策略定稿；已并入 W0 spike |
| Method 表的数据结构、归属与注册时机（现状 Method 为硬编码全局、只注册 Type）| FR-21 / FR-22 | §3.2、§5.1 | 阻塞入参解码改造（W2）；M6a 定义，与类型注册同时就绪 |
| 入站回调任务队列的容量与溢出策略（区别于出站 `Conn.queue`）| FR-21 / AC-032 | §5.4、§8.2 | 阻塞 W4 并发隔离定稿；M6a 定义 |
| CFB 流名探测兜底的内存上界、耗时与降级阈值须实测 | FR-26.4 / R4 / §5.1、§8.1 | §6.3、§8.1、§9.2 | 阻塞 AC-040 验收口径；禁止引用会话实验数据 |
| 旧 Runtime 不支持导出对象协商的版本区间 | FR-26.4 / R4 / §5.3 | §6.3 | ~~实测后写入 `compatibility.md`；区间未定前不宣称兼容~~ → **状态注记（2026-12-11）：已收口为范围外声明**——24.x / 25.x 不在支持矩阵内，**不承诺**导出对象协商，也**不承诺**降级兜底可用（沿用 PRD A3）；AC-040 状态为「通过（范围外版本不承诺）」，见 `docs/compatibility.md` §4 |
| 回调级超时阈值与 `StatusUnknown`/Worker 摘除的具体数值 | R5 | §5.4 | 实施时定稿并纳入 A9 三层超时语义 |
| 若要求"按退出码细分三类失败"而非仅文本 | Q2 / FR-25 | §4.3 | 本规格已定稿复用 exitFailed=2；若变更须新增退出码并同步帮助文本与 PRD-002 §7.1（后续补记：`health` 不健康码已改为 4，help 文本同步；转换退出码仍为 2） |

Q1~Q4 已由本规格定稿（见 §1.3），无需用户再决策。**上表事项的阻塞是分阶段的**：不阻塞 W0 启动与 M6a 框架搭建，但按门禁阻塞对应阶段交付——协议数值/MUSTREPLY/Method 表/入站队列须在 M6a 定稿前解决，CFB 兜底数据须在 AC-040 验收前实测回填。遇门禁项先完成对应 spike/实测再推进该阶段。

### 11.2 技术风险

| 风险 | 影响 | 缓解方式 |
| --- | --- | --- |
| R1 回调线程模型死锁 | 高——决定 FR-21 可行性 | 异步派发 + 持锁回写时序（§2.3）；spike 先验证；死锁点是回调内 `Conn.Call` 重入 `c.mu`，非 `sendReply` |
| R2 `codeOf` 优先级 | 中——故障 Worker 被错误复用 | §5.1(3) 调整顺序，AC-038 覆盖 |
| R3 FunctionID/字段需实测 | 中——协议不兼容 | 官方源码 + wire capture，逐类型解码测试 |
| R4 旧 Runtime 不支持协商 | 中——兼容范围 | ~~CFB 兜底（先实现+实测）+ 版本区间回填~~ → **状态注记（2026-12-11）**：已收口为范围外声明（24.x/25.x 不支持、不承诺），CFB 兜底保持降级定位不变 |
| R5 在途回调与超时/取消竞态 | 中——Status 与 Worker 摘除 | 回 `Abort` + 终止加载 + Unexport（§5.4） |
| R7 重连/Close 与导出表 | 中——旧 OID 打到新 Conn | 切换前完成 Unexport（§5.3） |
| R8 公共错误码契约扩展 | 中——对外 API 变更 | 21→22 显式偏离登记 + 全文档/测试同步（§4.4 / PRD-002 §7.1） |
| R6 短期产出比低 | 低——用户已知悉并接受 | 以完整能力模块为目标、不写临时补丁；CFB 流名探测仅作降级（§10.3）|
| 新增依赖/非纯 Go | 高——违反 AC-012 | OID UUID 用 `crypto/rand` 标准库；零新增第三方依赖；`make cross` 门禁 |

### 11.3 假设

- LO 能通过 UNO 回调稳定调用 Go 导出的 `XInteractionHandler`（R1 spike 待验证；若不成立，FR-21 整体受阻，需回到 PRD 方案 A 兜底路线）。
- JODConverter 可作为密码场景基准客户端且环境可获得（AC-031；若不可得，改用 wire capture + 官方 IDL 自证，标注基准缺失）。
- 官方 `binaryurp` 源码与 IDL 可获取以校验协议数值（H8 红线；若不可得，禁止猜测，升级为阻塞问题）。
- wire capture 可在本地回环完成（§9.2）；若不可得，相关 AC 标注"待确认"，不宣称通过。
- 测试沿用项目既有约定：独立 profile + 独立端口（2002~2010），破坏性重连/断链测试指向一次性实例、最后运行。
