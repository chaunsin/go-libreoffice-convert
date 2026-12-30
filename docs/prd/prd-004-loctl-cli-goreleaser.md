# PRD: CLI 更名 loctl、GoReleaser 发布体系与 loctl 技能

- 最后更新: 2026-12-22
- 模块: CLI（`cmd/lo-convert` → `cmd/loctl`）、构建与发布、文档族、用户操作技能 `skills/loctl`
- 状态: 已定稿（v0.3，2026-12-22 维护者确认全部决策）
- 关联: `docs/prd/prd-001-go-libreoffice-uno-urp-converter.md`、`docs/prd/prd-003-v1.0-release-readiness.md`、`docs/release.md`、`docs/spec/spec-004-m5-release.md`、`docs/spec/spec-006-v1.0-release-readiness.md`、`AGENTS.md`
- 编号约定: 本 PRD 使用 `FR-01~FR-05`（独立编号，引用时须带文档名）与 `AC-201~AC-219`，避开既有 PRD 的 `FR-01~FR-13`、`AC-001~AC-130`
- 修订记录: v0.1 初稿（2026-12-22）；v0.2 按维护者评审确认——仅改 CLI 包名、保留旧命令无别名、技能改放仓库根 `skills/loctl/SKILL.md` 且定位为用户操作指南、GoReleaser 平台矩阵照搬参考配置、产物命名采用 GoReleaser 风格 + `SHA256SUMS`、构建身份采用 `.Tag`/`.CommitDate`/`.FullCommit`、历史文档保留原文并加提示；v0.3 确认 `LO 27.2.x (gate)` 处理——保持门禁不动，27.2 gate 另案补入 CI

> **构建身份变更注记（2026-12-29）**：CLI ldflags 变量名已改为 `main.Version` / `main.Commit` / `main.BuildTime`；本地 `Makefile` 的 `build-cli` 与新增 `install` 共享 git tag/分支 + 7 位短 commit + 本地时间 `LDFLAGS` 并打印 `buildinfo`（`BUILD_VERSION` 可通过环境变量或 Make 参数覆盖，不再用 `VERSION ?= v1.0.0`），未注入时走 `debug.ReadBuildInfo()` 兜底。GoReleaser 仍注入 `.Tag` / `.FullCommit` / `.CommitDate`。下文相关旧变量名与 `VERSION` 描述保留为历史基线，当前约定见 `docs/release.md` §1 与 `docs/decisions-and-open-questions.md` §6.35。

## 1. 背景与目标

当前状态存在三处不一致：

1. **CLI 名称不统一**：命令行入口仍为 `lo-convert`（目录 `cmd/lo-convert`），名称偏长、不便输入，且与仓库、文档、Issue 模板、构建产物和脚本强耦合。Go Module 与 SDK 包名 `loconvert` 是公开 API，不应随 CLI 更名而改变，但当前多处文档将二者混写。
2. **发布流程手工化**：`.github/workflows/release.yml` 通过一段自定义 shell 循环完成多平台构建、归档、校验和与 `gh release create`，与 GoReleaser 的成熟能力重复，维护成本高、本地难以复现，产物命名和 changelog 规则也缺少统一配置源。
3. **缺少面向使用者的 loctl 操作技能**：仓库现有 `.agents/skills/` 面向开发规范与源码参考，但仓库根目录尚无 `skills/loctl/SKILL.md` 这样面向普通用户/助手的 CLI 操作技能，使用者容易猜错参数、忽略退出码或在前台命令里暴露密码。

在 v1.0.0 首次发布窗口前完成三件事，可一次性固定命令名、安装路径、产物命名与发布入口，避免发布后再做破坏性更名。

### 1.1 目标

- 将 CLI 统一更名为 **`loctl`**：目录、导入路径、二进制名、帮助/错误/版本输出、构建与文档一致。
- 以 **GoReleaser v2** 作为 CLI 发布产物的唯一构建、归档、校验与发布配置来源，同时保留既有的发布前 CI 硬门禁与 `workflow_dispatch` 干跑能力。
- 在仓库根目录 `skills/loctl/SKILL.md` 新增 **面向使用者的 loctl 操作技能**，让使用者/助手能依据技能正确完成转换、批量、远程/SSH、健康检查、服务启动与故障排查。
- 保持 SDK 公共 API、CLI 子命令、参数、退出码与运行时行为不变，仅做名称与交付链路的收敛。

### 1.2 非目标

