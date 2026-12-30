# SPEC：CLI 更名 loctl、GoReleaser 发布体系与 loctl 操作技能

> 输入来源：`docs/prd/prd-004-loctl-cli-goreleaser.md`（v0.3，2026-12-22 已定稿）
> 文档状态：可实施（PRD 决策已全部确认；R-02 的 `LO 27.2.x (gate)` 为已知外部阻塞项，不阻塞本 SPEC 实施）
> 生成日期：2026-12-22 | 目标分支：master | 已检查提交：`17abaf5`（工作区另有 PRD/记忆文件变更）
> 评审修订：2026-12-22 按独立子 agent 审查复核并修订——锁定 `GORELEASER_CURRENT_TAG`、发布失败清理残留 Release、补齐原始错误 `loctl:` 前缀、归档含 `LICENSE`、修正技能/模板/快照边界与验证命令
> 复核修订（2026-12-22，二轮独立复核）：失败清理增加 `existing_release` 预检并限定仅 `steps.publish.outcome == 'failure'` 时执行（不删既有 Release）；`flag.Parse` 错误统一 `loctl: ` 前缀；技能/文档/架构图按实测补正
> 安全加固修订（2026-12-22）：技能置顶第 0 节「安全防护与授权（必须遵守）」——禁止读取/暴露 SSH 私钥及其它私钥/凭据（仅传路径），敏感读取、网络/SSH、写入/删除、服务与批量操作须用户明确授权，补充数据外传与不可信输入边界
>
> **构建身份变更注记（2026-12-29）**：CLI ldflags 注入变量已由 `main.version` / `main.buildTime` / `main.commitHash` 更名为 `main.Version` / `main.Commit` / `main.BuildTime`；本地 `Makefile` 不再使用 `VERSION ?= v1.0.0` 与 UTC RFC3339 `date -u`，`build-cli` 与新增 `install` 共享 git tag/分支 + 7 位短 commit + 本地时间格式 `LDFLAGS` 并打印 `buildinfo`，未注入时走 `debug.ReadBuildInfo()` 兜底。GoReleaser 的 `.Tag` / `.CommitDate` / `.FullCommit` 注入值来源不变。下文旧变量名与旧 `build-cli` 命令仅作历史基线，当前约定见 `docs/release.md` §1 与 `docs/decisions-and-open-questions.md` §6.35。

## 1. 概述

### 1.1 目标与范围

本规格落实 PRD-004 的 `FR-01~FR-05`，交付三件事：

1. 将命令行工具从 `lo-convert` 统一更名为 `loctl`：目录 `cmd/lo-convert` → `cmd/loctl`、二进制名、导入路径、帮助/错误/版本输出、临时目录前缀与仓库当前资产全部同步；不改变 CLI 参数、子命令、退出码与运行行为。
2. 新增 `.goreleaser.yaml`（v2）并改造 `.github/workflows/release.yml`，由 GoReleaser 负责多平台构建、归档、`SHA256SUMS`、changelog 与 GitHub Release；保留发布前 CI 门禁校验、`make check`/`make cross` 复跑与 `workflow_dispatch` 干跑；`docs/release.md` 同步重写。
3. 新增仓库根 `skills/loctl/SKILL.md`，面向 loctl 使用者提供操作指南（非开发者规范）。

明确不包含：

- 不修改根 SDK 包名 `loconvert`、Go Module 路径 `github.com/chaunsin/go-libreoffice-convert`、公共 API、错误码与 `loconvert_*` 指标。
- 不为旧命令保留别名、软链接或包装脚本。
- 不修改 `ci.yml` 的 LibreOffice 版本矩阵，不新增 `LO 27.2.x (gate)` job，不放宽 `release.yml` 的必需作业清单。
- 不引入 Homebrew、Scoop、Docker、Nix、NFPM、签名、SBOM 等发布渠道。
- 不执行真实 tag 推送与 GitHub Release 发布（维护者动作）。

### 1.2 输入来源与追溯

| 来源 | 类型 | 版本或决策状态 | 相关内容 |
| --- | --- | --- | --- |
| `docs/prd/prd-004-loctl-cli-goreleaser.md` | PRD | v0.3 已定稿 | §1.3 已确认决策、FR-01~FR-05、AC-201~AC-219、R-01~R-06 |
| 维护者 2026-12-22 会话决策 | 决策 | 已确认 | 仅改 CLI 包；技能放根 `skills/loctl/SKILL.md` 且面向用户；平台矩阵照搬参考；GoReleaser 命名 + `SHA256SUMS`；`.Tag`/`.CommitDate`/`.FullCommit`；无旧名别名；历史文档加提示；保持 27.2 门禁不动，另案补 CI |
| `AGENTS.md`、`docs/release.md`、`docs/spec/spec-006-v1.0-release-readiness.md`、`Makefile`、`.github/workflows/{ci,release,issue-validator}.yml`、`cmd/lo-convert/*` | 工程现状 | 已在提交 `17abaf5` 核对 | 改名范围、构建入口、发布门禁、文档同步清单 |
| 外部参考：用户提供的 `.goreleaser.yaml`、GoReleaser v2 文档 | 参考配置 | 已核对；本机 goreleaser v2.20.6 实测配置/快照行为 | 平台矩阵、构建字段、snapshot 与 `--skip=publish` 行为 |

| 来源引用 | 需求、决策或约束 | 确认状态 | 对应 SPEC 章节 |
| --- | --- | --- | --- |
| PRD FR-01 / AC-201~AC-206 | CLI 更名、行为不变、旧名清理、无别名 | 已确认 | §2.2、§4.2、§4.4、§5.1、§9 |
| PRD FR-02 / AC-205、AC-207 | 文档/模板/资产同步、历史文档提示 | 已确认 | §5.2、§9.4 |
| PRD FR-03 / AC-208~AC-211 | GoReleaser v2 配置、平台矩阵、归档/校验、构建身份 | 已确认 | §2.4、§4.3、§5.1、§9 |
| PRD FR-04 / AC-212~AC-215、AC-218~AC-219 | release 工作流、门禁保留、干跑、本地入口、CI 配置校验 | 已确认 | §2.3、§5.1、§6、§9 |
| PRD FR-05 / AC-216~AC-217 | 根 `skills/loctl/SKILL.md` 用户操作技能 | 已确认 | §5.5、§9.4 |
| PRD R-02 / 决策「保持门禁不动」 | 27.2 gate 另案补，本轮不改 CI 矩阵/门禁清单 | 已确认（外部前置阻塞） | §1.1、§11.1、§11.2 |

### 1.3 关键设计决策

| 决策 | 选择 | 理由与依据 | 状态 |
| --- | --- | --- | --- |
| CLI 更名范围 | 仅 CLI 目录/标识 + 引擎临时目录前缀；SDK 不变 | PRD 已确认；零公共 API 破坏 | 已确认 |
| 技能路径与定位 | 仓库根 `skills/loctl/SKILL.md`；用户操作指南 | PRD 已确认；与 `.agents/skills/` 开发技能分离 | 已确认 |
| GoReleaser 平台矩阵 | 照搬参考配置全部 os/arch/变体 | PRD 已确认；GoReleaser 自动过滤 Go 工具链不支持的组合，本机实测 31 个目标 | 已确认 |
| 构建身份 | `main.version={{ .Tag }}`、`main.buildTime={{ .CommitDate }}`、`main.commitHash={{ .FullCommit }}` | PRD 已确认；版本保持带 `v` 的 tag 前缀，提交号完整 40 位，构建时间可复现 | 已确认 |
| 归档命名与校验和 | `loctl_{{ .Version }}_{{ title .Os }}_{{ if eq .Arch "amd64" }}x86_64{{ else if eq .Arch "386" }}i386{{ else }}{{ .Arch }}{{ end }}{{ if .Arm }}v{{ .Arm }}{{ end }}.tar.gz/.zip`；校验和 `SHA256SUMS` | PRD 已确认；沿用参考配置的 `uname` 风格（amd64→`x86_64`、386→`i386`、arm→`armv6`） | 已确认 |
| 干跑版本注入方式 | `workflow_dispatch` 在检出 commit 上创建**本地** tag（不推送），执行 `goreleaser release --skip=publish --clean`；不使用 `--snapshot` | 本机 goreleaser v2.20.6 实测：`--snapshot` 会把版本改为 `<version>-SNAPSHOT-<sha>`，不满足「干跑产物 `--version` 体现输入 version」；本地 tag + `--skip=publish` 生成精确版本且不发布 | 本规格定稿 |
| 本地 `make release-snapshot` | `goreleaser release --snapshot --skip=publish --clean` | 仓库无任何 tag 时 GoReleaser 生成 `0.0.0-SNAPSHOT-<sha>` 归档且 `.Tag=v0.0.0`；HEAD 无 tag 但存在历史 tag（如 `v1.0.0`）时使用最近 tag（`.Tag=v1.0.0`，归档 `1.0.0-SNAPSHOT-<sha>`）；不联网发布、无需 token。精确版本验证由干跑/发布路径承担 | 本规格定稿 |
| push/dry-run 版本选择 | `GORELEASER_CURRENT_TAG` 必须显式设为 `${{ steps.tag.outputs.tag }}`（push 与 dispatch 两步都设置） | 本机实测同一 commit 同时有 `v1.0.0`/`v1.1.0` 时，不设置该环境变量 GoReleaser 自动选择最高 tag `v1.1.0`，会绕过 `Resolve tag` 校验；显式设置后锁定为已校验 tag | 本规格定稿 |
| 发布失败清理 | 发布前（push）用 `existing_release` 步骤记录该 tag 是否已有 Release；`release.yml` 在 GoReleaser 发布步骤（`id: publish`）之后增加清理步骤，条件 `if: failure() && github.event_name == 'push' && steps.publish.outcome == 'failure' && steps.existing_release.outputs.exists != 'true'`：本次运行前无既有 Release 且发布步骤失败时，若检测到同 tag Release 则 `gh release delete "$TAG" --yes`（不删 tag） | 满足 PRD US-003/§5.4「不产生/清理半成品 Release」；仅清理本次运行产生的半成品，前序步骤失败或既有 Release 均不误删 | 本规格定稿 |
| 发布门禁 | 保留现有 tag 校验与 CI 必需作业清单（含 `LO 27.2.x (gate)`） | PRD 已确认；27.2 CI job 另案补齐，本轮无 tag 发布验收能力（阻塞项见 §11.1） | 已确认 |
| 配置校验位置 | `ci.yml` 新增独立 `release-config` job：GoReleaser action `install-only` + `make release-check` | PRD FR-04 允许独立 job；避免 quality 矩阵重复安装 GoReleaser，不改变 `make check` 对外依赖 | 本规格定稿 |
| 归档内容 | 包含 `loctl`/`loctl.exe` 与 `LICENSE`，不夹带 README/CHANGELOG/源码/测试 | Apache-2.0 再分发要求随附许可证；使用 `archives.files: ["LICENSE*"]`（实测归档含二进制 + LICENSE） | 本规格定稿 |
| 历史文档处理 | 历史快照保留原文并加固定更名提示；PRD-004/本 SPEC/变更日志/validator 合法匹配例外 | PRD FR-02；避免用 grep 误删必要的变更说明与旧名检测 | 本规格定稿 |

