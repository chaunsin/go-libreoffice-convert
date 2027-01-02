# 实现决策与待决问题记录

- 建立时间: 2026-11-15
- 用途: 记录按 `docs/prd/` 编写代码过程中做出的实现决策、以及需要用户拍板或尚不清晰的问题。
- 当前实现以 `AGENTS.md`、`docs/design.md` 和本文已定决策为准。PRD 保留需求基线，获批的修订见 D14、D15 及后续条目。
- 官方源码基线: `references/libreoffice/core` @ `34554daa75201720d66f503661ab6a6ea558eb73`（2026-11-08，master 浅克隆，仅本地参考，不提交）。
- 状态标记: `已定` = 已按下述方案实现；`待确认` = 需要用户确认；`待实测` = 需要真实 LibreOffice Runtime 验证（M0/M2）。

---

## 0. 当前状态

对外 Go API 由根包 `loconvert` 和 `transport/` 提供。UNO 客户端、线协议与类型系统分别归 `internal/uno`、`internal/urp`、`internal/unotype`。D15 取代 D1/Q2 的早期公开包布局，D20 补齐类型系统归属。

Q7 原按 D17 定案的「v1.0 会拒绝非零的任务级重试配置」已被 2026-12-12 首发范围（§6.30 / SPEC-006 §12）取代：任务重试已纳入 v1.0，默认关闭，现行 `Config.Retry.MaxAttempts` 取值 0–3（`options.go`）。Q12 的 `sal` 源码核验与 URL 解码回归测试已完成。

M0 于 2026-11-15 在真实 LibreOffice 上通过，并与官方 UNO 客户端交叉验证。近期记录索引：§6.26 审查修复与回归（2026-11-24 至 2026-11-25）、§6.27 LibreOffice 26.2.7.2 实测与 A3 EOL 门禁（2026-12-11）、§6.28 覆盖率门禁与 A4/A5/A2 拍板（2026-12-11）、§6.29 v1.0 发布就绪收口（2026-12-11）、§6.30 首次发布范围（2026-12-12）、§6.31 流式背压/重连窗口/错误分类（2026-12-13）、§6.32 纯 Go 检查简化（2026-12-15）、§6.33 二次复核修复（2026-12-15）、§6.34 CLI 更名与 GoReleaser 发布改造（2026-12-22）。

### Q1 [已解决] 本机 LibreOffice Runtime 与 M0 门槛

**解除经过**: 用户告知「本地我已经安装了 libreoffice 如果有需要可以使用」。实测版本
`LibreOffice 26.8.3.1 861effc5289d539f15c4c18d1ba8579ffd78728b`，正是 PRD A3 的 v1.0 主线版本 26.8.x。

**M0 测试环境**（由测试侧启动独立实例）

```bash
/Applications/LibreOffice.app/Contents/MacOS/soffice --headless --norestore --nodefault \
  --nofirststartwizard '-env:UserInstallation=file:///tmp/lo-go-sdk-m0-profile' \
  '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'
```

**M0 可自动化部分**:

```bash
LO_TEST_ENDPOINT=127.0.0.1:2002 go test ./internal/uno -run TestM0RealLibreOffice -v -count=1
```

M0 当时另有桌面实例在运行。复现使用独立 profile 和端口，测试仅操作自己启动的实例。

---

## 1. 已做出的实现决策

### D1 [已修订] 包布局：`uno` / `urp` 公开，`pool` / `stream` 内部

> D1 记录 M0 阶段的布局。现行布局由 D15 与 D20 定义，协议实现位于 `internal/`。

```
converter/            公共 SDK API（package converter）
uno/                  最小 UNO 客户端：接口注册表、远程对象、Any/异常语义（公开包）
urp/                  URP 协议：类型描述、编解码、缓存、消息、会话、握手（公开包）
internal/pool/        Worker 池 / 健康 / 重连（M3）
internal/stream/      数据通道 / 缓冲 / spill（M3）
cmd/loctl/       CLI（M3）
```

**原方案**: 全部放 `internal/`，由编译器强制「不对外暴露协议类型」的边界。
**修订（2026-11-15，用户答复 Q2「导出」）**: `uno` / `urp` 移出 `internal/`，成为可被外部 import 的公开包。
依赖方向 `converter → pool → uno → urp` 不变（H7），`pool` / `stream` 仍留在 `internal/`。

**历史偏差**。当时外部调用方可导入 `urp`、`uno`，这与原 `AGENTS.md` 的公共 API 约束及 PRD FR-01/H6 的协议边界冲突。D14 记录了过渡布局，D15 把协议包迁回 `internal/`，现行布局符合 FR-01/H6 的边界。

### D2 [已修订] UNO 类型描述归属 `urp` 层

`urp` 持有 `TypeClass` / `Type` / `Method` 等**线上编码所需**的类型描述与值编解码（对应官方 `binaryurp/source/marshal.cxx`、`unmarshal.cxx`）；`uno` 持有接口注册表（functionId 对照表）、远程对象生命周期与调用语义。
**理由**: PRD 分层是 `uno → urp` 单向依赖，若类型描述放 `uno` 会造成 `urp → uno` 反向依赖/循环。类型描述不含任何转换业务逻辑，符合 H7「URP 层不含转换业务逻辑」。

**修订（2026-11-23，见 D20）**: UNO 类型系统（`TypeClass` / `Type` / `Method` / `Any` / `Struct` / `Interface` / `Registry` 等）已抽离为独立底层包 `internal/unotype`，类型描述不再归属 `urp`。本条的「防循环」目标由独立底层包达成（`uno → urp → unotype` 单向无环）；原文保留为决策时基线，不改写历史。

### D3 [已定] 三类缓存严格对照官方实现，方向性分离

- 写侧（`writerstate.hxx`）：LRU `Cache<T>`，容量 256，`ignore = 0xFFFF`；命中移到队首并复用原索引，满时淘汰 LRU 并复用其索引（`cache.hxx:49-77`）。
- 读侧（`readerstate.hxx`）：定长数组 `[256]`，按索引直接写入/读取，不做 LRU。
- type / OID / TID 各一套，读写各自独立。

### D4 [已定] functionId 映射算法

按 `cppu/source/typelib/typelib.cxx:297-359`（`typelib_typedescription_initTables`）：遍历 `ppAllMembers`（基接口成员在前，自身成员按 IDL 声明顺序），`functionId = i + additionalOffset`，**读写属性额外占 1 槽**（getter/setter 映射到同一成员）。
`XInterface` 固定贡献 `queryInterface=0`、`acquire=1`（保留，不发送）、`release=2`（`specialfunctionids.hxx`）。
已核对：`XProtocolProperties` = `getProperties=3`、`requestChange=4`、`commitChange=5`，与 `specialfunctionids.hxx` 的 `REQUEST_CHANGE=4` / `COMMIT_CHANGE=5` 一致。

**本轮已落地的对照表**（`uno/interfaces.go`，由 `TestFunctionIDs` 按上述规则交叉校验）:

| 接口 | 成员 | functionId |
| --- | --- | --- |
| `XInterface` | `queryInterface` / `acquire`(保留) / `release` | 0 / 1 / 2 |
| `XComponentContext` | `getValueByName` / `getServiceManager` | 3 / 4 |
| `XMultiComponentFactory` | `createInstanceWithContext` / `createInstanceWithArgumentsAndContext` / `getAvailableServiceNames` | 3 / 4 / 5 |
| `XComponentLoader` | `loadComponentFromURL` | 3 |
| `XProtocolProperties` | `getProperties` / `requestChange` / `commitChange` | 3 / 4 / 5 |

**[已实测]** 上表中 M0 引导链实际用到的成员已对真实 LibreOffice 26.8.3.1 调用成功：
`queryInterface`(0)、`release`(2)、`getValueByName`(3)、`getServiceManager`(4)、
`createInstanceWithContext`(3)、`getAvailableServiceNames`(5)，以及协商用的 `requestChange`(4)/`commitChange`(5)。
`XComponentLoader.loadComponentFromURL`(3) 仅完成 `queryInterface` 取得接口，**尚未实际调用**（属 FR-03，M2 验证）。
`XStorable` / `XCloseable` / `XComponent` / `XTypeDetection` / `FilterFactory` 等 FR-03 起的接口本轮**不推导、不落地**，按同一规则补表后实测。

### D5 [已定] 握手与 CurrentContext 协商

按 `bridge.cxx` 的 `MODE_REQUESTED / REPLY_0 / REPLY_1 / REPLY_MINUS1 / WAIT / NORMAL` 状态机实现：双方各发 `requestChange(random int32)`，随机数大者获得 `commitChange` 权；相等则重新生成随机数重试。`commitChange` 携带 `sequence<ProtocolProperty>{Name:"CurrentContext"}`。协商成功后进入 CurrentContext 模式：除 `release` 与协议属性请求外，每个请求在参数前附带一个 `XCurrentContext` 接口值。
**v1.0 取舍**: Go 侧不导出任何 UNO 服务对象，CurrentContext 一律发送 **null 接口**（OID 空 → `cache::ignore`），对应 C++ 中 `current_context::get()` 为空的分支。LO 侧零落地流式所需的反向回调属 FR-18，v1.0 不做。

### D6 [已定] 测试分层与门控

- 单元测试：纯标准库 `testing`，不需要 LO，覆盖大端整数、压缩长度、UTF-8、Any、sequence、struct 继承、三类缓存、短/长头、异常回复、短读与畸形长度。
- 集成测试：`LO_TEST_ENDPOINT` 未设置时 `t.Skip`，并在测试名/文档中标注「需要真实 Runtime」。已落地为 `uno/integration_test.go` 的 `TestM0RealLibreOffice`：完整 FR-01 引导链 → 一次无参调用 `getAvailableServiceNames` → 干净关闭 → 关闭后调用返回 `urp.ErrClosed`。环境变量接受完整 UNO URL 或裸 `host:port`。
  **该测试通过不等于 M0 通过**：AC-001 还要求返回值与官方 SDK 客户端在同一 Runtime 上一致，并写入 M0 报告；测试把服务数量与关键服务名打进日志供人工比对。
- 官方 `binaryurp/qa/test-unmarshal.cxx` 的 2 条向量直接移植为 golden 测试（来源可追溯）。

### D7 [已定] 推进顺序遵守 M0 门槛

本轮只实现 `urp` + `uno`（M0/M1 范围）与其测试；**不实现** `converter.Convert` / `ConvertBatch` / 流式 / CLI 转换子命令。

**状态更新（2026-11-15）**: M0 门槛**已通过**（第 5 节），FR-03 起的否决范围解除。
本轮交付范围仍止于 M0/M1，是因为 M0 报告本身是 AC-001 的必需交付物，需先完成并留档。
FR-03 起的转换链路、池、流式、CLI 属 M2~M4，**尚未实现**，不是被门槛阻塞。

### D8 [已定] 连接并发模型：单互斥锁 + 独立写协程

`urp.Conn` 用一把 `sync.Mutex` 保护 writer、三类写侧缓存、`pending`（TID → 请求）与 `waiters`（TID → 回复通道）。
**编码与入队在锁内完成，真正的 socket 写由 `writeLoop` 在锁外执行**，队列用 `sync.Cond` 唤醒（`urp/conn.go:21-58`）。

**理由**: 读循环需要同一把锁来查 `pending` 并解码回复。若在持锁期间做阻塞式 socket 写，对端不收包就会把读循环一起卡死（自锁）。这与官方 `binaryurp` 把 Writer 独立成线程的切分一致。
**约束（后续修改必须遵守）**: 任何新增代码都不得在持有 `Conn.mu` 时执行阻塞 I/O。

### D9 [已定] 单个块体上限 64 MiB

`maxBlockSize = 64 << 20`（`urp/conn.go:17-19`）。线上格式允许 2^32-1 字节，但 v1.0 客户端只通过 URL 加载/导出文档，不传输文档字节流，不需要更大的块。超限即报错并关闭连接，避免按对端声明的长度直接分配内存。
**待确认点**: 若 FR-18（零落地流式）将来需要经 URP 传大字节序列，此上限需要重新评估。

### D10 [已定] TID 用 `crypto/rand.Text()` 生成

每次 `Call` / `Release` 生成一个随机 TID（`urp/conn.go:109,163`）。
**理由**: 标准库即可满足「同一连接内唯一、不可预测」；不引入第三方依赖（A5）。官方 `binaryurp` 用线程 ID 字符串，URP 只要求 TID 在连接内唯一，不规定格式。

### D11 [已定] ctx 取消后保留 `pending` 表项

`Call` 在 ctx 取消时只删除 `waiters[tid]`，**保留 `pending[tid]`**（`urp/conn.go:138-141`）。`pending` 由读循环在回复真正到达时删除（`urp/reader.go:224`）。
**理由**: 回复的解码需要原请求的方法签名（返回类型、out 参数、异常表）。若取消时就删掉 `pending`，迟到的回复会因「未知 TID」被判为协议错误并杀掉整条连接。保留后迟到回复仍能正常解码，再由 `deliver` 因找不到 waiter 而丢弃。
**测试**: `TestCallContextCancel` 覆盖「取消 → 迟到回复 → 连接仍可服务新调用」。

### D12 [已定] `uno` 层通过 `transport` 接口与 `urp.Conn` 解耦

`uno/session.go:18-22` 定义最小接口 `Call` / `Release` / `Close`，`*urp.Conn` 天然满足。
**理由**: `urp` 的读循环刻意拒绝任意入站调用（Go 侧不导出 UNO 对象，见 `Conn.serve`），因此无法用一个「手写 URP 服务端」来驱动 `uno` 的会话测试。用接口注入脚本化对端，可以精确断言 FR-01 引导链的调用顺序、OID 与接口类型，而不需要真实 LO。
**边界**: 该接口不导出，公共 API 仍不暴露任何协议类型（FR-01 / H6）。
**代价**: 会话层的**线级**集成测试仍缺失，必须由 M0 对真实 LO 补齐（见 Q1 / Q5）。

### D13 [已定] 解码器抽出 `readBytes`，string 与 TID 的 UTF-8 校验区别对待

`readString` 与 `readTid` 都需要「压缩长度 + 边界检查 + 取字节」，抽成 `decoder.readBytes`（返回别名于块缓冲的切片，仅到下一次读取前有效）。
**关键区别**: `readString` 额外做 UTF-8 校验；`readTid` **不做**——官方 `unmarshal.cxx:226-234` 把 TID 读成 `sequence<sal_Int8>`（原始字节），不是字符串。复用 `readString` 会引入官方没有的拒绝条件。

### D14 [已定] `docs/design.md` v1.0 统一技术设计基线（用户 2026-11-15 批准）

**背景**: 用户附上 `docs/design.md`（v1.0 统一技术设计文档）并要求「根据这设计文档进行功能补充与改造」。该文档自称新基线（「后续实现以此文档为准」），与 PRD 三处硬约束直接冲突。按 Skill「冲突上报、不得自行取舍」原则提请用户决策，用户答复：

1. **进程管理**: 「以 design.md 为准实施」——按 design §6 实现 Standalone（探测/启动/管理 LO 进程），先同步更新决策文档再写代码。
2. **SSH 依赖**: 「允许引入 x/crypto」——按 design §21.2 引入 `golang.org/x/crypto/ssh` 实现 SSHTransport。
3. **API 布局**: 「增量补充，不破坏现有 API」——保留 `urp`/`uno`/`pool`/`converter` 现有公共包与 CLI；新增根包 `loconvert` API（Mode/Config/Request/Result）、`transport/`、`internal/runtime/`，内部复用现有 URP/UNO 实现。

**对 PRD 硬约束的修订**（本条即 design.md 要求的「先更新技术决策」）:

| PRD 原约束 | 修订后 |
| --- | --- |
| H3「不得使用 exec.Command 启动 LibreOffice」 | **转换链路**仍禁止 `exec.Command` 转换与语言桥；**Standalone Runtime** 允许按 design §6 探测/启动/管理自有 LO 进程（仅 loopback、仅自有进程）。Remote 模式不启动远程进程。 |
| D2「SDK 不启动进程，进程重建归部署系统」 | Standalone 模式进程生命周期归 SDK（design §6.7 优雅关闭）；Remote 模式仍只重连、不管理远程进程。 |
| A5「v1.0 零第三方依赖、go.sum 为空」 | 允许且仅允许 `golang.org/x/crypto`（SSH 用途，纯 Go、无 cgo，审计见下）；其余仍零依赖，测试仍只用标准库。 |

**x/crypto 依赖审计**（A5 §4.2 #7 口径）: `golang.org/x/crypto/ssh` 与 `ssh/knownhosts` 为纯 Go 实现，无 cgo、无 Python/Java、无本地动态库、不启动 CLI；仅用于 Remote SSH 隧道。纯 Go 约束以 `CGO_ENABLED=0` 六平台编译验证。

**当时同步的治理文档**。`AGENTS.md` 更新了模块描述、依赖与运行时约束，以及当时「高层 SDK 隐藏 UNO 引用，`uno`/`urp` 为公开底层包」的过渡边界。当前边界见 D15。

**实施范围**（design.md Gate 映射，增量）:
- Gate 0（URP/UNO）已由现有 `urp`/`uno` 完成并对真实 LO 26.8.3.1 验证，不重做。
- Gate 1: `transport/`（接口 + TCP + SSH）、根包 API、错误体系（design §13）。
- Gate 2: `internal/runtime/standalone` + `internal/platform`（design §6）。
- Gate 3: `internal/runtime/remote`（design §7）、SSH 断线恢复。
- Gate 4: Worker 回收（design §19）、有界队列确认、验收。

### D15 [已定] 完全按 §16 迁入 internal/ + 根包统一暴露旧功能 + 按文档类型个性化参数（用户 2026-11-15 批准，取代 D14.3）

**背景**: D14 落地后，用户追加三条绑定决策：

1. **旧功能一并支持**: design.md 新功能之外，上一版本的批量转换、流式转换、批量流式转换、密码处理都必须在统一 API 可用。
2. **目录编排**: 「完全按 §16 迁入 internal/」——取代 D14.3 的「增量保留公共包」。引擎四层 `converter`/`pool`/`uno`/`urp` 重命名并迁入 `internal/engine`/`internal/worker`/`internal/uno`/`internal/urp`；根包 `loconvert` 为唯一公共 SDK 表面，`transport/` 保持公共。这是对低层公共包的破坏性变更。
3. **个性化参数**: 「混合：map 底座 + 类型化助手」「导出 + 加载都支持」——`Request.FilterData`/`LoadOptions`（动态 `map[string]any`，Go 值类型→UNO 类型）+ 类型化 `PDFExportOptions`；不用泛型。评估依据：Go 社区习惯（functional options + map）、易用度与内部架构简单高效。

**落地**:
- 根包 `ConvertBatch`（等长同序、单项 `Result.Err`）/`ConvertStream`（背压同序）/`ConvertIter`（`iter.Seq2`，break 取消）委托 `internal/engine`；密码经 `Request.Options["password"]` → `MediaDescriptor.Password`。
- `FilterData` 编码为 `sequence<PropertyValue>`（`internal/engine/properties.go`），标量映射 bool→boolean、string→string、int32/int→long、int64→hyper、float32→float、float64→double；PDF `Quality`/`MaxImageResolution` 为 long。依据 `filter/source/pdf/pdfexport.cxx`、`udkapi/com/sun/star/beans/PropertyValue.idl`，references commit `34554daa75201720d66f503661ab6a6ea558eb73`。
- CLI `convert`/`batch` 新增 `--filter-data JSON`/`--load-options JSON`（`cmd/loctl/options.go`，JSON 数字按范围映射 long/hyper/double）。
- 文档同步：README/AGENTS/architecture/sdk-guide/design-landing 及 compatibility/deployment/protocol/release/streaming 的包路径与公共 API 已重写；历史 PRD/spec/reports 保留为决策时基线。

**验证**: `make check`（含 race）/`make cross`/`make purego` 全绿、lint 0 issues；真实 LO 26.8.3.1 集成（FilterData、三类文档、流式、加密 ODF/OOXML 正确/缺失/错误密码、损坏批量、iter break、不同密码 Batch/Stream）通过；CLI 与 examples 冒烟通过。

### D16 [已定] Worker 回收：次数/生命周期阈值已实现，RSS/MaxMemoryBytes 延期（2026-11-16）

**背景**: design.md §19 建议三个回收阈值（`MaxTasksPerWorker` / `MaxWorkerLifetime` / `MaxMemoryBytes`）。

**决策**: v1.0 只实现前两个——根包 `PoolConfig.MaxTasksPerWorker`/`MaxWorkerLifetime`（0 关闭）经引擎 `WithRecycling` 生效；回收重建的是 UNO 连接，不是 LO 进程。**`MaxMemoryBytes`/RSS 监控未实现、延期**：代码中不存在 `MaxMemoryBytes` 字段；design §19 本身写明「初期采用可选配置，不预先设定未经压测验证的性能参数」，LO 进程 RSS 的跨平台采样尚无经过验证的实现与压测参数，不虚构阈值。`docs/design-landing.md` §4 已登记该延期；design.md §19 已补现状注记。

**影响**: 根 `Config` 与引擎 `Options` 均不暴露内存阈值；长时间运行的内存增长由容器/OS 级限制兜底（部署契约 §5），后续版本若实现 RSS 回收须单独提案并附压测数据。

> **修订注记（2026-12-15）**：2026-12-12 首次发布范围（§6.30 / SPEC-006 §12）已将 RSS 回收纳入首发并实现。现行状态：仅 Standalone 支持 `PoolConfig.MaxMemoryBytes`（RSS 上限，0 关闭；`options.go:145-147`），经 `RecycleAboveRSS` 接入引擎 `WithMemoryRecycle`（`convert.go:570-579`），超限排空并重启自有进程后重连恢复；Remote 模式非零值在 `New` 以 `INVALID_CONFIG` 拒绝（`options.go:352-354`）。本决策正文「未实现/延期、根 Config 与引擎 Options 均不暴露内存阈值」为 2026-11-16 历史决定，保留原文；真机验证见 `docs/compatibility.md` §7/§8。

### D17 [已定] 根 SDK 补齐 P0 暴露：Limits/Stream/Health/Reconnect + Runtime/RefreshCapabilities/Metrics + 流式字段（2026-11-16）

**背景**: D15 之后，引擎级调优（目录白名单/大小上限/staging 缓冲/spill/配额/健康节奏/重连退避）与 FR-14 `Runtime()`、FR-04 显式刷新、AC-030 `Metrics` 只在 `internal/engine` 可用，外部调用方无法满足 FR-12 / FR-20 / FR-14 等 P0 需求；本轮代码审查修复一并补齐。

**决策**（全部经根公共 API，不暴露 UNO 引用）:
- `Config` 新增 `Limits`/`Stream`/`Health`/`Reconnect`；新选项 `WithLimits`、`WithStreamBufferSize`、`WithSpillThreshold`、`WithMaxTempFileSize`、`WithTempFileQuota`、`WithStreamPrefetch`、`WithTempDir`、`WithHealthCheck`、`WithReconnectPolicy`、`WithTaskTimeout`。零值保持引擎默认，非法值在 `New` 以 `INVALID_CONFIG` 拒绝（AC-013）。
- 新方法 `Runtime(ctx) (*RuntimeInfo, error)`（FR-14）、`RefreshCapabilities(ctx) error`（FR-04 显式触发）、`Metrics() Metrics`（AC-030，`Close` 后仍可读）。
- 纯值别名 `RuntimeInfo`/`Metrics`/`Limits`/`Capabilities`（现含 `Platform`）/`FilterView`；根自有结构 `StreamConfig`/`HealthConfig`/`ReconnectPolicy`。
- `Request` 新增 `SourceReader io.Reader` / `DestinationWriter io.Writer`（与 `InputPath`/`OutputPath` 各自互斥，恰好二选一）；`Result` 新增 `FilterName`/`LoadDuration`/`ExportDuration`/`OutputValidated`。
- 删除死字段 `Endpoint.Network`、`RemoteConfig.ConnectTimeout`：连接恒为 TCP，超时由 worker 池 `DialTimeout`（默认 15s）与 URP dial 超时（默认 10s）统一约束。
- `ConvertStream` 关闭语义与 `ConvertBatch` 对齐：已关闭 Converter 恰好发一条 `Result{Err: SDK_CLOSED}` 后关通道；逐项根包校验错误保留原始根包错误；`ctx` 取消停止生产 goroutine。
- `MaxOutputSize` 默认 **512MiB**（`WithLimits(..., 0, ...)` 显式关闭；未调用 `WithLimits` 的零值 Config 保持默认）；导出看门狗超限提前中止 `storeToURL`，导出 temp 计入 staging 配额。
- **RetryPolicy fail-fast**（Q7 定案）：引擎 `New` 对非零 `RetryPolicy` 报 "task retry not implemented in v1.0"，不静默忽略；FR-13 保持 v1.1 延期，根 Config 不暴露重试字段。
- CLI 全走根公共 API：错误码用根包 20 公共码词表（不再输出引擎内部码）；`convert` 密码优先级 `--password` > `--password-file`（`-` = stdin）> `LO_PASSWORD`，密码不回显日志/错误；`--read-only` CLI 默认 true（安全默认），SDK `Request` 零值 false，差异显式文档化；`signal.NotifyContext(SIGINT/SIGTERM)` 优雅 `Close`；`--help` exit 0（用法错误仍 1/2）。
- examples 14 场景全部只用根公共 API（含 no-internal-imports 守卫测试）。

**验证**: 代码修复轮整模块 `CGO_ENABLED=0` 构建通过；文档同步轮 lint 复核见 §6.11。

> **修订注记（2026-12-15）**：本决策为 2026-11-16 历史记录，以下条目已由后续变更取代（原文保留）：
>
> - **任务重试**：`RetryPolicy fail-fast`、根 `Config` 不暴露重试字段、FR-13 延后 v1.1 已由 2026-12-12 首发范围（§6.30 / SPEC-006 §12）修订。现行 `Config.Retry`（`RetryPolicy.MaxAttempts`，0–3，默认 0）已实现；开启后仅文件路径任务在租到 Worker 后首次派发前确认连接断开且有空闲 Worker 时重试，所有尝试共享截止时间与执行槽位（`options.go:48,210-212`、`docs/sdk-guide.md` §3.2），并新增 `Metrics.TaskRetries`/`TasksRetried`。
> - **公共错误码**：CLI 与 SDK 的 20 码词表经 D19 增至 21 个（`INTERNAL_ERROR`），后由 M6 新增 `WRONG_PASSWORD` 达到现行 22 个（§6.13、`errors.go`、`CHANGELOG.md`）。
> - **`Request.ReadOnly` 零值**：SDK 未设置时现默认 `true`（`*bool`；A4，§6.28），零值 `false` 的旧口径已废止；显式可写用 `new(false)`/`Ptr(false)`。
> - **examples 场景数**：现有 15 个场景（`examples/README.md` 与 `examples/main_test.go` 同步），不再是 14 个。
> - **`Request.Options`**：已在 §6.28 移除（D15 落地条目中的 `Request.Options["password"]` 一并作废），由强类型 `Request.Password` 及开放 map `LoadOptions`/`StoreOptions`/`FilterData` 承载。

### D18 [已定] RuntimeInfo.Platform 留空（镜像 BuildID 的 M2 决策，PRD H8；2026-11-16）

**背景**: FR-14 的 `RuntimeInfo` 含 `Platform` 字段，需要确定其数据来源。

**决策**: `Platform` **恒空**，与 `BuildID` 的 M2 决策同一口径：references 裁剪树不含 `officecfg/Setup.xcs`，`/org.openoffice.Setup/Product` 模式没有可稳定读取的远端 platform/OS 属性；客户端自身 OS 不是远端 Runtime 的事实，猜测填充违反 PRD H8（不虚构运行时未确认的字段）。`Capabilities.Platform` 同样留空。未来若确认稳定远端来源（经核验的 Setup 属性或官方 IDL 属性），另行决策回填。

**影响**: `internal/uno`/`internal/engine`/根包三层 `Platform` 一致留空；examples `capabilities` 场景与 sdk-guide/protocol/architecture 文档均显式说明「BuildID/Platform 恒空」的原因。

> **修订注记（2026-12-15）**：需区分层级。`internal/uno`/`internal/engine` 的 UNO 探测结论不变：`BuildID`/`Platform` 无稳定远端 UNO 来源，保持为空（PRD H8）。根包层已支持部署元数据回填：`Standalone.Metadata`/`Endpoint.Metadata`（`RuntimeMetadata{BuildID, Platform}`）在探测值为空时填入 `Capabilities`/`RuntimeInfo` 与 `Result.LibreOfficeVersion`（`convert.go:409-430`、`options.go:97,126-133`），未配置时仍为空。D18 影响段「根包三层一致留空」及「文档均显式说明恒空」为 2026-11-16 状态；当前 `docs/sdk-guide.md`、`docs/architecture.md`、`docs/protocol.md` 与 `examples/README.md` 均已改为「UNO 探测层为空、根包可由部署元数据回填」的口径。

### D19 [已定] Task 终态枚举落地（方案 C）+ 第 21 个错误码 INTERNAL_ERROR（2026-11-18）

**背景**: design.md §11.3 原设计 `TaskState`（Queued/Running/Succeeded/Failed/Canceled/Unknown）此前未形式化，「执行结果不确定」仅以 `EXECUTION_UNKNOWN` 错误码表达（design-landing §4 偏差项）；且该码同时承担「非引擎错误/未识别引擎码」的兜底，语义混杂，调用方无法区分「远端效果未确认」与普通失败。

**决策**（采纳方案 C：公共终态枚举）:
- 根包新增 `loconvert.TaskStatus`（uint8）：`TaskUnknown`（**零值**，未分类结果保持保守）/ `TaskSucceeded` / `TaskFailed` / `TaskCanceled`；`String()` → `"unknown"`/`"succeeded"`/`"failed"`/`"canceled"`，非法值一律 `"unknown"`。`Result.Status` 携带；`Err == nil` 必为 `TaskSucceeded`。引擎侧 `engine.Status` 与公共枚举 1:1 映射（根包 `taskStatusOf`）。
- **只暴露终态**：Queued/Running 在同步 Convert/Batch/Stream 语义下不可观测，不实现，也没有回调/任务查询 API；v1.0 无任务重试（YAGNI，FR-13 延后 v1.1）。
- **Unknown 口径**（引擎 `taskStatus`）：`storeToURL` **已派发后**，在 export/close/finalize/cleanup 阶段发生 `CodeTimeout`/`CodeConnection`/`CodeProtocol`/`CodeCleanupFailed` → Unknown，**优先级高于 Canceled/Failed**（即使 ctx 取消，远端导出也可能已生效）；派发前失败 → Failed/Canceled；`context.Canceled` → Canceled；其余确定性失败 → Failed。Unknown 表示远端效果无法确认（输出文件可能已生成/部分生成），调用方**不应盲目重试**，应先检查目标路径；引擎对不确定失败仍按 FR-08 排空/回收 Worker。
- **错误码 20 → 21**：新增 `ErrInternal = "INTERNAL_ERROR"` 接管「非引擎错误 / 未识别引擎码」兜底（`mapConverterError` 非 `*engine.Error` 分支、`converterCode` default 分支）；既有 20 个码的字符串值一律不变。`EXECUTION_UNKNOWN` 语义**收窄**为引擎无法分类的执行结果，即 `CodeIO` 落在 load/export/finalize 之外的 op（如 stage/acquire）；`CodeIO` 在 OpLoad → `DOCUMENT_LOAD_FAILED`、OpExport/OpFinalize → `DOCUMENT_EXPORT_FAILED` 的映射保留。`mapConverterError` 签名改为 `(err error, op, workerID string)`，Op 由调用方给出（convert/batch/capabilities/health/runtime），不再硬编码 "convert"。
- **计数与日志**：`engine.Metrics.TasksUnknown`（根包 `loconvert.Metrics` 别名自动暴露）为 **`TasksFailed` 的子集**，既有 TasksStarted/TasksSucceeded/TasksFailed 等计数语义不变；任务结果日志新增 `task_status` 字段（值为 `String()`）。
- **CLI 输出契约**：`errorCode` 兜底改为 `INTERNAL_ERROR`（CLI 与 SDK 共用 21 码词表）；convert 成功行不变（`<input> -> <output> (<filter>, <size> bytes)`），失败行 `loctl: convert <src>: <CODE>: <err>`，部分 Result 的 Status 为 Unknown 时行尾追加 ` (status=unknown)`；batch 成功行不变（`OK <input> -> <output> (<filter>, <size> bytes)`），失败行 `FAIL <input> -> <output> (<CODE>: <err>)`，Unknown 时括号内追加 `, status=unknown`（仍是 FAIL 前缀）；退出码 0/1/2/3 语义完全不变（health 不健康码随后调整为 4，见 §6.24），Unknown 计入 failed。

