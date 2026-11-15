# AC-012 纯 Go 约束验证报告

> 日期：2026-11-15　|　规格：`docs/spec/spec-004-m5-release.md` §2　|　命令：`make cross`（`scripts/check-purego.sh`）

## 1. 环境

| 项 | 值 |
| --- | --- |
| 工具链 | `go version go1.27.4 darwin/arm64` |
| 模块 | `github.com/chaunsin/go-libreoffice-convert`（`go 1.26`） |
| 构建模式 | `CGO_ENABLED=0` |
| 平台 | `linux/amd64`、`linux/arm64`、`darwin/amd64`、`darwin/arm64`、`windows/amd64`、`windows/arm64` |

## 2. 逐项结果

| # | 检查 | 结果 | 实测输出 |
| --- | --- | --- | --- |
| 1 | `CGO_ENABLED=0 go build ./...` | PASS | 无报错 |
| 2 | 六平台交叉编译（`./...` + CLI 单二进制） | PASS | 6/6 组合成功，产物见 §3 |
| 3 | `go list -f '{{.CgoFiles}}' ./...` | PASS | 0 个包含 CgoFiles |
| 4 | `go list -deps ./...` 不含 `C` / `runtime/cgo` | PASS | 135 个依赖包，全部为标准库 |
| 5 | 零第三方依赖 | PASS | `go.mod` 无 `require`；`go.sum` 不存在；`go list -m all` 仅 1 个模块 |
| 6 | 生产代码不启动 LO | PASS | 非 `_test.go` 文件无 `os/exec` / `exec.Command` / `plugin.Open` / `syscall.LoadLibrary` |
| 7 | 无跨语言中转 | PASS | `urp/conn.go` 基于标准库 `net.Dial` 直连 URP；无 Python/Java、无本地 LO 动态库 |

**口径说明**（AC-012 约束的是 SDK/CLI 运行时行为）：`converter/integration_test.go` 的 `spawnLO` 是**测试夹具**，仅在 `LO_TEST_ENDPOINT` 指向一次性 scratch 实例时由集成测试调用，不属于生产代码，故检查 6 显式排除 `*_test.go`。SDK 与 CLI 在任何情况下都不会启动 `soffice`（AGENTS.md H3）。

## 3. 交叉编译产物（`dist/purego/`，已 gitignore）

| 文件 | 大小 | `file` 结果 |
| --- | --- | --- |
| `lo-convert-linux-amd64` | 6,303,892 B | ELF 64-bit x86-64，**statically linked** |
| `lo-convert-linux-arm64` | 5,941,602 B | ELF 64-bit ARM aarch64 |
| `lo-convert-darwin-amd64` | 6,404,032 B | Mach-O 64-bit x86_64 |
| `lo-convert-darwin-arm64` | 6,069,938 B | Mach-O 64-bit arm64 |
| `lo-convert-windows-amd64.exe` | 6,425,088 B | PE32+ x86-64 console |
| `lo-convert-windows-arm64.exe` | 5,933,568 B | PE32+ ARM64 console |

Linux 产物经 `file` 确认为静态链接（无动态解释器），符合 H2「可静态编译的纯 Go 二进制」。按 A4，Windows 仅做编译校验，**不做运行时功能验证**。

## 4. 复现

```sh
make purego   # 仅静态检查（3~7 项）
make cross    # 全量：六平台交叉编译 + 静态检查
```

CI 中同一脚本由 `cross` job 执行（`CGO_ENABLED=0` 由脚本内部强制），与本地结果一致。
