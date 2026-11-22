# 兼容性与稳定性记录（M4 / AC-019、AC-020、AC-030）

> 生成日期：2026-11-15　|　依据：`docs/spec/spec-003-m4-stability-matrix-bench.md`、PRD A3/A17、FR-16/FR-17。
> 测试机：macOS arm64，Go 1.27.4，LibreOffice 26.8.3.1；scratch 实例均为 headless + 独立 profile + 独立端口，用户既有进程未触碰。
> 复现入口：`internal/engine/matrix_test.go`、`internal/engine/stability_test.go`、`internal/engine/bench_test.go`。

## 1. 版本矩阵（AC-019 / FR-16 / A3）

矩阵定义（A3）：v1.0 = **26.8.x（主）+ 26.2.x（兼容下限）**；已停止维护的 24.x/25.x 不纳入、不宣称兼容。**未验证版本不得宣称兼容。**

| 版本 | 状态 | 依据 |
| --- | --- | --- |
| **26.8.3.1** | ✅ **实测 PASS** | `TestVersionMatrix` FR-16 六步全部通过，见下表 |
| **26.2.x** | ⚠️ **未验证（待 CI）** | 本机未获得可运行的官方发行包，未跑任何用例；**不宣称兼容**。M5 已交付 `.github/workflows/ci.yml` 的 `lo-matrix` 观测态 job（26.2.7.2 官方 Linux 包 URL 已验证可达），结果待首次 CI 运行后人工回填本表 |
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

### 1.2 26.2.x 未验证的原因（如实登记）

- 官方归档 `downloadarchive.documentfoundation.org/libreoffice/old/26.2.7.2/mac/aarch64/LibreOffice_26.2.7.2_MacOS_aarch64.dmg` 返回 HTTP 200（资源存在），但实测 540 s 仅下载约 5 MB，`curl` 超时（exit 28）；按此速率无法在本轮完成约 300 MB 的下载。
- 国内镜像（TUNA `/libreoffice/libreoffice/old|26.2.7.2|src`、USTC `/tdf/libreoffice/old|26.2.7.2`）对应路径均为 404，未同步历史版本归档。
- 按 A3「实际矩阵以 CI 可获得的官方发行包为准」，**26.2.x 保持未验证**；M5 的 `.github/workflows/ci.yml` 已配置 26.2.7.2 观测态 job（`continue-on-error`，不自动改写文档），首次 CI 运行后须把 `MATRIX RESULT` 记录（版本/日期/机器/六步结果）人工回填本表，只有明确通过后才可去掉观测标记、升级为硬门禁；在此之前 README/文档不得写「兼容 26.2.x」。
- CI 的 `workflow_dispatch` 支持 `lo268_url` / `lo262_url` 覆盖官方包地址，便于镜像不可达时复跑；26.8.3.1 与 26.2.7.2 的 Linux x86_64 deb 归档 URL 均已在 2026-11-15 验证可达（302/206）。

## 2. 稳定性记录（AC-020 / FR-17 / A17）

### 2.1 1000 次连续转换门禁

`TestStabilityConversions`（单 Worker、单 endpoint、DOCX→PDF、每次独立输出）：

| 指标 | 实测值 | 判定 |
| --- | --- | --- |
| 连续转换 | **1000 次 / 27.04 s（37.0 次/s）** | 完成 |
| SDK 侧失败 | **0**（无 Worker/连接泄漏、无 panic、无协议错误） | PASS |
| LO 侧失败 | **0**（单独归类计数） | PASS |
| 临时文件残留 | 私有 staging 目录 **0** 个文件（另含 50 次重复输入后再查仍为 0） | PASS |
| goroutine | 基线 5 → 结束 5（增长 0，阈值 ≤ +5） | PASS |
| `Metrics()` | started=1000、succeeded=1000、failed=0、live=0 | 一致 |
| `go test -race ./...` | make check 与真实 Runtime 集成 race 均无数据竞争 | PASS |

**内存曲线（A17 实测报告）**：每 50 次采样 `runtime.MemStats.HeapAlloc`。曲线呈 GC 锯齿：约 0.8 MB（GC 后）→ 3.2 MB（GC 前）周期往复，GC 次数 1→5；首 1/3 均值 1804 KB，末 1/3 均值 2031 KB，差 **+227 KB（+12.6%）**，源于采样相位落在锯齿不同位置，**无单调持续增长**。峰值 3208 KB。

**A17 阈值（M4 实测后写入兼容性记录，仅适用本机基线）**：单 Worker 1000 次转换，建议以「HeapAlloc 峰值 ≤ 4 MB、首尾段均值差 ≤ 15%、goroutine 增长 ≤ 5、临时文件残留 = 0」作为回归门槛；更换机器/Go 版本/LO 版本应在新基线上重新标定，不得把本机数字当跨版本硬指标。

### 2.2 FR-17 故障场景覆盖