**影响**: design.md §8.7/§11.3/§13 更新为已落地基线（含判定口径表）；design-landing §3/§4 偏差项关闭；sdk-guide（§3.2/§5）、architecture、deployment、streaming、prd-001-fr-ac C.2 同步。

**修订（2026-11-18，审查后）**：移除 `uncertainStage` 不可达的 `OpCleanup` 分支（op 集合收窄为 export/close/finalize）；删除根包 `mapResult` 的 `Err == nil` 强制覆盖分支（引擎不变量保证成功必为 `StatusSucceeded`，直接投影）；口径措辞修正为「`storeToURL` 即将派发」（标志调用前置位，偏保守），并明确 finalize 阶段 Unknown 为本地目标写入不确定（远端导出已确认）。决策语义不变。

> **后续修订（2026-12-15）**：本节「v1.0 无任务重试（FR-13 延后 v1.1）」与「错误码 20 → 21」为 2026-11-18 口径。任务级重试已随 2026-12-12 首发范围纳入 v1.0（§6.30 / SPEC-006 §12；默认关闭、`Config.Retry.MaxAttempts` 0–3、仅路径任务在租到 Worker 后首次派发前确认连接断开且有空闲 Worker 时重试，所有尝试共享截止时间与槽位；见 `docs/sdk-guide.md` §3.2），并新增 `Metrics.TaskRetries`/`TasksRetried`；公共错误码在 21 个基础上新增 `WRONG_PASSWORD` 达到 22 个（§6.13、`errors.go`、`CHANGELOG.md`；发布文档将 `WRONG_PASSWORD` 记为 2026-12-11 合入）。终态枚举与 `INTERNAL_ERROR` 的收窄语义仍然有效。

### D20 [已定] UNO 类型系统抽离为 `internal/unotype`（方案 B，取代 D2 的归属结论；2026-11-23）

**背景**: D2 把 UNO 类型描述放在 `urp`，该决策早于 design.md v1.0 基线（D14）且从未复核。已批准基线 design.md §5.2 的依赖方向（UNO Bridge → URP Protocol → UNO Type System）与 §16 目录树（`internal/unotype/` 独立包）本就规定类型系统位于最底层；D15「完全按 §16 迁入 internal/」未落地 unotype，属未登记偏离。用户 2026-11-23 批准方案 B（独立底层包），代码与测试已全部完成并通过门禁，本次闭环。

**决策**: UNO 类型系统词汇从 `internal/urp` 抽离为协议无关的独立底层包 `internal/unotype`（仅标准库 `fmt`/`maps`/`strings`）；`urp` 只保留线协议知识，`uno` 的业务类型注册职责不变。D2 标记为 [已修订]，原文保留为基线。

**理由**:
1. **概念归属倒置**: UNO 类型系统的知识来源是 typelib（`include/typelib/typeclass.h`、`cppu/source/typelib/static_types.cxx`、`cppu/source/typelib/typelib.cxx`、`udkapi/com/sun/star/uno/XInterface.idl`），而非 binaryurp；协议包不应拥有领域词汇。
2. **基线本就如此规定**: design.md §5.2/§16 已随 D14 批准，D2 早于基线且从未复核；D15 未落地 unotype 是未登记偏离，本次闭环。
3. **D2 的论证是假二分**: 只比较了「放 `uno` 会造成 `urp → uno` 循环」与「放 `urp`」两个选项，漏掉「独立底层包」第三选项——`uno → urp → unotype` 单向无环，防循环目标同样达成。
4. **导入图夸大耦合**: 上层仅为使用 `Any`/`Struct` 值被迫 import 线协议包；抽离后值语义与线编码解耦。

**实现要点**:
- `internal/unotype` 落地三个文件（测试 `typeclass_test.go`、`registry_test.go`）：
  - `typeclass.go`: 包文档 + `TypeClass` + 27 个 `Class*` 常量 + `String()` + 15 个内置 `Type*` 变量 + 未导出 `simpleTypes`/`simpleTypesByName` map + 新导出访问函数 `SimpleType(c TypeClass) *Type`。
  - `type.go`: `Type`/`Field`/`MemberTypes`/`Method`/`Any`/`Struct`/`Interface`/`SequenceOf` + 核心类型 `TypeXInterface`/`TypeException`/`TypeRuntimeException` + `FuncQueryInterface`(0)/`FuncRelease`(2) + `MethodQueryInterface`/`MethodRelease`（Func 0/2 随 XInterface 方法移入）。
  - `registry.go`: `Registry` 全套（Register/RegisterMethod/Lookup/LookupMethod）+ Lookup 安全边界 `maxSequenceDepth`/`maxTypeNameLen`/`maxRegistryEntries`。
- `internal/urp` 保留：协议私有类型（`TypeXCurrentContext`/`TypeXProtocolProps`/`TypeProtocolProperty`/`TypeProtocolPropertySeq`/`TypeInvalidProtocolChange`）、握手、编解码、帧、缓存、`Conn`、导出机制（`ExportedObject`/`IncomingCall`/`InterfaceExporter`）、`RemoteError`、`ErrProtocol`/`MarkProtocol`、`funcReserved`/`FuncRequestChange`/`FuncCommitChange`。`simple()` 谓词改为 urp 包级函数 `simpleClass(c unotype.TypeClass)` 并入 `encode.go`（`marshal.cxx:132` 的线编码知识留协议侧）；原 `urp/typeclass.go` 按 dev-conventions 1.1/1.3 吸收删除（包文档移入中心文件 `conn.go`），其测试按领域归位：`TestSimpleClass`（原 `TestTypeClassSimple`，2.4 名称同步）入 `codec_test.go`，RemoteError/ReplyFailed/DialConn 测试入 `conn_test.go`。
- Registry 链：`unotype.NewRegistry()`（内置+核心类型）→ `urp.NewRegistry()`（+协议类型，握手自足）→ `uno.NewRegistry()`（+业务类型，仍调 `urp.NewRegistry`）。`NewConn`/`Dial`/`DialConn` 接受 `*unotype.Registry`。
- 依赖图（`go list` 实测）：unotype→仅标准库；urp→unotype+标准库；uno→urp+unotype；worker 生产代码不依赖 urp；engine/interaction→uno/urp/unotype；无环。
- **边界决定（控制改动面）**: `XCurrentContext` 与 `RemoteError` 本期留 `urp`；Lookup 错误消息保留 `"urp: "` 前缀（零行为变更——`urp/errors.go` 已声明前缀是 presentation detail，调用方用 `errors.Is` 分类）。

**对约束/测试/覆盖率的影响**:
- 约束：D2 归属结论修订（原文保留）；H7「URP 层不含转换业务逻辑」与 `uno → urp` 单向依赖不受影响，unotype 位于最底层与 design.md §5.2 一致；AGENTS.md 分层链、prd-002 AC-034 类型依赖措辞同批同步。
- 测试：官方向量与安全测试断言零改动；unotype 新增 7 个测试补齐包内覆盖率。
- 覆盖率：总覆盖率 87.1%（≥85%），unotype 100%。

**验证结果**（2026-11-23，最终代码）:
- `make check` 全过（lint 0 issues、race 无警告）。
- `make cover` 总覆盖率 **87.1%**：unotype 100% / urp 83.7% / uno 90.7% / engine 90.4% / interaction 90.9% / worker 87.8%（计时敏感路径存在 ±0.7pp 运行间波动，门禁 ≥85% 稳定通过；测试数量 urp 84 / unotype 13，迁移零丢失）。
- `make purego` PASS；`make cross` 六平台 PASS。

**同批次文档同步清单**:
- 已更新为当前事实：`AGENTS.md`（分层链补 unotype、内部包描述、Coding Style 低层包措辞）；`docs/design.md` §16 unotype 子树改为落地文件（typeclass.go/type.go/registry.go）；`docs/architecture.md`（依赖图与链、包职责表、加固表、`urp.Any`→`unotype.Any`）；`docs/protocol.md`（§2 文件表、§2.1 注册表位置、§3 类型系统归属与 Registry 链）；`docs/prd/prd-002-interaction-handler.md`（AC-034、FR-22 Registry 路径、FR-24 内部类型措辞、§4.3 类型真相归属、Q3 原则、§9.2 参考）；`docs/design-landing.md` §2 追加状态注记。
- 保留为决策时基线（不改写历史，差异在此登记）：本文件 D2 原文、§3 交付表（urp typeclass.go/type.go 旧归属）与 M0/M6 等历史报告中的 `urp.Any`/`urp.Interface` 旧称；`docs/prd/prd-001-*.md`（H7 与 §3.0 概念分层仍用 converter/pool/uno/urp 旧称且「uno: 类型系统」为需求基线表述，unotype 位于 urp 之下不改变 H7 语义，不擅自改需求）；`docs/spec/spec-001/002/005`（「类型真相归属 urp/uno」「依赖方向 uno → urp」等为定稿时表述）；`docs/reports/`（m6 报告旧称、architecture-review 的 `internal/urp/type.go` 旧路径）。

### D21 [已定] `interaction` 保持独立包；加密探针归 `container`、`setPassword` 方法描述归 `uno`；按所有权合并文件（2026-11-24）

**问题**：架构复核提出 `internal/interaction` 是否应并入 `urp` 或 `uno`。同时本轮按 dev-conventions 1.1/4.1 对多个包做了文件合并/拆分。需要（1）给出包边界结论，（2）修正两处归属瑕疵，（3）同步全部受影响文档。

**调研结论**：
- 官方 LibreOffice core（commit `34554daa`）的 `binaryurp/` 全量无 `XInteractionHandler|XInteraction` 引用；入站分发是通用 `(*object_.get()->pDispatcher)(...)`（`incomingrequest.cxx:236`），线协议层对交互语义零感知。交互行为在 `comphelper/source/misc/docpasswordrequest.cxx`（AbortContinuation/PasswordContinuation）、`uui/` 与 `sfx2/source/doc/docfile.cxx`，IDL 契约在 `udkapi/com/sun/star/task/XInteraction*.idl`。
- 本项目 `urp.ExportedObject` + 消费者侧窄接口 `interaction.Caller` 就是 `http.Handler` 式接缝；并入 `urp` 会形成 `urp → uno → urp` 导入环（interaction 依赖 `uno.Handle/GetRequest/Select` 等描述符），并把密码策略/证据状态机/文件嗅探塞进协议层。并入 `uno` 无环但会把行为与描述符混成上帝包，还要背上 `container` 依赖。
- `interaction` 包注释自称「never redefines UNO type/method descriptions」，但原先在本地定义了 `setPasswordMethod`——两处 UNO 方法描述（另一处在 `uno/interaction.go`），FunctionID 真值源分裂；26.8.3.1 实测曾因发错方法拆毁 bridge，方法表必须单一来源。

**决策**：
1. **保留 `internal/interaction` 独立包**：与官方 `comphelper`/`uui` 层同构。`uno` 持有交互类型/方法描述符，`urp` 持有协议接缝，`interaction` 持有导出对象生命周期 + R1 队列/worker 并发 + 策略 + 三态证据；根包做公共策略适配器。本包的 Q3 疑义就此闭环。
2. **加密兜底探测归 `internal/container`**：`ProbeEncrypted`（原 `interaction/probe.go`）是不依赖任何 UNO/urp 概念的文件格式嗅探（CFB 目录流名 / ODF manifest），消费方是 `engine.classifyLoadFailure`。迁入 `container` 后与 `sourceclass.go` 共用同一套有界 CFB/zip 解析与边界常量，interaction 收敛为纯 UNO 交互通道。
3. **`setPassword` 方法描述归 `uno`**：新增 `uno.SetPassword`（`XInteractionPassword.setPassword`，FunctionID 4，附 IDL 出处）并加入 `registerInteractionTypes`；`interaction.selectContinuation` 改用它，兑现「不重复定义类型/方法描述」不变量。
4. **按所有权合并文件**（行为零变化）：`uno/fileurl.go` → `uno/url.go`（FileURL 与 URL 解析同属文件 URL 主题）；`uno/load.go` → `uno/session.go`（LoadComponent 属会话能力）；`worker/health.go` → `worker/pool.go` + `worker/option.go`（health/reconnect 由 Pool 拥有，配置项归 option）；`uno/interaction_spike_test.go` → `uno/integration_test.go`；`urp/codec_test.go`、`frame_test.go` 按测试对象拆入 `encode_test.go`、`writer_test.go` 等；`worker` 新增 `worker.go`/`option.go` 分拆 State/Worker 与配置。

**对约束/测试/覆盖率的影响**：
- 约束：`interaction → uno/urp` 单向依赖不变；`container` 无内部依赖；`uno → urp → unotype` 链不变；AC-034「interaction 不重复定义 Type/Method」由本轮真正兑现（此前仅有 `setPasswordMethod` 一处残留）。Q3 从「待定稿」转为已定。
- 测试：probe 的 3 组单测 + W8 基准随文件迁入 `container/probe_test.go`（含原 `interaction_test.go` 的 CFB/ODF 用例），`container/zip_test.go` 已有的 `ZipWithinLimit` 超集测试去重；interaction 基准留在 `internal/interaction/benchmark_test.go`。测试总量不降。
- 覆盖率：迁移前后按包重新摊分，`make cover` 门禁 ≥85% 不变。
- lint：合并文件后新增的顶层 helper 触发 17 处 `funcorder`（导出函数须在非导出函数前）。修复方式：`uno/url.go` 把导出 `FileURL` 上移到导出函数区；测试文件按既有约定加带理由的 `//nolint:funcorder`（与同文件 M6 helper 一致），不改动任何行为。

**同批次文档同步清单**：
- 已更新为当前事实：`docs/protocol.md`（§6 `uno/fileurl.go`→`uno/url.go`；§7 探测归属 `interaction.ProbeEncrypted`→`container.ProbeEncrypted`）；本文件 D21。
- 保留为决策时基线（不改写历史，差异在此登记）：`docs/spec/spec-005`（`interaction/probe.go`、`worker/health.go` 旧路径）、`docs/prd/prd-002`（R7 `worker/health.go`）、`docs/reports/m6-interaction-report.md`（`interaction.ProbeEncrypted`、`interaction_spike_test.go` 旧称）、`docs/reports/architecture-review-2026-11-21.md`（`health.go:140-160` 旧路径，本身已有补记）、`docs/spec/spec-001`（`uno/fileurl.go`）、§6.25 C7 条目（引用当时的 `interaction/probe.go`）。这些均为定稿时表述，路径迁移不改变其语义与验收结论，逐条改写会制造大量无意义 diff，故集中在此登记。

**验证**：`CGO_ENABLED=0 go build ./...`、`go vet ./...`、`go test ./...` 全绿；`make lint` 0 issues。

### D22 [已定] 文档分类下沉 `container`，与加密探针共用解析骨架（2026-11-24）

**问题**：架构复核发现 `internal/engine/sourceclass.go` 与 `internal/container/probe.go` 重复了同一套容器解析骨架（8 字节 magic 分发、CFB 目录链遍历、ZIP 边界检查 + entry 读取），且边界常量已经分叉（CFB 目录扇区上限 4096 vs `8<<20/128/4=16384`、sectorSize 显式上限有无、ZIP entry 显式 break 有无、marker 读取上限各自硬编码）。这正是 D21 担心的"两处边界逻辑各自维护产生分叉"，只是发生在 classifier 与 probe 之间。

**调研结论**：
- `sourceclass.go` 的两半职责不同：`Classify`（ODF mimetype / OOXML Content_Types / CFB 流名 → 文档类）是纯容器格式嗅探，输入 path、输出格式字符串，不依赖 UNO/engine 语义；`hintFamily`/`serviceFamily` 与 UNO 服务名常量是 C7 服务名缓存一致性校验（`task.go` miss 分支），属于引擎编排。
- 官方 LibreOffice 把内容类型探测放在 `filter/source/config/cache/typedetection.cxx`（deep detection 读流内容），把"服务名/类型 → Filter"放在 `filterfactory.cxx`，两者分属不同模块；本项目把两件事塞进一个 `sourceclass.go` 与官方职责划分不一致。
- `container/cfb.go` 的包注释早已声称 classifier 与 probe 共享相同的 limits/parsing semantics，但实际只共享了低层 helper（`OleMagic`/`DecodeCFBName`/`NextCFBSector`/`ZipWithinLimit`），高层骨架复制了两遍——注释对高层失实。

**决策**：
1. **`container` 新增 `Classify(path) Class` 与 `Class` 词汇**（`ClassODFText`/`ClassOOXMLWord`/`ClassOLEWord` 等，值即引擎的缓存 key），格式分类实现整体迁入 `internal/container/classify.go`。
2. **共用解析骨架**：`container/cfb.go` 抽出 `walkCFBDirectory(f, visit)`（统一 header/sectorShift/sectorSize/目录链/FAT 边界），`container/zip.go` 抽出 `openBoundedZip` + `readBoundedEntry`（统一边界检查与受限读取）。`cfbHasEncryption`/`cfbClass` 与 `zipManifestEncrypted`/`zipClass` 均改为调用骨架；边界常量只留一份（`maxCFBSectorSize=4096`、`maxCFBDirSectors=8<<20/CFBDirEntrySize/4`、`maxManifestBytes=1<<20`、`maxMIMETypeBytes=256`、`maxContentTypesSize=64<<10`），消除四处分叉。
3. **`engine/sourceclass.go` 瘦身为纯映射层**：只保留 `hintFamily`/`serviceFamily` 与 family/service 常量；`task.go` 直接用 `string(container.Classify(srcPath))`，删除引擎侧的 `classifySource` 薄包装（AGENTS 开发原则 3.1）。
4. **测试随实现迁移**：`TestClassifySource` 及其 zip/CFB fixture 迁为 `container/classify_test.go` 的 `TestClassify`；`TestServiceFamilyConsistency` 留在 `engine/sourceclass_test.go`。行为零变化，测试数量不降。

**边界取舍**：统一后的 CFB 目录扇区上限采用 probe 的 8 MiB 口径（`maxCFBDirSectors=16384`，classifier 原为 4096）。更宽松的一侧对 classifier 安全：hint 只是 C7 缓存 key，未知类走权威查询、错类在 miss 时失效，不会因为多识别一类而误选 Filter；若取更严格的一侧则会让 probe 对超大目录的加密文档漏报，退化成 IO 分类。

**对约束/测试/覆盖率的影响**：
- 约束：依赖链 `engine → container`（单向）不变，container 仍无内部依赖；引擎不再做容器字节解析。
- 覆盖率：`container` 91.1% → **95.4%**，`engine` 90.3% 不变，总覆盖率 87.3% → **87.4%**（≥85%），无回退。
- lint：合并后 `walkCFBDirectory` 的 bool 返回值无人消费触发 `unparam`，改为无返回值（caller 用闭包捕获匹配状态），`make lint` 0 issues。

**同批次文档同步清单**：
- 已更新为当前事实：`docs/architecture.md` 包职责表（新增 `internal/container` 行、`engine` 职责补族映射并明确不做容器解析）；本文件 D22。
- 保留为决策时基线（不改写历史，差异在此登记）：D21 第 2 条"迁入 container 后与 sourceclass.go 共用同一套解析"及 §6.25 C7 条目中的 `sourceclass.go`/`classifySource` 文件名（当时分类仍在 engine）；`docs/architecture.md` §7 的 class hint 描述（语义未变）。这些表述在各自成文时正确，路径变更不改变验收结论，故集中登记。

**验证**：`make check`（含 race + lint 0 issues）全绿；`make cover` 87.4%（≥85%）；`CGO_ENABLED=0 go build ./...` 与 `go vet ./...` 通过。

**审查后修复（同日）**：并行代码审查发现两处与"逐字节等价"相悖的行为变化，已修复并补回归测试：
- `readBoundedEntry` 的 `UncompressedSize64 > limit` 拒绝被探针误用——原探针用 `io.LimitReader` 扫描前 1 MiB、不检查声明大小。表现为 >1 MiB 且标记位于前 1 MiB 的 ODF 清单由「已加密」退化为「IO 假阴性」。修复：新增 `readEntryPrefix`（只按实际读取字节限界、不按声明大小拒绝）供探针使用，`readBoundedEntry` 保留严格检查供分类器使用；`TestProbeEncryptedLargeManifest` 的首个用例改为真正 >1 MiB 且标记在前 1 MiB（原夹具 `<!-- comment -->\n` 是转义、仅约 170 KiB，从未触发该分支）。已用临时回退验证该用例在旧实现下失败、修复后通过。
- CFB 目录链上限的 off-by-one：原探针是 `seen > maxDirSectors`（最多访问 16385 扇区），合并后写成 `seen >= maxCFBDirSectors`（16384）。修复：恢复 `>`，与探针原行为一致；分类器与探针共用该骨架。

### D23 [已定] `OutputFormat` 条件选填与 `ResolveFilter` 三级运行时快照消歧（2026-12-29）

**背景**：用户希望 `loconvert.Request.OutputFormat` 改为选填：`OutputPath` 带文件后缀时可省略，无后缀时可显式指定。对于“无后缀且不指定格式时能否按文件内容魔术探测目标格式”，调研结论是**不做输出格式内容魔术探测**：输出格式是导出目标选择而非输入识别问题（既有 `internal/container` 魔数仅用于输入类型提示与加密探测），无后缀无格式的输出在语义上不确定；业界方案（LibreOffice `--convert-to`、JODConverter、Gotenberg、CloudConvert 等）均以显式目标格式或目标文件名后缀表达导出格式，而不靠输出内容反推目标格式。

**决策**：
1. **目标格式优先级与校验**：`FilterName` > `OutputFormat` > `OutputPath` 文件扩展名（`FilterName` 非空时跳过 `Format` 解析与后缀回填/冲突检查，避免把与 Filter 无关的路径后缀写入 `Format` 从而误驱动 `formatKey` 魔数校验；`Format` 保持为空时 `formatKey` 回退用 Filter 的唯一扩展名做签名校验）。后缀用 `filepath.Ext(filepath.Base(path))` 提取并经 `uno.NormalizeFormat` 规范化；点文件（`.hidden`）与尾点（`out.`）视为无扩展名。冲突采用 **fail-fast 方案 (b)**：`OutputFormat` 与后缀归一化后不一致（含 `jpeg` vs `.jpg` 别名差异）返回 `ErrInvalidRequest`（根包映射 `ErrInvalidConfig`/`INVALID_CONFIG`）。`OutputPath` 无有效后缀且 `OutputFormat`/`FilterName` 均空时报错；`DestinationWriter` 流模式同理；`ExtractText` 豁免。引擎在 `c.convert` 入口回填 `req.Format`，使 `Result.Format` 反映实际生效格式。
2. **不做内容魔术推断输出格式**：无后缀无 `OutputFormat`/`FilterName` 明确报错；也不支持“探测输入文件内容格式作为输出格式”的隐式同格式转换（避免用户误以为转成了 PDF 等目标格式）。
3. **CLI 契约**：`loctl convert SRC DST [--format F]` 的 `--format` 在 `DST` 有扩展名时可省略，校验在启动/连接 LibreOffice 前完成；`loctl batch` 仍要求 `--format` 或 `--filter`（批量输出文件名由 `--format` 合成，无逐文件目标后缀可推断）；`loctl serve` 保持原契约。（2027-01-01 补记：`loctl batch` 仅传 `--filter` 时改为按该过滤器在能力快照中的首个 TypeDetection 扩展名合成输出名，`--format` 与 `--filter` 同传时须匹配过滤器 `Type` 或扩展名，否则按用法错退出 `1`；原文保留为 2026-12-29 基线，见 `docs/spec/spec-002-m3-sdk-pool-cli-stream.md` 实现状态补记与 `cmd/loctl/batch.go` 的 `resolveBatchFormat`。）
4. **A2-lite 三级运行时快照消歧（不硬编码 FilterName 映射表、不改 `ResolveFilter` 纯函数约定）**：`ResolveFilter` 多命中时依次按 `FilterDefault` → `Filter.TypePreferred`（来自 `TypeDetection` 条目的 `Preferred` 布尔属性）→ `FilterPreferred`（`SfxFilterFlags::PREFERED` = `0x10000000`）消歧，每级仅当子集非空且严格小于当前候选集时收窄，仍多命中报 `ErrAmbiguousFilter` 并列出候选。`readFilters` 原本就对每个唯一 `filter.Type` 调用一次 `TypeDetection.getByName` 取 `Extensions`，顺带读取 `Preferred` **零额外 URP 往返**；`Preferred` 为可选属性（缺失视为 `false`，非 boolean 报错；属 `filtercache.cxx` `sTypeProps` 运行时配置属性，未列于 `TypeDetection.idl` 文档字段表，实测属性集见 Q4）。

**实测依据（LibreOffice 26.8.3.1）**：
- `Filter.Flags` 的 `PREFERED` 位可消歧 `txt`（`Text` vs `Text (encoded)`）与 `doc`（`MS Word 97` vs `MS Word 2003 XML`），但消不掉 `docx`/`xlsx`/`pptx`（候选该位同为 true 或同为 false），这正是此前显式 `OutputFormat: "docx"` 也报 `ErrAmbiguousFilter` 的原因。
- `TypeDetection` 条目的 `URLPattern` 基本为空（仅 `private:factory/...`），不能用于后缀通配符消歧；`Preferred` 布尔属性对应官方 `filtercache.cxx` 构建 `m_lExtensions2Types` 时的首选类型排序（`queryTypeByURL` 取首个匹配类型）。
- `soffice --convert-to docx` 在 26.8.3.1 实测选用 `Office Open XML Text`，与 `writer_OOXML` 条目的 `Preferred=true` 一致。对全量 Writer/Calc/Impress/Draw 扩展名模拟三级规则后：`docx`→`Office Open XML Text`、`docm`→`Office Open XML Text VBA`、`xlsx`→`Calc Office Open XML`、`pptx`→`Impress Office Open XML` 等均唯一命中，仅真正多方言后缀（`html`/`xhtml`/`xml`、Draw `apng`）保留歧义报错。
- 真实实例集成验证（Remote 模式连接隔离 LO 26.8.3.1）：省略 `OutputFormat` 输出到 `.pdf`/`.docx`/`.txt`/`.xlsx`/`.pptx`（含大写 `.PDF`）全部成功，`Result.OutputFormat`、Filter 名与产物魔数一致；无后缀 + `OutputFormat`、无后缀缺格式、后缀冲突、`FilterName` 单独指定且与后缀不同、显式 `OutputFormat: "docx"` 共 12 项 SDK 场景全部符合预期；CLI 6 项用例（省略 `--format`、无后缀显式 `--format`、两类报错、batch 报错）全部通过。

**影响与兼容说明**：旧调用显式传 `OutputFormat` 且 `OutputPath` 后缀一致的请求行为不变；旧调用若 `OutputFormat` 与 `OutputPath` 后缀不一致（以前静默按 `OutputFormat` 写文件）现在会在校验期快速失败，属有意的契约收紧，错误消息引导省略 `OutputFormat`。冲突比较是规范化字符串严格相等，因此 `jpeg` vs `.jpg` 别名差异，以及用内部 Type 名作 `OutputFormat`（如 `writer_OOXML`）搭配不同名的文件后缀（如 `out.docx`）也会判为冲突——使用内部 Type 名时应直接传 `FilterName`，或省略 `OutputFormat` 由后缀推断。`Preview` 强制 `OutputFormat="pdf"`，路径模式 `OutputPath` 若带非 `.pdf` 后缀同样报 `ErrInvalidConfig`（CLI `preview` 在启动 LO 前预检）。另注意两个既有行为不变：`FilterName` 单独指定时 `Result.OutputFormat` 为空（不反填 Filter 扩展名）；若同时显式传了 `FilterName` 和 `OutputFormat`，魔数签名 key 仍优先取显式 `Format`（既有 `formatKey` 语义，本次未改）。`ExtractText` 豁免格式校验不变。

**同批次文档同步**：`README.md`、`CHANGELOG.md`、`docs/sdk-guide.md`、`docs/design.md`（§8.6/§9.4）、`docs/architecture.md`（§6）、`docs/protocol.md`（§5）、`docs/prd/prd-001-fr-ac.md`（FR-03/FR-04/CLI 表/AC-006）、`docs/prd/prd-001-go-libreoffice-uno-urp-converter.md`（A16）、`docs/spec/spec-001-m2-minimal-conversion.md`（§3.1~3.2/§4.3/测试清单）、`docs/spec/spec-002-m3-sdk-pool-cli-stream.md`（§2.5/CLI 表）、`skills/loctl/SKILL.md` 与 `guides/commands.md`，以及 `cmd/loctl` usage/注释。

---

## 2. 问题与验证记录

### Q2 [已由 D15 取代] `uno` / `urp` 的公开范围

**用户答复（2026-11-15）**: 「导出」。

**当时的实施**。两个包曾迁到仓库根目录，import 与注释路径随之调整。该版本通过了 `make check`。

**当前边界**。D15 将 UNO 与 URP 重新迁入 `internal/`。根包提供转换 API，`transport/` 提供可扩展的网络传输接口。D1 所记的公共协议类型冲突已经关闭。

### Q3 [已实测] `FilterFactory.getByName` 返回的 `Flags` 运行时类型

**结论（2026-11-15 对 LibreOffice 26.8.3.1 实测）**: `Flags` 的运行时类型是 **UNO `long`（`sal_Int32`）位掩码**，
不是 `sequence<string>`。源码推导得到证实。

`getByName` 整体返回 **`sequence<com.sun.star.beans.PropertyValue>`**（官方 `BaseContainer::getByName`
→ `FilterCache::getItemWithStateProps`，`filter/source/config/cache/basecontainer.cxx:204,220`）。

`writer_pdf_Export` / `calc_pdf_Export` / `impress_pdf_Export` 三者 `Flags` 均为 **524354 = 0x00080042**，
按 `include/comphelper/documentconstants.hxx:92` 的 `SfxFilterFlags` 分解为:

| 位 | 常量 | 含义 |
| --- | --- | --- |
| `0x00000002` | `EXPORT` | 可导出 |
| `0x00000040` | `ALIEN` | 非该文档类型的原生格式 |
| `0x00080000` | `STARONEFILTER` | 以 UNO 组件实现（注释中的 3rdPartyFilter） |

`IMPORT`（`0x1`）未置位，与「这是导出过滤器」一致。能力表判定导出能力应检查 `EXPORT` 位。

**实测完整属性集**（`writer_pdf_Export`，运行时类型逐字段记录，H8）:

| 属性 | 运行时类型 | 实测值 |
| --- | --- | --- |
| `UIName` | `string` | `PDF - Portable Document Format` |
| `UINames` | `sequence<PropertyValue>` | 长度 1（嵌套，按 locale） |
| `Flags` | `long` | `524354` |
| `Name` | `string` | `writer_pdf_Export` |
| `UserData` | `sequence<string>` | 空 |
| `FileFormatVersion` | `long` | `0` |
| `UIComponent` | `string` | `com.sun.star.comp.PDF.PDFDialog` |
| `FilterService` | `string` | `com.sun.star.comp.PDF.PDFFilter` |
| `DocumentService` | `string` | `com.sun.star.text.TextDocument` |
| `TemplateName` | `string` | 空 |
| `Type` | `string` | `pdf_Portable_Document_Format`（内部名） |
| `Enabled` | `boolean` | `true` |
| `Finalized` | `boolean` | `false` |
| `Mandatory` | `boolean` | `false` |

`calc_pdf_Export` 的 `DocumentService` 为 `com.sun.star.sheet.SpreadsheetDocument`，
`impress_pdf_Export` 为 `com.sun.star.presentation.PresentationDocument`；其余字段一致。
**`FilterFactory` 的属性集中不含 `Extensions`，也不含 `ExportExtension`**（实测否定，见 Q4）。

**仍待办**: 位值常量与 `DocumentService` 判定按 R3 由 SPEC 定稿；跨版本稳定性需在 26.2.x 兼容下限上复测（Q10）。

### Q4 [已实测] 能力表扩展名线索的实际获取路径

**结论（2026-11-15 实测）**: 扩展名线索在 **`TypeDetection` 的类型条目**上，字段名就是 `Extensions`，
运行时类型 **`sequence<string>`**。`FilterFactory` 的过滤器条目上没有该字段。

因此能力表的拼装路径是**两跳联合**（证实 R2 / CR-9 的判断）:

```
FilterFactory.getByName(filterName) → sequence<PropertyValue>
    取 "Type"  → 内部类型名（如 pdf_Portable_Document_Format）
    取 "Flags" → long 位掩码，判 EXPORT
    取 "DocumentService" → 判文档种类
TypeDetection.getByName(typeName) → sequence<PropertyValue>
    取 "Extensions" → sequence<string>，如 ["pdf"]
    取 "MediaType"  → 如 application/pdf
    取 "PreferredFilter" → 如 draw_pdf_import（导入侧首选，勿与导出 FilterName 混用）
```

**`pdf_Portable_Document_Format` 实测完整属性集**:

