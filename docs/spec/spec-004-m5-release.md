# SPEC：M5 发布 / CI / 文档 / 纯 Go 约束

> 输入来源：`docs/prd/` PRD v1.2 文档族（§5.3 兼容性、§5.5 工程与质量、§6 里程碑、AC-012、A1/A3/A4/A15）、`docs/spec/spec-001~003`、`docs/compatibility.md`、`docs/reports/m4-bench-report.md`。
> 文档状态：历史规格，M5 已交付并由 v1.0 发布就绪规格收口。生成日期：2026-11-15；原始前置条件保留为历史基线。当前 26.2.7.2 已升级为硬门禁，Windows 已增加阻断式真机冒烟，详见 `docs/spec/spec-006-v1.0-release-readiness.md` 与 `docs/compatibility.md`。
> **状态注记（2026-12-15）**：已删除 `scripts/check-purego.sh` 与 `make purego`；纯 Go 约束以 `CGO_ENABLED=0` 构建通过为准，`make cross` 仅执行六平台交叉编译。下文涉及脚本与双目标的描述保留为历史基线。

## 1. 概述

### 1.1 目标与范围

把 M0~M4 的实现交付为可发布的 Go Module + CLI：

1. **CI**：Go 1.26 与当前稳定版双版本 `make check`；全平台 `CGO_ENABLED=0` 交叉编译；LibreOffice 版本矩阵（26.8.x 主 + 26.2.x 下限）。
2. **AC-012 纯 Go 约束**：可重复执行的本地校验（构建、依赖、cgo、无 LO 启动、无跨语言中转）与报告。
3. **文档族**：README、架构、URP 协议实现记录 / UNO 类型系统、SDK 开发指南、流式与缓冲策略、部署契约、发布流程、兼容性记录（已有）。
4. **发布准备**：Go Module 语义化版本与 CLI 同 tag 发布流程、tag 触发的多平台二进制产物 workflow、外部项目 `import` 冒烟验证。

不在本轮：新功能、M0~M4 行为变更、任务级重试（FR-13）、LO 侧零落地流式（FR-18）、26.2.x 的本机实测（由 CI 补齐）。

### 1.2 关键设计决策

| 决策 | 选择 | 理由 | 状态 |
| --- | --- | --- | --- |
| CI 触发 | `push`/`pull_request` + `workflow_dispatch`（可输入 LO 包 URL 覆盖） | 常规门禁 + 手动复跑矩阵 | 本规格定稿 |
| Go 矩阵 | `1.26.x` + `stable` 两 job | PRD §5.3「CI 至少覆盖 1.26 与当前稳定版」 | PRD 已定 |
| 平台矩阵 | linux amd64/arm64、darwin amd64/arm64、windows amd64/arm64，全部 `CGO_ENABLED=0` 编译 | A4；Windows 仅编译不跑功能 | PRD 已定 |
| LO 矩阵 | 26.8.3.1（门禁）+ 26.2.7.2（**观测态**，非硬门禁） | A3「实际矩阵以 CI 可获得的官方发行包为准」；26.2 本机未验证，首次 CI 结果未出前不得宣称兼容、也不得假装已通过 | 本规格定稿 |
| 26.2 观测态输出 | job 显式打印 `MATRIX RESULT`，失败不阻塞 workflow，但结果必须回填 `docs/compatibility.md` 后才可升级为门禁 | 诚实记录未验证状态 | 本规格定稿 |
| 纯 Go 检查位置 | `scripts/check-purego.sh` + `make cross`/`make purego`，不塞进 `make check` | 保持提交前门禁轻量；CI 单独 job | 本规格定稿 |
| `exec.Command` 口径 | 只检查**非测试**生产代码，且排除 `internal/runtime/standalone`、`internal/platform`（design.md §6 授权的进程管理）；集成测试 `spawnLO` 是测试夹具 | AC-012 约束转换路径；Standalone Runtime 按 D14 可启动并管理自有 LO | D14 修订 |
| 发布动作 | 本轮只交付流程与 workflow；**不执行** `git tag`/`push`/创建 Release | 发布是需用户触发的外部动作 | 本规格定稿 |
| CLI 版本标识 | 保留源码内 `version = "0.1.0"`，release workflow 用 `ldflags -X main.version` 注入 tag | 避免源码与 tag 手工同步 | 本规格定稿 |
| 文档语言 | 中文为主，代码/命令/API 名保持英文 | 与现有 docs 一致 | 本规格定稿 |

## 2. AC-012 判定口径

> D14 修订（design.md v1.0 基线）：第 5 项由「零第三方依赖」改为「仅限 `golang.org/x/crypto`」（A5）；第 6 项由「SDK/CLI 不启动 LO」改为「转换路径不启动 LO，Standalone Runtime 除外」（H3）。详见 `docs/decisions-and-open-questions.md` D14。

