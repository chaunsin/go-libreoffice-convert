# 部署契约

> 对应 PRD §5.2/§5.5、FR-12、AGENTS.md H3；进程管理口径按 D14 修订（design.md §6/§7，见 [决策记录](decisions-and-open-questions.md) D14）。本文是运营侧的必读约束，不是可选建议。

## 1. Runtime 启动责任（D14 修订 H3 / D2）

按运行模式划分，**不再是「SDK 从不启动 soffice」的一刀切口径**：

| 模式 | 谁启动 LO | 说明 |
| --- | --- | --- |
| SDK `ModeStandalone` | **SDK 自行发现/启动/管理** | 仅 loopback endpoint、仅自有进程：独立 Profile、进程组隔离，优雅关闭 SIGTERM→超时升级 SIGKILL 按进程组回收（`kill(-pgid)`），意外退出每次先等 `RestartBackoff`（默认 1s）再重启尝试，累计尝试达 `RestartLimit`（默认 3，成功恢复不清零）后退出监督并保持下线 |
| SDK `ModeRemote` | **部署侧** | SDK 经 SSH 隧道（或显式自定义 Transport）连接单独部署的 LO，只重连、不启动/不杀远程进程 |
| CLI `loctl` | **默认 SDK 自启（standalone）** | 默认发现/启动/管理本地 LO；显式 `--remote` 时切回部署侧模型，只连接已运行的 headless 实例（FR-11 的原始约束仅适用于 `--remote` 路径，见决策记录 §6.21） |

**转换路径**不得使用 `os/exec` 或语言桥（Standalone 运行时 `internal/runtime/standalone` 与进程发现/信号 `internal/platform` 是唯一例外），生产代码禁止 shell out 到 `soffice --convert-to`。

Remote 模式由部署侧启动 headless 实例。使用 `pipe://NAME` 时将下例的 `--accept` 改为 `--accept=pipe,name=NAME;urp;StarOffice.ComponentContext`，客户端和实例须能访问同一本地管道。使用 TCP 时监听 loopback 端口。

```sh
soffice --headless --norestore --nodefault --nofirststartwizard \
  '-env:UserInstallation=file:///var/lib/loctl/profile' \
  '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'
```

| 参数 | 必要性 |
| --- | --- |
| `--headless --norestore --nodefault --nofirststartwizard` | 无 UI、无恢复弹窗、无交互（加密文档不会挂起等待输入） |
| `-env:UserInstallation=file://...` | **独立 Profile**：避免与用户桌面实例抢同一个锁、避免组件枚举探针看到无关文档 |
| `--accept=socket,host=127.0.0.1,port=...;urp;StarOffice.ComponentContext` | URP 只绑 loopback；对外暴露等同于开放远程对象调用，必须配防火墙/网络策略 |

多 Worker：Standalone 用 `Config.Standalone.WorkerCount`（每 worker 一个自有进程 + 独立 Profile + loopback 端口）；Remote 用 `Config.Remote.Endpoints` 每 endpoint 一个 Worker。多实例请使用**不同端口 + 不同 Profile**（例如 2002/2003），不要复用同一 Profile。

启动时 `NewWithContext` **并发**拨号所有 endpoint，上限为一次 `DialTimeout` 而不是 `N × DialTimeout`。语义为**全有或全无**：任一 endpoint 连接失败则关闭已成功的连接并返回错误，Converter 不会以部分 Worker 启动；连接错误用 `errors.Join` 汇总，可用 `errors.Is` 匹配其中的 dial/context 错误。

- **Standalone 端口冒充残余风险（C14）**：Standalone 通过「绑定 `127.0.0.1:0` 取端口后立即关闭」分配端口，关闭与 LibreOffice 绑定之间可被同主机具备 loopback 绑定权限的进程抢占并冒充 LO。UNO/URP 握手会拒绝不实现 URP 的占位进程，但无法阻止实现 URP 的本地攻击者。因此 Standalone 仅建议在受信任的单租户主机上使用；多用户/共享主机应限制本机可绑定 loopback 的用户，或改用 Remote 模式经 SSH 隧道连接部署侧 LO（design.md §6.6）。