- 不修改 Go Module 路径 `github.com/chaunsin/go-libreoffice-convert`、根包名 `loconvert`、公共类型/函数/错误码及 Prometheus 指标前缀 `loconvert_`。
- 不调整 CLI 的子命令集合、参数语义、退出码（0/1/2/3/4）或默认行为。
- 不为旧命令名保留别名、软链接或兼容包装；本次视为 v1.0 发布前的破坏性更名，通过 CHANGELOG 与文档说明迁移方式。
- 不扩展 Homebrew、Scoop、Docker、Nix、签名、SBOM 等分发渠道；仅交付参考配置平台矩阵对应的归档（Linux/macOS/Windows/FreeBSD/OpenBSD/NetBSD 等合法组合）与校验和。
- 不改变 LibreOffice 兼容矩阵与 CI 门禁版本策略（26.8.x / 26.2.x，以及发布 tag 门禁中的 27.2.x 要求）。
- 本次只产出 PRD，不包含代码实施与真实 tag 发布。

### 1.3 已确认决策（2026-12-22 评审）

- `[已确认]` **包名范围**：仅 CLI 所在目录与导入路径 `cmd/lo-convert` → `cmd/loctl` 及 CLI 自身标识；根 SDK 包 `loconvert`、Go Module 路径 `github.com/chaunsin/go-libreoffice-convert` 保持不变。
- `[已确认]` **技能落位与定位**：技能放仓库根 `skills/loctl/SKILL.md`，面向 **loctl 使用者**（操作指南），不放进 `.agents/skills/`，不写成开发者规范或代码贡献指南。
- `[已确认]` **平台矩阵**：照搬参考仓库 `.goreleaser.yaml` 的完整 os/arch/变体矩阵，不再局限于原有六平台。
- `[已确认]` **产物命名**：采用 GoReleaser 风格（如 `loctl_1.0.0_Linux_x86_64.tar.gz`），校验和固定 `SHA256SUMS`；不再保留 `lo-convert-<tag>-<os>-<arch>` 旧命名。
- `[已确认]` **构建身份**：`main.version={{ .Tag }}`（带 `v`）、`main.commitHash={{ .FullCommit }}`、`main.buildTime={{ .CommitDate }}`。
- `[已确认]` **旧名兼容**：不保留 `lo-convert` 别名/软链接/包装脚本，通过 CHANGELOG 说明迁移。
- `[已确认]` **历史文档**：当前指南、模板与脚本全量更新为 `loctl`；历史 PRD/SPEC/报告保留原文，文首加更名提示。
- `[已确认]` CI/工作流第三方依赖继续使用浮动主版本标签（`@v7`、`~> v2`），不固定到 commit hash。
- `[已确认]` **发布门禁**：保持现有 `LO 27.2.x (gate)` 要求不动；本轮不修改 `ci.yml` 的 LibreOffice 矩阵，27.2 gate 另案补入。在此之前推送 tag 会被门禁阻断，属已知发布前置项。

## 2. 用户故事（User story）

### US-001: 直接用 loctl 完成日常转换

**描述**：作为 CLI 使用者，我希望安装和调用的是一个简短、好记的命令 `loctl`，帮助信息、错误提示与版本输出都只出现 `loctl`，文档示例复制即可运行，不再混淆 SDK 包名 `loconvert` 与 CLI 名称。

**验收标准**：

- [ ] `go install github.com/chaunsin/go-libreoffice-convert/cmd/loctl@latest` 可安装，产物名为 `loctl`。
- [ ] `loctl help`、各子命令 usage、错误前缀与 `loctl --version` 输出均使用 `loctl`。
- [ ] README 与操作文档中的示例命令可直接执行，不出现旧 CLI 名。

### US-002: 发版可复现且不再维护手写打包脚本

**描述**：作为维护者，我希望用一份 `.goreleaser.yaml` 定义多平台构建、归档、校验和与 changelog，本地可生成快照产物验证，推送 tag 后由 GoReleaser 一次完成构建与 GitHub Release，不再维护 release.yml 中手写的循环、压缩和 `gh release create`。

**验收标准**：

- [ ] `goreleaser check` 通过，`.goreleaser.yaml` 为 GoReleaser v2 配置。
- [ ] 本地快照命令可在不联网、不发布的前提下生成配置矩阵全部合法平台的归档与 `SHA256SUMS`。
- [ ] tag 推送工作流使用 GoReleaser 创建 GitHub Release，产物与校验和完整。

### US-003: 发布仍守住既有的 CI 门禁与干跑能力

**描述**：作为维护者，我不希望引入 GoReleaser 后绕过现有发布纪律：tag 对应提交必须已通过默认分支 CI 的全部硬门禁；并且仍能在不创建 Release 的情况下对指定 commit/version 做干跑并下载产物核验。

**验收标准**：

- [ ] tag 推送时仍先校验该提交在默认分支存在成功的必需 CI 作业，再执行 GoReleaser。
- [ ] `workflow_dispatch` 干跑不会创建 GitHub Release，产物作为 Actions artifact 上传。
- [ ] 发布流程失败时不会产生半成品 GitHub Release（沿用 GoReleaser 发布原子性或先验证后发布）。

