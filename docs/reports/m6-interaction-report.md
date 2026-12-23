# M6 交互处理器（InteractionHandler）实现与实测报告

> **CLI 更名提示（2026-12-22，PRD-004）**：命令行工具已更名为 `loctl`，下文旧命令仅作历史记录，当前用法见 `README.md`、`docs/release.md` 与 `skills/loctl/SKILL.md`。

> 日期：2026-11-20　|　规格：`docs/spec/spec-005-m6-interaction-handler.md`　|　PRD：`docs/prd/prd-002-interaction-handler.md`
> 机器：macOS arm64（Apple M5），Go 1.27.4
> LibreOffice：26.8.3.1 stable（861effc5289d539f15c4c18d1ba8579ffd78728b），独立 profile + 端口 2002
> 本报告回填 SPEC §11.1 的两项硬门禁：W0 协议数值/字段顺序/wire 形态、W8（FR-26.4）CFB 兜底实测数据。
>
> **后续状态补记（2026-12-11）** 本文为 2026-11-20 交付快照。2026-12-10 GitHub Actions 运行 `48538321165`（commit `529b847`，Ubuntu 26.04 x86_64）已在 LibreOffice `26.2.7.2` 上通过 `TestIntegrationInteractionPasswordPath`、`TestIntegrationInteractionWrongPassword`、`TestIntegrationEncryptedLegacyDocViaInteraction`、`TestIntegrationCorruptLegacyDocIsIO` 与 `TestIntegrationProbeRealLOContainers`，R4 未实测区间收窄为 26.2 之前的分支，CI 已将 26.2.7.2 升级为硬门禁，详见 [兼容性记录](../compatibility.md)。
>
> **状态注记（v1.0 发布收口，2026-12-11）** AC-040 已由「有条件通过」收口为 **「通过（范围外版本不承诺）」**；R4 固化为 **「24.x / 25.x 不在支持矩阵内，不承诺导出对象协商，也不承诺降级兜底可用」**（沿用 PRD A3）。下文 §1/§7/§8 的原文保留为历史快照，结论以本注记为准。
>
> **状态注记（2026-12-15，二次复核）** §9 表格中「`serve()` 满时尝试回 void Reply」与 `docs/decisions-and-open-questions.md` §6.16 的「合成 void 方法副本」描述已过时：`serve()` 入站队列满和 `dispatch()` handler 失败/panic 现统一回带 `RuntimeException` 的异常 Reply（URP 异常回复只编码 `Any`，与回调方法签名无关），不再发送合成的 void 成功回复——后者对非 void 回调会按错误签名编码并触发 LO 拆桥。§9 原文保留为历史记录。
>
> **状态注记（2026-12-23）**：当前 `make check` 已移除独立 `vet` 目标，静态分析由仓库锁定版本的 `golangci-lint` 统一承担；`make test` 现执行 `go test -race ./...`，独立 `race` 步骤已合并。本文中的质量门表格保留为历史执行记录。

## 1. 结论摘要

| 门禁 / 验收 | 状态 | 依据 |
| --- | --- | --- |
| W0：真实 LO 可稳定回调 Go 导出对象 | **通过** | §2，真实 wire 回调 + 端到端转换成功 |
| W0：FunctionID / 字段顺序 / MUSTREPLY | **通过** | §2，官方 IDL + `specialfunctionids.hxx` + wire 实测 |
| M6a：URP 双向基础设施 | 完成 | §3 |
| M6b：interaction 模块 + SDK + CLI | 完成 | §3、§4 |
| M6c：密码误判修复 + 分类优先级 | 完成 | §4、§5 |
| W8 / FR-26.4：CFB 兜底内存上界、耗时、降级阈值 | **实测回填** | §6、§7 |
| AC-038：损坏 legacy `.doc` 不再误判为加密 | **通过** | §5 真实 LO 回归 |
| AC-040：降级路径可用 | ~~**有条件通过**~~ → **通过（范围外版本不承诺）** | §7；**状态注记（2026-12-11）**：24.x/25.x 不在支持矩阵内，不承诺导出对象协商，也不承诺降级兜底可用 |
| 26.2.x 兼容 | ~~**未验证 / 待 CI**~~ → **CI 实测通过（硬门禁）** | **状态注记（2026-12-11）**：2026-12-10 CI 运行 `48538321165` 已实测通过并升级为硬门禁，见 [兼容性记录](../compatibility.md) §1.2 |
| 质量门 | `make check` 0 issues、`make cross` 六平台 PASS、`make cover` 78.6% | §5.5；85% 门槛在 M5 基线即未达标，如实登记。**状态注记（2026-12-11）**：覆盖率已提升至 90.7%（该阶段快照；最终 HEAD 复测为 90.6%），且 85% 门禁已入 `make check`（`make cover-check`） |

