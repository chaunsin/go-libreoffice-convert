# SPEC：v1.0 发布就绪（剩余项收口）

> **CLI 更名提示（2026-12-22，PRD-004）**：命令行工具已更名为 `loctl`，下文旧命令仅作历史记录，当前用法见 `README.md`、`docs/release.md` 与 `skills/loctl/SKILL.md`。

> 输入来源：`docs/prd/prd-003-v1.0-release-readiness.md`（v0.5，2026-12-11）+ 维护者 2026-12-11 补充决策（**FR-02 任务级重试延期至 v1.1**、**FR-05 SSH 端到端进 CI 阻断作业**）。
> 文档状态：§1–11 为历史验收基线。首次发布按 §12 的扩展范围执行。
> 生成日期：2026-12-11 | 目标分支：master | 最终检查提交：`c103a88`
> **状态注记（2026-12-11 晚）**：W0~W8 已执行完毕；PRD-003 已修订为 v0.5（FR-02 延期至 v1.1），本规格中的「前置 W0」「PRD v0.4 冲突」均为定稿时历史描述，不再表示当前未决。CI 新增作业/`lo-matrix` 新 step 已于 2026-12-11 run `48779221869` 全绿，相关 AC 状态见 §9.4 表内注记。
> **状态注记（2026-12-15）**：已删除 `scripts/check-purego.sh` 与 `make purego`；纯 Go 约束以 `CGO_ENABLED=0` 构建通过为准，`make cross` 仅执行六平台交叉编译。正文涉及静态检查脚本的描述保留为历史基线。
> **状态注记（2026-12-23）**：当前 `make check` 已移除独立 `vet` 目标，静态分析由仓库锁定版本的 `golangci-lint` 统一承担；`make test` 现执行 `go test -race ./...`，独立 `race` 步骤已合并。正文中的 `make check` 命令链保留为历史验收基线。
> **状态注记（2026-12-29）**：原 AC-115 中「源码默认 `1.0.0`、Makefile `VERSION ?= v1.0.0`」的硬编码版本约定已调整——源码变量改为 `Version` / `Commit` / `BuildTime`（默认空，未注入时走 `debug.ReadBuildInfo()` 再兜底 `dev`/`unknown`），Makefile `build-cli`/`install` 改取 git tag 或分支并支持 `BUILD_VERSION` 覆盖；发布 tag、`release.yml` 默认 tag `v1.0.0` 与 CHANGELOG `[1.0.0]` 不变。当前版本策略见 `docs/release.md` §1 与 `docs/decisions-and-open-questions.md` §6.35。

## 1. 概述

### 1.1 目标与范围

把 1.0 发布前剩余的口径、平台验证、实测数据与文档一致性问题全部收口，使 `v1.0.0` 具备发布条件，且**不引入任何运行时行为变更**。

实施范围（对应 PRD-003 的 FR-01、FR-03~FR-09；本规格工作项 W0~W8）：

1. **W0 需求基线修订**：PRD-003 修订为 v0.5，登记 FR-02 延期与其连带验收项。
2. **W1 版本与发布物料**（FR-01）：版本标识统一 `v1.0.0`、新增 `CHANGELOG.md`、发布文档补 `go mod tidy`。
3. **W2 交互降级口径收口**（FR-03）：AC-040 由「有条件通过」改为「通过（范围外版本不承诺）」，R4 固化为「24.x/25.x 不支持、不承诺」。
4. **W3 Windows 真机冒烟**（FR-04）：新增 CI Windows 作业 + 两个 Windows 专用测试，实测落盘与关闭行为。
5. **W4 Remote SSH 端到端**（FR-05）：新增 CI 阻断作业 + 根包 e2e 用例（真实 sshd + 真实 LibreOffice）。
6. **W5 26.2.7.2 补齐**（FR-06）：`lsof` 前置改造、破坏性用例进 CI、本地长稳/基准并回填。
7. **W6 最终代码回归**（FR-07）：最终 HEAD 重跑集成/长稳/基准/故障套件并回填。
8. **W7 文档一致性同步**（FR-08）：按本规格 §5.1 修订后的清单逐项同步。
9. **W8 最终门与发布动作**（FR-09）：`make check` + `make cross` + 外部 import 冒烟；tag/push/Release 由维护者执行。

**明确不包含（相对 PRD-003 v0.4 的范围收缩）**：

- **不做 FR-02 任务级重试**（维护者 2026-12-11 决策，延期至 v1.1）。连带不实现：根包 `Config` 重试字段、`engine.RetryPolicy` 由 fail-fast 改为生效、`Metrics` 新增 `TaskRetries`/`TasksRetried`、SDK 指南重试章节、批量/流式整项预算与槽位语义改造。PRD-001 的 A8 / FR-13 / AC-026 / `WithRetryPolicy` / C.1 / C.2 / FR-18 **保持「v1.0 不实现」原文不变**。
- 沿用 PRD-003 §1.2 其余非目标：不做 Q11 lint 配置、不做 RSS/`MaxMemoryBytes` 回收、不实现 Windows Job Objects、不新增/重命名/删除公共错误码（保持 22 个）、不切换 27.2.x 矩阵、不改 A3 支持矩阵结论。

