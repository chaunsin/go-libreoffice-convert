# AC-012 纯 Go 约束验证报告

> **CLI 更名提示（2026-12-22，PRD-004）**：命令行工具已更名为 `loctl`，下文旧命令仅作历史记录，当前用法见 `README.md`、`docs/release.md` 与 `skills/loctl/SKILL.md`。

> 日期：2026-11-15 | 规格：`docs/spec/spec-004-m5-release.md` §2（D14 修订） | 命令：`CGO_ENABLED=0 go build ./...`、`make cross`
>
> 基线变更：`docs/design.md` v1.0（决策 D14）放宽两项原约束——A5 允许唯一第三方依赖 `golang.org/x/crypto`（SSH 传输）；H3 将「不启动 LO」收窄为「转换路径不启动 LO」，Standalone Runtime 按 design.md §6 可启动并管理自有 LO 进程。
>
> **状态注记（2026-12-15）**：已删除 `scripts/check-purego.sh` 与 `make purego`，纯 Go 约束现在仅以 `CGO_ENABLED=0` 构建通过为准（`make build` / `make cross`）。下文第 2 项的 CLI 单二进制、第 3–7 项以及 §3 的 `dist/purego/` 产物为原静态检查脚本在 2026-11-15 的历史结果；当前 `make cross` 不再产出这些文件，§4 复现命令仅验证 `CGO_ENABLED=0` 构建。

## 1. 环境

| 项 | 值 |
| --- | --- |
| 工具链 | `go version go1.27.4 darwin/arm64` |
| 模块 | `github.com/chaunsin/go-libreoffice-convert`（`go 1.26.0`） |
| 构建模式 | `CGO_ENABLED=0` |
| 平台 | `linux/amd64`、`linux/arm64`、`darwin/amd64`、`darwin/arm64`、`windows/amd64`、`windows/arm64` |
| 第三方依赖 | 直接：`golang.org/x/crypto v0.59.0`；间接：`golang.org/x/sys v0.50.0`（均纯 Go，无 cgo） |

## 2. 逐项结果

| # | 检查 | 结果 | 实测输出 |
| --- | --- | --- | --- |
| 1 | `CGO_ENABLED=0 go build ./...` | PASS | 无报错 |
| 2 | 六平台交叉编译（`./...` + CLI 单二进制） | PASS | 6/6 组合成功，产物见 §3 |
| 3 | `go list -f '{{.CgoFiles}}' ./...` | PASS | 0 个包含 CgoFiles |
| 4 | `go list -deps ./...` 不含 `C` / `runtime/cgo` | PASS | 193 个依赖包，无 `C` / `runtime/cgo` |
| 5 | 第三方依赖仅限 `golang.org/x/crypto`（A5/D14） | PASS | 直接依赖恰为 `golang.org/x/crypto`；编译包图中非标准库、非主模块包仅属 `golang.org/x/crypto`（`ssh`、`ssh/knownhosts`、`chacha20`、`curve25519`、`blowfish`、`cryptobyte` 等），未链接 `x/net`/`x/term`/`x/text` |
| 6 | 转换路径不启动 LO（Standalone Runtime 除外，D14） | PASS | 排除 `internal/runtime/standalone`、`internal/platform` 后，非测试代码无 `os/exec`/`exec.Command`/`plugin.Open`/`syscall.LoadLibrary`；全仓非测试代码无 `--convert-to` |
| 7 | 无跨语言中转 | PASS | `urp/conn.go` 基于标准库 `net.Dial` 直连 URP；无 Python/Java、无本地 LO 动态库 |

**口径说明**：

- **检查 5（A5/D14）**：`go list -m all` 会列出 `x/crypto` 的传递模块需求（`x/net`、`x/term`、`x/text`），但这些包**并未编译进 SDK**。权威判据是编译包图 `go list -deps ./...`：其中非标准库、非主模块的包仅属 `golang.org/x/crypto`（本机未链接 `x/sys`，脚本仍按 D14 放行其作为间接依赖）。`go.mod` 直接 `require` 仅 `golang.org/x/crypto`，`go.sum` 含其校验和（6 行），符合「唯一第三方依赖」而非旧的「零依赖」。
- **检查 6（H3/D14）**：AC-012 约束的是**转换路径**（`converter`/`pool`/`uno`/`urp`/`cmd`/根包 `loconvert`/`transport`）的运行时行为。Standalone Runtime（`internal/runtime/standalone/process.go`）与可执行文件探测/进程信号（`internal/platform`）按 design.md §6 合法使用 `os/exec` 启动并管理**自有** LO 进程（仅 loopback、仅自有进程），故显式排除。`converter/integration_test.go` 的 `spawnLO` 是**测试夹具**，仅在 `LO_TEST_ENDPOINT` 指向一次性 scratch 实例时由集成测试调用，不属于生产代码，检查 6 同样排除 `*_test.go`。转换引擎与 CLI 在任何情况下都不会通过 `soffice --convert-to` 或语言桥完成转换。

## 3. 交叉编译产物（`dist/purego/`，已 gitignore）

| 文件 | 大小 | `file` 结果 |
| --- | --- | --- |
| `lo-convert-linux-amd64` | 6,327,876 B | ELF 64-bit x86-64，**statically linked** |
| `lo-convert-linux-arm64` | 5,948,050 B | ELF 64-bit ARM aarch64，**statically linked** |
| `lo-convert-darwin-amd64` | 6,429,840 B | Mach-O 64-bit x86_64 |
| `lo-convert-darwin-arm64` | 6,087,682 B | Mach-O 64-bit arm64 |
| `lo-convert-windows-amd64.exe` | 6,452,736 B | PE32+ x86-64 console |
| `lo-convert-windows-arm64.exe` | 5,954,048 B | PE32+ ARM64 console |

Linux 产物经 `file` 确认为静态链接（无动态解释器），符合 H2「可静态编译的纯 Go 二进制」。按 A4，Windows 仅做编译校验，**不做运行时功能验证**。

## 4. 复现

```sh
CGO_ENABLED=0 go build ./...   # 本机纯 Go 构建
make cross                      # 六平台 CGO_ENABLED=0 交叉编译
```

CI 的 `cross` job 执行 `make cross` 验证六平台 `CGO_ENABLED=0` 交叉编译（原静态检查脚本已移除）。