## 2. 架构设计

### 2.1 系统上下文

运行时架构不变：`cmd/loctl` → 根包 `loconvert` → `internal/engine` → `internal/worker` → `internal/uno` → `internal/urp` → `internal/unotype`，`transport/` 与 `internal/platform`、`internal/runtime/*` 保持原有职责。变更集中在交付链路：

- **代码标识**：CLI 目录与字符串常量、引擎暂存目录前缀、测试期望。
- **发布链路**：`.goreleaser.yaml` 为唯一产物配置源；`release.yml` 只负责校验/门禁、安装 GoReleaser、调用 release/干跑、上传干跑 artifact；`ci.yml` 负责配置校验。
- **文档与技能**：当前指南改为 `loctl`；历史快照加提示；新增用户操作技能。

### 2.2 组件与模块

| 组件 | 改动 | 职责边界 |
| --- | --- | --- |
| `cmd/lo-convert/*` → `cmd/loctl/*` | 目录重命名 + 字符串/测试更新；补齐原始错误输出 `loctl: ` 前缀 | 唯一 CLI 实现；`package main`；不改参数解析、业务调用与退出码 |
| `internal/engine/options.go` | 暂存目录前缀 `lo-convert-` → `loctl-` | 仅影响临时目录名前缀，不改生命周期/清理逻辑 |
| `ssh_e2e_test.go`、`windows_smoke_test.go` | 测试注释/key comment/前缀断言更新 | 与实现前缀一致；不改测试语义 |
| `.goreleaser.yaml`（新增） | 定义构建矩阵、ldflags、归档、checksum、changelog、dist | 发布物料唯一配置源；不承担门禁/标签校验 |
| `Makefile` | 更新 `build-cli` 目标；新增 `release-check`、`release-snapshot`；更新 `clean` | 本地开发/发布入口；不复制矩阵定义 |
| `.github/workflows/release.yml` | 保留 tag 解析、CI 门禁、`make check`/`make cross`；替换构建/发布步骤为 GoReleaser action（push/dispatch 均显式 `GORELEASER_CURRENT_TAG`）；干跑用本地 tag + `--skip=publish` + artifact 上传；push 增加既有 Release 预检与发布失败清理步骤（仅发布步骤失败且无既有 Release 时清理） | 发布编排；门禁清单不变；失败清理不删除 tag 与既有 Release |
| `.github/workflows/ci.yml` | 新增 `release-config` job | 运行 `make release-check`；矩阵 job 不动 |
| `.github/workflows/issue-validator.yml` | 环境信息正则同时识别 `loctl` 与旧名（兼容用户旧文本） | 仅校验逻辑；旧名作为合法 legacy 匹配例外保留 |
| `skills/loctl/SKILL.md`（新增） | 面向使用者的 loctl 操作技能 | 不写开发规范/源码架构；命令需与 `loctl help` 一致 |
| 文档族/模板/脚本 | 当前文档全量改 `loctl`；历史快照加更名提示 | 见 §5.2；不改 SDK 名 `loconvert` |

### 2.3 模块协作（发布流程）

```text
push tag vX.Y.Z
  → release.yml: Resolve tag（格式/与 HEAD 一致）
  → Verify release commit passed the required CI matrix（不改，含 27.2 gate）
  → make check ; make cross
  → goreleaser-action@v7 (~> v2): release --clean
      [GITHUB_TOKEN, GORELEASER_CURRENT_TAG=${{ steps.tag.outputs.tag }}]
      → build 31 目标 → archives（loctl + LICENSE）→ SHA256SUMS → changelog → GitHub Release
  → on publish failure (push, 且发布前无既有 Release): 若同 tag 半成品 Release 已存在则 gh release delete "$TAG" --yes（不删 tag）

workflow_dispatch(commit, version)
  → release.yml: Resolve tag（校验 commit==HEAD、version 合法）
  → 跳过 CI 门禁（既有行为）
  → make check ; make cross
  → git tag -f "$VERSION" HEAD（仅本地，不推送）
  → goreleaser-action@v7: release --skip=publish --clean  [GORELEASER_CURRENT_TAG=$VERSION]
      → build/archives/SHA256SUMS（版本=输入 version）→ 不创建 Release
  → upload-artifact: dist/goreleaser/*.tar.gz, *.zip, SHA256SUMS

本地 make release-snapshot
  → goreleaser release --snapshot --skip=publish --clean
      → 归档名使用 snapshot version；二进制内版本取 GoReleaser 解析的 .Tag
        （仓库无任何 tag：v0.0.0；HEAD 无 tag 但存在历史 tag：最近 tag）
```

### 2.4 文件结构

```text
.
├── .goreleaser.yaml                         # 新增
├── Makefile                                 # 修改：build-cli / release-check / release-snapshot / clean
├── .gitignore                               # 修改：/loctl /loctl.exe
├── README.md                                # 修改：安装路径、示例、标题
├── CHANGELOG.md                             # 修改：1.0.0 更名/发布变更说明
├── AGENTS.md                                # 修改：CLI 路径与说明（CLAUDE.md 为符号链接）
├── cmd/
│   ├── lo-convert/                          # 删除/重命名
│   └── loctl/                               # 新增（由 lo-convert 迁移；所有 *.go 同名迁移）
│       ├── args.go / args_test.go
│       ├── batch.go / batch_test.go
│       ├── content.go / content_test.go
│       ├── convert.go / convert_test.go
│       ├── filters.go / filters_test.go
│       ├── health.go / health_test.go
│       ├── interaction.go / interaction_test.go
│       ├── main.go / main_test.go
│       ├── options.go / options_test.go
│       ├── path.go / path_test.go
│       ├── serve.go / serve_test.go
│       └── version.go / version_test.go
├── skills/
│   └── loctl/SKILL.md                       # 新增
├── internal/engine/options.go                # 修改：暂存前缀 loctl-
├── ssh_e2e_test.go                           # 修改：key comment
├── windows_smoke_test.go                     # 修改：注释与前缀匹配
├── examples/README.md                        # 修改：CLI 示例
├── .github/
│   ├── ISSUE_GUIDELINES.md                   # 修改
│   ├── ISSUE_TEMPLATE/{1-bug-report,2-feature-request,3-question,4-performance}.yml  # 修改
│   └── workflows/{ci,release,issue-validator}.yml  # 修改
└── docs/
    ├── architecture.md / deployment.md / design-landing.md / release.md
    ├── sdk-guide.md / decisions-and-open-questions.md   # 修改（当前指南）
    ├── prd/prd-004-... / spec/spec-007-...              # 有意保留旧名说明
    ├── prd/prd-001-* / prd-003 / spec/spec-002,005,006 # 修改：文首加更名提示
    └── reports/ac-012-purego.md / architecture-review-* / m6-interaction-report.md # 文首加提示
```

> 文件清单以现状 grep 为准；实施时若发现新的当前文件引用旧 CLI 名，按 §5.2 规则同步。

## 3. 数据模型