## 2. W0 协议实测（禁止猜测项的回填）

### 2.1 官方源码依据

| 来源 | 结论 |
| --- | --- |
| `binaryurp/source/specialfunctionids.hxx` | queryInterface=0 / reserved=1 / release=2 / requestChange=4 / commitChange=5，与 `internal/urp/message.go` 常量一致；special 函数按 FunctionID **全局**匹配，可出现在任意接口上 |
| `udkapi/com/sun/star/task/XInteractionHandler.idl` | `void handle([in] XInteractionRequest)` → FunctionID **3** |
| `udkapi/.../XInteractionRequest.idl` | `any getRequest()` → **3**；`sequence<XInteractionContinuation> getContinuations()` → **4** |
| `udkapi/.../XInteractionContinuation.idl` | `void select()` → **3**；`XInteractionApprove/Disapprove/Abort/Retry/Password` 均继承且不新增更早成员 |
| `offapi/.../XInteractionPassword.idl` | `void setPassword(string)` → **4**，`string getPassword()` → 5 |

FunctionID 由 IDL 成员顺序 + 项目既有的 D4 typelib 规则推导，非猜测；全部由真实 wire 验证。

### 2.2 真实 wire（`internal/uno/interaction_spike_test.go`）

导出一个 `urp.ExportedObject` 作为 `PropertyValue("InteractionHandler", any{XInteractionHandler, Interface{OID,Type}})` 传入 `loadComponentFromURL`，加载无密码的加密 ODT：

- LO **确实回调** `XInteractionHandler.handle`（FID=3 解码成功）；无 handler 时的空引用 / `IllegalArgumentException` 不再出现。
- `getRequest()`（FID=3）返回 `urp.Any`，实际类型 `com.sun.star.task.DocumentPasswordRequest2`；结构 6 成员按 base 优先顺序 `[Message, Context, Classification, Mode, Name, IsRequestPasswordToModify]`，实测 `[Context="", Classification=3(QUERY), Mode=1(PASSWORD_ENTER), Name=<file url>, IsRequestPasswordToModify=false]`，与 `uno.DocumentPasswordRequest2.MemberTypes()` 完全一致。
- `getContinuations()`（FID=4）返回 2 个 `urp.Interface`，wire 上类型名统一为 `com.sun.star.task.XInteractionContinuation`（子接口须 `queryInterface` 确认）。
- 回调**复用 load 请求的 TID**（binaryurp 同步回调语义），实测 `handle` 的 TID 与 `loadComponentFromURL` 相同。

### 2.3 实测发现的两个协议陷阱（已修复并回归）

1. **`queryInterface` 的"不支持"用 void any 表达，不是异常。** wire 实测：`Any{Value: nil}`。初版只检查 `err == nil` 就误判 Abort continuation 支持 `XInteractionPassword`，向它发送 `setPassword`(FID=4) 后 binaryurp 拒绝未知方法并**关闭整条 bridge**（表现为 `urp: connection closed`）。修复：`interaction.Handler.queryPassword` 校验 `Any.Value` 为非空 `urp.Interface`；回归用例 `TestQueryInterfaceVoidAnySkipsSetPassword`。
2. **导出对象必须实现 `XInterface` 的 `queryInterface`。** 初版 `serve()` 未内联处理，返回 `nil` 触发 `TypeAny` 编码错误。修复：`serve()` 内联回 `Any{Type: want, Value: Interface{OID, Type: want}}`（纯编码，持锁内不执行策略，符合 R1）。

