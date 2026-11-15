# SPEC：M4 稳定性 / 版本矩阵 / 三通道基准

> 输入来源：`docs/prd/` PRD v1.2 文档族（FR-16/FR-17、AC-019/AC-020/AC-030、A3/A17）、`docs/spec/spec-002-m3-sdk-pool-cli-stream.md`、`docs/decisions-and-open-questions.md` §6。
> 文档状态：可实施；仅限 M4。生成日期：2026-11-15；前置条件：M3 已验收（spec-002 全部通过，10/10 集成测试、`make check` 0 issues）。

## 1. 概述

### 1.1 目标与范围

在不改动 M3 已验收行为的前提下交付三项验收：

1. **AC-019 版本矩阵**（FR-16）：版本矩阵测试套件 + 兼容性记录文档。矩阵 = 26.8.x（主）+ 26.2.x（兼容下限，A3）。
2. **AC-020 稳定性**（FR-17）：单 Worker 连续 1000 次转换（SDK 侧零失败）、内存增长实测报告、`go test -race` 无竞争；补齐 FR-17 故障清单中 M3 未覆盖的场景。
3. **AC-030 大批量资源上界基准**：流式 / 全量内存 / 全量磁盘源三种调用形态对照，输出峰值内存、在册临时文件数与总字节、spill 次数、缓冲用量、背压等待时长；为此新增 `Converter.Metrics()` 指标 API（M3 未暴露，属 M4 补齐项而非行为变更）。

不在本轮：README/SDK 文档定稿、CI workflow、Go Module 发布、交叉编译（M5 / AC-012）；任务级重试（FR-13，v1.0 不做）。

### 1.2 关键设计决策

| 决策 | 选择 | 理由 | 状态 |
| --- | --- | --- | --- |
| 指标 API | `Metrics() Metrics` 单方法返回累计计数器快照（atomic 原子读）；只增计数 + 当前值两类字段 | AC-030 需要可编程采集的指标而非仅日志；不引入 Prometheus 等格式（FR-18 登记） | 本规格定稿 |
| spill/缓冲判定 | `stage()` 完成后按 `total >= SpillThreshold` 计 `Spills++`，否则计 `BufferedBytes += total`；`StagedBytes` 恒累计 | spec-002 §7 诚实边界：L2/L3 落盘结果一致，仅配额计费时机不同；指标区分通道用途即可 | 本规格定稿 |
| 背压等待 | `tempSpace.reserve` 累计阻塞时长（先测后锁，只计真实等待） | AC-030 要求「背压等待时长」可测 | 本规格定稿 |
| 基准形态 | 三种**调用方数据形态**对照：`Source` 磁盘路径 / `bytes.Reader` 全量内存 / `io.Pipe` 流式；SpillThreshold 调小使内存形态强制计 spill | AC-030 对照的是「流式 vs 全量内存 vs 全量临时文件」的用户视角路径；LO 侧恒 file://（D3） | 本规格定稿 |
| 峰值内存采集 | 基准进程内后台 goroutine 每 10ms `runtime.ReadMemStats` 取 HeapAlloc 峰值；`b.ReportAllocs` 仅作辅助 | 标准库 testing 无连续内存探针；采样法对 LO 主导的转换耗时（百 ms 级）足够分辨率 | 本规格定稿 |
| 1000 次稳定性 | `TestStabilityConversions`：N 由 `LO_TEST_STABILITY_N` 控制（默认 1000）；MemStats 每 50 次采样成曲线 t.Logf 输出 | AC-020「内存增长有实测报告」；A17 阈值实测后写入兼容性记录 | 本规格定稿 |
| 多 Worker 并发 | `LO_TEST_ENDPOINTS`（复数，逗号分隔）驱动；未设置跳过 | A2 每 endpoint 一个 Worker；本机可起双实例 | 本规格定稿 |
| 26.2.x 实测 | 官方历史发行包 dmg（downloadarchive 26.2.7.2）挂载拷贝到 /tmp 自定义目录运行，**不触碰 /Applications**；失败则按 PRD 规则标注「未验证，待 CI」 | A3「实际矩阵以 CI 可获得的官方发行包为准」；未验证版本不得宣称兼容 | 本规格定稿 |
| 矩阵记录 | 每版本一行结构化记录（产品/版本/BuildID/各步结果/耗时）写入 `docs/compatibility.md`；PDF 只验签名+页数不比二进制 | FR-16 明确禁止跨版本二进制比较 | 本规格定稿 |

## 2. 指标 API（AC-030 前置）

`converter/metrics.go`：

```go
type Metrics struct {
    TasksStarted   uint64 // 进入 run() 的任务数
    TasksSucceeded uint64 // Result.Err == nil
    TasksFailed    uint64 // SDK 分类后的失败（含 LO 侧失败）
    LoadsFailed    uint64 // OpLoad 阶段失败数（AC-020 LO 侧失败归类用）

    StagedBytes    uint64 // L1/L2/L3 累计 staged 字节（byte-stream 输入）
    BufferedBytes  uint64 // 其中 < SpillThreshold 的部分
    Spills         uint64 // staged total >= SpillThreshold 的任务数
    BackpressureNs uint64 // tempSpace.reserve 累计阻塞纳秒

    TempFilesLive int64 // 在册临时文件数（staged+export，当前值）
    TempBytesLive int64 // 在册 staged 字节（当前值）
}
func (c *Converter) Metrics() Metrics
```