### US-004: AI/维护者通过技能正确操作 loctl

**描述**：作为使用 AI 助手或接手项目的维护者，我希望仓库自带一份 loctl 技能，说明何时用哪个子命令、全局参数放哪里、密码如何安全传入、各退出码代表什么，避免猜测参数或误用 `serve`。

**验收标准**：

- [ ] `skills/loctl/SKILL.md` 存在，带合法的名称与描述 frontmatter。
- [ ] 技能覆盖 convert、batch、preview、extract、filters、health、serve、version 全部子命令与常用全局参数。
- [ ] 技能明确密码优先通过文件/标准输入传递、`serve` 仅监听回环地址、退出码含义等约束，示例命令可直接执行。

### US-005: 旧文档与脚本不会误导使用者

**描述**：作为升级到新版本的使用者，我希望当前有效的指南、Issue 模板、脚本与构建配置不再出现旧命令名；历史评审/验收报告可以保留当时记录，但必须有清晰标记说明命令已更名。

**验收标准**：

- [ ] 面向当前使用的文档、模板、脚本和构建配置中不再出现旧 CLI 名。
- [ ] 历史性 PRD/SPEC/报告若保留旧名，文首有更名提示，不作为当前操作指引。
- [ ] CHANGELOG 记录 CLI 更名与发布方式变更。

## 3. 功能需求

### FR-01: [P0] CLI 统一更名为 loctl

> **2026-12-30 更新**　FR-01 和 AC-202 已按[决策记录 §6.37](../decisions-and-open-questions.md)更新版本查询行为，输出示例见[发布流程 §1](../release.md)。

**目标**：将命令行工具统一更名为 `loctl`，让用户可以离线核对二进制的版本和构建环境。

**范围与规则**：

- **包目录与导入路径**：将 `cmd/lo-convert` 重命名为 `cmd/loctl`，包声明保持 `package main`；`go install` 路径更新为 `github.com/chaunsin/go-libreoffice-convert/cmd/loctl`。
- **构建入口与产物**：`Makefile` 的 `build-cli` 改为构建 `./cmd/loctl` 并输出 `$(BUILD_DIR)/loctl`；`.gitignore` 根目录忽略项同步为 `/loctl`、`/loctl.exe`；`make build` / `make cross` / `make check` 覆盖新目录。
- **用户可见标识**：
  - 帮助入口与 `FlagSet` 名称、`Usage` 文本、`help` 输出中的命令名全部为 `loctl`（如 `Usage:\n  loctl [global flags] <command> [command flags]`）。
  - 运行期日志与错误前缀统一为 `loctl: ...`（包括 convert/batch/health/filters/serve/content/version 及交互日志提示）。
  - `loctl -v`、`loctl --version` 和 `loctl version` 只读取本地 CLI 构建信息。首行为 `loctl (go-libreoffice-convert)`，下方依次显示 `version`、`build_time`、`commit`、`go_version` 和 `os_arch`。各行缩进两个空格，字段值左对齐。
  - 源码注释、`// Command loctl ...` 文档注释中的命令名更新。
- **内部前缀**：CLI/引擎中用于暂存目录等可观测前缀的旧 CLI 名称统一替换为 `loctl-`（如 `os.MkdirTemp` 前缀、测试断言与 Windows 冒烟清理判断），避免临时目录残留旧名；不改变临时目录生命周期与清理语义。
- **保留不变**：子命令名称与参数、全局参数顺序约定、环境变量 `LO_ENDPOINT` / `LO_PASSWORD`、SSH 选项、JSON 输出结构、退出码与错误分类均不变。
- **无别名**：不生成 `lo-convert` 包装脚本或二进制；`goreleaser` 的 `project_name`/binary 均为 `loctl`。

**边界限制**：

- 若仓库中存在 `.github` 工作流、脚本或注释里的旧 CLI 名，需同步更新（包括 SSH key 注释、issue-validator 正则中的 CLI 匹配项，正则需仍能识别用户提交的旧名文本以便引导，但模板示例统一输出 loctl）。

### FR-02: [P0] 文档、模板与仓库资产同步

**目标**：所有当前有效的使用说明与工程约定以 `loctl` 为准，并补充发布方式变更说明。

**需同步的内容**：