MUSTREPLY 语义：`handle` 由 LO 同步等待回复。实现采用**延迟回复**——`Handle` 只入队返回 nil，专属 driver goroutine 完成 `getRequest`/`getContinuations`/`select` 后经 `Conn.SendReplyAsync` 回写，避免 dispatcher 内 `Conn.Call` 自等（R1）。实测该模式可走完完整加载→导出→关闭流程。

## 3. 实现清单

| 层 | 文件 | 内容 |
| --- | --- | --- |
| URP | `internal/urp/export.go` | `ExportedObject`、`IncomingCall`（含 `ReceivedAt` 计时锚点）、`crypto/rand` OID（前缀 `.loconvert-export-`） |
| URP | `internal/urp/conn.go` | `exported` 表、`Export`/`Unexport`/`InboundDropped`/`SendReplyAsync`；`serve()` 持锁仅解码入队；`dispatchLoop` 无锁执行策略；入站队列上界 **64**（区别于出站 1024） |
| URP | `internal/urp/type.go`、`reader.go` | `Registry` Method 表（`RegisterMethod`/`LookupMethod`，`NewConn` 前注册）；`readRequestArgs` 按 `(Iface, FID)` 查表解码，special FID 先特判 |
| UNO | `internal/uno/interaction.go`、`session.go`、`interfaces.go` | 交互接口/方法/异常类型注册；`Session.Export`/`Unexport` 经可选 `exporter` 接口转发、`RawConn()` |
| interaction | `internal/interaction/{types,policy,handler,probe}.go` | 三态证据、策略抽象、事件翻译、生命周期、CFB/ODF 兜底探测 |
| engine | `internal/engine/{task,types,options,staging,errors,sniff}.go` | 请求级/配置级策略注入（请求级优先）、每任务导出+清理、三态证据分类、`codeOf` 优先级修复、删除 OLE2 magic 分支 |
| 根包 | `interaction.go`、`options.go`、`request.go`、`errors.go`、`convert.go` | 公共 `InteractionHandler`/`InteractionEvent`/`InteractionResponse`、内置策略、`WithInteractionHandler`、`Options["interactionHandler"]`、`ErrWrongPassword` 公共码 |
| CLI | `cmd/lo-convert/{interaction,convert,batch,main}.go` | `--interaction-policy`、`--interaction-log`、脱敏日志、差异化文本（复用 exitFailed=2） |

**零注入不变量（AC-036）**：请求级与配置级均未注入策略时**不导出对象、不建 handler、不入队**，loadProps 不含 `InteractionHandler` 属性，行为与 v1.0 一致。

## 4. 真实 LO 集成测试矩阵

命令：`LO_TEST_ENDPOINT=127.0.0.1:2002 go test ./internal/engine ./internal/uno -run 'TestIntegration|TestSpike|TestM0' -v -count=1`

| 场景 | 结果 | 关键观测 |
| --- | --- | --- |
| 加密 ODT + 注入正确密码策略 | PASS | 事件 `{DocumentPasswordRequest2, PASSWORD_ENTER, file url, 2 continuations}`；成功导出 PDF |
| 加密 ODT + 注入错误密码策略 | PASS | 事件序列 `PASSWORD_ENTER → PASSWORD_REENTER`；`errors.Is(err, ErrWrongPassword)` 成立 |
| 加密 legacy `.doc` + 注入策略 | PASS | 观察到密码请求并成功导出（CFB 探测的盲区由交互通道覆盖） |
| 截断的 legacy `.doc`（无策略） | PASS | 返回 **`CodeIO`**，不再是 `ENCRYPTED_DOCUMENT`（AC-038） |
| 既有密码集成用例（无密码/错密码/多密码批量） | PASS | v1.0 路径零回归，走 probe 兜底 + 直接密码加载 |
| M0 能力快照（978 服务） | PASS | 协议基线未受双向改造影响 |

