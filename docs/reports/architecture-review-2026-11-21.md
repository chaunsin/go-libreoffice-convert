# go-libreoffice-convert 架构与代码审查报告（复核版）

> **CLI 更名提示（2026-12-22，PRD-004）**：命令行工具已更名为 `loctl`，下文旧命令仅作历史记录，当前用法见 `README.md`、`docs/release.md` 与 `skills/loctl/SKILL.md`。

> 日期：2026-11-21
> 审查对象：当前工作树（commit `841fd77` + 48 个未提交修改文件）
> 范围：生产代码约 15.4k 行、测试约 19.4k 行
> 方法：静态阅读 + 分层依赖核对 + 质量门实测 + 逐条复核
> 复核结论：**56 条结论中 51 条属实，4 条部分属实/需修正，1 条不属实（已删除）**

**补记（2026-11-23）**：本文是 2026-11-21 的审查快照，下方结论与证据行保持原样、不按后续修复改写。2026-11-23 的一轮修复已解决文中列出的 P0–P3 项，逐项落地见 `docs/decisions-and-open-questions.md` §6.14–6.24；其中 A5（Config 值传递/字段公开）、A2（Options 弱类型，已补类型化字段）、A4（SDK `ReadOnly=false` / CLI `true` 的显式产品决策）、B5（Go 无法强制终止阻塞 IO，已使泄漏可观测）、C11（`ConvertBatch` O(n) 内存，`ConvertStream` 为替代）、C10（刻意不复用 SSH 连接）、C14（端口 TOCTOU 无可移植缓解）列为**不修复项**，理由见 §6.24。**状态注记（2026-12-15）**：`make purego` 与静态检查脚本已移除，纯 Go 约束仅以 `CGO_ENABLED=0` 构建通过为准（见 `docs/decisions-and-open-questions.md` §6.32）；文中历史命令保持原样。**状态注记（2026-12-23）**：当前 `make check` 已移除独立 `vet` 目标，静态分析由仓库锁定版本的 `golangci-lint` 统一承担；`make test` 现执行 `go test -race ./...`，独立 `race` 步骤已合并；文中历史命令保持原样。

---

## 1. 结论摘要

该项目是一个**架构方向正确、工程完成度较高**的纯 Go LibreOffice 转换 SDK：分层清晰、URP 协议自研、无 CGO、无语言桥、安全默认值扎实。当前主要风险不在协议实现，而在**文件路径语义、启动生命周期与批次取消语义**。

| 维度 | 评价 | 说明 |
| --- | --- | --- |
| 分层与依赖方向 | 4.5 / 5 | 主链路单向依赖；`transport` 不依赖任何 internal 包 |
| 高内聚低耦合 | 4 / 5 | 边界总体清楚；`engine` 偏大，root 轻度跨层 |
| 公共 API 设计 | 3 / 5 | `Options` 弱类型、`New` 无 ctx、`Overwrite` 空契约 |
| 正确性与数据安全 | 3 / 5 | **源=目标可致数据丢失**、读侧 TOCTOU、批次 Deadline 丢失 |
| 安全 | 4 / 5 | 主机密钥强制、密码不落日志、临时文件权限正确；有 TOCTOU 与日志权限小问题 |
| 性能 | 3.5 / 5 | 规模内可接受；轮询、逐 worker SSH、急切拨号有优化空间 |
| 测试 | 3.5 / 5 | 测试量大、race 干净；**覆盖率 78.7% < 85% 门禁** |
| 文档一致性 | 3.5 / 5 | `design.md` 质量高；`architecture.md` 明显滞后，个别注释与实现矛盾 |

**发布判断**：可以进入发布候选，但建议先完成 Phase 0 的 5 项阻断修复（见 §12），再冻结 v1.0 API。

---

## 2. 质量门现状（实测）

| 检查 | 结果 |
| --- | --- |
| `CGO_ENABLED=0 go build ./...` | ✅ 通过 |
| `go vet ./...` | ✅ 通过 |
| `make lint` | ✅ 0 issues |
| `make race` | ✅ 全部包通过 |
| `make purego` | ✅ PASS（无 CGO、仅 `x/crypto` + `x/sys`） |
| `make cover` | ❌ **78.7%**，低于 `AGENTS.md` 硬性要求 85% |
| 依赖 | ✅ 仅 `golang.org/x/crypto`，无第三方测试框架 |

