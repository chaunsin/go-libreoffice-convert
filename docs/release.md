# 发布流程

> 对应 PRD §5.5 / §6（M5）、A15（CLI 与 SDK 同仓库同 tag）、AC-012。规格见 `docs/spec/spec-004-m5-release.md`。发布构建体系（GoReleaser）见 `docs/spec/spec-007-loctl-cli-goreleaser.md` 与 `docs/prd/prd-004-loctl-cli-goreleaser.md`。

## 1. 版本策略

- 遵循**语义化版本**（SemVer）；Go Module 路径 `github.com/chaunsin/go-libreoffice-convert`（A1），与仓库名一致。
- 推送 `vX.Y.Z` tag 后，私有仓库的授权用户可通过 `GOPRIVATE` 与已认证的 Git 凭证解析该版本。唯一直接第三方依赖为 `golang.org/x/crypto`（间接依赖 `golang.org/x/sys`）。
- **CLI 与 SDK 同仓库同 tag 发布**（A15）：`release.yml` 在 tag 推送时调用 GoReleaser（`.goreleaser.yaml`）构建多平台 `loctl` 二进制、归档、生成 `SHA256SUMS` 并创建 GitHub Release；`workflow_dispatch` 只做干跑，不创建 Release。
- **注入变量与版本前缀**：`cmd/loctl/version.go` 定义三个导出 `var`——`Version` / `Commit` / `BuildTime`（源码默认值均为空字符串），通过 `-ldflags -X main.Version=... -X main.Commit=... -X main.BuildTime=...` 注入。带 `v` 前缀的版本串由发布 tag（如 `v1.0.0`）提供：`release.yml` 的 `workflow_dispatch` 默认输入为 `v1.0.0`，正式 release 二进制的 `loctl --version` 在独立的 `version` 字段显示 `vX.Y.Z`。源码与 `Makefile` 不再硬编码 `1.0.0` / `v1.0.0` 默认值（原 AC-115「源码默认 1.0.0 + Makefile `VERSION ?= v1.0.0` 五处一致」中的硬编码部分自 2026-12-29 起由本节取代，决策记录见 `docs/decisions-and-open-questions.md` §6.35）。
- **取值与注入方式**：
  - **GoReleaser 发布/干跑**（`.goreleaser.yaml`）：`main.Version={{ .Tag }}`（带 `v` 的 tag）、`main.Commit={{ .FullCommit }}`（完整 40 位 SHA）、`main.BuildTime={{ .CommitDate }}`（提交时间，UTC RFC3339；同一 commit 重建结果确定）。
  - **本地 `make build-cli` 与 `make install`**：仅在执行 `buildinfo` / `build-cli` / `install` 时推导同一组 Make 变量与 `LDFLAGS`（`CGO_ENABLED=0`、`-trimpath`），并先打印 `Current Version` / `Current Branch`（非 git 目录显示 `unknown`）/ `Current Commit Hash` / `Current Build Time`：
    - `BUILD_VERSION`：取「HEAD 精确 tag（`git describe --tags --exact-match`）→ 当前分支名（排除 `HEAD`）→ `dev`」；
    - `COMMIT_HASH`：取 7 位短 SHA（`git rev-parse --short=7 HEAD`），工作树有未提交修改或未跟踪文件时追加 `-dirty`（口径与 Go `vcs.modified` 一致），非 git 目录兜底 `unknown`；
    - `BUILD_TIME`：取 `date "+%Y-%m-%d %H:%M:%S%z"`（本地时间含时区偏移，`:=` 单次求值保证 `buildinfo` 与构建注入一致）；
    - **覆盖方式**：环境变量与 Make 参数均生效（如 `BUILD_VERSION=v1.0.0 make build-cli` 或 `make build-cli BUILD_VERSION=v1.0.0`，显式传 `COMMIT_HASH=...` 原样生效不追加 `-dirty`）；空白覆盖自动回退到推导值，确保打印值与 `--version` 始终一致。旧 `VERSION=...` 覆盖参数已废弃（原因见 `docs/decisions-and-open-questions.md` §6.35）。
  - **本地构建与安装产物**：`make build-cli` 输出到 `$(BUILD_DIR)/loctl$(EXE)`（默认 `dist/bin/loctl`，Windows 为 `loctl.exe`）；`make install` 执行 `CGO_ENABLED=0 go install -trimpath -ldflags "$(LDFLAGS)" ./cmd/loctl`，安装到 `GOBIN`（未设置时为 `GOPATH/bin`；`make clean` 只清理仓库 `dist/` 等产物，不删除已安装到 `GOBIN` 的二进制）。`make build` 保持 `CGO_ENABLED=0 $(GO) build ./...` 全包纯 Go 编译门禁不变。
  - **未通过 ldflags 注入时**（例如直接 `go build ./cmd/loctl`、`go run ./cmd/loctl` 或不带 ldflags 的 `go install github.com/chaunsin/go-libreoffice-convert/cmd/loctl@latest`）：从 `runtime/debug.ReadBuildInfo()` 取值——版本取 `info.Main.Version`（`(devel)` 除外；`go install ...@v1.0.0` 显示 `v1.0.0`，Go 1.24+ 在 git 仓库内直接 `go build` 显示 VCS 派生版本或伪版本如 `v0.0.0-...+dirty`，`go run` / `-buildvcs=false` / 非 git 目录回退 `dev`）；构建时间取 `vcs.time`（提交时间），否则 `unknown`；commit 取 `vcs.revision` 前 7 位（`vcs.modified=true` 时追加 `-dirty`），否则 `unknown`。非空 ldflags 注入值始终优先于 `debug.ReadBuildInfo()`。
  - `loctl -v`、`loctl --version` 和 `loctl version` 均只输出 CLI 构建信息。首行为 `loctl (go-libreoffice-convert)`，下方五个字段缩进两格，值左对齐。脚本应读取 `version` 字段，避免从标题截取版本。`go_version` 和 `os_arch` 取自二进制自身，无需额外注入。三个入口都不会启动或连接 LibreOffice。