- **README**：安装命令、`## 命令行工具 loctl` 章节、全部示例命令、说明段落中的可执行示例；保留 SDK 示例中的 `loconvert` 包名不变。
- **docs 当前指南**：`docs/architecture.md`、`docs/deployment.md`、`docs/sdk-guide.md`、`docs/release.md`、`docs/streaming.md`、`docs/decisions-and-open-questions.md` 中涉及当前 CLI 的路径、命令示例、组件表；其中 `docs/release.md` 需重写 §1~§3 的版本注入、产物命名、检查清单与发布步骤，使其描述 GoReleaser 流程与新的构建身份注入变量。
- **工程约定**：`AGENTS.md`（目录说明、命令、包路径）、`CHANGELOG.md`（在 1.0.0 条目中新增/调整变更与破坏性说明）、`examples/README.md`、`cmd/loctl` 内文档注释与测试期望。
- **GitHub 资产**：`.github/ISSUE_TEMPLATE/*.yml`、`.github/ISSUE_GUIDELINES.md`、`.github/workflows/*.yml`、`.github/CONTRIBUTING.md` 中示例命令、组件选项、构建产物名。
- **忽略与工具配置**：`.gitignore` 根目录二进制忽略项；如存在编辑器/CI 缓存路径中的旧名一并清理。
- **历史文档处理**：`docs/prd/`、`docs/spec/`、`docs/reports/` 中已成文的历史快照允许保留旧命令原文以保持记录真实性，但文首应补充一行醒目说明：「CLI 已于 PRD-004 更名为 `loctl`，下文旧命令仅作历史记录」；不得把历史快照当作当前操作手册。当前生效的规范文本（如未归档的结论段）应更新。
- **禁止误改**：根包 `loconvert`、`loconvert_*` 指标、Go Module 路径、`docs/release.md` 中的 SDK import 示例不得被替换为 `loctl`。

### FR-03: [P0] GoReleaser v2 配置

**目标**：以根目录 `.goreleaser.yaml` 作为 CLI 发布物料的单一配置源。

**配置要求**：

- **版本与元信息**：
  - 配置为 GoReleaser **v2** 语法，文件顶部含 schema 注释 `# yaml-language-server: $schema=https://goreleaser.com/static/schema.json` 与项目许可证头（`Copyright (c) 2026 chaunsin` / `SPDX-License-Identifier: Apache-2.0`，按仓库 YAML 注释规范）。
  - `project_name: loctl`；输出目录与 `make build-cli` 的 `dist/bin` 隔离（建议 `dist: ./dist/goreleaser` 或等价独立子目录），避免 `--clean` 误删本地开发产物。
- **构建（builds）**：
  - `main: ./cmd/loctl`，`binary: loctl`，`env: [CGO_ENABLED=0]`，启用 `-trimpath`。
  - 目标平台：照搬参考配置矩阵——`goos: [linux, windows, darwin, freebsd, openbsd, netbsd]`；`goarch: [amd64, arm, arm64, 386, s390x, ppc64, riscv64, ppc64le, mips, mipsle, mips64, mips64le, loong64]`；变体 `goamd64: [v1]`、`goarm: [6]`、`goarm64: [v8.0]`、`gomips: [hardfloat]`、`go386: [sse2]`、`goppc64: [power8]`、`goriscv64: [rva22u64]`；仅生成 Go 工具链支持的合法 OS/arch 组合。
  - 构建身份通过 ldflags 注入并保持与 `cmd/loctl/version.go` 变量名一致：
    - `main.version={{ .Tag }}`（保持现有「注入值等于带 v 的 git tag」约定）；
    - `main.commitHash={{ .FullCommit }}`（完整 40 位提交号，便于与 CI/Release 核对）；
    - `main.buildTime={{ .CommitDate }}`（UTC RFC3339 的提交时间，确定性优于构建瞬时时间）；
    - `-s -w` 去除调试信息与符号表。
  - 不新增 `go generate` 钩子；若使用 `before.hooks` 仅允许不产生源码改动的检查，避免发布过程修改工作区。
- **归档（archives）**：
  - Linux/macOS 及类 Unix 使用 `tar.gz`，Windows 使用 `zip`（`format_overrides`）。
  - 归档名统一模板，沿用参考配置的兼容 `uname` 风格：`loctl_{{ .Version }}_{{ title .Os }}_{{ if eq .Arch "amd64" }}x86_64{{ else if eq .Arch "386" }}i386{{ else }}{{ .Arch }}{{ end }}{{ if .Arm }}v{{ .Arm }}{{ end }}`（`Version` 为不带 v 的语义化版本）。
  - 归档内只包含 `loctl` 可执行文件（Windows 带 `.exe`），不夹带源码、文档或测试文件；保留许可证文件如 `LICENSE` 可选（若加入需在文档说明）。
- **校验和（checksum）**：生成 SHA-256 校验文件，文件名固定为 `SHA256SUMS`（沿用现有发布核验习惯），覆盖全部归档。
- **变更日志（changelog）**：使用 GoReleaser 生成 GitHub Release 说明；过滤无用户价值的提交前缀（如 `^docs:`、`^test:`、`^chore:`、`^ci:`，保留 `feat` / `fix` / 破坏性变更等）；不手写 release notes。
- **发布（release）**：默认发布到当前 GitHub 仓库，不改 draft/prerelease 默认策略；不配置 Docker、Homebrew、Scoop、NFPM、签名与 SBOM。
- **可校验性**：`goreleaser check` 必须作为 CI 质量门的一部分或独立 job 执行；本地提供等价命令入口。

