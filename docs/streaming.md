# 流式处理与缓冲策略（D5）

> 对应 FR-19 / FR-20、AC-027~AC-030；规格见 `docs/spec/spec-002` §7 与 `docs/spec/spec-004`。实测数据见 [AC-030 基准报告](reports/m4-bench-report.md)。

## 1. 目标与诚实边界

大批量转换不应要求一次性构造完整请求切片或让全部输出驻留内存：SDK 提供逐项产出、背压、可取消的流式接口。但 **D3 决定 LibreOffice 只接受 `file://` URL**，所以：

- 字节流输入必须先完整写入 SDK 私有临时目录才能交给 LO 加载；
- 「流式」指**调用方数据与结果逐项流动**（输入 reader 分块读、输出 writer 分块写、结果逐项返回），**不等于 LO 内部零落地**；
- `Request.DirectStream` 使用 `XInputStream`、`XSeekable` 和 `XOutputStream` 回调，输入与校验后的输出在 Go 侧受限缓冲。LibreOffice 的 PDF 过滤器仍创建自身临时文件。需要限制临时写入介质时，在部署侧将 LibreOffice 的临时目录放在内存文件系统。

## 2. 三级数据通道（FR-20）

| 通道 | 触发 | 行为 |
| --- | --- | --- |
| **L1 路径直通** | `Request.InputPath` 为本地路径 | LO 直接读源文件，SDK 零 staging、零 spill 计数 |
| **L2 缓冲** | `SourceReader` 且 staged 总量 < `SpillThreshold` | 分块 staging，按「缓冲」计入 `BufferedBytes` |
| **L3 spill** | `SourceReader` 且 staged 总量 ≥ `SpillThreshold` | 分块 staging，计入 `Spills` |

**实现诚实说明**（`internal/engine/staging.go`）：L2 与 L3 的**落盘结果一致**（都产生一个 0700 目录下的 staging 文件），差异只在配额计费/指标分类时机；这是 spec-002 §7 已登记的边界，不宣称存在独立的内存缓冲区通道。基准报告的 A/B/C 三行对照的是**调用方数据形态**（磁盘源 / 全量内存 / 分块流），不是三种 LO 内部 IO 方式。

三条路径的 Filter 解析、输出校验、错误分类与清理语义完全一致（AC-028）。

## 3. 流式接口

| 接口 | 形态 | 语义 |
| --- | --- | --- |
| `ConvertStream(ctx, <-chan *Request) <-chan *Result` | channel | 逐项产出、**输入同序**、并发 ≤ `MaxWorkers`、in-flight ≤ `MaxWorkers + Prefetch` |
| `ConvertIter(ctx, iter.Seq[*Request]) iter.Seq2[*Result, error]` | 迭代器 | `ConvertStream` 的薄适配；break 出循环即取消生产与在途任务 |
| `ConvertBatch(ctx, []*Request) ([]*Result, error)` | 切片 | 小批量便利接口；等长同序，单项失败不中断 |

- **背压**：输入读取、任务派发、结果写出都受通道容量约束；消费端放慢速度会反向压住生产端，不会堆积全量结果。
- **取消**：`ctx` 取消停止生产 goroutine 与派发，并通过取消传播中止在途任务（以 context 错误返回，已排入执行器的结果仍会被排空后再关闭输出通道）；「在途任务脱离批次取消、按各自期限收敛，未派发项标记 context 错误」属于 `ConvertBatch` 语义。
- **关闭语义**：关闭输入 channel 正常结束流；**已 `Close` 的 Converter 恰好发一条 `Result{Err: SDK_CLOSED}` 后关闭结果通道**（与 `ConvertBatch` 的整体不可用口径对齐）。
- **逐项错误**：单项失败随对应 `Result.Err` 返回，不中断整个流；根包校验失败的项**不送入引擎**（避免污染 `Metrics` 与日志），按输入序号保序归并并保留**原始根包错误**。
- **每请求独立密码**：`Request.Password` 随每个请求进入它自己的加载属性，流式中可混合明文文件与不同密码的加密文件（实测 `ConvertStream` 三文件不同密码全部成功）。
- CLI `batch` 复用同一流式管道，不另实现批量路径（FR-19）。

## 4. 临时文件与配额（AC-029）

- 私有临时目录 `0700`（自建时 `Close` 自动删除；指定 `TempDir` 时强制校验存在、可写、权限 0700），文件名随机后缀；导出临时文件 `0600`：路径模式与最终目标同目录同 FS（原子替换前提），`DestinationWriter` 模式落在 staging 目录、校验后再拷贝给 writer。
- 配额按 staging 字节分块预留：超出 `TempFileQuota` 时任务在 `reserve()` 中**背压等待**，等待可被 `ctx` 取消；单文件超过 `MaxTempFileSize` 逐块即拒，staged 总量超过 `MaxInputSize` 在拷贝完成后拒绝。拷贝本身 ctx 感知：每块检查 `ctx.Err()`，挂死的 reader 不能把任务拖过期限。
- **导出看门狗**：`MaxOutputSize`（默认 512MiB，`WithLimits(..., 0, ...)` 显式关闭）在 LO 写入导出期间按观测增长计费到 staging 配额，超限或配额不足即取消导出上下文提前中止 `storeToURL`；校验阶段再次核对最终大小。
- 所有路径（成功、失败、超时、取消、close veto）任务结束即清理 staged 输入与临时输出；M4 的 1000 次稳定性与三通道基准均实测残留为 0。
- 未注册输出格式校验降级为「存在且非空」并在 `Result.OutputValidated=false` 标注。