不适用。本需求不涉及数据库、持久化结构或运行时数据模型变化；发布产物元数据（GoReleaser `dist/goreleaser/metadata.json` 等）只作为构建产物存在，不纳入版本控制。

## 4. 接口与交互契约

> **2026-12-30 更新**　§4 和 §9（含 AC-202）已同步[版本查询决策 §6.37](../decisions-and-open-questions.md)。输出示例与各构建方式的取值规则见[发布流程 §1](../release.md)。

### 4.1 接口清单

下表列出 CLI 与 GoReleaser 的接口。

| 接口或操作 | 类型 | 职责 | 调用方与权限 | 输入 | 输出 |
| --- | --- | --- | --- | --- | --- |
| `loctl <command>` | CLI | 与旧 CLI 完全相同的子命令与参数 | 终端用户；本机/远程端点权限 | 原参数 | stdout/stderr 文本、退出码 0/1/2/3/4 |
| `loctl -v` / `loctl --version` / `loctl version` | CLI | 离线读取 CLI 构建信息 | 终端用户 | 无（`version` 拒绝位置参数） | 见 §4.2 |
| `loctl help [command]` | CLI | 显示总帮助或子命令帮助 | 终端用户 | 可选子命令名 | usage 文本（stderr） |
| `goreleaser check` | 构建配置校验 | 校验 `.goreleaser.yaml` v2 schema/语义 | 维护者/CI | 仓库 + `.goreleaser.yaml` | 退出码；错误文本 |
| `goreleaser release --clean` | 发布 | 构建、归档、写校验和、生成 changelog、发布 GitHub Release | `release.yml` push tag | git tag、`GITHUB_TOKEN` | GitHub Release + 归档 + `SHA256SUMS` |
| `goreleaser release --skip=publish --clean` | 干跑 | 构建/归档/校验和，不发布 | `release.yml` dispatch、本机验证 | 本地 tag、commit | `dist/goreleaser` 产物 |
| `goreleaser release --snapshot --skip=publish --clean` | 本地快照 | 快速本地产物，不发布 | `make release-snapshot` | 工作区 | `dist/goreleaser` 产物 |

### 4.2 输入与输出

**CLI 命名与输出契约**：

| 项目 | 更名后契约 |
| --- | --- |
| 目录/导入路径 | `cmd/loctl`；`go install github.com/chaunsin/go-libreoffice-convert/cmd/loctl@latest` |
| FlagSet 名称 | 全局 `flag.FlagSet` 名称为 `loctl`（子命令各自的 FlagSet 保持命令名） |
| 帮助首行 | `Usage:\n  loctl [global flags] <command> [command flags]` |
| 子命令 usage | `Usage:\n  loctl <subcommand> ...`（8 个子命令与 help/version 全部使用 `loctl`） |
| 错误/日志前缀 | 所有 stderr 错误/提示行以 `loctl: ` 开头：除既有 `failUsage`/未知命令/health/filters/convert/batch/serve/content/version 外，需补齐原本直接 `fmt.Fprintln(os.Stderr, err)` 的原始错误——`content.go` 的 `contentFailure`、`serve.go` 的启动与 `ListenAndServe` 失败、`main.go` 的 `closeConverter`；`flag.Parse` 解析错误经统一辅助函数输出 `loctl: ...` 并附对应 usage（`-h/--help` 仅输出 usage）；同步补充测试断言 |
| 版本首行 | `loctl (go-libreoffice-convert)` |
| 版本字段 | 标题下依次输出 `version`、`build_time`、`commit`、`go_version` 和 `os_arch`。每行缩进两个空格，字段名后接冒号，值从第 16 列开始。发布和干跑产物的 `version` 为带 `v` 的 tag，`build_time` 为 RFC3339 提交时间，`commit` 为完整 40 位 SHA |
| 不变项 | 子命令、flag 名称/默认值、`LO_ENDPOINT`/`LO_PASSWORD`、SSH 选项、JSON 输出结构、退出码 0/1/2/3/4 |
| 占位/临时前缀 | 引擎暂存目录前缀 `loctl-`（原 `lo-convert-`） |

**`.goreleaser.yaml` 字段契约**（`version: 2`）：

| 区块 | 字段 | 值/规则 |
| --- | --- | --- |
| 顶部 | 注释 | 许可证头两行 + `# yaml-language-server: $schema=https://goreleaser.com/static/schema.json` |
| 项目 | `project_name` / `dist` | `loctl` / `./dist/goreleaser`（与 `dist/bin` 隔离） |
| builds | `main` / `binary` | `./cmd/loctl` / `loctl` |
| builds | `env` / `flags` | `[CGO_ENABLED=0]` / `["-trimpath"]` |
| builds | `goos` | `[linux, windows, darwin, freebsd, openbsd, netbsd]` |
| builds | `goarch` | `[amd64, arm, arm64, 386, s390x, ppc64, riscv64, ppc64le, mips, mipsle, mips64, mips64le, loong64]` |
| builds | 变体 | `goamd64: [v1]`、`goarm: [6]`、`goarm64: [v8.0]`、`gomips: [hardfloat]`、`go386: [sse2]`、`goppc64: [power8]`、`goriscv64: [rva22u64]` |
| builds | `ldflags` | `-s -w -X main.version={{ .Tag }} -X main.buildTime={{ .CommitDate }} -X main.commitHash={{ .FullCommit }}` |
| archives | `formats` / `format_overrides` | 默认 `tar.gz`；`goos: windows` 覆盖为 `zip` |
| archives | `name_template` | `loctl_{{ .Version }}_{{ title .Os }}_{{ if eq .Arch "amd64" }}x86_64{{ else if eq .Arch "386" }}i386{{ else }}{{ .Arch }}{{ end }}{{ if .Arm }}v{{ .Arm }}{{ end }}` |
| archives | `files` | `["LICENSE*"]`（归档包含二进制 `loctl`/`loctl.exe` + `LICENSE`；不附带 README/CHANGELOG/源码/测试） |
| checksum | `name_template` / 算法 | `SHA256SUMS` / `sha256`（默认） |
| changelog | 排序/过滤 | `sort: asc`；`filters.exclude: ["^docs:", "^test:", "^chore:", "^ci:"]` |
| release | 策略 | 沿用 GoReleaser 默认（非 draft、非 prerelease；当前仓库创建 GitHub Release） |
| 禁止项 | — | 不配置 `before.hooks`（不执行 `go mod tidy`/`go generate` 等改写工作区）；不配置 docker/brew/scoop/nfpm/sign/sbom |

**GoReleaser 实测事实（goreleaser v2.20.6，Go 1.27.5）**：

- 上述完整矩阵自动过滤非法组合，得到 **31 个合法构建目标**（如 `darwin/amd64+arm64`、`linux` 的全部 13 架构合法组合、`windows/amd64+arm64+386`、`freebsd/openbsd/netbsd` 的合法组合等）；`go build` 全部成功。
- **同 commit 多 tag**：同一 commit 同时有 `v1.0.0`、`v1.1.0` 且不设置 `GORELEASER_CURRENT_TAG` 时，GoReleaser 自动选择最高 tag `v1.1.0`；显式设置 `GORELEASER_CURRENT_TAG=v1.0.0` 时锁定为 `v1.0.0`（实测确认）。
- **snapshot 版本**：仓库无任何 tag 时 `.Tag=v0.0.0`、`Version=0.0.0-SNAPSHOT-<sha>`；存在历史 tag（如 `v1.0.0`）且 HEAD 无 tag 时使用最近 tag，`.Tag=v1.0.0`、`Version=1.0.0-SNAPSHOT-<sha>`；归档名使用 snapshot `Version`。
- 本地创建 tag 后执行 `goreleaser release --skip=publish --clean`：归档名使用精确 `Version`（如 `loctl_1.0.0_Linux_x86_64.tar.gz`），无需 `GITHUB_TOKEN`，不创建 Release；**要求工作树干净**（实测 dirty worktree 报 `git is in a dirty state`）。
- `archives.files: ["LICENSE*"]` 时归档含二进制 + `LICENSE`（实测确认）；不再出现 `none*` 的空匹配日志。

### 4.3 错误契约