### FR-04: [P0] 发布工作流与本地发布入口

**目标**：用 GoReleaser 替换手写打包脚本，同时保留 tag 门禁与干跑能力。

**工作流要求（`.github/workflows/release.yml`）**：

- **触发**：保留 `push.tags: ['v*']` 与 `workflow_dispatch`（输入 `commit`、`version`），语义不变。
- **权限与检出**：job 需 `contents: write`（上传 Release）；checkout 使用 `fetch-depth: 0` 以支持 GoReleaser 的完整 git 历史与 changelog；Go 使用 `setup-go@v7` 的 `stable`。
- **发布前门禁**：保留现有 tag 解析与格式校验（`^v\d+\.\d+\.\d+$`）、`push` 时校验该提交在默认分支存在成功 `ci.yml` 必需作业的步骤（门禁清单不改，含 `LO 27.2.x (gate)` 要求）；随后执行 `make check` 与 `make cross`（或明确复用已通过 CI 的检查，需保持一致并在文档说明）。门禁失败时不得调用 GoReleaser 发布。
- **GoReleaser 调用**：
  - 正式发布（`push` tag）：使用 `goreleaser/goreleaser-action@v7`，`version: "~> v2"`，`args: release --clean`，环境变量 `GITHUB_TOKEN: ${{ github.token }}`；由 GoReleaser 创建 GitHub Release 并上传归档、`SHA256SUMS` 与生成的 release notes。
  - 干跑（`workflow_dispatch`）：不创建 GitHub Release、不上传 Release 资产；使用 GoReleaser snapshot / 指定版本机制构建同一套配置矩阵归档与 `SHA256SUMS`，并以 `actions/upload-artifact@v7` 上传（artifact 名含 `loctl`、`version`、`sha`）。干跑产物的 `--version` 应体现传入的 `version` 与 `commit`（通过 `GORELEASER_CURRENT_TAG` 或等价受支持方式验证，不采用手动改写的临时脚本绕过 GoReleaser）。
- **移除重复逻辑**：删除手写 `for target ... go build ... tar/zip ... sha256sum` 与 `gh release create` 步骤；不再要求 runner 额外安装 `zip`/`gh`（GoReleaser 内建处理）。
- **本地入口（Makefile）**：
  - `make release-check`（或 `make goreleaser-check`）调用 `goreleaser check` 校验配置；
  - `make release-snapshot` 调用 GoReleaser snapshot 模式在本地生成配置矩阵的完整归档与校验和，不发布、不需要 `GITHUB_TOKEN`；
  - `make build-cli` 继续用于快速构建当前平台开发二进制（输出 `dist/bin/loctl`，保留 `VERSION` 覆盖与 `main.version` 等注入约定），与 GoReleaser 配置的注入变量保持一致；
  - `make clean` 清理 GoReleaser 输出目录及本地构建产物，不误删源码。
- **CI 集成**：在 `ci.yml` 的质量 job 或独立 job 中执行 `make release-check`，保证 `.goreleaser.yaml` 的语法/字段错误在合并前暴露；不把真实发布放进 CI push 流程。

### FR-05: [P1] 项目 loctl 操作技能

**目标**：在仓库根 `skills/loctl/` 提供一份面向普通使用者/助手的操作技能，用于正确调用 `loctl`，而非开发者规范。

**位置与格式**：

- 新建 `skills/loctl/SKILL.md`（位于仓库根 `skills/`，不要放进 `.agents/skills/`）。
- 定位为**用户操作技能**：只讲如何使用 `loctl` 完成文档处理任务、参数与安全边界；不写仓库开发准则、代码审查流程或源码架构。
- 文首使用 YAML frontmatter：`name: loctl`，`description` 概括「使用 loctl 命令行完成 LibreOffice 文档转换、批量转换、预览/文本提取、远程与 SSH、过滤器/健康检查、HTTP 服务与版本查询；在需要调用 CLI 而非 SDK 时使用」。

**内容要求**：