`WRONG_PASSWORD` 的判据来自**真实 wire 的 `PASSWORD_REENTER`**，不是对异常文本的猜测。

## 5. W8 / FR-26.4 正式基准数据

### 5.1 Go benchmark（CFB 兜底内存上界）

命令：`go test ./internal/interaction -run '^$' -bench . -benchmem -count=3`
`ReportAllocs`，合成 CFB/ODF 素材（与 `makeCFB` 单元测试同源）。三轮结果取上界：

| 子基准 | ns/op（范围） | **B/op（上界）** | allocs/op |
| --- | --- | --- | --- |
| `cfb_encryption_info` | 41.8k – 51.7k | **984 B** | 7 |
| `cfb_plain_legacy_doc` | 38.5k – 41.6k | 976 B | 7 |
| `cfb_truncated` | 35.6k – 80.2k | 432 B | 5 |
| `odf_encrypted` | 46.4k – 55.2k | **7267 B** | 33 |
| `odf_plain` | 47.1k – 55.8k | 7273 B | 33 |

> **回填结论：CFB 兜底探测的内存上界为 984 B/op（CFB 路径），含 ODF zip 分支的最坏情形为 7273 B/op ≈ 7.1 KiB；耗时上界约 80 µs/op。** 此数值来自正式 Go benchmark，未引用任何会话内临时实验数据。
>
> 结构上界由实现保证：CFB 路径固定分配 512 B header + 至多一个 4096 B sector buffer，目录遍历以 `maxDirSectors` 与 `seen` 计数封顶；ODF 路径由 `zipWithinLimit`（≤10000 条目、中央目录 ≤16 MiB）与 `io.LimitReader(1 MiB)` 封顶。恶意/畸形容器一律返回 `false`（→ 分类 IO），不会 OOM。

### 5.2 每任务 handler 开销（SPEC §8.1 目标 ≤ 16 KiB）

| 子基准 | ns/op | B/op | allocs/op |
| --- | --- | --- | --- |
| `BenchmarkInteractionPerTask`（构造+1 回调+延迟回复+关闭） | 6.5k – 7.9k | **2280 B ≈ 2.2 KiB** | 34 |
| `BenchmarkInteractionConstruction` | 152 – 159 | 272 B | 3 |

**2.2 KiB/op ≪ 16 KiB 目标**，pass。

### 5.3 回调分派延迟（SPEC §8.1 目标 p99 < 10 ms）

**口径更新**：原测试对本地 `net.Pipe` 的 200 次往返做墙钟 `p99 < 10 ms` 硬断言，在 CI / `-race` / 高负载下易抖动，且旧索引 `samples[n*99/100]`（n=200 时为第 199 个样本，即 99.5 分位）并非严格 p99。该硬断言已移除，改为**确定性正确性断言 + 观测性日志**，稳定数字改由 benchmark 提供：

- 观测性测试：`go test ./internal/urp -run TestCallbackDispatchLatencyPercentiles -v -count=1`
  仍验证 200 次回调全部被分派且顺序 / TID / 返回内容正确、`ReplyFailed` 与 `InboundDropped` 为 0；延迟样本仅通过 `t.Logf` 输出 p50 / p99 / max（最近秩 `ceil(p*n)-1`，n=200 时 p99 为排序后第 198 个样本），不因墙钟抖动失败。
- 稳定基准：`go test ./internal/urp -run '^$' -bench BenchmarkCallbackDispatch -benchmem -benchtime=1s -count=3`
  复用 `negotiatedExportPair`（本地 `net.Pipe`），每轮一次完整回调请求/回复；框架 `ns/op` 含请求编码、管道传输、`serve()` 解码入队、dispatcher 唤醒、回复编码与对端解码，`dispatch-ns/op` 为 `Handle` 入口 `time.Since(ReceivedAt)` 的进程内调度延迟平均值（非分位数，不累积样本）。