| 场景 | 传播方式/退出码 | 触发条件 | 用户/调用方可见结果 |
| --- | --- | --- | --- |
| CLI 用法/参数错误 | 退出码 1 | 与更名前相同 | stderr 前缀 `loctl: ...`，usage 使用 `loctl` |
| 版本输出写入失败 | 退出码 2 | 写入 stdout 失败 | stderr 输出 `loctl: version: <err>` |
| 转换失败 | 退出码 2 | 与更名前相同 | 前缀 `loctl: convert <src>: <CODE>: ...` |
| 批量部分失败 | 退出码 3 | 与更名前相同 | 与更名前一致的逐项结果与退出码 |
| 健康检查不健康 | 退出码 4 | 仅 `health` 子命令 | 探测失败 `loctl: health: unhealthy: ...`；启动/配置失败 `loctl: health: <err>` |
| GoReleaser 配置非法 | `goreleaser check` / `make release-check` 非 0 | 配置字段错误/废弃/缺失 | CI `release-config` job 失败；不进入发布 |
| tag 格式/提交不一致 | `Resolve tag` 步骤失败（workflow 失败） | tag 不匹配 `^v\d+\.\d+\.\d+$`，或 dispatch commit != HEAD，或 tag 解引用 SHA != HEAD | 不调用 GoReleaser，不产生 Release |
| 发布门禁不满足 | `Verify release commit...` 失败（仅 push） | 默认分支无同 SHA 成功 `ci.yml` 或缺少任一必需 job（当前含 `LO 27.2.x (gate)`） | 不调用 GoReleaser，不产生 Release/资产 |
| GoReleaser 构建/归档失败 | workflow 失败 | 平台构建错误、磁盘/权限等 | 发布阶段未执行，不留空 Release；需修复后重跑 |
| GoReleaser 发布上传失败 | workflow 失败 | GitHub API/网络失败 | 发布步骤 `id: publish` 失败且发布前 `existing_release.outputs.exists != 'true'` 时，清理步骤检测同 tag Release 并 `gh release delete "$TAG" --yes`（不删 tag、不删既有 Release）；无残留半成品后由维护者重试 |
| 干跑版本不合法 | 同 tag 格式失败 | dispatch `version` 不匹配 `^v\d+\.\d+\.\d+$` | workflow 失败，不生成临时 tag、不调用 GoReleaser |

### 4.4 兼容性变化

- **版本查询脚本**：原先从首行截取版本号的脚本应改读 `version` 字段。原先读取 `runtime:` 行的脚本可通过 `loctl health` 查询 LibreOffice 实例的产品名和版本。
- **破坏性变更**：CLI 命令名与导入路径由 `lo-convert` 改为 `loctl`，不保留旧名；使用旧命令的脚本需改为 `loctl`。`cmd/lo-convert` 不再存在。
- **兼容范围**：SDK 包 `loconvert`、Go Module 路径、公共 API、错误码和指标沿用原约定。版本查询的退出码见 §4.3。
- **产物变化**：发布归档名由 `lo-convert-<tag>-<os>-<arch>.(tar.gz|zip)` 变为 GoReleaser 模板名（如 `loctl_1.0.0_Linux_x86_64.tar.gz`）；归档内含 `loctl`/`loctl.exe` 与 `LICENSE`；校验和文件名保持 `SHA256SUMS`；发布文件集合变为完整矩阵（实测 31 个归档 + 1 个校验和）。
- **迁移**：CHANGELOG 与 `docs/release.md` 说明新命令/新产物名；历史文档加提示；不提供旧名 shim。

## 5. 业务逻辑

### 5.1 核心流程

**A. CLI 更名与构建**

1. 使用 `git mv`/目录迁移将 `cmd/lo-convert` 全量移至 `cmd/loctl`，保持所有文件名与 `package main` 声明。
2. 逐文件替换 CLI 标识（见 §5.2 清单）；为原本直接打印的原始错误（`contentFailure`、serve 启动/监听错误、`closeConverter`）补齐 `loctl: ` 前缀并新增/更新测试；更新测试期望；运行 `gofmt`/`make lintfix` 与 `make check`。
3. 更新 `Makefile`：
   - `build-cli`：`CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.version=$(VERSION) -X main.buildTime=$$(date -u +%Y-%m-%dT%H:%M:%SZ) -X main.commitHash=$$(git rev-parse HEAD 2>/dev/null || echo unknown)" -o $(BUILD_DIR)/loctl ./cmd/loctl`
   - 新增 `GORELEASER ?= goreleaser`；`release-check`: `$(GORELEASER) check`；`release-snapshot`: `$(GORELEASER) release --snapshot --skip=publish --clean`
   - `clean`：`$(GO) clean; rm -f coverage.out; rm -rf dist`（`dist/` 为 `.gitignore` 构建产物，删除不涉及源码）
   - 更新 `help` 描述与 `.PHONY`
4. 更新 `.gitignore` 根目录忽略项 `/loctl`、`/loctl.exe`（保留 `dist/` 忽略；不忽略 `cmd/loctl` 源码目录）。

**B. 发布配置与工作流**

1. 新增 `.goreleaser.yaml`，字段契约见 §4.2。
2. `release.yml` 保留：
   - 顶部许可证头、触发条件、`permissions`、`resolve tag` 步骤、`Verify release commit passed the required CI matrix` 步骤（逐字保留作业清单与正则，含 `LO 27.2.x`）、`make check`、`make cross`、`workflow_dispatch` 输入定义。
3. `release.yml` 修改：
   - `workflow_dispatch` 在 `make cross` 后增加步骤：`git tag -f "${{ steps.tag.outputs.tag }}" HEAD`（仅本地，不推送）。
   - 删除 `Build versioned CLI binaries for all platforms`、`Create GitHub Release`、`Upload dry-run archives` 旧步骤。
   - 新增正式发布步骤：`if: github.event_name == 'push'`，`uses: goreleaser/goreleaser-action@v7`，`with: { distribution: goreleaser, version: "~> v2", args: "release --clean" }`，`env: { GITHUB_TOKEN: "${{ github.token }}", GORELEASER_CURRENT_TAG: "${{ steps.tag.outputs.tag }}" }`。显式设置 `GORELEASER_CURRENT_TAG` 防止同一 commit 多 tag 时 GoReleaser 自选最高 tag 绕过校验。
   - 新增干跑步骤：`if: github.event_name == 'workflow_dispatch'`，同一 action，`args: "release --skip=publish --clean"`，`env` 设置 `GORELEASER_CURRENT_TAG: ${{ steps.tag.outputs.tag }}`（同样必须显式设置；无需发布权限也可运行；workflow 级保留 `contents: write` 以兼容 push）。
   - 在正式发布步骤前新增既有 Release 预检（仅 push）：`id: existing_release`，用 `gh release view "$TAG" --repo "$GITHUB_REPOSITORY"` 判定并输出 `exists=true/false`；正式发布步骤加 `id: publish`。
   - 新增失败清理步骤（位于 GoReleaser 发布步骤之后）：`if: failure() && github.event_name == 'push' && steps.publish.outcome == 'failure' && steps.existing_release.outputs.exists != 'true'`，`env: { GH_TOKEN: "${{ github.token }}", TAG: "${{ steps.tag.outputs.tag }}" }`；`TAG` 为空时直接跳过，否则 `gh release view "$TAG" --repo "$GITHUB_REPOSITORY"` 判断该 tag 是否已有 Release，存在则执行 `gh release delete "$TAG" --repo "$GITHUB_REPOSITORY" --yes` 删除本次产生的半成品 Release（**不删除 tag，也不删除既有 Release**）；不存在则直接跳过。只有 GoReleaser 发布步骤自身失败且本次运行前不存在既有 Release 时才会运行，前序步骤（门禁、`make check`/`make cross`）失败时发布步骤被跳过，清理不会执行。
   - 新增上传步骤（仅 dispatch）：`actions/upload-artifact@v7`，name `loctl-${{ steps.tag.outputs.tag }}-${{ steps.tag.outputs.sha }}`，path 为 `dist/goreleaser/*.tar.gz`、`dist/goreleaser/*.zip`、`dist/goreleaser/SHA256SUMS`，`if-no-files-found: error`。
4. `ci.yml` 新增独立 job：
   - `release-config`：`runs-on: ubuntu-latest`；`actions/checkout@v7`；`actions/setup-go@v7`（`go-version: 'stable'`，`cache: false`）；`goreleaser/goreleaser-action@v7`（`version: "~> v2"`, `install-only: true`）；`run: make release-check`。
   - 不改 `quality`/`cross`/`lo-matrix`/`windows-smoke`/`ssh-e2e` 现有步骤与 `release.yml` 必需作业清单。

**C. 文档与技能**

1. 当前文档/模板/脚本按 §5.2 全量替换 CLI 名；`docs/release.md` 按 §5.4 重写发布流程段落。
2. 历史文档逐文件在 H1 后加固定提示（不改正文旧命令）。
3. 编写 `skills/loctl/SKILL.md`，内容按 PRD FR-05 与 §5.5 大纲；示例以实际 `loctl help` 输出核对。

### 5.2 校验规则与替换清单

**必须替换为 `loctl` 的位置（当前有效文件）**：