| 场景 | 覆盖测试 | 结果 |
| --- | --- | --- |
| 连续 1000 次转换 | `TestStabilityConversions`（M4） | PASS |
| 多 Worker 并发 | `TestStabilityConcurrentMultiWorker`（M4，2 endpoints × 100 任务） | PASS |
| 损坏文件 | `TestIntegrationBatchWithCorruptItem`（M3，合法 zip 含非文档条目） | PASS |
| 超大文件 | `TestStabilityOversizedInput`（M4，MaxInputSize / MaxTempFileSize 双路径，URP 前拒绝、无残留、Worker 可复用） | PASS |
| 密码保护文件 | `TestIntegrationEncryptedDocument`（M3，返回 `ErrEncryptedDocument` 且不挂起） | PASS |
| 输出目录不可写 | M3 集成（AC-010） | PASS |
| Runtime 被强制终止 | `TestIntegrationReconnectLifecycle`（M3） | PASS |
| 转换中 TCP 断开 | `TestStabilityMidFlightDisconnect`（M4，4 任务飞行中 kill，全部按 FR-09 结局收敛，respawn 后重连恢复） | PASS |
| 超时后残留任务 | `TestStabilityTimeoutResidue`（M4，可取消背压等待触发 TIMEOUT，无残留、Worker 可复用） | PASS |
| 内存持续增长 | 2.1 曲线 | PASS（无单调增长） |
| 同一输入反复转换 | `TestStabilityConversions` 尾段 50 次重复输入 | PASS |

> 诚实边界：`TestStabilityMidFlightDisconnect` 在 4 个任务飞行中 kill，任务所处阶段不固定（实测 `op=load` 报 `CONNECTION`，另一路 `WORKER_UNAVAILABLE` 属 FR-09 等待任务结局之一）；不宣称「精确在 URP 调用中途断链」，但覆盖「kill 发生在任务飞行中」与「无 hang/panic + 恢复」。

### 2.3 配置边界（本轮发现）

`tempSpace.reserve` 按 chunk 预留配额。当 **TempFileQuota < 并发工作集**（实测配额 8 KB + 2 个并发流式任务各 5 KB）时，两个任务各占住部分配额又都需要更多字节，形成 hold-and-wait：双方停留在可取消的背压等待中，直到各自 ctx 超时（AC-029「可被 ctx 取消」成立，但任务不会自愈完成）。

**部署建议**：`TempFileQuota ≥ MaxWorkers × 典型输入大小`（并留余量）；不要把配额设得低于并发工作集。基准报告 D 行改用「占位者 20 ms 后释放」的白盒方式测量背压等待，避免依赖该死锁构型。该约束写入本文，供 M5 文档与 CI 配置沿用。

## 3. 资源上界基准（AC-030）

对照表与方法学结论见 `docs/reports/m4-bench-report.md`；结论要点：三条调用形态（磁盘源 / 全量内存 / 流式）私有 staging 目录峰值均为 1 个在册文件、结束均为 0；背压等待在配额压力场景实测 1.006 s 累计且可被 ctx 取消；流式路径存在可测资源上界。

## 4. 质量门

`make check`（lint-config / build / vet / test / **race** / lint）→ **0 issues**；真实 Runtime 集成 race、M3 回归与全部 M4 套件均通过。零第三方依赖、`CGO_ENABLED=0` 约束未改动（AC-012 属 M5）。

**M5 补充（2026-11-15）**：AC-012 已由 `make cross` 本机验证（六平台编译、无 cgo、Linux 产物静态链接），报告见 `docs/reports/ac-012-purego.md`；CI 双版本/交叉编译/版本矩阵 job 已就位，26.2.x 观测态结果仍待首次 CI 运行回填本表。

**M6 交互能力补充（2026-11-20，26.8.3.1 实测）**：URP 双向回调（导出 `XInteractionHandler` → LO 反向 `handle` → 程序化应答）在 26.8.3.1 上稳定可用；加密 ODT / 加密 legacy `.doc` 经策略注入成功转换，错密码由 `PASSWORD_REENTER` 精确区分为 `WRONG_PASSWORD`，截断的 legacy `.doc` 归类为 `IO`（不再误判加密）。CFB 兜底探测的正式基准、真实 LO 容器矩阵与降级条件见 `docs/reports/m6-interaction-report.md`。**旧 Runtime 不支持导出对象协商的版本区间未实测**（本次仅有一个版本），区间未定前不宣称兼容；26.2.x 仍为观测态，待首次 CI 结果回填。

**加密文档能力补充（2026-11-15，26.8.3.1 实测）**：ODF（writer8 + Password）与 OOXML 加密包（MS Word 2007 XML + Password）在「无密码 / 错密码 / 正确密码」六种组合中，只有正确密码加载成功；ODF 失败为 `ErrLoadAborted` 空引用，OOXML 失败为 `IllegalArgumentException: type detection aborted`，两者均由容器嗅探统一归类为 `ENCRYPTED_DOCUMENT`。两个文档使用不同密码同时转换（ConvertBatch / ConvertStream）全部成功。详见 `docs/decisions-and-open-questions.md` §6.10。26.2.x 的密码加载行为同样未验证，待 CI 矩阵。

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
make check
```

> kill 类测试（`TestStabilityMidFlightDisconnect` / `TestIntegrationReconnectLifecycle`）会杀掉端口监听者，须单独指向一次性实例、最后运行。