- **发布文档版本一致性**：`release.yml` `workflow_dispatch` 默认 tag `v1.0.0`、本文发布命令示例与 `CHANGELOG.md` 的 `## [1.0.0]` 条目在首发前保持一致（CHANGELOG 标题按 Keep a Changelog 惯例不带 `v`，对应 tag 带 `v`）；实际发布二进制版本始终以 tag（`{{ .Tag }}`）为准，本地构建版本以 `buildinfo` 打印值和 `loctl --version` 为准。

发布产物的输出格式如下。

```text
loctl (go-libreoffice-convert)
  version:     vX.Y.Z
  build_time:  <RFC3339>
  commit:      <40 位 SHA>
  go_version:  <Go 版本>
  os_arch:     <GOOS>/<GOARCH>
```

## 2. 发布前检查清单

| # | 检查 | 命令 / 位置 |
| --- | --- | --- |
| 1 | 完整质量门 | `make check`（lint-config/build/test（含 **race**）/cover-check≥85%/lint → 0 issues） |
| 2 | AC-012 纯 Go 约束 | `make cross`（六平台 `CGO_ENABLED=0` 交叉编译），记录见 `docs/reports/ac-012-purego.md` |
| 3 | 真实 Runtime 回归 | `LO_TEST_ENDPOINT=... go test ./internal/uno ./internal/engine -run 'TestM2\|TestVersionMatrix\|TestIntegration' -count=1` |
| 4 | 稳定性与基准（版本级发布时） | `TestStabilityConversions`（1000 次）、`TestBenchChannels`，结果更新 `docs/compatibility.md` |
| 5 | LibreOffice 发布矩阵 | 默认分支同一候选 SHA 的 CI 通过正式版 **27.2.x + 26.8.x**。当前开发回归沿用 26.2.x + 26.8.x |
| 6 | 文档一致性 | README 的「已验证版本」只在矩阵通过后更新；`docs/compatibility.md` 不得把未验证版本写成兼容 |
| 7 | 外部 import 冒烟 | 见 §4 |
| 8 | 发布配置校验 | `make release-check`（即 `goreleaser check`，校验 `.goreleaser.yaml` v2 schema/语义；CI 的 `release-config` job 同样执行）。本地需安装 GoReleaser v2（未安装会报 `goreleaser: command not found`；CI 由 `goreleaser-action` 安装） |
| 9 | 扩展范围与产物 | [SPEC-006 §12](spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12) 全部通过；按 `.goreleaser.yaml` 配置矩阵归档（当前 31 个合法目标，以实际 Go 工具链与 GoReleaser 过滤结果为准；Unix 为 `.tar.gz`、Windows 为 `.zip`；归档仅含 `loctl`/`loctl.exe` 与 `LICENSE`）并生成 `SHA256SUMS`；可通过 `workflow_dispatch` 干跑 artifact `loctl-<version>-<sha>` 下载逐个核验归档内容与 `sha256sum -c SHA256SUMS` |