| 属性 | 运行时类型 | 实测值 |
| --- | --- | --- |
| `UIName` | `string` | `PDF - Portable Document Format (Draw)` |
| `UINames` | `sequence<PropertyValue>` | 长度 1 |
| `ClipboardFormat` | `string` | 空 |
| `Preferred` | `boolean` | `true` |
| `MediaType` | `string` | `application/pdf` |
| `Name` | `string` | `pdf_Portable_Document_Format` |
| `Extensions` | `sequence<string>` | `["pdf"]` |
| `URLPattern` | `sequence<string>` | 空 |
| `DetectService` | `string` | `org.libreoffice.comp.documents.PDFDetector` |
| `PreferredFilter` | `string` | `draw_pdf_import` |
| `Finalized` | `boolean` | `false` |
| `Mandatory` | `boolean` | `false` |

**对 FR-04 的影响**: `Extensions` 现在是**实测确认存在**的字段，但仍只在 `TypeDetection` 上；
能力表实现必须做上述联合查询，不能假设 `FilterFactory` 直接给扩展名。
`Type` 为内部名（非用户友好 `Format`），`Format → FilterName` 仍需运行时反查 + 歧义报错（D4）。

**仍待办**: 三个 PDF 导出过滤器共享同一 `Type`，故 `Extensions` 无法区分 writer/calc/impress；
区分依赖 `DocumentService`。非 PDF 目标（如 docx/xlsx/pptx）的属性集尚未实测，留待 M2。

### Q5 [已解决] 固定协议测试向量的来源（R1）

**原问题**: 官方 `binaryurp/qa/test-unmarshal.cxx` 只有 2 条类型描述向量，其余消息向量由 Go 侧按
`marshal.cxx` / `writer.cxx` 逐字节推导，属自编码自解码，按 FR-01 不得宣称已验证兼容性。

**解决方式（2026-11-15）**: 从**真实 LibreOffice 26.8.3.1 抓取参考字节流**，不再依赖推导。

1. 新增 `uno/wirecapture_test.go` 的 `TestCaptureRealWire`：由 `LO_TEST_ENDPOINT` +
   `LO_CAPTURE_DIR` 双环境变量门控，用测试侧的 `recordingConn`（`net.Conn` 包装）tee 真实 socket，
   驱动与生产完全相同的 FR-01 引导链（`newSession` → `Desktop` → `ServiceManager` →
   `getAvailableServiceNames` → `Close`），把两个方向的原始字节各写成一个 hex 文件。
   **SDK 生产代码不记录、不检查流量**，记录器只存在于测试文件。
2. 实抓结果：客户端→服务端 833 字节，服务端→客户端 38868 字节。
3. 从中提取 3 段**官方实现产出**的字节流，落地为 `urp/realwire_test.go` 的 golden 向量:

| 向量 | 内容 | 断言的独立可核验事实 |
| --- | --- | --- |
| `realRequestChange` | 服务端发起的 `requestChange`（101 字节） | functionId=4、接口名 `com.sun.star.bridge.XProtocolProperties`、OID `UrpProtocolProperties`、TID `.UrpProtocolPropertiesTid`、int32 参数 `-387096034`（`0xE8ED621E`） |
| `realQueryInterfaceReply` | 初始对象 `queryInterface(XInterface)` 回复（113 字节） | 返回 `any` 包裹的接口值，OID `107b16880;gcc3[0];3b5bc598df374355b6b0d96db3d3591`，类型 `com.sun.star.uno.XInterface` |
| `realCachedOIDReply` | 同一对象 `queryInterface(XComponentContext)` 回复（71 字节） | OID **不再重传**，以读侧缓存索引 1 引用上一条回复；类型 `com.sun.star.uno.XComponentContext` |

第 3 条尤其关键：它用官方字节证明了**读侧定长缓存的复用**（D3），这是自编码 round-trip 最容易掩盖的地方。

**复现命令**:

```bash
LO_TEST_ENDPOINT=127.0.0.1:2002 LO_CAPTURE_DIR=/tmp/m0wire \
  go test ./uno/ -run TestCaptureRealWire -v -count=1
go test ./urp/ -run TestReal -v -count=1   # 无需 LO，向量已内嵌
```

**诚实边界**: 内嵌向量覆盖协商请求、接口回复与缓存复用；`getAvailableServiceNames` 的完整
978 项回复（约 38 KB）未内嵌为 golden，其正确性由与官方 Java 客户端的 SHA-256 指纹比对保证（第 5 节）。
其余自推导向量仍保留为单元测试，但**兼容性结论现在以真实字节流 + 官方客户端交叉验证为依据**，
不再是「仅自编码自解码」。

### Q6 [已实测] 初始对象实例名

**结论**: `StarOffice.ComponentContext` 在真实 LibreOffice 26.8.3.1 上可解析，M0 引导链全程通过。
`desktop/` 模块虽未在稀疏检出中，但运行时已证实该 OID 有效，无需补检即可确认此常量。
官方 Java 客户端用同一 URL 也解析成功，且得到**相同的 context OID**（第 5 节）。

### Q7 [已定] `WithRetryPolicy` 预留配置位的形态：fail-fast

A8/FR-13 规定 v1.0 不实现任务级重试，仅预留配置位。预留为「接受但校验后忽略」还是「接受并在 `New()` 报错提示未实现」？

**定案（2026-11-16 代码审查修复轮）**: 采用「**非零值在 `New()` 拒绝**」——引擎 `RetryPolicy` 仅接受零值，`MaxAttempts > 0` 或 `RetryableCodes` 非空即报 "task retry not implemented in v1.0"（fail-fast，避免调用方误以为重试已生效）；类型保留使 v1.1 落地时签名稳定。根包 `Config` 不暴露重试字段。FR-13 保持 v1.1 延期，AC-026「未启用任务级重试」由该行为满足。见 D17。

> **已被取代（2026-12-12，§6.30 / SPEC-006 §12）**：本 fail-fast 定案已随重试落地废止。现行根包 `Config.Retry`（`RetryPolicy.MaxAttempts`，现行 `RetryPolicy` 仅保留该字段、无 `RetryableCodes`）取值 0–3、默认 0 关闭；开启后仅文件路径任务在租到 Worker 后首次派发前确认连接断开且有空闲 Worker 时换空闲 Worker 重试，所有尝试共享截止时间与执行槽位（`options.go:48,210-212`、`docs/sdk-guide.md` §3.2）。FR-13/AC-026 的原延期口径由 §6.30 修订。

### Q8 [已定] 流式接口形态：channel + `iter.Seq2` 双形态

**用户答复（2026-11-15）**: 「追加 `iter.Seq2`」。

**定稿**: v1.0 流式接口**同时提供两种形态**，不是二选一：
1. **channel 形态**（A18 原定稿）：请求通道 → 结果通道，逐项产出、背压、`ctx` 可取消。
2. **`iter.Seq2` 形态**（本次追加）：在 channel 之上提供的迭代器适配，符合 Go 1.23+ range-over-func 习惯。

两者必须满足 FR-19/FR-20 的同一组语义约束（`prd-001-fr-ac.md:417`）：
结果**逐项产出**、具备**背压**、`ctx` 取消可终止生产与消费、错误随对应项返回而非中断整个流（整体不可用除外）。

**实现约束**:
- `iter.Seq2` 形态是 channel 形态的**薄适配**，不另起一套生产/背压逻辑，避免两套语义漂移。
- 迭代器提前 `break` 必须能取消底层生产（等价于 `ctx` 取消），否则会泄漏 Worker 与临时文件（A21 全路径清理）。
- Go 1.26 兼容（H1）：`iter.Seq2` 自 Go 1.23 起可用，满足下限。