> **局部历史指针（2026-12-12 首发范围）**：上述「明确不包含」为 2026-12-11 定稿时的范围收缩记录；其中 FR-02 任务级重试、RSS/`MaxMemoryBytes`、Windows Job Objects 等已按首次发布范围纳入并实现，当前条目与验收见 [§12](#12-首次发布验收清单2026-12-12)。

### 1.2 输入来源与追溯

| 来源 | 类型 | 版本或决策状态 | 相关内容 |
| --- | --- | --- | --- |
| `docs/prd/prd-003-v1.0-release-readiness.md` | PRD | v0.5 / 2026-12-11（原记录 v0.4，待评审；**状态注记**：W0 已修订为 v0.5） | FR-01~FR-09、AC-101~AC-132、§4.1 决策表、Q-01~Q-06 |
| 维护者补充决策（2026-12-11，本会话） | 决策 | 已确认 | FR-02 延期 v1.1；FR-05 进 CI 阻断作业 |
| `docs/prd/prd-001-go-libreoffice-uno-urp-converter.md` | PRD | v1.0 | A3 支持矩阵、A8 重试口径（保持不实现）、D2 |
| `docs/prd/prd-001-fr-ac.md` | PRD | v1.0 | FR-08 失败闭环、FR-13（保持延期）、AC-026 |
| `docs/prd/prd-002-interaction-handler.md` | PRD | v1.0 | AC-038/AC-040 来源 |
| `docs/spec/spec-005-m6-interaction-handler.md` | SPEC | M6 已交付 | §9.4 验收表（AC-038/AC-040 行）、§11.1（R4） |
| `docs/reports/m6-interaction-report.md` | 实测报告 | 2026-11-20 | §1 结论表、§7 降级路径、§8 交付边界、覆盖率历史快照 |
| `docs/decisions-and-open-questions.md` | 决策记录 | 含 §6.27/§6.28 | §6.5（Overwrite 过时结论）、§6.13（M6 未决与边界）、§6.14/§6.28（Overwrite 双重拒绝、覆盖率门禁） |
| `docs/compatibility.md` | 兼容性记录 | 2026-12-11 更新 | §1.2 26.2 覆盖范围、§2 稳定性、§3 基准、§4 质量门与 R4 措辞 |
| `docs/release.md` | 发布流程 | M5 | §1 版本策略、§3 发布步骤、§4 外部 import 冒烟 |
| 源码（提交 `0661eb4`） | 代码 | 已核对 | 见下表「代码事实核验」 |

| 来源引用 | 需求、决策或约束 | 确认状态 | 对应 SPEC 章节 |
| --- | --- | --- | --- |
| FR-01 / AC-115 / AC-116 | 版本标识五处一致、CHANGELOG 完整 | 已确认 | §4.2、§5.1(W1)、§9.4 |
| FR-02 / US-001~003、US-010 / AC-102~AC-114 / AC-126~AC-130 / Q-01~Q-03（AC-101 改写为「最终代码无行为回归」） | 任务级重试 | **已确认延期至 v1.1** | §1.1、§1.3、§11.1 |
| FR-03 / AC-117 / US-008 | AC-040 收口、R4 固化 | 已确认 | §5.1(W2)、§5.3、§9.4 |
| FR-04 / AC-118 / AC-119 / AC-131 / Q-05 / US-005 | Windows 真机冒烟 | 决策已确认；CI run `48779221869` 已验证通过 | §2.3、§4.2、§5.1(W3)、§8.1、§9.2 |
| FR-05 / AC-120 / US-006 | SSH 端到端验收 | 决策已确认（**升级为 CI 阻断**）；CI run `48779221869` 已验证通过 | §2.3、§4.2、§5.1(W4)、§9.2 |
| FR-06 / AC-121 / AC-122 / AC-132 / Q-06 / US-007 | 26.2 长稳/基准/破坏性用例 | 已确认 | §5.1(W5)、§9.2、§9.3 |
| FR-07 / AC-123 | 最终代码全量回归 | 已确认 | §5.1(W6)、§9.2 |
| FR-08 / AC-124 / US-009 | 文档一致性同步 | 已确认（**清单按本规格修订**） | §5.1(W7) |
| FR-09 / AC-125 | 最终门与发布动作 | 已确认 | §5.1(W8)、§10 |
| PRD-003 §1.2 / Q11 / D16 | Q11、RSS 回收等非目标 | 已确认（不做） | §1.1 |

**代码事实核验（提交 `0661eb4`，本规格据此定稿）**：

| 事实 | 位置 | 对本规格的影响 |
| --- | --- | --- |
| `engine.RetryPolicy` 非零即在 `New()` 报 "task retry not implemented in v1.0" | `internal/engine/options.go:393-399` | FR-02 延期后**保持原样**，不改 |
| `stage` 阶段仅在 `req.SourceReader != nil` 时产生 | `internal/engine/task.go:80-87` | 与「不可重放不重试」互斥（延期理由之一，见 §1.3） |
| `acquire` 阶段失败只产生 `CLOSED`/`WORKER_UNAVAILABLE`/`TIMEOUT`/`QUEUE_FULL`/`INTERNAL` | `internal/engine/converter.go:232-282`、`task.go:107/124/130`、`internal/worker/pool.go:163-208` | 阶段白名单与可重试码集合交集为空（延期理由之二） |
| 公共错误码 22 个（含 `WRONG_PASSWORD`） | `errors.go:22-50` | 文档「21 码」表述需状态注记 |
| 根包 `Request.ReadOnly`/`Overwrite` 为 `*bool`，nil→true | `request.go:33-41`、`162-185` | CHANGELOG 破坏性变更条目依据 |
| `replaceFile` 在 Windows 仅当 `os.Rename` 返回 `os.ErrExist` 才走 remove-then-rename | `internal/engine/output.go:279-298` | AC-119 需实测该分支是否可达 |
| `syncDir` 在 Windows 直接 `return nil` | `internal/engine/output.go:315-318` | AC-119 需记录后果 |
| Windows `SetProcessGroup` 为 no-op、`GracefulSignal`=`Kill` | `internal/platform/process_windows.go:14-38` | 已知限制：进程树不回收、无优雅关闭 |
| Windows 默认可执行路径已含 `soffice.com` 与 `soffice.exe` | `internal/platform/executable.go:79-84` | W3 需实测二者 `cmd.Wait()` 语义差异（§5.4） |
| `startProcess` 依赖 `cmd.Wait()` 判定进程退出 | `internal/runtime/standalone/process.go:51-69`、`waitReady:88-93` | 同上，`soffice.exe` 若 fork 后退出会被误判 |
| 两个破坏性用例硬编码 `/usr/sbin/lsof` | `internal/engine/integration_test.go:951`、`:960` | W5 前置改造为 `exec.LookPath` |
| `spawnLO` 默认二进制为 macOS 路径，缺失时 `t.Skipf` | `internal/engine/integration_test.go:993-1000` | CI 必须设 `LO_TEST_SOFFICE`，否则用例静默跳过 → 违反「阻断」 |
| 现有 SSH 测试使用**进程内** SSH 服务端 + echo 后端 | `transport/ssh_test.go:70-171` | W4 必须用真实 sshd + 真实 LO，否则不构成端到端证据 |
| 根包无 `testdata/`，样例仅在 `internal/engine/testdata/` | 目录核对 | W3/W4 需新增根包 `testdata/`（复制三份样例） |
| CI 现有作业：`quality`(go1.26.x/stable)、`cross`、`lo-matrix`(26.8.3.1/26.2.7.2) | `.github/workflows/ci.yml` | W3/W4/W5 新增作业与 step 的基线 |

### 1.3 关键设计决策

| 决策 | 选择 | 理由与依据 | 状态 |
| --- | --- | --- | --- |
| **FR-02 处置** | **延期至 v1.1**，本轮不实现任何重试代码 | 按 PRD-003 v0.4 原文实现，四个判定条件（阶段∈{stage,acquire}、码∈集合、可重放、`exportDispatched==false`）在现有代码下**交集为空**：`stage` 必有 `SourceReader`（与可重放互斥），`acquire` 产生不出任何连接类码，唯一可能命中的 `WORKER_UNHEALTHY` 又被 AC-111 排除。照原文实现等于交付永不触发的功能 | 维护者已确认（2026-12-11） |
| **PRD-003 修订** | 修订为 v0.5：FR-02 标为延期、US-001/002/003/010 与 AC-102~AC-114、AC-126~AC-130 标为不适用（AC-101 改写为「最终代码无行为回归」）、Q-01~Q-03 标为随 FR-02 延期 | 否则 PRD 与实现冲突，发布文档自相矛盾 | 本规格定稿（工作项 W0） |
| **AC-101 语义** | 保留为「最终代码无行为回归」门禁（不再绑定重试零值） | 本轮运行时代码零改动，回归面只剩测试辅助函数与 CI | 本规格定稿 |
| **SSH e2e 位置** | **进 CI 阻断作业**（真实 sshd + 真实 LO） | 现有 `transport/ssh_test.go` 是进程内 SSH 服务端 + echo 后端，只能证明隧道层；FR-09 要求新增作业为阻断项 | 维护者已确认（2026-12-11） |
| **SSH e2e 安全基线** | 仅公钥认证 + `known_hosts` 强制校验；失败路径用例通过「错误 known_hosts / 未授权私钥 / 未监听端口」构造 | 不得为让测试通过而降级（PRD-003 §5.2）；`SSHConfig.validate` 已强制 `KnownHostsPath` | PRD 已确认 |
| **Windows 冒烟版本** | 固定 26.8.3.1 官方 MSI，URL 已核验 `HTTP 200`、`Content-Length: 376311808` | 与主线一致；`workflow_dispatch` 的 `lo_win_url` 可覆盖 | 本规格定稿（URL 已实测） |
| **Windows 冒烟落点** | 根包 `windows_smoke_test.go`（Standalone 生命周期）+ `internal/engine/output_windows_test.go`（`replaceFile`/`syncDir` 精确断言） | 端到端冒烟与平台分支可达性需要两种粒度；engine 包内测试可直接调用未导出的 `replaceFile` | 本规格定稿 |
| **Windows 可执行选择** | 先实测 `soffice.exe` 与 `soffice.com` 的 `cmd.Wait()` 语义再定；不得为通过测试修改 Windows 进程语义 | `soffice.exe` 为 GUI 子系统、可能 fork `soffice.bin` 后退出，导致 `waitReady` 误报 `ErrProcessExited` 或监督协程误重启 | 本规格定稿（§5.4 风险） |
| **`replaceFile` 降级分支** | 实测并如实记录可达性；**本轮不删代码** | Go 在 Windows 的 `os.Rename` 使用 `MoveFileEx(MOVEFILE_REPLACE_EXISTING)`，预期不返回 `os.ErrExist`（即分支不可达），但须实测确认；删除属行为变更，超出本轮范围 | 本规格定稿 |
| **`lsof` 改造** | `exec.LookPath("lsof")`，找不到时 `t.Fatalf`（不 Skip） | 破坏性用例必须能定位监听进程；静默 Skip 会让「阻断」形同虚设 | 本规格定稿 |
| **26.2 破坏性 step 范围** | 仅 `matrix.lo.version == '26.2.7.2'`（与 AC-132 一致） | 26.8 的破坏性用例已在 M3/M4 本机实测并记录；避免流水线翻倍 | 本规格定稿 |
| **CI 小值冒烟** | `lo-matrix` 新增独立 step，`LO_TEST_STABILITY_N=20`、`LO_TEST_BENCH_N=5` | 满足 AC-121/AC-122「CI 仅小值冒烟」；独立 step 不改动既有矩阵 step | 本规格定稿 |
| **版本前缀约定** | 源码默认 `1.0.0`（无 `v`）；注入值 = git tag（带 `v`）；`Makefile` 默认 `VERSION ?= v1.0.0` | PRD FR-01 已定；使 `make build-cli` 与 release 产物版本串一致，`VERSION=dev` 仍可用于开发构建 | PRD 已确认 + 本规格细化 |
| **文档同步方式** | 历史快照保留原文 + 「状态注记」指向当前结论；不重写历史 | PRD-003 FR-08 规则边界 | PRD 已确认 |
| **「v1.0 不实现重试」表述** | **保留不动**，仅核对一致性 | FR-02 延期后这些表述仍然正确；PRD-003 v0.4 的「必须同步为已实现」指令作废 | 本规格定稿（依赖 W0） |

## 2. 架构设计

### 2.1 系统上下文

本轮**不改变运行时架构**（`loconvert` → `internal/engine` → `internal/worker` → `internal/uno` → `internal/urp` 分层与依赖方向全部不变）。改动集中在三处：

1. **发布物料与文档**：版本标识、CHANGELOG、文档族状态注记。
2. **测试资产**：2 个新测试文件（Windows）、1 个新 e2e 文件（SSH）、1 处测试辅助函数改造（`lsof`）、根包 `testdata/`。
3. **CI 拓扑**：`ci.yml` 新增 2 个作业（`windows-smoke`、`ssh-e2e`）与 2 个 step（26.2 小值冒烟、26.2 破坏性用例）。

### 2.2 组件与模块

| 组件 | 改动 | 职责边界 |
| --- | --- | --- |
| `cmd/lo-convert/version.go` | 改默认值 | 构建身份注入点；不改 `buildInfo()` 输出格式 |
| `Makefile` | 改 `VERSION` 默认值 | 本地 CLI 构建入口 |
| `.github/workflows/release.yml` | 改 `workflow_dispatch` 默认 tag | 发布产物构建；tag 触发逻辑不变 |
| `.github/workflows/ci.yml` | 新增作业与 step | 质量门与平台验证；既有 `quality`/`cross`/`lo-matrix` 主 step 不改 |
| `internal/engine/integration_test.go` | 改 `portListens`/`killLO` | 测试辅助；**不改生产代码** |
| `internal/engine/output_windows_test.go`（新增） | `//go:build windows` | 平台落盘分支精确断言 |
| `windows_smoke_test.go`（新增，根包） | `//go:build windows` + env 门控 | Standalone 生命周期 + 三类文档转换冒烟 |
| `ssh_e2e_test.go`（新增，根包） | env 门控 | Remote+SSH 真实端到端与失败路径分类 |
| `testdata/`（新增，根包） | 复制 `internal/engine/testdata` 三份样例 | Windows/SSH 用例共用夹具 |
| `CHANGELOG.md`（新增，根目录） | 1.0 能力范围 + 破坏性变更 | 只写已交付事实 |
| 文档族 | 状态注记 / 新增章节 | 见 §5.1(W7) |

**不新增任何公共 API、配置字段、指标字段或错误码。**

### 2.3 模块协作（CI 作业拓扑）

```mermaid
flowchart TD
    subgraph quality["quality (ubuntu, go 1.26.x + stable)"]
        Q1[make check: lint-config/build/vet/test/race/cover-check≥85%/lint]
    end
    subgraph cross["cross (ubuntu)"]
        C1[make cross: 六平台 CGO_ENABLED=0]
    end
    subgraph matrix["lo-matrix (ubuntu, 26.8.3.1 + 26.2.7.2)"]
        M1[安装官方 deb + 启动主实例 :2002]
        M2[版本矩阵 + 非破坏性集成 -skip 破坏性用例]
        M3[新增: 小值冒烟 TestStabilityConversions N=20 / TestBenchChannels N=5]
        M4[新增: 破坏性 step, 仅 26.2.7.2, 一次性实例 :2003]
        M1 --> M2 --> M3 --> M4
    end
    subgraph win["windows-smoke (windows-latest, 新增)"]
        W1[缓存/下载官方 MSI + msiexec 静默安装]
        W2[根包 TestWindowsSmoke: Standalone + docx/xlsx/pptx→PDF]
        W3[engine TestReplaceFileWindows* / TestSyncDirWindows]
        W1 --> W2 --> W3
    end
    subgraph ssh["ssh-e2e (ubuntu, 新增)"]
        S1[安装 LO + openssh-server, 启动 sshd 与 LO :2004]
        S2[生成 ed25519 密钥 + authorized_keys + ssh-keyscan known_hosts]
        S3[根包 TestSSHE2E: 正常转换 + 三类失败路径分类]
        S1 --> S2 --> S3
    end
    quality --> gate{全部阻断}
    cross --> gate
    matrix --> gate
    win --> gate
    ssh --> gate
```

**端口与实例隔离约定**：`lo-matrix` 主实例 `2002`；26.2 破坏性 step 一次性实例 `2003`；`ssh-e2e` 远端 LO `2004`；三者 profile 目录互不相同（`/tmp/lo-ci-profile`、`/tmp/lo-ci-profile-2003`、`/tmp/lo-ci-profile-2004`）。破坏性 step 必须位于 `lo-matrix` **最后**。

### 2.4 文件结构

```
.
├── CHANGELOG.md                                   [新增] W1
├── Makefile                                       [修改] VERSION 默认值
├── .github/workflows/ci.yml                       [修改] +windows-smoke +ssh-e2e +2 step +lo_win_url 输入
├── .github/workflows/release.yml                  [修改] workflow_dispatch 默认 tag
├── cmd/lo-convert/version.go                      [修改] version 默认值
├── internal/engine/integration_test.go            [修改] lsof → exec.LookPath（:951、:960）
├── internal/engine/output_windows_test.go         [新增] //go:build windows
├── windows_smoke_test.go                          [新增] //go:build windows，package loconvert
├── ssh_e2e_test.go                                [新增] package loconvert，env 门控
├── testdata/sample.docx|.xlsx|.pptx               [新增] 复制自 internal/engine/testdata
└── docs/
    ├── prd/prd-003-v1.0-release-readiness.md      [修改] 修订为 v0.5（FR-02 延期）
    ├── release.md                                 [修改] §1/§3/§4
    ├── compatibility.md                           [修改] §1.2/§2/§3/§4 + 新增 Windows/SSH/26.2 小节
    ├── sdk-guide.md                               [核对] 重试表述保持不变
    ├── architecture.md / deployment.md / design.md / design-landing.md  [核对/修改]
    ├── decisions-and-open-questions.md            [修改] §6.5、§6.13 + 新增本轮条目
    ├── reports/m6-interaction-report.md           [修改] §1/§7/§8 状态注记
    └── spec/spec-005-m6-interaction-handler.md    [修改] §9.4、§11.1 状态注记
```

## 3. 数据模型

### 3.1 存储结构变化

不适用：本项目无数据库、无持久化模型。

### 3.2 实体定义

**公共 API 契约保持不变**（本轮零新增）：

| 类型 | 状态 | 说明 |
| --- | --- | --- |
| `loconvert.Config` | 不变 | 不新增重试字段（PRD-003 v0.4 的 FR-02 字段作废） |
| `loconvert.Metrics`（= `engine.Metrics`） | 不变 | 不新增 `TaskRetries`/`TasksRetried` |
| `engine.RetryPolicy` / `WithRetryPolicy` | 不变 | 继续 fail-fast：`MaxAttempts > 0` 或 `RetryableCodes` 非空即在 `New()` 报错 |
| `loconvert.ErrorCode` | 不变 | 22 个，字符串值与 `errors.Is` 语义不变 |
| `cmd/lo-convert` 构建身份 | 变默认值 | `version` 由 `0.1.0` 改为 `1.0.0`；`buildTime`/`commitHash` 仍为 `unknown` |

### 3.3 数据关系

不适用。

### 3.4 迁移方案

无数据迁移。版本标识变更的兼容处理：

- 模块路径 `github.com/chaunsin/go-libreoffice-convert` 不变；Go Module 由 tag 解析，`v1.0.0` tag 推送后代理自动收录。
- 无 API 破坏性变更（`Request.Options` 移除等已在 2026-12-11 提交 `bac3754` 完成并记录在 CHANGELOG，本轮不再产生新的破坏性变更）。
- 回滚：版本标识与文档改动可独立 revert；CI 新增作业可通过删除作业块回滚，不影响既有门禁。

## 4. 接口与交互契约

### 4.1 接口清单

> **版本输出更新（2026-12-30）**　下表保留原验收基线。当前 `loctl -v`、`loctl --version` 和 `loctl version` 均在标题下方单列 `version` 字段，完整示例见[发布流程 §1](../release.md)。

| 接口或操作 | 类型 | 职责 | 调用方 | 输入 | 输出 |
| --- | --- | --- | --- | --- | --- |
| `lo-convert --version` / `lo-convert version` | CLI | 输出构建身份 | 终端用户 | 无 | `lo-convert (go-libreoffice-convert) <version>\nbuild_time: …\ncommit: …` |
| `make build-cli` | 构建目标 | 本地构建带身份 CLI | 维护者 | `VERSION`（默认 `v1.0.0`） | `dist/bin/lo-convert` |
| `release.yml` `workflow_dispatch` | CI 输入 | 指定 tag 干跑 | 维护者 | `tag`（默认 `v1.0.0`） | 产物，不创建 Release |
| `ci.yml` `workflow_dispatch` | CI 输入 | 覆盖 LO 下载源 | 维护者 | `lo268_url` / `lo262_url` / **`lo_win_url`（新增）** | 解析后的下载 URL |
| `windows-smoke` 作业 | CI 作业 | Windows 真机冒烟 | CI | MSI URL、缓存 | 作业结论（阻断） |
| `ssh-e2e` 作业 | CI 作业 | SSH 真实端到端 | CI | sshd/LO 环境 | 作业结论（阻断） |
| `TestWindowsSmoke`（根包） | 测试 | Standalone 生命周期 + 三类转换 | CI | `LO_TEST_WINDOWS_SMOKE`、`LO_TEST_SOFFICE` | 通过/失败 |
| `TestSSHE2E`（根包） | 测试 | Remote+SSH 端到端 + 失败分类 | CI | 见 §4.2 | 通过/失败 |

### 4.2 输入与输出

**版本标识契约（W1）**

| 位置 | 值 | 说明 |
| --- | --- | --- |
| `cmd/lo-convert/version.go` `version` | `1.0.0` | 无 `v` 前缀（语义化版本本体） |
| `Makefile` `VERSION ?` | `v1.0.0` | 注入值带 `v`，与 release 产物一致；`VERSION=dev make build-cli` 保留开发构建 |
| `release.yml` `inputs.tag.default` | `v1.0.0` | 干跑默认 tag |
| `docs/release.md` §1/§3 | `v1.0.0` | 文档口径 |
| `CHANGELOG.md` | `## [1.0.0]` | 条目标题不带 `v`（Keep a Changelog 惯例），正文说明 tag 为 `v1.0.0` |

前缀约定：**源码默认值不带 `v`，一切 `-ldflags -X main.version=` 注入值等于 git tag（带 `v`）**。`lo-convert --version` 在未注入时输出 `1.0.0`，注入后输出 `v1.0.0`，二者均视为正确。

**测试环境变量契约（新增）**

| 变量 | 使用方 | 必填 | 语义 |
| --- | --- | --- | --- |
| `LO_TEST_WINDOWS_SMOKE` | `TestWindowsSmoke` | 是 | 非空即启用；未设置 `t.Skip`（保持 `go test ./...` 零外部依赖） |
| `LO_TEST_SOFFICE` | `TestWindowsSmoke` / 破坏性用例 | 是 | soffice 可执行路径；Windows 冒烟由 CI 固定传入 |
| `LO_TEST_SSH_E2E` | `TestSSHE2E` | 是 | 非空即启用 |
| `LO_TEST_SSH_ADDR` | `TestSSHE2E` | 是 | 真实 sshd 地址，如 `127.0.0.1:22` |
| `LO_TEST_SSH_USER` | `TestSSHE2E` | 是 | SSH 账号 |
| `LO_TEST_SSH_KEY` | `TestSSHE2E` | 是 | 私钥路径（仅公钥认证） |
| `LO_TEST_SSH_KNOWN_HOSTS` | `TestSSHE2E` | 是 | known_hosts 路径（强制校验） |
| `LO_TEST_REMOTE_ENDPOINT` | `TestSSHE2E` | 是 | SSH 服务端可达的 UNO 端点，如 `127.0.0.1:2004` |
| `LO_TEST_SSH_ISOLATED_ENDPOINT` | `TestSSHE2E`（「transfer document and export over UNO streams」子用例） | 否 | 非空时该子用例改用隔离端点，其 LibreOffice 文件系统看不到 SDK 本地路径，用于验证 UNO 流传输；设置时必须同时设 `LO_TEST_SSH_ISOLATED_DIR`，CI 两变量一起写入 `GITHUB_ENV` |
| `LO_TEST_SSH_ISOLATED_DIR` | `TestSSHE2E`（同上子用例） | 条件 | SDK 侧目录，提供 `input.docx` 并接收 `transferred.pdf`；隔离端点的 LibreOffice 通过 bind mount 看不到其内容；`LO_TEST_SSH_ISOLATED_ENDPOINT` 非空时必填 |
| `LO_TEST_ENDPOINT` / `LO_TEST_STABILITY_N` / `LO_TEST_BENCH_N` | 既有 | — | 语义不变；CI 小值冒烟设 `20` / `5` |

**Windows 冒烟输出契约（W3）**：三类文档（`testdata/sample.docx|xlsx|pptx`）各产出一个 `%PDF-` 开头、非空的 PDF；关闭后目标目录无 `*.tmp-*`、SDK 私有 staging 目录已删除、`Metrics().TempFilesLive == 0 && TempBytesLive == 0`。

### 4.3 错误契约

- 公共错误码保持 22 个；`errors.Is` / `errors.As` 语义不变。
- `TestSSHE2E` 失败路径必须命中既有分类（经 SDK 全链路）：host key 不匹配 → `SSH_HOST_KEY_INVALID`；认证失败 → `SSH_AUTH_FAILED`；转发被拒 → `SSH_FORWARD_FAILED`。分类由 `New()` / `NewWithContext()` 路径的 `mapRuntimeError` → `transportCode` 产生（`errors.go:185-211`、`168-181`），本轮不改动。
- CI 作业失败语义：**全部阻断**，不设 `continue-on-error`、不设「非阻断」降级。

### 4.4 兼容性变化

- **无新增破坏性变更**。对外可见变化仅版本标识（`0.1.0` → `1.0.0` / tag `v1.0.0`）与新增 `CHANGELOG.md`。
- CHANGELOG 须登记 2026-12-11 已合入的破坏性变更（提交 `bac3754`）：移除 `Request.Options` 与 `applyOption`、`Request.ReadOnly` 未设置时默认 `true`、新增 `StoreOptions`、新增公共码 `WRONG_PASSWORD`（21→22）。
- `Metrics` 为 `engine.Metrics` 的类型别名，本轮不新增字段，故无需「请勿使用未命名字段的复合字面量」提示（该提示随 FR-02 延期作废）。

## 5. 业务逻辑

### 5.1 核心流程

**W0：PRD-003 修订为 v0.5（前置）**

1. §1.1 目标删除「任务级重试（FR-13）保守白名单落地」。
2. §1.2 非目标新增「不实现任务级重试（FR-13 延期至 v1.1），不新增 `Metrics` 字段与根包重试配置」。
3. FR-02 章节改为「延期至 v1.1」并保留延期理由（阶段白名单与可重试码集合交集为空，见 §1.3）。
4. US-001/002/003/010、AC-102~AC-114、AC-126~AC-130 标注「随 FR-02 延期，不适用」；AC-101 改写为「最终代码无行为回归」。
5. Q-01~Q-03 标注「随 FR-02 延期关闭」；Q-04/Q-05/Q-06 保持已决策。
6. FR-01 前置条件由「FR-02~FR-07」改为「FR-03~FR-07」；FR-07 前置由「FR-02~FR-06」改为「FR-03~FR-06」。
7. 修订记录追加 v0.5 条目。

**W1：版本与发布物料（FR-01）**

1. `cmd/lo-convert/version.go`：`version = "1.0.0"`。
2. `Makefile`：`VERSION ?= v1.0.0`。
3. `.github/workflows/release.yml`：`workflow_dispatch.inputs.tag.default: 'v1.0.0'`。
4. 新增 `CHANGELOG.md`：1.0 能力范围 + 全部破坏性变更（只写已交付事实，不写未验证项）。
5. `docs/release.md`：§1 默认版本表述、§3 tag 命令改 `v1.0.0`、§4 外部 import 冒烟补 `go mod tidy`（实测直接 `go build` 会报 `updates to go.mod needed`）。

**W2：AC-040 / R4 口径收口（FR-03）**

统一表述：**24.x / 25.x 不在支持矩阵内，不承诺导出对象协商，也不承诺降级兜底可用**；AC-040 状态为「通过（范围外版本不承诺）」。落地位置（历史快照保留原文 + 状态注记）：

| 文件 | 位置 | 动作 |
| --- | --- | --- |
| `docs/reports/m6-interaction-report.md` | §1 结论表（`:21`）、§7（`:155` 起，含 `:168` 未决段）、§8 交付边界（`:170` 起，含 `:176` AC-040 开放项） | AC-040 状态更新 + R4 结论注记 |
| `docs/decisions-and-open-questions.md` | §6.13 未决与边界（`:1086-1103`） | 「有条件通过」改为新结论 |
| `docs/spec/spec-005-m6-interaction-handler.md` | §9.4 AC-040 行（`:434`）、§11.1 R4 行（`:491`） | 状态注记 |
| `docs/compatibility.md` | §4（`:109`）「25.x 及更早版本仍未实测」 | 与「不支持、不承诺」统一 |

约束：不得把 24.x/25.x 写成「兼容」或「降级可用」；不得修改支持矩阵或新增 CI 作业。

**W3：Windows 真机冒烟（FR-04）**

CI 作业 `windows-smoke`（`runs-on: windows-latest`，`timeout-minutes: 20`）步骤契约：

1. `actions/checkout` + `actions/setup-go`（`stable`，`cache: false` 与既有一致）。
2. 解析 MSI URL：默认 `https://downloadarchive.documentfoundation.org/libreoffice/old/26.8.3.1/win/x86_64/LibreOffice_26.8.3.1_Win_x86-64.msi`；`workflow_dispatch` 的 `lo_win_url` 非空时覆盖。
3. `actions/cache`：缓存下载的 MSI，key 含 LO 版本与 URL（命中即跳过下载）；未命中时 `curl -fL --retry 3 --retry-delay 5` 下载。
4. `msiexec /i "<msi>" /qn /norestart /L*v "<log>"`；失败时输出日志尾部并**作业失败**（不得跳过验证）。
5. 校验 `C:\Program Files\LibreOffice\program\soffice.exe`（及 `.com`）存在并执行 `--version`。
6. `go test . -run TestWindowsSmoke -v -count=1 -timeout 15m`，env `LO_TEST_WINDOWS_SMOKE=1`、`LO_TEST_SOFFICE=<选定可执行>`。
7. `go test ./internal/engine -run 'TestReplaceFileWindows|TestSyncDirWindows' -v -count=1`。

测试契约：

- `windows_smoke_test.go`（`//go:build windows`，`package loconvert`）：用 `WithConfig(Config{Mode: ModeStandalone, Standalone: StandaloneConfig{Executable: <exe>, WorkerCount: 1}})` + `WithTempDir(<t.TempDir() 子目录>)` 建 Converter；转换 `testdata/sample.docx|xlsx|pptx` → PDF，断言 `%PDF-` 签名与非空；对同一目标以 `Overwrite=true` 再转换一次（覆盖目标已存在路径）；`Close()` 后断言目标目录无 `*.tmp-*`、staging 目录已删除、`Metrics().TempFilesLive/TempBytesLive == 0`；最后断言 LO 进程已退出（已知限制：仅直接子进程）。
- `internal/engine/output_windows_test.go`（`//go:build windows`，`package engine`）：
  - `TestReplaceFileWindowsExistingTarget`：目标已存在时调用 `replaceFile(tmp, dst)`，断言成功且 `dst` 内容为 `tmp` 内容；**另外直接探测一次裸 `os.Rename(tmp, 已存在 dst)` 是否返回 `errors.Is(err, os.ErrExist)`**，把结论 `t.Logf` 输出（AC-119 可达性证据）。
  - `TestSyncDirWindows`：断言 `syncDir` 返回 `nil`，记录「仅 payload 落盘、无目录项 fsync」。
- 已知限制写入 `docs/compatibility.md` 与 README：进程树不回收（无 Job Objects）、无优雅关闭语义（`GracefulSignal` = `Kill`）。

**W4：Remote SSH 端到端（FR-05）**

CI 作业 `ssh-e2e`（`runs-on: ubuntu-latest`，`timeout-minutes: 20`）步骤契约：

1. checkout + setup-go（`stable`）。
2. 安装官方 LibreOffice 26.8.3.1 deb（复用 `lo-matrix` 的安装方式）与 `openssh-server`、`lsof`。
3. 启动 sshd（`sudo systemctl start ssh` 或 `sudo /usr/sbin/sshd`），确认 `127.0.0.1:22` 可连。
4. 生成 ed25519 密钥对（`ssh-keygen -t ed25519 -f "$RUNNER_TEMP/id_ed25519" -N ""`），公钥写入 `~/.ssh/authorized_keys`（`chmod 600`）；`ssh-keyscan -p 22 127.0.0.1 > "$RUNNER_TEMP/known_hosts"`。
5. 启动 LO headless 于 `127.0.0.1:2004`（独立 profile `/tmp/lo-ci-profile-2004`），等待端口就绪。
6. `go test . -run TestSSHE2E -v -count=1 -timeout 15m`，env 见 §4.2。
7. 结论回填 `docs/compatibility.md`（新增小节）与 `docs/deployment.md`（替换「未在本机默认套件中宣称通过」的诚实边界表述）。

`ssh_e2e_test.go`（`package loconvert`，env 门控）用例契约：

| 用例 | 构造 | 预期 |
| --- | --- | --- |
| 正常转换 | `Mode: ModeRemote`、`Remote.Endpoints=[{ID:"lo", Address: LO_TEST_REMOTE_ENDPOINT}]`、`Remote.SSH`（公钥 + known_hosts） | `Convert` 成功，产物 `%PDF-` 开头且非空 |
| host key 不匹配 | known_hosts 写入另一把主机密钥 | `New()` 失败，公共码 `SSH_HOST_KEY_INVALID` |
| 认证失败 | 使用未授权私钥 | `New()` 失败，公共码 `SSH_AUTH_FAILED` |
| 转发被拒 | endpoint 指向未监听端口 | `New()` 失败，公共码 `SSH_FORWARD_FAILED` |

约束：不得引入明文口令认证或跳过 host key 校验；用例使用一次性实例与独立端口；密钥与 known_hosts 仅存在于 runner 临时目录，不入库。

**W5：26.2.7.2 补齐（FR-06）**

1. **前置改造**：`internal/engine/integration_test.go` 的 `portListens`（`:951`）与 `killLO`（`:960`）改为 `exec.LookPath("lsof")`；找不到时 `t.Fatalf`（不 Skip）。CI step 前置 `command -v lsof >/dev/null || sudo apt-get install -y lsof`。
2. **CI 小值冒烟**：`lo-matrix` 新增独立 step（位于主矩阵 step 之后），env `LO_TEST_ENDPOINT=127.0.0.1:2002`、`LO_TEST_STABILITY_N=20`、`LO_TEST_BENCH_N=5`，跑 `TestStabilityConversions` 与 `TestBenchChannels`。
3. **破坏性 step**：`if: matrix.lo.version == '26.2.7.2'`，位于 `lo-matrix` **末尾**；启动第二个一次性实例（端口 `2003` + profile `/tmp/lo-ci-profile-2003`），env `LO_TEST_ENDPOINT=127.0.0.1:2003`、`LO_TEST_SOFFICE=<soffice>`（**必须设置**，否则 `spawnLO` 会 `t.Skipf` 静默跳过），只跑 `TestIntegrationReconnectLifecycle` 与 `TestStabilityMidFlightDisconnect`；失败即作业失败。**不得对主实例 2002 执行。**
4. **本地实测**：26.2.7.2 一次性实例上跑 `TestStabilityConversions`（`LO_TEST_STABILITY_N` 默认 1000）与 `TestBenchChannels`（三通道，`LO_TEST_BENCH_N=50`），结果回填 `docs/compatibility.md` §2/§3，**附运行标识**（机器/OS/Go/LO 版本/日期/完整命令），不得写成「CI 已验证」。
5. 发布判定沿用 A17 的当前口径：零失败、观测峰值 ≤ 4 MB、goroutine 增长 ≤ 5、临时文件残留 = 0，并以 N=3000 趋势判别确认无单调增长。首尾段均值差仅作诊断记录，不作为跨环境硬门禁。无法运行项如实记为未覆盖。

**W6：最终代码回归（FR-07）**

在最终 HEAD（全部代码与测试改动合入后）本地重跑：真实 LO 集成回归、`TestStabilityConversions`（1000 次）、`TestBenchChannels`（三通道）、故障套件（含破坏性用例，指向一次性实例、最后运行）。回填 `docs/compatibility.md` §2/§3 与 README「已实测」表述，替换 M4（2026-11-15）旧数据；复核 `Metrics()` 文档描述与实际一致（本轮无新增字段）。

**W7：文档一致性同步（FR-08，修订后清单）**

| # | 目标 | 位置 | 动作 |
| --- | --- | --- | --- |
| 1 | PRD-003 自身 | `docs/prd/prd-003-v1.0-release-readiness.md` | W0 修订为 v0.5 |
| 2 | 「v1.0 不实现重试」表述 | `prd-001`（A8/D2/FR-13/AC-026/`WithRetryPolicy`/C.1/C.2/FR-18）、`prd-001-appendix`、`prd-002:40`、`sdk-guide.md:129,264`、`architecture.md:122`、`deployment.md:70`、`design.md:1377`、`decisions` Q7/D17、`spec-002/003/004/005` 非目标 | **仅核对一致性，不修改**（FR-02 延期后仍正确） |
| 3 | 26.2 观测态/未验证残留 | `decisions §6.13`（`:1103`）、`spec-005` 文档头/§1.4/§5/§9.4/§10.3/§11.1、`m6-interaction-report` §1/§7/§8 | 按最终实测更新（26.2 已是硬门禁 + 本轮补齐范围） |
| 4 | 错误码数量 | `spec-005 §9.4` AC-038（`:432`「21 码不变」） | 状态注记：现为 22 码，既有 21 码值不变 |
| 5 | Overwrite 过时结论 | `decisions §6.5`（`:895`「`Request.Overwrite` 保留但无实际效应」） | 状态注记指向 §6.14/§6.28（双重拒绝已落地） |
| 6 | 覆盖率与冒烟 | `m6-interaction-report`（`:23/:134/:175`）、`decisions §6.13`（`:1101/:1115`）、`docs/release.md` §4 | 覆盖率改为当前值并注明 85% 已入 `make check`；release.md 补 `go mod tidy`；`architecture-review-2026-11-21` 为历史审查快照，保留原文 + 注记 |
| 7 | README | 已知限制与兼容性表述 | 按最终结论复核，新增 Windows/SSH 结论与 Windows 已知限制 |
| 8 | `docs/compatibility.md` | §1.2（`:47` 覆盖范围）、§2/§3（M4 旧数据）、§4（`:109` R4 措辞） | 按 W2/W3/W4/W5/W6 结果更新并新增对应小节 |

规则：历史快照保留原文，用「状态注记」指向当前结论；不得把未验证项写成已验证。

**W8：最终门与发布动作（FR-09）**

1. 最终门（最终 HEAD）：`make check`（含 race 与 85% 覆盖率门禁）、`make cross`（六平台 `CGO_ENABLED=0` 交叉编译）、外部 import 冒烟（含 `go mod tidy`）。
2. 任一项失败即不得发布；`windows-smoke` 与 `ssh-e2e` 同为阻断项。
3. `git tag -s v1.0.0` + push + Release 创建由维护者在发布窗口执行，自动化不代劳。

### 5.2 校验规则

| 规则 | 边界 | 失败行为 |
| --- | --- | --- |
| 版本五处一致 | 源码默认 / Makefile / release.yml / release.md / CHANGELOG | 人工核对 + AC-115 检查；不一致即不得发布 |
| MSI 下载 | URL 可达、HTTP 200 | 下载失败 → 作业失败（仅允许 `--retry 3 --retry-delay 5` 或 `workflow_dispatch` 覆盖 URL） |
| MSI 安装 | 静默安装后 soffice 路径存在 | 缺失 → 作业失败 |
| `lsof` 可用 | `exec.LookPath("lsof")` | 缺失 → `t.Fatalf`（用例失败），CI 前置安装 |
| `LO_TEST_SOFFICE` | 破坏性用例必须指向可执行 | 未设置时 `spawnLO` 会 `t.Skipf` → **CI 必须显式设置**，否则「阻断」失效 |
| SSH 密钥与 known_hosts | 仅公钥；known_hosts 必填 | 校验失败 → `SSH_*` / `INVALID_CONFIG`，不得降级 |
| 端口隔离 | 2002 / 2003 / 2004 各自独立 profile | 破坏性用例只指向 2003 |
| 文档不得超前 | 未跑项不得写成已验证 | 纳入最终门人工核对 |

### 5.3 状态与生命周期

| 对象 | 状态迁移 | 守卫 |
| --- | --- | --- |
| AC-040 | 「有条件通过」→「通过（范围外版本不承诺）」 | W2 完成；24.x/25.x 表述统一为不支持、不承诺 |
| R4 | 「旧 Runtime 版本区间未实测」→「24.x/25.x 不在支持矩阵内，不承诺」 | 不得写成兼容或降级可用 |
| 26.2.7.2 覆盖范围 | 「矩阵 + 非破坏性集成」→「+ 破坏性用例（CI）+ 长稳/基准（本地，附运行标识）」 | 本地数据必须附运行标识；不得写成 CI 已验证 |
| Windows | 「仅编译验证」→「CI 真机冒烟验证」 | 冒烟通过且已知限制已记录 |
| Remote SSH | 「隧道层单测通过」→「真实 sshd + 真实 LO 端到端通过（CI 阻断）」 | 失败路径分类不回归 |
| FR-13 任务级重试 | 「v1.0 延期」→ **保持** | 本轮不产生任何重试代码或字段 |

### 5.4 边缘情况

| 场景 | 处理 |
| --- | --- |
| `soffice.exe` 在 Windows fork `soffice.bin` 后自身退出 | `startProcess` 的 `cmd.Wait()` 会提前返回 → `waitReady` 可能报 `ErrProcessExited`、监督协程可能误重启。W3 必须先实测 `soffice.exe` 与 `soffice.com` 的 `cmd.Wait()` 语义并选定可执行；**不得为通过测试修改 Windows 进程语义**（`SetProcessGroup` no-op / `GracefulSignal`=Kill 保持不变） |
| Windows 关闭后残留 `soffice.bin` | 已知限制（无 Job Objects，进程树不回收），如实记录，不作为缺陷 |
| `replaceFile` 降级分支不可达 | 记录实测结论；**本轮不删代码**（避免行为变更），后续清理另议 |
| `syncDir` 在 Windows 返回 nil | 记录「仅 payload 落盘、无目录项 fsync」的实际后果 |
| MSI 缓存未命中 / 下载源故障 | 重新下载（带重试）或由 `workflow_dispatch` 的 `lo_win_url` 覆盖；**不得跳过验证** |
| sshd 未启动 / 端口被占用 | 作业前置校验失败即失败，不静默跳过 |
| 26.2 破坏性用例杀掉 2003 实例后主实例受影响 | 端口与 profile 隔离；破坏性 step 位于作业末尾 |
| CI runner 无 `lsof` | 前置安装；仍缺失则用例 `t.Fatalf` |
| 本地跑长稳/基准时机器与 M4 基线不同 | 按 A17 口径重新标定，不得把单机数字当跨版本硬指标 |
| 外部 import 冒烟 `go build` 报 `updates to go.mod needed` | 发布文档必须先 `go mod tidy` |

## 6. 错误处理

### 6.1 错误分类

| 错误码或类型 | 传播方式 | 触发条件 | 可见结果 |
| --- | --- | --- | --- |
| `SSH_HOST_KEY_INVALID` | `New()` 返回 `*loconvert.Error` | known_hosts 与服务端主机密钥不匹配 | 用例断言公共码；分类不回归 |
| `SSH_AUTH_FAILED` | 同上 | 公钥未被授权 | 同上 |
| `SSH_FORWARD_FAILED` | 同上 | direct-tcpip 转发被拒 / 目标端口未监听 | 同上 |
| `INVALID_CONFIG` | 同上 | SSH 配置缺失（known_hosts 等） | 同上 |
| `LO_NOT_FOUND` | `New()` | Windows soffice 路径不可用 | 冒烟作业失败 |
| `PROCESS_EXITED` | `New()` | soffice 在 acceptor 就绪前退出（含 Windows fork 误判） | 冒烟作业失败；需按 §5.4 选定可执行 |
| 测试断言失败 | `t.Fatalf` | 产物非 PDF、临时文件残留、`lsof` 缺失等 | CI 作业失败（阻断） |

**不新增、不重命名、不删除任何公共错误码。**

### 6.2 重试与恢复

- **SDK 任务级重试：不启用**（FR-02 延期）。`engine.RetryPolicy` 继续 fail-fast；根包不暴露重试字段；`Metrics` 不新增重试计数。
- 池级重连（FR-09）行为不变，与本轮无关。
- **CI 层重试**：仅下载步骤的 `curl --retry 3 --retry-delay 5`；作业失败不做自动重跑（GitHub Actions 手动 rerun 即可）。

### 6.3 依赖失败与降级

| 依赖 | 失败行为 | 允许的缓解 | 禁止 |
| --- | --- | --- | --- |
| LibreOffice 官方归档（deb / MSI） | 作业失败 | `workflow_dispatch` 覆盖 URL；下载重试 | 跳过验证、改为非阻断 |
| GitHub runner 镜像 | 作业失败 | 手动 rerun | 跳过验证 |
| sshd / lsof 缺失 | 前置安装；仍缺失则作业/用例失败 | `apt-get install` | 静默 Skip |
| 本地一次性实例 | 用例失败 | 重新拉起实例 | 把未跑项写成已验证 |

## 7. 安全设计

### 7.1 身份与权限

- SSH 仅公钥认证；`known_hosts` 校验强制（`SSHConfig.validate` 已强制 `KnownHostsPath`，`NewSSH` 不提供 `InsecureIgnoreHostKey`）。e2e 用例不得降级。
- CI 中 SSH 私钥与 known_hosts 仅写入 `$RUNNER_TEMP`，不提交仓库、不写入日志。
- Windows 冒烟不得以放宽文件权限或临时目录约束换取通过。

### 7.2 输入安全

- MSI/deb 来源固定为官方 `downloadarchive.documentfoundation.org`；URL 覆盖仅通过 `workflow_dispatch` 显式输入。
- 破坏性用例只允许 kill `LO_TEST_ENDPOINT` 指向的一次性实例端口监听者，遵循既有测试约定。

### 7.3 数据保护

- 测试夹具为仓库内 `testdata/sample.*`，不含敏感内容。
- 本轮不改变既有日志行为（`logResult` 输出 source/destination 全路径），也不在文档中宣称「不记录路径」。
- 不新增任何会记录密码、文档内容的日志或指标。

## 8. 性能设计

### 8.1 负载与目标

| 项 | 目标 | 来源 |
| --- | --- | --- |
| `windows-smoke` 常规耗时 | 5~8 分钟（缓存命中），`timeout-minutes: 20` | PRD-003 Q-05 |
| `windows-smoke` 计费 | `windows-latest` 按 2× 计费，预计每次 PR 增加约 20 分钟等效计费 | PRD-003 Q-05 |
| MSI 体积 | 376,311,808 B（≈359 MiB，已实测 `Content-Length`） | 本规格实测 |
| `ssh-e2e` 耗时 | 目标 ≤ 10 分钟，`timeout-minutes: 20` | 本规格估算（待实测回填） |
| `lo-matrix` 新增小值冒烟 | 长稳 20 次 + 基准 5 次，目标 ≤ 2 分钟 | 本规格估算（待实测回填） |
| `lo-matrix` 破坏性 step | 仅 26.2.7.2；目标 ≤ 5 分钟 | 本规格估算（待实测回填） |
| 运行时性能 | **零影响**（本轮不改生产代码路径） | 本规格 |

### 8.2 实现策略

- `actions/cache` 缓存 MSI（key 含 LO 版本与 URL），命中即跳过下载；`msiexec /qn /norestart` 静默安装。
- Windows 作业**只跑冒烟**，不跑长稳/基准。
- 1000 次长稳与三通道基准**不进 CI**，本地一次性实例运行并回填。
- 不引入任何缓存、批处理或并发策略变更（生产路径零改动）。

### 8.3 数据访问

不适用。

## 9. 测试与验证

### 9.1 单元测试

| 测试 | 位置 | 验证点 |
| --- | --- | --- |
| `lsof` 定位改造 | `internal/engine/integration_test.go` | `exec.LookPath` 命中时行为不变；缺失时 `t.Fatalf` |
| `TestReplaceFileWindowsExistingTarget` | `internal/engine/output_windows_test.go`（windows） | 目标已存在时 `replaceFile` 成功且内容正确；裸 `os.Rename` 是否返回 `os.ErrExist`（可达性证据） |
| `TestSyncDirWindows` | 同上 | `syncDir` 返回 nil（仅 payload 落盘） |
| 版本一致性 | `cmd/lo-convert/version_test.go`（既有） | 默认版本字符串与 `buildInfo()` 输出形状不变 |
| 根包既有单测 | `go test ./...` | 零回归（`make check`） |

### 9.2 集成测试

| 测试 | 门控 | 验证点 |
| --- | --- | --- |
| `TestWindowsSmoke`（根包，windows） | `LO_TEST_WINDOWS_SMOKE` + `LO_TEST_SOFFICE` | Standalone 启动 → docx/xlsx/pptx→PDF → 目标已存在覆盖 → Close 后无残留、`TempFilesLive/BytesLive == 0` |
| `TestSSHE2E`（根包） | `LO_TEST_SSH_E2E` 等（§4.2） | 真实 sshd + 真实 LO 正常转换；三类失败路径公共码不回归 |
| `lo-matrix` 小值冒烟 | `LO_TEST_ENDPOINT=127.0.0.1:2002`、`LO_TEST_STABILITY_N=20`、`LO_TEST_BENCH_N=5` | 长稳与基准在 CI 可运行 |
| `lo-matrix` 破坏性 step（仅 26.2.7.2） | `LO_TEST_ENDPOINT=127.0.0.1:2003`、`LO_TEST_SOFFICE` | `TestIntegrationReconnectLifecycle` + `TestStabilityMidFlightDisconnect` 通过；主实例 2002 不受影响 |
| 最终 HEAD 本地回归 | 一次性实例 | 集成回归 + 1000 次长稳 + 三通道基准 + 故障套件 |
| 26.2.7.2 本地长稳/基准 | 一次性实例 | 1000 次零失败、无残留、goroutine/内存符合 A17 当前口径；三通道完成 |

### 9.3 异常与边界测试

- Windows：`soffice.exe` vs `soffice.com` 的 `cmd.Wait()` 语义；关闭后 `soffice.bin` 残留；`replaceFile` 降级分支可达性；`syncDir` 行为。
- SSH：host key 不匹配 / 认证失败 / 转发被拒三类失败路径；sshd 未启动时作业失败而非跳过。
- 26.2 破坏性用例：`lsof` 缺失、实例隔离、最后运行。
- CI：MSI 缓存未命中、下载失败、安装失败 → 作业失败而非跳过验证。
- 文档：未跑项不得写成已验证；历史快照保留原文。

### 9.4 需求与决策验证映射

| 来源引用 | 验收标准或约束 | 验证方式 | 预期结果 | 确认状态 |
| --- | --- | --- | --- | --- |
| AC-101（修订） | 最终代码无行为回归 | `make check` + 既有套件 | 0 issues、覆盖率 ≥85%、既有断言全绿 | 已确认 |
| AC-115 | 版本标识五处一致 + `v` 前缀约定明确 | 检查源码/Makefile/release.yml/release.md/CHANGELOG + `make build-cli` 与 `go run ./cmd/lo-convert version` | 五处一致；未注入输出 `1.0.0`，注入输出 `v1.0.0` | 已确认 |
| AC-116 | CHANGELOG 完整 | 审阅 `CHANGELOG.md` | 含 1.0 能力范围与全部破坏性变更（含 `WRONG_PASSWORD`） | 已确认 |
| AC-117 | AC-040 收口 | 检索 AC-040 与 R4 表述 | 「通过（范围外版本不承诺）」；24.x/25.x 明确不支持、不承诺 | 已确认 |
| AC-118 | Windows 真机转换 | `windows-smoke` 作业 | 三类均产出有效 PDF，关闭后无临时文件残留 | **CI run `48779221869` PASS**（本机无 Windows 真机） |
| AC-119 | Windows 落盘与关闭实测 | `TestReplaceFileWindows*` / `TestSyncDirWindows` + 冒烟 | `replaceFile` 降级分支可达性、`syncDir` 行为、关闭行为均有实测结论并写入 `docs/compatibility.md` 与已知限制 | **CI run `48779221869` PASS**；降级分支仍未观测到，按已知限制记录 |
| AC-120 | SSH 端到端转换 | `ssh-e2e` 作业（阻断） | 产出有效 PDF；三类失败路径分类不回归；结论写入兼容性文档 | **CI run `48779221869` PASS**（本机非 root 无法初始化 sshd） |
| AC-121 | 26.2.7.2 长稳 | 本地一次性实例（CI 仅小值冒烟） | 1000 次零失败、无残留、指标符合 A17；写入 `docs/compatibility.md` §2 并附运行标识 | 已确认 |
| AC-122 | 26.2.7.2 基准 | 本地一次性实例（CI 仅小值冒烟） | 三通道完成并如实记录边界；无法运行项标注未覆盖 | 已确认 |
| AC-123 | 最终代码回归 | 最终 HEAD 本地重跑 | 全部通过；`docs/compatibility.md` 不再引用 M4 旧数据 | 已确认 |
| AC-124 | 文档一致性 | 按 §5.1(W7) 清单逐项核对 | 清单内过时点全部修正且无新增矛盾 | 已确认（清单已修订） |
| AC-125 | 最终门 | `make check` + `make cross` + 外部 import 冒烟（含 `go mod tidy`） | 全部通过；任一失败即不得发布 | 已确认 |
| AC-131 | Windows CI 成本控制 | 连续两次运行（第二次命中缓存） | 缓存命中跳过下载；静默安装成功且路径固定；仅冒烟、`timeout-minutes` 生效；`lo_win_url` 可覆盖；未命中/失败时作业失败而非跳过 | **CI run `48779221869` PASS**（Restore cached MSI 命中，跳过下载） |
| AC-132 | 26.2 破坏性用例进 CI | `lo-matrix`（26.2.7.2）末尾独立 step | 两用例通过；主实例 2002 不受影响；`lsof` 经 `exec.LookPath` 定位；失败即阻断；结论写入 `docs/compatibility.md` | **CI run `48779221869` PASS**（两用例 1.14 s / 1.27 s） |
| FR-02 / AC-102~AC-114 / AC-126~AC-130 | 任务级重试 | — | **延期至 v1.1，本轮不验证**；PRD-001 A8/FR-13/AC-026 保持「v1.0 不实现」 | 已确认（维护者 2026-12-11） |
| W0 | PRD-003 与实现一致 | 审阅 PRD-003 v0.5 | FR-02 标为延期，连带 US/AC/Q 标注到位 | 本规格定稿 |

> **状态注记（2026-12-11 晚）**：AC-118 / AC-119 / AC-120 / AC-131 / AC-132 已由 CI run `48779221869` 实测通过（commit `ff59e09`）；AC-121 / AC-122 另由本机 macOS arm64 一次性实例实测确认（见 `docs/compatibility.md` §2/§3）。两者环境独立，不互相替代。

## 10. 实施计划

### 10.1 阶段与依赖

```
W0（PRD-003 v0.5）
 ├─ W1 版本与物料（依赖 W3~W5 代码/测试合入后收口）
 ├─ W2 AC-040/R4 收口（纯文档，可与 W3~W5 并行）
 ├─ W3 Windows 冒烟（CI + 2 测试文件 + 根包 testdata）
 ├─ W4 SSH e2e（CI + 1 测试文件）
 └─ W5 26.2 补齐（lsof 改造 → CI step → 本地长稳/基准）
        ↓
     W6 最终 HEAD 全量回归与回填（依赖 W3/W4/W5）
        ↓
     W7 文档一致性同步（依赖 W1~W6 结论）
        ↓
     W8 最终门 + 维护者 tag/push/Release
```

- **W0 必须最先完成**，否则 PRD 与实现冲突。
- W2 纯文档，可与 W3/W4/W5 并行。
- W5 的 `lsof` 改造是破坏性用例进 CI 的**阻塞前置**。
- W3 的 `soffice.exe` vs `soffice.com` 实测结论决定冒烟作业的可执行路径配置。
- W1 的 CHANGELOG 依赖 W3~W5 的最终事实（不得写未验证项）。

### 10.2 工作项映射

| 工作项 | SPEC 章节 | 优先级 | 依赖 |
| --- | --- | --- | --- |
| W0：PRD-003 修订 v0.5（FR-02 延期） | §1.3、§5.1(W0) | P0 | — |
| W1：版本标识 + CHANGELOG + release.md | §4.2、§5.1(W1) | P0 | W3、W4、W5 |
| W2：AC-040 / R4 口径收口 | §5.1(W2)、§5.3 | P0 | — |
| W3：Windows 真机冒烟（作业 + 2 测试 + testdata） | §2.3、§4.2、§5.1(W3)、§5.4 | P0 | — |
| W4：SSH 端到端（作业 + e2e 用例） | §2.3、§4.2、§5.1(W4) | P1 | — |
| W5：26.2 补齐（lsof + CI step + 本地长稳/基准） | §5.1(W5)、§9.2 | P1 | — |
| W6：最终 HEAD 全量回归与回填 | §5.1(W6) | P0 | W3、W4、W5 |
| W7：文档一致性同步 | §5.1(W7) | P0 | W1~W6 |
| W8：最终门与发布动作 | §5.1(W8) | P0 | W7 |

### 10.3 增量交付

- 本轮**无功能开关、无灰度**（生产代码零改动）。
- CI 新增作业与 step 可独立合入与回滚（删除作业块/step 即可），不影响既有 `quality`/`cross`/`lo-matrix` 主门禁。
- 发布动作（tag/push/Release）不在本规格执行范围内，由维护者在发布窗口触发。

## 11. 未决问题与风险

### 11.1 未决问题

| 问题或冲突 | 来源引用 | 影响章节 | 所需决策及阻塞影响 |
| --- | --- | --- | --- |
| **PRD-003 v0.4 与本规格冲突**（FR-02 标为 P0 实现） | PRD-003 §1.1/§3/§6/§7.2 | §1.1、§5.1(W0) | 须由维护者确认 W0 修订（把 FR-02 改为延期）；未修订前本规格与 PRD 不可同时作为实施依据。**状态注记（2026-12-11）**：W0 已完成，PRD-003 已修订为 v0.5，此项关闭 |
| Windows 可执行选择（`soffice.exe` vs `soffice.com`） | §5.4、`internal/runtime/standalone/process.go:51-69` | §5.1(W3)、§9.2 | 冒烟实测后定；若 `soffice.exe` 导致 `ErrProcessExited`/误重启，改用 `soffice.com`（不改 Windows 进程语义）。**阻塞 AC-118/AC-119 结论**。**状态注记（2026-12-11）**：CI `windows-smoke` 选用 `soffice.com`（控制台子系统，`cmd.Wait()` 可观察真实生命周期），run `48779221869` 已验证；`.exe` 未在本轮实测 |
| `replaceFile` 降级分支是否可达 | §1.3、`internal/engine/output.go:279-298` | §5.1(W3)、§9.1 | 实测确认；若不可达，本轮仅记录、不删代码，后续清理另议 |
| `ssh-e2e` 与 `lo-matrix` 是否复用同一 LO 安装步骤 | §2.3 | §5.1(W4) | 实现细节：建议各自安装（作业隔离优先），若复用需接受跨作业依赖；不阻塞实施 |
| 26.8 是否也需在 CI 跑破坏性用例 | AC-132（限定 26.2.7.2） | §5.1(W5) | 本规格按 AC-132 限定 26.2.7.2；若维护者希望 26.8 同跑，需确认流水线时长预算 |

### 11.2 技术风险

| 风险 | 影响 | 缓解方式 |
| --- | --- | --- |
| Windows `soffice.exe` fork 语义导致进程监督误判 | 高——冒烟直接失败或误重启 | 先实测再配置；必要时用 `soffice.com`；不修改 Windows 进程语义 |
| MSI 下载源不稳定 / runner 缓存失效 | 中——Windows 作业偶发失败拖慢发布 | `actions/cache` + 下载重试 + `workflow_dispatch` 的 `lo_win_url` 覆盖；保持阻断，不降级 |
| Windows 作业计费与时长（2× 计费、MSI 359 MiB） | 中——CI 成本上升 | 仅冒烟 + `timeout-minutes: 20` + 缓存，目标 5~8 分钟 |
| sshd 在 runner 上启动失败或端口冲突 | 中——`ssh-e2e` 偶发失败 | 前置校验 + 独立端口 2004 + 一次性实例；失败即阻断，不静默跳过 |
| `spawnLO` 在 `LO_TEST_SOFFICE` 未设置时 `t.Skipf` | 高——破坏性用例静默跳过，「阻断」形同虚设 | CI step 必须显式设置 `LO_TEST_SOFFICE`；并在 step 中校验变量非空 |
| `lsof` 路径在 runner 上不同 | 中——破坏性用例直接失败 | `exec.LookPath` 改造 + CI 前置安装 |
| 本地长稳/基准结果被误写成 CI 已验证 | 中——发布口径失真 | 回填必须附运行标识；AC-121/AC-122 明确「不得写成 CI 已验证」 |
| 文档同步遗漏 | 中——发布口径不一致 | 按 §5.1(W7) 清单逐项核对并纳入最终门 |
| PRD-003 未修订即实施 | 中——需求与实现冲突 | W0 设为前置工作项 |

### 11.3 假设

- `[假设]` 官方归档的 26.8.3.1 Windows MSI 在 CI 期间保持可下载（URL 已于 2026-12-11 实测 `HTTP 200`、`Content-Length: 376311808`）；若失效由 `lo_win_url` 覆盖。
- `[假设]` `ubuntu-latest` runner 可安装并启动 `openssh-server`，且当前用户可写入 `~/.ssh/authorized_keys`。
- `[假设]` 26.2.7.2 可在本地一次性实例上运行 1000 次长稳与三通道基准（依赖本地可获取 26.2.7.2 安装包）。
- `[假设]` 本轮不需要修改 `.golangci.yaml`；新增的 Windows 测试文件因 `//go:build windows` 在 Linux lint 作业中不参与检查。
- `[假设]` `docs/reports/architecture-review-2026-11-21.md` 属历史审查快照，只加状态注记、不改写原文。
- `[假设]` `lsof` 缺失时采用 `t.Fatalf` 而非 `t.Skip`（本规格定稿；若维护者希望本地友好，可改为「CI 环境 Fatal、本地 Skip」，需另行确认）。

## 12. 首次发布验收清单（2026-12-12）

以下条目取代 v0.5 的延期决定和发布门槛。旧测试结果保留并按当时的提交及 LibreOffice 版本引用。每项验收通过后补入运行标识。

| 编号 | 范围 | 验收 |
| --- | --- | --- |
| 01 | 首发范围 | PRD/SPEC/决策/CHANGELOG 同步，保留原验收证据 |
| 02 | FR-13 任务级重试 | 默认关闭，路径请求仅在租用的连接已确认中断且任务首个 UNO 请求尚未派发时换空闲 Worker。测试重试次数、单一截止时间、清理、错误链与只提交一次输出 |
| 03 | Windows | Job Object 回收进程树、UNO 请求退出、输出安全替换，真实 Windows 验证正常与强制关闭、替换失败保留已有输出 |
| 04 | D16 RSS 回收 | 真实 Linux/macOS/Windows 验证采样范围、排空、重启和恢复；Remote 生命周期由部署方管理 |
| 05 | 并发暂存配额 | 单项可容纳时并发任务推进，取消或失败释放配额及文件 |
| 06 | UNO 无暂存流式 | 在两条版本线上以 DOCX/XLSX/PPTX 转 PDF 验证读写、seek、限额、取消、对象释放和中间文件 |
| 07 | 跨主机搬运与共享存储 | 真实 SSH 和独立文件系统，验证传输、路径映射、校验与断线回收 |
| 08 | Pipe 与端点级 Transport | Unix 与 Windows 真机验证转换、断开、重连与隔离 |
| 09 | 三类交互扩展 | 网络认证、证书、覆盖确认的允许、拒绝、超时及脱敏 |
| 10 | IDL 生成 | 固定官方 IDL 输入、可复现输出、协议向量与真实调用 |
| 11 | 能力表与身份 | 周期刷新、保留上一次快照、关闭、可信 BuildID 和 Platform 来源 |
| 12 | 预览与内容抽取 | DOCX/XLSX/PPTX 首页 PDF 与文本内容及顺序、限额与取消 |
| 13 | 指标导出 | Prometheus 抓取及 OpenTelemetry Collector 转发验证 |
| 14 | HTTP | 转换、健康、指标，实测超限、过载、断开和关闭清理 |
| 15 | 兼容矩阵 | 正式版 27.2.x + 26.8.x 全量转换、交互、长稳、基准及故障测试 |
| 16 | 发布干跑 | 按候选 SHA 构建、上传并校验六平台归档和 SHA256SUMS |
| 17 | 私有发布 | 所有验收在最终候选上通过，签名 tag，授权用户验证 SDK 和 CLI |

27.2 正式包可用前保留当前开发回归矩阵。发布工作流要求候选提交的默认分支 CI 有 27.2.x 和 26.8.x 两个成功门禁。详见 [发布流程](../release.md)。

### 当前验证状态

- 2026-12-13 本地复核了分阶段配额、分块写入、文档关闭失败、HTTP 并发与内容顺序。两条开发版本线的长稳、断链和基准数据见[兼容性记录 §8](../compatibility.md#8-并发与资源复测2026-12-13)。下列 CI 与干跑结果对应 12 月 12 日的验证分支，当前工作区的 Windows 退出对端检查仍待真机验证。
- 验证分支为 `codex/v1.0-scope-fseelc2g`，提交 `8e7aec193458f98e55bac88426f64e0b162e5349`。候选快照的 `make check`、纯 Go 检查及六平台构建通过，覆盖率 85.2%，lint 0 issues。原工作区覆盖率 85.3%。
- GitHub CI `48945540796` 七作业全部通过，包含两个现行 LibreOffice 开发门禁、Windows Job Object／RSS／named pipe 真机测试、锁定目标时的替换失败测试，以及 SSH 隔离挂载命名空间的输入和输出传输。真实版本和本机长稳见 [兼容性记录 §7](../compatibility.md#7-首发扩展范围本机验证2026-12-12)。
- GitHub Release 干跑 `48945545148` 通过。已从授权账号下载六平台归档并校验 SHA256SUMS，darwin/arm64 产物的 `--version` 为 `v1.0.0` 且 commit 与候选一致。Go 1.26.0 的独立模块已通过 `GOPRIVATE` 拉取候选伪版本并构建。
- 正式发布仍等待 27.2 官方稳定包和 27.2.x + 26.8.x 在默认分支最终候选上的全量验收。2026-12-12 查询 27.2.0 官方 stable 目录返回 404，仓库尚无 `v1.0.0` tag 或 Release。