覆盖率短板集中在 `internal/engine`（72.2%）、`internal/worker`（73.9%/75.3%）。未覆盖区域恰好是 `Close` 错误路径、取消路径、导出监视超时等最易出错的逻辑。

---

## 3. 复核结果总览

| 组别 | 复核条数 | 属实 | 部分属实/需修正 | 不属实 |
| --- | ---: | ---: | ---: | ---: |
| A. 公共 API 与契约 | 8 | 6 | 2 | 0 |
| B. 正确性 / 数据安全 / 并发 | 16 | 14 | 1 | 1 |
| C. 架构 / 分层 / 性能 | 15 | 15 | 0 | 0 |
| D. 安全 / 质量门 / 文档 | 17 | 16 | 1 | 0 |
| **合计** | **56** | **51** | **4** | **1** |

### 3.1 复核修正说明（重要）

1. **A2 修正**：未知 `Options` 键**不是静默忽略**，而是在 `Convert` 入口被拒绝并返回 `INVALID_CONFIG`（`request.go:117-121,173-175`）。原结论应表述为“弱类型导致错误只能在运行期、Convert 入口暴露”，而非“静默忽略”。
2. **A4 降级**：root `Request` **没有** `ReadOnly` 字段，只有 `Options["readOnly"]` 映射；`docs/design.md §14.1` 是“只读加载原始文档”的安全要求，而 `docs/sdk-guide.md:97` 明确把 SDK 默认 false / CLI 默认 true 写成“显式设计”。因此不应断言“违反设计基线”，降级为 P3 产品决策项。
3. **B5 降级**：`runIO` 的注释已明确契约——“`fn` 必须检查 ctx 并自行清理”。只有**不遵守契约的第三方 Reader/Writer** 才会造成协程与 staging 文件滞留，属于健壮性缺口而非确定性泄漏，降为 P2。
4. **B10 否定**：URP 解码**已有**防护：`maxSequenceDepth = 8`（`internal/urp/type.go:89-93`）、`maxTypeNameLen = 4096`、`any of type any` 被拒绝（`internal/urp/decode.go:311-314`）。原“无递归深度限制、可致栈溢出”结论不成立，已从报告删除，并在 §7 记为正面控制。
5. **B3 强化（新发现）**：`context.WithoutCancel` 的官方语义是“返回的 context **没有 Deadline、Err，Done 为 nil**”。`internal/engine/batch.go:81-82` 的注释“keeps the caller's deadline but drops cancellation”**与事实不符**。批次任务的 per-task deadline 只来自 `Request.Timeout` 与 `WorkerTimeout`，调用方 deadline 在批次执行期间不再生效。这是比原结论更严重的问题，列为 P1。

---

## 4. 架构评估

### 4.1 合理之处

1. **依赖方向严格单向**（已用 `go list` 验证）：
   - `transport` 不导入任何 internal 包；
   - `internal/engine` 不导入 `internal/runtime`；
   - `internal/worker` 不导入 `internal/engine`。
2. **Runtime 抽象合理**：Standalone 与 Remote 共享同一 engine/UNO 桥，仅替换端点来源，符合 `docs/design.md` D14。
3. **进程生命周期扎实**：独立进程组、`SIGTERM → 超时 → SIGKILL` 回收整组、每 worker 独立 profile、RuntimeDir/ProfileDir 强制 0700（`internal/runtime/standalone/process.go:40-63`、`runtime.go:218-229`、`internal/platform/process_unix.go`）。
4. **URP 实现有工程深度**：写缓存回滚、类型注册表、块大小上限、MUSTREPLY 重试、pending TTL、回调队列上限，且注释直接引用 LibreOffice 官方源码行号，可维护性很好。
5. **安全默认值正确**：SSH 主机密钥强制校验、密码不进入日志/事件、临时文件 0600、`LoadOptions` 保护 `Hidden`/宏/外部更新属性、写侧白名单二次解析。

### 4.2 架构问题清单