**当前状态**。M3 已交付两种流式形态，D15 将它们统一到根包。当前签名及取消语义见 [SDK 指南](sdk-guide.md#4-api-一览)。

### Q9 [已处理] `Makefile` 为空

原文件仅有一行注释「此文件还需要补充测试，构建，等常用命令」。已按 `AGENTS.md` 的命令清单补齐：
`help` / `build`（`CGO_ENABLED=0`）/ `vet` / `test` / `race` / `cover` / `lint-config` / `lint` / `fmt` / `check` / `clean`。
`check` 串联 `lint-config build vet test race lint`，即提交前完整检查。

**验证**（2026-11-15）: `make check` 全绿，`golangci-lint run` 输出 `0 issues.`；`go test -race -count=2` 亦通过。

### Q10 [已定 + 调研完成] CI 平台与 LibreOffice 发行包获取

**用户答复（2026-11-15）**: 「采用 github actions 平台，发行包可以看看有没有现成的组建」。

#### 调研结论 1：没有可用的现成 Action 组件

用 GitHub 搜索 API 查了 `libreoffice setup action` / `install-libreoffice` / `libreoffice github action`
三组关键词，**没有找到维护中的、可复用的「安装 LibreOffice」Action**。相关结果都不适用：

| 仓库 | 情况 | 是否可用 |
| --- | --- | --- |
| `vladholubiev/docker-libreoffice-pdf-cli` | Docker 转换 CLI 镜像，*30，最后推送 2022-03 | 否：是转换工具不是安装器，且久未维护 |
| `bryanpaget/markdown-to-pdf` | 转换用 Action，*0，2026-08 | 否：用途是转 Markdown，非通用 LO 安装 |
| `fitu996/libreoffice-build-woa` | 从源码构建 LO 7.1 for Windows arm64 | 否：违反「不为阅读源码而构建 LO」，且版本不符 |
| `RichardPo/libreoffice-wasm-build` 等 | LO WASM 构建 | 否：WASM 不提供 URP socket 服务端 |

**结论**: 「现成组件」这条路不通，建议**自建仓库内 composite action**（`.github/actions/install-libreoffice`），
输入 `version`，内部走官方归档下载。逻辑只有几十行，比引入一个不可控的第三方 Action 更符合 A5 的审计口径。

#### 调研结论 2：官方归档可精确锁版本（已实测 HTTP 200 + 目录列举）

`https://download.documentfoundation.org/libreoffice/stable/` 当前列出的版本:
**`25.8.7`、`26.2.7`、`26.8.2`、`26.8.3`**。

→ **PRD A3 的两个目标版本都可获得**：主线 `26.8.3`、兼容下限 `26.2.7`。
本机 M0 用的 `26.8.3.1` 对应归档目录 `26.8.3`。

已验证的确切包路径:

| 平台 | URL 模式 | 实测文件名 |
| --- | --- | --- |
| Linux x86_64 | `.../stable/<v>/deb/x86_64/` | `LibreOffice_26.8.3_Linux_x86-64_deb.tar.gz`、`LibreOffice_26.2.7_Linux_x86-64_deb.tar.gz` |
| macOS arm64 | `.../stable/<v>/mac/aarch64/` | `LibreOffice_26.8.3_MacOS_aarch64.dmg` |

Linux 包是 `.tar.gz` 内含 `.deb`，解包后 `dpkg -i` 安装，不需要 apt 仓库的「latest」不确定性。

#### 调研时建议的 CI 形态

- `matrix: version × os` = `[26.8.3, 26.2.7] × [ubuntu-latest, macos-latest]`，跑 `LO_TEST_ENDPOINT` 门控的集成测试。
- Windows 单独 job，只做 `CGO_ENABLED=0` 交叉编译校验（A4：不做运行时功能验证）。
- 每个版本用**独立 profile + 独立端口**启动 headless LO（Skill 第 7 节），由 workflow 脚本启动，**SDK 不启动 LO**（H3）。
- 记录 `soffice --version` 到测试日志，满足 AC-019 的版本留痕。

#### 调研时待验证项

- **Docker Hub 是否有官方 LO 镜像：未验证**（`hub.docker.com` API 请求超时）。若改用 service container 需先确认。
- macOS runner 上 headless URP 是否稳定、是否需要额外权限：**未实测**（本机 macOS 已验证可用，但 CI runner 环境不同）。
- Linux slim runner 是否缺 font/dbus 依赖导致 LO 启动失败：**未实测**。
- `26.2.7` 上的协议与 Filter 属性是否与 `26.8.3` 一致：**未实测**，这是 AC-019 的核心，必须在 CI 上真跑。
- 归档只保留在架版本；`26.2.7` 未来可能下架，需要 CI 缓存或固定镜像兜底（A3 已提到 EOL 后换线）。

**当前状态**。M5 已落地 GitHub Actions 与 LibreOffice 官方归档下载。当前版本矩阵在 Ubuntu runner 上运行。配置见 [CI 工作流](../.github/workflows/ci.yml)，验收运行见 §6.26。

### Q11 [已定·暂时保留] `.golangci.yaml` 无法通过 schema 校验，已做修复

**用户答复（2026-11-15）**: 「配置暂时保留维持现状」。

**定稿**: 接受下述全部修复，**包括第 5 项 `exhaustruct_v5.ignore-patterns: ['.*']`**。
不改为「只对少数业务结构体启用」，也不强制补全 `urp.Type` / `urp.Method` 的 nil 字段。
配置当前状态即为准，`golangci-lint config verify` 通过、`golangci-lint run` → `0 issues.`。

**「暂时」的含义与复议触发点**: 这是临时接受而非永久结论。出现下列任一情况时应重新评估：
- 新增业务结构体（如 `converter.Options` / `Request` / `Result`）希望强制字段显式初始化；
- `golangci-lint` 升级后 `exhaustruct_v5` 的 `enforce-patterns` / `ignore-patterns` 语义变化；
- ~~被废弃的 `exhaustruct`(v3) 从配置中彻底移除时，需同步清理其 `include` 残留以免误导。~~
  **已完成（2026-11-15）**: 为消除 CI 的 `The linter 'exhaustruct' is deprecated` 告警，
  `exhaustruct`(v3) 已加入 `linters.disable`（`default: all` 会连带启用它），其 `include` 等残留配置已删除，
  `exhaustruct_v5.ignore-patterns: ['.*']` 维持不变，`golangci-lint run` 仍为 `0 issues.`。

复议时需要的输入：一份「必须检查的结构体名单」，改用 `ignore-patterns` 精确排除其余类型。

`golangci-lint` v2.15.0 下 `config verify` 原本报约 50 条 jsonschema 错误，配置完全不可用。已做的修复（**保留了全部原有注释与意图**）:

1. **54 个空值键补成 `[]` / `{}`**：参考配置里大量 `key:`（YAML null）不被 schema 接受，按各键类型补空数组/空对象。语义等价于「未设置」。
2. **`tagliatelle...initialism-overrides`** 由 `[]` 改为 `{}`（schema 要求对象）。该 linter 本身已在 `disable` 列表中，无行为影响。
3. **`exhaustive`**：删除 schema 已不存在的 `ignore-enum-members` / `ignore-enum-types` / `explicit-exhaustive-switch` / `explicit-exhaustive-map`；保留 `check: [switch, mapliteral]`。
4. **`goheader`**：删除 `template-path: ”“`（中文弯引号，且与 `template` 互斥）。`goheader` 已在 `disable` 列表中，无行为影响。
5. **`exhaustruct_v5`（已按用户答复定稿）**：`default: all` 会同时启用它，而 `exhaustruct` 自 v2.13.0 起被标记废弃。
   - v3 的 `include` 是**白名单**（只检查匹配的类型），用户配的两条正则在本仓库匹配不到任何类型 → 实际不检查。
   - v5 的 `enforce-patterns` 语义不同，是**追加必检类型**，默认检查全部结构体；只有 `ignore-patterns` 能缩小范围。实测把 v3 的 include 原样搬到 `enforce-patterns` 仍产生 127 条告警。
   - **当前处置**: 设 `exhaustruct_v5.ignore-patterns: ['.*']`，复现 v3 白名单「本仓库不检查」的等价效果。
   - **为什么不能直接补全字段**: `urp.Type` / `urp.Method` 是协议描述类型，按 `Class` 只填相关字段（interface 只有 Name，struct 才有 Fields，enum 才有 Values）。强制补 `Elem: nil, Base: nil, Fields: nil, Values: nil` 只会增加噪音并掩盖「这个 Class 不该有这些字段」的语义。
   - **结论**: 用户选择维持现状（见本节开头「定稿」），不改为按名单启用。复议触发点同上。

**状态注记（2026-11-23）**: 本节引用的 `urp.Type` / `urp.Method` 已随类型系统抽离移居 `internal/unotype`（D20）；lint 配置决策本身不受影响，原文保留。

### Q12 [已解决·已核验] 稀疏检出补齐 `cppuhelper` / `remotebridges` / `ridljar` / `sal`

**用户答复（2026-11-15 & 2026-11-17）**: 2026-11-15 授权「q12 允许」检出三模块；2026-11-17 授权「彻底闭环」追加检出 `sal` 模块。

**已执行**:
1. 在 `references/libreoffice/core` 内 `git sparse-checkout add cppuhelper remotebridges ridljar sal`（只读参考，不提交）。
2. 新增可读文件涵盖 `sal/rtl/uri.cxx`、`sal/inc/rtl/uri.hxx`、`cppuhelper/source/unourl.cxx`、`remotebridges/source/unourl_resolver/unourl_resolver.cxx`、`ridljar/com/sun/star/lib/uno/bridges/java_remote/*.java`。基线 commit 仍为 `34554daa75201720d66f503661ab6a6ea558eb73`。

**核验结论**: `internal/uno/url.go` 已逐行对照官方实现。结合 `unourl.cxx` 与 `sal/rtl/uri.cxx`，核验结论全面闭环：

| 项 | 官方依据 | 核验结果 |
|---|---|---|
| 对象名字符集 | `unourl.cxx:218-224` | **完全一致**（字母数字 + `! $ & ' ( ) * + , - . / : = ? @ _ ~`）。新增 `TestParseURLObjectNameCharset` 锁定全集 |
| 描述符名/参数键 | `unourl.cxx:68-106` | 一致：`isAsciiAlphanumeric` + `toAsciiLowerCase` |
| 重复参数 | `unourl.cxx:111-118` | 一致：报错 |
| 破损 `%HH` 转义 | `sal/rtl/uri.cxx:82, 209, 596` | 一致：`%` 后面若非 2 位十六进制（如 `%zz` 或尾部孤立 `%`），归为 `EscapeNo`，直接原样拷贝字符 |
| **参数值字符集** | `unourl.cxx:108-121` | **偏差已修正**：`STATE_VALUE` 只在 `,` 或结尾终止，**不校验值字符**。我们原先拒绝空格等字符，比官方更严 → 会拒绝 LibreOffice 本身接受的 URL。已删除 `isValueChar` 与该校验；`host=bad host` 用例从「拒绝」移到新增的 `TestParseURLValuesAreNotCharsetValidated` |
| **host 缺省值** | `connector.cxx:100-103` | **偏差已修正**：官方用 `hasParameter`，缺 host 时默认 `localhost`；我们原先直接报错。改为按 map 键存在性判断（精确对应 `hasParameter`，故显式 `host=` 仍保持空值）。新增 `TestSocketAddrHostDefault` |
| port 范围 | `connector.cxx:104-106` | **刻意保留更严**：官方 `toInt32()` 直接强转 `sal_uInt16`，不校验且会截断（`port=70000` 会静默连到 4464）。我们拒绝 1~65535 之外的值，属 fail-fast，已在代码注释记录理由 |
| TCP_NODELAY | `connector.cxx:120-127` | **非问题**：官方对 `tcpnodelay!=0` 或 host 为 `localhost`/`127.0.0.*` 开启。Go 对所有 TCP 连接默认已 `setNoDelay(fd, true)`（`GOROOT/src/net/tcpsock.go:290`），loopback 优化天然满足，无需加代码 |
| 初始对象解析链 | `unourl_resolver.cxx:84-116` | 一致：`UnoUrl` → `Connector.connect(连接描述符)` → `createBridge(协议描述符, conn)` → `getInstance(对象名)`，对应 `uno.Dial` → `urp.Dial` → `Handshake` → `newSession/resolveInitial` |
| **非 ASCII 原生字符** | `sal/rtl/uri.cxx:79, 209, 597` | **完全一致**：直接传入的原生非 ASCII 字符（如中文 UTF-8）被 `readUcs4` 视为 `EscapeNo`，经 `writeUcs4` 原样输出 |
| **多字节 UTF-8 转义** | `sal/rtl/uri.cxx:94-141, 588` | **已升级对齐**：连续 `%HH%HH...` 匹配 2/3/4 字节 UTF-8 首字节与 continuation 字节（高位 `8..11`），校验 scalar 与非 overlong 后合成为 Unicode 字符写入 |
| **非法 UTF-8 转义 fallback** | `sal/rtl/uri.cxx:142, 224, 606` | **已升级对齐**：遇到无法组成合法 UTF-8 字符的 `%HH`（如 `%FF`、`%E4%31` 非法后续、overlong 序列、surrogate 码点），仅消耗首个 `%HH` 并由 `writeEscapeOctet` 转为规范大写 `%HH` 原样输出，后续字符继续解析 |

**按 YAGNI 省略**: 不实现 `tcpnodelay=0`（重新启用 Nagle）。它只影响延迟不影响协议语义，v1.0 无此需求；Go 默认值已是更优选择。

**代码与测试升级**:
- `internal/uno/url.go` 升级 `unescape` 状态机，严格对齐 `sal/rtl/uri.cxx:75-143, 562-615` 的状态转移。
- `internal/uno/url_test.go` 新增 `TestUnescapeOfficialRtlUriConformance`（涵盖 40+ 种标准 ASCII、多字节 UTF-8、原生中文/Emoji、截断破损、非法 lead/continuation、overlong、surrogate 序列）与 `TestParseURLWithNonASCIIAndEscapes`。
- **Q12 残留彻底关闭**。

**验证**:
- `make check` 全绿（lint-config / build / vet / test / race / lint → `0 issues.`）。
- 真实 Runtime 回归（LibreOffice 26.8.3.1，独立 profile `/tmp/lo-go-sdk-m0-profile`、端口 2002）:
  `LO_TEST_ENDPOINT=127.0.0.1:2002 go test ./uno/ -run TestM0RealLibreOffice -count=1` → PASS；
  缺省 host 路径 `LO_TEST_ENDPOINT='uno:socket,port=2002;urp;StarOffice.ComponentContext'` → 同样 PASS，
  两次 `getAvailableServiceNames` 均为 978 个服务、sha256 `ddf5a0dd…c5890`，与修改前一致。

---

## 3. M0/M1 交付与验证快照

> 2026-11-15 的阶段记录。下方路径、依赖与实测范围以当时提交为准。现行包布局见 D15、D20，后续里程碑验证见 §6。

当时的交付包括以下代码。

| 包 | 文件 | 内容 |
| --- | --- | --- |
| `urp` | `typeclass.go` `type.go` | TypeClass、Type/Method/Field 描述、Registry 与按名解析 |
| | `encode.go` `decode.go` | 值与类型编解码（对照 `marshal.cxx` / `unmarshal.cxx`） |
| | `cache.go` | 写侧 LRU(256) / 读侧定长数组，type/OID/TID 各一套 |
| | `message.go` `reader.go` `writer.go` | 8 字节块头、短/长头、请求/回复 flags、消息边界 |
| | `handshake.go` | 协议属性协商状态机与 CurrentContext |
| | `conn.go` | Dial/Handshake/Call/Release/Close、读写协程、并发与取消 |
| `uno` | `url.go` | UNO URL 解析（socket → `host:port`） |
| | `interfaces.go` | FR-01 引导链接口/类型/异常注册表与 functionId 表 |
| | `object.go` | 远程对象：QueryInterface / Call / Release |
| | `session.go` | Dial、初始对象解析、ServiceManager、Desktop、引用回收 |

测试文件与实现同目录：`urp` 有 `cache_test.go` / `codec_test.go` / `message_test.go` / `conn_test.go` / `realwire_test.go`；`uno` 有 `url_test.go` / `interfaces_test.go` / `session_test.go` / `integration_test.go` / `wirecapture_test.go`。

当时使用以下环境变量启用集成测试，未设置时由测试跳过。纯 Go 单元测试无需 LO。

| 变量 | 作用 |
| --- | --- |
| `LO_TEST_ENDPOINT` | 启用 `TestM0RealLibreOffice`；接受完整 UNO URL 或裸 `host:port` |
| `LO_CAPTURE_DIR` | 与上者同时设置才启用 `TestCaptureRealWire`，指定 hex 输出目录 |

`realwire_test.go` 的向量已内嵌，**不需要 LO 即可运行**，属常规单元测试。

**验证结果**（2026-11-15，本机 go1.27.4 darwin/arm64，LibreOffice 26.8.3.1）:

- `make check` 全绿：`lint-config` / `CGO_ENABLED=0 go build` / `go vet` / `go test` / `go test -race` / `golangci-lint run` → `0 issues.`
- `go test -race -count=2 -timeout 300s ./...` 通过（无 flaky）。
- `golangci-lint fmt` 后 `gofmt -l` 无输出。
- 零第三方依赖：`go.mod` 无 require，无 `go.sum`（A5）。
- **M0 门槛对真实 LO 通过**，并与官方 Java UNO 客户端交叉验证一致（第 5 节）。
- **真实字节流 golden 向量通过**：`go test ./urp/ -run TestReal -v -count=1`（Q5）。

**M0/M1 交付时尚未覆盖的内容**

- 26.2.x 兼容下限**未测**：本机只有 26.8.3.1，AC-019 的版本矩阵仍待 CI 落地（Q10）。
- `loadComponentFromURL` / `storeToURL` **未实际调用**：M0 只走到 `queryInterface(XComponentLoader)`，
  真实文档转换链路属 FR-03 / M2，尚未实现也未验证。
- 非 PDF 目标（docx/xlsx/pptx 等）的 Filter/Type 属性集**未实测**（Q4 仍待办部分）。
- `Flags` 位值与 `DocumentService` 判定的**跨版本稳定性**未验证（R3）。
- `close(false)` 被 veto、超时摘除、重连残留任务等失败路径（R4/R5）**未验证**，属 M2/M3。
- FR-03 起的转换 API、池、流式、CLI 转换子命令**未实现**（D7）。
- 内嵌 golden 向量未覆盖 `getAvailableServiceNames` 的完整 978 项回复字节（Q5 诚实边界）。

---

## 4. 变更记录

| 日期 | 变更 |
| --- | --- |
| 2026-11-15 | 建立本文件；登记 Q1（M0 阻塞）与 D1~D7；开始 `internal/urp` 实现。 |
| 2026-11-15 | 完成 `internal/urp` + `internal/uno` 及单元测试；补齐 `Makefile`；修复 `.golangci.yaml` schema；`make check` 全绿。新增 D8~D13、Q11~Q12，修正 Q9，补充 D4 对照表与第 3 节验证状态。 |
| 2026-11-15 | 补上 D6 承诺但缺失的 `LO_TEST_ENDPOINT` 门控集成测试 `TestM0RealLibreOffice`（AC-001 可自动化部分）；验证门控 SKIP/生效两种路径；`make check` 仍全绿。 |
| 2026-11-15 | 用户安装本机 LibreOffice 26.8.3.1，**M0 门槛通过**并与官方 Java UNO 客户端交叉验证一致；实测 FilterFactory/TypeDetection 属性集（Q3/Q4 关闭）；抓取真实字节流并落地 golden 向量（Q5/R1 关闭）；Q6 确认。新增第 5 节 M0 报告，修正 Q1/D4/D7 与第 3 节状态。 |
| 2026-11-15 | 处理用户在本文档中的三处批注：**Q2「导出」**→ `uno`/`urp` 移出 `internal/` 成为公开包，修订 D1，登记与 AGENTS.md/H6 的冲突待授权；**Q8「追加 iter.Seq2」**→ 流式定为 channel + `iter.Seq2` 双形态（M3 实现）；**Q10「GitHub Actions + 找现成组件」**→ 调研确认无可用现成 Action，官方归档可精确锁 26.8.3 / 26.2.7，给出 CI 建议形态。`make check` 全绿。 |
| 2026-11-15 | 处理用户「q11 配置暂时保留维持现状 / q12 允许」：Q11 定稿为暂时接受并写明复议触发点；执行 sparse-checkout 补齐 `cppuhelper`/`remotebridges`/`ridljar`，逐行对照 `unourl.cxx` 与 `connector.cxx` 核验 URL 解析，**修正 2 处真实偏差**（参数值字符集过度校验、host 缺省值），保留 port 严格校验并记录理由，核验 TCP_NODELAY 为非问题；新增 3 个测试。`sal` 未授权检出，非 ASCII 值行为标为未核验。`make check` 全绿。 |
| 2026-11-15 | **M2 完成**：定稿 `docs/spec/spec-001-m2-minimal-conversion.md`；落地 `ConfigNode`、不可变能力快照（`DiscoverCapabilities`）、纯函数 Filter 解析（`ResolveFilter` + 4 个稳定错误类别）及确定性单测；真实 Runtime 集成测试补齐三类文档转换（DOCX/XLSX/PPTX→PDF，中文/空格/`#` 输入输出路径）。`make check` 全绿（含 race）。详见第 6 节。 |
| 2026-11-15 | **D14**：用户批准 `docs/design.md` 为 v1.0 统一技术设计基线（Standalone 进程管理、允许 x/crypto、增量 API 布局）。同步修订 `AGENTS.md` 三处约束；开始按 design Gate 1~4 补充 `transport/`、根包 `loconvert` API、`internal/runtime/`。 |
| 2026-11-16 | **代码审查修复轮文档同步**：新增 D16（RSS/MaxMemoryBytes 回收延期）、D17（根 SDK 补齐 P0 暴露：Limits/Stream/Health/Reconnect、Runtime/RefreshCapabilities/Metrics、流式字段、ConvertStream 关闭语义、RetryPolicy fail-fast）、D18（Platform 留空，H8）；Q7 定案为 fail-fast。同步 deployment/release/sdk-guide/streaming/architecture/protocol/m4-bench-report 至最终根 API；design.md §19 补 RSS 延期现状注记；prd-001-fr-ac 追踪矩阵补实现状态补记；`.golangci.yaml` goheader 模板由 MIT 修正为 Apache-2.0。见 §6.11。 |
| 2026-11-17 | **Q12 彻底闭环**：用户授权检出 `sal` 模块，研读 `sal/rtl/uri.cxx:75-143, 562-615` 对照 `rtl_uriDecode` 与 `writeEscapeOctet` 解码状态机；升级 `internal/uno/url.go` 的 `unescape` 状态机精确对齐官方原生非 ASCII 透传、多字节 UTF-8 转义与非法转义 fallback 大写 `%HH` 机制；在 `internal/uno/url_test.go` 补齐 40+ 边界单测，`make check`/`purego` 全绿，Q12 残留正式关闭。 |
| 2026-11-18 | **D19**：Task 终态枚举落地（方案 C）——根包 `loconvert.TaskStatus`（Unknown 零值/Succeeded/Failed/Canceled，只暴露终态）+ `Result.Status`；Unknown 口径为「storeToURL 派发后未确认」，优先于 Canceled/Failed，不盲目重试。错误码 20→21：新增 `INTERNAL_ERROR` 兜底，`EXECUTION_UNKNOWN` 收窄为引擎无法分类的执行结果；`Metrics.TasksUnknown` 为 `TasksFailed` 子集，日志新增 `task_status`。design.md §8.7/§11.3/§13、design-landing、sdk-guide、architecture、deployment、streaming、prd-001-fr-ac C.2 同步。 |
| 2026-11-20 | **M6 交互处理器完成**：W0 协议 spike 实测回填（§6.12）、W8 CFB 兜底正式基准（§6.13）；落地 URP 双向基础设施、`internal/interaction`、SDK/CLI 策略注入与 `WRONG_PASSWORD` 公共码；修复 `codeOf` 优先级与 legacy `.doc` 误判。显式登记对 A13 1:1 契约与「不新增 Code/哨兵」的偏离，以及 85% 覆盖率门槛的历史未达标现状。`make check` / `make cross` 全绿，覆盖率 78.6%（与 M5 基线持平），详见 `docs/reports/m6-interaction-report.md`。 |
| 2026-11-18 | **D19 审查修订**：移除 `uncertainStage` 不可达 `OpCleanup` 分支与 `mapResult` 不可能状态覆盖（`Err == nil` 强制 Succeeded）；Unknown 口径措辞修正为「即将派发」（标志调用前置位，偏保守），op 集合收窄为 export/close/finalize，补充 finalize 阶段本地写入不确定语义。design.md §8.7/§11.3、sdk-guide §3.2、design-landing §4 同步；CLI 失败行格式串消重（输出逐字节不变）。 |
| 2026-11-21 | **架构复核 Phase 0/1 修复完成**：源=目标保护、读侧 TOCTOU、批次 deadline、`NewWithContext` 四项阻断修复验证落地；新增脚本化 URP 传输测试将覆盖率提升至 86.4%（≥85% 门禁）；落地 `replaceFile` fsync、类型化协议错误分类、`Pool.Close` errors.Join、并发拨号 + 明确全有或全无启动语义。`make check` / `make purego` / `make cross` 全绿，详见 §6.14。 |
| 2026-11-22 | **Phase 1 收尾 + Phase 2 完成**：`runIO` 泄漏可观测（Metrics.IOLeaks）、根 Request 类型化字段、并发准入单层化与 prefetch 解耦、root 去除 worker/platform 直接依赖、删除 remote 死字段并统一默认值来源、`architecture.md` 重写。`make check` / `make purego` / `make cross` 全绿，覆盖率 86.3%，详见 §6.15。 |
| 2026-11-22 | **审查问题修复**：修复 8 项审查发现（prefetch 根包校验、启动错误码、目录 fsync 降级、URP 兜底回复、交互日志权限/错误处理、策略校验顺序、测试断言），`make check` / `make cover` / `make purego` / `make cross` 全绿，详见 §6.16。 |
| 2026-11-22 | **架构复核 Phase 3 完成**：导出看门狗退避 + URP `frame` 缓冲池复用；worker 级 Metrics（准入/Worker/导出耗时维度）与日志级别调整；能力刷新并发化；SSH 连接复用评估结论为保持每 Worker 独立连接并文档化容量口径。`make check` / `make cover` / `make purego` / `make cross` 全绿，详见 §6.17。 |
| 2026-11-22 | **第二轮代码审查修复**：修复 `ConvertBatch` 派发 nil 任务 context 导致的进程级 panic（HIGH），并修正 `ActiveTasks` 批量路径统计、启动期错误码文档、日志文件权限收紧、URP 关闭时帧归还、交互日志 flag 提示；新增回归测试，`make check` / `make cover`（86.4%）/ `make purego` / `make cross` 全绿，详见 §6.18。 |
| 2026-11-22 | **B2 读侧 TOCTOU 加固**：校验时捕获的规范路径与文件身份（`sourceRef`）贯穿到加载前，`verifySource` 用 `Lstat/Stat/SameFile` + 白名单再解析复核符号链接/inode 替换，复核点下移到 `LoadComponent` 前一刻；新增交换回归测试，详见 §6.19（含无法完全消除的窗口说明）。 |
| 2026-11-22 | **CLI flag/位置参数交错**：标准库 `flag` 遇到首个位置参数即停止解析，导致 usage 示例中的 `convert SRC DST --format F` 报 `requires SRC DST`。新增 `reorderArgs` 让 flag 可出现在位置参数前后，`--` 仍可终止解析；convert/batch 的 arity 报错改为指出实际参数数量与正确写法。详见 §6.20。 |
| 2026-11-22 | **CLI 默认 standalone**：`cliConfig` 默认 `ModeStandalone`（CLI 自行发现/启动/管理本地 LO），新增全局 `--remote` 开关切回 `ModeRemote`；`-e/--endpoint` 与 `LO_ENDPOINT` 仅在 `--remote` 下生效。同步 usage/子命令说明、测试与部署契约；FR-11「CLI 从不启动 LO」的原始约束收窄为 `--remote` 路径，详见 §6.21。 |
| 2026-11-22 | **取消薄包装（C2 调整）**：保持根包 `errors.go` 直接 `errors.Is(err, platform.ErrNotFound)`，不恢复 `internal/runtime/errors.go`；根包允许直接依赖 `internal/platform` 哨兵，不再为隐藏 internal 依赖添加单表达式包装函数。规则写入 `AGENTS.md` 开发原则 12，同步 `architecture.md` C2 与 §6.14 验收口径，详见 §6.22。 |
| 2026-11-22 | **审查 LOW 项修复**：usage 示例补 `--remote`（避免照抄示例时 `-e` 被静默忽略）；`version` 单测不再拉起真实 LO（只验证 `--remote` 不可达端点）；恢复错误码 M6c / `ErrInternal` 意图注释；`interaction` 重命名残留的 Handler 文案与测试名同步为 Interaction（基准报告引用一并更新）。详见 §6.23。 |
| 2026-11-23 | **D20**：UNO 类型系统抽离为 `internal/unotype`（方案 B，取代 D2 归属结论，闭环 D15 对 design.md §16 的未登记偏离）；D2 标记 [已修订]。Registry 链 unotype→urp→uno，`NewConn`/`Dial`/`DialConn` 接受 `*unotype.Registry`；XCurrentContext/RemoteError 留 urp，Lookup 错误前缀不变，官方向量与安全测试断言零改动。`make check` / `make cover`（87.1%，unotype 100%）/ `make purego` / `make cross` 全绿。AGENTS/design §16/architecture/protocol/prd-002 同步，design-landing 追加状态注记；prd-001/spec/reports 保留为决策时基线（差异见 D20 同步清单）。 |
| 2026-11-24 | **D21**：`interaction` 保持独立包（Q3 闭环，对照官方 binaryurp 通用分发 / comphelper·uui 职责划分）；加密兜底探测 `ProbeEncrypted` 迁入 `internal/container`、`setPassword` 方法描述归 `uno.SetPassword`（兑现 AC-034 单一真值源）；按所有权合并文件（fileurl→url、load→session、health→pool/option、spike 测试并入 integration 等，行为零变化）。修复合并引入的 17 处 `funcorder`。build/vet/test 全绿、`make lint` 0 issues；protocol.md 更新当前事实，spec/prd/reports 旧路径保留为决策时基线（详见 D21 同步清单）。 |
| 2026-11-24 | **D22**：文档分类下沉 `internal/container`（`Classify`/`Class` 词汇），与 `ProbeEncrypted` 共用 `walkCFBDirectory`/`openBoundedZip`/`readBoundedEntry` 骨架，消除 4 处边界常量分叉（统一取 probe 的 8 MiB 目录上限，对 classifier 安全）；`engine/sourceclass.go` 瘦身为纯族映射层，删除 `classifySource` 薄包装。测试随实现迁移（`TestClassify` 入 container、`TestServiceFamilyConsistency` 留 engine）。`make check` 全绿、`make lint` 0 issues、覆盖率 87.3%→87.4%（container 91.1%→95.4%）；architecture.md 更新包职责表，历史文档旧路径登记为决策时基线（详见 D22 同步清单）。 |
| 2026-11-24 至 2026-11-25 | 完成 Runtime、Worker、引擎、UNO/URP、SDK 与 CLI 审查修复。接入 `PROCESS_EXITED` 映射并登记 `XInteractionHandler2`，保留加载失败的远程异常链。详见 §6.26。 |
| 2026-12-11 | 回填 LibreOffice 26.2.7.2 CI 实测结果（运行 `48538321165`），按方案 A 将 CI 矩阵中的 26.2.7.2 升级为硬门禁，登记 26.2 EOL 后的 27.2.0 替换策略并同步全量兼容文档。详见 §6.27。 |
| 2026-12-11 | 落地 85% 覆盖率自动门禁（方案 1A：`make cover-check` 接入 `make check` / CI / release）；A4 将根包 `Request.ReadOnly` 默认值统一为 `true`（与 CLI 及 `design.md §14.1` 对齐）；A5 确认维持 `Config` 公开结构与值传递；A2 采纳方案二移除 `Request.Options` 并新增顶层导出扩展 `Request.StoreOptions` 与 CLI `--store-options`（配齐安全/保留键边界、根包前置 `ValidatePropertyMaps` 与 `maps.Clone` 隔离）。Q11 暂不改动。详见 §6.28。 |
| 2026-12-29 | **D23**：`OutputFormat` 条件选填（`FilterName` > `OutputFormat` > `OutputPath` 后缀，冲突/缺失报 `INVALID_CONFIG`，不做输出内容魔术探测）；`loctl convert` 的 `--format` 在 `DST` 带后缀时可省略，`batch` 契约不变；`ResolveFilter` 新增 `TypeDetection.Preferred`（`Filter.TypePreferred`）与 `PREFERED` 位三级消歧，顺带修复显式 `docx` 在真实 LO 上的歧义报错。详见 D23 与 §6.36。 |

---

## 5. M0 可行性验证报告（AC-001）

- 日期: 2026-11-15
- 结论: **通过**。FR-01 的统一 M0 标准全部满足，FR-03 起的一票否决范围解除。
- 依据: PRD 主文档 §6 里程碑表 M0 行、`prd-001-fr-ac.md` FR-01 与 AC-001。

### 5.1 环境

| 项 | 值 |
| --- | --- |
| LibreOffice | `26.8.3.1`，build `861effc5289d539f15c4c18d1ba8579ffd78728b`（PRD A3 主线 26.8.x） |
| 平台 | darwin/arm64，macOS 27.2.0 |
| Go | `go1.27.4 darwin/arm64`；`go.mod` 声明 `go 1.26`（H1） |
| 官方源码基线 | `references/libreoffice/core` @ `34554daa75201720d66f503661ab6a6ea558eb73` |
| endpoint | `127.0.0.1:2002`，独立 profile `file:///tmp/lo-go-sdk-m0-profile` |
| 启动方 | 人工/测试侧执行 `soffice`；**SDK 代码不启动 LO**（H3） |
| 第三方依赖 | 无（`go.mod` 无 require，无 `go.sum`，A5） |

### 5.2 AC-001 逐项判定

| AC-001 要求 | 结果 | 证据 |
| --- | --- | --- |
| 指定版本 LO 已监听 URP | 通过 | `lsof -nP -iTCP:2002 -sTCP:LISTEN` → soffice PID 2768 |
| Go 完成 FR-01 完整会话初始化 | 通过 | TCP → 握手/CurrentContext 协商 → 解析初始对象 → `queryInterface(XComponentContext)` → `getServiceManager` → `createInstanceWithContext(Desktop)` → `queryInterface(XComponentLoader)` |
| 一次无参、简单返回值的 UNO 调用 | 通过 | `XMultiComponentFactory.getAvailableServiceNames()`，无参，返回 `sequence<string>` |
| 返回值与官方 SDK 客户端一致 | 通过 | 同一 Runtime 上两侧均 **978** 项，排序后换行连接的 SHA-256 **逐字节相同**（5.3） |
| 连接可正常关闭 | 通过 | `Session.Close()` 返回 `nil`；关闭后再调用返回 `urp.ErrClosed` |
| 报告记录能力表数据来源实测结论 | 通过 | 5.4，Q3/Q4 |
| 报告记录固定向量来源 | 通过 | 5.5，Q5 |

### 5.3 交叉验证（官方 SDK 客户端）

**对照客户端选择**: 先尝试 LibreOffice 自带的 pyuno，但本机 macOS 将
`LibreOfficePython` 直接 SIGKILL（exit 137，即使只执行 `print("hello")`；签名有效，
TeamIdentifier `7P5S3ZLCN7`，hardened runtime），系统 python 3.9.6 与 `pyuno.so`（3.13）ABI 不兼容。
改用 **LibreOffice 自带的 Java UNO remote bridge**（`jurt` / `ridl` / `unoil` / `java_uno` / `juh`），
它是官方 URP 的**独立实现**，满足 FR-01「与官方实现交叉验证」。

Go 侧（`TestM0RealLibreOffice`，`-count=1` 非缓存运行）:

```
session established: context OID 107b16880;gcc3[0];3b5bc598df374355b6b0d96db3d3591
desktop OID 7b411d9b80;gcc3[0];3b5bc598df374355b6b0d96db3d3591 as com.sun.star.frame.XComponentLoader
getAvailableServiceNames: 978 services, sha256(sorted, newline-joined)=ddf5a0ddb65211b554efe0ef08f9af868829aed1b77bd3e825bcc32cd45c5890
--- PASS: TestM0RealLibreOffice (0.01s)
```

官方 Java 客户端（同一 endpoint、同一 Runtime）:

```
resolved context: [Proxy:992136656,107b16880;gcc3[0];3b5bc598df374355b6b0d96db3d3591,Type[com.sun.star.uno.XComponentContext]]
978 services, sha256=ddf5a0ddb65211b554efe0ef08f9af868829aed1b77bd3e825bcc32cd45c5890
desktop present: true
XComponentLoader queryInterface ok: true
```

**判定**: 服务数量、排序后 SHA-256 指纹、context OID 三项完全一致 → AC-001 的「返回值与官方 SDK 客户端一致」成立。

对照客户端为测试侧临时程序，置于 `/tmp/m0java/`，**不提交进仓库**（不属于 SDK，也不引入依赖）。
复现命令:

```bash
J=/Applications/LibreOffice.app/Contents/Resources/java
F=/Applications/LibreOffice.app/Contents/Frameworks
CP="/tmp/m0java:$J/juh.jar:$J/jurt.jar:$J/ridl.jar:$J/unoil.jar:$J/java_uno.jar"
javac -cp "$CP" -d /tmp/m0java /tmp/m0java/M0OfficialClient.java
java -Djava.library.path="$F" -Dcom.sun.star.lib.loader.path=/Applications/LibreOffice.app/Contents \
  -cp "$CP" M0OfficialClient 127.0.0.1:2002
```

### 5.4 能力表数据来源实测结论（H8 / R2 / R3）

用官方 Java 客户端对同一 Runtime 调用 `FilterFactory.getByName` 与 `TypeDetection.getByName`，
逐字段记录运行时类型。完整属性表见 **Q3**（过滤器）与 **Q4**（类型）。要点:

1. `getByName` 返回 `sequence<PropertyValue>`，不是 `XPropertySet`。
2. `Flags` 是 **`long` 位掩码**；三个 PDF 导出过滤器均为 `524354 = EXPORT|ALIEN|STARONEFILTER`。
3. **`FilterFactory` 不含 `Extensions`，也不含 `ExportExtension`**；扩展名线索只在
   `TypeDetection` 的 `Extensions`（`sequence<string>`，实测 `["pdf"]`）。
4. 能力表必须**两跳联合**：`FilterFactory.getByName(f).Type` → `TypeDetection.getByName(t).Extensions`。
5. 三个 PDF 导出过滤器共享同一 `Type`，`Extensions` 无法区分文档种类；区分靠 `DocumentService`。

以上均为**运行时实测**，不是 IDL 推导，满足 H8。位值常量与判定算法按 R3 移交 SPEC 定稿。

### 5.5 固定测试向量来源（R1）

已从真实 LibreOffice **抓取参考字节流**并内嵌为 golden 向量，详见 **Q5**。
`urp/realwire_test.go` 的 3 条向量全部取自官方实现产出的字节，断言值可在 hex  dump 中独立核验，
其中一条专门证明读侧 OID 缓存复用。抓取工具 `uno/wirecapture_test.go` 双环境变量门控，
生产代码不记录流量。

**结论**: FR-01「固定测试向量须取自官方实现产出的参考字节流或与官方实现交叉验证」的两个分支**均已满足**，
不再是「仅自编码自解码 round-trip」。

### 5.6 M0 未覆盖、留给后续里程碑的项

- 真实文档加载/导出（`loadComponentFromURL` / `storeToURL`）→ FR-03 / M2。
- 26.2.x 兼容下限复测 → AC-019 / CI（Q10）。
- 失败路径：close veto、超时摘除、重连残留 → R4/R5，M2/M3。
- 非 PDF 目标的 Filter/Type 属性集 → M2。

### 5.7 测试实例处置

M0 使用独立 profile + 独立端口的 headless 实例（PID 2768）。验证完成后关闭该实例。
本机另有用户自己的 LibreOffice 进程（PID 77756，启动时间早于测试实例），**未触碰**。

---

## 6. M2 最小转换链路验证报告（FR-03~FR-05）

- 日期: 2026-11-15
- 结论: **通过（M2 范围内）**。能力探测、自动 Filter 解析、DOCX/XLSX/PPTX → PDF、
  中文/空格/`#` 路径、文档关闭均对真实 LibreOffice 26.8.3.1 验证成功。
- 依据: `docs/spec/spec-001-m2-minimal-conversion.md`（M2 定稿规格）、PRD FR-03~FR-06、AC-002~AC-007、AC-021~AC-023。
- 明确边界: M3 的 `converter.New/Convert`、Worker 池、CLI、流式、veto 处置、26.2.x 矩阵**未实现/未验证**。

### 6.1 环境

同 5.1（LibreOffice 26.8.3.1、`127.0.0.1:2002`、独立 profile）。集成测试均
`LO_TEST_ENDPOINT` 门控；SDK 不启动 LO（H3）。

### 6.2 实测结论

| 项 | 结果 | 证据 |
| --- | --- | --- |
| `ConfigNode` 官方路由 | 通过 | `ConfigurationProvider → createInstanceWithArguments(ConfigurationAccess, nodepath) → queryInterface(XNameAccess)`；`/org.openoffice.Setup/Product` 返回 11 个属性，`ooName=LibreOffice`、`ooSetupVersionAboutBox=26.8.3.1`（`TestM2ConfigAccess`） |
| 完整能力快照 | 通过 | `FilterFactory` 实测 **252** 个 Filter；`writer_pdf_Export` Flags=`0x80042`（EXPORT\|ALIEN\|STARONEFILTER，与 M0 实测一致）、Type=`pdf_Portable_Document_Format`、Extensions=`["pdf"]`（`TestM2CapabilityProbe` / `TestM2DiscoverCapabilities`） |
| 自动 Filter 解析 | 通过 | 对加载后 `getSupportedServiceNames` 做精确相交 + 规范化匹配：` .PDF ` → Writer `writer_pdf_Export` / Calc `calc_pdf_Export` / Impress `impress_pdf_Export`；快照按 Name 排序、访问器深拷贝（`TestM2DiscoverCapabilities`、纯解析单测 14 例） |
| 三类文档转 PDF | 通过 | DOCX 18207 B、XLSX 16274 B、PPTX 14667 B，均 `%PDF-` 开头（`TestM2ConvertOfficeDocumentsToPDF` 三个子测试） |
| 特殊字符路径 | 通过 | Writer 输入复制到 `中文 素材#目录/样 本#1.docx`（中文+空格+`#`），输出 `中文 输出#1.pdf`；加载导出均成功（AC-003） |
| 文档关闭 | 通过（正常路径） | 每个子测试注册 `t.Cleanup(close(false))`，成功路径显式 `close(false)`（AC-004 成功侧；veto 属 AC-024/M3） |
| `make check` | 通过 | `lint-config` / build / vet / test / **race** / lint → `0 issues.` |

### 6.3 关键事实与取舍

1. **BuildID 留空**：`/org.openoffice.Setup/Product` 无 BuildID 属性；官方 BuildID 来自
   Runtime 安装目录 `version.ini/versionrc`，属客户端本地文件，不得冒充远程事实。
   `RuntimeInfo.BuildID` 保持空串，测试断言非空即失败。
2. **DEFAULT 位**：26.8.3.1 上每个文档服务对 PDF 只有唯一 EXPORT Filter，DEFAULT 消歧
   路径（`ErrAmbiguousFilter`）仅由单元测试覆盖，真实 Runtime 未触发。
3. **错误线索**：`ErrUnsupportedFormat` 附当前文档服务内**规范化后**的可用 Format 列表
   （排序去重），与用户输入同一规范化规则，可直接复制回用。
4. **探测失败即报错**：空 FilterFactory / 缺属性 / 错型均返回含服务名、条目与属性
   上下文的错误，不降级为空表、不误报 `ErrUnsupportedFormat`（AC-023）。

### 6.4 仍为后续的里程碑

- `converter` 业务 API、Worker 池/超时/重连、Batch、CLI、流式 → M3（Q8 双形态签名届时定稿）。
- `close(false)` veto 处置、密码文档交互 → M3/M4。
- 26.2.x 兼容下限复测 → AC-019 / CI（Q10）。
- `uno` 底层错误 → `converter.Error` 的映射在 M3 统一，不另建第二套错误体系。
### 6.5 M3 转换链路验证报告（AC-011~023）

> **M6 偏差登记（2026-11-20）**：本节所述错误码/哨兵 1:1 契约（A13）在 M6 新增 `CodeWrongPassword`/`ErrWrongPassword` 后不再严格 1:1，已按 PRD-002 §7.1 在 `errors_test.go` 的 `TestErrorSentinelsOnePerCode` 表中登记新码，偏离理由与影响范围见 §6.13。

- 日期: 2026-11-15
- 结论: **通过（M3 范围内）**。`converter` SDK、`pool` 调度层、`cmd/loctl` CLI、
  批量/流式、重连生命周期均对真实 LibreOffice 26.8.3.1 验证通过；10/10 集成测试全绿。
- 依据: `docs/spec/spec-002-m3-sdk-pool-cli-stream.md`、PRD FR-03~FR-09、AC-002~AC-011、AC-017~AC-023。
- 明确边界: 版本矩阵、1000 次稳定性、基准报告、CI 双版本交叉编译 → M4/M5。

**核心修复（本会话补完）**
- 探针修复：`ComponentCount` 改用 `createEnumeration`；原子立即 `arbitrate` 改为在健康检查 tick 上运行；`TestDiagProbeAlone` 实证探测后 bridge 存活。
- **load-aborted 分类细化（嗅探证据）**：真实 Runtime 实测证明「加密文档」与「损坏文件」在无 InteractionHandler 时都返回**空引用**（`uno.ErrLoadAborted`），LO 不抛密码异常族，无法仅凭协议层区分。converter 在 load 失败点对源容器做内容嗅探（`converter/sniff.go`）：OLE2 CFB 头（`D0CF11E0A1B11AE1`，ECMA-376 加密 OOXML 包）或 zip 的 `META-INF/manifest.xml` 含 `encryption-data`（加密 ODF）→ `ErrEncryptedDocument`；无证据 → `ErrIO`。已知局限：损坏的传统 `.doc`（同为 CFB）会误报为加密，已文档化。
- **损坏素材定稿**：256×0xFF 垃圾字节与空文件 .docx **会被 LO 文本回退成功导入**（不是失败素材）；确定性失败素材 = 结构合法 zip 但含单个非文档条目（或 `[Content_Types].xml` 为非法 XML），`TestIntegrationBatchWithCorruptItem` 采用前者。
- **分类器补全**：`codeOf` 增加 converter 本地哨兵映射（`ErrInvalidRequest`/`ErrOutputInvalid`/`ErrIO`——此前「源文件不存在」等校验错误落到 INTERNAL）；裸 `ErrLoadAborted`（无证据）改归 `CodeIO`。
- `storeProps` 始终使用 `Overwrite=true`（临时文件预先存在）。`Request.Overwrite` 保留但无实际效应（规格 §2 步骤 8）。

> **状态注记（2026-12-11）**：上句「`Request.Overwrite` 保留但无实际效应」**已过时**。`Overwrite=false` 的双重拒绝已落地（校验期 `refuseExistingDest` fail-fast + 原子替换点复核，见 §6.14 与 §6.28）；2026-12-11 提交 `bac3754` 起 `Request.Overwrite` 为 `*bool`，未设置时默认 `true`。原文保留为历史快照。
- CLI `--overwrite` 已移除（`storeToURL` 始终 `Overwrite=true`）。

**诊断矩阵（原 `uno/diag_password_corrupt_test.go`，实测后按其头部约定删除，结论留档）**

| 素材 | 实测结果 |
| --- | --- |
| 加密 ODT + 无/错密码 | 空引用（load aborted）→ 嗅探有证据 → `ENCRYPTED_DOCUMENT` |
| 加密 ODT + 正确密码 | 加载成功 |
| 256×0xFF .docx / 空 .docx | **加载成功**（LO 文本回退导入） |
| 结构合法 zip、单条非文档条目 | 空引用 → 无证据 → `IO` |
| zip 内 `[Content_Types].xml` 非法 | 空引用 → 无证据 → `IO` |

**偏差登记**（AGENTS.md 约束下的已知差异）
- `hugeParam.sizeThreshold`：80→128（Request/FilterView 按值传递是 API 契约），登记为偏差。
- `nolint` 用法：`fatcontext`（batch.go 每任务独立 ctx 存切片）、`gosec G302/G204`（测试 Chmod 权限、CLI/测试子进程）——均带 specific+explanation。
- `chainedError`：双 `%w`（errorlint 禁止）改为自定义 `chainedError{sentinel, cause}`（`Unwrap() []error` 双链，消息保持 "sentinel: cause"）。

**验证结果（全部真实 Runtime 26.8.3.1）**
- 三类文档转 PDF、字节流输入/输出、加密文档、不支持格式、不可写输出目录、能力/运行时查询、损坏批量、慢消费流、迭代器中断 → **9/9 非破坏性集成测试通过**。
- `TestIntegrationReconnectLifecycle` 通过：kill -9 scratch 实例 → 耗尽策略 Worker 摘除 + `ErrWorkerUnavailable`；respawn 后按 A7 策略重连成功（对象链+能力表重建）→ 转换恢复。测试自带 scratch 实例拉起/清理，不触碰用户进程。
- CLI 实测：`convert` 成功/失败退出码 0/2，损坏文件报 `IO`，不存在文件报 `INVALID_REQUEST`。
- `make check`（lint-config/build/vet/test/**race**/lint）→ **0 issues**。

**M3 遗留项已由 §6.6（M4）结清**：版本矩阵、1000 次稳定性、基准报告 → AC-019/020/030 已完成（26.2.x 按 A3 标注未验证/待 CI）。

**M5 待做**
- CI workflow（含 26.2.x 矩阵 job）、README/SDK 文档定稿、Go Module 发布、交叉编译与 `CGO_ENABLED=0` 全平台校验 → AC-012。
- `TestIntegrationReconnectLifecycle` / `TestStabilityMidFlightDisconnect` 会 kill 端口监听者（设计使然），只能在一次性 scratch 实例上运行。

*报告基于 M3 规格 `docs/spec/spec-002-m3-sdk-pool-cli-stream.md` 与 `docs/prd/prd-001-fr-ac.md`。所有改动未提交（git 仅有 Initial commit）。

---

### 6.6 M4 稳定性 / 版本矩阵 / 三通道基准报告（AC-019/020/030）

- 日期：2026-11-15　|　规格：`docs/spec/spec-003-m4-stability-matrix-bench.md`　|　完整记录：`docs/compatibility.md`、`docs/reports/m4-bench-report.md`。
- 结论：**26.8.3.1 矩阵 PASS；1000 次稳定性 PASS；三通道基准完成**。26.2.x **未验证（待 CI）**，按 A3 不宣称兼容。

**实现增量（最小改动，不改 M3 行为）**
- 新增 `converter/metrics.go`：`Converter.Metrics()` 累计计数器快照（任务 / spilled / staged / buffered / 背压等待 / 在册临时文件），埋点在 `run()`、`task.go` OpLoad、`tempSpace.reserve`、`stage()`；修复首版把 `waitNs` 漏接进快照的缺陷（基准 D 行从 0s 变为实测 1.006s）。
- 新增测试：`matrix_test.go`（FR-16 六步）、`stability_test.go`（1000 次 / 多 Worker / 中途断链 / 超时残留 / 超大文件 / 重复输入）、`bench_test.go`（三通道对照）、`metrics_test.go`（无 LO 单测）。
- 修一个测试设计缺陷：原「超时残留」用 `io.Pipe` 阻塞读，ctx 超时无法打断 `Read` 导致死锁；改用「无限 reader + 小配额」触发可取消的 `reserve()` 背压等待。

**关键实测事实**
- 1000 次：27.04 s / 37 次每秒，SDK 侧与 LO 侧失败均 0，goroutine 5→5，临时文件残留 0；内存锯齿（GC 1→5，峰值 3208 KB，首尾段均值差 +227 KB / +12.6%，无单调增长）。A17 阈值建议已写入兼容性记录。
- 26.8.3.1 矩阵：252 Filter，三类文档 PDF 签名+页数 1，关闭后重复执行 PASS；BuildID 仍为空（M2 结论）。
- 三通道：B/C 各 50 次 spill=50、staged=247 KB、在册峰值 1、结束 0；D 配额压力背压等待 1.006 s。
- **新发现的部署边界**：`TempFileQuota < 并发工作集` 时 `reserve()` 形成 hold-and-wait（可 ctx 取消但不自愈），建议 `quota ≥ MaxWorkers × 典型输入大小`；基准 D 改为白盒占位者，不依赖该死锁构型。
- 26.2.7.2 官方 dmg 存在（HTTP 200）但本机下载 540 s 仅约 5 MB 超时，TUNA/USTC 均无历史归档 → 按 PRD 规则标注未验证，M5 CI 补齐后回填矩阵。

**验证**：`make check` 0 issues（含 race）；真实 Runtime 集成 race、M3 回归、全部 M4 套件（含 kill/respawn 两个测试）通过。

---

### 6.7 M5 发布 / CI / 文档 / AC-012 报告

> **注记（2026-12-22，SPEC-007）**：本节为 M5 时点记录。`.github/workflows/release.yml` 的手工六平台构建、`gh release create` 与 `date` 注入已由 GoReleaser 发布体系替换；当前流程见 `docs/release.md` 与 `docs/spec/spec-007-loctl-cli-goreleaser.md`。原文保留为当时记录。

- 日期：2026-11-15　|　规格：`docs/spec/spec-004-m5-release.md`　|　报告：`docs/reports/ac-012-purego.md`、`docs/release.md`。
- 结论：**AC-012 本机全绿、CI/发布 workflow 就位、文档族齐备、外部 import 冒烟通过**；真实 tag/push/Release 未执行（需维护者触发）。

**交付清单**
- `scripts/check-purego.sh` + `make purego`/`make cross`：六平台 `CGO_ENABLED=0` 编译 + CLI 单二进制、无 cgo 文件/依赖、零第三方依赖、非测试代码不启动 LO。实测：135 个依赖包全为标准库，Linux 产物 `file` 确认 **statically linked**；产物 6 个（约 5.9–6.4 MB）。
- `.github/workflows/ci.yml`：Go `1.26.x`/`stable` 双版本 `make check`、`cross` job、LO `26.8.3.1`（硬门禁）+ `26.2.7.2`（**观测态**）矩阵；`workflow_dispatch` 可覆盖官方包 URL。`.github/workflows/release.yml`：`v*` tag 触发六平台 CLI 构建（`-ldflags -X main.version`）+ SHA256SUMS + `gh release create`；CLI `version` 由 `const` 改为 `var` 并实测注入 `v9.9.9` 生效。
- 文档族：README 重写；新增 `docs/architecture.md`、`protocol.md`、`sdk-guide.md`、`streaming.md`、`deployment.md`、`release.md`；`compatibility.md` 补 CI 矩阵状态；`AGENTS.md` 修正「仓库尚无源码」过时描述并补 make/CI 命令；19 个 Markdown 文件相对链接检查 0 断裂。
- 外部冒烟：独立临时 Go 模块 `replace` 指向本地，`CGO_ENABLED=0 go build ./...` 通过，`go list -m all` 仅主模块。

**关键决策与诚实边界**
- 26.2.x CI job 为**观测态**（`continue-on-error`）：本机未实测，首次 CI 结果须人工回填 `docs/compatibility.md` 后才升级为硬门禁；观测态通过也**不自动**改写文档/ README，不宣称兼容。
- AC-012 的「无 `exec.Command` 启动 LO」口径按**非测试生产代码**检查；`spawnLO` 是集成测试夹具，已在报告与脚本中显式说明。
- Go Module 发布无需额外动作（tag 即发布）；本轮**不执行** `git tag`/`push`/创建 Release，留下发布清单与干跑（`workflow_dispatch`）能力。
- 另一个并行进程期间两次改动 `pool_test.go`/`staging.go`/`urp.go` 留下行尾空格，均由 `gofmt -w` 修复；最终 `make check` 0 issues。

**验证**：`make check` 0 issues（含 race）、`make cross` PASS、两份 workflow YAML 语法校验通过、文档链接 0 断裂、外部 import 冒烟通过。

---

### 6.8 CLI 构建信息注入（版本 / 构建时间 / commit hash）

> **注记（2026-12-22，SPEC-007）**：本节为构建信息注入初版记录。当前 release 构建身份改由 GoReleaser ldflags 注入（`.Tag` / `.CommitDate` / `.FullCommit`），本地 `make build-cli` 仍使用 `date -u`；详见 `docs/release.md` §1 与 `docs/spec/spec-007-loctl-cli-goreleaser.md`。原文保留为当时记录。

- 日期：2026-11-15　|　需求：CLI 参数中注入构建时间与代码提交 hash。
- 实现：`cmd/loctl/main.go` 增加 `buildTime` / `commitHash` 两个 ldflags 变量（未注入时 `unknown`），抽 `buildInfo()` 统一渲染三行；新增全局 `--version` flag（**无需 COMMAND、不连接 LO**），`version` 子命令复用同一构建信息并保留原有 Runtime 版本探测。
- 注入链路：`release.yml` 用 `-X main.version=$TAG -X main.buildTime=$(date -u +%Y-%m-%dT%H:%M:%SZ) -X main.commitHash=$(git rev-parse HEAD)`；`Makefile` 新增 `make build-cli`（`VERSION=...` 可覆盖），本地开发也能得到带构建信息的二进制。
- 设计取舍：用完整 40 字符 commit hash、UTC RFC3339 时间；不加 dirty 标记、不引入 `runtime/debug.ReadBuildInfo` 兜底（保持注入值单一来源，YAGNI）。
- 测试：新增 `cmd/loctl/main_test.go`（3 例：注入值渲染、`--version` 无 Runtime 退出、`--version` 对子命令的短路）；实测 `VERSION=v0.1.0 make build-cli` 输出 `build_time: 2026-11-15T07:48:30Z` / `commit: 11870aeb8affd6fb0faa9598d396b56cf620172c`；模拟 release 的 ldflags 组装方式同样通过。
- 文档：README（CLI 段与构建信息来源）、`docs/release.md`、`AGENTS.md` 已同步。验证：`make check` 0 issues（含 race + 新测试）、`make cross` PASS、release.yml YAML 校验通过。

---

### 6.9 examples 多场景示例集

- 日期：2026-11-15　|　需求：增加覆盖各种场景的 SDK 使用示例。
- 形态：`examples/` 一个 `main` 包 + 场景分发（`go run ./examples <scene>`），按职责拆为 `main.go`（分发/helper）、`single.go`、`batch.go`、`runtime.go`，配 `README.md` 与 `main_test.go`。未采用「每场景一个 main 包」，避免样板重复（YAGNI）。
- 10 个场景：`basic`、`stream-io`、`batch`、`pipeline`（20 任务慢消费背压）、`iter`（break 取消）、`capabilities`、`options`（生产级配置）、`errors`（3 类错误分类）、`metrics`、`multiworker`。
- 实测（26.8.3.1，端口 2011）：**10/10 场景 exit=0**；`batch` 演示等长同序与单项失败，`metrics` 演示 spills=2/staged=10124B，`iter` break 后在途任务按 FR-09 收敛（出现 `CONNECTION` 日志属预期，已在输出与 README 说明）。
- 过程中修正两处示例自身问题：`WithSpillThreshold(1<<10)` 小于默认 `StreamBufferSize(64<<10)` 会在 `New()` 报错（同时显式设块大小）；`WithStreamPrefetch(2)` 超过单 endpoint 的 `MaxWorkers=1`（改为 1 并注释说明上限）。这两点正好体现 AC-013 的 `New()` 阶段校验。
- lint 适配：项目 `forbidigo` 禁止 `fmt.Printf/Println`，示例统一用 `_, _ = fmt.Fprintf(os.Stdout, ...)`；`fixtureDir()` 兼容从包目录内运行（`go test ./examples`）。
- 文档：根 README（示例入口 + 文档索引）、`AGENTS.md`（结构说明）、`examples/README.md`。验证：`make check`（含 race + 3 个新单测）、`make cross`、全仓 lint 0 issues、文档链接 0 断裂。

---

### 6.10 加密文档支持调研与实现（M5 后续）

> **M6 修订登记（2026-11-20）**：本节「不新增 Code/哨兵」「以容器嗅探区分加密与损坏」「无 InteractionHandler」三项陈述已被 M6 取代——现新增 `WRONG_PASSWORD` 公共码、以交互通道三态证据为主判据、删除 OLE2 8 字节 magic 判定并支持导出对象。CFB 流名 / ODF manifest 探测降级为兜底且已实测（§6.13）。本保留作历史决策留档，不作为当前实现依据。

- 日期：2026-11-15　|　需求：确认是否支持「解密 + 转换」，若不支持则适配；调研 LO 底层能力与是否需应用层解密；考虑多文件不同密码。
- **结论：改造前不支持（只报 `ErrEncryptedDocument`）；LO 底层原生支持按文档密码加载，无需 SDK 应用层解密。已适配为每请求密码透传。**

**调研证据**
- 官方 `offapi/com/sun/star/document/MediaDescriptor.idl:317-328`：`[optional,property] string Password`，注释明确「password for loading or storing documents… If neither password nor encryption data is specified, loading of a password protected document will fail」；同文件 :117-131 定义 `EncryptionData`（`sequence<NamedValue>`，优先级更高，本次不需要）。
- 26.8.3.1 实测矩阵（临时诊断测试跑完即删，结论留档）：用 `storeToURL` + `Password` 造加密 ODT（writer8，7309 B，zip manifest 含 `encryption-data`）与加密 DOCX（MS Word 2007 XML，8192 B，OLE2 加密包），再分别加载：

| 素材 | 无密码 | 错密码 | 正确密码 |
| --- | --- | --- | --- |
| 加密 ODT | 空引用 `ErrLoadAborted` | 空引用 | **LOADED**（导出 PDF 成功） |
| 加密 DOCX/OOXML | `IllegalArgumentException: type detection aborted` | 同一异常 | **LOADED**（导出 PDF 成功） |

- **不需要应用层解密**：LO 进程内完成，SDK 只传属性。自己实现 ECMA-376 敏捷加密会破坏零第三方依赖/纯 Go 约束，还要处理密钥派生与临时明文文件（安全与合规负担），YAGNI 且不在 PRD 范围。

**实现**
- `Request.Password string`（每请求独立、不记录/不缓存/不落盘）；`loadProps` 非空时追加 `PropertyValue("Password", string)`，`Convert` / `ConvertBatch` / `ConvertStream` / `ConvertIter` 天然支持不同密码。
- 错误分类增强：加载失败时只要容器有加密证据（不再限定 `ErrLoadAborted`）就标记 `errEncryptedEvidence` → `ENCRYPTED_DOCUMENT`，修正加密 DOCX 无/错密码被误报为 `PROTOCOL` 的问题；不新增 Code/哨兵，保持 A13 1:1 契约。
- CLI：`convert --password P`；`batch --passwords 'a,,b'`（按 FILE 顺序一一对应、空项占位、数量校验）或 `--password-file F`（逐行、空行占位、CRLF 容忍，互斥），生产环境建议用文件避免 shell history / 进程参数泄漏。
- `examples/passwords` 场景演示多文件不同密码（成对参数）。

**按 PRD 修正 M3 遗留偏差（FR-08 失败闭环）**
- PRD `prd-001-fr-ac.md:219-230` 明确规定「参数 / 格式 / Filter / 密码」「IO」「输出校验失败」类失败 **Worker 可复用**；M3 实现把所有失败一律摘除，导致密码错误后下一次任务要等健康检查周期（实测每项约 10 s）。
- 新增 `reusableFailure(*Error)` 按 Code 判定，`fail()` 据此设置 `drained`：请求级失败立即回 idle，协议/连接/超时/清理失败仍摘除。实测密码集成测试 30.29 s → **0.50 s**、多密码批量 10.23 s → **0.53 s**，且 `TestIntegrationUnwritableOutputDir` / 损坏批量等 M3 回归全部通过。

**偏差登记**
- `Request` 增加 16 B 的 `Password` 后体积 128 B → 144 B，触发 `.golangci.yaml` 的 `hugeParam` / `rangeValCopy`（阈值 128）。沿用 M3 已登记的做法：两处阈值放宽到 **160** 并更新注释（Request 按值传递是 FR-03/FR-10 的 API 契约，不改公开 API 形状）。
- 已知限制：legacy `.doc` 同为 OLE2 复合文件，加载失败会被容器嗅探误判为加密（sniff.go 已注明，本次未改判定精度）；无 `InteractionHandler`，不提供交互式/回调式密码输入；26.2.x 的密码加载行为未验证（待 CI）。

**验证**：单测（`loadProps` 密码属性、两种失败形态分类、FR-08 闭环表、CLI 密码映射/长度/CRLF/互斥）；真实 Runtime 集成（ODF+OOXML 各 3 种密码组合、不同密码的 Batch 与 Stream、单项错密码只失败该项）；`make check`（含 race）、`make cross`、全仓 lint 0 issues、文档链接检查。

### 6.11 代码审查修复轮：安全加固 + 根 SDK P0 暴露 + 文档/配置同步（M5 后续）

- 日期：2026-11-16　|　需求：代码审查修复（底层 + 根 SDK + CLI + examples）完成后，同步文档与 `.golangci.yaml` 至代码实际状态；决策登记见 D16/D17/D18，Q7 定案 fail-fast。
- **结论：文档/配置同步完成；goheader 模板修正为 Apache-2.0 且自身 0 告警，但因全量 lint 存在 11 个无关的既有告警，按「启用后全量 0 issues 才启用」门槛暂保持禁用。**

**代码修复摘要（前一轮完成，此处留档索引）**
- `internal/urp`：wire 驱动类型解析有界（深度 ≤8 / 名长 ≤4096 / 注册表条目 ≤4096）、sequence 预分配收紧 `min(n,1024)`、写侧缓存事务化、pending TTL 30s、写队列上限 1024（`ErrQueueFull`）、TCP dial 10s。
- `internal/uno`：远程引用全部 `defer Release`；`internal/worker`：`DialTimeout` 默认 15s 兜底初始 dial。
- `internal/engine`：staging 拷贝 ctx 感知（每块检查 + `runIO`）、白名单文件操作前再解析（防 TOCTOU）、`LoadOptions` 拒绝重复 `Password`/`ReadOnly`、导出看门狗提前中止并把导出 temp 计入配额、zip 嗅探条目 ≤10000 / 中央目录 ≤16MiB。
- `internal/runtime/standalone`：`Setpgid` + `kill(-pgid)` SIGTERM→SIGKILL 整组回收、基目录强制 0700、监管日志走注入 `slog`。
- 根 SDK P0 暴露与 CLI/examples 同步：见 D17；加固点详表见 `docs/architecture.md` §6.1 与 `docs/protocol.md` §2.1。

**文档同步（本轮）**
- `deployment.md`（D14 模式职责拆分、CLI 仅 remote-TCP、配额含导出 temp、公共错误码）、`release.md`（唯一直接依赖 x/crypto）、`reports/m4-bench-report.md`（internal/engine 路径 + 根 Metrics）、`sdk-guide.md` / `streaming.md`（最终根 API：With* 选项表、流式字段、ConvertStream 关闭语义、512MiB 默认、RetryPolicy fail-fast、Platform 恒空）、`architecture.md` / `protocol.md`（安全加固表、15 Code/14 哨兵、20 公共码）、`design.md` §19（RSS 延期注记，D16）、`prd-001-fr-ac.md`（C.1 实现状态补记，FR-12/AC-018/FR-20/FR-14 → 根公共 API 已满足，FR-13 保持 v1.1 延期）。

**goheader 处理与 lint 验证**
- `.golangci.yaml` goheader 模板 `SPDX-License-Identifier: MIT` → `Apache-2.0`（与 LICENSE 及全部文件头一致；`{{ YEAR }}` 内置值当前返回 2026）。
- 评估：临时从 disable 列表移除 goheader 后 `golangci-lint config verify --config .golangci.yaml` 通过；`golangci-lint run --config .golangci.yaml ./...` 报 **11 issues，goheader 自身 0 告警**（模板与全部文件头匹配），其余为既有无关告警：errcheck 1（`convert_stream_test.go:157`）、funcorder 2（`convert_stream_test.go:37/174`）、wsl_v5 8（`convert.go:184/606`、`options_test.go:88/93`、`convert_stream_test.go:131/178/184`、`cmd/loctl/convert_password_test.go:56`）。
- **验证轮收尾（2026-11-17 正式启用）**：上述 11 处告警已在核验轮全部修复，复跑全量 lint 0 issues。此前因内置 `{{ YEAR }}` 无法匹配未来跨年区间头（如 2026-2027）而暂时禁用；现已采纳方案 A 正式启用 `goheader`，在 `values.regexp` 中引入 `COPYRIGHT_YEAR: '2026(-20\d\d)?'`，完美兼顾 2026 单一年份与未来演进区间头，彻底解除次年误报隐患。`config verify` 通过，全量 lint 保持 0 issues。

**遗留不一致（超出本轮文件所有权，待代码侧修复）**
- ~~上述 11 个 lint 告警~~：已在验证轮全部修复，全量 lint 0 issues。
- ~~`examples/README.md:13`「默认从 converter/testdata 读取」~~：已改为 `internal/engine/testdata`。
- ~~`examples/README.md:32` errors 场景写 `CANCELED`~~：已改为精确公共码 `CONVERSION_CANCELED`（`errors.go:34`）。

### 6.12 M6a W0 协议 spike 实测回填（2026-11-19）

- 需求：SPEC `spec-005-m6-interaction-handler.md` §10.1 W0 门禁——FunctionID、字段顺序、wire 形态须以官方源码 + IDL + 真实 wire 实测确认，禁止猜测；回填前 M6a 不得宣称完成。
- **结论：门禁解除。真实 LibreOffice 26.8.3.1 stable（861effc5289d539f15c4c18d1ba8579ffd78728b）可稳定回调 Go 导出的 XInteractionHandler，FR-21 双向通道可行。**

**官方源码证据（本次重新拉取核对）**
- `binaryurp/source/specialfunctionids.hxx`：SPECIAL 函数 ID = queryInterface 0 / reserved 1 / release 2 / requestChange 4 / commitChange 5，与 `internal/urp/message.go` 常量**完全一致**。special 函数按 FunctionID 全局匹配，可出现在任意接口上（安全测试 `TestFailedRequestDoesNotPolluteCaches` 即在 `XCurrentContext` 上收到 FID=0），故 `readRequestArgs` 先按 FunctionID 特判再查 Method 表。
- `udkapi/com/sun/star/task/XInteractionHandler.idl`：`void handle([in] XInteractionRequest)`——唯一自有成员，按 D4 typelib 规则（XInterface 贡献 0/1/2）得 FunctionID **3**。
- `udkapi/.../XInteractionRequest.idl`：`any getRequest()`（**3**）、`sequence<XInteractionContinuation> getContinuations()`（**4**）。
- `udkapi/.../XInteractionContinuation.idl`：`void select()`（**3**）。`XInteractionApprove/Disapprove/Abort/Retry/Password` 均继承它且不新增更早成员，select 恒为 3。
- `offapi/.../ErrorCodeRequest.idl`：`ErrorCodeRequest : uno::Exception { long ErrCode; }`；`ErrorCodeRequest2 : ErrorCodeRequest { string Arg1; string Arg2; short DialogMask; }`。

**真实 wire 实测（`internal/uno/interaction_spike_test.go`，`LO_TEST_ENDPOINT=127.0.0.1:2002`）**
- 导出一个实现 `urp.ExportedObject` 的 handler → 作为 `PropertyValue("InteractionHandler", any{XInteractionHandler, Interface{OID,Type}})` 传入 `loadComponentFromURL` → 加载无密码加密 ODT。
- 结果：LO **确实回调** `XInteractionHandler.handle`（FID=3 解码成功），不再是无 handler 时的空引用 / IllegalArgumentException。
- `getRequest()`（FID=3）返回 `urp.Any`，实际类型 `com.sun.star.task.DocumentPasswordRequest2`；结构值 6 个成员按 base 优先顺序为 `[Message, Context, Classification, Mode, Name, IsRequestPasswordToModify]`，实测 `[Context="", Classification=3(QUERY), Mode=1(PASSWORD_ENTER), Name=<file url>, IsRequestPasswordToModify=false]`，与 `uno.DocumentPasswordRequest2.MemberTypes()` 顺序**完全吻合**（Message 未在日志展开但存在）。
- `getContinuations()`（FID=4）返回 2 个 `urp.Interface`，wire 上类型名统一为 `com.sun.star.task.XInteractionContinuation`（子接口须 queryInterface 确认）。
- 回调在独立 dispatcher goroutine 执行、`Handle` 内不调 `Conn.Call`，无自锁（R1 设计成立）。

**据此定稿的 M6a 实现**
- `internal/urp/export.go`：`ExportedObject` 接口 + `IncomingCall` + `crypto/rand` OID（前缀 `.loconvert-export-`）。
- `internal/urp/conn.go`：`Conn.exported`/`Export`/`Unexport`/`InboundDropped`；`serve()` 持锁仅解码入队；`dispatchLoop` 无锁执行策略、持锁 `sendReply`；入站队列上界 64（区别于出站 `Conn.queue` 1024）。
- `internal/urp/type.go`/`reader.go`：`Registry` 增 Method 表（`RegisterMethod`/`LookupMethod`，与类型同在 `NewConn` 前注册）；`readRequestArgs` 改为按 `(Iface, FID)` 查表解码，未知方法报协议错误不 panic。
- `internal/uno/interaction.go` + `session.go`：交互接口/方法表注册；`Session.Export/Unexport` 经可选 `exporter` 接口转发。

**后续 wire 实测补记（2026-11-20，端到端联调）**
- `queryInterface` 的「不支持」用 **void any（`Any{Value: nil}`）** 表达，不是异常；`handle()` 回调复用 `loadComponentFromURL` 的 TID（binaryurp 同步回调语义）。
- 初版只检查 `err == nil` 即误判 Abort continuation 支持 `XInteractionPassword`，向它发送 `setPassword`(FID=4) 后 binaryurp 拒绝未知方法并**关闭整条 bridge**（`urp: connection closed`）。修复：`queryPassword` 校验 `Any.Value` 为非空 `urp.Interface`，并遍历所有 continuation；回归用例 `TestQueryInterfaceVoidAnySkipsSetPassword`。
- 导出对象须实现 `XInterface.queryInterface`；`serve()` 内联回 `Any{Type: want, Value: Interface{...}}`（纯编码、持锁内不执行策略，符合 R1）。
- 错密码时真实 wire 序列为 `PASSWORD_ENTER → PASSWORD_REENTER`，是 `WRONG_PASSWORD` 的实测判据。

**门禁状态**：FunctionID / 字段顺序 / MUSTREPLY 语义 / Method 表 / 入站队列均已在 M6a 定稿并有实测支撑。CFB 兜底 perf 数据（FR-26.4）已于 2026-11-20 正式实测并回填 §6.13。26.2.x 维持"未验证/待 CI"。

### 6.13 M6 交付登记（2026-11-20）

- 完整实测、基准与验收对照见 `docs/reports/m6-interaction-report.md`；以下只登记与既有决策的**偏离**和门禁结论。

**对 A13 / §6.5 / §6.10 的显式偏离**
| 项 | 原约定 | M6 实际 | 理由 |
| --- | --- | --- | --- |
| 错误码契约（A13 / R8） | 公共码集合固定 21 个，每个 `Code` 对应同名哨兵 | **显式偏离**：公共码集合 21→22，新增 `CodeWrongPassword` / `ErrWrongPassword`（引擎 16 Code / 15 哨兵） | PRD-002 FR-25 / Q2 要求密码错误可区分；1:1 哨兵对应关系本身保持，`errors_test.go::TestErrorSentinelsOnePerCode` 已登记新码 |
| 「不新增 Code / 哨兵」 | §6.10 决策 | 已新增 1 个 | 同上；§6.10 已加 M6 修订注记 |
| OLE2 8 字节 magic 判定 | §6.10 | 删除，改 CFB 目录流名 + ODF manifest 有界探测 | legacy `.doc` 与加密 OOXML 共享 magic，是误判根因（AC-038） |
| 「无 InteractionHandler」 | §6.10 / sdk-guide §9 | 支持导出对象与程序化策略注入 | FR-21；零注入时行为与 v1.0 一致（AC-036） |
| `codeOf` 优先级 | `errEncryptedEvidence` 在 ctx/连接类之前 | 显式故障（ctx/连接/net/EOF/已识别密码异常）全部前移 | R2 两层修复；`op==OpLoad && ErrLoadAborted` 仍在证据之后，保留「带证据 null load → ENCRYPTED_DOCUMENT」 |

**W8 / FR-26.4 实测回填**：CFB 路径 **984 B/op**、ODF zip 路径最坏 **7273 B/op（≈7.1 KiB）**、耗时上界约 80 µs/op（正式 Go benchmark `-benchmem -count=3`）；每任务 handler 2280 B/op（目标 ≤16 KiB）；回调分派 p99 **20.458 µs**（目标 <10 ms）；导出表 256 次 Export→Unexport 归零。真实 LO 容器矩阵中，**加密 legacy `.doc` 不含 `EncryptionInfo` 流，CFB 兜底不覆盖**，须由交互通道识别——这是兜底定位为「降级」而非主判据的实测依据。

**质量门结论**：`make check`（lint-config/build/vet/test/**race**/lint）0 issues；`make cross` 六平台 `CGO_ENABLED=0` PASS；`make cover` total **78.6%**。经在干净 HEAD 上另建 worktree 复测，**M5 基线同为 78.6%**，即 M6 未降低覆盖率；但 AGENTS.md 的 ≥85% 门槛在基线即未达标（大量需真实 LO 的集成路径不计入单元测试覆盖），此处如实登记，**不宣称达标**。

**未决与边界**：旧 Runtime 不支持导出对象协商的版本区间（R4）未实测，不得宣称兼容；26.2.x 维持观测态待首次 CI 结果；AC-040 在此前提下为「有条件通过」。git tag / push / Release 仍需维护者触发。

> **状态注记（2026-12-11，v1.0 发布收口）**：上段为 2026-11-20 历史快照，结论已更新——
> - **R4 固化**：「24.x / 25.x 不在支持矩阵内，**不承诺**导出对象协商，也**不承诺**降级兜底可用」（沿用 PRD A3；不得写成兼容或降级可用）。
> - **AC-040** 由「有条件通过」收口为 **「通过（范围外版本不承诺）」**：降级路径在支持矩阵内（26.8.x / 26.2.x）已实测可用。
> - **26.2.7.2** 已于 2026-12-10 CI 运行 `48538321165` 实测通过并升级为硬门禁（§6.27），不再是观测态。
> - 覆盖率已由 78.6% 提升至 90.7%，且 85% 门禁已入 `make check`（§6.14 / `1d34f5a`）。**状态注记（2026-12-11 晚）**：90.7% 为该阶段快照，最终 HEAD 复测为 90.6%。

### 6.14 架构复核 Phase 0/1 修复登记（2026-11-21）

依据 `docs/reports/architecture-review-2026-11-21.md` §12 的路线图，完成以下修复并同步文档：

| 项 | 落地方式 | 语义 / 理由 |
| --- | --- | --- |
| 源=目标保护 | `internal/engine/limits.go` 的 `sameFileOrPath` + `refuseExistingDest`，CLI 与 batch 同步 | `os.SameFile` 加解析后路径比较，覆盖硬链与符号链接目录 |
| 读侧 TOCTOU | `validateRequest` 与 `sourcePath` 共用 `resolveWhitelisted`；加载前 `verifySource` 再以校验时 `sourceRef` 复核 | 校验与打开使用同一解析后绝对路径；符号链接/inode 替换被拒绝（残留窗口与限制见 §6.19） |
| 批次 deadline | `ConvertBatch` 在 `context.WithoutCancel` 后重新挂接调用方剩余 deadline | 明确「不传播取消但保留期限」的产品语义 |
| 启动可取消 | 新增 `NewWithContext`（`New` 委托 Background） | 调用方可绑定或取消 runtime 启动、拨号与能力探测 |
| 覆盖率门槛 | `internal/engine` 增加脚本化 URP 传输测试，补齐 CLI / 根 SDK / worker / urp 错误路径 | 总覆盖率从 78.6% 提升到 86.4%（除 `examples/`），Agents.md ≥85% 达标 |
| 落盘持久性 | `replaceFile` 先 `fsync` 临时文件，`rename` 后 `fsync` 父目录 | Windows 无法打开目录，仅文件层同步（A4 编译校验） |
| 错误分类 | `urp.ErrProtocol` / `urp.MarkProtocol` 类型标记，uno 边界统一标记；`codeOf` 删除字符串前缀判断 | 分类只看错误类型与哨兵，消息前缀不再是契约 |
| `Pool.Close` | `errors.Join` 汇总所有会话关闭错误 | 不再丢失除最后一个之外的错误 |
| 启动拨号 | 并发拨号 + **全有或全无**（明确产品语义） | 上限为一次 `DialTimeout`，部分可用不予启动；`errors.Join` 返回全部拨号错误 |

**质量门**：`make check`、`make purego`、`make cross` 全绿；`go tool cover` total 86.4%。`internal/runtime/remote` 的「lazy dial」注释已同步为实际的启动期并发拨号语义；`docs/deployment.md` 与 `docs/sdk-guide.md` 已补充启动与 fsync 说明。

### 6.15 架构复核 Phase 1 收尾与 Phase 2 落地（2026-11-22）

在 §6.14 基础上完成路线图剩余项：

| 项 | 落地方式 | 语义 / 理由 |
| --- | --- | --- |
| Phase 1-6 `Overwrite` / Options 类型化 | `Overwrite=false` 双重拒绝（validation + finalize）已在 §6.14 落地；根 `Request` 新增 `Password` / `FilterName` / `Timeout` / `ReadOnly` / `Overwrite` / `InteractionHandler` 类型化字段，非零值覆盖同名 `Options` 键，未知键继续严格拒绝 | 保持 map 兼容，新代码获得编译期类型与 IDE 提示；布尔用指针区分未设置与显式 false |
| Phase 1-7 `runIO` 泄漏防护 | `runIO` 在 ctx 到期且 `fn` 仍在运行时调用上报回调；`Metrics.IOLeaks` 计数 + `slog` 告警 | Go 无法强制终止阻塞中的 `Read`/`Write`，将违约从静默泄漏变为可观测指标（`io.Reader`/`io.Writer` 仍须快速返回或自行检查 ctx） |
| Phase 2-9 并发准入单层化 | `Convert` 走 `sem` + 有界 `queue`；`ConvertBatch` / `ConvertStream` 的执行池（`workerLimit` 个 goroutine）调用 `runAdmitted`，不再二次经过 `sem`；`prefetch()` 默认常量 2，与 `MaxWorkers` 解耦并取消上限校验 | 每条任务只经过一个准入点；预取是队列深度而非并发度 |
| Phase 2-10 root 去 internal 依赖 | `engine.WithTransportDial` 接收公共 `transport.Transport`；`engine.ReconnectPolicy` 别名；`runtime.IsNotFound` 收口 `platform.ErrNotFound`（该包装已按 §6.22 取消） | root 生产代码不再导入 `internal/worker`（C2）；`internal/platform` 哨兵改为直接依赖（§6.22） |
| Phase 2-11 死字段 / 默认值统一 | 删除 `remote.Endpoint.Network`、`remote.Config.ConnectTimeout`；引擎导出 `Default*` 常量，root 校验改引用，不再双份维护 | 删除只保留不用的字段；单一默认值来源（C4/C5） |
| Phase 2-12 架构文档 | `docs/architecture.md` 重写为 `design.md` 的落地视图：包职责、启动/单次转换时序、并发准入与 Worker 状态机、能力快照、错误分类、设计约束与决策索引 | 从 115 行概要扩为可维护的落地文档（C6） |

**质量门**：`make check`、`make purego`、`make cross` 全绿；`make cover` total 86.3%（≥85%）。

### 6.16 代码审查问题修复（2026-11-22）

针对未提交改动的独立审查发现，逐项修复并补测试：

| 严重度 | 问题 | 修复 |
| --- | --- | --- |
| 高 | 根包 `validateTuning` 仍拒绝 `Prefetch > MaxWorkers`，与引擎解耦语义和文档冲突 | 删除上限校验（仅保留 `< 0`），同步注释与测试；单 worker 显式设置默认预取 2 不再报 `INVALID_CONFIG` |
| 中 | `NewWithContext` 启动取消/传输错误被压平为 `ErrProcessStart`/`ErrUNOConnect` | 新增 `startupCode`：取消→`CONVERSION_CANCELED`、超时→`CONVERSION_TIMEOUT`、传输哨兵保留专属码；补根包测试 |
| 中 | `replaceFile` 在 rename 成功后把不支持的目录 `fsync` 错误当作转换失败 | `syncDir` 对 `EINVAL`/`EOPNOTSUPP`/`ENOTSUP` 降级，补 `unsupportedSync` 单测 |
| 中 | URP 入站队列满的兜底回复按真实方法返回类型编码 nil，非 void 方法实际未发出回复 | 改用合成的 void 方法副本并统计 `replyFailed`，补非 void 方法测试 |
| 低～中 | `--interaction-log` 以默认 umask 创建，可能全局可读 | 改为 `0600` |
| 低～中 | `--interaction-log` 写入错误被静默忽略 | CLI 改为具名返回值，捕获错误、stderr 告警并在成功路径升级为非零退出码 |
| 低 | `cmdConvert` 在创建 Converter 之后才校验交互策略，掩盖真实用法错误 | 校验前置到 `loconvert.New` 之前，与 `cmdBatch` 一致 |
| 低（测试） | `MarkProtocol` 双重包装断言用 `errors.Is`，无法检出双重包装 | 改为指针身份比较 |

`make lintfix`、`make check`、`make cover`、`make purego`、`make cross` 全绿。

### 6.17 架构复核 Phase 3 落地（2026-11-22）

完成路线图 §12 的性能与可观测性三项（13~15）：

| 路线图 | 落地 | 决策/权衡 |
| --- | --- | --- |
| 13 `watchExport` 退避 + `frame` 缓冲复用 | 导出看门狗由固定 100ms ticker 改为「增长期保持 100ms、稳定期指数退避至 1s」的 timer；退避调度抽成 `nextExportWatchInterval` 纯函数便于测试。URP `frame` 改用 `sync.Pool` 复用缓冲区，`writeLoop` 写完即归还 | 退避只降低稳态 `Stat` 频率，不取消每任务 goroutine（Go 无法强制回收阻塞 IO）；共享 ticker 的复杂度收益不抵风险。缓冲池以 `sync.Pool`（GC 可丢弃条目）保证复用只是优化、不影响正确性；帧在写入前被队列独占，归还后不得再引用 |
| 14 worker 级 Metrics + 日志级别 | `Metrics` 新增 `QueueDepth`/`ActiveTasks`、`Workers*` 状态计数、`Reconnects`、逐 Worker `Workers[]`、`ExportCount/TotalNs/MaxNs`；`logResult` 成功改 Debug、失败改 Warn | 累计计数器与时点快照不保证跨字段同一瞬间一致（文档已说明），`Workers[]` 无池时为 nil；导出耗时统计含失败尝试，保留全部信息而不过度设计直方图。日志级别调整不改变 FR-15 字段集合，成功信息仍可从 `Result`/`Metrics` 获取 |
| 15 SSH 复用评估 + 刷新并发 | `RefreshCapabilities` 并发遍历未移除 Worker，用 `errors.Join` 汇总失败；SSH 连接复用经评估后**不实现** | 并发刷新把 N 轮 UNO 往返压成 1 轮，每个 goroutine 写独立 errors 槽，无共享变量竞争。SSH 共享 client 会把一个 Worker 的断连/回收耦合到其他 Worker，破坏 FR-08 摘除边界；改为在 `docs/deployment.md` §1.1 记录容量口径（N Worker = N 握手/N keepalive/N channel，SSH 服务端 `MaxSessions`/`MaxStartups` 须相应配置），未来若复用须作为独立设计变更定义引用计数与失效协议 |

### 6.18 第二轮代码审查修复（2026-11-22）

| 严重度 | 问题 | 修复 |
| --- | --- | --- |
| HIGH | `ConvertBatch` 预循环对 deadline 失效的请求写入失败结果后 `continue`，`taskCtxs[i]` 为 nil；pump 仍派发该索引，生产 `exec`（`runAdmitted`）在 `taskContext(nil, …)` 解引用 nil，进程 SIGSEGV。Phase 3 的调用方 deadline 重新挂接新增了「批量执行中调用方 deadline 到期」这一触发路径 | pump 跳过 `taskCtxs[i] == nil` 的索引（已被预循环标记失败）；新增用生产 `exec` + 过期 `Request.Timeout` 的回归测试 `TestConvertBatchSkipsInvalidTaskContexts` |
| 低～中 | `Metrics.ActiveTasks = len(c.sem)` 只覆盖单次 `Convert`，批量/流式恒为 0；注释误称覆盖 batch/stream；`deployment.md` §1.1 据此建议扩容 | `metricsCounters` 新增 `inFlight atomic.Int64`（`taskStart` 加、`taskDone` 减），`ActiveTasks` 取该值；`QueueDepth` 明确为单次 `Convert only`；修正注释、SDK 指南与部署文档；测试改为通过 `taskStart`/`taskDone` 驱动并校验归零 |
| 低 | `sdk-guide.md` 声称启动期保留 `TRANSPORT_DIAL_FAILED`，但 `startupCode()` 只映射 context 与 SSH/Config 哨兵，该码仅由转换期 `connectionCode()` 产出 | 文档改为实际保留的码，并明确 `TRANSPORT_DIAL_FAILED` 仅转换期产生（不改公共错误码行为） |
| 低 | `os.OpenFile(..., 0600)` 的 mode 仅新建时生效，已存在的 world-readable 日志继续以旧权限写入文档路径 | 打开后 `f.Chmod(0o600)`，失败即报错（对预置文件 fail closed）；新增预置 0644 文件收紧测试 |
| 低 | `Conn.Close()` 时 `writeLoop` 直接退出未排空 `c.queue`，池化后的 `*frameBuf` 未归还 | `Close()` 持锁 drain `c.queue` 并 `releaseFrame`，随后置 nil；新增 `TestCloseDrainsQueuedFrames` |
| 低（UX） | `--interaction-log` 对默认 `password` / `abort` 策略静默 no-op，帮助文本却称会写日志 | 新增 `warnUnusedInteractionLog`：显式传 flag 且非 `observe` 时 stderr 告警（退出码不变）；帮助文本注明仅 `observe` 生效；新增告警测试 |

`make lintfix`、`make check`、`make cover`（86.4%）、`make purego`、`make cross` 全绿。另观察到 `internal/worker` 的 `TestRecycleAfterMaxTasks` 为时序型测试，在首次覆盖率运行中偶发超时（`make cover` 重跑即通过），与本次改动无关。

### 6.19 B2 读侧 TOCTOU 加固（2026-11-22）

架构复核 §6 / 附录 B2（P1）的读侧残余窗口：此前 `validateRequest` 解析出的源路径被丢弃，`sourcePath` 虽已改为 `resolveWhitelisted(req.Source)`（写侧对齐），但加载前没有用校验时捕获的文件身份复核，校验与 LO 打开之间若发生符号链接或 inode 替换不会被发现。

**机制（可移植、零新依赖）**：

- `validateRequest` 拆为薄包装与 `validateRequestWithSource`：后者把校验时解析出的规范路径与 `checkSourcePath` 捕获的 `os.FileInfo`（dev+inode+size）封成 `sourceRef`，从校验一路贯穿到加载。
- `convert` 把 `sourcePath` 的调用从获取 worker 之前下移到 `LoadComponent` 之前（交互处理器导出、`loadProps` 之后）——这是最后一个无阻塞 I/O 的时点，使窗口收窄到「最终复核 → LO 打开文件」一跳。
- `sourcePath` 内部调用 `verifySource`：再次 `resolveWhitelisted(ref.path)` 并要求结果等于校验时的规范路径（捕获祖先目录被换成符号链接或末段变成符号链接），`os.Lstat` 确认仍为普通文件（非符号链接/目录），`os.Stat` + `os.SameFile` 比对 inode，`Size` 比对大小；任一不符即以 `ErrInvalidRequest` 链失败。
- 没有使用 `O_NOFOLLOW`：LO 自己打开 `file://` URL，SDK 无法强制 LO 使用该标志；`Lstat/Stat/SameFile` 在所有目标平台（含 Windows）可用，避免按平台拆构建标签。`sourceRef == nil` 的字节流输入走 staging 私有目录，不适用此检查。

**残留窗口（如实登记）**：无法彻底消除。`verifySource` 返回后到 LO 真正 `open(2)` 之间仍有一小段间隔；同 inode 的原地内容改写也不会被 stat 类检查发现（除非读取并哈希整个文件，而 LO 自行读取）。该加固检测的是**路径/符号链接/inode 替换**这一类攻击，不承诺检测原地内容改动。多租户/共享目录场景仍应配合 OS/容器级隔离与 `WithLimits` 白名单（见 `sdk-guide.md`、`deployment.md`）。

**测试**：`TestSourcePath`（正常路径与不变 inode 复检通过）、`TestSourceSwapRejected`（符号链接替换、inode 替换、替换为目录、逃逸白名单四种交换均被拒绝并给出明确错误）；`-race` 通过。

### 6.20 CLI flag 与位置参数交错（2026-11-22）

标准库 `flag` 包遇到第一个非 flag 参数即停止解析，因此 usage 中写的 `loctl convert SRC DST --format F` 实际会把 `--format`/`F` 当作额外位置参数，报 `convert requires SRC DST`（arity 错误掩盖了真正原因）。

- 新增 `cmd/loctl/args.go:reorderArgs`：解析前把 flag（及其值）移到位置参数之前，保留各自相对顺序（"后一个 flag 生效"语义不变），`--` 之后的内容保持为位置参数，未知 flag 交给 `flag.Parse` 报标准错误。通过 `flag.Flag.Value` 的 `IsBoolFlag()` 判断布尔 flag 是否消费下一个 token。
- `cmdConvert` / `cmdBatch` 均接入 `reorderArgs`；arity 报错改为给出实际收到的参数数量、内容和一个正确示例。
- `convertUsage` / `batchUsage` 的 Notes 补充「flag 可出现在路径前后，用 `--` 结束解析」。
- 测试 `TestReorderArgsConvert`（9 种排列）、`TestReorderArgsBatch`、`TestReorderArgsUnknownFlagStillErrors`；本地用真实 LO 26.8 端点验证 `convert SRC DST --format md` 成功产出 Markdown。

**审查修正（同日）**：`reorderArgs` 初版有两个确定 bug，已修复并补回归测试：

- **`--` 被丢弃**：初版遇到 `--` 只把后续 token 加入 positionals，终止符本身丢失；重排后 flag 与位置参数拼接，`convert --format md -- -weird.md out.md` 会被重新解析成未知 flag 错误。修复为把 `--` 保留在 `flags` 末尾，使 `flag.Parse` 在此停止，dash 开头的路径保持为位置参数（`TestReorderArgsTerminatorKeepsDashPath`）。
- **末尾孤立值 flag 吞掉位置参数**：初版把末尾的值 flag（如 `batch a.docx b.docx -f`）单独前移，`flag.Parse` 把第一个位置参数当作它的值，`format="a.docx"` 且 FILES 只剩一个——命令可能静默以垃圾格式成功。修复为 `reorderArgs` 返回 `(args, error)`，末尾无值的值 flag 直接报 `flag needs an argument: -X`，由调用方转 usage 错误（`TestReorderArgsTrailingValueFlag`）。

标准库 `flag` 包（Go 1.27.4）无 interspersed/permute 选项，`parseOne` 在首个非 flag 处即返回；零第三方依赖约束下自定义重排是必要方案。布尔 flag 判定用的 `IsBoolFlag()` 接口与标准库 `flag.go` 内部定义同签名，类型断言有效。

### 6.21 CLI 默认 standalone 与 `--remote` 开关（2026-11-22）

**决策**：命令行默认使用本地模式（`ModeStandalone`）而不是远端模式；需要连接单独部署的 LO 时显式传全局 `--remote`。

**理由**：CLI 是面向本机的一次性工具，默认自启/自管 LO 免去用户先手工起 headless 实例的步骤；远端连接是部署侧的特殊场景，保留为显式开关以免误连非本机端点。`-e/--endpoint`（及 `LO_ENDPOINT`）只在 `--remote` 下有意义——standalone 运行时通过 `internal/runtime/standalone/endpoint.go:allocPort` 自分配 loopback 端口，`buildRuntime`（`convert.go:510`）在 standalone 分支根本不读取 `Config.Remote`。

**实现**：

- `cmd/loctl/main.go`：`globalFlags` 新增 `remote bool`；全局 flag `--remote`；`cliConfig(endpoint, timeout, remote)` 默认返回 `ModeStandalone`（不填 `Remote`），`remote=true` 时返回 `ModeRemote` + `Endpoints` + `transport.NewTCP()`。`run` 将该开关传给 `cmdVersion` 与所有子命令共用的 `cfg` 闭包。
- `version` / `health` / `filters` 的 usage Notes 与全局 usage 同步说明「默认本地、`-e` 仅 `--remote` 生效」；`cmdVersion` 增加 `remote` 参数，探针在本地/远端两种模式下都是可选的（失败仍 exit 0）。
- 测试：`TestGlobalFlagShorthandAndPrecedence` 增加 `--remote` 解析用例；`TestCliConfigAndDefaultCtx` 拆成 default standalone 与 explicit remote 两个子测试；`TestVersionRuntimeProbeFailureIsOptional` 覆盖两种模式的不可达端点。`TestGlobalUsage` / `TestVersionUsage` 增加新文案断言。

**对 FR-11 的影响（如实登记）**：PRD `prd-001-fr-ac.md` FR-11 原文「CLI 作为 URP 客户端使用，**不得启动 LibreOffice**」保留为决策时基线；本决策把该约束**收窄为 `--remote` 路径**——默认 standalone 由 SDK 自启本地 LO，与 D14 后 `design.md` 允许的 Standalone 进程管理一致。同步在 FR-11 追加 C.3 实现状态补记，`deployment.md` §1 表格更新。这是产品行为变更（`loctl convert ...` 不再要求预先启动 LO），脚本若依赖旧行为需加 `--remote`。

### 6.22 取消薄包装：根包直接消费 platform 哨兵（2026-11-22）

**决策**：保持根包 `errors.go:187` 直接 `errors.Is(err, platform.ErrNotFound)` 的写法，不恢复 `internal/runtime/errors.go` 的 `IsNotFound` 包装；把「不为隐藏 internal 依赖而添加单表达式包装函数」写进 `AGENTS.md` 开发原则 12。

**理由**：被删的 `IsNotFound` 函数体只有一行 `errors.Is(err, platform.ErrNotFound)`，唯一作用是让根包不 import `internal/platform`。这类薄包装增加跳转与维护成本却没有领域含义；直接依赖 `internal/platform` 导出的哨兵值、在使用处用标准库机制分类更清晰，且公共 API 不暴露内部类型。删除包装后错误分类行为完全不变——原函数就是这一行，根包 `errors_test.go` 的 `TestMapRuntimeError` 仍覆盖 `ErrLibreOfficeNotFound`。

**对 C2 的调整**：原约束「根包不直接导入 `internal/worker` / `internal/platform`」收窄为「根包不直接导入 `internal/worker`」；`internal/platform` 的哨兵/纯值允许直接依赖。`docs/architecture.md` C2 条目与本文档 §6.14 Phase 2-10 验收口径已同步。根包实际依赖经 `go list -f '{{join .Imports "\n"}}' .` 核对不含 `internal/worker`。

**影响**：无运行时行为变化；`make check` / `make cover` / `make purego` / `make cross` 全绿，覆盖率 86.6%。后续发现同类「仅为隐藏 internal 依赖而存在」的单表达式包装函数应按原则 12 直接移除，并在同一次改动中同步架构文档与决策记录。

### 6.23 代码审查 LOW 项修复（2026-11-22）

架构审查剩余 4 项 LOW 发现的一并修复：

| 发现 | 修复 |
| --- | --- |
| usage 示例缺少 `--remote`（`health.go` / `filters.go` / `version.go`） | 示例改为 `loctl --remote -e 127.0.0.1:2002 <cmd>`；照抄示例时 `-e` 不再被静默忽略 |
| `TestVersionRuntimeProbeFailureIsOptional` 的 standalone 分支在单测中拉起真实 LO | 只保留 `remote=true` 的不可达端点分支；standalone 配置由 `TestCliConfigAndDefaultCtx` 覆盖。测试耗时由约 1.16s 降至 0.14s，单测恢复自包含 |
| 错误码常量块意图注释被删（`errors.go`） | 恢复 `ErrWrongPassword` 的 M6c / SPEC §4.4 依据与 `ErrInternal` 的兜底口径注释 |
| `Interaction` 重命名后文案/测试名仍为 `Handler` | `interaction.go` 中指代本类型的注释改为 `Interaction`；`TestHandler*` / `BenchmarkHandler*` 改为 `TestInteraction*` / `BenchmarkInteraction*`；`docs/reports/m6-interaction-report.md` 的基准名同步 |

**未改**：`AbortAllHandler` / `ObserveHandler` / `PasswordAwareHandler` 是真实策略类型名，`XInteractionHandler` 是 UNO 接口名，均不属于重命名残留；私有常量 `maxHandlerQueueLen` 仅为减少改动面保留原名。

**验证**：`make check` / `make cover` / `make purego` / `make cross` 全绿，覆盖率 86.4%（≥85%，较含被删测试分支时的 86.6% 略降）；重命名后的两个 benchmark 实际运行通过。基准名变更后，新旧数据不可直接对比。

### 6.24 架构复核 P3 遗留项修复（2026-11-23）

依据 `docs/reports/architecture-review-2026-11-21.md` 的复核结论，对上一轮未覆盖的 P3 遗留项及少量剩余项做一轮修复并同步文档：

| 发现 | 落地方式 | 语义 / 理由 |
| --- | --- | --- |
| A6 | `interaction.go` 公共 `InteractionChoice` 与内部 `interaction.Choice` 解耦，改用显式映射（公共枚举 → 内部 Choice） | 内部枚举重排不再静默错位，映射集中在单一可测点 |
| A7 | `RefreshCapabilities` 成功后重读能力快照，用其版本信息刷新 `c.version`（`versionMu` 保护）；`Version()` 与 `Result.LibreOfficeVersion` 同步 | 重连到不同 LO 版本后不再返回过期启动快照 |
| A8 | root `Converter.Close()` 保存首次 `errors.Join(engine.Close(), runtime.Close())` 到 `closeErr`，对后续所有调用返回同一错误 | 幂等且首次关闭错误不丢失；architecture.md §2 同步 |
| B1 残留 | `finalizeOutput` 在重命名前用校验时捕获的 `sourceRef` 再跑一次 `sameFileOrPath`；源已被外部删除时跳过复检（§5.3） | 堵住校验→重命名之间最后一次符号链接替换窗口；源被清理时不误拒无关目标 |
| B7 | 导出看门狗基础间隔可配置：engine `WithExportWatchInterval` + 根包 `WithExportWatchInterval(d)`，默认 100ms、≥1ms，稳定期仍指数退避至 1s | 高频 `Stat` 可按部署调优；不取消每任务 goroutine（Go 无法强制回收阻塞 IO） |
| B8 | `realPath` 对非 `NotExist` 的 `os.Stat` 错误（权限/IO）原样上抛，不再当作「不存在」继续向上爬 | fail fast，避免把权限错误误判为路径不存在 |
| B9 | URP `Conn` 后台 sweep ticker 以 `pendingReplyTTL/2`（15s）周期回收过期 pending 条目；`Close` 停 ticker 并等待 goroutine 退出，`sweepInterval` 可注入测试 | 空闲连接不再滞留过期条目，且关闭时不留后台 goroutine |
| B12 | `pool.Acquire` 由 LIFO 改为 FIFO（取 idle 队首） | 租约公平，最长空闲的 worker 优先复用 |
| B13 | 重连首拨不再先等 `InitialInterval`，退避只作用于失败后的重试 | 恢复延迟不再凭空多一个 200ms |
| B14 | CLI `health` 不健康由 `exitUsage=1` 改为 `exitUnhealth=4`；help 文本 `Exit Codes` 同步为 0/1/2/3/4 | 脚本可区分「不健康」与「用法错误」；spec-002/spec-005/fr-ac 同步 |
| B16 | engine `Close` 先置 `closed` 再关 pool | 关闭窗口消除，关闭期间的新任务直接被拒 |
| C7 | 原方案「`internal/uno` 按对象缓存 `GetSupportedServiceNames` 结果、消除每任务往返」**未能生效**：引擎每任务重新 `LoadComponentFromURL` 得到全新 `Object`，per-object 缓存随对象销毁而失效、在生产中永不命中，每任务往返并未消除；改由 §6.25 的连接级、按内容类缓存替代 | 缓存语义边界由对象生命周期转移到长生命周期 `*uno.Session`；新方案仅在权威查询成功时写入、hint 不可判定时直连权威查询，行为零回归 |
| C13 | `ValidateEndpoints` 用 `endpointDuplicateKey` 规范化主机（去括号/小写/字面 IP 规范形式），并把服务名解析为数字端口后做重复检测；返回字符串保持原样 | 服务名/大小写/IPv6 写法差异不再绕过重复端点检查，且不改变调用方看到的端点 |
| C15 | `Pool.Capabilities` 不再持池锁调用 worker `Capabilities()`，先取 worker 快照再逐个查询 | 避免持锁做 UNO 往返导致 `Acquire` 长时间阻塞 |
| D5 | 新增 `cmd/loctl/passwordfile.go:openPasswordFile`，`--password-file`（convert/batch）读取前 `Stat`，`mode & 0o077 != 0` 即 fail closed，错误提示 `chmod 600`；`-` 读 stdin 不适用 | 从「建议 0600」变为强制，避免 world-readable 密码文件被静默使用 |
| root export-watch 选项 | 根包 `StreamConfig.ExportWatchInterval` + `WithExportWatchInterval(d)` 把引擎基础间隔暴露到公共 API，零值保持 100ms、<1ms 以 `INVALID_CONFIG` 拒绝 | B7 的调优能力对 SDK 用户可用 |

**不修复项（保留为已接受限制）**：

| 发现 | 结论 | 理由 |
| --- | --- | --- |
| A5 | `Config` 值传递 + 字段公开 | 改为指针/私有字段并加构造器是公共 API 破坏，收益不足以在 v1.0 做；保持现状 |
| A2 | `Options map[string]any` 弱类型 | 已补一组类型化字段（`Password`/`FilterName`/`Timeout`/`ReadOnly`/`Overwrite`/`InteractionHandler`）覆盖常见用法；map 底座兼容旧代码，未知键/类型错仍在 `Convert` 入口 fail fast，作为已知限制保留 |
| A4 | SDK `ReadOnly=false` / CLI `true` | 文档已写明是显式产品决策（sdk-guide.md §3），不是违反 design §14.1；SDK 调用方自行决定是否只读加载 |
| B5 | `runIO` 对不合作 IO 的 goroutine/临时文件滞留 | Go 无法强制终止阻塞中的第三方 `io.Reader`/`io.Writer`；已通过 `Metrics.IOLeaks` + 告警日志使泄漏可观测，契约要求 IO 自行检查 ctx 并清理 |
| C11 | `ConvertBatch` O(n) 内存 | 等长同序返回 `[]*Result` 的内在成本；需要增量产出时改用 `ConvertStream`/`ConvertIter`（背压 + 逐项消费） |
| C10 | SSH 每 worker 独立连接 + keepalive | 刻意拒绝复用：共享 client 会让一个 worker 的断连/重连误伤其他 worker，破坏 FR-08 摘除边界；容量口径与扩容建议见 deployment.md §1.1 |
| C14 | `allocPort` TOCTOU（端口冒充） | 无可移植缓解：LO 自管 acceptor（无法接管已监听 fd，`SO_REUSEPORT` 只做负载分发），TCP loopback 无可校验监听方 PID 的凭证；UNO/URP 握手只能检测非 URP 占位进程，无法阻止实现 URP 的本地攻击者。作为已接受残余风险保留，仅建议受信任单机/单租户主机（design.md §6.6、deployment.md §1、architecture.md §8） |

**影响**：约束 —— D5 从「建议 0600」收紧为强制（CLI help 同步），C14 记为已接受残余风险（design/deployment/architecture 同步）；测试 —— 新增并合并 Converter 版本/Close、密码文件权限、对象服务缓存、URP sweeper、重连与端点规范化等用例，按被测领域合并、删除按场景拆分的重复测试文件；覆盖率 —— 87.0%（≥85%）。

**质量门**：`make check` / `make cover`（87.0%）/ `make purego` / `make cross` 全绿，`golangci-lint` 0 issues，`go test -race` 干净。

### 6.25 C7 连接级服务名缓存（2026-11-23）

**问题**：`internal/engine/task.go` 每任务在 Filter 解析阶段取 `doc.SupportedServiceNames`，等于 2 次 UNO 往返（`QueryInterface` 取 `XServiceInfo` + `getSupportedServiceNames`）。§6.24 中 C7 的 per-object 缓存在生产环境永不命中——引擎每任务重新 `LoadComponentFromURL` 得到全新 `Object`，缓存随对象销毁而失效，故每任务往返**并未消除**。而 `ResolveFilter` 实际只用到服务集合中的 `DocumentService`（如 `com.sun.star.text.TextDocument`），其余服务名不参与解析。

**调研结论**：

- unoconv 完全不查询文档服务，依赖静态格式表——违反 SPEC-001 静态映射禁令，不采用。
- JODConverter 每文档最多 5 次 `supportsService()`，且 core 每次重建服务名数组，比本项目的 2 次往返更贵，不采用。
- unoserver 每文档只做 1 次查询，但只缓存 filter 表，未覆盖按类的服务名复用。
- LibreOffice core 的 `getSupportedServiceNames` 对同一文档类是静态的 3–4 个字符串，因此**按类缓存语义安全**。
- 不能用 `getImplementationName()` 作缓存 key：Writer 的 Text/Web/Global 共享同一个 `SwXTextDocument` 实现名，无法区分内容类。
- `XTypeDetection` 官方区分 flat（基于 URL/扩展名，错标文件不可靠）与 deep（基于流内容）检测；本项目采用本地内容嗅探，与 deep 检测同源、不依赖扩展名。

**备选方案对比**：

| 方案 | 做法 | 结论 |
| --- | --- | --- |
| A 不修 | 保留每任务 2 次 UNO 往返 | 拒绝：C7 性能问题未解决 |
| B 静态映射 | 用静态扩展名/格式 → FilterName 表 | 拒绝：违反 SPEC-001 静态映射禁令 |
| C 内容嗅探 + 连接缓存 | classHint 来自本地内容嗅探，按类在 Session 上缓存权威服务名 | **采用**：语义安全、行为零回归、符合 SPEC-001 |
| D impl-name 作 key | 用 `getImplementationName()` 分桶 | 拒绝：Writer 的 Text/Web/Global 共享 `SwXTextDocument`，无法区分内容类 |
| E supportsService | 每任务多次 `supportsService()` 探测 | 拒绝：JODConverter 式做法，调用次数更多且 core 每次重建数组，更贵 |

**决策**：以本地内容嗅探（DFD：ODF 的 `mimetype` / OOXML 的 `[Content_Types].xml` / CFB 的流名，不看扩展名）得到 `classHint`；在长生命周期的 `*uno.Session` 上按 `classHint` 缓存首次权威服务名列表。相同类的后续任务命中缓存、零 UNO 调用；hint 为空或无法判定时始终走权威查询。解析失败且结果来自缓存时，失效该条目并回退权威查询重试一次，保证行为零回归。

**实现要点**：

- 缓存挂在 `*uno.Session` 上（与连接同生命周期），按 `classHint` 分桶；内容分类器只输出 classHint 作为缓存 key，不参与 Filter 决策。
- 读路径用 `RWMutex`，返回切片副本，避免调用方改动污染缓存。
- 失效边界：`DiscoverCapabilities`（成功与失败都清，能力快照变化即失效）、重连/回收（新 Session）、`Close`；条目上限 16 条。
- hint 为空/不可判定 → 直接走权威查询且不写缓存；解析失败且命中缓存 → 删除该条目并回退权威查询重试一次。
- **审查加固（同日 dev-conventions 评审）**：
  - **错类缓存零回归**：`ResolveFilter` 在 auto-detect 下对"合法但属于别的类"的服务列表会成功返回错误 Filter（`err==nil`，不触发失败回退）。故在缓存 **miss** 时用 `sourceclass.go` 的 `hintFamily`/`serviceFamily` 比对 hint 族与权威服务族，两者均已知且不一致即 `InvalidateServiceCache(hint)`——错误映射不会进入长生命周期连接，当前任务仍用权威服务（Filter 正确）。补 `TestConvertPipelineServiceCacheRejectsInconsistentMiss` 回归。
  - **B2 读侧 TOCTOU**：`classifySource(srcPath)` 按路径二次打开文件，在 `LoadComponent` 之后的窗口内可能被替换，把错误 hint 写入连接缓存。加载后分类前对 path-mode 源再跑一次 `c.verifySource(srcRef)`，流输入（私有 staging 目录）豁免。
  - **容器解析去重**：`sourceclass.go` 与 `interaction/probe.go` 的 CFB/zip 有界解析抽到 `internal/container` 共享包（`OleMagic`/`DecodeCFBName`/`NextCFBSector`/`ZipWithinLimit`），两处调用方行为不变，避免两份边界逻辑各自维护产生分叉。
  - 测试按领域合并：原 `servicecache_integration_test.go` 的三个脚本化用例并入 `converter_scripted_test.go`（引擎无对应生产文件，不应按场景独立成文件）；`internal/container` 自带 CFB/zip 边界测试。
  - **自定义 LoadOptions 旁路（同日 C7 缺口修复）**：`Request.LoadOptions` 是通用 MediaDescriptor map，`FilterName` 等键可强制 LibreOffice 用另一种文档类型加载同一份字节，且不在 `protectedLoadOptions`/`requestLoadOptions` 拒绝名单中；miss 时的 `hintFamily`/`serviceFamily` 校验只在首次生效，若缓存已有「内容类 A → 服务族 A」，后续带 LoadOptions 加载成族 B 的请求会命中族 A 服务；若请求的导出 Filter 恰好属于族 A，`ResolveFilter` 返回 `err==nil`，`fromCache` 回退不触发，`storeToURL` 可能仍成功但产出错误内容。`task.go` 计算 hint 后对 `len(req.LoadOptions)!=0` 直接置空 hint（任何自定义 LoadOptions 都可能改变加载出的文档类型；这是罕见路径，牺牲其缓存命中可接受），走权威查询且不写缓存；补 `TestConvertPipelineServiceCacheBypassedByLoadOptions` 回归：两次权威服务回复不同文档族，断言第二次取权威服务、filter 选择正确、查询计数为 2，且原有缓存条目未被污染。
  - **诊断口径与文件归属（同日 minor 清理）**：`ServiceCacheStats` 原先对空 hint（禁用缓存、直连权威查询）也计入 misses，命中率被系统性低估；现仅统计非空 hint 的可缓存调用，`TestServiceNamesCacheLifecycle` 断言相应更新为 2 hits / 3 misses。`serviceconsistency.go`（族常量与 `hintFamily`/`serviceFamily`）并入 `sourceclass.go`，测试并入 `sourceclass_test.go`：两者同属"从源推导文档类型"主题；下沉到 `uno.ServiceNames` 要么让下层承担 hint 命名约定、要么新增参数并改动全部调用点，净复杂度不降反升，故保留引擎层编排、只做文件合并。行为零变化。

**对约束/测试/覆盖率的影响**：

- 约束：不引入硬编码 FilterName/扩展名映射（hint 只做缓存 key），过滤器仍由运行时 `DocumentService` 决定，符合 SPEC-001；保持 FR-04「load first, resolve second」——先加载文档、再解析 Filter，顺序不变。
- 测试：classifier 表驱动夹具测试；ServiceNames 命中/失效/并发/回退用例；engine 脚本化集成测试证明同连接同类第二次不再发起服务查询、错类提示能回退权威查询。
- 覆盖率：`-race` 干净；覆盖率不低于 85%。
- 性能收益（scripted RTT benchmark：`go test -run '^$' -bench BenchmarkServiceNamesCache -benchmem ./internal/uno`，Apple M5 / Go 1.27.4）：

  | 模拟 RTT | bypass（空 hint，2 次权威查询） | hit（固定 hint，0 次查询） |
  | --- | --- | --- |
  | 0（纯框架开销） | 295 ns/op，2 uno-calls/op | 17 ns/op，0 uno-calls/op |
  | 200 µs（loopback） | 466 µs/op，2 uno-calls/op | 17 ns/op，0 uno-calls/op |
  | 1 ms（SSH 隧道） | 2.29 ms/op，2 uno-calls/op | 18 ns/op，0 uno-calls/op |

  对照 AC-030 单次转换约 25–27 ms（本地 LO、5 KB DOCX→PDF，报告 §2）：命中消除的两次往返约占 1.9%（loopback）至 9%（SSH）的单任务耗时；批量同类文档按命中次数线性累积。命中路径自身仅 17 ns，无额外负担。**决策**：本地部署收益有限但为正，SSH + 批量同类场景有实际价值；考虑实现已交付、质量门全绿且正确性缺口已堵，保留当前方案，不再追加方案 2（能力表派生族服务集）或方案 3（合成 XServiceInfo 引用省 1 RTT）的改造。

**验证**：`make check`（含 race，lint 0 issues）/ `make cover`（87.2%，≥85%）/ `make purego` / `make cross` 全绿；新增 `sourceclass.go`（内容嗅探与族校验，10 类 / 有界读取）、`internal/container`（CFB/zip 有界解析共享包）、`servicecache.go`（连接级缓存，16 条上限 / RWMutex / 命中零 UNO 调用）、`task.go` 缓存接入 + miss 时一致性校验 + 失败回退 + 分类前 B2 复核，配套分类器表驱动测试、共享容器解析测试、缓存命中/失效/失败清缓存/并发/回退单测与引擎脚本化集成测试（同连接同文档类第二次不再发起服务查询、陈旧条目回退、按类隔离、auto-detect 错类 miss 不污染缓存）。

<a id="review-2026-11-25"></a>

### 6.26 实现审查修复与回归（2026-11-24 至 2026-11-25）

| 领域 | 已落地内容 | 提交 |
| --- | --- | --- |
| Go API 与协议边界 | `ConvertIter` 接收 `iter.Seq[*Request]`。CLI 改用 `Request` 的类型化字段。URP 缓存索引拒绝 `cacheIgnore`，握手随机数生成失败会返回错误。单次任务开始执行时即释放其排队槽位。 | `8fb5c8d`、`e1084ce`、`392740e` |
| Runtime 与 Worker | 收敛 Worker 重连状态转移。池关闭会取消在途探针与重连。Standalone 安全回收自有进程，等待监听期间进程提前退出时向上返回 `standalone.ErrProcessExited`。 | `709967d` |
| 引擎与交互 | 完善暂存 I/O 超时后的清理，收紧容器探测边界，并处理交互结束时的在途回包。 | `7fc12c9` |
| UNO 与 URP | 修正握手与读循环的竞态，补齐远程对象的引用释放。写缓存通过撤销记录回滚，服务名缓存用 `epoch` 防止刷新后写回旧条目。 | `9c80eae` |
| SDK、SSH 与 CLI | `WithConfig` 保留单独注入的交互策略。流式转换将根包校验错误按输入顺序合并。SSH 建连和 CLI 参数处理补齐错误路径。运行说明见 SDK、协议与流式指南。 | `bf31324`、`0a5027f` |
| `PROCESS_EXITED` | `mapRuntimeError` 将启动就绪等待阶段的 `standalone.ErrProcessExited` 映射成公共 `ErrProcessExit`，保留原错误链。`TestMapRuntimeError` 覆盖该映射。 | `9d4a523` |
| 交互注册与加载错误 | UNO 注册表识别 `XInteractionHandler2`，包含继承的 `handle`（FID 3）和返回 `boolean` 的 `handleInteractionRequest`（FID 4）。当前导出处理器声明 `XInteractionHandler`。`Object.Call` 保留远程异常与 context 错误，使加载失败能依据交互和容器证据分类。 | `378432d` |
| 集成测试 | 调整迭代器用例关闭 Converter 与删除输出目录的顺序。生成加密夹具时对短时握手失败作有限重试。 | `01de2b7` |

2026-11-25 的 CI 运行 `45537749556` 对 `378432d` 通过了双版本 Go 质量检查、六平台纯 Go 构建及 LibreOffice 版本矩阵作业。`XInteractionHandler2` 的注册表断言见 `TestInteractionHandlerTypesRegistered`，加载错误链回归见 `TestObjectCallErrorClassification` 和 `TestClassifyLoadFailure`。

<a id="compat-262-2026-12-11"></a>

### 6.27 LibreOffice 26.2.7.2 实测回填与 A3 EOL 门禁策略（2026-12-11）

2026-12-10 GitHub Actions 运行 `48538321165`（commit `529b847`，Ubuntu 26.04 x86_64，Go 1.27.5）在作业 `149123483090` 中以官方安装包 `LibreOffice 26.2.7.2`（`8d7f06143746b5cba8a2a22e6ebe1708753266c8`）通过全部 `TestM2*`、`TestVersionMatrix` FR-16 六步（253 个 Filter，`MATRIX RESULT version="26.2.7.2" product="LibreOffice" buildID="" filters=253 PASS`）以及加密文档、M6 双向回调和 6 容器探测等非破坏性集成测试。此前 2026-11-25 的运行 `45537749556`（commit `378432d`）也通过了同等用例。

官方 LibreOffice 26.2 分支已于 2026-11-30 到达 EOL，26.8 分支预计 2027-06-13 EOL，下一个 27.2 分支刚完成分支冻结且尚未发布正式版。用户批准采纳方案 A。

- 将 26.2.7.2 实测结果与覆盖边界回填至 `docs/compatibility.md` §1.2 与 §4，同时注明 CI 跳过了破坏性重连/断链测试且未在 26.2.7.2 上运行 1000 次长稳与三通道基准。
- 将 `.github/workflows/ci.yml` 中的 `LO 26.2.7.2` 作业从 `observational` 升级为 `gate`，移除 `continue-on-error` 与观测提示步骤，在 27.2.0 正式发布前保持双大版本硬门禁。
- 按 PRD A3 登记替换策略。27.2.0 正式发布并可从官方源获取后，将矩阵切换为 `27.2.x + 26.8.x`（26.8.x 接任兼容下限）并撤下 26.2.7.2 作业。
- 同步更新 `README.md`、`AGENTS.md`、`docs/release.md`、`docs/deployment.md`、`docs/protocol.md`、`docs/sdk-guide.md`、`docs/design-landing.md`，并在 `docs/reports/m6-interaction-report.md` 顶部补充状态注记指向最新兼容性记录。

<a id="gate-a4-a5-2026-12-11"></a>

### 6.28 覆盖率自动门禁与架构复核 A4/A5/A2 拍板（2026-12-11）

对 CI 覆盖率门禁与 §6.24 架构复核登记的公共 API 限制逐项复议并落地已拍板项：

- **CI 覆盖率门禁（方案 1A）**：`Makefile` 新增 `MIN_COVERAGE ?= 85.0` 与 `cover-check` 目标（用临时 profile 计算不含 `examples/` 的总语句覆盖率，低于阈值则以非零退出并清理临时文件），并将其接入 `make check`；本地预提交、`.github/workflows/ci.yml` 的 `quality`（Go 1.26 & stable）与 `.github/workflows/release.yml` 自动继承同一门禁。`make cover` 保持生成本地 `coverage.out` 供排查详情。
- **A4（同意调整）**：根包 `Request` 在未显式设置 `Request.ReadOnly` 时默认以 `ReadOnly: true` 加载（此前 SDK 零值为 `false`），与 `loctl` CLI（`-r/--read-only` 默认 `true`）及 `docs/design.md` §14.1「只读加载原始文档」保持一致，避免默认在源文件旁产生 `.~lock` 锁文件；需要可写加载时通过 `Request.ReadOnly = new(false)` 显式关闭（`internal/engine.Request` 的显式布尔字段语义不变）。§6.24 原文保留为历史基线。
- **A5（同意维持）**：确认保留 `Config` 公开结构体字段与 `WithConfig(Config)` 值传递（已保留 `WithLogger`/`WithInteractionHandler` 注入的私有字段），不引入私有字段 + 全套构造器的破坏性改造。
- **A2（采纳方案二）**：对照 LibreOffice 官方源码 `references/libreoffice/core` commit `34554daa75201720d66f503661ab6a6ea558eb73`（`MediaDescriptor.idl` 54 项、`sfx2/source/appl/appuno.cxx` 80+ 项、`sfxbasemodel.cxx` `impl_store`/`storeToURL`、`pdfexport.cxx` 77–80 项过滤器参数）以及 JODConverter、unoserver、unoconv、Gotenberg 的分层实践，核实原 `Request.Options` 仅为 6 键封闭白名单，从不透传给 LibreOffice，真正承载跨版本扩展的是 `MediaDescriptor` 顶层属性与 `FilterData`。
  - 移除根包 `Request.Options` 与 `applyOption`，统一由强类型字段（`Password`/`FilterName`/`Timeout`/`ReadOnly`/`Overwrite`/`InteractionHandler`）承载 SDK 高频任务控制。
  - 保留 `FilterData`（配 `PDFExportOptions` 助手）与 `LoadOptions`，并在根包与 `internal/engine.Request` 新增对称的顶层导出扩展 `StoreOptions map[string]any`（用于 `FilterOptions`/`SelectionOnly`/`NoThumbnail` 等顶层 `storeToURL` 属性），CLI `convert`/`batch` 同步新增 `--store-options JSON`。
  - `internal/engine/properties.go` 导出 `ValidatePropertyMaps`，按字典序确定性校验空白键与标量类型，并补齐保留键边界：`LoadOptions` 拒绝安全固定键（`Hidden`/`MacroExecutionMode`/`OpenFlags`/`UpdateDocMode`）、强类型专有键（`InputStream`/`InteractionHandler`/`Password`/`ReadOnly`/`Stream`）及源 URL/结构化加密保留键（`EncryptionData`/`FileName`/`URL`）；`StoreOptions` 拒绝强类型专有键（`FilterData`/`FilterName`/`OutputStream`/`Overwrite`/`Stream`）及破坏暂存输出/签名校验/输出加密/交互契约的保留键（`AsTemplate`/`CopyStreamIfPossible`/`DocumentOpenPassword`/`EncryptFile`/`EncryptionData`/`ExportDirectory`/`FileName`/`InputStream`/`InteractionHandler`/`ModifyPasswordInfo`/`Password`/`PasswordToModify`/`SaveACopy`/`SaveTo`/`StreamForOutput`/`Unpacked`/`URL`；其中 `EncryptFile`/`DocumentOpenPassword` 依据 `sfx2/source/doc/objstor.cxx:3244-3269` 会在 `writer_pdf_Export` 路径覆盖 `SID_FILTER_DATA`，`InteractionHandler` 仅在加载阶段挂载）。
  - 根包 `toConverterRequest()` 对 `FilterData`/`LoadOptions`/`StoreOptions` 执行 `maps.Clone` 消除调用方并发改写竞争，并前置调用 `engine.ValidatePropertyMaps`，使非法属性在进入引擎前即统一返回 `INVALID_CONFIG`、不污染 `Metrics().TasksStarted`。
- **暂缓项**：Q11（`.golangci.yaml` 的 `exhaustruct_v5` 全量忽略）按用户安排暂不处理。
- **验证**：`make check`（`lint-config`/`build`/`vet`/`test`/`race`/`cover-check`/`lint`）、`make purego`、`make cross`（六平台 `CGO_ENABLED=0`）全绿，总语句覆盖率 `90.7%`（当时的 M6 记录；最终 HEAD 2026-12-11 复测为 **90.6%**，见 §6.29 / `docs/compatibility.md` §4，≥ 85.0% 门禁），`golangci-lint` 0 issues。

<a id="release-readiness-2026-12-11"></a>

### 6.29 v1.0 发布就绪收口（spec-006 W0~W8，2026-12-11）

> **注记（2026-12-15）**：本节是 2026-12-11 时点记录，已被 §6.30（首次发布范围，2026-12-12）、§6.31（2026-12-13）与 §6.32（2026-12-15）修订。其中 W0 的「FR-02 任务级重试延期至 v1.1」以及 W7 的「『v1.0 不实现重试』表述经核对一致」自 2026-12-12 起不再代表当前状态：重试已纳入 v1.0 首发范围（默认关闭，见 §6.30 与 SPEC-006 §12）。§6.30 同时更新了发布动作前置条件（仓库保持私有，首个 tag 待 27.2 正式版与 26.8 双硬门禁及其余验收通过后创建）。原文保留为当时记录。

按 `docs/spec/spec-006-v1.0-release-readiness.md` 落地全部工作项。本轮**不引入任何运行时行为变更**（仅测试辅助函数、CI 与文档）。

- **W0**：`docs/prd/prd-003-v1.0-release-readiness.md` 修订为 v0.5，登记 **FR-02 任务级重试延期至 v1.1**（四个重试判定条件在现有代码下交集为空），连带 US-001/002/003/010、AC-102~AC-114、AC-126~AC-130 与 Q-01~Q-03 标注为不适用；AC-101 改写为「最终代码无行为回归」。本轮零重试代码、不新增 `Metrics` 字段。
- **W1**：版本标识五处统一为 `1.0.0` / `v1.0.0`（`cmd/loctl/version.go`、`Makefile`、`.github/workflows/release.yml`、`docs/release.md`、新建 `CHANGELOG.md`）；`docs/release.md` §4 外部 import 冒烟补 `go mod tidy`。
- **W2**：AC-040 / R4 口径统一为「24.x / 25.x 不在支持矩阵内，不承诺导出对象协商，也不承诺降级兜底可用」，AC-040 收口为「通过（范围外版本不承诺）」；`docs/reports/m6-interaction-report.md`、`docs/decisions-and-open-questions.md` §6.13/§6.5、`docs/spec/spec-005-m6-interaction-handler.md`、`docs/compatibility.md` §4 同步，均保留历史原文 + 状态注记。
- **W3**：新增 `testdata/`（三类样例）、`windows_smoke_test.go`（`//go:build windows`）与 `internal/engine/output_windows_test.go`，以及 `windows-smoke` CI 阻断作业（MSI 缓存 + 静默安装 + 选用 `soffice.com`）。Windows 已知限制如实记录（无 Job Objects、进程树不回收、`GracefulSignal`=Kill、`syncDir` 仅 payload 落盘）。**本机无 Windows 真机，未本地实测；CI run `48779221869` 已全绿（含 `TestWindowsSmoke`、`TestWindowsSmokeSDKOwnedStaging` 与两个 Windows 输出分支用例）。**
- **W4**：新增 `ssh_e2e_test.go`（env 门控，覆盖正常转换 / host key 不匹配 / 认证失败 / 转发被拒四类路径）与 `ssh-e2e` CI 阻断作业（真实 sshd + 真实 LO）。**本机非 root 无法完成 sshd 沙箱初始化（`ssh_sandbox_child: sandbox_init: Operation not permitted`），未本地实测**；CI run `48779221869` 已通过 `TestSSHE2E` 四个子路径。
- **W5**：`internal/engine/integration_test.go` 的 `portListens`/`killLO` 改用 `exec.LookPath("lsof")`（缺失即 `t.Fatalf`，不 Skip）；`lo-matrix` 新增稳定性/基准小值冒烟 step 与 26.2.7.2 破坏性 step。2026-12-11 晚补齐本机 26.2.7.2 长稳（1000 次）、三通道基准（N=50）与两个破坏性用例实测，全部 PASS，数据见 `docs/compatibility.md`（本机实测）；CI 小值冒烟与破坏性 step 另已在 run `48779221869` 全绿。
- **W6**：最终 HEAD 本机全量回归（26.8.3.1），数据回填 `docs/compatibility.md` §2/§3 与 README：非破坏性回归（与 CI 主 step 同命令）24 PASS / 0 FAIL / 0 SKIP、`MATRIX RESULT … filters=252 PASS`；长稳 1000 次 ×2 + 3000 次趋势判别；三通道基准 N=50；故障套件（含两个破坏性用例，各自独立一次性实例）全部 PASS。
- **W7**：文档一致性同步（PRD-003、26.2 观测态残留、错误码 22、Overwrite 过时结论、覆盖率与冒烟、README、`compatibility` §1.2/§2/§3/§4）。「v1.0 不实现重试」表述经核对与 PRD-001/附录/PRD-002/SDK 指南/架构/部署/设计/决策 Q7·D17/spec-002~005 一致，未作修改。
- **W8**：`make check` 0 issues（覆盖率 90.6% ≥ 85%）、`make cross` PASS、外部 import 冒烟通过；tag / push / Release 由维护者执行，自动化不代劳。

**本轮发现与处置**

1. `TestBenchChannels` 三通道共用输出目录，在 §6.28 落地的 `refuseExistingDest` 之后第二个通道首个任务即被拒（该用例自 M4 起未重跑，故问题潜伏）；改为每通道独立子目录，仅测试侧改动，测量口径不变。
2. 破坏性用例不可共用一次实例（`spawnLO` 的 `t.Cleanup` 会回收自己拉起的进程，后一个用例 `New()` 阶段即 `connection refused`）；`lo-matrix` 破坏性 step 改为**每个用例一个全新一次性实例**。
3. 复用带残留打开文档的 scratch 实例会让同一文档 URL 的 `loadComponentFromURL` 无限阻塞（被污染实例 `internal/uno` 300 s 超时 vs 全新实例 `ok 0.310 s`，同一实例上 `internal/engine` 仍正常推进）；确立「每次运行使用全新 profile + 独立端口」的运行约定，见 `docs/compatibility.md` §2.4/§5。
4. **A17 首尾均值差口径已收口**：本次三次运行首尾段均值差为 +24% ~ +54%，原因是采样点处于不同 GC 相位；N=3000 判别显示堆在固定区间锯齿振荡、无单调增长，峰值 ≤ 4 MB、goroutine 与残留判定均满足。发布判定使用无单调增长、峰值、goroutine 和残留四项硬条件，首尾均值差仅作诊断数据。
5. **26.2.7.2 本机覆盖已补齐（2026-12-11 晚）**：用户启用 VPN 代理后重新断点续传，官方 aarch64 dmg 下载完成并校验 SHA-256 `7bbacb5a…72cc` 一致，解压到 `/tmp/lo-262/app`（未覆盖 `/Applications` 的 26.8.3.1）。本机在该版本上完成 1000 次长稳（0 失败、无残留、goroutine 7→7、首尾均值差 +10.8%、峰值 3433 KB，满足 A17 四项口径）、三通道基准 N=50（结束 live=0）与两个破坏性用例（各自独立实例，均 PASS），数据回填 `docs/compatibility.md` §1.2/§2.1/§2.2/§3/§4，**均标注为本机实测，不冒充 CI 结论**。
6. **CI 首次运行暴露 Linux 清理缺陷（2026-12-11，已修）**：run `48776675558` 中 26.2 小值冒烟通过、破坏性用例 1 通过，但用例 2 因端口 2003 仍被占用而未启动。根因：Linux `soffice` 启动器 fork 的 `soffice.bin` 才监听 URP，`spawnLO` 的 `t.Cleanup` 只 kill 启动器，留下 orphan。已抽出 `listenerPIDs`/`killPIDs`，`spawnLO` 清理时按端口 kill 真实监听者并等待端口关闭；CI step 增加 `release_port` 防御性回收与 warning。本机 26.2.7.2 两用例复测 PASS 且端口释放；修复后的新 CI run `48779221869`（commit `ff59e09`）全绿，两个破坏性用例均 PASS。

**CI 验证收口（2026-12-11）**：run `48779221869`（commit `ff59e09`）七个作业全绿——quality ×2、cross、`lo-matrix` 26.8/26.2、`windows-smoke`、`ssh-e2e`；26.2 小值冒烟与两个破坏性用例均 PASS。随后清理 Node.js 20 弃用告警（`actions/cache@v4` → `v6`、`actions/github-script@v7` → `v9`），run `48780516774`（commit `a7350a6`）再次全绿且无 annotations；再修复 `TestCallContextCancel` 在 `-race` 下的偶发断言竞态（仅测试侧），**最终 run `48782088339`（commit `0e02f01`）七作业全绿、无 annotations**。详见 `docs/compatibility.md` §1.2/§2.4/§4/§6。

**待维护者动作**：按 `docs/release.md` 执行 `git tag -s v1.0.0`、push 与 Release 创建。

### 6.30 首次发布范围（2026-12-12）

维护者将已登记的延期与后续候选纳入首发，包括 FR-13、FR-18、D16、PRD-002 后续交互和已知实现缺口。本决定更新 §6.29 的发布动作前置条件。仓库保持私有，第一个 tag 须等 27.2 正式版与 26.8 双硬门禁及其余验收全部通过后创建。旧 CI、本机长稳和基准仍作为对应提交和版本的历史证据。[验收清单](spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12)

### 6.31 流式背压、重连窗口与错误分类（2026-12-13）

- **FR-19 / AC-027**　此前 SDK 与引擎分别缓存乱序结果。首项阻塞时，先完成的任务或校验失败的项可以持续积累。现在两层共用 `engine.RunStream`。从接收请求到按序交付结果，每项占用一个名额，单条流上限为实际 Worker 数加 `Prefetch`。校验失败沿用根包错误，跳过任务执行和指标计数。取消会停止读取，执行者可以退出，调用方无需继续读取才能释放它们。
- **FR-09 / AC-014、AC-015**　`worker.ReconnectPolicy.Validate` 统一校验显式配置，拒绝非有限退避倍数。首次立即拨号，第一次等待使用完整的 `InitialInterval`，用过后才递增。进程就绪后的拨号、探测、退避共用 `TotalWindow`。重连时允许拨号器返回另一种 `Session` 实现。最后一个 Worker 下线后，等待任务收到 `WORKER_UNHEALTHY` 和底层失败原因。后台重连超时或取消不会改变等待任务的失败分类。
- **FR-02、FR-07、FR-15**　配置错误在校验处标记，公共码不再依赖错误消息的措辞。共享目录解析保留文件系统错误。根包补齐 `WorkerMetric` 值别名，指标短写返回 `io.ErrShortWrite`。
- **FR-11**　`globalFlags.config` 集中选择本地或远程模式。CLI 指定 SSH 网关时要求 `host:port`，避免 `pipe://` 让连接落到本机。`preview` 和 `extract` 共用文件参数解析。版本探测失败仍输出构建信息，单元测试使用无效配置和模拟 Runtime 覆盖两种失败路径。

[本机验证记录](compatibility.md#bounded-stream-reconnect-2026-12-13)覆盖两个 Go 版本、两个 LibreOffice 版本和六平台纯 Go 构建。§6.30 的首次发布门槛保持不变。

<a id="purego-simplification-2026-12-15"></a>

### 6.32 纯 Go 检查简化（2026-12-15）

用户决定删除纯 Go 静态检查脚本及其相关操作，只保留 `CGO_ENABLED=0` 构建通过作为纯 Go 约束验证，不维护复杂脚本逻辑。

- 删除 `scripts/check-purego.sh`；`Makefile` 移除 `purego` 目标，`cross` 简化为六平台 `CGO_ENABLED=0 go build ./...` 循环（不再执行静态检查，不再输出 `dist/purego/` 产物）。
- `.github/workflows/ci.yml` 的 `cross` 作业更名为 `cross compile (CGO_ENABLED=0)`，仅运行 `make cross`，移除纯 Go 结果摘要与交叉编译产物上传；`.github/workflows/release.yml` 对应步骤名称同步调整，作业名正则仍匹配。
- 文档同步：`AGENTS.md`、`.github/CONTRIBUTING.md`、`README.md`、`CHANGELOG.md`、`.gitignore`（注释）、`docs/architecture.md`、`docs/deployment.md`、`docs/release.md`、`docs/design-landing.md`（状态注记）、`docs/compatibility.md`（状态注记）、`docs/reports/ac-012-purego.md`（状态注记）、`docs/prd/prd-001-go-libreoffice-uno-urp-converter.md`（A5）、`docs/prd/prd-003-v1.0-release-readiness.md`、`docs/spec/spec-004-m5-release.md` 与 `docs/spec/spec-006-v1.0-release-readiness.md`（状态注记）。历史规格、报告与决策记录中的旧条目保留为决策时基线。
- 验证：`make build`、`make cross`、`make check` 通过；workflow YAML 语法校验通过。

<a id="second-review-2026-12-15"></a>

### 6.33 二次复核修复（2026-12-15）

- **URP 回调降级回复**　`serve()` 入站队列满与 `dispatch()` handler 返回错误/panic 不再发送合成 void 方法的成功回复。LibreOffice 按挂起请求的真实方法签名解码非异常回复，非 void 回调会因字节不足拆桥；现统一回带 `RuntimeException` 的异常 Reply（异常回复只编码 `Any`，与签名无关，`bridge.cxx` 交给回调调用方）。§6.16 的旧方案以本节为准，原条目保留为历史记录；新增非 void 回调的异常回复解码与连接存活测试。
- **`MasterPasswordRequest` 分类**　`engine.isPasswordRequest` 补齐 `com.sun.star.task.MasterPasswordRequest`，与 `uno` 注册表及 `interaction.IsPasswordEvent` 一致；无交互处理器时该异常映射为 `ENCRYPTED_DOCUMENT` 并保持显式加载故障语义，不再落为 `UNO_PROTOCOL_ERROR`。

<a id="loctl-goreleaser-2026-12-22"></a>

### 6.34 CLI 更名与 GoReleaser 发布改造（PRD-004 / SPEC-007，2026-12-22）

- CLI 由旧命令/目录更名为 `loctl`（`cmd/loctl`），不保留别名；SDK 包名 `loconvert`、模块路径与 `loconvert_*` 指标不变。`contentFailure`、`serve` 启动/监听、`closeConverter` 的原始错误，以及全局与子命令的 `flag.Parse` 错误，统一以 `loctl: ` 前缀输出（后者附对应 usage）。
- 发布改为 `.goreleaser.yaml`（v2）与 `goreleaser-action@v7`：31 个平台归档（含 `LICENSE`）、`SHA256SUMS`、changelog 与 GitHub Release；push 与 `workflow_dispatch` 均显式设置 `GORELEASER_CURRENT_TAG`；`ci.yml` 新增 `release-config` job；`Makefile` 新增 `release-check`/`release-snapshot`，`clean` 清理 `dist/`。
- 失败清理步骤：发布前预检该 tag 是否已有 Release；仅当 GoReleaser 发布步骤自身失败（`steps.publish.outcome == 'failure'`）且运行前不存在既有 Release 时删除本次产生的半成品 Release（不删 tag、不删既有 Release）；前序步骤失败不会触发清理。
- 新增 `skills/loctl/SKILL.md` 用户操作技能；当前文档、Issue 模板同步为 `loctl`，9 份历史快照保留原文并加更名提示。详见 `docs/release.md` 与 `docs/spec/spec-007-loctl-cli-goreleaser.md`。

<a id="build-identity-unification-2026-12-29"></a>

### 6.35 本地构建/安装版本信息统一与 ldflags 变量更名（2026-12-29）

参考维护者另一项目 `netease-cloud-music` 的 Makefile 与版本处理，统一 `loctl` 本地构建和安装体验：

- **Makefile**：`make build` 保持 `CGO_ENABLED=0 go build ./...` 全包纯 Go 门禁不变。`make build-cli` 改为依赖 `buildinfo`、使用共享 `LDFLAGS` 构建到 `"$(BUILD_DIR)/loctl$(EXE)"`（默认 `dist/bin/loctl`）；新增 `make install` 与 `make buildinfo`，共享 `BUILD_VERSION`、`COMMIT_HASH`、`BUILD_TIME`（`date "+%Y-%m-%d %H:%M:%S%z"`）与 `LDFLAGS`，并在编译/安装前打印 `Current Version` / `Current Branch`（非 git 目录显示 `unknown`）/ `Current Commit Hash` / `Current Build Time`。
  - **2026-12-29 审核复核修订（未发布正式版前提）**：
    1. `BUILD_VERSION` 采用非空取值链「HEAD 精确 tag → 当前分支（`filter-out HEAD`）→ `dev`」，`COMMIT_HASH` 取 `git rev-parse --short=7 HEAD` 并在 `git status --porcelain` 非空时追加 `-dirty`、非 git 目录兜底 `unknown`；通过 `ifeq ($(strip $(VAR)),)` + `override ... :=` 同时支持环境变量（`BUILD_VERSION=v1.0.0 make build-cli`）与 Make 参数（`make build-cli BUILD_VERSION=v1.0.0`）覆盖，并保证单次求值及空白覆盖自动回退，使 `buildinfo` 打印值与二进制 `--version` 始终一致；显式传非空 `COMMIT_HASH` 原样生效、不强加 `-dirty`。
    2. 将该组 git/date `$(shell ...)` 推导限定在 `ifneq ($(filter buildinfo build-cli install,$(MAKECMDGOALS)),)` 内，避免 `make help`/`test`/`lint`/`check` 等无关目标额外 fork 子进程；合并重复的 `GOLANGCI_LINT_EXE` 到 `EXE` 并为 `BUILD_DIR` 补齐引号。
    3. 旧 `VERSION=...` 覆盖参数**不做兼容映射也不加 `$(error)` 拦截**：项目尚未发布正式版本，无外部脚本契约负担，仓库内 CI/文档已全部改用 `BUILD_VERSION`；保留 `VERSION` 兼容映射违背 YAGNI，单独拦截 `VERSION` 又与 Make 对其他未使用/拼错变量静默忽略的固有语义不一致。
- **CLI 变量与兜底**：`cmd/loctl/version.go` 改为导出空默认 `var Version, Commit, BuildTime string`，ldflags 键改为 `main.Version` / `main.Commit` / `main.BuildTime`；内部用未导出 `buildIdentity` 结构体替代三串位置参数并消除旧参数名 `commitHash`。`resolveBuildInfo` 对空值依次回退 `runtime/debug.ReadBuildInfo()` 的 `Main.Version`（排除 `(devel)`，同时覆盖 `go install ...@vX.Y.Z` 与 Go 1.24+ 本地 VCS 构建的自动版本/伪版本）、`vcs.time`、`vcs.revision`（截断 7 位，`vcs.modified=true` 加 `-dirty`），最终兜底 `dev` / `unknown`。输出保留 `loctl (go-libreoffice-convert) <version>` / `build_time:` / `commit:` 三行格式，`version` 子命令保留 LibreOffice Runtime 探测。
- **发布契约**：`.goreleaser.yaml` 同步改用新变量名，注入值仍为 `.Tag` / `.CommitDate` / `.FullCommit`（发布二进制注入版本带 `v`、完整 40 位 commit、UTC RFC3339 提交时间）。`release.yml` 默认 `v1.0.0` 与 CHANGELOG `[1.0.0]` 不变。
- **取代的旧约定**：本节取代 §6.29 / PRD-003 FR-01 / SPEC-006 AC-115 中「源码硬编码默认 `1.0.0` + Makefile `VERSION ?= v1.0.0`」的前缀一致条款，以及 PRD-004 / SPEC-007 中的小写 `main.version` / `main.buildTime` / `main.commitHash` 变量名和 `make build-cli` 的 `VERSION` 变量；相关历史文档保留原文并加变更注记，`docs/release.md` §1、`AGENTS.md`、`README.md`、`CHANGELOG.md` 已同步。
- **验证结果（2026-12-29，Go 1.27.5 / GNU Make 3.81）**：`make check` 全绿（总语句覆盖率 **87.9%** ≥ 85.0%，`cmd/loctl` 95.0%，`cmd/loctl/version.go` 100.0%，`golangci-lint` 0 issues）、`make cross`（六平台 `CGO_ENABLED=0`）通过、`make release-check` 通过；已实测 `make build-cli`、`make install`、环境变量/Make 参数/空值覆盖、含空格 `BUILD_DIR`、非 git 目录、detached HEAD、精确 tag 及直接 `go build` / `go build -buildvcs=false` / `go run`。

### 6.36 `OutputFormat` 选填与三级消歧落地（2026-12-29）

- 决策与实测依据见 **D23**。
- 代码改动：`internal/uno/capabilities.go`（采集 `TypeDetection.Preferred`、新增 `FilterPreferred = 0x10000000`，对应上游 `SfxFilterFlags::PREFERED`）、`internal/uno/filter.go`（`Filter.TypePreferred` 字段 + `ResolveFilter` 三级 `filterDisambiguators`/`narrowFilters` 消歧，保持纯函数与深拷贝）、`internal/engine/task.go`（纯函数 `ResolveFormat`，收拢进 `validateRequestWithSource` 并在 `c.convert` 校验通过后回填 `req.Format`/`res.Format`，同时提前拦截首尾空白 `FilterName`、纯点 `Format` 与尾斜杠目录路径）、`internal/engine/types.go` 与根 `request.go`（`toEngineRequest` 接入 `engine.ResolveFormat` 及 `FilterName` 空白预检并包装为 `ErrInvalidConfig`）、`cmd/loctl/convert.go`（`commonConvertFlags.validate` 去掉强制 `--format` 检查并拦截纯点 `--format` 与含首尾空白 `--filter`，合并出 `validateTargetFormat` 供 `convert` 与 `preview` 共用）、`cmd/loctl/content.go`（`preview` 在 `newConverter` 前通过 `validateTargetFormat` 预检非 `.pdf` 目标后缀）、`cmd/loctl/batch.go`（显式保留 `batch` 必须给 `--format` 或 `--filter` 的校验）、`cmd/loctl/main.go`（帮助文本同步与列对齐）、`content.go`（`Preview` 契约注释）、`examples/single.go`（`errors` 场景改用无后缀目标避免被冲突预检拦截）。
- 既有测试适配：原先将“`.pdf` 后缀 + 空 `OutputFormat`”视为非法的根包流校验测试改为无后缀目标路径；原先 `Format="docx"` 但目标为 `.pdf` 以测试 Filter 解析失败的脚本化测试改为目标后缀同步 `.docx`；`TestValidateRequestWithSource`/`TestValidateRequestWithSourceSelfOverwrite` 同步为合并后的引擎校验契约；CLI usage/校验测试同步新口径。
- 新增单测：`TestResolveFilterDisambiguation`、`TestDiscoverCapabilitiesReadsTypePreferred`、`TestResolveFormat`、`TestConvertResolvesFormatFromDestinationExtension`、`TestToConverterRequestOptionalOutputFormat`、`TestConvertStreamItemInfersFormatFromExtension`、`TestValidateTargetFormat`、`TestCmdConvertInfersFormatFromDST` 及 CLI 冲突/纯点格式/空白 Filter/`preview` 后缀预检/`Preview` 冲突/`ConvertBatch` 全非法顺序用例。
- 真实 LibreOffice 26.8.3.1（隔离 profile、端口 21100）集成验证：SDK 12 项与 CLI 6 项场景全部通过（详见 D23 实测依据），验证后已关闭该临时实例并清理临时 profile/产物。

### 6.37 `loctl` 版本查询只读本地构建信息（2026-12-30）

查询 CLI 版本无需启动本机 LibreOffice 或连接远端。`loctl -v`、`loctl --version` 和 `loctl version` 在处理运行时配置前完成，首行仅显示 `loctl (go-libreoffice-convert)`，下方依次列出 `version`、`build_time`、`commit`、`go_version` 和 `os_arch`。字段缩进两格，值左对齐。原先从首行解析版本的脚本需改读 `version` 字段。

`buildInfo` 统一处理构建信息回退和输出格式，沿用 §6.35 的字段取值优先级。Go 版本和目标系统/架构分别取自 `runtime.Version()` 和 `runtime.GOOS` / `runtime.GOARCH`。

这项变更取代 FR-11、PRD-004 FR-01、SPEC-007 §4 和 §6.35 中关于 `version` 探测 LibreOffice 的约定。需要查询 LibreOffice 版本时可使用 `loctl health`。SDK 的 `Runtime()` 保持不变。

### 6.38 Standalone 进程监督退避重试与重连就绪门控（2027-01-01）

- **背景与问题**：默认参数下 Standalone 的 `supervise`/`restartWorker` 在单次重启失败（`startProcess` 失败或 `waitReady` 超时）时即退出监督，`RestartLimit`（默认 3）名不副实，Worker 进程永久无人拉起。与此同时，在途请求触发意外断连后，Pool 的重连按默认 `MaxAttempts=3` 与 0/200ms/400ms 退避约 0.6s 就耗尽拨号次数，把 Worker 永久置 `removed`——而监督默认要等 `RestartBackoff`（1s）后才开始重启进程，形成「监督还没拉起、重连已判死刑」的错配。
- **决策 A1（监督退避重试与真实预算）**：`supervise` 把一次进程损失视为一次恢复事件。意外退出后每次重启尝试前先等 `RestartBackoff`（可被 `Close` 打断，首次尝试前同样先等）；单次 `startProcess` 失败（尚未产出进程）或 `waitReady` 未就绪只消耗 1 次尝试额度并继续退避重试；累计意外退出尝试 `w.restarts < RestartLimit`（成功恢复不清零）才继续。新进程仅在 `waitReady` 通过后替换发布（`waitReady` 未就绪的新启动进程先 `stop` 清理）。累计耗尽打 `"standalone: restart limit reached, worker stays down"` 错误日志并退出监督，该进程不再拉起。计划内 RSS 回收不消耗也不检查 `w.restarts` 累计额度（初稿为单事件最多 `RestartLimit` 次，后经 2027-01-02 决策 B2 E+ 收敛为单事件 1 次并补取消传播与延迟登记，详见下）。RSS 最终失败或取消后监督同样退出。
- **决策 B1（非 RSS 重连进程就绪门控 + 循环内复查，2027-01-01 复核后补入二次复查）**：Pool 非 RSS 重连（`reconnect(w, nil)`）在 `MaxAttempts`/`TotalWindow` 计时前先调用一次内部钩子 `ProcessReady`，且进入拨号循环后每次后续拨号前（`attempts > 0`、退避 sleep 与 `window` 检查之后、`attempts++` 之前）再调用一次 `ProcessReady` 复查。该钩子仅由 `convert.go` 在 Standalone 模式注入（`Runtime.WaitProcessReady`，与 `MaxMemoryBytes` 无关）；Remote 不注入，行为与原先 100% 一致。补入循环内复查的原因：仅查入口一次时，门控通过后进程若在监督 `RestartBackoff`（默认 1s）内二次崩溃，后续 3 次拨号仍会在 0.6s 内打空并永久 `removed`（`StateRemoved` 是 Pool 终态，之后即便监督拉起进程也不会再连）。复查语义：
  - **计时与 ctx**：循环内复查传外层 Pool 生命周期 ctx（`p.stopContext()`，非 `window`），不被 `window` 提前打断；`deadline` 只在循环入口计算一次、**不因复查续期**；复查不消耗也不增加 `MaxAttempts`，实际发生 N 次重连 dial 前恰好有 N 次门控/复查调用。复查前先查一次 `window.Err()`/`deadline`（已超窗不再多调钩子直接 break），复查返回 `nil` 后再查一次（耗完窗口剩余时间则直接 break 按 `TotalWindow` 耗尽 `failReconnect` 且 `lastErr` 合并 `context.DeadlineExceeded`，不再发起超窗拨号）。
  - **存活与错误处理**：`WaitProcessReady` 以 `ready && done 未关闭` 判断进程存活：已存活立即返回 `nil`（不误伤连接级回收、进程未死的瞬时故障以及「进程活着但 UNO 连不上」的拨号节奏，0/200/600ms 不变）；进程又退出/未就绪且 `w.supervising` 时通过 `r.mu` 内 close-and-recreate 的 `w.changed` 等待新进程发布、监督退出或 ctx/Runtime 关闭。入口门控或循环内复查返回非 nil 且 Pool 自身 `ctx.Err() == nil` 时均 `failReconnect` 置 `removed`（循环内复查失败立即 `return`，不再做剩余无效拨号；`w.supervising == false` 报 `errSupervisionStopped`）。Pool 只检查自身 `ctx.Err()`（对应 `healthStop`）：正常 `Close` 安全性来自 `Converter.Close` 先关 Pool（`ctx.Err() != nil`）再关 Runtime，此时钩子返回错误也不调 `failReconnect`、不打 worker removed 错误日志；若单独先关 Runtime 而 Pool 未关（`ctx.Err() == nil`），仍会 `failReconnect` 置 `removed`（不会卡在 `reconnecting`）。RSS 计划内路径（`restart != nil`）先同步等重启成功再起算 `TotalWindow`，入口与循环内都不调用 `ProcessReady`。循环内复查只解决「进程又死了」，不解决「进程僵活但 UNO 持续探针不过」（后者仍按 `MaxAttempts`/`TotalWindow` 有界收敛）。
- **决策 C1（空闲崩溃「假 idle」窗口文档化，不改代码）**：保持默认 `Health.Interval=10s`/`Timeout=5s`/`Failures=3` 与状态机不变：空闲 Worker 第 1、2 次探针失败仍 `idle` 可租，第 3 次连续失败才直接转 `reconnecting`（不经 `unhealthy`）；无需业务流量最坏约 30s（挂超时上界约 `Failures × (Interval + Timeout)` ≈ 45s）自动进入重连。窗口内租到旧 `w.conn` 的任务失败（典型 `UNO_CONNECT_FAILED`/`TRANSPORT_DIAL_FAILED`，另有 `CONVERSION_TIMEOUT`/`TaskUnknown` 等例外）属不可复用错误，会经 `Pool.Drain` 立即唤醒健康循环加速下一次失败探针转重连；旧 URP 会话不可自愈，须等 Pool 重连换新连接。对时延敏感可调小 `Health.Interval` 或 `Health.Failures`（同时作用于 Remote，且更低阈值更易把瞬时卡顿放大为连接重建）。详见 `docs/deployment.md` §4「空闲进程崩溃的假 idle 窗口」。
- **决策 B2（RSS 单事件单次尝试、取消传播与延迟登记——E+ 方案，2027-01-02）**：针对复审存疑项 B2（RSS 单事件最坏墙钟上界放大且不感知 action `restartCtx` 取消），维护者选定 **E+**（在方案 E 基础上把单次 RSS 事件重试预算由 `RestartLimit` 改为 **1 次**），而未采用「改监督状态机绑定 `restartCtx` 并在取消后回落普通意外恢复」的替代路线。机制如下：
  - **取消感知与子问题①（墙钟上界）关系澄清**：Pool 传给 RSS action 的 `restartCtx` 是 `p.stopContext()`（`healthStop`），无 deadline，生产代码中仅 `Pool.Close` 会取消它。因此单纯把 `restartCtx` 绑进重试循环只能解决「有取消时立即停」（子问题②），**不能缩短无取消时的墙钟上界**；E+ 额外把单次 RSS 事件限制为 **1 次**重启尝试，使无取消时的单事件墙钟上界由多轮叠加收敛为一次停启周期：默认参数下理论上限 `旧进程 stop(≤2×ShutdownTimeout=20s) + RestartBackoff(1s) + waitReady(≤StartupTimeout=30s) + 未就绪进程 stop(≤20s)` ≈ **71s**（常见僵死场景优雅停不掉而 SIGKILL 秒退时典型上界约 `10+1+30+10 = 51s`；正常成功约 3~4s），且 `TotalWindow` 仍在 `restart(ctx)` 成功后起算、口径不变。代价是 RSS 偶发重启失败不再有第 2、3 次自动重试，失败即交 Pool 按现有策略 `failReconnect` 置 `removed`。
  - **不可变请求对象与取消传播**：`w.recycling` 改为 `*recycleRequest{canceled, done, cancelErr}`（`canceled <-chan struct{}` 即 `reqCtx.Done()`，避免在结构体里存 `context.Context` 触发 `containedctx`；`done` cap=1、只写一次、从不 close；`cancelErr func() error` 即 `restartCtx.Err`，用于保留 `DeadlineExceeded` 等真实原因）。action 内用 `context.WithCancel(restartCtx)` 建 `reqCtx` 并 `defer reqCancel()` 后构造 `req`，**先写 `w.recycling` 再 `current.stop`**；`current.stop` 成功或失败都保留 `w.recycling`（`defer reqCancel` 关闭 `req.canceled`），成功后进入 `select` 等 `restartCtx.Done()` / `r.stopCh` / `req.done`（`r.closing` 与 `<-r.stopCh` 返回 `errRuntimeClosed`，仅 `<-r.stopCh` 分支调用 `clearRecycling` 清理），使进程退出（无论 `stop` 失败后的迟到退出，还是 `stop` 成功后 `restartCtx` 超时/取消）都被 `supervise` 认领后按取消退出监督，不会按意外崩溃走普通恢复消耗 `w.restarts` 重启已被 Pool 置 `removed` 的 Worker。`recoverWorker` 用 `context.WithCancel(ctx)` 建 `eventCtx` 并 `defer cancel()`，启动时先同步检查 `req.canceled` 已关闭则立即 `cancel()`（不等调度），再接一个极短生命周期桥接 goroutine `select { case <-req.canceled: cancel(); case <-eventCtx.Done(): }` 把取消链接到 `eventCtx`（`defer cancel()` 保证无论哪条路径返回 `eventCtx.Done()` 都会关闭、桥接 goroutine 绝不泄漏，未运行 `supervise` 的手工测试 `req.canceled=nil` 时也只靠 `eventCtx.Done()` 正常退出），循环内判断、`restartWorker`（退避 `select` 与 `waitReady`）统一使用 `eventCtx`。因此 `restartCtx` 取消、Runtime `Close`、action 任一提前返回（含 `current.stop` 报错）都会立即打断退避/`waitReady` 并清理未就绪候选进程，不会盲目跑剩余重试或在 Pool 放弃后养出无人连接的孤儿进程。`req.canceled` 在发布到 `w.recycling` 前已固定且终身非 nil 不可变，杜绝了事后补写 ctx 的 nil 解引用 / 数据竞争窗口；`restartWorker` 发布新进程前把 `r.closing` 检查扩为 `r.closing || ctx.Err() != nil`，避免取消后发布；一旦发布成功返回 nil，则以发布为准：即使取消在发布后才并发发生，`recoverWorker` 也按恢复成功处理（`req.done <- nil`）并继续监督新进程，不再改写为取消退出，避免留下无人监督的存活进程（2027-01-02 三审修订）。
  - **延迟登记与进程先退出的交接**：`w.recycling` 只在 action 真正执行时在 `r.mu` 内登记（`newRecycleAction(w, current)` 仅返回闭包），由此同时修掉两个既有/潜在交接问题：① action 因 Pool `startReconnect` 并发竞态未被调用时，不再残留非 nil `w.recycling` 卡死该进程后续全部 RSS 采样；② 采样完成到 action 执行之间若进程已自行退出或已被替换（锁内 `w.proc != current` 或 `<-current.done` 已就绪），action 不登记 `req`、不二次 `stop`、不死等无人发送的 `req.done`，而是解锁后复用 `WaitProcessReady(restartCtx, addr)` 等监督普通恢复的就绪进程。重复回收（`w.recycling != nil`）在锁内直接返回错误且不触碰已有标记；`clearRecycling` 仅在 `w.recycling == req`（指针相等）时清空。
  - **保持原监督退出契约与为何不选「回落普通恢复」**：`recoverWorker` 在取消时用 `req.cancelOutcome()`（循环头检测到 `r.closing` 报 `errRuntimeClosed`；`restartCtx` 取消保留自身错误 `context.Canceled`/`context.DeadlineExceeded`；action 提前退出或 Runtime 关闭打断 `restartWorker` 映射 `context.Canceled`；action 入口 `r.closing` 与 `<-r.stopCh` 分支也报 `errRuntimeClosed`）、单次尝试失败时 `finalErr = fmt.Errorf("standalone: RSS restart failed: %w", err)`（不再误入 `restart limit` 分支打误导日志，`restartWorker` 已打具体失败日志），结尾 `req.done <- finalErr; return finalErr`。`supervise` 主循环 `if r.recoverWorker(ctx, w, req) != nil { return }` 一行未改：RSS 失败或取消后监督照旧退出、`w.supervising=false` 并广播。若改成「取消后返回 nil 回落普通意外恢复」，在 `Pool.Close` 仅关 Pool 而暂未 `Runtime.Close` 的场景下，Runtime 会把旧死进程当成意外崩溃重新拉起无人使用的孤儿进程，或在 `w.restarts` 已满时打误导性 `restart limit reached` 错误日志，反而违背取消初衷；保留退出契约则与「Pool 已放弃该 Worker（或正关闭）→ Runtime 不再为其重试」语义自洽。`w.restarts` 在 RSS 全程（含失败与取消）保持不变。
  - **物理边界与 Pool 侧交互**：`process.stop` 不接收 ctx，若取消恰发生在 `current.stop` 或失败候选清理 `restarted.stop` 同步执行期间，最多等本次 `stop` 返回后生效（其余退避/`waitReady` 立即中断）。`Pool.Close` 只等 `healthDone` 不等重连 goroutine，因此取消后 action 与 `recoverWorker` 在后台自行收尾（向 cap=1 的 `req.done` 发送不阻塞），正常 `Converter.Close` 紧接着 `rt.Close()` 也会关 `r.stopCh` 双保险；Pool 侧 `reconnect` 在 `restart(ctx)` 返回 err 且自身 `ctx.Err() == nil` 时才 `failReconnect` 置 `removed`，`Pool.Close` 引起的取消不误标 `removed`。
- **对契约的影响与边界**：
  - **`TotalWindow` 计时口径**：`TotalWindow`（默认 30s）作为固定 `deadline`（循环入口算一次）约束循环内的拨号、探测、退避以及**循环内二次复查所消耗的剩余时间**，与 `MaxAttempts` 先到为准；**首次**进程就绪门控的等待时间单独计时、完全在 `TotalWindow` 之外（沿用计划内 RSS 回收「进程重启时间单独计算」的既有先例，§6.31 与 `docs/deployment.md`）。这会拉长「意外断连 → 恢复回池」的墙钟总上界（相对 PRD A7/AC-015 字面「总窗口 ≤30s」扩展的是含首次进程重启等待的墙钟恢复总时长；二次崩溃时循环内复查会等进程拉起，但一旦超过剩余 `TotalWindow` 即按窗口耗尽收敛，不会无限顺延）。
  - **FR-09 / AC-014 / AC-015 边界不变**：Pool 自身仍不执行 `exec.Command` 启动 `soffice`（只等 Runtime 监督拉起，符合 FR-09「重连 ≠ 启动进程」）；`ProcessReady` 不等于 ServiceReady，Worker 回池仍须通过 `dialAndProbe` 的 UNO 握手、能力快照与干净度探针；监督永久放弃时 Worker 仍按 AC-015 终态置 `removed`，不无限挂起，后续 `Acquire` 返回 `errors.Join(ErrExhausted, lastErr)`（引擎归类 `WORKER_UNAVAILABLE`，公共码 `WORKER_UNHEALTHY`），所有 Worker 下线即报此码。
  - **Remote 与 C1 行为不变**：Remote 不等待进程就绪（依赖部署侧编排恢复），C1 未改动健康检查代码与默认阈值。
  - **`MaxAttempts` 语义注记**：默认 `MaxAttempts=3` 维持现有测试锁定口径——表示「重连共 3 次 dial」而非「首次之外再试 3 次」，本期不修改该计数定义（进程存活、复查立即返回时拨号时点为 0/200/600ms；若中途进程退出等待监督拉起，后续拨号时点顺延，但仍受 `MaxAttempts` 次数与固定 `deadline` 双重约束）。PRD FR-09、AC-015 与 SPEC-002 §2.3 原文保留，就地插入 `> 实现状态补记（2027-01-01）` 说明首次进程就绪等待单独计时、循环内二次复查不延长 `TotalWindow`、监督放弃仍置 `removed`、Remote 不变与 `MaxAttempts` 总次数口径。
- **对测试与覆盖率的影响**：
  - **Pool 与 Option 单测**（无 LO 依赖）：`internal/worker/pool_test.go` 新增 `TestReconnectProcessReadyWaitsBeforeBudget`（首次门控在 `TotalWindow` 起算前完成，后续复查立即返回时拨号偏移仍为 0/200/600ms，钩子总调用 3 次 = 3 次重连 dial）、`TestReconnectProcessReadyErrorRemovesWithoutDial`（首次钩子报错→`failReconnect`→`StateRemoved` 且拨号次数为 0）、`TestReconnectProcessReadyPoolCloseCancelsWithoutFail`（首次门控期 `Pool.Close` 取消不误标 `removed`）与 `TestReconnectProcessReadySkippedWhenRestartSet`（`restart != nil` 跳过钩子、`ProcessReady=nil` 保持直接重连）；`internal/worker/option_test.go` 新增 `TestWithProcessReady`（默认 nil、设置调用、清除）。B1 二次复查补测 4 个用例（均在 `synctest` 虚拟时钟下运行）：`TestReconnectProcessReadyRecheckRecoversAfterSecondCrash`（门控后进程二次退出、监督 5s 后才拉起，无复查会在 0.6s 耗尽 `removed`，有复查则等拉起后第 2 次重连 dial 成功回 `idle`，`hookCalls=2`）、`TestReconnectProcessReadyRecheckSupervisionStopRemovesWithoutMoreDials`（第 1 次重连 dial 失败后复查报 `supervision stopped`→立即 `removed`，`reconnectDials=1` 不做剩余拨号）、`TestReconnectProcessReadyRecheckPoolCloseCancelsWithoutFail`（阻塞在循环内二次复查时 `Pool.Close` 取消→虚拟耗时 0 且无 worker removed 错误日志）、`TestReconnectProcessReadyRecheckKeepsTotalWindowBound`（二次复查睡 5s 超过 `TotalWindow=2s`→复查不被 `window` 打断而跑满，但返回后立即因 `window` 超期 break，`reconnectDials=1` 且 `p.lastErr` 含 `context.DeadlineExceeded`）。
  - **Runtime 单测**（无 LO 依赖，fake shell 脚本）：`TestWaitProcessReady`（10 个子场景：立即返回、已退出等替换、`changed` 惰性初始化、监督已停立即报 `errSupervisionStopped`、阻塞中监督停止唤醒、ctx 截止精确虚拟时钟、Runtime `Close` 唤醒且虚拟耗时 0、未知 endpoint 立即报错、预取消 ctx 立即返回 `ctx.Err()`、`stopCh` 关闭唤醒报 `errRuntimeClosed`）与 `TestWaitProcessReadySupervisionExhaustion`（真实重启预算耗尽唤醒而非等满 ctx 超时，Windows 因 POSIX 脚本跳过）从 `supervise_test.go` 迁入同包 `runtime_test.go`（与被测方法 `runtime.go` 同文件归属一致）。`TestSuperviseRSSSuccessRecycledReceivesNilOnce`（`supervise_test.go`）补充先在锁内读取 `w.proc` 确认已替换为新的就绪进程（`newProc != first && newProc.readyAlive()`）再断言 `req.done` 无第二次发送（`w.recycling` 类型同步改为 `*recycleRequest`）。E+ 相关测试（均不依赖 `/bin/ps` RSS 采样）：① `TestSuperviseRSSFailureRecycledReceivesOnce` 预置 `w.restarts = RestartLimit`，验证 RSS 单事件失败只尝试 1 次（`restart attempt failed` 日志 1 条、`restart limit` 日志 0 条）、`req.done` 收到一次包装了 `standalone: RSS restart failed` 的错误、`w.restarts` 不变、`w.recycling` 清空；② `TestRecoverWorkerRSSCancelDuringBackoff`（`synctest`）验证 `req.canceled`（`reqCtx`）取消立即打断 10s 退避、返回与 `req.done` 均为 `context.Canceled` 且 `w.restarts=0`；③ `TestRecoverWorkerRSSCancelDuringWaitReady`（`StartupTimeout=30s` 的 `sleep 30` wrapper 候选进程）验证进入 `waitReady` 后取消在远小于 30s 内返回 `context.Canceled`、未就绪候选进程被回收不再存活、`w.proc` 未替换、`w.restarts=0`；④ `runtime_test.go` 新增 `TestRecycleActionLifecycle` 子用例（E+ 时 6 个，复审修订后 8 个，三审修订后 10 个；三审新增「关闭中的 Runtime 拒绝 action 且不登记/不停止」与「预取消 `restartCtx` 在登记前返回」）：未调用 action 不残留 `w.recycling`、成功 RSS 重启后 `w.restarts` 不变且监督仍看新进程（再 kill 仍能自动拉起）、action 执行前进程已退出则经 `WaitProcessReady` 委托监督恢复且不重复 stop、重复回收拒绝且不清除已有标记或停止进程、`stopCh` 关闭唤醒 action 并清理标记（断言 `errRuntimeClosed`）、`restartCtx` 在 `waitReady` 期间取消后 action 快速返回 `Canceled` 且监督退出（`supervising=false`）、候选 PID 已回收且后续无额外重启次数；复审修订新增「`current.stop` 注入失败」子用例（action 返回该错误且保留 `w.recycling`、`w.supervising` 仍为 true；随后 kill 进程，监督认领请求后以取消退出，`w.proc` 未替换、`w.restarts=0`、`w.recycling` 清空，不再按意外崩溃重启）与「`restartCtx` 到期」子用例（`sh` 先装好 `trap '' TERM` 再写 ready 文件，`ShutdownTimeout=200ms` 内 `restartCtx` 50ms 到期，action 返回 `context.DeadlineExceeded` 而非 `context.Canceled`/RSS 失败，监督退出且 `w.restarts=0`）。另保留 `TestRecycleAboveRSSClearsPendingOnAbort`（本机沙箱禁 `/bin/ps` 时按 `EPERM` 跳过）、`TestStartWhileClosingReturnsClosedError`（`Start` 入口 `r.closing` 拒绝）与 `TestStartCloseConcurrentCleanup`（并发竞态清理）覆盖 `Start`/`Close` 竞态；其中 `waitReady` 完成后恰遇 `r.closing` 的极窄窗口分支（`runtime.go` 补 `w.supervising = false` 处）未被单测稳定命中（`coverprofile` 计数为 0，属一致性兜底，不影响覆盖率门禁达标）。
  - **Engine 透传单测**：`internal/engine/options_test.go` 新增 `TestWithProcessReady`（`engine/options.go` 的 `WithProcessReady` 闭包覆盖率由 **0% → 100.0%**）与 `TestConverterProcessReadyPassthrough`（用 `WithRecycling(1, 0)` 触发 `restart == nil` 的连接级回收重连，验证 `converter.go` `poolOpts` 透传 `WithProcessReady` 后首次重连即拨号成功，钩子以正确 endpoint 被调用恰好一次（无后续拨号故无二次复查），且启动阶段不调用）。
  - **根包门控集成测试**：原 `convert_standalone_restart_test.go` 更名为 `convert_unix_test.go`（符合平台后缀命名惯例，保留 `//go:build !windows` 与 `2026-2027` 版权头）。`TestIntegrationStandaloneCrashRecovery` 由 `LO_TEST_SOFFICE` 门控，未设置该变量的本地 `make test`/`make cover-check` 跳过，CI `lo-matrix` 运行；`in-flight kill` 子场景等待 `WorkersBusy == 1` 的超时上限由 5s 放宽至 **15s** 抗 CI 负载抖动。根包 `convert_test.go:85`（`MaxMemoryBytes: 1`）覆盖 `buildEngine` 合并后的 Standalone 注入块（`RecycleAboveRSS` 与 `WaitProcessReady` 均装配），三审新增 `TestEngineOptionsProcessReadyWiring` 以 `engineOptions` seam 直接断言装配组合。
  - **覆盖率结论**：全量语句覆盖率门禁 `MIN_COVERAGE=85.0` 不变，2027-01-02 复审修订（M1/L1/L2）后实测总覆盖率 **88.9%**（高于门禁 3.9 个百分点）；根包 **86.3%**、`internal/engine` **86.8%**、`internal/worker` **89.8%**、`internal/runtime/standalone` **83.4%**（E+ 落地时为 88.8% / 82.7%，来自不依赖 `/bin/ps` 的 `newRecycleAction` 全生命周期与取消测试）。复审修订后关键函数语句覆盖：`newRecycleAction` **89.3%**、`recoverWorker` **90.9%**、`clearRecycling` **100.0%**、`cancelOutcome` **100.0%**、`supervise` **100.0%**。三平台 `nolintlint.allow-unused: false` 严格 lint 均 **0 issues**（未使用 `//nolint` 压制 `containedctx` 等问题，而是直接把 `recycleRequest` 字段改为 `canceled <-chan struct{}` 消除告警根因；复审新增测试仅在动态 `sh -c` 夹具处使用带说明的 `//nolint:gosec` G204）。**三审修订（2027-01-02）后复测（最终态）**：总覆盖率 **89.1%**（高于门禁 4.1 个百分点）；根包 **87.1%**、`internal/engine` **86.8%**、`internal/worker` **89.2%**、`internal/runtime/standalone` **86.0%**；关键函数语句覆盖 `newRecycleAction` **100.0%**、`recoverWorker` **100.0%**、`clearRecycling` **100.0%**、`cancelOutcome` **100.0%**、`supervise` **100.0%**、`readyAlive` **100.0%**、`WaitProcessReady` **100.0%**、`restartWorker` **92.0%**、`engineOptions` **58.7%**（seam 单测覆盖 Standalone 两种配置与 Remote 装配分支，其余分支由既有权重模式覆盖）、`pool.reconnect` **89.7%**。上述 E+/复审数字保留为历史快照，最终包级数字以 2027-01-02 三审 `make check` 输出为准。
  - **复审修订（2027-01-02，M1/L1/L2）**：① `runtime.go` `newRecycleAction` 在 `current.stop` 失败与成功两种路径都保留 `w.recycling`（仅 `<-r.stopCh` 分支调用 `clearRecycling`），`r.closing` 与 `<-r.stopCh` 分支返回 `errRuntimeClosed`；`recycleRequest` 增加 `cancelErr func() error`（`restartCtx.Err`）。② `supervise.go` `recoverWorker` 启动时同步检查已关闭的 `req.canceled` 并立即 `cancel()`（消除「action 提前返回已关闭 canceled，而桥接 goroutine 未调度导致迟到退出误启动候选进程」的窗口）；取消结果由循环头 `r.closing` 检查与 `cancelOutcome` 共同生成（循环头检测到 `r.closing` 报 `errRuntimeClosed`；`restartCtx` 取消保留 `context.Canceled`/`context.DeadlineExceeded`；action 提前退出或 Runtime 关闭打断 `restartWorker` 映射 `context.Canceled`；action 入口 `r.closing` 与 `<-r.stopCh` 分支报 `errRuntimeClosed`）；`restartWorker` 发布成功（返回 nil）后若取消才并发发生，以发布为准，`recoverWorker` 视为恢复成功并继续监督新进程（三审修订）。③ 新增 `TestRecoverWorkerRSSAlreadyCanceledExitsImmediately`（`synctest`，预关闭 `req.canceled` 时零虚拟耗时返回 `context.Canceled`、不消耗 `w.restarts`）与 `TestCancelOutcome`（4 个分支，覆盖 `cancelOutcome` 100%）；`TestRecycleActionLifecycle` 扩展为 8 个子用例，`TestRecycleAboveRSSClearsPendingOnAbort` 与 `stopCh` 子用例断言同步为 `errRuntimeClosed`。
  - **三审修订（2027-01-02，四子 agent 评审）**：① `supervise.go` `recoverWorker` 在 `restartWorker` 发布成功（返回 nil）后不再按并发取消改写为失败退出——`restartWorker` 已在 `r.mu` 内完成 `r.closing || ctx.Err()` 判定，发布即代表恢复成功，`recoverWorker` 返回 nil 继续监督新进程（避免 `supervise` 退出留下无人监督的存活进程）。② 规范：`procReadyAlive(p)` 改为 `*process.readyAlive()`（移入 `process.go`），`cancelOutcome(req)` 改为 `*recycleRequest.cancelOutcome()` 并移至 `supervise.go` 末尾；`pool.go` 把重复的 `ProcessReady` 错误处理收敛为 `waitReady` 闭包。③ `convert.go` 把 `buildEngine` 的 option 组装抽为 `engineOptions(cfg, rt)` seam；根包新增 `TestEngineOptionsProcessReadyWiring` 直接施加到 `engine.Options`，断言 Standalone（`MaxMemoryBytes` 0 与非 0）注入 `ProcessReady`（仅非 0 时注入 `RecycleProcess`）而 Remote 两者皆 nil。④ 新增测试：`TestRecoverWorkerClosingReportsRuntimeClosed`（循环头 `r.closing` → 返回与 `req.done` 均 `errRuntimeClosed`、`w.restarts` 不变）、`TestRecoverWorkerRSSDeadlineExceededPropagates`（`synctest`，`restartCtx` 到期经 `req.done` 端到端保留 `context.DeadlineExceeded`）、`TestRestartWorkerStopsUnpublishedCandidate`（门控 fake LO 在 `r.closing` 置位后才监听，覆盖 `restartWorker` 发布守卫清理分支并断言候选进程已回收、`w.proc` 未替换）、`TestClearRecyclingKeepsDifferentRequest`（`clearRecycling` 保留他人请求分支）；`TestWaitProcessReady` 增加「预取消 ctx」与「`stopCh` 关闭」子用例；`TestRecycleActionLifecycle` 增加「关闭中的 Runtime」与「预取消 `restartCtx`」子用例；`pool_test.go` 各 `ProcessReady` 钩子经 `checkProcessReadyContext` 断言入参为外层池生命周期 ctx（无 deadline、未取消）且 endpoint 正确；`assertAttrInt` 校验 `restarts`/`attempts` 日志属性值（3/3）；`TestConverterProcessReadyPassthrough` 从 `options_test.go` 迁至 `converter_test.go` 并改用第二次 `Acquire` 同步（去除 5ms 轮询）；`convertAndCheckPDF` 复用 `assertPDFOutput`（校验 `%PDF-` 魔数）；`TestRecycleActionLifecycle` 的 `stopCh` 子用例与 `restartCtx` 取消子用例去除 50/100/500ms 固定等待改为状态条件同步；`internal/engine/options_test.go` 版权头补为 `2026-2027`。⑤ 文档：`sdk-guide.md` 统一「理论上限约 71s / 常见僵死典型约 51s」表述并说明候选进程 `stop` 理论上限 20s；`CHANGELOG.md`/§6.38 修正 `errRuntimeClosed` 口径（仅监督循环起点与 action 关闭分支，退避/`waitReady` 被 Runtime 关闭打断仍映射 `context.Canceled`）；PRD 主文档 A7 行后追加实现状态补记并指向 §6.38；`deployment.md`/`design.md` 记录 RSS 计划内重启成功后不启用 `ProcessReady` 复查的残留限制；行号引用与覆盖率数字按三审实测更新（旧数字保留为历史记录）。
- **验证结果**：
  - `make fmt` + `make check`（`lint-config` / `CGO_ENABLED=0 go build ./...` / `go test -race ./...` / `cover-check` / `lint`）：E+ 最终态全部通过，覆盖率 **88.8% ≥ 85.0%**，`golangci-lint run` **0 issues**（初跑仅报 `containedctx`/`funcorder`/`deferUnlambda`/`wsl_v5` 共 10 处静态规范问题，重构消除后复跑 0 issues）。
  - `make cross`：linux/amd64、linux/arm64、darwin/amd64、darwin/arm64、windows/amd64、windows/arm64 六平台 `CGO_ENABLED=0` 交叉编译全部成功；`GOOS=windows go vet ./...` 与 `GOOS=linux go vet ./...` 通过。
  - 跨平台严格 lint：在 `GOOS=darwin` / `linux` / `windows` 下用 `nolintlint.allow-unused: false` 运行 `./golangci-lint run` 均为 **0 issues**（临时配置已删除）。
  - 覆盖率核验：`go test -coverprofile` 配合 `go tool cover` 确认 `engine.WithProcessReady` 100%，E+ 新增 `newRecycleAction` 85.7%、`recoverWorker` 91.7%、`clearRecycling` 100%。
  - 新增单测压测（E+ 最终态）：`go test -race -count=20` 运行 standalone（`TestSuperviseRSS*`、`TestRecoverWorkerRSS*`、`TestRecycleActionLifecycle`、`TestWaitProcessReady`）全部 PASS（合计 80.21s），运行 worker（`TestReconnectProcessReady*`）与 engine（`TestConverterProcessReadyPassthrough`、`TestWithProcessReady`）各 20 轮全部 PASS，无数据竞争与偶发失败。
  - 真机 LibreOffice 集成（本机 macOS，`/Applications/LibreOffice.app/Contents/MacOS/soffice`）：`LO_TEST_SOFFICE=... go test -race -count=1 -run '^TestIntegrationStandaloneCrashRecovery$' .` 在 E+ 最终态 **PASS**，子用例计时 **6.79s**（总测试墙钟含框架开销 7.99s），其中 idle crash **3.61s**、in-flight kill **3.18s**，均 `attempts=1` 一次重连成功，恢复后 `WorkersRemoved=0 / WorkersIdle=1 / WorkersReconnecting=0`。模拟 CI 非破坏矩阵与独立一次性实例上的 `TestIntegrationReconnectLifecycle`/`TestStabilityMidFlightDisconnect` 此前亦通过。宿主沙箱禁执行 setuid `/bin/ps`（EPERM）时依赖真实 RSS 采样的 `TestIntegrationStandaloneRSS` 与 `TestRecycleAboveRSSClearsPendingOnAbort` 在本沙箱按 `EPERM` 跳过采样，E+ 的 action/监督/取消逻辑改由不依赖 `ps` 的 `newRecycleAction` 测试以真实 `fakelo`/`sleep` 子进程覆盖，属环境限制而非代码问题。
  - 2027-01-02 复审修订（M1/L1/L2）后复测：`make fmt` + `make check` 全绿（`go test -race ./...`、覆盖率 **88.9% ≥ 85.0%**、lint **0 issues**）；`make cross` 六平台成功；`GOOS=windows`/`GOOS=linux go vet ./...` 通过；定向 `go test -race -count=10` 运行 `TestRecycleActionLifecycle` 相关子用例（`restartCtx_deadline_is_preserved`、`stop_failure_keeps`、`stopCh_close_before`、`restartCtx_cancel_interrupts`）+ `TestRecoverWorkerRSSAlreadyCanceledExitsImmediately` + `TestCancelOutcome` 全部 PASS（22.8s）。
  - 2027-01-02 三审修订后复测（最终态）：`make fmt` + `make check` 全绿（`go test -race ./...`、覆盖率 **89.1% ≥ 85.0%**、lint **0 issues**；首跑 lint 报 `convert_test.go` funcorder 2 处（`TestEngineOptionsProcessReadyWiring` 须位于未导出 helper 之前）与 `supervise_test.go` `wsl_v5` 1 处（`for` 前补空行），调整后复跑 0 issues）；`make cross` 六平台成功；`GOOS=windows`/`GOOS=linux go vet ./...` 通过；定向 `go test -race -count=5` 运行 standalone 新增/修改用例（`TestRecycleActionLifecycle`、`TestClearRecyclingKeepsDifferentRequest`、`TestWaitProcessReady`、`TestRecoverWorker*`、`TestRestartWorkerStopsUnpublishedCandidate`、`TestCancelOutcome`，24.6s）、worker `TestReconnectProcessReady*`/`TestReconnectTotalWindow*`/`TestReconnectBackoff*`（1.2s）及 `go test -race -count=10` 运行根包 `TestEngineOptionsProcessReadyWiring`（1.2s）与 engine `TestConverterProcessReadyPassthrough`/`TestWithProcessReady`（1.3s）全部 PASS。
