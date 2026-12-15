# 流式处理与缓冲策略（D5）

> 对应 FR-19 / FR-20、AC-027~AC-030；规格见 `docs/spec/spec-002` §7 与 `docs/spec/spec-004`。M4 历史实测数据见 [AC-030 基准报告](reports/m4-bench-report.md)；最新复测见[兼容性记录 §3](compatibility.md#3-资源上界基准ac-030) 与 [§8](compatibility.md#8-并发与资源复测2026-12-13)。

## 1. 流式接口与文件传输

`ConvertStream` 和 `ConvertIter` 逐项接收请求、按序返回结果。每个任务可以独立选择数据通道。

- 默认经 `file://` 传递文档。SDK 分块读取 `SourceReader`，在私有目录写完输入后再让 LibreOffice 加载。文档关闭且输出校验通过后，SDK 分块写入 `DestinationWriter`。
- 同时提供 `SourceReader` 和 `DestinationWriter` 时，可设 `Request.DirectStream=true`。SDK 通过 `private:stream` 和 `XInputStream`、`XSeekable`、`XOutputStream` 回调传输文档。`Remote.TransferFiles` 对路径和字节流复用这一通道，路径输出仍在客户端目标目录校验并发布。
- 回调模式在租到 Worker 后缓冲完整输入和输出。单项输入取 `MaxTempFileSize`、`TempFileQuota` 和有效 `MaxInputSize` 的最小值，单项输出取 `TempFileQuota` 与有效 `MaxOutputSize` 的最小值。多个任务各自占用内存。LibreOffice 的 PDF 过滤器仍会使用自身临时目录。

## 2. 默认文件通道与指标（FR-20）

| 通道 | 触发 | 行为 |
| --- | --- | --- |
| **L1 路径直通** | `Request.InputPath` 为本地路径 | LO 直接读源文件，SDK 零 staging、零 spill 计数 |
| **L2 缓冲** | `SourceReader` 且 staged 总量 < `SpillThreshold` | 分块 staging，按「缓冲」计入 `BufferedBytes` |
| **L3 spill** | `SourceReader` 且 staged 总量 ≥ `SpillThreshold` | 分块 staging，计入 `Spills` |

L2 与 L3 共用磁盘暂存和配额流程，按实际输入字节数归类指标（`internal/engine/staging.go`）。基准报告的 A/B/C 三行对照调用方数据形态（磁盘源、全量内存、分块流）。

三条路径的 Filter 解析、输出校验、错误分类与清理语义完全一致（AC-028）。

## 3. 流式接口

| 接口 | 形态 | 语义 |
| --- | --- | --- |
| `ConvertStream(ctx, <-chan *Request) <-chan *Result` | channel | 逐项产出、**输入同序**、并发 ≤ `MaxWorkers`、in-flight ≤ `MaxWorkers + Prefetch` |
| `ConvertIter(ctx, iter.Seq[*Request]) iter.Seq2[*Result, error]` | 迭代器 | `ConvertStream` 的薄适配；break 出循环即取消生产与在途任务 |
| `ConvertBatch(ctx, []*Request) ([]*Result, error)` | 切片 | 小批量便利接口；等长同序，单项失败不中断 |

- **背压**　每条流最多接收 `MaxWorkers + Prefetch` 个尚未交付的请求。排队项、执行中的转换、已经完成但仍在等待前序结果的项都计入上限。例如 2 个 Worker、预取 1 项时，即使第一个转换阻塞，SDK 也只会从输入通道接收 3 项。调用方自行缓冲在输入通道的请求另计。
- **取消**　取消 `ctx` 会停止继续读取，并通知在途转换退出。尚未交付的结果可能被丢弃。生产者发送时也要监听 `ctx.Done()`。需要收齐所有结果时，关闭输入通道并持续读取输出，或使用 `ConvertBatch`。
- **关闭语义**：关闭输入 channel 正常结束流；**已 `Close` 的 Converter 恰好发一条 `Result{Err: SDK_CLOSED}` 后关闭结果通道**（与 `ConvertBatch` 的整体不可用口径对齐）。
- **逐项错误**：单项失败随对应 `Result.Err` 返回，不中断整个流；根包校验失败的项仍按输入顺序返回原始错误，跳过转换执行，不计入 `TasksStarted`，也不写转换日志。
- **每请求独立密码**：`Request.Password` 随每个请求进入它自己的加载属性，流式中可混合明文文件与不同密码的加密文件（实测 `ConvertStream` 三文件不同密码全部成功）。
- CLI `batch` 复用同一流式管道，不另实现批量路径（FR-19）。

## 4. 临时文件与配额（AC-029）

- 私有临时目录 `0700`（自建时 `Close` 自动删除；指定 `TempDir` 时强制校验存在、可写、权限 0700），文件名随机后缀；导出临时文件 `0600`：路径模式与最终目标同目录同 FS（原子替换前提），`DestinationWriter` 模式落在 staging 目录、校验后再拷贝给 writer。
- `SourceReader` 在创建文件前按单项输入上限预留空间，所有读取器共享一份留给导出的空间。读完后按实际字节数计费。加载和 Filter 解析完成后，转换任务才申请单项输出预算。两处等待均可通过 `ctx` 取消。文本提取只使用输入预算。
- 当总配额小于或等于单项输入、输出上限之和，或显式关闭输出上限时，读取器型转换先独占总配额。读完后将剩余空间按输出上限分给导出，归还多余空间。输入占满配额或导出超出剩余空间时返回 I/O 错误，避免任务互相等待。
- 默认 1 GiB 配额可容纳两个 256 MiB 输入和一份 512 MiB 的导出预算。两项可以同时读入和加载，输入非空时导出轮流进行。要支持两项在上限内同时导出，可将总配额设为 1.5 GiB，或按实际业务调低输入和输出上限。性能数据见[兼容性记录 §8](compatibility.md#8-并发与资源复测2026-12-13)。
- 导出看门狗在 LibreOffice 写入期间核查 `MaxOutputSize` 和配额。路径输入按观测到的增长即时计费，读取器型任务使用提前预留的导出空间。超限时取消 `storeToURL`，导出返回后再次检查最终大小。默认输出上限为 512 MiB，`WithLimits(..., 0, ...)` 可关闭这一上限。
- 使用 `Remote.TransferFiles` 写入 `OutputPath` 时，SDK 在客户端按已校验的输出大小申请暂存配额，再创建目标目录内的临时文件。配额等待支持取消，文件发布或清理后归还配额。直接写入 `DestinationWriter` 仅使用内存缓冲。
- 路径输出在文件同步后、重命名前检查任务是否已取消。此时已取消的任务会清理临时文件并保留旧目标。若重命名已开始，取消无法撤回已经提交的结果。
- 导出结束后按实际大小归还未用空间。文档关闭后释放输入文件，输出发布或清理后释放输出配额。SDK 在每次读写前后检查 context。调用方回调阻塞时，取消会让任务关闭自有文件并归还预算。
- 所有路径（成功、失败、超时、取消、close veto）任务结束即清理 staged 输入与临时输出；M4 的 1000 次稳定性与三通道基准均实测残留为 0。
- 未注册输出格式校验降级为「存在且非空」并在 `Result.OutputValidated=false` 标注。

## 5. 配置（FR-20）

以下均为**根包 `loconvert` 公共选项**（对应 `Config.Stream` / `StreamConfig`，也可经 `WithConfig` 整体设置）：

| Option | 默认 | 作用 |
| --- | --- | --- |
| `WithStreamBufferSize(n)` | 64 KiB | 输入暂存的读取块大小、每次调用 `DestinationWriter.Write` 的最大字节数，根包上限 8 MiB |
| `WithSpillThreshold(n)` | 8 MiB | L2/L3 分类阈值（非零时须 ≥ 生效块大小） |
| `WithMaxTempFileSize(n)` | 256 MiB | 单 staged 输入上限 |
| `WithTempFileQuota(n)` | 1 GiB | 全局 staging 字节配额（含导出临时文件计费）、背压触发点 |
| `WithTempDir(path)` | 自动创建 0700 子目录 | 私有 staging 目录（指定时须存在、可写、权限 0700） |
| `WithStreamPrefetch(n)` | `2` | 额外预取的请求数。非负，零值使用默认 `2`，与实际 Worker 数之和必须能用 `int` 表示 |
| `WithExportWatchInterval(d)` | `100ms` | 导出看门狗初始轮询间隔（`≥ 1ms`，零值使用默认 `100ms`；稳定后指数退避至 `1s`，B7） |

非法值在 `New()` 阶段报 `INVALID_CONFIG`（AC-013）：根包配置各字段须 `≥ 0`（零值保留引擎默认），`BufferSize ≤ 8 MiB`、`SpillThreshold > 0` 时须 `≥ 生效 StreamBufferSize`、`ExportWatchInterval > 0` 时须 `≥ 1ms`。

## 6. 可观测性：`Converter.Metrics()`

AC-030 新增的累计计数器与时点快照，**根包公共 API**：`loconvert.Converter.Metrics()` 返回纯值别名 `loconvert.Metrics`（无 UNO 类型；累计计数器为独立原子读，`Workers` 在池锁下拷贝，跨字段不构成一致快照），`Close` 后仍可读以便报告最终资源占用：

| 字段 | 含义 |
| --- | --- |
| `TasksStarted` / `TasksSucceeded` / `TasksFailed` | 任务进入/成功/分类失败累计 |
| `TasksUnknown` | 结果不确定（`TaskUnknown`：storeToURL 派发点之后效果未确认）累计，**`TasksFailed` 的子集**（D19） |
| `TaskRetries` / `TasksRetried` | 额外尝试累计次数 / 发生至少一次额外尝试的任务数（`Config.Retry` 开启且满足 [SDK 指南 §3.2](sdk-guide.md) 触发条件时） |
| `LoadsFailed` | OpLoad 阶段失败累计（LO 侧失败单独归类用） |
| `StagedBytes` / `BufferedBytes` | 累计 staged 字节 / 其中 L2 部分 |
| `Spills` | L3 spill 次数 |
| `BackpressureNs` | 读入与导出申请配额时的累计等待纳秒数，包含被取消的等待 |
| `IOLeaks` | 超过任务期限仍未返回的 `io.Reader` / `io.Writer` 回调次数（Go 无法强制终止阻塞 IO goroutine，故使其可观测） |
| `TempFilesLive` / `TempBytesLive` | 当前在册暂存文件数 / 已占用和预留的配额字节 |
| `QueueDepth` / `ActiveTasks` | 时点快照：单次 `Convert` 有界准入队列当前等待数 / 全部入口当前在飞任务数 |
| `WorkersIdle` / `WorkersBusy` / `WorkersUnhealthy` / `WorkersReconnecting` / `WorkersRemoved` | 时点快照：池内各状态 Worker 数量 |
| `Reconnects` | 启动以来 Worker 成功重连累计次数 |
| `Workers` | 时点快照：逐 Worker 明细（`[]loconvert.WorkerMetric`：`Endpoint` / `State` / `Tasks` / `ConnectedAt`；无池的单元测试中为 `nil`） |
| `ExportCount` / `ExportTotalNs` / `ExportMaxNs` | 导出阶段耗时分布摘要（含成功与失败尝试的次数 / 总纳秒 / 最大纳秒） |

## 7. 实测资源上界（AC-030，M4 历史基线摘要）

以下为 2026-11-15 M4 基线：50 次/形态，26.8.3.1（详见[报告](reports/m4-bench-report.md)）；最新复测（2026-12-11，D 通道背压 998 ms 等）见[兼容性记录 §3](compatibility.md#3-资源上界基准ac-030)，2026-12-13 并发资源复测见[§8](compatibility.md#8-并发与资源复测2026-12-13)。

| 形态 | 峰值 Heap | 在册文件峰值 | 结束残留 | Spills | 背压等待 |
| --- | --- | --- | --- | --- | --- |
| A 磁盘源 | 1719 KB | 0 | 0 / 0 B | 0 | 0 |
| B 全量内存 | 2076 KB | 1 | 0 / 0 B | 50 | 0 |
| C 分块流 | 1758 KB | 1 | 0 / 0 B | 50 | 0 |
| D 流式+配额压力 | 3227 KB | 1 | 0 / 0 B | 50 | **1.006 s** |

M4 基线结论：B/C 行为一致（staged 247 KB、单次约 26 ms），在册临时文件峰值恒为 1、与任务次数无关，结束归零；背压等待有界且可测、可取消。SDK 侧资源上界成立。