| 级别 | 问题 | 证据 | 建议 |
| --- | --- | --- | --- |
| P1 | 启动串行、急切拨号、全有或全无 | `internal/worker/pool.go:131-175` 逐端点 `dialOnce`，任一失败关闭全部；`DialTimeout=15s`（`internal/worker/option.go:206` 附近），N 端点最坏 `N×15s` | 并发拨号 + 至少一个可用即启动；或明确“全部必须可用”的产品语义 |
| P1 | `New` 无 `ctx`，启动不可取消 | `convert.go:63,82-83`；`internal/engine/converter.go:85` | 新增 `NewWithContext(ctx, ...)` 或让 `New` 接收 ctx |
| P2 | 三层并发准入 | engine `sem` + engine `queue` + stream executor pool（`internal/engine/converter.go:100-104,211-229`；`batch.go:181-187,295-300`） | 收敛为单层准入；`prefetch` 不应依赖 `cap(c.sem)` |
| P2 | root 直接依赖 internal 类型 | root 导入 `internal/worker`（`worker.Session`/`worker.NewUnoSessionConn`/`worker.ReconnectPolicy`）与 `internal/platform`（`platform.ErrNotFound`） | 在 root 定义窄接口/配置类型，由 `buildEngine` 适配 |
| P2 | `engine` 包职责偏多 | 编排 + staging + 输出 + 校验 + 指标集中在同一包 | 优先做文件边界与职责注释；拆分收益中等 |
| P3 | `architecture.md` 仅 115 行 | `docs/architecture.md` | 补“包职责 + 关键时序 + 状态机”图，或明确指向 `design.md` |

---

## 5. 公共 API 契约

### P1：`Overwrite` 被接受但完全无效

- 证据：`request.go:152-158` 写入 `out.Overwrite`；`internal/engine/types.go:55-60` 注释“currently has no effect”；`internal/engine/output.go:159-193` 路径输出总是 `replaceFile` 覆盖目标。
- 影响：用户传 `"overwrite": false` 期望“不覆盖”，实际目标总被原子替换。属于**静默违背用户意图**，与数据丢失相邻。
- 建议：实现该语义（目标存在且 `Overwrite=false` 时返回明确错误），或在 v1.0 删除该键并拒绝未知选项。不要保留“接受但忽略”。
- 备注：`DestinationWriter` 模式没有目标路径，不适用该语义。

### P1：`New` 无 ctx（见 §4.2）

### P2：`Request.Options map[string]any` 弱类型

- 证据：`request.go:20-32` 魔法字符串；`applyOption` 运行时断言（`request.go:129-176`）。
- 复核修正：未知键与类型错误会在 `Convert` 入口立即被拒绝（`request.go:117-121`），不是静默忽略；问题是**无法在编译期或 `New` 阶段发现**，且 IDE 无法提示。
- 建议：保留 map 作为过渡，新增类型化字段（`ReadOnly`、`Timeout`、`Password` 已有先例）；长期用结构体替代 map。

### P3：`ReadOnly` 默认值与安全基线存在张力

- 证据：root `Request` 无 `ReadOnly` 字段，仅 `Options["readOnly"]` 映射到 `engine.Request.ReadOnly`（`request.go:145-151`）；`internal/engine/staging.go:331-337` 直接透传；CLI 默认 true（`cmd/lo-convert/convert.go:73-74`）。
- 复核修正：`docs/sdk-guide.md:97` 已把差异写成显式设计，不能断言违反 `design.md §14.1`。但 SDK 默认以读写方式打开源文档，可能生成锁文件，仍建议统一默认值或在文档中给出选择建议。

### P3：其他契约细节

- `Config` 大结构体值传递 + 字段直接暴露（`options.go:27-47,148-155`）；后续加字段/改语义易破坏兼容。
- `InteractionChoice` 与内部 `interaction.Choice` 数值强耦合（`interaction.go:38-47,66-70,149`）；内部重排会静默错位。
- `Version()` 是启动快照（`convert.go:333,407`）；`RefreshCapabilities` 不更新 `c.version`（`convert.go:363-372`），重连到不同 LO 版本后 `Result.LibreOfficeVersion` 过期。`Version()` 注释已说明是快照，属设计选择。
- root `Close` 第二次调用返回 nil，首次错误对后续调用者丢失（`convert.go:380-388`）；engine `Close` 先 `p.Close()` 再置 `closed`（`internal/engine/converter.go:113-123`），存在关闭窗口。
- `CodeCleanupFailed → ErrWorkerUnhealthy`（`errors.go:105`），调用方难以区分“清理失败但转换成功”与“worker 不可用”。

---

## 6. 正确性与数据安全

### P0：源路径 = 目标路径可致源文件被覆盖

