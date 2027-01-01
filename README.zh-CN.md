# go-libreoffice-convert

[English](README.md) | **简体中文**

[![GoDoc](https://godoc.org/github.com/chaunsin/go-libreoffice-convert?status.svg)](https://godoc.org/github.com/chaunsin/go-libreoffice-convert) [![Release](https://img.shields.io/github/v/release/chaunsin/go-libreoffice-convert)](https://github.com/chaunsin/go-libreoffice-convert/releases) [![ci](https://github.com/chaunsin/go-libreoffice-convert/actions/workflows/ci.yml/badge.svg)](https://github.com/chaunsin/go-libreoffice-convert/actions/workflows/ci.yml) [![coverage](https://codecov.io/gh/chaunsin/go-libreoffice-convert/branch/master/graph/badge.svg)](https://codecov.io/gh/chaunsin/go-libreoffice-convert) [![Go Version](https://img.shields.io/github/go-mod/go-version/chaunsin/go-libreoffice-convert)](https://github.com/chaunsin/go-libreoffice-convert/blob/master/go.mod) [![License](https://img.shields.io/github/license/chaunsin/go-libreoffice-convert)](https://github.com/chaunsin/go-libreoffice-convert/blob/master/LICENSE)

纯 Go 写的 LibreOffice 文档转换 SDK 和命令行工具。它通过 LibreOffice 原生的 **UNO/URP** 二进制协议直连常驻的 LibreOffice 进程，不像 `soffice --convert-to` 那样每转一个文件就重新拉起一次进程。没有每次启动进程的冷启动开销，也不需要 CGO、Python-UNO 桥接或 Java 环境。

最常见的用法是把 Word、Excel、PPT 导成 PDF，但远不止这些。老版 `.doc` 文档、OpenDocument（`.odt`）、RTF、网页这类文件都能读进来；输出也不止 PDF：Office 格式之间可以互相转（比如把 `.doc` 转成 `.docx`），也可以导出成网页、电子书、纯文本或图片。这里也没有写死一份「支持格式清单」，而是连接时先读取当前 LibreOffice 实例注册的 Filter（实测单个实例有 250 多个），按 `OutputFormat` 填扩展名就能匹配；遇到特殊需求，也可以用 `FilterName` 指定精确的 Filter 名。

## 核心特性

- **两种用法**
  - **Standalone（默认）**：SDK 自己找到本机的 LibreOffice，用独立的配置目录和回环端口拉起一个无头实例，`Close` 时自动关掉并清理干净。
  - **Remote**：连你已经部署好的 LibreOffice 实例，支持 TCP 直连、`pipe://` 本机管道或 SSH 隧道。跨机器且没有共享目录时，文件也可以走隧道传输。
- **纯 Go，零 CGO**：`CGO_ENABLED=0` 就能在 Linux、macOS、Windows（amd64 / arm64）上直接编译。唯一直接依赖是 `golang.org/x/crypto`（用于 SSH 隧道）。
- **运行时探测能力**：连接时查询 LibreOffice 实际支持哪些 Filter 和文档类型，不靠版本号写死分支。
- **长期运行更稳**：内置 Worker 连接池、健康检查、断线重连、多层超时、输出校验和流式背压控制。
- **怎么顺手怎么调**：单文件、并行批量、`io.Reader`/`io.Writer` 字节流，或者 channel、迭代器形式的流式管道都可以；支持文档密码，以及 PDF 页面范围、压缩质量等导出参数。

## 环境要求

| 项目 | 要求 |
| --- | --- |
| Go | 1.26 及以上 |
| LibreOffice | 已在 26.8.x、26.2.x 上跑过回归验证，实测细节见[兼容性记录](docs/compatibility.md) |
| 平台 | Linux、macOS、Windows（amd64 / arm64） |
| 外部依赖 | 纯 Go（`CGO_ENABLED=0`），运行时不依赖 C 库或外部解释器 |
| 许可证 | Apache-2.0 |

## 安装

### 作为 Go 库使用

```sh
go get github.com/chaunsin/go-libreoffice-convert
```

### 安装命令行工具

```sh
go install github.com/chaunsin/go-libreoffice-convert/cmd/loctl@latest
```

也可以从源码在本地构建或安装。下面三条命令都会先打印版本、分支、commit 和构建时间：

```sh
make build-cli   # 生成 dist/bin/loctl
make install     # 安装到 GOBIN 或 GOPATH/bin
make buildinfo   # 只打印这次会注入的版本信息
```

`make build-cli` 和 `make install` 会将编译前打印的版本、commit 和构建时间写入二进制。运行 `loctl -v`、`loctl --version` 或 `loctl version` 可查看这三项信息，以及编译时使用的 Go 版本和目标系统/架构。三种写法都不会启动或连接 LibreOffice。脚本可从标题下方的 `version` 字段读取版本号。

- **版本**：先看 HEAD 上有没有精确匹配的 git tag，有就用 tag；没有就取当前分支名；都拿不到用 `dev`。想自己指定的话，传 `BUILD_VERSION=vX.Y.Z`（环境变量或 Make 参数都行）。
- **Commit**：7 位短哈希。工作树有未提交的改动或未跟踪的文件时，后面加 `-dirty`；不在 git 目录下则显示 `unknown`。
- **构建时间**：执行构建时的本地时间。

如果不用 Makefile，直接跑不带 ldflags 的 `go build` 或 `go install ...@版本`，二进制会自动从 Go build info 里读模块或 VCS 的版本与提交信息；读不到时显示 `dev` / `unknown`。

## 快速开始

默认就是 **Standalone** 模式，不用自己先启动 LibreOffice。只要机器上装了 LibreOffice，SDK 会自动拉起无头实例，并在关闭时清理干净。如果装在非默认位置，可以用 `LO_EXECUTABLE` 指到 `soffice` 可执行文件路径。当 `StandaloneConfig.Executable` 留空时，自动探测顺序为：`LO_EXECUTABLE` → `SOFFICE`（备用环境变量，前一个未设置或路径不可执行时生效）→ `PATH` 中的 `soffice` → 系统默认安装目录。这两个环境变量仅在 Standalone 模式下生效；显式指定 `StandaloneConfig.Executable` 优先级最高，路径无效时会直接报错。

```go
package main

import (
	"context"
	"log"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

func main() {
	// 默认就是 Standalone 模式
	client, err := loconvert.New()
	if err != nil {
		log.Fatalf("初始化客户端失败: %v", err)
	}
	defer func() { _ = client.Close() }()

	res, err := client.Convert(context.Background(), &loconvert.Request{
		InputPath:  "input.docx",
		OutputPath: "output.pdf", // 省略 OutputFormat 时自动从 .pdf 推断
	})
	if err != nil {
		log.Fatalf("转换失败: %v", err)
	}

	log.Printf("转换成功：%s（%d 字节）", res.OutputPath, res.Size)
}
```

跑之前在当前目录放一个 `input.docx` 就行（也可以换成你自己的文件路径）。

目标格式按 `FilterName` > `OutputFormat` > `OutputPath` 文件扩展名确定：`OutputPath` 带扩展名（如 `.pdf`/`.docx`/`.xlsx`）时 `OutputFormat` 可省略；两者同时指定需一致（不一致报 `ErrInvalidConfig`）；`OutputPath` 无扩展名或使用 `DestinationWriter` 流模式时需至少给出 `OutputFormat` 或 `FilterName`。

如果你已经有一个在跑的 LibreOffice 实例，想让 SDK 直接连上去用、而不是自己管进程，改用 **Remote** 模式即可。手动启动一个无头实例的命令如下：

```sh
soffice --headless --norestore --nodefault --nofirststartwizard \
  '-env:UserInstallation=file:///tmp/loctl-profile' \
  '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'
```

端口怎么暴露才安全、为什么要用独立 Profile、生产环境怎么部署，见[部署契约](docs/deployment.md)。

## 命令行工具 loctl

`loctl` 和 SDK 在同一个仓库发布，默认也是 Standalone 模式（自己拉起本地实例）；加上 `--remote --endpoint host:port` 就会去连已有实例。

```sh
# 单文件转换（DST 带扩展名时可省略 --format）
loctl convert input.docx output.pdf

# 连接已有实例转换
loctl --remote --endpoint 127.0.0.1:2002 --timeout 90s convert --format pdf input.docx output.pdf

# 批量转换
loctl batch --format pdf --outdir ./out a.docx b.xlsx c.pptx

# 转换加密文档
loctl convert --format pdf --password 'secret' encrypted.docx out.pdf

# 批量转换并为各文件分别指定密码（空项表示无密码）
loctl batch --format pdf --passwords 'pass1,,pass3' a.odt plain.docx b.docx

# 查看实例支持的格式与 Filter（默认列对齐表格；Runtime 摘要输出到 stderr）
loctl filters
# 筛选 Writer 导出过滤器（长选项：--service writer --export）
loctl filters -s writer -E
# 导出纯净 JSON 或 CSV 到文件（格式由 -o 决定，不按文件后缀推断）
loctl filters -o json > filter.json
loctl filters -o csv > filters.csv

# 检查实例连通性与健康状态
loctl --remote --endpoint 127.0.0.1:2002 health

# 导出首页 PDF、提取文本、启动本机 HTTP 转换服务
loctl preview input.docx preview.pdf
loctl extract input.xlsx
loctl serve --listen 127.0.0.1:8080 --workers 2

# 查看 CLI 构建信息
loctl -v
```

几个容易踩的点：

- 全局选项（`--remote`、`--endpoint`、`--timeout`、SSH 相关参数等）要放在子命令**前面**；子命令自己的完整参数用 `loctl help <command>` 查看。
- `--endpoint` 填 `host:port` 或 `pipe://NAME`，仅在配合 `--remote` 时生效（Standalone 模式下被忽略），默认 `127.0.0.1:2002`，也可以用环境变量 `LO_ENDPOINT` 改；`--timeout` 默认 90s。
- 走 SSH 时，把这几个一起带上：`--remote --ssh-address HOST:22 --ssh-user USER --ssh-key FILE --ssh-known-hosts FILE`。如果两端不在同一台机器、也没有共享目录，再加 `--transfer-files`。
- 密码尽量不要直接写在命令行里（会留在 shell 历史和进程列表中），推荐用 `-P`/`--password-file` 从文件读，文件权限必须是 `0600`：`convert` 读文件第一行（没传密码参数或文件时会用环境变量 `LO_PASSWORD` 兜底），`batch` 按文件顺序一行读一个，传 `-` 表示从标准输入读。密码只会交给负责解密的 LibreOffice 进程（本机，或通过 `--remote`/SSH 连到的远端），不落盘、不写日志。
- `serve` 只监听回环地址，单次请求的输入和输出各限制在 64 MiB 以内；`--workers` 控制 Standalone 模式下本地 LibreOffice 进程数（默认 1 个），在 `--remote` 下显式传入会报错退出 1。

退出码：

| 退出码 | 含义 |
| --- | --- |
| 0 | 成功 |
| 1 | 参数或配置错误 |
| 2 | 转换或输出失败（`batch` 下为全部失败或流中断） |
| 3 | `batch` 仅部分文件失败 |
| 4 | 健康检查不健康（仅 `health` 子命令） |

## 进阶用法

- **加密文档**：密码填到 `Request.Password` 里就行。解密在 LibreOffice 进程内部完成，不会往磁盘写明文，也不会出现在日志或报错信息里。
- **导出参数**：过滤器级别的参数（比如 PDF 页面范围、图片压缩质量）通过 `Request.FilterData` 传，可以用现成的 `PDFExportOptions` 拼出来：

  ```go
  filterData := loconvert.PDFExportOptions{
      Quality: loconvert.Ptr(int32(90)),
  }.FilterData()
  ```

  如果需要更底层的控制，加载和保存属性分别走 `Request.LoadOptions` 和 `Request.StoreOptions`。
- **错误处理**：返回的错误统一封装为 `*loconvert.Error`，底层的错误原因链完整保留，可以直接按错误码判断类型：

  ```go
  if errors.Is(err, &loconvert.Error{Code: loconvert.ErrDocumentLoad}) { ... }
  ```
- **批量与流式**：`ConvertBatch` 并发跑一批请求；`ConvertStream` 收一个 `<-chan *Request`、返回 `<-chan *Result`（结果按提交顺序交付，最多同时缓冲 `MaxWorkers + Prefetch` 个）；`ConvertIter` 提供 `iter.Seq2` 迭代形式，可以直接放进 `for ... range` 里用。走字节流输入输出时，用 `Request.SourceReader` 和 `Request.DestinationWriter`。

更多可以直接运行的场景在 [examples/](examples/README.md) 里，一共 15 个，覆盖流式管道、多密码批量、交互策略、能力探测、监控指标和 Worker 调优等（除了 `standalone` 场景，其余都需要先按上面的命令启动一个无头实例）：

```sh
go run ./examples scenes    # 查看全部场景
go run ./examples basic     # 运行基础转换
```

## 使用须知

- **文件可见性**：走文件路径转换时，LibreOffice 进程本身得能访问源文件、暂存目录和输出目录。跨机器连 Remote 时，可以用 `Remote.SharedPaths` 映射共享目录，或者开 `Remote.TransferFiles` 通过 SSH 隧道传文件。
- **加密与损坏文档**：密码错误或文件损坏时，SDK 会直接返回加载错误，不会弹窗把进程卡住。想在程序里接管这类交互（比如用回调提供密码），注入 `InteractionHandler` 即可；不注入就保持默认的无头处理行为。
- **重试**：`Config.Retry.MaxAttempts` 默认是 0（不重试）。开启后，只有路径型任务在首次派发前确认连接中断，才会换一个空闲 Worker 重试，并且所有尝试共用同一个截止时间。拿到 `TaskUnknown` 时，先确认目标文件的实际状态，再决定要不要重试。
- **Windows**：Standalone 子进程会放进 Job Object 里管理。关闭时先请求 UNO 退出，超时后再回收自己的进程树；导出数据刷新到磁盘后，在同一卷内替换目标文件。
- **远程 SSH**：通过 SSH 隧道连远端实例的行为，CI 里用真实的 sshd 和 LibreOffice 测过（正常转换、host key 不匹配、认证失败、转发被拒都覆盖了），详见[兼容性记录](docs/compatibility.md)。

## 文档

| 我想… | 文档 |
| --- | --- |
| 了解完整 SDK API、配置项与错误码 | [SDK 开发指南](docs/sdk-guide.md) |
| 运行现成的示例场景 | [可运行示例集](examples/README.md) |
| 处理大文件、流式传输与内存配额 | [流式与缓冲策略](docs/streaming.md) |
| 部署远程实例、端口与目录约定 | [部署契约](docs/deployment.md) |
| 查看 LibreOffice 版本与平台兼容性 | [兼容性记录](docs/compatibility.md) |
| 了解内部架构与协议实现 | [系统架构](docs/architecture.md) · [URP 协议](docs/protocol.md) · [技术设计](docs/design.md) |
| 参与贡献或了解发布流程 | [贡献指南](.github/CONTRIBUTING.md) · [发布流程](docs/release.md) |

## 本地开发

提交代码前，在本地把这几道门禁跑过：

```sh
# 安装仓库锁定的 golangci-lint 版本
make lint-install

# 完整质量门禁（配置校验、构建、golangci-lint 代码检查、含竞态检测的单元测试与覆盖率）
make check

# 六平台 CGO_ENABLED=0 交叉编译
make cross
```

需要跑依赖真实 LibreOffice 的集成测试时，用环境变量 `LO_TEST_ENDPOINT` 指向一台专门用来测试的实例，详细说明见 [SDK 开发指南 · 测试](docs/sdk-guide.md#8-测试)。

## 许可证

本项目基于 [Apache-2.0](LICENSE) 许可发布。