实现要点：
- `Converter` 挂 `metricsCounters`（`sync/atomic`）；`run()` 入口/出口计 started/succeeded/failed；`task.go` OpLoad 失败处计 LoadsFailed。
- `tempSpace` 增加 `waitNs atomic.Int64`（reserve 循环内测等待）与 `liveFiles/liveBytes/waitTotal`；`stage()` 判定 spill/buffered。`Metrics().BackpressureNs` 直接读 `tempSpace.waitTotal()`（不是独立计数器）。
- `Metrics()` 单次原子读组合；单调性不保证跨字段一致快照（文档注明）。

## 3. 版本矩阵（AC-019）

`converter/matrix_test.go` — `TestVersionMatrix`（`LO_TEST_ENDPOINT` 驱动，单实例）：

| # | FR-16 步骤 | 判定 |
| --- | --- | --- |
| 1 | URP 连接 | `pool.New`/`converter.New` 成功，含能力快照（≥1 Filter） |
| 2 | ComponentContext | 会话已建立且 Runtime 可读（ProductName/Version 非空） |
| 3 | Desktop | DOCX 加载返回组件 |
| 4 | 接口查询 | XStorable/XCloseable/XMultiServiceFactory QueryInterface 成功 |
| 5 | 三类导出 | DOCX/XLSX/PPTX → PDF：`%PDF-` 签名 + 页数 > 0（文本抽取不依赖字体，按 FR-16 用文件有效性/页数） |
| 6 | 关闭后重复执行 | 每类文档 close 后立即再转换一次成功（无状态残留） |

输出：每步 `t.Logf("MATRIX ...")`；收尾输出一行汇总记录（含 BuildID 现状=恒空，见 M2 结论）。矩阵可对任意版本实例复跑（`LO_TEST_ENDPOINT` 指向不同端口）。

**26.2.7.2 执行**：挂载 dmg → 拷贝 LibreOffice.app 至 `/tmp/lo-262/` → 独立 profile + 独立端口（2005）headless 启动 → 复跑 `TestVersionMatrix` + 三类导出集成测试 → 结果写入 `docs/compatibility.md`。

## 4. 稳定性套件（AC-020）

`converter/stability_test.go`：

| 测试 | 场景 | 通过口径 |
| --- | --- | --- |
| `TestStabilityConversions` | 单 Worker 连续 N 次 DOCX→PDF（N 默认 1000） | SDK 侧零失败（`Result.Err==nil` ×N）；LO 侧失败单独归类计数（实测若为零则记录为零）；结束后 temp 目录 0 残留；goroutine 数回落到基线 ±5；内存曲线 t.Logf 输出且末段均值 ≤ 峰值（无单调增长趋势声明写入记录） |
| `TestStabilitySameInputRepeated` | 同一输入反复 50 次 | 全部成功；无残留 |
| `TestStabilityMidFlightDisconnect` | 转换进行中 kill LO | 任务失败分类 CONNECTION（非 panic/hang）；Worker 摘除；LO 重新拉起后重连成功（Reconnects≥1）；无临时文件残留 |
| `TestStabilityTimeoutResidue` | 极短 Timeout 触发任务超时 | 返回 ErrTimeout；Worker 按超时口径摘除；无残留临时文件 |
| `TestStabilityConcurrentMultiWorker` | 双 endpoint × 100 并发任务（`LO_TEST_ENDPOINTS`） | 等长同序全成功；`Metrics().TempFilesLive` 归零 |

M3 已覆盖（不再重复实现，套件文档引用）：损坏文件（批量部分失败）、加密文档不挂起、输出目录不可写、idle 时 Runtime 强杀重连生命周期。

`go test -race ./...` 作为套件组成部分运行并记录结论。

## 5. 三通道基准（AC-030）

`converter/bench_test.go` — `TestBenchChannels`（`LO_TEST_ENDPOINT` 驱动）：

- 形态 A **磁盘源**：`Request.Source` 指向测试文件（LO 直读，SDK 零 staging）。
- 形态 B **全量内存**：`SourceReader = bytes.NewReader(全量)`；`SpillThreshold=1KB` 使 5KB 输入必然计入 L3 spill。
- 形态 C **流式**：`SourceReader = io.Pipe` 逐 512B 块喂入。
- 形态 D **配额压力**（实施补充）：白盒占位者占住 6/8KB 配额、20ms 后释放，令 `reserve()` 真实阻塞，测量背压等待；避免「配额 < 并发工作集」的 hold-and-wait 构型（见 `docs/compatibility.md` §2.3）。
- 每形态 50 次；后台 2ms 采样 HeapAlloc 峰值与在册临时文件数；结束时 `Metrics()` 采集；t.Logf 输出对照表（峰值内存 / Spills / StagedBytes / BufferedBytes / Backpressure / TempFilesLive 峰值 / 单次均耗时）。
- 报告粘贴至 `docs/reports/m4-bench-report.md`，结论写入兼容性记录（AC-030「证明流式路径存在可测资源上界」）。

## 6. 验收清单

- [x] AC-019：26.8.3.1 矩阵 PASS 记录 + 26.2.7.2 实测（或标注未验证）写入 `docs/compatibility.md`
- [x] AC-020：1000 次 SDK 侧零失败、内存曲线、goroutine 基线、race 全绿，结论写入 `docs/compatibility.md`
- [x] AC-030：三通道对照表（含 5 项指标）写入 `docs/reports/m4-bench-report.md`
- [x] `Metrics()` API + 单测（无 LO 可测：spill 判定、背压计时、live 计数）
- [x] `make check` 0 issues；零第三方依赖不变
- [x] 决策文档 §6 追加 M4 记录；项目日志更新