- 证据：
  - engine `validateRequest` 分别校验源和目标，无 `os.SameFile` 或等价检查（`internal/engine/task.go:412-457`）。
  - `replaceFile` 直接 `os.Rename(tmp, dst)` 覆盖目标（`internal/engine/output.go:183-193`）。
  - CLI `batch` 仅 `filepath.Clean` 字符串比较（`cmd/lo-convert/batch.go:157-160`），不解析符号链接；CLI `convert` 完全未检查（`cmd/lo-convert/convert.go:118-126`）。
- 影响：`lo-convert convert a.docx a.docx --format pdf` 会用 PDF 覆盖原 DOCX；符号链接/硬链接指向同一 inode 时同样触发。**不可恢复的数据丢失**。
- 建议：
  1. engine 在 `validateRequest` 对路径模式做 `os.Stat` + `os.SameFile`；目标不存在时比较解析后的父目录 + 文件名。
  2. CLI `convert` 复用同一检查；`batch` 的检查升级为 `SameFile`。
  3. 回归测试覆盖同路径、硬链接、符号链接三种场景。

### P1：源路径 TOCTOU（写侧已修，读侧未对齐）

- 证据：`validateRequest` 调 `checkWhitelist(req.Source)` 但丢弃解析结果（`task.go:439-441`）；`checkSourcePath` 对原始路径 `os.Stat`（`limits.go:104-124`）；`sourcePath` 返回原始 `req.Source`（`staging.go:278-287`）。写侧已用 `resolveWhitelisted` 在创建/重命名前二次解析（`staging.go:301-308`、`output.go:163-175`）。
- 影响：校验后把源路径替换为指向白名单外/超限文件的符号链接，LO 会读取未校验文件。需要本地写权限，但在多租户/共享目录场景成立。
- 建议：`sourcePath` 返回 `resolveWhitelisted(req.Source)` 的结果，并在打开前用 `O_NOFOLLOW`（Unix）或 `SameFile` 复核；让“解析后路径”贯穿校验与使用。

### P1：`ConvertBatch` 丢失调用方 Deadline（复核强化）

- 证据：`internal/engine/batch.go:81-93` 使用 `context.WithoutCancel(ctx)`；Go 官方语义为“返回的 context 没有 Deadline/Err，Done 为 nil”。代码注释“keeps the caller's deadline”错误。`taskContext` 只能从 `Request.Timeout`/`WorkerTimeout` 推导 deadline（`internal/engine/converter.go:237-265`）。`execWG.Wait()` 使取消/超时响应最长等到任务自身超时（默认 90s）。
- 影响：批次执行期间调用方 deadline 不再生效；`ConvertBatch` 可能超出调用方期限近 90 秒。公共文档 `convert.go:130-133` 未说明。
- 建议：先修正注释；若产品语义是“已派发任务不因批次取消而中止”，至少保留调用方 deadline（用 `context.WithDeadline(context.Background(), deadline)` 或自定义 detached context）；并在 `sdk-guide` 写明。

### P2：错误分类依赖字符串前缀

- 证据：`internal/engine/errors.go:223-226` 用 `strings.HasPrefix(text, "urp: ") || strings.HasPrefix(text, "uno: ")` 兜底判 `CodeProtocol`。
- 影响：用户自定义 `Transport` 返回以 `"uno: "` 开头的业务错误会被误分类为协议错误，可能触发不必要的 worker 摘除。
- 建议：使用 `errors.AsType[*urp.RemoteError]` / 类型化错误判定；字符串前缀仅作最后兜底。

### P2：`runIO` 对不合作 IO 的协程/临时文件滞留

- 证据：`internal/engine/staging.go:157-177`，ctx 取消后返回，但 `fn` 若永久阻塞，goroutine 与已创建临时文件不会回收；注释已要求 `fn` 自行检查 ctx 并清理。
- 影响：仅影响不遵守契约的第三方 Reader/Writer；官方路径正常。
- 建议：文档明确契约；对不可信 IO 增加超时包装或泄漏计数。

### P2：`replaceFile` 无 fsync，Windows 非原子

- 证据：`internal/engine/output.go:183-193`；POSIX rename 原子但崩溃可能丢数据；Windows 走 remove-then-rename。
- 建议：写临时文件后 `f.Sync()`，rename 后 sync 父目录（Unix）；Windows 使用 `MoveFileEx`/`ReplaceFile` 语义或文档化风险。

### P2：`watchExport` 每任务 goroutine + 100ms 轮询

