# 流式处理与缓冲策略（D5）

> 对应 FR-19 / FR-20、AC-027~AC-030；规格见 `docs/spec/spec-002` §7 与 `docs/spec/spec-004`。实测数据见 [AC-030 基准报告](reports/m4-bench-report.md)。

## 1. 目标与诚实边界

大批量转换不应要求一次性构造完整请求切片或让全部输出驻留内存：SDK 提供逐项产出、背压、可取消的流式接口。但 **D3 决定 LibreOffice 只接受 `file://` URL**，所以：

- 字节流输入必须先完整写入 SDK 私有临时目录才能交给 LO 加载；
- 「流式」指**调用方数据与结果逐项流动**（输入 reader 分块读、输出 writer 分块写、结果逐项返回），**不等于 LO 内部零落地**；
- LO 侧零落地流式（`XInputStream`/`XOutputStream` 反向回调）属 FR-18 后续候选，须独立提案。

## 2. 三级数据通道（FR-20）

| 通道 | 触发 | 行为 |
| --- | --- | --- |
| **L1 路径直通** | `Request.Source` 为本地路径 | LO 直接读源文件，SDK 零 staging、零 spill 计数 |
| **L2 缓冲** | `SourceReader` 且 staged 总量 < `SpillThreshold` | 分块 staging，按「缓冲」计入 `BufferedBytes` |
| **L3 spill** | `SourceReader` 且 staged 总量 ≥ `SpillThreshold` | 分块 staging，计入 `Spills` |

**实现诚实说明**（`internal/engine/staging.go`）：L2 与 L3 的**落盘结果一致**（都产生一个 0700 目录下的 staging 文件），差异只在配额计费/指标分类时机；这是 spec-002 §7 已登记的边界，不宣称存在独立的内存缓冲区通道。基准报告的 A/B/C 三行对照的是**调用方数据形态**（磁盘源 / 全量内存 / 分块流），不是三种 LO 内部 IO 方式。

三条路径的 Filter 解析、输出校验、错误分类与清理语义完全一致（AC-028）。

## 3. 流式接口

| 接口 | 形态 | 语义 |
| --- | --- | --- |
| `ConvertStream(ctx, <-chan Request) <-chan Result` | channel | 逐项产出、**输入同序**、并发 ≤ `MaxWorkers`、in-flight ≤ `MaxWorkers + Prefetch` |
| `ConvertIter(ctx, func(yield)) iter.Seq2[Result, error]` | 迭代器 | `ConvertStream` 的薄适配；break 出循环即取消生产与在途任务 |
| `ConvertBatch(ctx, []Request)` | 切片 | 小批量便利接口；等长同序，单项失败不中断 |

- **背压**：输入读取、任务派发、结果写出都受通道容量约束；消费端放慢速度会反向压住生产端，不会堆积全量结果。
- **取消**：`ctx` 取消停止派发；在途任务按各自期限收敛；未派发项标记 context 错误，不静默丢弃。
- **逐项错误**：单项失败随对应 `Result.Err` 返回，不中断整个流。
- **每请求独立密码**：`Request.Password` 随每个请求进入它自己的加载属性，流式中可混合明文文件与不同密码的加密文件（实测 `ConvertStream` 三文件不同密码全部成功）。
- CLI `batch` 复用同一流式管道，不另实现批量路径（FR-19）。

## 4. 临时文件与配额（AC-029）

- 私有临时目录 `0700`（自建时 `Close` 自动删除），文件名随机后缀；导出临时文件 `0600` 且与最终目标同目录同 FS（原子替换前提）。
- 配额按 staging 字节分块预留：超出 `TempFileQuota` 时任务在 `reserve()` 中**背压等待**，等待可被 `ctx` 取消；单文件超过 `MaxTempFileSize` 或总量超过 `MaxInputSize` 直接拒绝。
- 所有路径（成功、失败、超时、取消、close veto）任务结束即清理 staged 输入与临时输出；M4 的 1000 次稳定性与三通道基准均实测残留为 0。
- 未注册输出格式校验降级为「存在且非空」并在 `Result.OutputValidated=false` 标注。

⚠️ **配额边界**：`TempFileQuota < MaxWorkers × 典型输入大小` 会让并发任务各占住部分配额又互相等待（hold-and-wait）。等待可 `ctx` 取消，但任务不会自愈完成；部署必须留足余量。详见 [兼容性记录](compatibility.md#23-配置边界本轮发现)。

## 5. 配置（FR-20）

| Option | 默认 | 作用 |
| --- | --- | --- |
| `WithStreamBufferSize(n)` | 64 KiB | staging/复制块大小（同时影响配额预留粒度） |
| `WithMaxBufferSize(n)` | 8 MiB | 块大小上限 |
| `WithSpillThreshold(n)` | 8 MiB | L2/L3 分类阈值（须 ≥ 块大小） |
| `WithMaxTempFileSize(n)` | 256 MiB | 单 staged 输入上限 |
| `WithTempFileQuota(n)` | 1 GiB | 全局 staging 字节配额、背压触发点 |
| `WithTempDir(path)` | 自动创建 0700 子目录 | 私有 staging 目录 |
| `WithStreamPrefetch(n)` | `min(MaxWorkers, 2)` | 结果预取深度（也限制 in-flight 上限） |

非法值在 `New()` 阶段报错（AC-013）：块大小为正、`MaxBufferSize ≥ StreamBufferSize`、`SpillThreshold ≥ StreamBufferSize`、大小/配额为正。

## 6. 可观测性：`Converter.Metrics()`

AC-030 新增的累计计数器快照（原子读，跨字段不构成一致快照）：

| 字段 | 含义 |
| --- | --- |
| `TasksStarted` / `TasksSucceeded` / `TasksFailed` | 任务进入/成功/分类失败累计 |
| `LoadsFailed` | OpLoad 阶段失败累计（LO 侧失败单独归类用） |
| `StagedBytes` / `BufferedBytes` | 累计 staged 字节 / 其中 L2 部分 |
| `Spills` | L3 spill 次数 |
| `BackpressureNs` | 累计 `reserve()` 背压等待纳秒（可转 `time.Duration`） |
| `TempFilesLive` / `TempBytesLive` | 当前在册暂存文件数 / 字节 |

## 7. 实测资源上界（AC-030，摘要）

50 次/形态，26.8.3.1（详见[报告](reports/m4-bench-report.md)）：

| 形态 | 峰值 Heap | 在册文件峰值 | 结束残留 | Spills | 背压等待 |
| --- | --- | --- | --- | --- | --- |
| A 磁盘源 | 1719 KB | 0 | 0 / 0 B | 0 | 0 |
| B 全量内存 | 2076 KB | 1 | 0 / 0 B | 50 | 0 |
| C 分块流 | 1758 KB | 1 | 0 / 0 B | 50 | 0 |
| D 流式+配额压力 | 3227 KB | 1 | 0 / 0 B | 50 | **1.006 s** |

结论：B/C 行为一致（staged 247 KB、单次约 26 ms），在册临时文件峰值恒为 1、与任务次数无关，结束归零；背压等待有界且可测、可取消。SDK 侧资源上界成立。