- `cmd/loctl/*.go` 与 `*_test.go`：所有 help/usage/error/log 前缀、`flag.NewFlagSet` 名、注释中的旧命令名、版本输出首行；**补齐原始错误前缀**：`content.go` `contentFailure`、`serve.go` 启动与 `ListenAndServe` 错误、`main.go` `closeConverter` 的 stderr 输出改为 `loctl: ...`；`flag.Parse` 错误统一经 `parseFlags` 输出 `loctl: ...` 并附 usage；测试期望同步。
- `internal/engine/options.go`：`os.MkdirTemp(base, "lo-convert-")` → `"loctl-"`；相关注释。
- `ssh_e2e_test.go`、`windows_smoke_test.go`：key comment、注释与临时目录前缀断言。
- `Makefile`、`.gitignore`、`README.md`、`AGENTS.md`、`CHANGELOG.md`、`examples/README.md`。
- 当前指南：`docs/architecture.md`、`docs/deployment.md`、`docs/design-landing.md`、`docs/release.md`、`docs/sdk-guide.md`、`docs/decisions-and-open-questions.md`（若 grep 发现其他当前文档引用旧名，同样替换）。
- `.github/ISSUE_GUIDELINES.md`、`.github/ISSUE_TEMPLATE/*.yml`、`.github/workflows/release.yml`（由新流程自然清除旧名）、`.github/workflows/ci.yml`（SSH key 注释 `loctl-ci`）。除替换命令名外，一并修正不可执行示例：`.github/ISSUE_TEMPLATE/1-bug-report.yml:45,79` 的 `-i/-o/--runtime` 改为实际语法（如 `loctl convert --format pdf input.docx output.pdf`、`loctl convert --format pdf document.docx document.pdf`）；`.github/ISSUE_GUIDELINES.md:123` 的 `version <version>` 改为 `loctl --version` 或 `loctl version`。
- `.github/workflows/issue-validator.yml`：环境信息正则改为同时匹配 `loctl` 与旧名（如 `/...|loctl|lo-convert/i`），保证旧文本用户仍被识别；这是**唯一允许保留旧名作为匹配模式的当前文件**（需在验证说明中作为 allowlist）。

**禁止替换**：`package loconvert`、import `loconvert "github.com/chaunsin/go-libreoffice-convert"`、`loconvert_*` 指标、Go Module 路径、根包文档/示例中的 SDK 名称。

**历史快照处理**：对 `docs/prd/prd-001-*`、`docs/prd/prd-003-*`、`docs/spec/spec-002-*`、`docs/spec/spec-005-*`、`docs/spec/spec-006-*`、`docs/reports/*` 中仍出现旧 CLI 名的文件，在 H1 标题后（空行后）添加固定提示：

> **CLI 更名提示（2026-12-22，PRD-004）**：命令行工具已更名为 `loctl`，下文旧命令仅作历史记录，当前用法见 `README.md`、`docs/release.md` 与 `skills/loctl/SKILL.md`。

允许保留旧名的**验证 allowlist**：上述历史快照、`docs/prd/prd-004-loctl-cli-goreleaser.md`、`docs/spec/spec-007-loctl-cli-goreleaser.md`、`CHANGELOG.md` 中的迁移说明条目、`.github/workflows/issue-validator.yml` 的 legacy 匹配分支、`.git`/`.workbuddy`/`references`/`dist` 等忽略目录。其余当前文件命中旧名即视为未完成。

### 5.3 状态与生命周期

**Release 工作流状态**：

- tag push：`resolve → gate(verify CI) → make check → make cross → existing Release 预检 → goreleaser release → GitHub Release`；任一步失败即终止，不执行后续发布；仅发布步骤失败（`steps.publish.outcome == 'failure'`）且运行前无既有 Release 时，清理步骤若发现同 tag 半成品 Release 则删除（不删 tag、不删既有 Release）。
- workflow_dispatch：`resolve → (skip gate) → make check → make cross → local tag → goreleaser release --skip=publish → upload artifact`；不创建远端 tag、不创建 Release。
- 本地：`make release-check` 校验配置；`make release-snapshot` 生成快照产物；均无远端副作用。

**CLI 运行时生命周期不变**：Standalone 启动/回收、Remote/SSH、serve 的请求处理、批量/流式语义均保持原实现，仅改名和前缀。

### 5.4 边缘情况

- **本地 snapshot 版本**：仓库无任何 tag 时 GoReleaser 归档为 `0.0.0-SNAPSHOT-<sha>`、二进制 `version` 为 `.Tag=v0.0.0`；HEAD 无 tag 但存在历史 tag（如 `v1.0.0`）时使用最近 tag：归档 `1.0.0-SNAPSHOT-<sha>`、二进制 `version=v1.0.0`。不在本地 snapshot 上断言精确发布版本，精确版本由干跑/发布产物验证。
- **本地非 snapshot 命令前提**：`goreleaser release --skip=publish --clean` 要求工作树干净且有可解析 git remote；工作树 dirty 时实测报 `git is in a dirty state`。本地需要脏工作树产物时使用 `make release-snapshot`（snapshot 模式跳过 git 校验）或临时 clone。干跑工作流 checkout 后工作树干净，满足要求。
- **干跑同一版本重复执行**：工作流每次新 checkout，`git tag -f` 覆盖本地 tag 安全；不推送远端。`version` 与已有远端 tag 重名但不发布，仅影响 workflow artifact 名；允许。
- **Go 工具链架构支持变化**：GoReleaser 自动过滤不支持的 os/arch 组合，产物数量以实际 `go tool dist list`/GoReleaser 目标为准（当前 31 个）；不得手工维护平台清单绕过 `.goreleaser.yaml`。
- **Windows 归档**：扩展名 `.zip`，归档内为 `loctl.exe`；文件名模板仍用 `.Arch` 规则（`amd64`→`x86_64`、`386`→`i386`）。
- **armv6 命名**：`goarm: [6]` 时 `name_template` 末尾 `v{{ .Arm }}` 生成 `armv6`；arm64 无 `.Arm` 后缀。
- **归档内容含 `LICENSE`**：按 Apache-2.0 再分发要求，归档包含 `loctl`/`loctl.exe` 与 `LICENSE`（`archives.files: ["LICENSE*"]`），不夹带 README/CHANGELOG/源码/测试；`docs/release.md` 同步说明归档内容。
- **本地未安装 GoReleaser**：`make release-check`/`release-snapshot` 报 command not found；文档说明需 GoReleaser v2（CI 通过 action 安装）。
- **本地 git 无 origin**：`goreleaser check` 的 SCM 检查可能需要可解析的 git remote；正常 clone/CI 满足；若失败先配置 remote。
- **旧名 grep 命中**：只允许 §5.2 allowlist 中的位置；`docs/release.md` 中旧产物命名说明若为迁移对比可保留但需明确标注为旧命名；更推荐不保留旧的命令示例。

`docs/release.md` 重写要点：

- §1 版本策略：`cmd/loctl/version.go`；GoReleaser ldflags 使用 `.Tag`/`.CommitDate`/`.FullCommit`；说明 `make build-cli` 的本地时间注入与 release 时间语义；保留版本一致五处约定与 `workflow_dispatch` 默认 `v1.0.0`。
- §2 检查清单：新增 `make release-check`；将产物检查改述为配置矩阵归档（附 31 目标说明/以实际为准，归档含二进制 + `LICENSE`）与 `SHA256SUMS`；保留 27.2 gate 警告及「另案补 CI」说明。
- §3 发布步骤：tag 推送 → GoReleaser `release --clean`（`GORELEASER_CURRENT_TAG` 锁定版本；发布失败时仅清理本次产生的残留 Release，不删既有 Release）；dry-run 说明本地 tag + `release --skip=publish --clean` 与 artifact 下载；新产物命名示例。
- §4 外部 import 冒烟：临时目录/模块名由 `lo-convert` 更新为 `loctl`，SDK import 示例保持 `loconvert`。
- §5 CI 矩阵：在硬门禁表中补充 `release-config`（`goreleaser check`）；不改变 26.8.3.1/26.2.7.2 现状记录。

### 5.5 技能内容大纲（`skills/loctl/SKILL.md`）

- Frontmatter：`name: loctl`；`description` 覆盖「使用 loctl 命令行完成 LibreOffice 文档转换、批量转换、预览/文本提取、远程与 SSH、过滤器/健康检查、HTTP 服务与版本查询；用户需要操作 CLI 而非 SDK 时使用」。
- 正文至少包含：
  1. 适用场景/前置条件（本机 LibreOffice 或远程端点；不得用 `soffice --convert-to` 替代 loctl）。
  2. 8 个子命令速查（`convert`/`batch`/`preview`/`extract`/`filters`/`health`/`serve`/`version`），最小可运行示例。
  3. 全局参数规则：必须写在子命令前；`-e/--endpoint` 与 `LO_ENDPOINT`、`-t/--timeout`、`--remote`、SSH 参数与 `--transfer-files`、`-v/--version`；提示先查 `loctl help <command>`。
  4. 密码安全：`-P/--password-file` 权限 `0600`、`-` 读 stdin；`convert` 还支持 `--password` 与 `LO_PASSWORD` 环境变量兜底（优先级 `--password` > `--password-file` > `LO_PASSWORD`）；`batch` **不读取 `LO_PASSWORD`**，仅支持 `--passwords`（逗号分隔、按 FILE 顺序、空项表示无密码）与 `--password-file`（每文件一行）；避免命令行历史泄漏；不写日志/不落盘。
  5. 典型工作流：单文件/批量/加密/远程/SSH/health/filters/version/preview/extract、`serve --listen 127.0.0.1:8080 --workers 2`、`/healthz`、`/metrics`、`POST /v1/convert?format=pdf`。
  6. 退出码与排障：0/1/2/3/4 含义、`loctl:` 前缀、先 health/filters、检查密码文件权限/端点/SSH 参数。
  7. 安全防护与边界：置顶强制安全规则——禁止读取/暴露 SSH 私钥及其它私钥/凭据（只传文件路径）、敏感读取与网络/SSH/写入/删除/服务等危险操作须用户明确授权、最小权限与数据外传边界；serve 仅回环、输入输出 64 MiB 限制、不要暴露公网；远程只连可信端点；`--transfer-files` 与共享目录区别。