- 证据：`internal/engine/output.go:100-157`；`internal/engine/task.go:245` 每任务启动；`exportWatchInterval=100ms`。
- 影响：批量大文件时 N 个 goroutine 与高频 `Stat`；远程文件系统延迟放大。
- 建议：可配置间隔 + 指数退避；或共享 ticker 管理所有任务。

### P2：三层并发准入（见 §4.2）

### P3：其他正确性细节

- `realPath` 吞掉非 `NotExist` 的 `os.Stat` 错误（`limits.go:28-40`），权限错误被当作“不存在”并向上爬。
- `urp` pending 清理依赖下次 `Call`（`conn.go:288-310,665-675`），空闲连接会滞留过期条目；`Close` 会清理，非泄漏。
- `Pool.Close` 只保留最后一个错误（`internal/worker/pool.go:350-380`），应 `errors.Join`；`<-healthDone` 可能等待一次在途 probe（最多 5s）。
- `Acquire` LIFO 取 idle 尾部（`pool.go:180-200`），热点 worker 复用、冷节点闲置。
- `reconnect` 首次拨号前先等 `InitialInterval`（`internal/worker/health.go:140-160`），默认 200ms。
- CLI `health` 退出码 `1` 与 `exitUsage` 冲突（`cmd/lo-convert/main.go:38-45`），脚本无法区分“不健康”与“用法错误”。

---

## 7. 安全评估

**已做对**：

- SSH 主机密钥强制校验，无 `InsecureIgnoreHostKey`（`transport/ssh.go:28,107`；`transport/ssh_config.go:13`）。
- 密码支持 file/stdin/env，`-p` 明确警告进程列表可见（`cmd/lo-convert/convert.go:73-80`）。
- 临时目录 0700、文件 0600、随机后缀；导出临时文件与目标同目录以保证原子替换。
- 写侧白名单二次解析；`LoadOptions` 保护 `Hidden`/`MacroExecutionMode`/`UpdateDocMode`，重复键拒绝（`internal/engine/properties.go:15-31,121-141`）。
- `expandPath` 拒绝 `~user`（`cmd/lo-convert/path.go:14-69`）。
- URP 解码有 `maxSequenceDepth=8`、`maxTypeNameLen=4096`、`any of type any` 拒绝、块大小 64MiB 上限。
- 无 shell 调用，无 `--convert-to`。

**需改进**：

| 级别 | 问题 | 建议 |
| --- | --- | --- |
| P0 | 源=目标覆盖（见 §6） | `SameFile` 检查 |
| P1 | 源路径 TOCTOU（见 §6） | 解析后路径贯穿使用 |
| P3 | `--interaction-log` 用 `os.Create`（0666 & umask），记录文档路径 | 改 `os.OpenFile(..., 0600)` |
| P3 | 密码文件未检查权限（world-readable 时静默使用） | 读取前 `Stat`，权限过宽时警告或拒绝 |
| P3 | `runIO` 对不可信 reader/writer 无强制隔离 | 文档化契约 + 超时包装 |

---

## 8. 性能评估

按收益排序：

1. **`watchExport` 轮询**（P2）：每任务 goroutine + 100ms `Stat`，批量时最明显；改退避/共享 ticker。
2. **每 worker 独立 SSH 连接**（P2）：N worker = N 连接 + N keepalive + 每次重连完整握手（`transport/ssh.go:64-91`）。符合设计，但应在文档写明容量影响。
3. **`frame` 每消息一次分配**（P3）：`internal/urp/writer.go:192-197` 每次 `make` + `append`；可复用发送缓冲。
4. **`documentServices` 每任务往返**（P3）：`internal/engine/task.go:216,469-470`；可在 worker 侧缓存服务名。
5. **`RefreshCapabilities` 串行**（P3）：`internal/worker/pool.go:295-320` 逐 worker 刷新；可并发 + 聚合。
6. **`ConvertBatch` O(n) 内存**（P3）：一次性持有全部请求/结果；大批量建议引导用户用 `ConvertStream`。

---

## 9. 代码质量与风格

**优点**：

- 许可证头齐全（抽查全部 Go/脚本/Makefile/CI 文件，0 缺失）。
- `golangci-lint` 0 issue，35 处 `nolint` 均有具体理由，未见滥用。
- 命名清晰，错误链使用 `%w`/`errors.Is`/`errors.As`，`log/slog` 结构化日志。
- 注释质量高，关键协议实现直接引用官方源码行号（如 `bridge.cxx:846`、`marshal.cxx:272-296`）。
- `examples/` 与 `README`/测试三方同步有测试保护（`examples/main_test.go:19-38`）。
- 无 `TODO/FIXME/XXX/HACK` 遗留。

