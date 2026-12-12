# 发布流程

> 对应 PRD §5.5 / §6（M5）、A15（CLI 与 SDK 同仓库同 tag）、AC-012。规格见 `docs/spec/spec-004-m5-release.md`。

## 1. 版本策略

- 遵循**语义化版本**（SemVer）；Go Module 路径 `github.com/chaunsin/go-libreoffice-convert`（A1），与仓库名一致。
- 推送 `vX.Y.Z` tag 后，私有仓库的授权用户可通过 `GOPRIVATE` 与已认证的 Git 凭证解析该版本。唯一直接第三方依赖为 `golang.org/x/crypto`，依赖白名单由 `scripts/check-purego.sh` 校验。
- **CLI 与 SDK 同仓库同 tag 发布**（A15）：`release.yml` 在 tag 推送时构建多平台 CLI 二进制并创建 GitHub Release。
- **版本前缀约定**：源码默认值 `cmd/lo-convert/version.go` 的 `version = "1.0.0"` **不带 `v` 前缀**（语义化版本本体）；一切 `-ldflags -X main.version=` 注入值**等于 git tag（带 `v`）**。`Makefile` 默认 `VERSION ?= v1.0.0`（`VERSION=dev make build-cli` 保留开发构建），`release.yml` 的 `workflow_dispatch` 默认 tag 为 `v1.0.0`。因此 `lo-convert --version` 在未注入时输出 `1.0.0`、release 构建输出 `v1.0.0`，二者均视为正确。
- CLI 源码内 `version` / `buildTime` / `commitHash` 均为 `var`（默认 `1.0.0` / `unknown` / `unknown`），release 构建用 `-ldflags "-X main.version=$TAG -X main.buildTime=<UTC RFC3339> -X main.commitHash=<git rev-parse HEAD>"` 注入，避免手工同步。本地等价入口：`make build-cli`（`VERSION=... make build-cli` 可指定版本）。`lo-convert --version` 或 `version` 子命令可查看三项构建信息。
- **版本标识五处一致**（AC-115）：源码默认值、`Makefile` `VERSION`、`release.yml` 默认 tag、本文档、`CHANGELOG.md`（条目标题按 Keep a Changelog 惯例写 `## [1.0.0]`，正文说明 tag 为 `v1.0.0`）。

## 2. 发布前检查清单

| # | 检查 | 命令 / 位置 |
| --- | --- | --- |
| 1 | 完整质量门 | `make check`（lint-config/build/vet/test/**race**/cover-check≥85%/lint → 0 issues） |
| 2 | AC-012 纯 Go 约束 | `make cross`（六平台编译 + 静态检查），报告 `docs/reports/ac-012-purego.md` |
| 3 | 真实 Runtime 回归 | `LO_TEST_ENDPOINT=... go test ./internal/uno ./internal/engine -run 'TestM2\|TestVersionMatrix\|TestIntegration' -count=1` |
| 4 | 稳定性与基准（版本级发布时） | `TestStabilityConversions`（1000 次）、`TestBenchChannels`，结果更新 `docs/compatibility.md` |
| 5 | LibreOffice 发布矩阵 | 默认分支同一候选 SHA 的 CI 通过正式版 **27.2.x + 26.8.x**。当前开发回归沿用 26.2.x + 26.8.x |
| 6 | 文档一致性 | README 的「已验证版本」只在矩阵通过后更新；`docs/compatibility.md` 不得把未验证版本写成兼容 |
| 7 | 外部 import 冒烟 | 见 §4 |
| 8 | 扩展范围与产物 | [SPEC-006 §12](spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12) 全部通过，下载候选 dry-run 产物并核验六平台归档与 SHA256SUMS |

## 3. 发布步骤

```sh
# 1. 确认 master 的候选提交满足上表
make check && make cross

# 2. 打带注释的 tag（本轮不执行，由维护者在发布窗口执行）
git tag -s v1.0.0 -m "v1.0.0"
git push origin v1.0.0
```

tag push 触发 `.github/workflows/release.yml`。该工作流先核验 tag 解引用后的提交与默认分支成功 CI 的 SHA 一致，且所有硬门禁已成功，再执行以下检查：