- 禁止写入仓库开发规范、Go 编码准则、源码架构或贡献流程；所有命令需与当前 `loctl help` 输出一致。

## 6. 错误处理

| 错误码或类型 | 传播方式或状态 | 触发条件 | 调用方或用户可见结果 |
| --- | --- | --- | --- |
| CLI usage/参数/配置错误 | 退出码 1，stderr | 与更名前一致 | `loctl: ...` 前缀；测试断言更新 |
| 转换失败（含密码/格式/IO） | 退出码 2，stderr | 与更名前一致 | `loctl: convert/diagnostic...: CODE: ...`；`preview`/`extract` 的 `contentFailure` 输出补齐 `loctl: ` 前缀 |
| 批量部分失败 | 退出码 3，结果输出 | 与更名前一致 | 逐项结果与退出码不变 |
| health 不健康 | 退出码 4 | 与更名前一致 | 探测失败 `loctl: health: unhealthy: ...`；启动/配置失败 `loctl: health: <err>` |
| serve 启动/监听失败、Close 失败 | 退出码 1 或 2（沿用现状），stderr | 端口占用、端点不可用、关闭失败等 | 统一以 `loctl: ` 前缀输出错误（修复原先直接打印原始 err） |
| `.goreleaser.yaml` 校验失败 | CI job 失败 | `goreleaser check` 返回非 0 | `release-config` job 失败，阻止合并/发布 |
| tag/输入校验失败 | workflow 失败 | tag 格式、commit 与 HEAD 不一致、dispatch 参数非法 | 不创建本地 tag、不调用 GoReleaser |
| 发布门禁失败 | workflow 失败 | 缺少同 SHA 成功 CI/必需 job（含 27.2 gate） | 不调用 GoReleaser；`docs/release.md` 保留警告 |
| 干跑/发布 GoReleaser 失败 | workflow 失败 | 编译、归档、校验和、GitHub API、上传失败 | 不产生成功 Release；正式发布步骤自身失败且本次运行前无既有 Release 时，清理步骤会删除同 tag 半成品 Release（不删 tag、不删既有 Release）；维护者核验后重跑 |
| 本地 `make release-*` 依赖缺失/环境不满足 | make 或 goreleaser 非 0 | 未安装 goreleaser、git remote 缺失，或非 snapshot 命令工作树 dirty | 明确命令错误；安装 GoReleaser v2、配置 origin 并提交/清理工作树或改用 `make release-snapshot` |

**重试与恢复**：CLI 无新增重试逻辑；发布工作流 `workflow_dispatch` 可重复执行；tag push 发布步骤失败后由清理步骤删除本次运行产生的同 tag 残留 Release（前序步骤失败或运行前已有 Release 时不会删除），维护者修复问题后可重新运行工作流/重试（不得在失败 state 下伪造 tag）。GoReleaser 发布前的构建/归档全部完成后才进入 publish，避免构建失败留下 Release；发布阶段失败且运行前无既有 Release 时由清理步骤兜底。

**依赖失败与降级**：无运行时降级变化；若 `goreleaser-action`/GoReleaser 安装失败，workflow 失败，不回退到手写脚本。GoReleaser 版本用 `~> v2` 浮动（按项目 CI 版本约定），升级主版本需另行验证。

## 7. 安全设计

### 7.1 身份与权限

- `release.yml` job 权限保持 `contents: write`（创建/失败清理 GitHub Release）；`actions: read`、workflow 级 `contents: read` 保留；仅使用 `github.token`，失败清理步骤同样使用 `GH_TOKEN: ${{ github.token }}`，不引入 PAT/额外 secret。
- 干跑步骤 `--skip=publish` 不创建 Release；即使 job 有写权限也不执行远端写入（本地临时 tag 不推送）。
- `ci.yml` 的 `release-config` job 沿用默认 `contents: read` 权限，仅校验配置。
- `skills/loctl/SKILL.md` 面向用户，不包含维护者凭证、私有路径或发布流程秘密。

### 7.2 输入安全

- CLI 参数校验、密码处理与文件权限逻辑不变；仅输出前缀改变。
- 工作流输入 `commit`/`version` 沿用严格校验（40 位小写 hex commit 与 `^v\d+\.\d+\.\d+$` version），防命令注入/非法 tag；本地 `git tag -f` 使用已校验变量并加引号。
- `.goreleaser.yaml` 不执行外部脚本/钩子（无 `before.hooks`），减少供应链面。

### 7.3 数据保护

- 归档仅包含 `loctl`/`loctl.exe` 与 `LICENSE`，不夹带 `.git`、环境文件、测试 fixture、README 或源码；内置 `LICENSE` 满足 Apache-2.0 再分发要求。
- 技能重申密码通过文件/标准输入传递、文件权限 `0600`、密码不落日志；发布过程不接触文档内容/密码。
- 文档更新不写入任何真实 token、密码或私有路径；示例中使用占位路径。

## 8. 性能设计

### 8.1 负载与目标

- CLI 运行时性能无要求变化（仅字符串改名，无热点逻辑改动）。
- 发布构建工作量：六平台旧流程（6 目标）→ 完整矩阵（当前 31 目标、31 个归档）；CI/发布耗时增加，但属于低频发布作业，可接受。PRD 已确认该矩阵；无吞吐/延迟 SLA。

### 8.2 实现策略

- 不在 `release.yml` 中重复平台列表；由 GoReleaser 内部并发/调度构建，`--clean` 保证产物隔离。
- `ci.yml` 用独立 `release-config` job 而非在每个 quality matrix 重复安装/执行 GoReleaser，减少 CI 开销。
- 本地 `make release-snapshot` 可选使用 `--snapshot` 快速验证配置；发布前以干跑/正式产物校验精确版本。

### 8.3 数据访问

不适用（无数据库/外部数据访问变化）。GoReleaser 仅在发布阶段访问 GitHub Releases API；干跑/本地快照不访问（本地 check 仅读取 git 元数据/远程引用解析）。

## 9. 测试与验证

### 9.1 单元测试

- 迁移并更新 `cmd/loctl/*_test.go` 的所有命令名/usage/错误期望为 `loctl`；已有测试覆盖：
  - `TestBuildInfo` 核对 §4.2 的标题、字段顺序、缩进、值对齐和构建信息回退规则；
  - `TestVersionUsage`、`TestHelpCommand`、各子命令 usage、未知命令/参数错误前缀、退出码断言；
  - `TestVersionWithoutLibreOffice` 拦截转换器创建，覆盖三个版本入口和带远程参数的 `version` 子命令；
  - `TestVersionWriteFailure` 验证 stdout 写入失败时返回退出码 2 并向 stderr 报错。
- 新增/更新原始错误前缀测试：`contentFailure`（preview/extract 失败）、`serve` 启动失败与监听错误、`closeConverter` 失败时 stderr 以 `loctl: ` 开头；mock 掉 `newConverter`/监听器触发错误路径。
  - `internal/engine` 测试：暂存前缀断言由 `lo-convert-` 更新为 `loctl-`（如有）；`go test -race ./...` 全部通过。
- 覆盖率、lint、纯 Go 构建沿用现有质量门，不低于阈值（85%）。

### 9.2 集成测试

- **本地发布链路验证**（需 GoReleaser v2、已配置 git remote、工作树干净）：
  - `make release-check`：`goreleaser check` 退出 0。
  - `make release-snapshot`：无 `GITHUB_TOKEN`（snapshot 模式允许脏工作树）；查看 `dist/goreleaser` 存在全部合法组合归档（当前 31 个）与 `SHA256SUMS`；解压抽样检查归档仅含 `loctl`/`loctl.exe` 与 `LICENSE`；`sha256sum -c SHA256SUMS` 通过；运行当前平台二进制 `--version` 验证 `loctl` 标识与注入字段。
- **干跑版本注入模拟**（不发布，可在临时 clone 或临时本地 tag 验证；不提交 tag；需干净工作树）：
  - 在候选 commit 上 `git tag -f v1.0.0 HEAD` 后执行 `GORELEASER_CURRENT_TAG=v1.0.0 goreleaser release --skip=publish --clean`，确认归档名精确为 `loctl_1.0.0_<Os>_<arch>.tar.gz`（Windows `.zip`），产物 `--version` 的 `version` 字段为 `v1.0.0`、`commit` 为完整 40 位 SHA、`build_time` 为 RFC3339；验证后删除临时 tag（若在真实仓库验证需确保不推送）。
  - **多 tag 锁定验证**：在同一 commit 再打本地 `v1.1.0`，分别以 `GORELEASER_CURRENT_TAG=v1.0.0` 与 `v1.1.0` 执行（或验证未设置 env 会选最高 tag 的风险），确认显式 env 时归档/版本严格等于指定 tag；验证后删除临时 tag。