**问题**：

- **默认值双份维护**：root `convert.go:455` 与 `internal/engine/options.go:270-286` 各一份，易漂移；建议单一来源。
- **死字段**：`remote.Endpoint.Network`、`remote.Config.ConnectTimeout`（`internal/runtime/remote/runtime.go:25-40`）；root 硬编码 `"tcp"`（`convert.go:581`），违反 YAGNI。
- **注释与实现矛盾**：`remote` 称“lazily dialed”（`runtime/remote/runtime.go:88`），实际 pool 启动即全量拨号；`batch.go:81-82` 称保留 deadline，实际 `WithoutCancel` 丢弃 deadline。
- **日志级别**：`logResult` 成功/失败都 Info（`internal/engine/task.go:562-587`），批量高频时噪声大；失败应 Warn，成功可 Debug。
- **`engine.Close` 先 `p.Close()` 再置 `closed`**（`internal/engine/converter.go:113-123`），关闭窗口内新任务可进入。

---

## 10. 测试与可观测性

- 测试约 19.4k 行，覆盖协议编解码、错误分类、并发、CLI、transport；`-race` 干净。
- **覆盖率未达标**：78.7% vs 85%。优先补：
  - `internal/engine`：`Close` 错误路径、`watchExport` 超时、`runIO` 取消、`replaceFile` 失败、`sourcePath` 符号链接。
  - `internal/worker`：部分端点失败、`Close` 聚合错误、重连首拨。
  - `cmd/lo-convert`：`convert` 自覆盖、密码文件权限。
- **Metrics 设计合理**（`internal/engine/metrics.go`），但缺 per-worker 维度（队列深度、重连次数、导出耗时分布）。
- 集成测试依赖真实 LO，CI 有 26.8.x 门禁 + 26.2.x 观测矩阵；建议把“源=目标”“符号链接替换”加入集成用例。

---

## 11. 文档与实现一致性

| 文档声明 | 实现 | 状态 |
| --- | --- | --- |
| Remote 连接“lazily dialed”（`runtime/remote/runtime.go:88`） | Pool 启动即全量拨号（`worker/pool.go:131-175`） | ❌ 矛盾 |
| `ConvertBatch` 保留调用方 deadline（`batch.go:81-82` 注释） | `WithoutCancel` 丢弃 Deadline | ❌ 矛盾 |
| `ConvertBatch` 取消停止派发（`sdk-guide.md:137`） | 已派发任务继续到自身超时 | ⚠️ 未说明 |
| `Overwrite` 接受但无效果（`sdk-guide.md:98`） | 确实无效果 | ⚠️ 契约不完整 |
| SDK `ReadOnly` 默认 false、CLI 默认 true（`sdk-guide.md:97`） | 与实现一致 | ✅ 已文档化（不建议再称“违反 design”） |
| `architecture.md` 描述架构 | 仅 115 行，落后于实现 | ⚠️ 滞后 |

---

## 12. 改进路线图

### Phase 0 — 发布阻断（1–2 天）

1. **源=目标检查**：engine + CLI `convert` + `batch` 升级为 `os.SameFile`；补测试。
2. **读侧 TOCTOU 对齐**：`sourcePath` 使用解析后路径，打开前复核。
3. **修正 `ConvertBatch` Deadline 语义**：保留调用方 deadline，或明确产品语义并改注释/文档。
4. **`New` 增加 ctx**（或 `NewWithContext`），启动可取消。
5. **覆盖率补到 85%**：优先 `engine` 错误/取消路径。

### Phase 1 — 契约与稳定性（3–5 天）

6. `Overwrite` 实现或删除；`Options` 未知键继续严格报错，并考虑类型化。
7. `runIO` 泄漏防护；`replaceFile` fsync；错误分类改用类型判定；`Pool.Close` 用 `errors.Join`。
8. 启动拨号改为并发 + 部分成功可用，或明确全有或全无语义。

### Phase 2 — 架构收敛（1–2 周）

9. 并发准入收敛为单层；`prefetch` 与 `cap(sem)` 解耦。
10. root 去除对 `internal/worker`/`platform` 的直接依赖。
11. 清理死字段；统一默认值来源；`remote` 懒连接与实现二选一。
12. `architecture.md` 重写为与 `design.md` 匹配的落地文档。