> **发布前警告（tag 门禁）**：`.github/workflows/release.yml` 的 `Verify release commit passed the required CI matrix` 步骤只在 `push` tag 时执行，要求默认分支同一提交存在成功的 `ci.yml`（push 事件）运行，且其中同时包含成功的 `quality (go 1.26.x)`、`quality (go stable)`、`cross compile…`、`LO 26.8.x… (gate)`、`LO 27.2.x… (gate)`、`windows smoke…`、`ssh e2e…` 作业。当前 `ci.yml` 的 LibreOffice 矩阵只有 26.8.3.1 与 26.2.7.2（均为 gate），**尚无 27.2.x gate**；在 `ci.yml` 增加 27.2.x gate 并在默认分支跑出成功 CI 前，直接 `git push` tag 会在该步骤失败。27.2 gate 按决策「保持门禁不动」由另案补齐，不随 GoReleaser 改造一起修改。`workflow_dispatch` 干跑会跳过此核验，干跑通过不代表 tag 推送可通过。

## 3. 发布步骤

```sh
# 1. 确认 master 的候选提交满足上表
make check && make cross && make release-check

# 2. 打带注释的 tag（本轮不执行，由维护者在发布窗口执行）
git tag -s v1.0.0 -m "v1.0.0"
git push origin v1.0.0
```

**tag push 流程**：`.github/workflows/release.yml` 依次执行——

1. `Resolve tag`：核对 tag 格式 `^v[0-9]+\.[0-9]+\.[0-9]+$`，且 tag 解引用后的提交等于 HEAD；
2. `Verify release commit passed the required CI matrix`（仅 `push`）：要求默认分支同一 SHA 存在成功的 `ci.yml` 运行且硬门禁作业全部成功（当前需 `LO 26.8.x (gate)` 与 `LO 27.2.x (gate)`，矩阵缺口与警告见 §2；`workflow_dispatch` 干跑跳过此步骤）；
3. `make check` + `make cross` 复核；
4. GoReleaser 正式发布（`goreleaser-action@v7`，`args: release --clean`）：通过 `GITHUB_TOKEN` 与显式 `GORELEASER_CURRENT_TAG=${{ steps.tag.outputs.tag }}` 构建全矩阵目标（`CGO_ENABLED=0`、`-trimpath`、`-s -w`，注入 `main.Version={{ .Tag }}` / `main.BuildTime={{ .CommitDate }}` / `main.Commit={{ .FullCommit }}`）、打包归档（Unix `.tar.gz`、Windows `.zip`）、生成 `SHA256SUMS`、生成按 `docs:`/`test:`/`chore:`/`ci:` 过滤的 changelog 并创建 GitHub Release。`GORELEASER_CURRENT_TAG` 用于锁定已校验的 tag，避免同一 commit 存在多个 tag 时 GoReleaser 自选最高 tag 而绕过 `Resolve tag` 的校验。
5. 失败清理（位于 GoReleaser 步骤之后）：发布前先记录该 tag 是否已有 Release（`existing_release` 步骤输出 `exists`）。清理步骤仅当 GoReleaser 发布步骤失败且本次运行前不存在既有 Release 时运行（`if: failure() && github.event_name == 'push' && steps.publish.outcome == 'failure' && steps.existing_release.outputs.exists != 'true'`）：先 `gh release view "$TAG" --repo "$GITHUB_REPOSITORY"` 判断该 tag 是否已有本次产生的 Release；存在才执行 `gh release delete "$TAG" --repo "$GITHUB_REPOSITORY" --yes` 清理半成品 Release，不存在则仅打印提示；**不删除 tag，也不删除既有 Release**。前序步骤（门禁、`make check`、`make cross`）失败时发布步骤被跳过，清理不会执行；修复后由维护者重试。