- **GitHub Actions 验证（合并后由维护者/实现验收执行）**：
  - `workflow_dispatch`：填候选 `commit` 与 `version`，确认无 GitHub Release 创建，artifact `loctl-<version>-<sha>` 可下载且包含全部归档与 `SHA256SUMS`，`--version` 匹配输入。
  - 正式发布流程静态核对：两个 GoReleaser 步骤均设置 `GORELEASER_CURRENT_TAG`；发布前存在 `existing_release` 预检、发布步骤带 `id: publish`；清理步骤条件为 `if: failure() && github.event_name == 'push' && steps.publish.outcome == 'failure' && steps.existing_release.outputs.exists != 'true'` 且先 `gh release view` 再 `gh release delete "$TAG" --yes`（不删 tag）。失败清理可在私有 fork/测试仓库通过制造上传失败验证，不在正式仓库故意触发。
  - tag push：按 R-02 当前会被门禁阻断（预期）；仅当另案补齐 `LO 27.2.x (gate)` 后可在发布窗口验证 GoReleaser 创建 Release（AC-212 状态为受外部阻塞，不因本实现失败归因）。

### 9.3 异常与边界测试

- `goreleaser check` 对错误配置（临时副本删除 `version` 或错误字段）返回非 0（可在 `/tmp` 拷贝配置验证，不提交）；CI `release-config` job 中验证。
- 非法 tag/version（如 `v1.0`、`1.0.0`）在 `Resolve tag` 失败，GoReleaser 步骤不执行。
- `workflow_dispatch` 输入 commit 与 HEAD 不一致 → `Resolve tag` 失败。
- snapshot 边界：仓库完全无 tag 执行 `make release-snapshot` → `0.0.0-SNAPSHOT-<sha>` 归档、二进制 `v0.0.0`；存在历史 tag `v1.0.0` 且 HEAD 无 tag → `1.0.0-SNAPSHOT-<sha>` 归档、二进制 `v1.0.0`；均不要求 token。
- 非 snapshot `goreleaser release --skip=publish --clean` 在 dirty worktree 下失败（`git is in a dirty state`，预期）；应改用干净 clone 或 `make release-snapshot`。
- 构建产物检查：Windows zip 内为 `loctl.exe` + `LICENSE`；Unix 归档内为 `loctl` + `LICENSE`；`386` 归档名含 `i386`；`arm` 归档名含 `armv6`。
- 文档 grep 边界：按 §5.2 allowlist 检查当前文件无旧名；历史文件均带提示；issue-validator 正则可识别旧名和新名；Issue 模板/指南中的 CLI 示例逐条对照 `loctl help` 可执行（无 `-i/-o/--runtime`、无 `version <version>`）。
- 原始错误前缀边界：触发 `preview`/`extract` 失败、`serve` 启动失败（无效监听地址/端点不可用）、`close` 失败时，stderr 行首均为 `loctl: `；全局与各子命令未知 flag、非法 flag 值等 `flag.Parse` 错误同样以 `loctl: ` 开头并附 usage，退出码 1。
- 技能验证：逐条对照 `loctl help` 与 `loctl help <command>`；所有示例使用 `loctl`，不出现旧名或未列出的 flag；明确 `LO_PASSWORD` 仅适用于 `convert`。

### 9.4 需求与决策验证映射

| 来源引用 | 验收标准或约束 | 验证方式 | 预期结果 | 确认状态 |
| --- | --- | --- | --- | --- |
| AC-201 | CLI 目录/安装路径更名 | `test -d cmd/loctl && ! test -d cmd/lo-convert`；`go list ./cmd/...`；`go install ./cmd/loctl`（或检查 `go build -o ... ./cmd/loctl`） | 仅 `cmd/loctl`（package main）；安装/构建产物名 `loctl` | 已确认 |
| AC-202 | 版本输出 | 执行 `go test ./cmd/loctl -run TestVersionWithoutLibreOffice`，再用 `make build-cli` 构建并分别运行 `dist/bin/loctl -v`、`dist/bin/loctl --version` 和 `dist/bin/loctl version` | stdout 逐字节相同，符合 §4.2 的标题和五个字段，stderr 为空，退出码为 0，转换器创建次数为 0 | 已确认 |
| AC-203 | 帮助与错误标识 | `dist/bin/loctl help`、`help <cmd>`、错误命令/参数（含 flag 解析错误）；触发 contentFailure/serve 启动失败/close 失败 | usage 与所有 stderr 错误行前缀均为 `loctl:`；原始错误（原直接打印 err 的位置）已补齐前缀；语义/退出码不变 | 已确认 |
| AC-204 | 行为无回归 | `make check`（lint-config/build/test（含 race）/cover-check/lint） | 全部通过；测试仅名称/前缀期望变化 | 已确认 |
| AC-205 | 当前资产清理 | `git grep -n "lo-convert" -- .`（未跟踪的新文件先 `git add`，或 `grep -Rn` 排除忽略目录）对照 §5.2 allowlist；检查 `.gitignore` | 当前有效文件无旧名（allowlist 除外）；无旧二进制忽略项 | 已确认 |
| AC-206 | SDK 未受影响 | 检查 `package loconvert`、`go.mod`、`loconvert_` 前缀；运行 `docs/release.md` §4 外部 import 冒烟 | SDK/模块/指标不变，冒烟通过 | 已确认 |
| AC-207 | 文档与迁移说明 | 检查 README、`docs/release.md`、`AGENTS.md`、`CHANGELOG.md`、历史文档提示、Issue 模板/指南示例 | 示例全 `loctl` 且语法可执行（修正 `-i/-o/--runtime` 与 `version <version>`）；release 文档描述 GoReleaser、归档含 LICENSE；CHANGELOG 有更名/发布变更；历史文档带提示 | 已确认 |
| AC-208 | GoReleaser 配置合法 | `make release-check` / `goreleaser check` | 退出 0，v2 schema 通过，无废弃字段 | 已确认 |
| AC-209 | 本地快照全矩阵产物 | `make release-snapshot` | 生成配置矩阵全部合法目标归档（当前 31 个）与 `SHA256SUMS`；无 GitHub 上传 | 已确认 |
| AC-210 | 归档命名/格式/内容 | 列出/解压归档（Unix `loctl`+`LICENSE`，Windows `loctl.exe`+`LICENSE`）；`sha256sum -c SHA256SUMS` | 命名符合模板（x86_64/i386/armv6）；Unix tar.gz/Windows zip；归档含 `loctl`/`loctl.exe` 与 `LICENSE`；校验全通过 | 已确认 |
| AC-211 | 构建身份注入 | 干跑/发布产物（或临时 tag + skip=publish）运行 `--version`；检查 metadata/归档名；同 commit 多 tag 验证 GORELEASER_CURRENT_TAG | `version=vX.Y.Z`，`commit` 40 位 SHA，`build_time` RFC3339；多 tag 时严格选择指定 tag | 已确认 |
| AC-212 | tag 发布走 GoReleaser | 检查 `release.yml` 步骤（两步均设 `GORELEASER_CURRENT_TAG`、`existing_release` 预检、发布步骤 `id: publish` 与失败清理步骤存在）；待 27.2 gate 另案完成后触发测试 tag/发布窗口 | GoReleaser 创建 Release（含全归档、`SHA256SUMS`、changelog）；无手写打包/`gh release create`；失败时仅清理本次残留 Release，不删 tag/既有 Release | **实现侧已验证流程；真实 tag 验收受 R-02 外部阻塞** |
| AC-213 | 发布门禁阻断 | `git` 推送需门禁的 tag（或缺同 SHA CI/缺 27.2 job） | workflow 在 GoReleaser 前失败，无 Release/资产 | 已确认（可审阅 workflow 逻辑） |
| AC-214 | 干跑不发布 | 触发 `workflow_dispatch` 输入 commit/version；本地同命令模拟 | 不创建 Release；产物为全归档 + `SHA256SUMS` artifact；`--version` 体现输入 | 已确认（Actions 环节需远端执行） |
| AC-215 | 发布校验提前暴露 | 提交错误配置 / CI `release-config` job | CI 失败并报告配置错误 | 已确认 |
| AC-216 | 技能文件存在且格式合法 | 检查 `skills/loctl/SKILL.md` frontmatter | `name: loctl`、description 覆盖场景、用户操作定位 | 已确认 |
| AC-217 | 技能覆盖与准确性 | 对照 `loctl help`/子命令 help 核对 8 场景与边界；检查第 0 节安全防护 | 覆盖 8 子命令、全局参数、远程/SSH、密码安全、退出码、serve；含 SSH/其它私钥与凭据保护、敏感读取/危险操作用户授权、数据外传边界；无旧名/开发规范 | 已确认 |
| AC-218 | 本地发布入口可用 | 无 `GITHUB_TOKEN` 执行 `make release-snapshot`、`make build-cli`；运行 `make clean` | 生成快照归档与 `dist/bin/loctl`；`make clean` 清理产物不删源码 | 已确认 |
| AC-219 | 完整质量门 | `make check`、`make cross` | 全部通过；六平台交叉编译通过 | 已确认 |
| PRD FR-03 / 决策 平台矩阵 | 照搬参考矩阵 | 检查 `.goreleaser.yaml` 字段；快照产物平台清单 | os/arch/变体齐全；非法组合被自动跳过；当前 31 目标全部构建成功 | 已确认 |
| PRD FR-02 / 决策 历史文档 | 历史保留 + 提示 | 检查历史文件文首提示；grep allowlist | 历史文件均带提示，正文可保留旧名 | 已确认 |
| PRD FR-04 / 决策 27.2 门禁 | 门禁清单不变，另案 27.2 gate | diff `release.yml` 门禁步骤与 `ci.yml` 矩阵 job | 门禁清单逐字保留含 `LO 27.2.x (gate)`；CI 矩阵不变 | 已确认 |