### Phase 3 — 性能与可观测性

13. `watchExport` 退避/共享 ticker；`frame` 缓冲复用。
14. worker 级 Metrics；日志级别调整。
15. 评估 SSH 连接复用与 `RefreshCapabilities` 并发化。

---

## 附录 A：逐条复核明细

> 判定说明：✅ 属实；⚠️ 部分属实/需修正；❌ 不属实。

### A. 公共 API 与契约

| 编号 | 结论 | 判定 | 证据 |
| --- | --- | --- | --- |
| A1 | `New` 无 ctx，启动不可取消 | ✅ | `convert.go:63,82-83`；`internal/engine/converter.go:85` |
| A2 | `Options` 弱类型，错误延迟到 Convert | ⚠️ | 弱类型属实；但未知键在 `Convert` 入口被拒绝（`request.go:117-121,173-175`），非静默忽略 |
| A3 | `Overwrite` 接受但无效果 | ✅ | `request.go:152-158`；`internal/engine/types.go:55-60`；`output.go:159-193` |
| A4 | `ReadOnly` 默认 false 违反 design §14.1 | ⚠️ | root 无 `ReadOnly` 字段；`sdk-guide.md:97` 称显式设计；不应断言违反 |
| A5 | `Config` 值传递 + 字段暴露 | ✅ | `options.go:27-47,148-155` |
| A6 | `InteractionChoice` 数值强耦合 | ✅ | `interaction.go:38-47,66-70,149` |
| A7 | `LibreOfficeVersion` 为启动快照 | ✅ | `convert.go:333,407`；`RefreshCapabilities` 不更新版本 |
| A8 | `Close` 二次调用丢错误；engine 关闭窗口 | ✅ | `convert.go:380-388`；`internal/engine/converter.go:113-123` |

### B. 正确性 / 数据安全 / 并发

| 编号 | 结论 | 判定 | 证据 |
| --- | --- | --- | --- |
| B1 | 源=目标无防护可致数据丢失 | ✅ | `task.go:412-457`；`output.go:183-193`；`cmd/lo-convert/convert.go:118-126`；`batch.go:157-160` |
| B2 | 源路径 TOCTOU | ✅ | `task.go:439-441`；`limits.go:104-124`；`staging.go:278-287,301-308` |
| B3 | `ConvertBatch` 取消后继续到 90s | ✅（强化） | `batch.go:81-93`；`WithoutCancel` 同时丢弃 Deadline，注释错误 |
| B4 | 错误分类依赖字符串前缀 | ✅ | `internal/engine/errors.go:223-226` |
| B5 | `runIO` 协程/临时文件泄漏 | ⚠️ | `staging.go:157-177`；仅对不遵守 ctx 契约的 IO 成立 |
| B6 | `replaceFile` 无 fsync；Windows 非原子 | ✅ | `output.go:183-193` |
| B7 | `watchExport` 每任务 goroutine + 100ms 轮询 | ✅ | `output.go:100-157`；`task.go:245` |
| B8 | `realPath` 吞掉非 NotExist 错误 | ✅ | `limits.go:28-40` |
| B9 | URP pending 清理依赖下次 Call | ✅ | `conn.go:288-310,665-675` |
| B10 | URP 解码无递归深度限制，可栈溢出 | ❌ | 已有 `maxSequenceDepth=8`、`maxTypeNameLen=4096`、拒绝 `any of any`（`type.go:89-96`；`decode.go:311-314`） |
| B11 | `Pool.Close` 只保留最后错误 | ✅ | `pool.go:350-380`；可能等待在途 probe |
| B12 | `Acquire` LIFO | ✅ | `pool.go:180-200` |
| B13 | 重连首拨前等待 InitialInterval | ✅ | `health.go:140-160` |
| B14 | CLI `health` 退出码与 usage 冲突 | ✅ | `cmd/lo-convert/main.go:38-45` |
| B15 | `ConvertStream` 三层并发门控 | ✅ | `batch.go:181-187,295-300`；`converter.go:100-104,211-229` |
| B16 | engine `Close` 先关 pool 再置 closed | ✅ | `converter.go:113-123,175-180` |

### C. 架构 / 分层 / 性能

