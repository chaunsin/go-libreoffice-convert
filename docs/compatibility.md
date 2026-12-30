# 兼容性与稳定性记录（M4 / AC-019、AC-020、AC-030）

> 生成日期 2026-11-15，最后更新 2026-12-15。依据为 `docs/spec/spec-003-m4-stability-matrix-bench.md`、`docs/spec/spec-006-v1.0-release-readiness.md`、PRD A3/A17、FR-16/FR-17。
> 测试环境：本机 macOS arm64（Go 1.27.5，LibreOffice 26.8.3.1；另用官方 dmg `7bbacb5a6b9960e99a9632445c33cff03fe30f3128d5ce26193c12d3982772cc` 安装的 LibreOffice 26.2.7.2，位于 `/tmp/lo-262/app`，未覆盖 `/Applications`；每次运行使用全新一次性 headless profile 与端口）与 GitHub Actions Ubuntu 26.04 x86_64（Go 1.27.5，LibreOffice 26.8.3.1 与 26.2.7.2）。
> 复现入口：`internal/engine/matrix_test.go`、`internal/engine/stability_test.go`、`internal/engine/bench_test.go`、`internal/uno/*_test.go`。

## 1. 版本矩阵（AC-019 / FR-16 / A3）

下表记录当前开发回归矩阵 **26.8.x + 26.2.x**。首次发布 v1.0.0 要求正式版 **27.2.x + 26.8.x** 通过同一候选提交的验收，详见[发布流程](release.md)。