## 10. 实施计划

### 10.1 阶段与依赖

1. **W1 CLI 代码更名与本地入口**（依赖无）：迁移 `cmd/lo-convert` → `cmd/loctl`，替换源码/测试/引擎前缀并补齐原始错误 `loctl:` 前缀；更新 `Makefile build-cli`、`.gitignore`；跑过 CLI 测试与 `make lint`。
2. **W2 文档与仓库资产同步**（依赖 W1 的最终命令清单）：更新当前文档、Issue 模板（含修正不可执行示例）、AGENTS、CHANGELOG、examples；历史文档加提示；此阶段可与 W3 并行（但 docs/release.md 需等 W3/W4 定稿再写）。
3. **W3 GoReleaser 配置与本地发布目标**（依赖 W1 的 `./cmd/loctl` 路径）：新增 `.goreleaser.yaml`（含 `LICENSE` 归档）；`Makefile` 增加 `release-check`/`release-snapshot`，更新 `clean`；本地验证 `goreleaser check`、`release-snapshot`。
4. **W4 发布/CI 工作流改造**（依赖 W3）：改写 `release.yml` 步骤（双模式 `GORELEASER_CURRENT_TAG`、既有 Release 预检与发布失败清理本次残留 Release）；`ci.yml` 增加 `release-config`；更新 `docs/release.md`；静态检查 YAML/门禁步骤保留。
5. **W5 loctl 用户技能**（依赖 W1 的 `loctl help` 输出；可与 W2 并行）：新增 `skills/loctl/SKILL.md` 并核对示例。
6. **W6 全量验证与收口**（依赖 W1~W5）：`make check`、`make cross`、`make release-check`、`make release-snapshot`、干跑模拟/远端 `workflow_dispatch`（可执行时）、文档 grep allowlist 核对；结果记录到交付说明/必要文档。

### 10.2 工作项映射

| 工作项 | SPEC 章节 | 优先级 | 依赖 |
| --- | --- | --- | --- |
| W1 CLI 代码/测试/引擎前缀更名 + 原始错误前缀补齐 + Makefile build-cli + .gitignore | §2.2、§4.2、§5.1A、§5.2、§9.1 | P0 | — |
| W2 当前文档/模板/CHANGELOG/历史提示同步 + 修正模板不可执行示例 | §5.2、§5.4、§9.4 AC-205/207 | P0 | W1（命令清单） |
| W3 `.goreleaser.yaml`（含 LICENSE 归档）+ Makefile release-check/release-snapshot/clean | §2.4、§4.2、§5.1B、§9.2 | P0 | W1 |
| W4 `release.yml` GoReleaser 化（双模式 GORELEASER_CURRENT_TAG + 既有 Release 预检与发布失败清理）+ `ci.yml release-config` + `docs/release.md` 重写 | §2.3、§5.1B、§5.4、§6 | P0 | W3 |
| W5 `skills/loctl/SKILL.md` 编写与示例核对 | §5.5、§9.4 AC-216/217 | P1 | W1（help 输出） |
| W6 全量验证（质量门/快照/干跑/文档审计） | §9.1~§9.4 | P0 | W1~W5 |

### 10.3 增量交付

- W1~W3 可先合并为「CLI 更名 + 发布配置/本地入口」独立 PR；W4 工作流改造与文档发布说明同 PR 以保证发布链路自洽；W5 技能可与文档同 PR 或单独 PR。每阶段必须保持 `make check` 通过；在工作流改造完成前不推送 tag。无运行时开关/灰度：名称变更为一次性破坏性变更（v1.0 前）。

## 11. 未决问题与风险

### 11.1 未决问题

| 问题或冲突 | 来源引用 | 影响章节 | 所需决策及阻塞影响 |
| --- | --- | --- | --- |
| `LO 27.2.x (gate)` 在 `ci.yml` 尚无对应 job，tag 推送会在发布前门禁失败 | PRD R-02 / 决策「保持门禁不动」 | §5.1B、§6、§9.2、AC-212/213 | **无待决策**：PRD 已确认保持不动，另案补 CI gate；不阻塞本 SPEC 实施与本地/干跑验证，仅阻塞真实 tag 发布。发布窗口前必须完成另案。 |

### 11.2 技术风险

| 风险 | 影响 | 缓解方式 |
| --- | --- | --- |
| 全平台矩阵（当前 31 目标）显著增加发布耗时/产物数量 | 发布 job 时间增加；GitHub Release 资产多 | 已决策照搬参考矩阵；GoReleaser 自动过滤非法组合；`make cross` 仍只验证六平台门禁；发布耗时监控但不改为手写裁剪 |
| GoReleaser snapshot 版本带 `SNAPSHOT` 后缀 / 无 tag 为 `v0.0.0` / 有历史 tag 时沿用最近 tag | 若误用 snapshot 做干跑，产物版本不满足 AC-211/214；本地快照版本随历史 tag 变化 | 干跑改用本地 tag + `release --skip=publish`（§1.3 已定稿）并锁定 `GORELEASER_CURRENT_TAG`；本地 snapshot 仅作格式验证，不用于精确版本断言 |
| 同一 commit 存在多个 tag 时 GoReleaser 自选最高 tag | 可能发布与 `Resolve tag` 不一致的版本 | 实测确认风险；push 与 dispatch 的 GoReleaser 步骤均显式设置 `GORELEASER_CURRENT_TAG=${{ steps.tag.outputs.tag }}`，并加入双 tag 验证 |
| 发布上传失败残留半成品 Release | 违反 PRD「不产生/清理半成品 Release」 | `release.yml` 发布前预检 `existing_release`，仅 `steps.publish.outcome == 'failure'` 且运行前无既有 Release 时清理半成品 Release（`gh release delete "$TAG" --yes`，不删 tag、不删既有 Release）；失败清理依赖 runner 预装 `gh`；若清理步骤自身失败则 workflow 保持失败，需维护者人工核验删除 |
| `goreleaser check` 依赖 git remote 解析；非 snapshot 要求工作树干净 | 无 remote 或 dirty worktree 的本地副本失败（实测 `git is in a dirty state`） | 文档说明需正常 clone/配置 origin 并保持工作树干净；本地快照使用 `--snapshot`（可容忍 dirty） |
| 本地未安装 GoReleaser | `make release-check`/`release-snapshot` 报错 | Makefile `GORELEASER ?= goreleaser`；文档注明需 GoReleaser v2；CI 由 action 提供 |
| 文档 grep 存在合法旧名例外（历史/PRD/SPEC/CHANGELOG/validator） | 误判未清理或误删必要说明 | §5.2 明确 allowlist 与固定历史提示；验收按 allowlist 核对 |
| 旧名调用方脚本直接失败 | 现有外部脚本调用旧命令不可用 | v1.0 未发布，决策不保留别名；CHANGELOG/README 明确迁移 |

### 11.3 假设

- **Git 远端存在**：本地 `goreleaser check`/发布执行环境具备可解析的 `origin`（GitHub 仓库），与现有 `release.yml` 的 `gh`/release 前提一致；验证方式为 `git remote -v` 与 `make release-check`。
- **GoReleaser 行为基于 v2.20.6 实测**：完整矩阵 31 目标、多 tag 默认选最高/显式 `GORELEASER_CURRENT_TAG` 锁定、snapshot 无 tag 与有历史 tag 的版本差异、`--skip=publish` 精确版本且要求干净工作树、`LICENSE*` 归档内容均已实测；实施时以 `~> v2` 最新版为准，CI 首次运行若因版本差异暴露问题，应调整配置/锁定兼容版本而非手写回退脚本。
- **平台构建可编译性**：CLI 仅依赖标准库与 `golang.org/x/crypto`（纯 Go），`CGO_ENABLED=0` 下所有 31 个合法目标可编译；如某目标因依赖平台限制失败，需如实调整矩阵并同步 PRD/SPEC 说明（不允许静默忽略）。
- **GITHUB_TOKEN 与 `gh` 能力**：`release.yml` 的 job token 具备 `contents: write` 创建/删除 Release/上传资产权限（现状已有）；`ubuntu-latest` runner 预装 `gh` CLI，失败清理步骤可直接调用；干跑 `--skip=publish` 不依赖写权限。
- **归档 LICENSE**：`LICENSE` 文件保留在仓库根且 GoReleaser `files: ["LICENSE*"]` 可匹配；若未来更改许可证文件位置/名称，需同步 `.goreleaser.yaml` 与文档。
- **PRD-004 与 SPEC-007 允许含旧名**：作为本次变更的需求/设计文档，必含旧名以描述改名范围；不属于当前使用指南残留（§5.2 allowlist）。
