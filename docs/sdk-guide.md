# SDK 开发指南

> 适用 v1.0；公共 API 形状以根包 `loconvert`（仓库根目录 `*.go`）源码为准，转换引擎在 `internal/engine`。入门示例见 [README](../README.md)，结构与协议见 [架构](architecture.md) / [URP 协议](protocol.md)。

## 1. 创建与关闭

公共 SDK 是根包 `loconvert`（`import loconvert "github.com/chaunsin/go-libreoffice-convert"`）。`New` 校验配置 → 启动所选 Runtime → 经 Runtime 的 Transport 连接引擎 → 捕获 LibreOffice 版本与首次能力快照（探测失败**明确报错**，AC-023）。`Close` 幂等：Standalone 只关闭自有进程，Remote 只关闭连接。

`New(opts...)` 以 `context.Background()` 启动，不可取消；需要约束或取消启动过程（Runtime 启动、逐端点拨号、首次能力探测）时用 `NewWithContext(ctx, opts...)`：`ctx` 取消或到期即释放已获取的资源并返回错误（公共码分别为 `CONVERSION_CANCELED` / `CONVERSION_TIMEOUT`，启动期 SSH/配置哨兵保留 `SSH_AUTH_FAILED`/`SSH_HOST_KEY_INVALID`/`SSH_FORWARD_FAILED`/`INVALID_CONFIG` 专属码；其余未特判的启动期失败兜底码按模式区分：`ModeStandalone` 归 `PROCESS_START_FAILED`，`ModeRemote` 归 `UNO_CONNECT_FAILED`。`TRANSPORT_DIAL_FAILED` 仅在转换期非传输哨兵的网络拨号 `OpError` 失败产生）。两者其余行为一致。

```go
// Standalone：SDK 发现/启动/管理本机 LibreOffice（仅 loopback、仅自有进程）
c, err := loconvert.New(loconvert.WithConfig(loconvert.Config{
    Mode: loconvert.ModeStandalone,
    Standalone: loconvert.StandaloneConfig{
        WorkerCount: 2,
        // Executable 留空时依次按 LO_EXECUTABLE → SOFFICE → PATH → 系统默认目录探测 soffice（仅 Standalone）
    },
    Pool:    loconvert.PoolConfig{MaxWorkers: 2, QueueSize: 64},
    Timeout: loconvert.TimeoutConfig{TaskTimeout: 90 * time.Second},
}))
if err != nil { /* 配置/启动/连接/能力探测失败 */ }
defer func() { _ = c.Close() }()
```

```go
// Remote：经 SSH 隧道连接部署侧单独启动的 LibreOffice
c, err := loconvert.New(loconvert.WithConfig(loconvert.Config{
    Mode: loconvert.ModeRemote,
    Remote: loconvert.RemoteConfig{
        Endpoints: []loconvert.Endpoint{{ID: "lo-1", Address: "127.0.0.1:2002"}},
        SSH: transport.SSHConfig{
            Address: "bastion.example.com:22", User: "convert",
            PrivateKeyPath: "/home/convert/.ssh/id_ed25519",
            KnownHostsPath: "/home/convert/.ssh/known_hosts",
        },
    },
}))
```

`ModeRemote` 的每个 `Endpoint` 包含 `ID`、`Address`、`Transport` 和 `Metadata`。SDK 优先采用端点的 `Transport`，其次按 `pipe://NAME` 连接本机 UNO 管道，其余端点使用 Remote 级 SSH 或自定义 `Transport`。这两种默认传输互斥。使用 SSH 时，`Address` 应填写 SSH 服务器可达的 `host:port`。Worker 池默认限制单次拨号为 15 秒。

## 2. 配置（根包 `options.go`）

`Config` 字段（用 `WithConfig` 整体设置，或用 `WithLogger` / `WithInteractionHandler` 注入；`WithConfig` 会保留通过后两者注入的值）：

| 字段 | 说明 |
| --- | --- |
| `Mode` | `ModeStandalone` / `ModeRemote` |
| `Standalone` | `StandaloneConfig` 的 `Executable`/`WorkerCount`/`RuntimeDir`/`ProfileDir`/`StartupTimeout`/`ShutdownTimeout`/`RestartLimit`/`RestartBackoff`/`Metadata` |
| `Remote` | `RemoteConfig` 的 `Endpoints`/`SSH`/`Transport`，跨主机可选 `SharedPaths` 或 `TransferFiles` |
| `Pool` | `PoolConfig` 的 `MaxWorkers`/`QueueSize`/`MaxTasksPerWorker`/`MaxWorkerLifetime`/`MaxMemoryBytes` |
| `Timeout` | `TimeoutConfig`：`TaskTimeout`（每任务上限，与调用方 `ctx` 取最严格） |
| `Limits` | `Limits`（纯值别名）：`MaxInputSize`/`MaxOutputSize`/`AllowedDirs`，安全上限（FR-12 / AC-018） |
| `Stream` | `StreamConfig`（根包自有）：`BufferSize`/`SpillThreshold`/`MaxTempFileSize`/`TempFileQuota`/`Prefetch`/`TempDir`/`ExportWatchInterval`，staging 与背压（FR-19 / FR-20） |
| `Health` | `HealthConfig`（根包自有）：`Interval`/`Timeout`/`Failures`，FR-08 健康仲裁节奏 |
| `Reconnect` | `ReconnectPolicy`（根包自有）：`MaxAttempts`/`InitialInterval`/`BackoffFactor`/`MaxInterval`/`TotalWindow`，FR-09 重连退避 |
| `Retry` | `RetryPolicy.MaxAttempts` 为每项额外尝试次数，0–3，默认 0。触发条件见 §3.2 |
| `CapabilityRefreshInterval` | 周期刷新能力快照的时间间隔，默认 0 关闭。失败时保留上次有效快照 |