| 版本 | 状态 | 依据 |
| --- | --- | --- |
| **26.8.3.1** | ✅ **实测 PASS** | 本机 macOS arm64 与 CI Ubuntu 26.04 x86_64 均通过 `TestVersionMatrix` FR-16 六步及非破坏性集成，本机另通过 1000 次长稳与故障套件，见 §1.1 |
| **26.2.7.3**（26.2.x） | ✅ **Linux CI 通过** | [运行 `52688828462`](https://github.com/chaunsin/go-libreoffice-convert/actions/runs/52688828462) 的安装日志与 `MATRIX RESULT` 均报告 `26.2.7.3`。矩阵、集成、小值冒烟和两个破坏性用例通过。该次运行的作业名仍标作 `26.2.7.2`，详见 §1.4。 |
| **26.2.7.2**（26.2.x） | ✅ **CI 矩阵/集成 + 本机长稳/基准/破坏性 PASS（上游已 EOL）** | 2026-12-10 GitHub Actions 运行 `48538321165`（commit `529b847`，Ubuntu 26.04 x86_64）通过 FR-16 六步、加密文档与 M6 双向回调等非破坏性集成，CI 已升级为硬门禁；2026-12-11 本机 macOS arm64 补跑 1000 次长稳、三通道基准与两个破坏性用例全 PASS，见 §1.2/§2/§3。上游 26.2 分支已于 2026-11-30 EOL，替换策略见 §1.3 |
| 24.x / 25.x | 不纳入 | A3 明确排除 |

### 1.1 26.8.3.1 实测明细

| # | FR-16 步骤 | 结果 | 数据 |
| --- | --- | --- | --- |
| 1 | URP 连接 | PASS | 能力快照 252 个 Filter（FilterFactory × TypeDetection） |
| 2 | ComponentContext | PASS | `ProductName=LibreOffice`、`Version=26.8.3.1`、`BuildID=""`（M2 结论：无远程 UNO 来源，不伪造） |
| 3 | Desktop | PASS | `loadComponentFromURL(sample.docx)` 返回组件 |
| 4 | 接口查询 | PASS | `XServiceInfo.getSupportedServiceNames`、`XStorable`、`XCloseable`、`XMultiServiceFactory.getAvailableServiceNames` |
| 5 | 三类加载与 PDF 导出 | PASS | docx 18207 B / xlsx 16274 B / pptx 14667 B，均 `%PDF-` 签名、页数 1；耗时 30 / 155 / 118 ms |
| 6 | 关闭后重复执行 | PASS | 三类各 close 后立即再转换一次成功，无状态残留 |

跨版本质量口径按 FR-16 执行：**不比较 PDF 二进制**，只记录文件有效性（签名）、页数、大小与耗时；渲染类指标依赖同机器同字体集，本机无对照版本故不采用。

同一次 2026-12-10 CI 运行 `48538321165`（作业 `149123482688`，Ubuntu 26.04 x86_64，Go 1.27.5）上的 26.8.3.1 对照结果同为 PASS，能力快照 254 个 Filter，docx 17981 B（24.8 ms）、xlsx 19871 B（38.4 ms）、pptx 15582 B（35.3 ms），均为 1 页并含 `%PDF-` 签名。macOS 与 Linux 官方安装包的内置 Filter 数量存在轻微差异（252 对 254）。

**2026-12-11 最终 HEAD 复测（v1.0 发布就绪 W6）**：本机 macOS arm64、Go 1.27.5、LibreOffice 26.8.3.1、全新一次性实例 `127.0.0.1:2005`，命令与 CI `lo-matrix` 主 step 完全一致（`go test ./internal/uno ./internal/engine -run 'TestM2|TestVersionMatrix|TestIntegration' -skip 'TestIntegrationReconnectLifecycle|TestStabilityMidFlightDisconnect' -v -count=1`）。结果：`internal/uno` ok 0.310 s、`internal/engine` ok 7.192 s，24 个用例 PASS、0 FAIL、0 SKIP；`MATRIX RESULT version="26.8.3.1" product="LibreOffice" buildID="" filters=252 PASS`（六步全 PASS；step5 docx 18207 B / xlsx 16274 B / pptx 14667 B，耗时 34.7 / 38.1 / 39.0 ms，产物大小与 M4 基线一致）。

### 1.2 26.2.7.2 CI 实测明细

数据来源为 2026-12-10 GitHub Actions 运行 `48538321165` 的作业 `149123483090`（commit `529b847`，`ubuntu-26.04` 镜像 `ubuntu26/20261207.23`，`go1.27.5 linux/amd64`，安装包 `LibreOffice 26.2.7.2 8d7f06143746b5cba8a2a22e6ebe1708753266c8`）。

| # | FR-16 步骤 | 结果 | 数据 |
| --- | --- | --- | --- |
| 1 | URP 连接 | PASS | 能力快照 253 个 Filter（FilterFactory × TypeDetection） |
| 2 | ComponentContext | PASS | `ProductName=LibreOffice`、`Version=26.2.7.2`、`BuildID=""` |
| 3 | Desktop | PASS | `loadComponentFromURL(sample.docx)` 返回组件 |
| 4 | 接口查询 | PASS | `XServiceInfo.getSupportedServiceNames`、`XStorable`、`XCloseable`、`XMultiServiceFactory.getAvailableServiceNames` |
| 5 | 三类加载与 PDF 导出 | PASS | docx 24633 B / xlsx 26897 B / pptx 17149 B，均含 `%PDF-` 签名、页数 1，耗时 15.9 / 29.6 / 25.1 ms |
| 6 | 关闭后重复执行 | PASS | 三类各 close 后立即再转换一次成功，无状态残留 |

原始矩阵记录为 `MATRIX RESULT version="26.2.7.2" product="LibreOffice" buildID="" filters=253 PASS`。

同一作业也通过了 `internal/uno` 的全部 `TestM2*` 与 `internal/engine` 的全部非破坏性集成用例，涵盖 FilterData、流式 IO、迭代器取消、ODF/OOXML 密码矩阵、多密码批量/流式、`XInteractionHandler` 密码与错密码回调、6 种真实容器探测、损坏 `.doc` 归类 IO 及加密 legacy `.doc` 交互加载。该 CI 作业跳过了 `TestIntegrationReconnectLifecycle` 与 `TestStabilityMidFlightDisconnect`，也未在 CI 上运行 1000 次长稳与三通道基准；**2026-12-11 本机 macOS arm64 已补齐这些项目**（见下文与 §2.1 / §3），两者互相独立，不混写为同一环境结论。

**v1.0 发布就绪补齐（2026-12-11）**：`lo-matrix` 新增两个阻断 step——稳定性/基准小值冒烟（`LO_TEST_STABILITY_N=20`、`LO_TEST_BENCH_N=5`，跑 `TestStabilityConversions` 与 `TestBenchChannels`）与 26.2.7.2 专属破坏性 step（端口 2003，**每个用例一个全新一次性实例**，跑 `TestIntegrationReconnectLifecycle` 与 `TestStabilityMidFlightDisconnect`）。CI 侧两个 step 已在 **2026-12-11 run `48779221869` / job `149962943148`（commit `ff59e09`）全绿**：小值冒烟 `STABILITY 20 conversions in 453.74 ms (44.1/s)`、`LO-side failures=0`，四通道 `BENCH` 全部完成且结束 `liveFiles=0`；破坏性 step 的 `TestIntegrationReconnectLifecycle`（1.14 s）与 `TestStabilityMidFlightDisconnect`（1.27 s，1/4 任务 `CONNECTION`/`op=load` 后重连恢复）均 PASS。

**历史首跑失败（保留备查，已修复）**：2026-12-11 run `48776675558` / job `149954225423` 中，小值冒烟通过、破坏性用例 1 通过（1.11 s），但用例 2 未启动——`wait_port_free` 等待 60 s 后报 `URP endpoint 2003 is still occupied`。根因是 Linux 上 `soffice` 启动器 fork 出的 `soffice.bin` 才是 URP 监听者，`spawnLO` 的清理只 kill 启动器，留下 orphan（作业日志 pid 6359）。已修复清理逻辑并给 CI step 增加防御性端口回收（见 §2.4 第 5 条）；修复后的新 run 全绿，不把首跑写成通过。

**本机 26.2.7.2 补齐（2026-12-11，W5，非 CI）**：官方 aarch64 dmg 下载完成并校验 SHA-256 `7bbacb5a6b9960e99a9632445c33cff03fe30f3128d5ce26193c12d3982772cc`（与官方 `.sha256` 一致），解压至 `/tmp/lo-262/app/LibreOffice.app`（**未覆盖 `/Applications` 下 26.8.3.1**），`soffice --version` = `LibreOffice 26.2.7.2 8d7f06143746b5cba8a2a22e6ebe1708753266c8`。本机在该版本上完成：1000 次长稳、三通道基准（N=50）、两个破坏性用例（各用全新一次性实例），全部 PASS；明细见 §2.1 / §3 / §2.2。本机未重跑 FR-16 六步矩阵（该部分仍以上述 CI 运行为准）。

### 1.3 26.2 分支 EOL 替换策略与历史背景（A3）

- 2026-11-15 M4 阶段本机 macOS 下载 26.2.7.2 官方 dmg 超时且国内镜像无历史归档，因此 M4/M5 先将 26.2.7.2 设为 CI 观测态。该作业在 2026-11-25（`378432d`，运行 `45537749556`）与 2026-12-10（`529b847`，运行 `48538321165`）均稳定通过。
- LibreOffice 官方 26.2 分支已于 2026-11-30 到达 EOL，26.8 分支预计 2027-06-13 EOL，下一个 27.2 分支尚未发布正式版。按决策 §6.27，在 27.2.0 正式发布前将 26.2.7.2 升级为 CI 硬门禁，以保留双大版本跨版本回归覆盖。
- 27.2.0 正式版发布并可从官方源获取后，按 A3 将 CI 矩阵切换为 `27.2.x` 与 `26.8.x`（由 26.8.x 接任兼容下限），届时撤下 26.2.x 作业并回填 27.2.x 实测记录。

### 1.4 CI 安装包来源与构建号核对

[CI 运行 `52687077978`](https://github.com/chaunsin/go-libreoffice-convert/actions/runs/52687077978) 中，两个 Linux 矩阵作业和 SSH 测试下载官方归档时均遇到 HTTP 500。归档下载或校验失败时，CI 现在转用官方稳定版镜像。镜像使用三段版本号，归档使用四段版本号。

2026-12-30，Linux 兼容性作业从 `26.2.7.2` 更新到同一发行版的 `26.2.7.3`，与官方 `26.2.7` 镜像的实际构建号一致。主线镜像 `26.8.3` 提供 `26.8.3.1`。矩阵在集成测试前核对 `soffice --version` 与作业指定的完整版本，版本不符即失败。§1.2 的旧构建记录保留为历史基线。

[下载脚本](../.github/scripts/download-libreoffice.sh)按平台和完整版本校验 SHA-256，更新矩阵时需同步核对官方 `.sha256` 文件。手动运行 CI 时可用 `lo268_url`、`lo262_url` 或 `lo_win_url` 指定同一安装包的镜像。显式指定地址后只访问该地址，校验失败会终止作业。`lo268_url` 同时用于主线矩阵和 SSH 测试。

## 2. 稳定性记录（AC-020 / FR-17 / A17）

### 2.1 1000 次连续转换门禁

`TestStabilityConversions`（单 Worker、单 endpoint、DOCX→PDF、每次独立输出）。

**运行标识（2026-12-11，最终 HEAD，v1.0 发布就绪 W6）**：本机 macOS arm64（darwin/arm64）、Go 1.27.5、LibreOffice 26.8.3.1；每次运行使用**全新**一次性实例；命令 `LO_TEST_ENDPOINT=<port> LO_TEST_STABILITY_N=<N> go test ./internal/engine -run 'TestStabilityConversions' -v -count=1`。

| 运行 | 实例 | N | 耗时 / 吞吐 | SDK 侧失败 | LO 侧失败 | staging 残留 | goroutine | `Metrics()` |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| A | 2005 | 1000 | 37.12 s / 26.9 次/s | 0 | 0 | 0 | 8 → 8 | started=1000 succeeded=1000 failed=0 spills=0 staged=0KB backpressure=0s live=0 |
| B | 2006 | 1000 | 34.65 s / 28.9 次/s | 0 | 0 | 0 | 7 → 7 | started=1000 succeeded=1000 failed=0 spills=0 staged=0KB backpressure=0s live=0 |
| C（趋势判别） | 2007 | 3000 | 104.02 s / 28.8 次/s | 0 | 0 | 0 | 7 → 7 | started=3000 succeeded=3000 failed=0 spills=0 staged=0KB backpressure=0s live=0 |

**内存曲线（A17 口径，每 50 次采样 `runtime.MemStats.HeapAlloc`）**：三次运行均呈 GC 锯齿——GC 后地板约 0.8–1.0 MB、GC 前峰值约 2.8–3.1 MB。3000 次趋势判别中，第 1000 次采样 3109 KB、第 1500 次回落到 1862 KB、第 2500 次回落到 993 KB、第 3000 次回到 3082 KB，**堆在固定区间内振荡，无单调持续增长**。首 1/3 与末 1/3 均值差分别为 +537 KB（A，+37.3%）、+993 KB（B，+53.6%）、+431 KB（C，+24.2%）。

**与 A17 当前发布判定的关系（如实记录）**：本次三次运行的观测峰值（2856 / 3012 / 3109 KB）、goroutine 与残留判定全部满足；N=3000 趋势判别显示无单调增长。首尾段均值差分别为 +37.3%、+53.6% 和 +24.2%，该值受 GC 采样相位影响，仅作为诊断数据保留，不作为跨环境硬门禁，也不据此判定存在内存泄漏。

**26.2.7.2 本机长稳（2026-12-11，W5，非 CI）**：本机 macOS arm64（darwin/arm64）、Go 1.27.5、LibreOffice 26.2.7.2（`8d7f06143746b5cba8a2a22e6ebe1708753266c8`），全新一次性实例 `127.0.0.1:2020`、独立 profile `/tmp/lo-262/profile-2020`。命令 `LO_TEST_ENDPOINT=127.0.0.1:2020 LO_TEST_SOFFICE=/tmp/lo-262/app/LibreOffice.app/Contents/MacOS/soffice LO_TEST_STABILITY_N=1000 LO_TEST_BENCH_N=50 go test ./internal/engine -run '^(TestStabilityConversions|TestBenchChannels)$' -v -count=1 -timeout 15m`（两个用例同一次 `go test` 调用，顺序为基准后长稳）。

| 运行 | N | 耗时 / 吞吐 | SDK / LO 侧失败 | staging 残留 | goroutine | 内存（首/末均值差，峰值） | `Metrics()` |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 26.2.7.2（2020） | 1000 | 83.64 s / 12.0 次/s | 0 / 0 | 0 | 7 → 7 | 2424 KB → 2685 KB（+261 KB / +10.8%）；采样峰值 3433 KB | started=1000 succeeded=1000 failed=0 spills=0 staged=0KB backpressure=0s live=0 files |

内存曲线同样呈 GC 锯齿：GC 后地板约 0.7–1.0 MB、峰值约 2.4–3.4 MB（第 250 次采样 3433 KB，第 300 次回落 911 KB），无单调增长。该运行满足 A17 建议四项口径（峰值 3433 KB < 4 MB、首尾差 +10.8% ≤ 15%、goroutine +0、残留 0）。吞吐约 12.0 次/s，明显低于同机 26.8.3.1 的 26.9–28.9 次/s；这是版本差异观测，不作性能回归判定（测试内容相同、机器与 Go 版本相同，未做多次重复采样）。

**M4 历史基线（2026-11-15，保留备查）**：1000 次 / 27.04 s（37.0 次/s）、goroutine 5 → 5、首 1/3 均值 1804 KB → 末 1/3 均值 2031 KB（+227 KB / +12.6%）、峰值 3208 KB、残留 0。

### 2.2 FR-17 故障场景覆盖

| 场景 | 覆盖测试 | 结果 | 本轮复测（2026-12-11，最终 HEAD） |
| --- | --- | --- | --- |
| 连续 1000 次转换 | `TestStabilityConversions` | PASS | ✅ 两次 N=1000 + 一次 N=3000 趋势判别，见 §2.1 |
| 多 Worker 并发 | `TestStabilityConcurrentMultiWorker`（2 endpoints × 100 任务） | PASS | ✅ 全新双实例（2010 / 2011）通过 |
| 损坏文件 | `TestIntegrationBatchWithCorruptItem`（M3，合法 zip 含非文档条目） | PASS | ✅ 随非破坏性回归通过 |
| 超大文件 | `TestStabilityOversizedInput`（MaxInputSize / MaxTempFileSize 双路径） | PASS | ✅ 通过（URP 前拒绝、无残留、Worker 可复用） |
| 密码保护文件 | `TestIntegrationEncryptedDocument`（M3，返回 `ErrEncryptedDocument` 且不挂起） | PASS | ✅ 随非破坏性回归通过 |
| 输出目录不可写 | `TestIntegrationUnwritableOutputDir`（AC-010） | PASS | ✅ 随非破坏性回归通过 |
| Runtime 被强制终止 | `TestIntegrationReconnectLifecycle` | PASS | ✅ 独立一次性实例通过 |
| 转换中 TCP 断开 | `TestStabilityMidFlightDisconnect`（4 任务飞行中 kill） | PASS | ✅ 独立一次性实例通过（1/4 任务 `CONNECTION` / `op=load`，respawn 后重连恢复） |
| 超时后残留任务 | `TestStabilityTimeoutResidue`（可取消背压等待触发 TIMEOUT） | PASS | ✅ 通过（无残留、Worker 可复用） |
| 内存持续增长 | §2.1 曲线 | PASS（无单调增长） | ✅ N=3000 判别无单调增长；首尾均值差仅作诊断数据 |
| 同一输入反复转换 | `TestStabilityConversions` | PASS | ✅ 同 §2.1 |

> 诚实边界：`TestStabilityMidFlightDisconnect` 在 4 个任务飞行中 kill，任务所处阶段不固定（实测 `op=load` 报 `CONNECTION`，另一路 `WORKER_UNAVAILABLE` 属 FR-09 等待任务结局之一）；不宣称「精确在 URP 调用中途断链」，但覆盖「kill 发生在任务飞行中」与「无 hang/panic + 恢复」。

**26.2.7.2 本机破坏性用例（2026-12-11，W5，非 CI）**：运行标识同 §2.1 的 26.2.7.2 长稳（macOS arm64 / Go 1.27.5 / LibreOffice 26.2.7.2 / 2026-12-11）。两个用例各用一个全新一次性实例（端口 `2021`，profile `/tmp/lo-262/profile-2021` 与 `/tmp/lo-262/profile-2021b`），env `LO_TEST_ENDPOINT=127.0.0.1:2021`、`LO_TEST_SOFFICE=/tmp/lo-262/app/LibreOffice.app/Contents/MacOS/soffice`，`go test ./internal/engine -run '^TestIntegrationReconnectLifecycle$|^TestStabilityMidFlightDisconnect$' -v -count=1`（分别执行）。结果均 PASS：`TestIntegrationReconnectLifecycle` 2.74 s（kill 原实例后 `spawnLO` 拉起新实例）；`TestStabilityMidFlightDisconnect` 2.65 s（`kill` 后 1/4 任务以 `CONNECTION` / `op=load` 失败，重连恢复，无 hang/panic）。CI 侧 26.2.7.2 专属破坏性 step 也已在 run `48779221869` 通过，本机结果与 CI 结论分别记录。

### 2.3 暂存配额相互等待（M4 历史基线）

M4 按块申请暂存配额。实测总配额 8 KiB、并发两个各 5 KiB 输入时，两个任务各持有部分配额并等待剩余空间，直至各自超时。当时的基准报告 D 行用占位者 20 ms 后释放的方式测量背压。

2026-12-13 改为分阶段预留和可取消等待。现行规则见[流式处理 §4](streaming.md#4-临时文件与配额ac-029)，实测见本文 §8。

### 2.4 v1.0 发布就绪复测的发现与处置（2026-12-11）

1. **基准用例被 2026-12-11 破坏性变更打破（已修，仅测试侧）**：`TestBenchChannels` 的三个数据形态通道共用同一输出目录与同名目标，在「目标已存在且未开启 Overwrite 即拒绝」（`refuseExistingDest`）落地后，第二个通道首个任务即 `INVALID_REQUEST`。该用例自 M4 起未重跑，问题潜伏至本轮。修复为每通道独立输出子目录（`channelDir`），测量口径不变，不涉及任何运行时行为。
2. **破坏性用例不可共用一次实例（CI step 已修）**：`spawnLO` 注册 `t.Cleanup` 回收自己拉起的进程，前一个破坏性用例结束时端点已无监听者，后一个在 `New()` 阶段即 `connection refused`（本地实测复现）。`lo-matrix` 破坏性 step 已改为**每个用例一个全新一次性实例**（端口 2003、profile 按用例名区分、起实例前等待端口释放）。
3. **scratch 实例复用会导致加载挂起（运行约定，非缺陷）**：复用带有残留打开文档的实例时，`loadComponentFromURL` 对同一文档 URL 会无限阻塞（无 InteractionHandler 时 LO 不再返回），表现为 `context deadline exceeded`。对照实测：被污染实例上 `internal/uno` 300 s 超时失败（`TestM2LoadStoreClose` 120 s、`TestM2ConvertOfficeDocumentsToPDF/Writer` 179.96 s），**完全相同的命令**在全新实例上 `ok 0.310 s`；同一被污染实例上 `internal/engine` 仍可正常推进，说明并非实例整体卡死。结论：每次运行必须使用全新 profile + 独立端口的一次性实例（见 §5 约定）。
4. **A17 首尾均值差口径调整（已收口）**：见 §2.1——三次运行首尾均值差 +24% ~ +54%，原因是采样点处于不同 GC 相位。N=3000 判别显示堆在固定区间锯齿振荡、无单调增长，峰值、goroutine 与残留判定全部满足。发布判定已将首尾均值差降为诊断数据，使用无单调增长、峰值、goroutine 和残留四项硬条件。
5. **Linux 上 `spawnLO` 清理留下监听进程（CI 首跑暴露，已修）**：2026-12-11 CI run `48776675558` 的破坏性 step 中，第一个用例 PASS 后端口 2003 仍被占用 60 s，第二个用例无法起实例。根因是 Linux `soffice` 启动器 fork 的 `soffice.bin` 才是 URP 监听者，原 `t.Cleanup` 只 kill 启动器。已将监听 PID 发现/回收抽成公共辅助函数，`spawnLO` 清理时按端口 kill 真实监听者并等待端口关闭；CI step 另加 `release_port` 防御性回收并输出 warning（不静默跳过）。本机 26.2.7.2 两用例复测均 PASS 且端口释放；CI 新运行 `48779221869`（commit `ff59e09`）上两个破坏性用例均 PASS，作业全绿。
6. **`TestCallContextCancel` 偶发竞态（CI 复跑暴露，已修，仅测试侧）**：run `48781293687` 在 Go 1.26.x `-race` 下报 `expired = 1 after a late reply, want 0`。根因是对等端写入 late reply 后立刻断言连接状态，而 URP 读取在独立 goroutine 上异步处理；写入返回不代表状态表已更新。已加 `waitForCondition` 等待 `waiters`/`expired` 清空后再断言，不改运行时；本地 `-count=100` 竞态复测通过，CI run `48782088339`（commit `0e02f01`）七作业全绿、无 annotations。

## 3. 资源上界基准（AC-030）

**M4 历史基线（2026-11-15）**：对照表与方法学结论见 `docs/reports/m4-bench-report.md`；结论要点：三条调用形态（磁盘源 / 全量内存 / 流式）私有 staging 目录峰值均为 1 个在册文件、结束均为 0；背压等待在配额压力场景实测 1.006 s 累计且可被 ctx 取消；流式路径存在可测资源上界。2026-12-11 复测背压等待为 998 ms，见下文与 §8。

**2026-12-11 最终 HEAD 复测（W6）**：本机 macOS arm64、Go 1.27.5、LibreOffice 26.8.3.1、全新一次性实例 `127.0.0.1:2005`；命令 `LO_TEST_ENDPOINT=127.0.0.1:2005 LO_TEST_BENCH_N=50 go test ./internal/engine -run 'TestBenchChannels' -v -count=1`。

| 通道 | 任务 | 峰值堆 | 峰值在册文件 | spills | staged | 背压等待 | 单任务耗时 | 结束时 live 文件 / 字节 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| A_disk_source | 50 | 2841 KB | 0 | 0 | 0 KB | 0 s | 35.1 ms | 0 / 0 |
| B_full_memory | 50 | 2792 KB | 1 | 50 | 247 KB | 0 s | 37.2 ms | 0 / 0 |
| C_stream_pipe | 50 | 2730 KB | 1 | 50 | 247 KB | 0 s | 37.4 ms | 0 / 0 |
| D_quota_pressure | 50 | 3503 KB | 1 | 50 | 247 KB | 998 ms | 57.1 ms | 0 / 0 |

结论与 M4 一致：三条调用形态的私有 staging 峰值上界仍为 1 个在册文件、结束均为 0；配额压力场景背压等待累计 998 ms（可被 ctx 取消），流式路径资源上界可测。

**26.2.7.2 本机基准（2026-12-11，W5，非 CI）**：运行标识同 §2.1 的 26.2.7.2 长稳（同一 `go test` 调用，实例 `127.0.0.1:2020`，Go 1.27.5 / macOS arm64），`LO_TEST_BENCH_N=50`，`TestBenchChannels` 先执行并 PASS。

| 通道 | 任务 | 峰值堆 | 峰值在册文件 | spills | staged | 背压等待 | 单任务耗时 | 结束时 live 文件 / 字节 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| A_disk_source | 50 | 2758 KB | 0 | 0 | 0 KB | 0 s | 86.0 ms | 0 / 0 |
| B_full_memory | 50 | 2657 KB | 1 | 50 | 247 KB | 0 s | 84.0 ms | 0 / 0 |
| C_stream_pipe | 50 | 2696 KB | 1 | 50 | 247 KB | 0 s | 84.0 ms | 0 / 0 |
| D_quota_pressure | 50 | 3351 KB | 1 | 50 | 247 KB | 995 ms | 128.3 ms | 0 / 0 |

结论与 26.8.3.1 一致：三通道私有 staging 峰值均为 1 个在册文件、结束均为 0；配额压力场景背压等待累计 995 ms。耗时明显高于 26.8.3.1（例如 A 通道 86.0 ms 对 35.1 ms），作为版本观测如实记录，不判为回归（无重复采样，不控制 LO 版本外的变量）。

**测试侧修复（2026-12-11）**：`TestBenchChannels` 三通道共用输出目录与同名目标导致在 `refuseExistingDest` 落地后失败，已改为每通道独立输出子目录（`channelDir`），测量口径不变；详见 §2.4 第 1 条。

## 4. 质量门

`make check`（lint-config / build / test（含 **race**）/ **cover-check ≥85%** / lint）→ **0 issues**；真实 Runtime 集成 race、M3 回归与全部 M4 套件均通过。唯一直接第三方依赖为 `golang.org/x/crypto`（SSH transport；间接依赖 `golang.org/x/sys`）、`CGO_ENABLED=0` 约束未改动（AC-012 属 M5）。

**M5 补充（2026-11-15，2026-12-11 更新）** AC-012 已由 `make cross` 本机与 CI 验证（六平台 `CGO_ENABLED=0` 交叉编译），记录见 `docs/reports/ac-012-purego.md`。26.2.7.2 实测结果已回填 §1.2，当时 CI 矩阵中的 26.8.3.1 与 26.2.7.2 均为硬门禁。（2026-12-15：静态检查脚本与 `make purego` 已移除，纯 Go 约束以 `CGO_ENABLED=0` 构建通过为准。）

**M6 交互能力补充（2026-11-20，2026-12-11 更新）** URP 双向回调（导出 `XInteractionHandler` → LO 反向 `handle` → 程序化应答）在 26.8.3.1（本机与 CI）及 26.2.7.2（CI 运行 `48538321165`）上均已实测通过。加密 ODT 与加密 legacy `.doc` 经策略注入成功转换，错密码由 `PASSWORD_REENTER` 精确区分为 `WRONG_PASSWORD`，截断的 legacy `.doc` 归类为 `IO`。CFB 兜底探测的正式基准、真实 LO 容器矩阵与降级条件见 `docs/reports/m6-interaction-report.md`。**R4 收口（2026-12-11）**：旧 Runtime 不支持导出对象协商的版本区间不再作为待实测项——**24.x / 25.x 不在支持矩阵内，不承诺导出对象协商，也不承诺降级兜底可用**（沿用 PRD A3）；AC-040 状态相应由「有条件通过」收口为「通过（范围外版本不承诺）」。降级路径本身在支持矩阵内（26.8.x / 26.2.x）已实测可用。

**加密文档能力补充（2026-11-15，2026-12-11 更新）** ODF（writer8 + Password）与 OOXML 加密包（MS Word 2007 XML + Password）在「无密码 / 错密码 / 正确密码」六种组合中均只有正确密码加载成功，多文件不同密码的 `ConvertBatch` 与 `ConvertStream` 全部通过。上述用例已在 26.8.3.1（本机与 CI）及 26.2.7.2（CI 运行 `48538321165`）验证通过，详见 `docs/decisions-and-open-questions.md` §6.10。

**26.2.7.2 本机补齐（2026-12-11，W5）** 官方 dmg 校验一致后，本机完成 1000 次长稳（0 失败、无残留、goroutine 7→7、首尾均值差 +10.8%、峰值 3433 KB）、三通道基准（N=50，全部结束 live=0）与两个破坏性用例（各自独立实例，均 PASS）。数据见 §2.1 / §2.2 / §3，均为**本机实测**。`lo-matrix` 的 26.2 小值冒烟与破坏性 step 另已在 CI run `48779221869` 全绿（见 §1.2），两者环境独立，不混写。

**Action 运行时告警清理与最终 CI（2026-12-11）**：CI 首轮全绿运行 `48779221869` 仍带 `Node.js 20 is deprecated … actions/cache@v4` 注解告警。已把 `actions/cache` 升至 `v6`、`actions/github-script` 升至 `v9`（均为 `node24`），run `48780516774`（commit `a7350a6`）复跑全绿且无 ANNOTATIONS，Windows MSI 缓存仍命中（`Cache hit for: lo-msi-26.8.3.1-22630e316794f8fb`）。随后修复 §2.4 第 6 条的测试竞态，**2026-12-11 基线最终 CI run `48782088339`（commit `0e02f01`）七作业全绿、无 annotations**（后续验证见 §7 2026-12-12 与 §8 2026-12-13）。

**v1.0 发布就绪最终门（2026-12-11，最终 HEAD）** `make check` → **0 issues**（语句覆盖率 90.6%，门禁 85%）；`make cross` → **PASS**（六平台 `CGO_ENABLED=0` 交叉编译）；外部 import 冒烟（`go mod tidy` + `go build ./...`）→ **通过**。`windows-smoke` 与 `ssh-e2e` 两个 CI 阻断作业已在 **run `48779221869`（commit `ff59e09`）实测通过**：Windows 作业 `TestWindowsSmoke`（9.11 s）、`TestWindowsSmokeSDKOwnedStaging`（1.41 s）、`TestReplaceFileWindowsExistingTarget`、`TestSyncDirWindows` 全 PASS（选用 `soffice.com`）；SSH 作业 `TestSSHE2E` 2.24 s，四个子路径（隧道转换、host key 不匹配、未授权私钥、转发被拒）全 PASS。本机仍无 Windows 真机、非 root 无法初始化 sshd，故两者均未本地实测；CI 结论不等于本机结论。`GOOS=windows` 交叉 lint：本轮新增的 `windows_smoke_test.go` 与 `internal/engine/output_windows_test.go` 为 0 问题；既有 `internal/platform/process_windows_test.go` 仍有 3 处 `wsl_v5` 历史问题（CI 质量门不覆盖 `GOOS=windows`，本轮按最小改动原则未触碰）。

## 5. 复现命令

```sh
# scratch 实例（一次性，独立 profile/端口；不得指向用户进程）
soffice --headless --norestore --nodefault --nofirststartwizard \
  '-env:UserInstallation=file:///tmp/lo-profile' \
  '--accept=socket,host=127.0.0.1,port=2008;urp;StarOffice.ComponentContext'

LO_TEST_ENDPOINT=127.0.0.1:2008 go test ./internal/engine -run TestVersionMatrix -v
LO_TEST_ENDPOINT=127.0.0.1:2008 go test ./internal/engine -run TestStabilityConversions -v   # 1000 次
LO_TEST_ENDPOINT=127.0.0.1:2008 LO_TEST_ENDPOINTS=127.0.0.1:2008,127.0.0.1:2009 \
  LO_TEST_BENCH_N=50 go test ./internal/engine -run TestBenchChannels -v

# 26.2.7.2 本机实测（需先解压官方 dmg 到 /tmp/lo-262/app，单独 profile/端口）
LO_TEST_ENDPOINT=127.0.0.1:2020 \
  LO_TEST_SOFFICE=/tmp/lo-262/app/LibreOffice.app/Contents/MacOS/soffice \
  LO_TEST_STABILITY_N=1000 LO_TEST_BENCH_N=50 \
  go test ./internal/engine -run '^(TestStabilityConversions|TestBenchChannels)$' -v -count=1
make check
```

> kill 类测试（`TestStabilityMidFlightDisconnect` / `TestIntegrationReconnectLifecycle`）会杀掉端口监听者，须单独指向一次性实例、最后运行。

> **实例生命周期约定（2026-12-11 实测确认）**
> 1. 每次运行都必须使用**全新**的一次性实例（全新 profile 目录 + 独立端口）。复用带有残留打开文档的实例时，`loadComponentFromURL` 对同一文档 URL 会无限阻塞（无 InteractionHandler 时 LO 不再返回），表现为 `context deadline exceeded`。本轮实测对照：被污染实例上 `internal/uno` 300 s 超时失败，完全相同的命令在全新实例上 0.31 s 通过。
> 2. `TestIntegrationReconnectLifecycle` 与 `TestStabilityMidFlightDisconnect` **不能共用一次实例**：`spawnLO` 注册 `t.Cleanup` 回收自己拉起的进程，前一个用例结束时端点已无监听者，后一个用例在 `New()` 阶段即 `connection refused`。每个破坏性用例需要各自一个全新实例（CI 破坏性 step 已按此实现）。
> 3. `lsof` 是必需依赖（`exec.LookPath("lsof")`，缺失即 `t.Fatalf`，不 Skip）。
> 4. Linux 上 `soffice` 启动器与 URP 监听者（`soffice.bin`）不是同一进程：清理一次性实例时必须按端口定位并 kill 真实监听者，只 kill 启动器会留下 orphan 占用端点（2026-12-11 CI 首跑实测，见 §2.4 第 5 条）。

## 6. 平台与传输边界（2026-12-11 历史基线，后续验证见 §7 和 §8）

**Windows（CI 已验证，run `48779221869`）**：`windows-smoke` 阻断作业与 `TestReplaceFileWindows*` / `TestSyncDirWindows` 全部 PASS（`TestWindowsSmoke` 9.11 s、`TestWindowsSmokeSDKOwnedStaging` 1.41 s）。本机无 Windows 真机，未本地实测。已知限制：`GracefulSignal` 在 Windows 上直接 Kill（无 Job Objects），进程树不回收 `soffice.bin`；`syncDir` 仅保证 payload 落盘；`replaceFile` 的 `os.ErrExist` 降级分支未观测到，代码保留但不得宣称已实测。CI 选用 `soffice.com`（控制台子系统，`cmd.Wait()` 可观察真实生命周期），`--version` 实测 `LibreOffice 26.8.3.1 861effc…`；`soffice.exe` 本轮未实测，见 `docs/release.md` §5。

> 历史基线指针（2026-12-15）：上述「无 Job Objects、进程树不回收 `soffice.bin`」为 2026-12-11 历史限制，已被 §7（2026-12-12）取代——Windows Standalone 现使用 Job Object 回收进程树，并已在 Windows 真机验证进程树关闭、RSS 回收等（见 §7、[SPEC-006 §12 当前验证状态](spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12) 与 `docs/sdk-guide.md` §9）。原始记录保留备查。

**Remote SSH（CI 已验证，run `48779221869`）**：`ssh-e2e` 阻断作业（真实 sshd + 端口 2004 的真实 LibreOffice，覆盖正常转换、host key 不匹配、认证失败、转发被拒四类路径）。本机非 root 无法完成 sshd 沙箱初始化（`ssh_sandbox_child: sandbox_init: Operation not permitted`），未本地实测；隧道层已有 `transport/ssh_test.go` 的进程内服务端单测覆盖，不构成端到端证据。CI 作业显式设置 `LO_TEST_SSH_ADDR` / `LO_TEST_SSH_USER` / `LO_TEST_SSH_KEY` / `LO_TEST_SSH_KNOWN_HOSTS` / `LO_TEST_REMOTE_ENDPOINT`（缺失即失败，不 Skip）；`TestSSHE2E` 2.24 s，四个子路径全部 PASS。

> 补充验证（2026-12-12）：§7 的 SSH CI 作业在独立挂载命名空间中隐藏 SDK 输入路径，仍通过实际 SSH 隧道完成转换与传输；上述本机无法初始化 sshd 沙箱的记录保留为 2026-12-11 历史基线。

**M4 数据溯源**：§2.1 的 M4 基线由 2026-12-11 最终 HEAD 数据替换；M4 原始完整表格保留在基线提交 `0661eb4` 的 `docs/compatibility.md`，本文件仅保留一行历史基线摘要并标注日期。

## 7. 首发扩展范围本机验证（2026-12-12）

环境为 macOS arm64、Go 1.27.5，基线提交 `2193742` 加当前工作区的首发扩展。每次使用独立 LibreOffice profile 和端点。

| LibreOffice | 已通过的实测 |
| --- | --- |
| 26.8.3.1 (`861effc5`) | DOCX、XLSX、PPTX 的 UNO 流回调转 PDF、文本提取和首页预览。租用前已知断开的连接可换空闲 Worker 重试。连续 1000 次转换全部成功，goroutine 8→8，暂存残留为 0。四类基准各 50 次。重连生命周期、任务执行中断链和超时清理通过 |
| 26.2.7.2 (`8d7f0614`) | 同样通过三类文档、首次派发前重试、1000 次长稳、四类基准各 50 次，以及重连、执行中断链和超时清理 |
| 26.8.3.1 补充 | Unix pipe、Standalone RSS 排空重启并重连、HTTP 返回有效 PDF、Prometheus 计数以及 OpenTelemetry Collector 0.167.0 向本地 OTLP/HTTP 接收端转发均通过 |

UNO 流回调消除了 SDK 文件暂存。LibreOffice 的 PDF 过滤器仍使用自身临时文件，见官方 core `34554daa` 的 `filter/source/pdf/pdffilter.cxx`。最终发布矩阵仍须使用 27.2 正式版与 26.8 在同一候选提交验收。

验证分支提交 `8e7aec1` 的 GitHub Actions run `48945540796` 七作业通过。Windows 真机覆盖转换、进程树关闭、RSS 回收、named pipe、锁定目标保留旧内容。Linux 两条版本线的真实测试和 Unix pipe 通过。SSH 作业在独立挂载命名空间中隐藏 SDK 输入路径，仍通过实际 SSH 隧道转换与传输。

## 8. 并发与资源复测（2026-12-13）

在 macOS arm64、Apple M5、Go 1.27.5 上，对比基于 `2193742` 的首发扩展工作区优化前快照和优化后的本地代码。两侧使用同一份 `testdata/sample.docx`（5,062 字节）、LibreOffice 26.8.3.1、两个 Standalone Worker 和默认暂存设置。每轮并发转换 10 对 Reader 输入，PDF 输出写入 `io.Discard`。表中为 `benchstat` 汇总的 10 轮中位数，配额等待为两个任务的累计值。

| 指标 | 优化前 | 最终复测 | 变化 |
| --- | ---: | ---: | ---: |
| 每对转换耗时 | 62.84 ms | 50.81 ms | −19.15% |
| 每对配额等待 | 30.97 ms | 15.84 ms | −48.85% |
| 每对分配字节 | 405.3 KiB | 331.1 KiB | −18.30% |
| 单独复制 64 KiB 导出文件耗时 | 16.17 µs | 14.66 µs | −9.35% |
| 单独复制 64 KiB 导出文件分配字节 | 96.55 KiB | 64.49 KiB | −33.21% |

默认配额允许两个 Reader 同时读取和加载。两个非空输入加两份 512 MiB 导出预算超过 1 GiB，因此导出仍需轮流申请空间。复测命令中的 `LO_TEST_SOFFICE` 指向本机安装的可执行文件。

```sh
LO_TEST_SOFFICE=/Applications/LibreOffice.app/Contents/MacOS/soffice \
  go test . -run '^$' -bench '^BenchmarkConcurrentReaderConversions$' -benchtime=10x -count=10 -benchmem
go test ./internal/engine -run '^$' -bench '^BenchmarkCopyExport$' -benchtime=300ms -count=10 -benchmem
```

`TestStabilityConversions` 使用单 Worker 和路径输入，独立 profile 每 50 次采集 Go 堆。各轮 SDK 与 LibreOffice 失败均为 0，暂存文件残留为 0，goroutine 均为 7 → 7。

| 版本 | 成功次数 | 转换耗时 | 采样堆峰值 | 首段 / 末段堆均值 |
| --- | ---: | ---: | ---: | ---: |
| 26.8.3.1 | 1,000 | 33.84 s | 3,012 KiB | 1,786 / 2,124 KiB |
| 26.2.7.2 | 1,000 | 83.40 s | 2,945 KiB | 1,557 / 2,561 KiB |
| 26.2.7.2 趋势复测 | 3,000 | 250.36 s | 3,339 KiB | 2,575 / 2,348 KiB |

26.2.7.2 的 1,000 次测试末段均值较高。追加 3,000 次时，堆占用在第 700 和 2,350 次分别回落到 914 和 934 KiB，符合 §2.1 的 GC 波动特征。

- 两条开发版本线均在 `-race` 下通过真实文档转换、按段落抽取（含文首连续表格、空段和手动换行）、嵌套组合形状、首页预览、RSS 回收、派发前重试和超时清理。Unix pipe 和断链重连另行通过。两个断链用例各使用独立实例，退出后核验监听端口已释放。
- 26.8.3.1 的 `serve --workers 2` 在慢上传、暂停下载 2,243,109 字节 PDF 时仍能完成另一请求。两个执行槽位和两个队列位置都占用时返回 429，健康检查返回 204，超大输入返回 413，完成后暂存归零。
- 本地 `make check` 在 Go 1.26.0 和 1.27.5 均通过，语句覆盖率分别为 85.7% 和 85.8%。`make cross` 及 Windows amd64 测试二进制交叉编译通过。外部 Go 1.26.0 模块通过本地 `replace` 导入工作区 SDK 并完成纯 Go 构建。Windows 新增的非自管对端退出测试待真机 CI 执行。发布矩阵仍按 [SPEC-006 §12](spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12) 验收。

### 8.1 审查修复复测（2026-12-13）

在同一工作区继续复测，使用独立 profile 和本机回环端点。26.8.3.1 与 26.2.7.2 均通过带竞态检测的转换矩阵、密码交互、RSS 重启、并发转换和超时清理。补充验证覆盖以下场景。

| 场景 | 实测结果 |
| --- | --- |
| CLI 与 HTTP/1.1 | 传输中关闭服务，在线客户端收到 503。停顿上传触发 1 秒任务期限，两版本均约 1.004 秒收到 504。超时或主动断开后下一份 DOCX 转 PDF 成功。MathML 公式提取返回 `UNSUPPORTED_FORMAT` |
| SSH 文件输出 | 复用仓库进程内 SSH 测试服务，转发到真实 LibreOffice。预先占满 1 MiB 配额，路径输出等待期间取消，旧文件完整。释放配额后成功输出 PDF，暂存计费归零。跨主机隔离验证见 §7 |
| 认证与远端引用 | 通过 UNO 加载本机测试端点，GET 返回 401。先选择 Retry、再选 Abort，拒绝后同一会话仍能查询桌面组件。连续 5 次密码回调记录到 5 次密码接口释放、10 次基础 continuation 释放、5 次请求释放 |
| 文件提交与输入错误 | 在 64 MiB 临时输出写完、发布前取消，连续 3 次保留旧目标。复合 EOF 和校验错误由 `TestStagePreservesReadErrorAlongsideEOF` 验证 |
| RSS 健康仲裁 | `TestRSSProbeFailureThreshold` 用可控探针验证阈值为 2 时，定时采样和任务归还后均在第二次连续失败时重连。故障摘除后首次探测失败即重连 |

修复后 `make check` 在 Go 1.26.0 和 1.27.5 上的语句覆盖率分别为 86.4% 和 86.5%，lint 和 race 通过。`make cross` 与 Windows amd64 测试二进制交叉编译通过。

<a id="bounded-stream-reconnect-2026-12-13"></a>

### 8.2 流式背压和重连复测（2026-12-13）

在 macOS arm64 上验证基于 `2193742` 的本地工作区。Go 1.27.5 修改前的 `make cover-check` 为 86.4%。修改后 Go 1.26.0 与 1.27.5 的 `make check` 均通过，语句覆盖率均为 86.7%，lint 为 0 项。`make cross` 及 Windows amd64 全包测试二进制交叉编译通过。

| 回归用例 | 修改前 | 修改后 |
| --- | --- | --- |
| `TestConvertStreamSlowFirstRequest`，2 个 Worker，预取 1 项 | 首项阻塞时已读完 6 项 | 只接收 3 项，解阻后依次返回全部 6 项 |
| `TestConvertStreamValidationBackpressure`，1 个 Worker，默认预取 2 项 | 首项阻塞时已读完 8 项 | 只接收 3 项，最终只计入 1 次转换 |
| `TestReconnectBackoffSequence`，初始等待 1 s，倍数 2 | 3 次重连分别在 0、2、6 s 启动 | 分别在 0、1、3 s 启动，耗尽后保留拨号错误 |
| `TestReconnectTotalWindowBoundsIO`，总窗口 150 ms | 阻塞拨号等待 15 s，阻塞探测等待 5 s | 两种情况均在 150 ms 结束，探测失败时释放新会话 |

表中时序由 `testing/synctest` 虚拟时钟控制。Go 1.26.0 下对流式窗口、取消、重连、URP 迟到回复、握手和进程监督的定向测试执行 `-race -count=100`，全部通过。§2 记录的 `TestCallContextCancel` 现通过 `synctest.Wait()` 等待读取完成，握手测试直接等待协商完成信号。

使用 Go 1.27.5 和独立的本机无界面实例，LibreOffice 26.8.3.1（252 个 Filter）及 26.2.7.2（251 个 Filter）各通过 31 个 `TestM2`、`TestVersionMatrix` 和非破坏性 `TestIntegration` 顶层测试，另各通过一次独立的 `TestIntegrationPipe`。两个版本均通过 100 项慢消费、不同密码的有序转换、提前结束迭代、RSS 回收及并发转换。CLI 通过本机管道读取 `~/` 下的 DOCX，`preview` 生成带 PDF 签名的文件，`extract` 返回含非空文本的 JSON 数组。

本轮未重跑破坏性断链、跨主机 SSH、Windows 实机或 1000 次长稳测试，也未运行 GitHub Actions。