历史实测快照（原测试口径，n=200，本地 `net.Pipe` 回环；`serve()` 完成解码时打 `IncomingCall.ReceivedAt`，导出对象在 dispatcher 执行时采样 `time.Since`，不含 LO 加载时间；旧测试以排序后第 199 个样本作为 p99 并硬断言 < 10 ms，已不再复现为门禁，数字仅作历史参考）：

| p50 | p99 | max |
| --- | --- | --- |
| **791 ns** | **20.458 µs** | 38.208 µs |

`TestExportTableBounded` 另验证 256 次 Export 后表长 256、全部 Unexport 后归零（按并发 Worker 数线性、有上界、无泄漏）。

### 5.4 零交互请求时的劣化

M6 在零策略注入时仅增加两次 nil 判断与一次 `withInteractionHandler("")` 调用，不导出、不入队、不加锁、不探测（除失败分类时）。以 M4 基准的单次转换 ~27.5 ms 为分母，W8 探测最坏 80 µs 占比 < 0.3%；正常成功路径无任何探测。当前无独立 v1.0 二进制对照，故此项以**代码路径静态论证 + 上述定量上界**给出，未做 A/B 双版本跑分，不宣称精确百分比。

### 5.5 质量门与覆盖率现状

| 门禁 | 命令 | 结果 |
| --- | --- | --- |
| 配置校验 / 构建 / vet / 单元测试 / **race** / lint | `make check` | **0 issues**，全部包通过（含 `-race`） |
| 纯 Go 六平台交叉编译 | `make cross` | **PASS**（linux/darwin/windows × amd64/arm64，无 cgo，仅 x/crypto） |
| 语句覆盖率 | `make cover` | **78.6% total** |

覆盖率口径说明：在干净 HEAD（841fd77）上另建临时 worktree 复测，**M5 基线同为 78.6%**，即 M6 补齐新增公共 API 与分类链的单元测试后未降低总体覆盖率。AGENTS.md 的 ≥85% 门槛在基线即未达标（大量路径需真实 LO 集成，环境变量门控的集成测试不计入单元测试覆盖），此处如实登记，**不宣称达标**；各新增包覆盖率：根包 82.6%、`internal/interaction` 83.6%、`internal/uno` 84.5%、`internal/urp` 80.6%。

> **状态注记（2026-12-11）**：上表与本段为 2026-11-20 快照。当前语句覆盖率 **90.6%**（最终 HEAD 2026-12-11 复测；此前快照为 90.7%），且 ≥85% 已作为 `make cover-check` 纳入 `make check`（提交 `1d34f5a`，见 `docs/decisions-and-open-questions.md` §6.28）；「未达标」结论已不再适用。

## 6. 真实 LO 容器矩阵（`TestIntegrationProbeRealLOContainers`）

由 26.8.3.1 实际写出文档，再对文件运行 `interaction.ProbeEncrypted`：

| 真实容器 | 大小 | 头 8 字节 | 探测结果 |
| --- | --- | --- | --- |
| 普通 `.doc`（MS Word 97） | 9216 B | `d0cf11e0a1b11ae1` | **false** |
| 加密 `.doc`（MS Word 97） | 9216 B | `d0cf11e0a1b11ae1` | false |
| 普通 `.docx` | 4945 B | `504b0304...` | false |
| 加密 `.docx`（OOXML 加密包） | 8192 B | `d0cf11e0a1b11ae1` | **true** |
| 普通 `.odt` | ~7357 B | `504b0304...` | false |
| 加密 `.odt`（manifest `encryption-data`） | ~7309 B | `504b0304...` | **true** |

单次耗时实测 85 µs – 2.2 ms（首次调用含页缓存预热），稳态与 §5.1 的 Go benchmark 一致。