| # | 检查 | 命令/方式 | 通过标准 |
| --- | --- | --- | --- |
| 1 | 本机纯 Go 构建 | `CGO_ENABLED=0 go build ./...` | 成功 |
| 2 | 六平台交叉编译 | 每个 `GOOS/GOARCH` 组合 `CGO_ENABLED=0 go build ./...` + CLI 单二进制 | 六个组合全部成功 |
| 3 | 无 cgo 文件 | `go list -f '{{.CgoFiles}}' ./...` | 所有包为空 |
| 4 | 无 cgo 依赖 | `go list -deps ./...` 不含伪包 `C`、不含 `runtime/cgo` | 不含 |
| 5 | 第三方依赖仅限 x/crypto | 直接依赖（非 indirect、非主模块）恰为 `golang.org/x/crypto`；编译包图 `go list -deps ./...` 中非标准库、非主模块包仅属 `golang.org/x/crypto`、`golang.org/x/sys` | 满足（A5/D14） |
| 6 | 转换路径不启动 LO | 非测试 `.go` grep `os/exec`/`exec.Command`/`plugin.Open`/`syscall.LoadLibrary`，排除 `internal/runtime/standalone`、`internal/platform`；另全仓非测试代码 grep `--convert-to` | 转换路径无命中；无 `--convert-to`（D14） |
| 7 | 无跨语言中转 | 同上 + 人工核对 URP 直连 TCP | 无 Python/Java/本地 SDK 动态库 |

结果写入 `docs/reports/ac-012-purego.md`，含本机环境（Go 版本、OS/ARCH）与逐项输出。

## 3. CI 设计

### 3.1 `ci.yml`

| job | matrix | 主要步骤 |
| --- | --- | --- |
| `quality` | go: `1.26.x`, `stable`；ubuntu-latest | checkout/setup-go → 安装 golangci-lint v2.15.0 → `make check`（含 race） |
| `cross` | 6 个 GOOS/GOARCH | `make cross` 全量交叉编译 + `scripts/check-purego.sh` |
| `lo-matrix` | lo: `26.8.3.1`（must-pass）、`26.2.7.2`（observational） | 下载官方 Linux deb tar.gz → `dpkg -i` → 启动 headless URP（独立 profile、端口 2002）→ `TestVersionMatrix` + 非破坏性集成测试 → 打印 MATRIX 记录 |

LO 集成命令（排除会 kill 实例的测试）：

```sh
LO_TEST_ENDPOINT=127.0.0.1:2002 go test ./uno ./converter \
  -run 'TestM2|TestVersionMatrix|TestIntegration' \
  -skip 'TestIntegrationReconnectLifecycle|TestStabilityMidFlightDisconnect' -count=1
```

`lo-matrix` 的 26.2 行设置 `continue-on-error: true` 并在 job 名称标注 `observational`；成功也**不自动改文档**，须人工把 CI 记录回填 `docs/compatibility.md` 后才升级为门禁。

### 3.2 `release.yml`

`push` tag `v*` 触发：`make check` → 六平台 CLI 交叉编译（`ldflags -X main.version=$TAG`）→ 打包（tar.gz / zip）+ SHA256 校验文件 → `gh release create` 上传。权限 `contents: write`。不发布 Go Module 代理（Go Module 由 tag 直接解析，无需额外动作）。

## 4. 文档族（对应 PRD §5.5）

| 文件 | 主题 |
| --- | --- |
| `README.md` | 项目定位、安装、SDK/CLI 快速开始、兼容性摘要、文档索引 |
| `docs/architecture.md` | 四层包结构、转换生命周期、Worker 状态机、错误分类、能力快照 |
| `docs/protocol.md` | URP 协议实现记录（握手/字节流/golden 向量）、UNO 类型系统与接口表、能力表来源 |
| `docs/sdk-guide.md` | 开发指南：Options/Request/Result/Error/Metrics、批量与流式 API、配置表、错误码、已知限制 |
| `docs/streaming.md` | D5 流式与缓冲策略：三级通道、配额/背压、Metrics、配置建议与诚实边界 |
| `docs/deployment.md` | 部署契约：Runtime 启动参数、独立 Profile、端口与安全、临时目录/配额、责任划分 |
| `docs/compatibility.md` | （M4 已有）版本矩阵/稳定性记录；M5 补 CI 矩阵状态 |
| `docs/release.md` | 语义化版本、tag 流程、检查清单、CLI 产物、外部 import 验证 |
| `AGENTS.md` | 修正「仓库尚无源码」等过时描述 |

## 5. 发布流程（准备，不执行）

1. `make check` + `make cross` 全绿；`docs/reports/ac-012-purego.md` 记录结果。
2. 外部 Go 项目冒烟：临时模块 `replace github.com/chaunsin/go-libreoffice-convert => <本地路径>`，`go build` 通过（不触 LO，仅验证 import 与 API 形状）。
3. 人工 `git tag -s v0.1.0 && git push origin v0.1.0` → `release.yml` 构建产物并创建 Release。
4. 回填 `docs/compatibility.md` 的 26.2 CI 结果；README 的「已验证版本」只在矩阵通过后更新。

## 6. 验收清单

- [x] AC-012：六平台 `CGO_ENABLED=0` 编译、无 cgo、第三方依赖仅限 `golang.org/x/crypto`、转换路径不启动 LO（Standalone Runtime 除外），报告写入 `docs/reports/ac-012-purego.md`（A5/D14 修订）
- [x] CI：Go 1.26 + stable 双版本、交叉编译、LO 26.8/26.2 矩阵 job 就位；YAML 语法通过校验
- [x] 文档族 9 项齐备，README 可独立引导 SDK/CLI 使用
- [x] Go Module 外部 import 冒烟通过；release workflow 就位（未执行发布）
- [x] `make check` 0 issues；决策文档 §6.7 与项目日志更新
