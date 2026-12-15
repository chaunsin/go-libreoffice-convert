# M4 大批量资源上界基准报告（AC-030）

> 日期：2026-11-15　|　规格：`docs/spec/spec-003-m4-stability-matrix-bench.md` §5
> 机器：macOS arm64，Go 1.27.4，LibreOffice 26.8.3.1（scratch 实例，端口 2008）
> 生成命令：`LO_TEST_ENDPOINT=127.0.0.1:2008 LO_TEST_BENCH_N=50 go test ./internal/engine -run TestBenchChannels -v -count=1`
> 素材：`internal/engine/testdata/sample.docx`（5062 B）；每形态 50 次，同一输出目录、同一目标格式 PDF。
> 路径注记：本报告原始运行于 D15 包迁移前的 `converter/` 目录；迁移后等价路径为 `internal/engine/`（测试与素材不变），下文统一按现路径书写。
> **历史基线（2026-11-15）**：本报告保留 M4 原始测量与口径；最新复测与现行兼容性结论见[兼容性记录 §3](../compatibility.md#3-资源上界基准ac-030) 与 [§8](../compatibility.md#8-并发与资源复测2026-12-13)。

## 1. 方法学

- **对照的是调用方数据形态**（AC-030「流式 vs 全量内存 vs 全量临时文件」在 SDK 视角的可执行定义），而非 LibreOffice 内部 IO：D3 决定 LO 侧恒为 `file://` URL，SDK 侧差异在 staging。
  - `A_disk_source`：`Request.Source`（现行根包公共字段为 `Request.InputPath`，`internal/engine.Request` 仍为 `Source`）路径，LO 直读源文件，SDK 零 staging。
  - `B_full_memory`：`SourceReader = bytes.NewReader(全量字节)`，整块驻留调用方内存后一次性 staging。
  - `C_stream_pipe`：`SourceReader = io.Pipe`，按 512 B 分块喂入，逐块 staging + 配额计费。
  - `D_quota_pressure`：C 形态 + 白盒占位者占住 6/8 KB 配额并在 20 ms 后释放，使 `reserve()` 真实阻塞，测量背压等待。
- 配置：`StreamBufferSize=1024`、`SpillThreshold=1024`（5 KB 输入必然计为 L3 spill）、`MaxTempFileSize=1 MiB`、A/B/C `TempFileQuota` 默认 1 GiB、D `TempFileQuota=8 KiB`；两个 Converter 的 health check 间隔放宽到 30 s，避免并存 pool 的组件探针互相看到对方加载的文档。
- 指标来源：峰值内存 = 后台 2 ms 采样 `runtime.MemStats.HeapAlloc`；在册临时文件峰值 = 同频采样 `Converter.Metrics().TempFilesLive`；spill / staged / buffered / 背压等待 = `Metrics()` 累计计数器前后差值；结束时的在册文件数与字节直接取 `Metrics()`。
- `bufferedKB` 恒为 0 是本配置的预期结果（SpillThreshold=1024 < 输入 5062 B，全部计入 spill），不是缺失指标；L2 缓冲路径由 `metrics_test.go` 的 `TestMetricsStagedClassification` 在单元级验证。

## 2. 对照表（50 次/形态）

| 形态 | 峰值 Heap | 在册临时文件峰值 | 结束在册文件/字节 | Spills | Staged | Buffered | 背压等待累计 | 总耗时 | 单次均耗时 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| A 磁盘源 | 1719 KB | 0 | 0 / 0 | 0 | 0 KB | 0 KB | 0 s | 1.375 s | 27.5 ms |
| B 全量内存 | 2076 KB | 1 | 0 / 0 | 50 | 247 KB | 0 KB | 0 s | 1.284 s | 25.7 ms |
| C 流式管道 | 1758 KB | 1 | 0 / 0 | 50 | 247 KB | 0 KB | 0 s | 1.287 s | 25.7 ms |
| D 流式+配额压力 | 3227 KB | 1 | 0 / 0 | 50 | 247 KB | 0 KB | **1.006 s** | 2.440 s | 48.8 ms |

（原始 `BENCH name=...` 日志由 `internal/engine/bench_test.go` 每次运行输出；上表为 2026-11-15 代表性一轮，数字受机器负载影响，比较的是形态间关系与资源上界，不是绝对性能承诺。）

## 3. 结论

1. **可测资源上界成立**：A/B/C 三种形态 50 次任务结束后，私有 staging 目录在册文件数与字节均为 0；B/C 在册临时文件峰值恒为 1，与任务次数无关（单 Worker 串行 + 每任务生命周期清理）。峰值 Heap 均在 1.7–2.1 MB 量级，B 因全量字节驻留略高但仍为常数级，不随次数累积。
2. **流式与全量内存行为一致**：C 与 B 的 spill 次数、staged 字节、结束残留完全相同，单次耗时同量级（25.7 ms），符合 AC-028「三通道行为一致」；流式分块输入未引入额外常驻内存或残留。
3. **背压可测、有界、可取消**：D 形态累计背压等待 1.006 s ≈ 50 × 20 ms，与占位者释放节奏吻合；`Metrics().BackpressureNs` 直接暴露该指标。AC-029 的可取消性由 `TestStabilityTimeoutResidue`（ctx 300 ms 打断 `reserve()`）与 `metrics_test.go` 的 `TestMetricsBackpressureWaitAccumulates` 共同验证。
4. **配置边界**：配额小于并发工作集会造成 hold-and-wait（见 `docs/compatibility.md` §2.3），基准 D 采用单任务 + 占位者避免依赖该构型；部署应保证 `TempFileQuota ≥ MaxWorkers × 典型输入大小`。（历史说明：该 hold-and-wait 为 M4 按块申请配额时的旧行为；2026-12-13 起已改为分阶段预留与可取消等待，现行规则见[流式处理 §4](../streaming.md#4-临时文件与配额ac-029) 与[兼容性记录](../compatibility.md) §2.3、§8。）
5. **诚实边界**：本基准测量 SDK 进程侧资源；LO 进程内存与「LO 侧零落地流式」不在 v1.0 范围（FR-18 / D5 §0.2）。未做跨机器/跨版本对比，不宣称绝对性能数字。

## 4. 指标 API

`Converter.Metrics() Metrics`（实现位于 `internal/engine/metrics.go`）为 M4 新增，字段：任务计数（started/succeeded/failed/LoadsFailed）、`StagedBytes`/`BufferedBytes`/`Spills`、`BackpressureNs`、当前 `TempFilesLive`/`TempBytesLive`。全部为原子计数器，读取不加全局锁；跨字段不构成一致快照。**现已作为根包公共 API 暴露**：`loconvert.Converter.Metrics()` 返回纯值别名 `loconvert.Metrics`（无 UNO 类型），`Close` 后仍可读以便报告最终资源占用。第三方依赖仅 `golang.org/x/crypto`（SSH，D14 修订 A5）。

> **指标口径后续变化注记**：上文为 M4 时点字段与读取语义，保留作历史记录。现行 `Metrics`（`internal/engine/metrics.go`、根包 `loconvert.Metrics` 别名）另含 `TasksUnknown`、`TaskRetries`/`TasksRetried`、`IOLeaks`、`QueueDepth`/`ActiveTasks`、`Workers` 及各 Worker 状态、`ExportCount`/`ExportTotalNs`/`ExportMaxNs` 等字段；计数器仍为独立原子读，Worker/池状态快照在池锁下读取，跨字段不构成一致快照。现行口径与复测见 [SDK 开发指南 §4](../sdk-guide.md#4-api-一览)、[兼容性记录 §3](../compatibility.md#3-资源上界基准ac-030) 与 [§8](../compatibility.md#8-并发与资源复测2026-12-13)。