`StandaloneConfig.RestartLimit`（默认 3）和 `RestartBackoff`（默认 1s）约束 Standalone Worker 意外退出后的监督重启：每次重启尝试前先等 `RestartBackoff`（可被 `Close` 打断，首次尝试前同样先等），单次 `startProcess` 失败或 `waitReady` 在 `StartupTimeout` 内未就绪只消耗 1 次累计尝试额度并继续退避重试（`waitReady` 未就绪的新启动进程先 `stop` 清理）；`RestartLimit` 是累计尝试上限，成功恢复后不清零（0 不表示禁用，≤0 归一化为 3），耗尽后打 `standalone: restart limit reached` 错误日志并退出监督，该 Worker 进程此后不再重启。计划内 RSS 回收不占用也不检查 `RestartLimit` 累计额度，且单次 RSS 恢复事件只做 1 次重启尝试（避免多轮重试把单次回收墙钟拉长到数分钟），并响应回收 action `ctx` 的取消立即中止退避与 `waitReady`（`process.stop` 执行期间不可中断的物理边界除外），最终失败或取消后监督同样退出。此外，Standalone 的非 RSS 重连（意外断连、健康检查失败、连接级回收）会先等托管进程监督拉起并就绪（进程本已就绪则立即返回），随后才开始计 `Reconnect` 的 `MaxAttempts`（含首次立即拨号在内的总 dial 次数）与 `TotalWindow`；进入循环后每次后续拨号前也会复查一次进程就绪（存活则立即返回、不改变退避节奏；进程二次退出则等监督拉起），循环内复查不延长 `TotalWindow` 截止时间，复查耗完窗口剩余时间或发现监督已永久停止即按耗尽置 `removed`，`Pool.Close` 取消则静默结束不误标。Remote 不等进程就绪，立即计时。`PoolConfig.MaxWorkers` 的上限为本地进程数或远端端点数，0 取该上限。`QueueSize` 为 0 时使用默认队列长度 1024。`MaxTasksPerWorker`、`MaxWorkerLifetime` 和 Standalone 专用的 `MaxMemoryBytes` 为可选回收阈值，0 关闭。

`ModeRemote` 要求至少一个端点，每个端点都须提供非空地址和可用的传输方式。`SharedPaths` 按最长匹配的本地绝对目录映射到远端挂载根。`TransferFiles` 要求所有端点走配置的 SSH 隧道，与 `SharedPaths` 互斥。

`Limits`/`Stream`/`Health`/`Reconnect` 的零值保持引擎默认；对应的 `With*` 选项（与 `WithConfig`/`WithLogger` 并列）：

| Option | 默认 | 作用 |
| --- | --- | --- |
| `WithLimits(maxInput, maxOutput, allowedDirs...)` | 输入不限；输出 **512MiB**；白名单关闭 | 安全上限。`maxInput=0` 不限；**`maxOutput=0` 显式关闭输出上限**（未调用 `WithLimits` 的零值 Config 保持 512MiB 默认）；白名单目录须非空 |
| `WithStreamBufferSize(n)` | 64 KiB | staging/复制块大小（根包校验 ≤ 8 MiB） |
| `WithSpillThreshold(n)` | 8 MiB | L2/L3 分类阈值（须 ≥ 生效块大小） |
| `WithMaxTempFileSize(n)` | 256 MiB | 单个 staging 文件上限 |
| `WithTempFileQuota(n)` | 1 GiB | 全局 staging 字节配额（含导出临时文件计费）、背压触发点 |
| `WithStreamPrefetch(n)` | 2 | 在执行并发度之外允许预取的请求数，零值使用默认值。预取数和 Worker 数之和须能用 `int` 表示 |
| `WithTempDir(path)` | 自动创建 0700 子目录 | 私有 staging 目录（指定时须存在、可写、权限 0700） |
| `WithExportWatchInterval(d)` | 100ms | 导出看门狗初始轮询间隔（≥1ms；稳定后指数退避至 1s，B7） |
| `WithHealthCheck(interval, timeout, failures)` | 10s / 5s / 3 次 | 健康仲裁节奏（零值字段各自取默认） |
| `WithReconnectPolicy(p)` | 3 次 / 200ms / ×2 / 5s / 30s | 重连退避（非零值时 `MaxAttempts≥1`、间隔为正、`BackoffFactor` 为不小于 1 的有限数、`MaxInterval≥InitialInterval`、`TotalWindow>0`） |
| `WithTaskTimeout(d)` | 90s | 每任务 L3 期限，与 `ctx`、`Request.Timeout` 取最严格 |
| `WithInteractionHandler(h)` | nil（不导出处理器） | 进程级默认交互策略（`InteractionHandler`）；请求级 `Request.InteractionHandler` 可覆盖。未注入时保持 v1.0 无头语义（AC-036） |

配置校验在 `New` 阶段完成，非法配置返回 `INVALID_CONFIG`（AC-013），不推迟到首个任务；`Standalone` 的 `StartupTimeout`/`ShutdownTimeout`/`RestartLimit`/`RestartBackoff` 为 ≤0 时按默认值归一化（30s / 10s / 3 / 1s），其余零值调优字段按引擎默认处理。流式调优的完整语义见 [流式与缓冲策略](streaming.md)。