1. **适用场景与前置条件**：何时用 loctl vs SDK；本机需安装 LibreOffice（Standalone 默认）或可用的远程 URP 端点；不得用 `soffice --convert-to` 替代 loctl（与项目禁止路径一致）。
2. **命令速查表**：`convert`、`batch`、`preview`、`extract`、`filters`、`health`、`serve`、`version` 的用途、关键参数与最小示例。
3. **全局参数规则**：`--remote`、`-e/--endpoint`（`host:port` 或 `pipe://NAME`，默认 `127.0.0.1:2002`，`LO_ENDPOINT` 覆盖）、`-t/--timeout`、SSH 组合参数与 `--transfer-files`、`-v/--version` 必须写在子命令之前；提示用 `loctl help <command>` 查完整参数，不猜测未列出的 flag。
4. **密码安全**：优先 `-P/--password-file`（权限 `0600`，`-` 读标准输入）；`convert` 读取首行并支持 `LO_PASSWORD` 兜底；`batch --passwords` 按文件顺序，空项表示无密码；避免把密码放在 shell 历史（`--password` 仅交互/受控环境使用）；密码不写日志、不落盘。
5. **典型工作流示例**：单文件转 PDF、批量到 `--outdir`、加密文档、远程实例转换与健康检查、过滤器和版本探测、preview/extract、`serve --listen 127.0.0.1:8080 --workers 2` 及 `/healthz`、`/metrics`、`POST /v1/convert?format=pdf` 用法。
6. **退出码与排障**：0 成功、1 参数/配置错误、2 转换失败、3 批量部分失败、4 健康检查不健康；说明如何根据退出码与 `loctl: ...` 错误前缀判断下一步（如先 `health`/`filters`、检查密码文件权限、确认端点或 SSH 参数）。
7. **安全边界**：`serve` 仅监听回环地址、输入输出限制、不要把服务暴露公网；远程模式仅连接可信端点；`--transfer-files` 与共享目录的适用区别。
8. **一致性约束**：技能内所有命令、路径、参数与当前 `loctl help` 一致，不出现旧 CLI 名；若后续子命令变更需同步更新。

## 4. 产品方案

### 4.1 方案对比：发布链路

| 方案 | 优点 | 缺点 | 结论 |
| --- | --- | --- | --- |
| A. 以 GoReleaser 全量替换 release.yml 打包与创建 Release 逻辑，保留 CI 门禁与干跑（推荐） | 配置单一来源、本地快照可复现、归档/校验/changelog 标准化；删除手写脚本 | 需重新验证干跑与 tag 门禁衔接，产物命名改变 | 采用 |
| B. 保留现有 release.yml，仅新增 `.goreleaser.yaml` 作为备用 | 对现有流程零风险 | 两套逻辑并存、双份维护、产物口径易分叉 | 不采用 |
| C. 直接用 GoReleaser 替换整个 release.yml，不保留门禁/干跑 | 最简单 | 丢失发布前 CI 硬门禁与干跑核验能力，违反既有发布纪律 | 不采用 |

### 4.2 方案对比：CLI 更名范围

| 方案 | 优点 | 缺点 | 结论 |
| --- | --- | --- | --- |
| A. 仅 CLI 改名为 loctl，SDK 包 `loconvert` 与模块路径不变（推荐） | 公共 API 零破坏，使用者 import 不受影响 | 仓库同时存在 loctl（工具）与 loconvert（包），需文档明确区分 | 采用 |
| B. 连根包与模块路径一起改名 | 命名完全统一 | 破坏所有 SDK 使用方 import 与模块缓存，远超本需求 | 不采用 |

### 4.3 关键决策

- **版本注入契约**：GoReleaser 用 `.Tag`、`.CommitDate`、`.FullCommit` 分别注入 `main.Version`、`main.BuildTime`、`main.Commit`。发布产物的 `version` 字段保留 tag 的 `v` 前缀，详见[发布流程 §1](../release.md)。
- **产物命名**：采用 GoReleaser 模板名而非旧 `<tag>-<os>-<arch>` 拼接；同步更新 `docs/release.md` 与验收说明。
- **门禁保留**：发布前的 CI 状态校验逻辑不因 GoReleaser 引入而消失；现有门禁清单与本轮范围不变，`LO 27.2.x (gate)` 的 CI job 另案补齐，详见 R-02。
- **技能落位**：仓库根 `skills/loctl/SKILL.md`，定位为用户操作指南；`.agents/skills/` 保留给开发规范与源码参考类技能，两类职责分开。

## 5. 非功能性需求

### 5.1 兼容性

- 支持 Go 1.26+；GoReleaser 按 `.goreleaser.yaml` 平台矩阵执行 `CGO_ENABLED=0` 静态构建；`make cross` 保留现有六平台交叉编译门禁；无新增第三方依赖（仅构建期 GoReleaser 工具）。
- CLI 现有子命令、参数、默认值、输出格式与退出码保持不变，仅名称变化；SDK 公共 API 与行为零变化。

### 5.2 可维护性与可复现性

- 版本注入、平台矩阵、归档格式、校验和文件名只在 `.goreleaser.yaml` 定义；`Makefile` 与 `release.yml` 不重复维护平台列表。
- 本地 `make release-snapshot` 可重复生成与 CI 一致的全部配置矩阵产物；构建时间取自提交时间（`.CommitDate`）以保证可比性。
- 文档示例与技能命令须能对应当前二进制；发布前通过 `loctl help` 与示例抽查核对。

### 5.3 安全性