### 1.1 SSH 连接模型与容量（Phase 3 评估结论）

审查建议「评估 SSH 连接复用」（C10）。结论：**保持每个 Worker 一条独立 SSH 连接，不在 v1.0 复用单条 SSH client**，理由与容量口径如下：

- **生命周期必须一一对应**：`SSHTransport.DialContext` 每次新建 TCP + SSH client + forwarded channel，`managedConn.Close` 一次释放三者（design.md §3.4）。共享 client 会让「一个 Worker 断连/重连」误伤仍在使用同一 client 的其他 Worker，破坏 FR-08 的单 Worker 摘除/回收边界；要正确复用就得引入引用计数与失效重建，反而增加安全敏感路径的复杂度。
- **容量影响（必须据此规划）**：Remote 模式下 `N` 个 Worker = `N` 次 SSH 握手 + `N` 个 keepalive 定时器 + `N` 条 forwarded channel；每次重连都会完整重做主机密钥校验与公钥认证。SSH 服务器端 `MaxSessions`/`MaxStartups` 与文件描述符上限须 ≥ Worker 数（含短时重连并发），否则会出现 `TRANSPORT_DIAL_FAILED`/`SSH_AUTH_FAILED` 激增。
- **可观测性补偿**：worker 级指标已暴露 `Metrics().Workers*`、`Reconnects`、`Workers[]`（每 worker 的 endpoint/状态/服务任务数/连接时间）与 `ActiveTasks`（全部入口在飞任务数）；`QueueDepth` 只统计单次 `Convert` 的排队深度，批量/流式不经过该队列，**不可用它判断 Worker 容量**。扩容判断应看 `Workers[]`/`WorkersBusy`/`Reconnects` 与 `ActiveTasks`；导出耗时分布见 `ExportCount`/`ExportTotalNs`/`ExportMaxNs`。
- 若未来引入复用，应作为独立设计变更处理：先定义共享 client 的引用计数、失效探测与关闭协议，再改 `SSHTransport`，不允许为省一次握手而牺牲隔离性。

## 2. 共享文件系统（D3）

默认文件通道通过 `file://` URL 读写，要求 **LO 进程**可访问对应路径。

- Standalone：SDK 与 LO 天然同主机；Remote：SDK 经隧道连接远端 LO，源/目标路径与 staging 目录按 **LO 主机**的文件系统解释，跨主机须具备等价的共享文件系统语义；
- 对源目录有读权限、对目标目录有写权限，导出临时文件与目标**同目录同 FS**（原子替换要求）；
- 源/目标路径经目录白名单解析后传入（开启白名单时，`..` 穿越与符号链接目录按解析后的绝对路径判定）。

配置 `Remote.SharedPaths` 可将客户端挂载根转换为 LO 主机的路径。SDK 将暂存目录解析为绝对路径，再按其实际位置匹配共享挂载。配置 `Remote.TransferFiles` 可通过 SSH 隧道传输 UNO 输入输出回调数据，客户端路径由 SDK 打开和发布。CLI 使用 `--remote --ssh-address HOST:22 --ssh-user USER --ssh-key KEY --ssh-known-hosts FILE --transfer-files`。CLI 使用 SSH 时，`--endpoint` 或 `LO_ENDPOINT` 应指定网关可达的 `host:port`。与本机 `pipe://NAME` 同时使用会在启动前返回退出码 1。

## 3. 临时目录与配额