健康检查默认 10s / 5s / 连续 3 次失败：空闲（`idle`）Worker 在少于 `Health.Failures` 次探针失败前仍保持可租，第 `Failures` 次（默认 3）连续失败才转重连，因此空闲进程崩溃存在「假 idle」窗口；窗口内租到旧连接而失败的任务会以不可复用错误触发 `Drain` 加速下一次失败探针转入重连。对切换时延敏感可调小 `Health.Interval`（如 1–2s）或 `Health.Failures`（如 1–2），代价是短暂探活抖动更易触发连接重建（对 Remote 同样生效）。完整时延上界、公开错误码与取舍见[部署契约 §4](deployment.md#空闲进程崩溃的假-idle-窗口)。

**性能**：同一连接上对同一内容类的重复转换会在 UNO 会话内缓存运行时文档服务名列表，后续同类任务无需每任务再发起服务名查询；该行为自动生效、无需配置，且不影响 Filter 解析（见 [决策 §6.25](decisions-and-open-questions.md)）。

## 3. Request / Result

`Request`（design.md §8.6）：输入是本地路径（`InputPath`）**或**字节流（`SourceReader`），输出是本地路径（`OutputPath`）**或**字节流（`DestinationWriter`），两组各自**恰好二选一**，同时设置或同时为空都在 `Convert` 校验阶段拒绝（`INVALID_CONFIG`）。

| 字段 | 说明 |
| --- | --- |
| `InputPath` / `OutputPath` | 本地路径。默认由 LO 经 `file://` 读写，开启 `Remote.TransferFiles` 时由客户端读写 |
| `SourceReader` | `io.Reader` 字节流输入。默认先暂存到私有目录，读取完成后交 LO 加载 |
| `DestinationWriter` | `io.Writer` 字节流输出。SDK 在文档关闭且输出校验通过后写入，每次最多 `Stream.BufferSize` 字节 |
| `DirectStream` | 转换或预览时同时提供上述两个流，设为 `true` 后经 UNO 回调传输，完整输入和输出在内存缓冲。大小限制见[流式处理](streaming.md) |
| `InputFormat` | 仅信息性；引擎自动探测输入类型 |
| `OutputFormat` | 目标格式，`.PDF` / ` PDF ` / `pdf` 等价；参与能力表匹配，显式给出时同时作为输出魔数签名校验 key。目标格式优先级为 `FilterName` > `OutputFormat` > `OutputPath` 文件扩展名：`FilterName` 为空时，`OutputPath` 带文件扩展名（如 `out.pdf`、`out.docx`）可省略 `OutputFormat`，由后缀推断并回填 `Result.OutputFormat`；两者同时给出且归一化后不一致（如 `pdf` vs `.docx`，或 `jpg` vs `.jpeg` 这类别名组合）返回 `INVALID_CONFIG`；`OutputPath` 无文件扩展名（含 `.hidden` 这类点文件、`out.` 尾点）或使用 `DestinationWriter` 流模式时，必须至少给出 `OutputFormat` 或 `FilterName` 之一，否则返回 `INVALID_CONFIG` |
| `Password` | 加密文档密码（`string`），作为 `MediaDescriptor.Password` 传给 LO；**解密在 LO 进程内完成**，SDK 不接触明文/密钥、不落盘/缓存/记录日志 |
| `FilterName` | 显式内部 FilterName（`string`，优先级最高，覆盖格式匹配；非空时不从 `OutputPath` 推断 `OutputFormat`、不校验后缀一致性，单独指定即可） |
| `Timeout` | 每任务期限（`time.Duration`，L2；负值在校验阶段以 `INVALID_CONFIG` 拒绝） |
| `ReadOnly` | 只读加载（`*bool`，默认 `true`，与 `loctl` CLI 及 `design.md §14.1` 一致，避免 LO 在源文件旁生成锁文件）；传 `new(false)` 或 `Ptr(false)` 以可写方式加载 |
| `Overwrite` | 是否允许替换已存在的目标路径（`*bool`，默认 `true`）；为 `false` 时若 path 模式的目标已存在则拒绝替换（`INVALID_CONFIG`）。`DestinationWriter` 模式没有目标路径，该字段不适用 |
| `InteractionHandler` | 每任务交互策略，覆盖 `WithInteractionHandler` 进程级默认 |
| `FilterData` | 过滤器级导出参数 `map[string]any`（编码为 `storeToURL` 的嵌套 `FilterData` `sequence<PropertyValue>`；空白键与非法标量类型在根校验阶段即以 `INVALID_CONFIG` 拒绝） |
| `LoadOptions` | 开放式顶层加载 `MediaDescriptor` 属性 `map[string]any`；引擎安全固定键（`Hidden`/`MacroExecutionMode`/`OpenFlags`/`UpdateDocMode`）、强类型字段专有键（`InputStream`/`InteractionHandler`/`Password`/`ReadOnly`/`Stream`）及源 URL/结构化加密保留键（`EncryptionData`/`FileName`/`URL`）会被拒绝 |
| `StoreOptions` | 开放式顶层导出 `MediaDescriptor` 属性 `map[string]any`（如 `FilterOptions`、`SelectionOnly`、`NoThumbnail`）；强类型字段专有键（`FilterData`/`FilterName`/`OutputStream`/`Overwrite`/`Stream`）及破坏暂存输出/校验/输出加密/交互契约的保留键（`AsTemplate`/`CopyStreamIfPossible`/`DocumentOpenPassword`/`EncryptFile`/`EncryptionData`/`ExportDirectory`/`FileName`/`InputStream`/`InteractionHandler`/`ModifyPasswordInfo`/`Password`/`PasswordToModify`/`SaveACopy`/`SaveTo`/`StreamForOutput`/`Unpacked`/`URL`）会被拒绝 |

> 格式校验补充说明：冲突比较是规范化字符串**严格相等**，所以别名差异（`jpeg` vs `.jpg`）或把内部 Type 名当 `OutputFormat`（如 `writer_OOXML` 配 `out.docx`）也会判为冲突——这类场景请省略 `OutputFormat` 由后缀推断，或直接指定 `FilterName`。`FilterName` 单独指定且省略 `OutputFormat` 时，`Result.OutputFormat` 为空；若同时显式传了 `FilterName` 与 `OutputFormat`，魔数签名 key 仍取显式 `OutputFormat`（既有 `formatKey` 行为）。`Preview` 强制 PDF 导出，路径模式的 `OutputPath` 后缀须为 `.pdf` 或留空，否则报 `INVALID_CONFIG`（`loctl preview` 在启动 LibreOffice 前做同样预检）。

`Result`：`InputPath/OutputPath/InputFormat/OutputFormat`、`FilterName`（引擎实际解析使用的内部过滤器）、`Size`、`Duration`（端到端墙钟）、`LoadDuration`/`ExportDuration`（加载/导出阶段耗时，FR-06 基准用）、`OutputValidated`（静态签名表是否校验了输出；未注册格式降级为存在+非空并标 false，A10）、`WorkerID`、`LibreOfficeVersion`、`Err`（批量/流式/迭代器的单项失败，nil 即成功）、`Status`（终态 `TaskStatus`，见 §3.2）。`Convert` 同时把失败作为第二个返回值。

### 3.1 按文档类型的个性化参数

LibreOffice 不同过滤器接受不同导出/加载参数。SDK 采用**动态 map 底座 + 类型化助手**（不用泛型）：

- `Request.FilterData`：name→value，Go 值类型选择 UNO 类型（`string`→string、`int32`/`int`→long、`int64`→hyper、`bool`→boolean、`float32`→float、`float64`→double 等），必须与过滤器声明一致；nil 保持过滤器默认。
- `Request.LoadOptions`：加载阶段的顶层 `MediaDescriptor` 属性（见上表保留键边界）。
- `Request.StoreOptions`：导出阶段（`storeToURL`）的顶层 `MediaDescriptor` 属性（例如文本/CSV/HTML 过滤器的 `FilterOptions`、表格/演示的 `SelectionOnly`、`NoThumbnail` 等；保留键见上表）。
- `loconvert.PDFExportOptions`：常见 PDF 导出的类型化、可选字段助手，只渲染非 nil 字段：

```go
req := &loconvert.Request{
    InputPath: "report.docx", OutputPath: "report.pdf", // OutputFormat 省略时从 .pdf 推断
    FilterData: loconvert.PDFExportOptions{
        PageRange:       loconvert.Ptr("1-3"),
        Quality:         loconvert.Ptr(int32(90)),
        ExportBookmarks: loconvert.Ptr(true),
    }.FilterData(),
}
```

`PDFExportOptions` 覆盖 `PageRange`/`Quality`/`MaxImageResolution`/`ExportBookmarks`/`ExportNotesPages`/`UseTaggedPDF`/`ExportFormFields`/`PDFUACompliance`/`ReduceImageResolution`/`SinglePageSheets`/`IsSkipEmptyPages`/`ExportPlaceholders`（依据 `filter/source/pdf/pdfexport.cxx`，references commit `34554daa75201720d66f503661ab6a6ea558eb73`）。其它过滤器直接设 `FilterData`，顶层导出属性设 `StoreOptions`。根包在 `toConverterRequest` 阶段对三个 map 执行 `maps.Clone` 并前置校验，非法键/值在进入引擎前即返回 `INVALID_CONFIG`。CLI 对应 `--filter-data JSON` / `--load-options JSON` / `--store-options JSON`（JSON 数字按范围映射为 long/hyper/double）。

`FilterData` 和 `StoreOptions` 分开不是 SDK 发明的分类，而是 LibreOffice 自己的历史包袱：CSV、TXT 这类老过滤器从顶层 `FilterOptions` 字符串读参数，PDF 和图形过滤器从 `FilterData`（`sequence<PropertyValue>`）读。官方说明见 [Filter Options](https://wiki.documentfoundation.org/Documentation/DevGuide/OfficeDev/Filter_Options) 和 [MediaDescriptor](https://api.libreoffice.org/docs/idl/ref/servicecom_1_1sun_1_1star_1_1document_1_1MediaDescriptor.html)；常见格式的键名和取值可查 [PDF](https://help.libreoffice.org/latest/zh-CN/text/shared/guide/pdf_params.html)、[CSV](https://help.libreoffice.org/latest/zh-CN/text/shared/guide/csv_params.html)、[图形导出](https://help.libreoffice.org/latest/zh-CN/text/shared/guide/graphic_export_params.html) 参数页。SDK 照原样暴露这两层，不替调用方猜参数该放哪儿——猜错时 LibreOffice 通常静默忽略。

### 3.2 任务终态 `Result.Status`（design.md §11.3，D19）

`TaskStatus` 的四个终态为 `TaskUnknown`（零值）、`TaskSucceeded`、`TaskFailed`、`TaskCanceled`。`String()` 分别返回 `"unknown"`、`"succeeded"`、`"failed"`、`"canceled"`，非法值返回 `"unknown"`。`Err == nil` 必为 `TaskSucceeded`。

开启 `Config.Retry` 后，只有使用文件路径的任务在租到 Worker 后、首次派发前确认连接已中断，且有另一个空闲 Worker 时才重试。所有尝试共用同一截止时间与执行槽位。`Metrics().TaskRetries` 统计额外尝试总数，`TasksRetried` 统计发生重试的任务数。使用 Reader、Writer 或 SSH 文件传输的任务只尝试一次。

`TaskUnknown` 的判定口径（引擎 `(*Error).taskStatus`）：**`storeToURL` 即将派发**（标志在调用前置位；连接已断导致请求未发出即失败也计入，方向偏保守），在 `export`/`close`/`finalize` 阶段发生超时/连接/协议/清理失败（引擎 `CodeTimeout`/`CodeConnection`/`CodeProtocol`/`CodeCleanupFailed`）→ Unknown，**优先级高于 Canceled/Failed**（即使 `ctx` 取消，远端导出也可能已生效）；派发前失败 → Failed/Canceled；`context.Canceled` → Canceled；其余（IO、输出校验失败等确定性失败）→ Failed。

**Unknown 处置建议**：Unknown 表示远端效果无法确认——输出文件可能已生成或部分生成。其中 `finalize` 阶段的 Unknown 是**本地目标写入不确定**（远端导出已成功确认，输出文件已生成并通过校验；不确定来源是 `ctx` 取消及 `DestinationWriter` 返回的连接类错误）。**调用方不应盲目重试**，应先检查目标路径（存在性/大小/签名）再决定后续动作。引擎对不确定失败仍按 FR-08 排空/回收 Worker，交健康检查仲裁。`Metrics().TasksUnknown` 统计这类任务，是 `TasksFailed` 的**子集**（不确定结果仍计为失败，既有计数语义不变）。

### 3.3 交互策略（`InteractionHandler`，M6）

通过 `WithInteractionHandler(h)`（进程级默认）或 `Request.InteractionHandler`（每任务覆盖）注入程序化交互策略后，SDK 会在加载阶段导出 `XInteractionHandler` 接收 LibreOffice 的反向回调（不阻塞弹窗）：

- `InteractionHandler`：`Handle(ctx context.Context, ev InteractionEvent) InteractionResponse`（可用 `InteractionHandlerFunc` 适配函数）；回调耗时计入任务期限，禁止无限阻塞。
- `InteractionEvent` 携带 `Type`、`Document`、`Mode`、`Continuations`。认证和证书事件可提供 `Host`，证书校验结果见 `CertificateValidity` 位掩码，重名事件提供 `ClashingName`。
- `InteractionResponse.Choice` 零值表示交由默认策略中止。`InteractionPassword` 使用 `Password`，`InteractionAuthenticate` 使用 `Username` 和 `Password`。策略可显式选择 `InteractionApprove`、`InteractionDisapprove`、`InteractionAbort` 或 `InteractionRetry`。`Overwrite=false` 时引擎直接拒绝重名覆盖请求。
- 网络认证时，`InteractionRetry` 选择 LibreOffice 提供的重试操作。对端未提供该操作时回退到中止或拒绝。仅 `InteractionAuthenticate` 会提交网络凭据。
- 三个内置策略（`interaction.go`）：
  - `AbortAllInteractionHandler`：一律返回 `InteractionAbort`（与未注入时的 v1.0 无头语义一致）。
  - `ObserveInteractionHandler`（`NewObserveInteractionHandler()`，并发安全的 `Events()`）：记录所有脱敏事件并一律 abort，用于诊断（对应 CLI `--interaction-policy=observe`）。
  - `PasswordAwareInteractionHandler`（`NewPasswordAwareInteractionHandler(password)`）：对密码家族事件回复密码；当 `Mode == "PASSWORD_REENTER"` 时中止并返回 `WRONG_PASSWORD`，其余一律 abort（对应 CLI `--interaction-policy=password`）。

可运行的 `interaction` 场景通过 `Request.InteractionHandler` 为单次转换注入自定义回调，演示首次密码应答与密码被拒后的处理。所需环境见[示例指南](../examples/README.md#自定义交互策略)。

## 4. API 一览

| 方法 | 语义 |
| --- | --- |
| `Convert(ctx, *Request) (*Result, error)` | 单任务完整生命周期 |
| `Preview(ctx, *Request) (*Result, error)` | 导出首页 PDF，沿用请求的输入、输出和加载选项 |
| `ExtractText(ctx, *Request) ([]TextSection, error)` | 只读加载，按文档顺序返回文本，详见 §11 |
| `WritePrometheus(io.Writer) error` | 写入一次聚合指标快照。写入不完整且 Writer 未报错时返回 `io.ErrShortWrite` |
| `ConvertBatch(ctx, []*Request) ([]*Result, error)` | 等长同序，单项失败在 `Result.Err`；整体 `error` 仅表整体不可用（全部 `SDK_CLOSED`/`WORKER_UNHEALTHY`）。`ctx` 取消停止派发，未派发项带 `ctx` 错误；已派发任务脱离批次取消，但仍受调用方 Deadline 约束（取调用方 Deadline / `Request.Timeout` / `Timeout.TaskTimeout` 最严者） |
| `ConvertStream(ctx, <-chan *Request) <-chan *Result` | 逐项产出、同序、背压、`ctx` 取消停止生产 goroutine；关闭输入 channel 结束流；**已关闭的 Converter 恰好发一条 `Result{Err: SDK_CLOSED}` 后关闭结果通道**（与 `ConvertBatch` 对齐）；根包校验失败的项保留原始根包错误 |
| `ConvertIter(ctx, iter.Seq[*Request]) iter.Seq2[*Result, error]` | 迭代器形式，break 即取消生产 |
| `HealthCheck(ctx) error` | 是否有健康 Worker 可达 |
| `Version() VersionInfo` | 连接时捕获的 LibreOffice 版本；RefreshCapabilities 成功后同步刷新（A7） |
| `Capabilities(ctx) (*Capabilities, error)` | 不可变能力快照视图（含 Filter 表与 `Platform` 字段） |
| `Runtime(ctx) (*RuntimeInfo, error)` | 已连接 Runtime 身份（FR-14）：`ProductName`/`Version`/`BuildID`/`Platform` |
| `RefreshCapabilities(ctx) error` | 显式重建所有未移除 Worker 的能力快照（FR-04；重连成功也会刷新），成功后同步刷新 `Version()` |
| `Metrics() Metrics` | 累计计数器 + 时点快照（AC-030），纯值、无 UNO 类型；**`Close` 后仍可读**；`TaskRetries`/`TasksRetried` 分别统计额外尝试总数与发生重试的任务数（§3.2）；`IOLeaks` 统计超过任务期限仍未返回的 `io.Reader`/`io.Writer` 回调（Go 无法强制终止这类 goroutine，故以计数 + 告警日志使其可观测）。新增时点维度：`QueueDepth`（仅单次 `Convert` 的有界准入队列）、`ActiveTasks`（全部入口的在飞任务数）、`WorkersIdle`/`WorkersBusy`/`WorkersUnhealthy`/`WorkersReconnecting`/`WorkersRemoved`/`Reconnects` 与逐 Worker 的 `Workers []loconvert.WorkerMetric`（endpoint/状态/已服务任务数/连接时间）、`ExportCount`/`ExportTotalNs`/`ExportMaxNs`（导出耗时分布） |
| `Close() error` | 幂等关闭引擎与 Runtime；首次关闭错误对后续所有调用返回（幂等且错误不丢失，A8） |

`Metrics` 的累计计数器与时点快照不保证同一瞬间的全局一致：各计数器为独立原子读，`Workers[]` 在池锁下拷贝。`Workers[]` 在无池的单元测试中为 nil。导出耗时统计包含成功与失败的导出尝试。

`RuntimeInfo`/`Metrics`/`WorkerMetric`/`Limits`/`Capabilities`/`FilterView` 都是根包的**纯值别名**（指向 `internal/engine` 的同名视图类型），不暴露 UNO 引用；`StreamConfig`/`HealthConfig`/`ReconnectPolicy` 是根包自有结构。`BuildID` 和 `Platform` 支持可信部署元数据，详见 §9。

批量示例：

```go
results, err := c.ConvertBatch(ctx, []*loconvert.Request{
    {InputPath: "a.docx", OutputPath: "a.pdf", OutputFormat: "pdf"},
    {InputPath: "b.xlsx", OutputPath: "b.pdf", OutputFormat: "pdf"},
})
if err != nil { /* 整体不可用 */ }
for _, r := range results {
    if r.Err != nil { /* 单项失败，不影响其他项 */ }
}
```

`ConvertStream` 按输入顺序交付结果。已接收但未交付的请求最多为 `MaxWorkers + Prefetch` 项，包括校验失败和等待前序结果的项。关闭输入通道可正常收尾，取消 `ctx` 可能丢弃尚未交付的结果。`ConvertIter` 是其 `iter.Seq2` 形式，`break` 取消剩余生产并释放 Worker/临时文件。

**批次取消与 Deadline 语义**：`ConvertBatch` 的 `ctx` 取消只停止**派发**——尚未派发的项标记为 `ctx` 错误，已派发的任务在派发时即与批次取消**解耦**（`context.WithoutCancel`），不会因批次取消而中止，而是收敛到自身 Deadline。该 Deadline 取**调用方剩余 Deadline**、`Request.Timeout`、`Timeout.TaskTimeout` 三者最严者：调用方 Deadline 在批次执行期间**仍然生效**，因此已派发任务不会超出调用方期限。`Timeout.TaskTimeout` 为零时使用默认 90s，且不能通过配置关闭。需要“取消即中止在途任务”的语义时，请改用 `ConvertStream`/`ConvertIter`（其 `ctx` 直接贯穿执行）。

**加密文档 / 多文件不同密码**：官方 `MediaDescriptor.idl:317-328` 的 `Password` 同时用于加载与存储，26.8.3.1 实测 ODF（zip + manifest `encryption-data`）与 OOXML（OLE2 加密包）都能用正确密码直接加载。SDK **不做应用层解密**（避免第三方加密库、破坏纯 Go 约束，也不产生临时明文文件）。每个 Request 经 `Request.Password` 独立携带密码，批量/流式天然支持混合明文/不同密码：

```go
results, err := c.ConvertBatch(ctx, []*loconvert.Request{
    {InputPath: "a.odt", OutputPath: "a.pdf", OutputFormat: "pdf", Password: "alpha"},
    {InputPath: "b.docx", OutputPath: "b.pdf", OutputFormat: "pdf", Password: "beta"},
    {InputPath: "plain.docx", OutputPath: "plain.pdf", OutputFormat: "pdf"},
})
// 单项密码错误 → 该项 Result.Err 为 DOCUMENT_LOAD_FAILED，其余正常完成
```

CLI 对应 `convert --password P` 与 `batch --passwords 'alpha,,beta'` / `--password-file F`（按 FILE 顺序一一对应，详见 [README](../README.md)）。`--password-file`（convert 与 batch 均适用）现在**强制校验文件权限**：mode & `077` 非零即 fail closed、报错退出（错误提示 `chmod 600`，D5），不再仅作建议；`-` 读 stdin 无文件权限，不适用。完整实测矩阵见 [决策文档](decisions-and-open-questions.md)（§6.10）。

## 5. 错误码

每个失败都是 `*loconvert.Error{Code, Op, WorkerID, Message, Cause}`，`Cause` 保留完整错误链供 `errors.Is`/`errors.As` 遍历。按类别匹配用 `errors.Is(err, &loconvert.Error{Code: loconvert.ErrXxx})`；`Code` 字符串是稳定契约（design.md §13，日志/CLI/测试都按它匹配）。

| Code | 常量 | 典型原因 |
| --- | --- | --- |
| `INVALID_CONFIG` | `ErrInvalidConfig` | 配置/路径/属性 map（`FilterData`/`LoadOptions`/`StoreOptions`）键值拒绝 |
| `LO_NOT_FOUND` | `ErrLibreOfficeNotFound` | Standalone 探测不到 soffice |
| `PROCESS_START_FAILED` | `ErrProcessStart` | Standalone 启动失败 |
| `PROCESS_EXITED` | `ErrProcessExit` | Standalone 启动的 LibreOffice 在监听端口就绪前退出。SDK 保留原始错误链。 |
| `TRANSPORT_DIAL_FAILED` | `ErrTransportDial` | TCP 拨号失败（仅限 `dial` 操作，避免将读/写断连误报为拨号失败） |
| `SSH_AUTH_FAILED` | `ErrSSHAuthentication` | SSH 公钥认证失败 |
| `SSH_HOST_KEY_INVALID` | `ErrSSHHostKey` | Host Key 校验失败 |
| `SSH_FORWARD_FAILED` | `ErrSSHForward` | SSH 端口转发被拒 |
| `UNO_CONNECT_FAILED` | `ErrUNOConnect` | UNO 握手/连接失败 |
| `UNO_PROTOCOL_ERROR` | `ErrUNOProtocol` | URP/UNO 解码或未知类型 |
| `QUEUE_FULL` | `ErrQueueFull` | 有界队列已满 |
| `CONVERSION_TIMEOUT` | `ErrTimeout` | `ctx`/`Request.Timeout`/`TaskTimeout` 任一到期 |
| `CONVERSION_CANCELED` | `ErrCanceled` | `ctx` 取消 |
| `UNSUPPORTED_FORMAT` | `ErrUnsupportedFormat` | 导出过滤器缺失或有歧义，或 `ExtractText` 加载的文档缺少支持的文本提取接口 |
| `DOCUMENT_LOAD_FAILED` | `ErrDocumentLoad` | 加载失败、加密文档缺密码、损坏文档 |
| `WRONG_PASSWORD` | `ErrWrongPassword` | 交互通道观测到 `PASSWORD_REENTER`（密码被拒绝）；仅注入交互策略时可区分，否则回落 `DOCUMENT_LOAD_FAILED` |
| `DOCUMENT_EXPORT_FAILED` | `ErrDocumentExport` | 导出/落盘失败 |
| `OUTPUT_INVALID` | `ErrOutputInvalid` | 输出签名校验失败 |
| `WORKER_UNHEALTHY` | `ErrWorkerUnhealthy` | 无可用 Worker / 重连耗尽 / 清理失败 |
| `EXECUTION_UNKNOWN` | `ErrExecutionUnknown` | 引擎无法分类的执行结果：`IO` 失败落在 load/export/finalize 之外的阶段（如 stage/acquire）。远端效果不确定看 `Result.Status == TaskUnknown`（§3.2），**不盲目重试** |
| `INTERNAL_ERROR` | `ErrInternal` | 兜底：非引擎错误 / 未识别的引擎内部码 |
| `SDK_CLOSED` | `ErrClosed` | `Close()` 后调用 |

引擎内部 `internal/engine.Error{Op, Code, Source, Err}` 用 16 个 `Code` / 15 个哨兵细分（`ENCRYPTED_DOCUMENT`/`WRONG_PASSWORD`/`IO`/`CONNECTION` 等，`INTERNAL` 为仅日志兜底、无业务哨兵），根包按固定优先级映射为上表 22 个公共码；`Op` 标识失败阶段（`stage/acquire/load/filter/export/close/validate/finalize/cleanup/reconnect/capabilities`）。`CodeIO` 在 `load` → `DOCUMENT_LOAD_FAILED`、`export`/`finalize` → `DOCUMENT_EXPORT_FAILED`，其余阶段 → `EXECUTION_UNKNOWN`；非引擎错误与未识别引擎码兜底为 `INTERNAL_ERROR`（Op 由调用方给出：config/validate/convert/batch/stream/capabilities/health/runtime/preview/extract）。映射实现见根包 `errors.go`。**CLI 与外部调用方只应匹配这 22 个公共码**，引擎内部码不是公共契约。

共享目录不存在时，`New` 返回 `INVALID_CONFIG`，同时可用 `errors.Is(err, os.ErrNotExist)` 检查文件系统原因。重连期间，等待中的任务可先因自身截止时间到期而失败。如果所有 Worker 先耗尽恢复预算，则返回 `WORKER_UNHEALTHY`，错误链保留最后的恢复失败。即使该原因含有 `context.DeadlineExceeded` 或 `context.Canceled`，也应按公共错误码判断本次任务的结果。Standalone 监督耗尽退出导致重连直接结束时，对应 Worker 会被置为 `removed`，最终向等待任务返回 `WORKER_UNHEALTHY`；而 Pool/Runtime 正常 `Close` 引起的恢复等待取消不算恢复失败，不会误标 `removed`，也不打印 worker removed 错误日志。

## 6. 超时（A9）

有效任务期限 = **调用方 `ctx` 剩余期限、`Request.Timeout`(L2)、`Timeout.TaskTimeout`(L3) 三者中最严格者**。超时任务一律摘除 Worker、不默认重试；摘除后由健康检查仲裁是否回池。密码/格式/IO/输出校验等请求级失败**立即回池保持可复用**（FR-08），不会让批量中的下一个任务等待健康检查周期。

## 7. 安全限制（FR-12 / AC-018）

- 引擎默认私有临时目录 `0700`、临时文件 `0600` 随机后缀；导出临时文件与目标同目录同 FS 以便原子替换。落盘前 `fsync` 临时文件、`rename` 后 `fsync` 父目录，降低崩溃时出现半写入目标的风险；Windows 无法以文件方式打开目录，部分 Unix 文件系统（NFS/FUSE/overlay/tmpfs）拒绝目录 `fsync`（`EINVAL`/`EOPNOTSUPP`），这些情况降级为仅文件层 `fsync`，不把已成功发布的输出报为失败。staging 基目录强制 `0700`（Standalone 的 RuntimeDir/ProfileDir 同样）。
- 目录白名单、输入/输出大小上限、staging 配额经根包 `WithLimits` / `StreamConfig` 配置（§2），由 `internal/engine` 执行；流式与 spill 路径同样受约束，不是绕过限制的旁路。白名单比较基于**规范化并解析符号链接后的绝对路径**，且文件系统操作使用操作前再解析的规范路径（防校验与操作之间的符号链接替换，TOCTOU）。
- `MaxOutputSize` 默认 **512MiB**（`WithLimits(..., 0, ...)` 显式关闭）：**导出看门狗**在 LO 写入过程中监控输出增长，超限提前中止导出，并把导出临时文件计入 staging 配额；校验阶段再次核对最终大小。
- 容器嗅探有硬上限：zip 条目 ≤ 10000、中央目录 ≤ 16MiB，防止恶意容器撑爆解析内存。
- URP 协议层加固（类型注册表深度/名长/条目上限、sequence 预分配收紧、写队列上限、pending TTL、dial 超时等）见 [URP 协议](protocol.md)。
- SSH 仅公钥认证 + `known_hosts` 校验，无 `InsecureIgnoreHostKey`、无口令认证、不记录私钥/口令/文档内容。
- **责任划分**：SDK 提供限制开关，部署侧负责容器/OS 级内存与网络隔离。

## 8. 测试

```sh
make check          # 单元测试无需 LibreOffice
LO_TEST_ENDPOINT=127.0.0.1:2002 go test ./internal/uno ./internal/engine -run 'TestM2|TestVersionMatrix|TestIntegration' -count=1
LO_TEST_ENDPOINT=127.0.0.1:2002 go test ./internal/engine -run TestStabilityConversions -v  # 1000 次
LO_TEST_ENDPOINT=127.0.0.1:2002 LO_TEST_ENDPOINTS=127.0.0.1:2008,127.0.0.1:2009 \
  LO_TEST_BENCH_N=50 go test ./internal/engine -run TestBenchChannels -v
```

环境变量：`LO_TEST_ENDPOINT`（scratch 实例）、`LO_TEST_ENDPOINTS`（双实例多 Worker）、`LO_TEST_SOFFICE`（respawn 与 Windows 冒烟用二进制）、`LO_TEST_STABILITY_N`（默认 1000）、`LO_TEST_BENCH_N`（默认 50）。根包端到端测试还使用 `LO_TEST_WINDOWS_SMOKE`、`LO_TEST_SSH_E2E`（配 `LO_TEST_SSH_ADDR`/`LO_TEST_SSH_USER`/`LO_TEST_SSH_KEY`/`LO_TEST_SSH_KNOWN_HOSTS`/`LO_TEST_REMOTE_ENDPOINT`；可选 `LO_TEST_SSH_ISOLATED_ENDPOINT`，设置时须同时设 `LO_TEST_SSH_ISOLATED_DIR`），完整契约见 [SPEC-006](spec/spec-006-v1.0-release-readiness.md)。`LO_TEST_SKIP_PROCESS=1` 可跳过需要构建 fake LO 的 Standalone 进程测试。

⚠️ `TestIntegrationReconnectLifecycle` 与 `TestStabilityMidFlightDisconnect` **会 kill 端口上的进程**，必须指向一次性 scratch 实例、最后单独运行。多个 Converter 的 pool 并存连同一 LO 实例时组件探针可能互相看到对方文档，测试需拉长 `HealthCheckInterval` 或用不同端口。

`TestIntegrationStandaloneCrashRecovery` 由 `LO_TEST_SOFFICE` 门控：本地 `make test`（未设置 `LO_TEST_SOFFICE`）会跳过，CI `lo-matrix` 作业会运行，用于验证默认 `RestartBackoff`/`Reconnect` 参数下 Standalone 进程崩溃后的自愈能力。

## 9. 已知限制

- 字节流 IO 默认使用文件通道。设置 `Request.DirectStream` 并同时提供 `SourceReader` 和 `DestinationWriter`，转换引擎通过 UNO 流回调传输输入和校验后的输出，内存缓冲受配置限制。LibreOffice 过滤器与 profile 有各自的临时目录行为。
- 加密/损坏文档的判定以**交互通道的三态证据**为主：注入 `InteractionHandler` 后，LO 通过 UNO `XInteractionHandler` 回调发起密码请求，SDK 可程序化应答；`PASSWORD_REENTER` 会精确区分 `WRONG_PASSWORD`。未注入策略时不导出 `XInteractionHandler`，退化到有界的 CFB 目录流名 / ODF manifest 兜底探测，保持默认无头兜底行为（AC-036）。旧版「损坏 `.doc` 因 OLE2 magic 被误判为加密」的限制已在 M6 修复（见 [M6 报告](reports/m6-interaction-report.md)）。
- 人工交互（弹窗/等待 stdin）仍不支持；交互策略是程序化的 UNO 回调应答。静态密码 `Request.Password` 与策略注入可共存；密码不进入日志、`InteractionEvent` 或错误文本。加密的 legacy `.doc`（Word 自有加密）不携带 `EncryptionInfo` 流，只能靠交互通道识别，CFB 兜底不覆盖它。
- 配置 `Standalone.Metadata` 或远端 `Endpoint.Metadata` 可提供经核验的 `BuildID` 和 `Platform`。`Result.LibreOfficeVersion` 使用 `WorkerID` 对应的任务快照和端点元数据。设定 `Config.CapabilityRefreshInterval` 启用周期刷新。刷新失败保留上一份快照，关闭时停止后台刷新。
- `PoolConfig.MaxMemoryBytes` 为 Standalone 自管 LibreOffice 进程树的 RSS 阈值。0 关闭。超过阈值后排空并重启。新进程就绪后开始重连，通过健康探针后再次派发。正常 Worker 在 RSS 采样期间暂停接单，健康探测仍按 `Health.Failures` 的连续失败次数判定。因故障摘除的 Worker 首次探测失败即重连。单次 RSS 恢复只尝试重启 1 次（不消耗 `RestartLimit` 累计次数），重连阶段仍从重启成功后才起算 `TotalWindow`：正常成功约 3~4s；默认参数下单事件墙钟理论上限约 `20s（旧进程 stop 上限） + 1s（backoff） + 30s（StartupTimeout） + 20s（候选进程 stop 上限）` ≈ 71s，常见僵死场景下两处 `stop` 均在优雅信号等待超时后由 SIGKILL 立即结束，典型约 `10+1+30+10 = 51s`；action `ctx` 取消（如 `Pool.Close`）会立即中止退避/`waitReady`。
- Windows Standalone 使用 Job Object 回收进程树。确认 UNO 连接的对端属于当前 Job 后才尝试优雅退出，其他情况由 Job Object 强制回收。输出先刷新文件数据，再执行同卷替换。Windows 的目录项持久性由文件系统决定。
- 26.2.7.2 已在 CI Ubuntu 26.04 x86_64 通过 FR-16 矩阵、加密文档、M6 双向回调、稳定性/基准小值冒烟与破坏性断链重连用例，并在本机 macOS arm64 补跑 1000 次长稳、三通道基准与两个破坏性用例。该分支已于 2026-11-30 上游 EOL，待 27.2.0 正式发布后按 A3 替换，详见 [兼容性记录](compatibility.md)。

## 10. 兼容性 / 发布

见 [兼容性记录](compatibility.md)、[发布流程](release.md)、[流式与缓冲策略](streaming.md)、[部署契约](deployment.md)。

## 11. 预览、文本提取和采集

`preview` 与 `extract` 支持 `~/` 路径。文件名以 `-` 开头时，可将 `--` 放在路径前。预览的输入和输出须指向不同文件。

`Converter.Preview` 使用现有输入、输出与加载配置导出第一页 PDF，并关闭 Calc 整页工作表和 Impress 附加备注页。其 CLI 对应 `loctl preview SOURCE PREVIEW.pdf`。

`Converter.ExtractText` 只需要输入。CLI `loctl extract SOURCE` 输出 `TextSection` 的 JSON 数组。Writer 每个正文段落返回一项，`Name` 为 `Body`，保留空段、段内手动换行和表格单元格中的段落。Calc 每张表返回一项，列用制表符、行用换行符分隔。Impress 每张幻灯片返回一项，按形状顺序读取组合中的文本。名称和文本合计最多 16 MiB，设定更小的 `MaxOutputSize` 时按较小值限制。

已关闭的 Converter 调用 `Preview` / `ExtractText` 优先返回 `SDK_CLOSED`，其 `Error.Op` 分别为 `preview` / `extract`。

`loctl serve` 默认启动一个本地 Worker，可用 `--workers N` 调整。服务仅监听 loopback，输入和输出各限 64 MiB。`POST /v1/convert?format=pdf` 的请求体为文档字节，`GET /healthz` 检查可用性，`GET /metrics` 返回 Prometheus 格式的聚合指标。排队和慢下载限制见[部署契约](deployment.md)。