**关键局限（须如实登记）**：Word-97 加密的 `.doc` 是 OLE2 复合文档，但**不使用 `EncryptionInfo`/`EncryptedPackage` 流名**（Word 自有加密结构），CFB 流名探测对它返回 false。这正是 SPEC §6.3 把 CFB 定位为"降级兜底"而非主判据的原因：此类文档必须依赖交互通道识别，已由 `TestIntegrationEncryptedLegacyDocViaInteraction` 覆盖。

## 7. 降级路径与触发条件（AC-040）

本实现的降级是**按证据可用性自然发生**，而非独立开关：

| 触发条件 | 行为 | 实测结果 |
| --- | --- | --- |
| 未注入策略（v1.0 兼容路径） | 不导出 handler；失败时走 `classifyLoadFailure` 的 probe 兜底 | 加密 ODT/OOXML → `ENCRYPTED_DOCUMENT`；损坏 `.doc` → `IO` |
| `session.RawConn()` 为 nil / `Export` 失败 | 不导出；同上兜底 | 无整体失败 |
| 交互通道返回 `EvidenceNone`（协商失败 / 回调无响应 / PROTOCOL 类错误） | 退到 probe 兜底 | 不误判；`PROTOCOL`/连接类错误由 `isExplicitLoadFault` 优先保留原分类，不会被标成加密 |
| 交互通道返回 `EvidenceEncrypted` / `EvidenceWrongPassword` | 直接用三态证据，不探测 | 加密/错密码正确分类 |

`codeOf` 优先级已按 R2 两层修复：ctx 取消/超时、`worker.ErrClosed`/`urp.ErrClosed`、`net.OpError`、`io.EOF`、已识别的密码异常、IO/Disposed 远程异常全部前移到 `errEncryptedEvidence` 之前；`op==OpLoad && ErrLoadAborted` 保持在证据之后，以维持"带证据的 null load → ENCRYPTED_DOCUMENT"不变量。

**未决**：旧 Runtime 不支持导出对象协商的版本区间（R4）**未实测**——本次仅有 26.8.3.1 一个版本，无法给出区间。`docs/compatibility.md` 按"未验证/待 CI"登记，**不宣称任何旧版本兼容**。26.2.x 矩阵仍为观察态。

> **状态注记（2026-12-11，R4 收口）**：上段为 2026-11-20 历史快照。R4 现已固化为 **「24.x / 25.x 不在支持矩阵内，不承诺导出对象协商，也不承诺降级兜底可用」**（沿用 PRD A3）；26.2.x 已于 2026-12-10 CI 实测通过并升级为硬门禁。AC-040 相应由「有条件通过」收口为 **「通过（范围外版本不承诺）」**——降级路径本身在支持矩阵内（26.8.x / 26.2.x）已实测可用（见上表），范围外版本不作任何兼容或降级可用承诺。

## 8. 交付边界

- 未执行 `git tag`/`push`/Release 创建（需维护者触发，SPEC §10 明确不在执行范围）。
- 未宣称 26.2.x 兼容；CI 首次结果回填 `docs/compatibility.md` 前不升级门禁。
- `codeOf` 的错误码契约偏离（新增 `CodeWrongPassword`/`ErrWrongPassword`，公共码 21→22）已在 `docs/decisions-and-open-questions.md` §4/§6.5/§6.10/§6.13 显式登记，`errors_test.go` 亦已登记新码。
- 审查修正后覆盖率 78.7%（M5 基线 78.6%），但**未达到 AGENTS.md 的 ≥85% 门槛**（基线即未达标），不宣称达标。
- AC-040 的"旧 Runtime 版本区间"仍为开放项；其余口径已实测。

> **状态注记（2026-12-11）**：上列第 2、4、5 条已过时——26.2.x 已在 CI 实测并升级为硬门禁；覆盖率已达 90.6%（最终 HEAD；此前快照 90.7%）且 85% 门禁已入 `make check`；AC-040 已收口为「通过（范围外版本不承诺）」，R4 固化为「24.x/25.x 不支持、不承诺」。原文保留为历史快照。