1. `make check` + `make cross` 复核；
2. 六平台 `CGO_ENABLED=0` CLI 构建（`-trimpath -ldflags "-s -w -X main.version=$TAG -X main.buildTime=$build_time -X main.commitHash=$commit_hash"`）；
3. Unix 打包 `.tar.gz`、Windows 打包 `.zip`，生成 `SHA256SUMS`；
4. `gh release create "$TAG" ... --generate-notes --verify-tag` 上传产物。

产物名为 `lo-convert-<tag>-<os>-<arch>.tar.gz` 或 `.zip`。通过 `workflow_dispatch` 填入候选的完整 `commit` 和 `version=v1.0.0` 做干跑。可在 Actions 下载归档与 SHA256SUMS 并核对 `--version` 中的 commit。

## 4. 外部项目 `import` 冒烟

Go Module 的可集成性由外部模块验证（不触 LibreOffice，只验证 import 与 API 形状）：

```sh
mkdir -p /tmp/lo-convert-smoke && cd /tmp/lo-convert-smoke
cat > go.mod <<'EOF'
module example.com/lo-convert-smoke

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

发布后使用有仓库读取权限的普通账号，配置 `GOPRIVATE=github.com/chaunsin/go-libreoffice-convert` 和 Git 凭证，在干净模块执行 `go get github.com/chaunsin/go-libreoffice-convert@v1.0.0` 并构建。用同一授权身份下载 GitHub Release 的 CLI 和 SHA256SUMS，核对校验和、版本和提交。

## 5. CI 矩阵与版本回填

| job | 状态 |
| --- | --- |
| `quality`（Go 1.26.x / stable） | 硬门禁 |
| `cross`（六平台 + AC-012） | 硬门禁 |
| `lo-matrix` 26.8.3.1 | 硬门禁 |
| `lo-matrix` 26.2.7.2 | 硬门禁（2026-12-10 运行 `48538321165` 实测通过并已回填 `docs/compatibility.md` §1.2）。上游已于 2026-11-30 EOL，待 27.2.0 正式发布后按 A3 切换为 `27.2.x + 26.8.x` |
| `windows-smoke`（Windows 真机冒烟） | 硬门禁，**run `48779221869` 实测通过**（`TestWindowsSmoke` 9.11 s、`TestWindowsSmokeSDKOwnedStaging` 1.41 s、两个 Windows 输出分支用例 PASS）；本机无 Windows 真机 |
| `ssh-e2e`（真实 sshd + LibreOffice） | 硬门禁，**run `48779221869` 实测通过**（`TestSSHE2E` 2.24 s，四个子路径全 PASS）；本机非 root 无法完成 sshd 沙箱初始化 |
| `lo-matrix` 26.2.7.2 小值冒烟与破坏性 step | 硬门禁，**run `48779221869` 实测通过**（20 次冒烟 0 失败 + 四通道 BENCH 完成；两个破坏性用例 PASS）。历史首跑 `48776675558` 因 Linux `spawnLO` 未回收 `soffice.bin`（端口 2003 占用）失败，已修复；同版本长稳/基准另在本机 macOS arm64 实测通过，见 `docs/compatibility.md` §2/§3 |

2026-12-11 后续 run `48780516774`（commit `a7350a6`）在升级 `actions/cache@v6` / `actions/github-script@v9` 后七作业全绿且无 Node.js 20 弃用告警，Windows MSI 缓存仍命中；最终 run `48782088339`（commit `0e02f01`）修复 `TestCallContextCancel` 的 `-race` 偶发竞态后再次全绿、无 annotations。

「未验证版本不得宣称兼容」（AC-019 / A3）。后续新增任何 LibreOffice 分支时，须先记录 CI 实测结果到 `docs/compatibility.md`，再更新对外文档与硬门禁配置。

## 6. 本轮交付边界

- ✅ 本轮已交付：CI/release workflow、`make cross`/`make purego`、AC-012 报告、文档族、发布流程与检查清单、外部 import 冒烟方法。
- ⛔ **本轮未执行**：`git tag`、`git push`、创建 GitHub Release、向模块代理发布——这些是需维护者在发布窗口触发的外部动作。
- ✅ 26.2.7.2 已在 GitHub Actions Ubuntu 26.04（运行 `48538321165`）通过版本矩阵与非破坏性集成验证并升级为硬门禁，实测边界与 EOL 替换策略见 `docs/compatibility.md` §1.2–§1.3。