| 编号 | 结论 | 判定 | 证据 |
| --- | --- | --- | --- |
| C1 | 启动串行急切拨号、全有或全无；remote 注释称 lazy | ✅ | `worker/pool.go:131-175`；`runtime/remote/runtime.go:88` |
| C2 | root 直接依赖 internal/worker 与 platform | ✅ | `go list` root imports 含 `internal/worker`、`internal/platform` |
| C3 | 依赖方向：transport 无 internal；engine 无 runtime；worker 无 engine | ✅ | `go list` 验证 |
| C4 | `remote.Endpoint.Network`/`ConnectTimeout` 死字段；root 硬编码 tcp | ✅ | `runtime/remote/runtime.go:25-40`；`convert.go:581` |
| C5 | 默认值 root/engine 双份维护 | ✅ | `convert.go:455`；`internal/engine/options.go:270-286` |
| C6 | `architecture.md` 仅 115 行 | ✅ | `wc -l` = 115 |
| C7 | `documentServices` 每任务往返、未缓存 | ✅ | `task.go:216,469-470` |
| C8 | `frame` 每消息一次分配 | ✅ | `internal/urp/writer.go:192-197`；`conn.go:660` |
| C9 | `RefreshCapabilities` 串行 | ✅ | `worker/pool.go:295-320` |
| C10 | SSH 每 worker 独立连接 + keepalive | ✅ | `transport/ssh.go:64-91` |
| C11 | `ConvertBatch` O(n) 内存 | ✅ | `batch.go:55-60` |
| C12 | examples/README/测试同步有保护 | ✅ | `examples/main_test.go:19-38` |
| C13 | `ValidateEndpoints` 接受服务名，重复检测未规范化 | ✅ | `worker/option.go:170-205` |
| C14 | `allocPort` TOCTOU，注释已承认 | ✅ | `runtime/standalone/endpoint.go:11-30` |
| C15 | `Pool.Capabilities` 持锁调用 `Capabilities()` | ✅ | `worker/pool.go:275-292` |

### D. 安全 / 质量门 / 文档

| 编号 | 结论 | 判定 | 证据 |
| --- | --- | --- | --- |
| D1 | SSH 主机密钥强制，无明文降级 | ✅ | `transport/ssh.go:28,107`；`ssh_config.go:13` |
| D2 | 临时目录 0700、文件 0600 | ✅ | `runtime/standalone/runtime.go:218-229`；`engine/staging.go` |
| D3 | 密码不落日志/事件 | ✅ | `interaction.go:12-26`；日志检查 |
| D4 | `--interaction-log` 用 `os.Create`（0666 & umask） | ✅ | `cmd/lo-convert/interaction.go:44` |
| D5 | 密码文件未检查权限 | ✅ | `cmd/lo-convert/convert.go:187-225` |
| D6 | `LoadOptions` 保护属性，重复键拒绝 | ✅ | `internal/engine/properties.go:15-31,121-141` |
| D7 | `expandPath` 拒绝 `~user` | ✅ | `cmd/lo-convert/path.go:14-69` |
| D8 | 覆盖率 78.7% < 85% | ✅ | `make cover` |
| D9 | lint 0、race 通过、purego PASS、build/vet 通过 | ✅ | 实测 |
| D10 | 约 35 处 nolint 均有理由 | ✅ | `grep nolint` = 35 |
| D11 | `logResult` 成功/失败均 Info | ✅ | `internal/engine/task.go:562-587` |
| D12 | Metrics 无 per-worker 维度 | ✅ | `internal/engine/metrics.go` |
| D13 | 文档与实现矛盾 | ⚠️ | lazy dial、batch deadline 属实；A4 已降级；Overwrite/取消语义为“未说明” |
| D14 | 许可证头齐全 | ✅ | 全量抽查 0 缺失 |
| D15 | 无 TODO/FIXME/XXX/HACK | ✅ | `grep` 0 命中 |
| D16 | `.gitignore` 覆盖生成物 | ✅ | `dist/`、`coverage.*`、`/lo-convert`、`.env`、`references/` |
| D17 | CLI `-p` 警告进程列表可见 | ✅ | `cmd/lo-convert/convert.go:73-80` |

---

## 附录 B：复核方法与限制

- 复核以当前工作树代码为准，行号可能随后续修改漂移。
- 运行期行为（如 `WithoutCancel` 的 deadline 语义）以 Go 官方文档与代码路径推导为准，未构造真实 LO 场景复现。
- 未运行 `make cross`；`make race`、`make purego`、`make lint`、`make cover` 已实测。
- 本报告为只读审查，未修改任何源码或配置。