读取器型任务按转换器排队取得暂存时段，并持有时段至清理完成。大小未知的输入由此避免同时持有部分配额并相互等待。等候支持 context 取消。单文件自身超额时立即失败。独立的路径请求继续使用 Worker 并发限制。

## 5. 配置（FR-20）

以下均为**根包 `loconvert` 公共选项**（对应 `Config.Stream` / `StreamConfig`，也可经 `WithConfig` 整体设置）：

| Option | 默认 | 作用 |
| --- | --- | --- |
| `WithStreamBufferSize(n)` | 64 KiB | staging/复制块大小（同时影响配额预留粒度）；根包校验 ≤ 8 MiB（上限固定，引擎层另有 `WithMaxBufferSize` 可调） |
| `WithSpillThreshold(n)` | 8 MiB | L2/L3 分类阈值（非零时须 ≥ 生效块大小） |
| `WithMaxTempFileSize(n)` | 256 MiB | 单 staged 输入上限 |
| `WithTempFileQuota(n)` | 1 GiB | 全局 staging 字节配额（含导出临时文件计费）、背压触发点 |
| `WithTempDir(path)` | 自动创建 0700 子目录 | 私有 staging 目录（指定时须存在、可写、权限 0700） |
| `WithStreamPrefetch(n)` | `2` | 流式结果预取/缓冲深度（与 `MaxWorkers` 解耦，非并发度）；`≥ 0` 合法，零值使用默认 `2` |
| `WithExportWatchInterval(d)` | `100ms` | 导出看门狗初始轮询间隔（`≥ 1ms`，零值使用默认 `100ms`；稳定后指数退避至 `1s`，B7） |

非法值在 `New()` 阶段报 `INVALID_CONFIG`（AC-013）：根包配置各字段须 `≥ 0`（零值保留引擎默认），`BufferSize ≤ 8 MiB`、`SpillThreshold > 0` 时须 `≥ 生效 StreamBufferSize`、`ExportWatchInterval > 0` 时须 `≥ 1ms`。

## 6. 可观测性：`Converter.Metrics()`

AC-030 新增的累计计数器与时点快照，**根包公共 API**：`loconvert.Converter.Metrics()` 返回纯值别名 `loconvert.Metrics`（无 UNO 类型；累计计数器为独立原子读，`Workers` 在池锁下拷贝，跨字段不构成一致快照），`Close` 后仍可读以便报告最终资源占用：

| 字段 | 含义 |
| --- | --- |
| `TasksStarted` / `TasksSucceeded` / `TasksFailed` | 任务进入/成功/分类失败累计 |
| `TasksUnknown` | 结果不确定（`StatusUnknown`：storeToURL 派发点之后效果未确认）累计，**`TasksFailed` 的子集**（D19） |
| `LoadsFailed` | OpLoad 阶段失败累计（LO 侧失败单独归类用） |
| `StagedBytes` / `BufferedBytes` | 累计 staged 字节 / 其中 L2 部分 |
| `Spills` | L3 spill 次数 |
| `BackpressureNs` | 累计 `reserve()` 背压等待纳秒（可转 `time.Duration`） |
| `IOLeaks` | 超过任务期限仍未返回的 `io.Reader` / `io.Writer` 回调次数（Go 无法强制终止阻塞 IO goroutine，故使其可观测） |
| `TempFilesLive` / `TempBytesLive` | 当前在册暂存文件数 / 字节 |
| `QueueDepth` / `ActiveTasks` | 时点快照：单次 `Convert` 有界准入队列当前等待数 / 全部入口当前在飞任务数 |
| `WorkersIdle` / `WorkersBusy` / `WorkersUnhealthy` / `WorkersReconnecting` / `WorkersRemoved` | 时点快照：池内各状态 Worker 数量 |
| `Reconnects` | 启动以来 Worker 成功重连累计次数 |
| `Workers` | 时点快照：逐 Worker 明细（`[]WorkerMetric`：`Endpoint` / `State` / `Tasks` / `ConnectedAt`；无池的单元测试中为 `nil`） |
| `ExportCount` / `ExportTotalNs` / `ExportMaxNs` | 导出阶段耗时分布摘要（含成功与失败尝试的次数 / 总纳秒 / 最大纳秒） |

## 7. 实测资源上界（AC-030，摘要）

50 次/形态，26.8.3.1（详见[报告](reports/m4-bench-report.md)）：

| 形态 | 峰值 Heap | 在册文件峰值 | 结束残留 | Spills | 背压等待 |
| --- | --- | --- | --- | --- | --- |
| A 磁盘源 | 1719 KB | 0 | 0 / 0 B | 0 | 0 |
| B 全量内存 | 2076 KB | 1 | 0 / 0 B | 50 | 0 |
| C 分块流 | 1758 KB | 1 | 0 / 0 B | 50 | 0 |
| D 流式+配额压力 | 3227 KB | 1 | 0 / 0 B | 50 | **1.006 s** |

结论：B/C 行为一致（staged 247 KB、单次约 26 ms），在册临时文件峰值恒为 1、与任务次数无关，结束归零；背压等待有界且可测、可取消。SDK 侧资源上界成立。