**`workflow_dispatch` 干跑**：填入候选的完整 40 位 `commit`（必须等于 HEAD）与 `version`（默认 `v1.0.0`，须匹配 `^v[0-9]+\.[0-9]+\.[0-9]+$`）后触发——

1. `Resolve tag` 校验通过后跳过 CI 门禁核验（既有行为），复跑 `make check` + `make cross`；
2. 在检出的 commit 上创建**本地** tag：`git tag -f "${{ steps.tag.outputs.tag }}" HEAD`（仅本地、不推送远端）；
3. `goreleaser-action@v7` 执行 `release --skip=publish --clean`（同样显式设置 `GORELEASER_CURRENT_TAG`，产物版本严格等于输入的 `version`，不创建 Release）；
4. `actions/upload-artifact@v7` 上传 artifact `loctl-<version>-<sha>`，包含 `dist/goreleaser/*.tar.gz`、`dist/goreleaser/*.zip` 与 `dist/goreleaser/SHA256SUMS`（缺少文件即失败）。不创建 GitHub Release，不在远端产生 tag。

**本地发布入口**（需本机已安装 GoReleaser v2；CI 由 `goreleaser-action` 安装）：

- `make release-check`：执行 `goreleaser check`，校验 `.goreleaser.yaml` 配置（需要可解析的 git remote）。
- `make release-snapshot`：执行 `goreleaser release --snapshot --skip=publish --clean`，在 `dist/goreleaser` 生成快照归档与 `SHA256SUMS`；允许脏工作树、无需 token。snapshot 版本规则：仓库无任何 tag 时归档为 `0.0.0-SNAPSHOT-<sha>`、二进制 `.Tag=v0.0.0`；HEAD 无 tag 但存在历史 tag 时沿用最近 tag（如归档 `1.0.0-SNAPSHOT-<sha>`、二进制 `v1.0.0`）。snapshot 仅用于验证格式与产物结构，**精确版本由干跑或正式发布产物验证**。
- 非 snapshot 的 `goreleaser release --skip=publish --clean`（干跑同款命令）要求工作树干净且可解析 git remote；脏工作树会报 `git is in a dirty state`，请改用干净 clone 或 `make release-snapshot`。

**产物命名与内容**：GoReleaser 按 `.goreleaser.yaml` 模板生成 `loctl_{{ .Version }}_{{ title .Os }}_{{ arch }}`（`amd64`→`x86_64`、`386`→`i386`、`arm` 变体加 `v6` 后缀），Unix 为 `.tar.gz`、Windows 为 `.zip`。示例：

- `loctl_1.0.0_Linux_x86_64.tar.gz`
- `loctl_1.0.0_Linux_armv6.tar.gz`
- `loctl_1.0.0_Windows_x86_64.zip`