## 9. 交付后审查修正（2026-11-20）

对 M6 实现做了一次逐条 spec 对照审查，修复了以下遗留缺口并补齐回归测试；所有质量门复测通过（`make check` / `make cross` 全绿，`make cover` 78.7%）。另以独立 profile + 端口 2012 的真实 LO 26.8.3.1 复跑 `TestSpikeInteractionCallback` 与全部 `TestIntegration{Interaction,Probe,EncryptedLegacy}` 用例，均 PASS——`queryInterface` 收窄与首期异常类型注册未影响实际回调（错密码流程观测到 `ErrorCodeRequest2`，现已登记且编解码正常）：

| 缺口 | 修正 | 依据 |
| --- | --- | --- |
| `CodeWrongPassword` 漏出 `reusableFailure` → 错密码 Worker 被错误摘除 | 加入请求级可复用列表并登记测试 | FR-08 / SPEC §6.2 |
| `codeOf` 的 R2 第二层只前移了 ctx/连接类，`net.OpError`/`io.EOF` 仍在证据 case 之后 | 抽出 `isNetworkFault` 并在 `errEncryptedEvidence` 之前匹配；新增「证据 + 网络故障 → CodeConnection」用例 | SPEC §5.1(3) |
| Q4 要求 sentinel 迁入 `errors.go`，实际仍在 `sniff.go` | `errEncryptedEvidence` 移入 `internal/engine/errors.go` | SPEC Q4 / §2.4 |
| `handle()` 的 IncomingCall 回复只覆盖 TID，未覆盖 `Method`（`export.go` 契约不自洽） | `dispatch()` 同时覆盖 `Method`，并经带退避重试的 `sendReplyWithRetry` 回写 | SPEC §2.3 / §5.4 |
| 回写失败被静默丢弃（`_ = sendReply`） | `SendReplyAsync`/`dispatch` 用 5×10ms 退避重试；仍失败计入 `Conn.ReplyFailed()` 并由 handler 记录 WARN | SPEC §5.4「不可静默丢弃」 |
| 入站队列满仅计数，不回 MUSTREPLY | `serve()` 满时尝试回 void Reply；新增 `TestServeInboundQueueFullDegrades` | SPEC §5.4 |
| `queryInterface` 对任意接口都声明支持 | 新增可选 `urp.InterfaceExporter`；`interaction.Handler` 仅声明 `XInterface`/`XInteractionHandler`，其余返回 void any | SPEC §5.2 / AC-031 |
| handler 专属队列无上界；`Close()` 后仍入队且 drain 退出漏置 `running=false` → MUSTREPLY 挂起 | 队列上界 64 + `Dropped()` 计数；closed 立即回 void；drain 清理全部在途回包并复位运行态 | SPEC §5.3/§5.4/§8.2（R5/R7） |
| 回调超时绑 `context.Background()`，未计入任务 deadline | `NewHandler(ctx, …)` 绑定任务 ctx，`process()` 用 `context.WithTimeout(h.ctx, …)` | SPEC §4.2 / §5.4 |
| 公共 `InteractionApprove/Disapprove/Retry` 被静默当作 Abort | `selectContinuation` 通过 `queryInterface` 确认子接口后 `select()`；新增 Retry 用例 | SPEC §3.2 / §2.3 |
| FR-22 首期四类异常中 `ErrorCodeRequest(2)` 等未注册 → 未注册类型触发整条 bridge 拆除 | 按本地官方 IDL 的 base-first 成员顺序注册 5 类异常及其依赖，新增注册表断言 | SPEC §3.2 / AC-033 |
| CLI 全局 usage 漏列 `--interaction-policy`/`--interaction-log` | 与 `convertUsage`/`batchUsage` 三处同步 | SPEC §4.1 |