| 项 | 建议 |
| --- | --- |
| `TempDir` | 独占、可写、`0700`；SDK 自建时 `Close` 自动删除。容器场景挂 tmpfs/emptyDir 并保证 SDK 与 LO 都能读 |
| `TempFileQuota` | 读取器型任务在读入和导出前分阶段申请配额。要保证 N 项同时读入，至少预留 N 份输入上限和 1 份输出上限。要保证 N 项同时导出，预留 N 份输入加 N 份输出。小配额策略见[流式处理 §4](streaming.md#4-临时文件与配额ac-029) |
| `MaxTempFileSize` / `MaxInputSize` / `MaxOutputSize` | 按业务上限设置，防止超大输入撑爆磁盘。`MaxOutputSize` 默认 **512MiB**（`WithLimits(..., 0, ...)` 显式关闭）；导出看门狗在 LO 写入过程中超限即提前中止导出 |
| 清理 | 所有任务路径结束即清理；部署侧仍应监控目录残留作为兜底告警 |

## 4. 健康检查、摘除与恢复（FR-08/FR-09/D2）

- 默认 10s 周期探活、5s 超时、连续 3 次失败触发重连；重连全量重建会话对象链与能力表，并通过「可接受新加载」探针（Desktop 组件计数为 0）才回池。
- 探针发现**未重启的同一 LO 仍有残留文档**时，Worker 保持摘除、不放行新任务：**Remote 模式**需部署系统 kill-restart Runtime（SDK 只关连接、不杀远程进程）；**Standalone 模式**由 SDK 管理自有进程（按 `RestartLimit` 重启、进程组回收），重启次数耗尽后该 worker 保持下线并记录结构化日志。
- 默认最多重连 3 次。首次立即拨号，前两次失败后依次等待 200 ms 和 400 ms。拨号、探测和等待共用 30 s 的 `TotalWindow`（与次数先到为准）。自定义传输必须响应传入的 `ctx`。**计划内重启与首次进程就绪等待时间单独计算、不计入该窗口**：既适用于计划内 RSS 回收（进程重启就绪后再起算），也适用于 **Standalone 非 RSS 重连的首次门控**（意外断连 `Drain` 后探针失败、健康检查连续失败、连接级 `MaxTasksPerWorker`/`MaxWorkerLifetime` 回收触发时，若托管进程已退出或尚未发布就绪进程，Pool 先等监督拉起的新进程就绪；进程本已存活且端口就绪时立即返回，不额外等待）。此外，进入拨号循环后的每次后续拨号前也会复查一次进程就绪：进程存活立即返回（不额外耗时、拨号仍在约 0/200/600 ms 发出）；若进程在首次门控后又二次崩溃，则等监督拉起后再拨，避免在监督默认 1 s `RestartBackoff` 期间就把 3 次拨号耗尽。注意只有**首次门控**完全在 `TotalWindow` 之外，循环内复查虽不会被 `TotalWindow` 的 ctx 提前打断，但不会延长 `TotalWindow` 的固定截止时间——若复查耗光了窗口剩余时间，就不再发起后续拨号并按窗口耗尽下线（错误链含 `context.DeadlineExceeded`）；复查发现监督已永久停止时也立即下线，不做剩余无效拨号。Remote 不注入进程就绪等待，直接进入拨号计时。
- **监督放弃与重连耗尽**：Standalone 的 `RestartLimit`（默认 3，≤0 归一化为 3，0 不表示禁用）限制意外退出后的**累计重启尝试次数**，成功恢复后不清零累计值。每次重启尝试前先退避 `RestartBackoff`（默认 1s，≤0 归一化为 1s，可被 `Close` 立即打断，首次尝试前同样先退避）；单次 `startProcess` 失败（尚未启动出进程）或 `StartupTimeout`（默认 30s）内 `waitReady` 未就绪只消耗 1 次尝试额度，只要累计尝试未达 `RestartLimit` 且未 `Close` 就继续退避重试（`waitReady` 未就绪的新启动进程会先 `stop` 清理，新进程仅在就绪检查通过后才替换发布）。RSS 计划内回收不占用也不检查该累计额度，且**单次 RSS 恢复事件只做 1 次重启尝试**：首次失败即返回包装真实原因的错误（`standalone: RSS restart failed: ...`，具体原因由 `restartWorker` 记录 `restart attempt failed` 日志），不再多轮重试也不打 `restart limit` 日志；若 action 的 `restartCtx` 被取消（或 action 提前失败退出），重试中的退避与 `waitReady` 会立即中止并清理未就绪候选进程（唯一例外是取消恰逢同步 `process.stop` 执行期间，最多等本次 `stop` 返回，典型秒级、最坏 `2×ShutdownTimeout`）。累计尝试耗尽后打 `"standalone: restart limit reached, worker stays down"` 错误日志（含 `worker`/`endpoint`/`restarts`/`attempts` 属性）并退出监督，该 worker 进程此后不再被拉起、保持下线（RSS 单次恢复失败或取消后监督同样退出）。另外，RSS 回收标记 `w.recycling` 只在 action 真正执行时才登记：若 action 未被调用（例如并发重连抢先）不会残留标记阻塞后续 RSS 采样；若 action 执行时进程已退出或已被替换，直接等监督普通恢复的就绪进程而不重复停止。若停止当前进程本身失败（`stop` 超时仍未退出），回收请求保持登记：进程随后迟到退出时会被认作本次失败的回收而停止监督，不会按意外崩溃重新拉起已被 Pool 下线的进程。Pool 感知监督已永久停止（或 RSS 失败触发重连失败）时把对应 Worker 置为下线（`removed`）；重连次数或总窗口任一耗尽时，对应 Worker 同样下线。所有 Worker 都下线后，等待/新任务返回公共错误码 `WORKER_UNHEALTHY`（引擎内部 `WORKER_UNAVAILABLE`），错误链保留 `ErrExhausted` 与最后的恢复失败原因。正常关闭路径下（`Converter.Close` 先关 Pool 再关 Runtime），Pool/Runtime `Close` 引起的就绪等待取消使 Pool 看到自身 `ctx.Err() != nil` 而直接结束重连，不算恢复失败、不会把 Worker 标记下线，也不打印 worker removed 错误日志（若单独先关 Runtime 而 Pool 未关，Pool 会因 `ctx.Err() == nil` 将该 Worker 按恢复失败置 `removed`）。已知残留：**RSS 计划内重启成功后不调用 `ProcessReady` 复查**——若新进程在随后重连拨号窗口（默认约 0.6s）内再次退出，仍可能耗尽拨号把该 Worker 置 `removed`；该门控与复查仅覆盖非 RSS 重连路径（见 `docs/design.md` §9 与 `docs/decisions-and-open-questions.md` §6.38）。
- 超时任务一律摘除。`Config.Retry` 仅重放租用后确认连接中断、尚未调用 LibreOffice 的文件型任务，且要求另一个空闲 Worker。

### 空闲进程崩溃的假 idle 窗口

以下窗口对 **Standalone 与 Remote 通用**（本期保持既有健康检查阈值与状态机行为不变）：

- **前 `Failures-1` 次失败仍 idle 可租**：默认 `Health.Interval=10s`、`Health.Timeout=5s`、`Health.Failures=3`。处于 `idle` 的 Worker 第 1、2 次探针失败只累加内部失败计数，不改状态、不移出空闲队列，仍可被 `Acquire`/`TryAcquire` 租出（探针成功或任务以可复用结果 `Release` 回池会重置该计数）。第 3 次连续失败才直接 `idle → reconnecting` 触发重连，**不经过 `unhealthy`**（`unhealthy` 由 `Drain` 设置；处于 `unhealthy` 的 Worker 第 1 次失败探针即转重连）。
- **无需业务流量也会自动发现并恢复**：典型本地进程被强杀后连接断开，探针立即失败，最坏距上次成功探活约 `3 × 10s = 30s`（通常约 20~30s，取决于 tick 相位）进入重连；若探针挂满 `Timeout`（5s）才失败，上界约 `Failures × (Interval + Timeout)` ≈ 45s。只有 Pool 完成重连并替换新会话后 Worker 才恢复正常；新进程在同一端口重新监听并不意味着旧连接恢复。
- **窗口内租到旧会话的任务失败**：旧 URP/TCP 会话不可自愈（即便新进程已在同端口监听，旧连接仍是死的），任务在 UNO 调用（如加载文档）时失败。常见公开错误码为 `UNO_CONNECT_FAILED`（`urp.ErrClosed`、EOF/UnexpectedEOF、非 dial 类 `net.OpError`）；若底层是 `*net.OpError` 且 `Op=="dial"` 则为 `TRANSPORT_DIAL_FAILED`。例外：任务自身 `ctx`/超时先到期则报 `CONVERSION_TIMEOUT`（或取消 `CONVERSION_CANCELED`）；所有 Worker 已下线导致 `Acquire` 失败则报 `WORKER_UNHEALTHY`；若连接失败发生在导出 `storeToURL` 派发点之后，`Result.Status` 可能为 `TaskUnknown`（**先检查目标文件是否已生成再决定是否重试，勿盲目重复提交**）。
- **加速恢复机制**：上述连接类失败属不可复用错误（不在 `IsReusable` 白名单），任务返回时会调用 `Pool.Drain(w)` 把 Worker 置 `unhealthy` 并立即唤醒健康循环，下一次（第 1 次）失败探针即转入重连，不必等满 3 次空闲探活失败。若业务开启 `Retry`（FR-13，默认 `MaxAttempts=0` 关闭），符合派发前断连等条件的请求可在其他空闲 Worker 上重试。
- **调参取舍**：对空闲崩溃切换时延敏感，可调小 `Health.Interval`（如 1–2s）或 `Health.Failures`（如 1–2）。注意更低 `Failures` 会把短暂 UNO 卡顿/探活超时放大为连接重建（每次重建需重新握手与能力发现），且同时作用于 Remote（Remote 进程恢复依赖部署侧编排，SDK 不拉起远程进程，Remote 重连也不会等进程就绪）。

## 4.1 加密文档与密码（部署侧注意）

- 密码由调用方按请求提供（SDK `Request.Password`；CLI `convert --password` / `--password-file`（`-` 读 stdin）/ `LO_PASSWORD` 环境变量，优先级依次递减；`batch --passwords` / `--password-file` 按 FILE 顺序一一对应），SDK 只把它作为 UNO `MediaDescriptor.Password` 传给 LO，**解密发生在 LO 进程内**：SDK 不保存、不缓存、不写日志、不回显到错误消息、不生成临时明文文件。
- 命令行 `--password` / `--passwords` 会进入 shell history 与进程参数列表（同主机用户可见）；生产环境优先用 `--password-file`（CLI **强制**权限 `0600`：mode & `077` 非零即 fail closed、报错并提示 `chmod 600`，不再仅作建议；用后清理）、`LO_PASSWORD` 或由应用从密钥管理系统注入。`-` 读 stdin 无文件权限，不适用该校验。URP 只绑 loopback，避免密码随网络外泄。
- 密码错误/缺失返回公共码 `DOCUMENT_LOAD_FAILED`（引擎内部 `ENCRYPTED_DOCUMENT`）；注入交互策略且观测到 `PASSWORD_REENTER` 时返回独立的 `WRONG_PASSWORD`。两类均为请求级失败，Worker 按 FR-08 保持可复用；若批量中大量任务密码错误，应检查上游密码映射而不是等待健康检查。
- M6 起支持程序化 `InteractionHandler`：SDK `WithInteractionHandler(...)` / `Request.InteractionHandler`（请求级优先），CLI `--interaction-policy=observe|abort|password` 与 `--interaction-log`。导出对象仅在单条 `Conn` 内可见、每任务独立 OID 且任务结束即 Unexport；headless 仍不弹窗、不等待人工输入。日志写入前脱敏，密码不落盘；`--interaction-log` 文件以 `0600` 创建，写入失败会在 stderr 告警并让命令以非零码退出。零策略注入时不导出对象，与未注入策略时的默认无头部署行为一致。
- 旧 Runtime 若不支持导出对象协商，会自动降级到有界 CFB 流名 / ODF manifest 兜底（不整体失败、不误判）；**不支持的旧版本区间未实测**，不得据此宣称兼容（见 [兼容性记录](compatibility.md)）。**状态注记（2026-12-11，AC-040 / R4 收口）**：24.x / 25.x 已被 A3 排除在 v1.0 支持矩阵外，不承诺导出对象协商，也不承诺降级兜底可用；支持的 26.8.x / 26.2.x 上降级路径已实测可用。

## 5. 责任划分（PRD §5.2）

| 层 | 负责 |
| --- | --- |
| SDK | 目录白名单、输入/输出大小上限（含导出看门狗）、临时目录权限、配额背压、超时与错误分类、`Metrics()` 与结构化日志；Standalone 模式另负责自有 LO 进程的启动/重启/回收 |
| 部署侧 | Remote Runtime 启动/重启、端口与网络隔离、容器/OS 级内存与 CPU 限制、磁盘容量、字体集、日志采集与告警、外部编排的 kill-restart |

LibreOffice 是复杂解析引擎；处理外部上传文档时**必须**配合容器/OS 级资源隔离。流式与 spill 路径同样受白名单、大小上限与配额约束，不得被当作绕过限制的旁路。

## 6. 可观测性与日志

`WithLogger(*slog.Logger)` 注入，关键字段含 `op` / `source` / `destination` / `filter` / `duration` / `error_code` / `task_status`（任务终态：`unknown`/`succeeded`/`failed`/`canceled`）；记录加载/导出/关闭阶段耗时（也可从 `Result` 的 `LoadDuration`/`ExportDuration` 取）。Standalone 的进程监管事件（重启失败/次数耗尽）同样走注入的 logger；底层 URP 包不直接打印日志。建议对以下事件设告警（按根包 22 个公共错误码匹配）：

- `WORKER_UNHEALTHY`（无可用 Worker / 重连耗尽 / 清理失败）、`UNO_CONNECT_FAILED` / `TRANSPORT_DIAL_FAILED` / `UNO_PROTOCOL_ERROR` 持续出现；
- `task_status=unknown` 或 `Metrics().TasksUnknown` 增长（导出派发点之后效果未确认，是 `TasksFailed` 的子集）：**先检查目标路径再决定是否重试，不要盲目重试**；
- `Metrics().TempFilesLive` 长期非零、`BackpressureNs` 快速增长（`Metrics()` 在 `Close` 后仍可读，便于报告最终资源占用）；
- `Capabilities()` 报错（能力探测失败不降级）或 Runtime 版本偏离矩阵。

`loctl serve --workers 2` 启动两个本地实例，默认使用一个。Remote 按端点数确定 Worker 数。服务仅绑定回环 IP，默认 `127.0.0.1:8080`。输入和输出各限 64 MiB。

N 个 Worker 可同时执行 N 项转换，SDK 另允许 N 项排队。HTTP 层最多保留 3N 个在途转换请求，包含等待客户端下载的响应，用于限制慢下载占用的内存。任一容量用尽时返回 429。`/healthz` 和 `/metrics` 独立于转换请求上限。

转换任务超时返回 `504 CONVERSION_TIMEOUT`。服务关闭导致转换取消时，仍在线的客户端收到 `503 CONVERSION_CANCELED`。两种情况下服务都会中断剩余上传并关闭该连接。

以下 OpenTelemetry Collector 配置使用 Prometheus receiver 采集 `/metrics`，再通过 OTLP/HTTP 转发。

```yaml
receivers:
  prometheus:
    config:
      scrape_configs:
        - job_name: loctl
          static_configs:
            - targets: [127.0.0.1:8080]
exporters:
  otlp_http:
    endpoint: https://telemetry.example.net:4318
service:
  pipelines:
    metrics:
      receivers: [prometheus]
      exporters: [otlp_http]
```

将 Collector 配置为与 HTTP 服务共用 loopback 的运行环境。指标仅包含聚合计数与 gauge。文档名、端点地址和回调凭证均不作为标签。

## 7. 升级与兼容

- 版本矩阵、1000 次稳定性与已知边界见 [兼容性记录](compatibility.md)。当前 CI 硬门禁覆盖 26.8.3.1 与 26.2.7.3，安装包校验与版本实测见兼容性记录 §1.4。此前 26.2.7.2 的完整实测范围（CI Ubuntu 26.04 x86_64 的矩阵、集成、冒烟与破坏性用例，本机 macOS arm64 的长稳、基准、破坏性用例与首发扩展/并发复测）见[兼容性记录](compatibility.md) §1.2、§2、§3、§7、§8。
- 能力以运行时探测为准，不按版本号做业务分支；升级 LO 后先跑 `LO_TEST_ENDPOINT=... go test ./internal/engine -run TestVersionMatrix -v` 复验六步矩阵。
- 跨版本质量口径：只比较 PDF 签名/页数/大小/耗时，**不比较二进制**；渲染类指标须固定同一机器与字体集。
- 26.2 分支已于 2026-11-30 上游 EOL，当前暂保留 26.2.x 门禁维持双版本回归，待 27.2.0 正式发布后按 A3 切换为 `27.2.x + 26.8.x`，详见兼容性记录 §1.3。

## 8. 故障处置速查

| 现象 | 排查 |
| --- | --- |
| `New()` 报连接错误 | Runtime 未启动 / 端口不符 / Profile 被占用；检查 `--accept` 与 `Config.Remote.Endpoints`（CLI `--endpoint` / `LO_ENDPOINT`） |
| 首轮正常、随后 `WORKER_UNHEALTHY` | LO 崩溃或残留文档；查看探针结论，Remote 必要时 kill-restart，Standalone 检查重启次数是否耗尽 |
| 日志出现 `standalone: restart limit reached`（`restart limit`）并伴随 `WORKER_UNHEALTHY` | Standalone 意外退出累计重启尝试达 `RestartLimit`，监督已退出且不再拉起该进程（RSS 单次失败不再打此日志，见下一行）。查看 Worker 目录 `logs/soffice.log`、端口占用/Profile 锁、二进制权限与磁盘空间；环境恢复后需重启 SDK 实例重建 Worker |
| 日志出现 `standalone: restart attempt failed`（前缀，完整消息为 `... failed to start worker` 或 `... failed, restarted worker not ready`）后伴随 `standalone: RSS restart failed` 或 `pool: worker removed after recovery failure` 与 `WORKER_UNHEALTHY` | Standalone RSS 单次恢复的唯一一次重启尝试失败（RSS 单事件不重试，立即退出监督）。非 RSS 意外退出重试时也会出现同前缀日志，但会在 `RestartLimit` 预算内继续退避重试，直至成功或出现 `restart limit reached`；仅按此前缀匹配不能断定是 RSS 失败。原因排查同上；正常 RSS 成功路径仅耗时约数秒，不做多轮预算叠加 |
| `DOCUMENT_LOAD_FAILED`（加密证据） | 加密文档缺/错密码；无 `InteractionHandler`，SDK 不提供交互式密码输入 |
| `DOCUMENT_LOAD_FAILED` / `DOCUMENT_EXPORT_FAILED` 但文件看起来正常 | headless 空引用（损坏/格式不识别）；M4 实测垃圾字节反会被文本回退成功导入 |
| 任务长期挂起 | 检查 `TempFileQuota` 是否小于工作集（含导出增量）、三层超时设置、`ctx` 是否被取消 |
| `CONVERSION_TIMEOUT` 后 Worker 不再接单 | 设计使然：一律摘除，由健康检查仲裁；重连探针要求干净 Runtime |