每个归档仅含 `loctl`（Windows 为 `loctl.exe`）与 `LICENSE`，不夹带 README/CHANGELOG/源码/测试；校验和文件为 `SHA256SUMS`（SHA-256，覆盖全部归档）。

## 4. 外部项目 `import` 冒烟

Go Module 的可集成性由外部模块验证（不触 LibreOffice，只验证 import 与 API 形状）：

```sh
mkdir -p /tmp/loctl-smoke && cd /tmp/loctl-smoke
cat > go.mod <<'EOF'
module example.com/loctl-smoke

go 1.26

require github.com/chaunsin/go-libreoffice-convert v0.0.0

replace github.com/chaunsin/go-libreoffice-convert => /path/to/go-libreoffice-convert
EOF
cat > main.go <<'EOF'
package main

import loconvert "github.com/chaunsin/go-libreoffice-convert"

func main() {
	_ = loconvert.WithConfig(loconvert.Config{Mode: loconvert.ModeStandalone})
	var req loconvert.Request
	req.OutputFormat = "pdf"
	_ = req
}
EOF
# 必须先 tidy：本地 replace 场景下直接 `go build` 会报 "updates to go.mod needed"
# （间接依赖 golang.org/x/sys 未写入 go.mod/go.sum）。
go mod tidy
go build ./...
```

发布后使用有仓库读取权限的普通账号，配置 `GOPRIVATE=github.com/chaunsin/go-libreoffice-convert` 和 Git 凭证，在干净模块执行 `go get github.com/chaunsin/go-libreoffice-convert@v1.0.0` 并构建。用同一授权身份下载 GitHub Release 的 `loctl` 归档和 `SHA256SUMS`，核对校验和、`loctl --version` 中的版本与提交。

## 5. CI 矩阵与版本回填

> 本节 run 记录为 2026-12-10/12-11 时点的历史基线；2026-12-12 验证分支 run `48945540796`（commit `8e7aec1`）与 2026-12-13 复测见 [compatibility.md](compatibility.md) §7/§8。当前 `ci.yml` 硬门禁为 `quality`（Go 1.26.x / stable）、`cross`、`release-config`（`goreleaser check` / `make release-check`）、`lo-matrix` 26.8.3.1 与 26.2.7.2（gate；均跑稳定性/基准小值冒烟，26.2.7.2 另跑破坏性 step）、`windows-smoke`、`ssh-e2e`（含独立挂载命名空间传输 step）；tag 发布另要求 `LO 27.2.x (gate)`，见 §2/§3。

| job | 状态 |
| --- | --- |
| `quality`（Go 1.26.x / stable） | 硬门禁 |
| `cross`（六平台 `CGO_ENABLED=0` 编译） | 硬门禁 |
| `release-config`（`goreleaser check` / `make release-check`） | 硬门禁（GoReleaser v2 配置校验，独立 job；不改变 `make check` 依赖与 `lo-matrix` 版本矩阵） |
| `lo-matrix` 26.8.3.1 | 硬门禁 |
| `lo-matrix` 26.2.7.2 | 硬门禁（2026-12-10 运行 `48538321165` 实测通过并已回填 `docs/compatibility.md` §1.2）。上游已于 2026-11-30 EOL，待 27.2.0 正式发布后按 A3 切换为 `27.2.x + 26.8.x` |
| `windows-smoke`（Windows 真机冒烟） | 硬门禁，**run `48779221869` 实测通过**（`TestWindowsSmoke` 9.11 s、`TestWindowsSmokeSDKOwnedStaging` 1.41 s、两个 Windows 输出分支用例 PASS）；本机无 Windows 真机 |
| `ssh-e2e`（真实 sshd + LibreOffice） | 硬门禁，**run `48779221869` 实测通过**（`TestSSHE2E` 2.24 s，四个子路径全 PASS）；本机非 root 无法完成 sshd 沙箱初始化 |
| `lo-matrix` 26.2.7.2 小值冒烟与破坏性 step | 硬门禁，**run `48779221869` 实测通过**（20 次冒烟 0 失败 + 四通道 BENCH 完成；两个破坏性用例 PASS）。历史首跑 `48776675558` 因 Linux `spawnLO` 未回收 `soffice.bin`（端口 2003 占用）失败，已修复；同版本长稳/基准另在本机 macOS arm64 实测通过，见 `docs/compatibility.md` §2/§3 |