- 发布凭证仅使用工作流 `GITHUB_TOKEN`（最小权限 `contents: write`），不引入个人 token；干跑不需要写 Release 权限（按 workflow 权限设计）。
- 不把密码、token 写入文档、日志或 artifact；技能强调密码文件权限与标准输入用法。
- 归档与校验和内容可追溯：校验和覆盖全部归档，`loctl --version` 可核对 tag 与 commit。

### 5.4 可用性

- 命令更名后错误信息仍以 `loctl:` 开头，便于脚本识别；帮助文本更新后不改变参数解析行为。
- 发布失败时清理半成品，不留下无资产的 Release；干跑产物通过 Actions artifact 下载核验。

## 6. 验收指标

| 场景ID | 验收点 | 前置条件(Given) | 触发动作(When) | 预期结果(Then) |
| --- | --- | --- | --- | --- |
| AC-201 | CLI 目录与安装路径更名 | 仓库检出 | 查看目录并执行 `go list ./cmd/...` / `go install .../cmd/loctl@latest` | 仅存在 `cmd/loctl`（`package main`），旧目录已删除，安装成功且产物为 `loctl` |
| AC-202 | 版本输出 | 本地执行 `make build-cli` | 分别运行 `dist/bin/loctl -v`、`dist/bin/loctl --version` 和 `dist/bin/loctl version` | 三次标准输出完全一致，标题和五个字段符合 FR-01，标准错误为空，退出码为 0，全程无需 LibreOffice |
| AC-203 | 帮助与错误标识 | 构建完成 | 运行 `loctl help` 及各子命令错误用例 | Usage 与错误前缀均为 `loctl`，参数/退出码语义与更名前一致 |
| AC-204 | 行为无回归 | 已有 CLI 测试集更新 | 执行 `make check` | 全部测试、race、覆盖率、lint 通过；子命令与退出码测试期望仅名称变更 |
| AC-205 | 当前资产清理 | 完成文档同步 | 搜索当前有效文件中的旧 CLI 名（排除带更名说明的历史快照） | 代码、构建、CI、Issue 模板、README、当前指南中无旧命令名；无旧二进制忽略项 |
| AC-206 | SDK 未受影响 | 完成更名 | 检查根包名、模块路径、指标前缀并运行外部 import 冒烟 | 根包 `loconvert`、模块路径与 `loconvert_` 指标保持不变，外部 import 通过 |
| AC-207 | 文档与迁移说明 | 完成文档同步 | 检查 README、`docs/release.md`、`AGENTS.md`、CHANGELOG | 所有示例使用 `loctl`；release 文档描述 GoReleaser 流程与产物命名；CHANGELOG 含更名与发布变更说明；历史文档带提示 |
| AC-208 | GoReleaser 配置合法 | 已创建 `.goreleaser.yaml` | 执行 `goreleaser check`（或 `make release-check`） | 退出码 0，v2 schema 校验通过，无废弃字段警告 |
| AC-209 | 本地快照全矩阵产物 | 本地已安装 GoReleaser v2 | 执行 `make release-snapshot` | 生成配置矩阵全部合法 OS/arch 组合归档与 `SHA256SUMS`（覆盖参考配置的 os/arch/变体集合），无 GitHub 上传行为 |
| AC-210 | 归档命名、格式与内容 | 快照产物生成 | 列出归档并解压检查，校验 SHA-256 | 命名符合 `loctl_<Version>_<Os>_<arch>` 模板（amd64→`x86_64`、386→`i386`、arm 带 `v6` 后缀）；Unix 为 `tar.gz`、Windows 为 `.zip`；归档含 `loctl`/`loctl.exe`；校验和全部匹配 |
| AC-211 | 构建身份注入 | 快照或 Release 产物生成 | 在对应平台运行 `loctl --version` | `version` 为带 `v` 的 tag（干跑为指定 version），`commit` 为完整 40 位 SHA，`build_time` 为约定时间格式 |
| AC-212 | tag 发布走 GoReleaser | 推送合法 `vX.Y.Z` tag 且门禁通过 | 触发 Release workflow | 门禁校验通过后由 GoReleaser 创建 GitHub Release，包含配置矩阵全部归档、`SHA256SUMS` 与生成的 release notes；不执行手写打包/`gh release create` |
| AC-213 | 发布门禁阻断 | tag 对应提交无成功默认分支 CI 或门禁失败 | 触发 tag 推送 | workflow 在 GoReleaser 发布前失败，不产生 GitHub Release 或上传资产 |
| AC-214 | 干跑不发布 | 执行 `workflow_dispatch` 输入 `commit`/`version` | 触发 Release workflow | 不创建 GitHub Release；构建配置矩阵全部归档与 `SHA256SUMS` 并作为 artifact 上传，产物 `--version` 体现输入值 |
| AC-215 | 发布校验提前暴露 | 提交错误 `.goreleaser.yaml` | CI 运行 `make release-check` | CI 失败并报告配置错误，不进入发布 |
| AC-216 | 技能文件存在且格式合法 | 已创建技能 | 检查 `skills/loctl/SKILL.md` 与 frontmatter | `name: loctl`，`description` 覆盖 CLI 使用场景，文件可读，定位为用户操作指南 |
| AC-217 | 技能覆盖与准确性 | 技能完成 | 对照 `loctl help` 与典型使用场景抽取示例执行/核对 | 覆盖 8 个子命令、全局参数前置、远程/SSH、密码安全、退出码与 `serve` 边界；全部示例可执行且无旧名；不混入开发规范内容 |
| AC-218 | 本地发布入口可用 | 本地无 `GITHUB_TOKEN` | 执行 `make release-snapshot` 与 `make build-cli` | 两者均成功；前者生成快照归档，后者输出 `dist/bin/loctl`；`make clean` 清理产物不删源码 |
| AC-219 | 完整质量门 | 全部改动完成 | 执行 `make check`、`make cross` | 所有质量门通过，六平台交叉编译通过 |