2026-12-11 后续 run `48780516774`（commit `a7350a6`）在升级 `actions/cache@v6` / `actions/github-script@v9` 后七作业全绿且无 Node.js 20 弃用告警，Windows MSI 缓存仍命中；最终 run `48782088339`（commit `0e02f01`）修复 `TestCallContextCancel` 的 `-race` 偶发竞态后再次全绿、无 annotations。

「未验证版本不得宣称兼容」（AC-019 / A3）。后续新增任何 LibreOffice 分支时，须先记录 CI 实测结果到 `docs/compatibility.md`，再更新对外文档与硬门禁配置。

## 6. 本轮交付边界（2026-11-15 / 12-11 时点记录）

> 以下为 2026-11-15 / 12-11 时点的历史记录；后续验证见 §5 与 [compatibility.md](compatibility.md) §7/§8；2026-12-22 的 GoReleaser 发布体系改造见本节末尾。

- ✅ 本轮已交付：CI/release workflow、`make cross`、AC-012 报告、文档族、发布流程与检查清单、外部 import 冒烟方法。
- ⛔ **本轮未执行**：`git tag`、`git push`、创建 GitHub Release、向模块代理发布——这些是需维护者在发布窗口触发的外部动作。
- ✅ 26.2.7.2 已在 GitHub Actions Ubuntu 26.04（运行 `48538321165`）通过版本矩阵与非破坏性集成验证并升级为硬门禁；后续小值稳定性/基准冒烟与破坏性 step 亦在 CI run `48779221869` 全绿（见 §5），2026-12-12 验证分支与 2026-12-13 复测见 `docs/compatibility.md` §7/§8；实测边界与 EOL 替换策略见 `docs/compatibility.md` §1.2–§1.3。

2026-12-22 交付（PRD-004 / SPEC-007，W4）：

- ✅ 已交付：CLI 更名为 `loctl`（`cmd/loctl`）；新增 `.goreleaser.yaml`，由 GoReleaser 负责构建、归档（含 `LICENSE`）、`SHA256SUMS`、changelog 与 GitHub Release；`release.yml` 保留 tag 解析、CI 矩阵门禁、`make check`/`make cross`，以 `goreleaser-action@v7` 替换手写构建循环与 `gh release create`（push 与 `workflow_dispatch` 两步均显式设置 `GORELEASER_CURRENT_TAG`），干跑改为本地 tag + `release --skip=publish --clean` + artifact `loctl-<version>-<sha>` 上传，并新增发布失败清理步骤（发布前预检记录 `existing_release`，仅 GoReleaser 发布步骤失败且该 tag 本次运行前不存在既有 Release 时，先 `gh release view` 再 `gh release delete "$TAG" --yes`，不删除 tag，也不删除既有 Release）；`ci.yml` 新增 `release-config` job（`make release-check`）；`Makefile` 新增 `release-check`/`release-snapshot`；本文档同步重写。
- ⛔ **仍未执行**：真实 `git tag` 推送与 GitHub Release 发布（维护者动作）；tag 门禁仍要求 `LO 27.2.x (gate)`，该 job 按决策由另案补齐 CI，补齐前 tag 推送会在门禁步骤失败（见 §2）；本地 `make release-snapshot` 与本地 tag 干跑模拟的验证结果见交付说明，远端 `workflow_dispatch` 干跑需合并后在 GitHub Actions 触发验证。