## 7. 风险与待决事项

- **R-01 旧名破坏性变更（已决策）**：不保留旧名别名；因尚未发布 v1.0.0，通过 CHANGELOG 与文档明确迁移为 `loctl`。
- **R-02 tag 门禁既有缺口（已决策：保持门禁不动）**：现有 `release.yml` 的必需作业清单包含 `LO 27.2.x (gate)`，但当前 `ci.yml` 矩阵为 26.8.3.1 / 26.2.7.2。按维护者决策，本 PRD 不修改发布门禁也不扩展 CI 矩阵；在另案完成 `LO 27.2.x (gate)` job 并跑出成功默认分支 CI 前，推送 `v1.0.0` tag 会在 `Verify release commit passed the required CI matrix` 步骤被阻断。`workflow_dispatch` 干跑不受此门禁影响，可用于验证 GoReleaser 产物。`docs/release.md` 保留该发布前警告，并将 27.2 gate 标注为本轮之外、发布前必须完成的前置项。
- **R-03 干跑版本的注入实现**：GoReleaser snapshot 模式默认版本为 `0.0.0-SNAPSHOT`，需通过 `GORELEASER_CURRENT_TAG` 等受支持方式体现输入 `version`；若不可行，需要在实施前约定干跑版本展示口径，不得用自定义 shell 重建归档规避 GoReleaser。
- **R-04 产物命名变更（已决策）**：采用 GoReleaser 模板命名；依赖旧 `<tag>-<os>-<arch>` 文件名的下载脚本需同步迁移到 `docs/release.md` 新说明。
- **R-05 构建时间确定性（已决策）**：`build_time` 取提交时间 `.CommitDate`；同步更新 `docs/release.md` 中关于构建时间的说明，不影响 `--version` 消费方。
- **R-06 全平台矩阵构建成本**：照搬参考矩阵会显著增加归档数量、发布耗时与 GoReleaser 产物列表体积；GoReleaser 需跳过工具链不支持的 OS/arch 组合。CI 的 `make cross` 仍只维护六平台门禁，不因 GoReleaser 矩阵扩大测试范围。

## 8. 参考

### 8.1 术语与定义

| 名词 | 说明 |
| --- | --- |
| CLI | 命令行工具，本次唯一更名对象，目标名称 `loctl` |
| SDK | 根包 `loconvert`，公共 Go API，本次不改名 |
| GoReleaser | 用于 Go 项目构建、归档、校验和与 GitHub Release 的发布自动化工具（v2） |
| 干跑 | `workflow_dispatch` 触发的无发布构建，产物作为 Actions artifact 上传 |
| 项目技能 | 仓库 `.agents/skills/<name>/SKILL.md` 面向开发规范/源码参考的技能约定 |
| 用户操作技能 | 仓库根 `skills/loctl/SKILL.md`，面向 loctl 使用者的操作指南 |

### 8.2 参考文档

- 项目发布文档：`docs/release.md`、`docs/spec/spec-004-m5-release.md`、`docs/spec/spec-006-v1.0-release-readiness.md`
- 现有发布工作流：`.github/workflows/release.yml`、`.github/workflows/ci.yml`
- CLI 源码与入口：`cmd/lo-convert/main.go`、`cmd/lo-convert/version.go`、`README.md`
- 参考 GoReleaser 配置（用户提供）：https://github.com/chaunsin/netease-cloud-music/blob/master/.goreleaser.yaml
- GoReleaser 入门：https://goreleaser.com/getting-started/intro/
- GoReleaser 配置说明：https://goreleaser.com/customization/
- GoReleaser GitHub Actions：https://goreleaser.com/customization/ci/actions/
