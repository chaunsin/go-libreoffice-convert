# go-libreoffice-convert

[![GoDoc](https://godoc.org/github.com/chaunsin/go-libreoffice-convert?status.svg)](https://godoc.org/github.com/chaunsin/go-libreoffice-convert) [![Release](https://img.shields.io/github/v/release/chaunsin/go-libreoffice-convert)](https://github.com/chaunsin/go-libreoffice-convert/releases) [![ci](https://github.com/chaunsin/go-libreoffice-convert/actions/workflows/ci.yml/badge.svg)](https://github.com/chaunsin/go-libreoffice-convert/actions/workflows/ci.yml) [![coverage](https://codecov.io/gh/chaunsin/go-libreoffice-convert/branch/master/graph/badge.svg)](https://codecov.io/gh/chaunsin/go-libreoffice-convert) [![Go Version](https://img.shields.io/github/go-mod/go-version/chaunsin/go-libreoffice-convert)](https://github.com/chaunsin/go-libreoffice-convert/blob/master/go.mod) [![License](https://img.shields.io/github/license/chaunsin/go-libreoffice-convert)](https://github.com/chaunsin/go-libreoffice-convert/blob/master/LICENSE)

纯 Go 实现的 LibreOffice 文档转换 SDK 与命令行工具：通过 LibreOffice 原生 **UNO/URP** 二进制协议与常驻实例直接通信，把 DOCX、XLSX、PPTX 等常见办公文档转换为 PDF 及其他目标格式。

和调用 `soffice --convert-to` 的传统做法不同，本项目复用长连接完成所有转换，没有每次启动进程的冷启动开销，也不需要 CGO、Python-UNO 桥接或 Java 环境。

## 核心特性

- **两种运行模式**
  - **Standalone（默认）**：SDK 自动发现、启动并管理本机 LibreOffice 进程（独立配置目录 + 回环地址端口），`Close` 时自动回收。
  - **Remote**：连接独立部署的 LibreOffice 实例，支持直连、`pipe://` 本机管道或 SSH 隧道（可选经隧道传输文件）。
- **纯 Go，零 CGO**：`CGO_ENABLED=0`，Linux / macOS / Windows 的 amd64、arm64 均可原生构建；唯一直接依赖是 SSH 隧道使用的 `golang.org/x/crypto`。
- **自动能力探测**：连接时自动查询 LibreOffice 支持的 Filter 与文档格式，不依赖硬编码的版本分支。
- **生产级稳定性**：内置 Worker 连接池、健康检查、断线重连、多层超时、输出校验与流式背压控制。
- **多种调用方式**：单文件、并行批量、`io.Reader`/`io.Writer` 字节流，以及通道与迭代器形式的流式管道；支持文档密码和 PDF 页面范围、压缩质量等导出参数。

## 环境要求

| 项目 | 要求 |
| --- | --- |
| Go | 1.26 及以上 |
| LibreOffice | 已在 26.8.x、26.2.x 上完成回归验证，实测细节见[兼容性记录](docs/compatibility.md) |
| 平台 | Linux、macOS、Windows（amd64 / arm64） |
| 外部依赖 | 纯 Go（`CGO_ENABLED=0`），无运行时 C 库或外部解释器依赖 |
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

## 快速开始

默认的 **Standalone** 模式不需要手动启动 LibreOffice：只要本机已安装 LibreOffice（也可用 `LO_EXECUTABLE` 指定 `soffice` 路径），SDK 会自动拉起无头实例，并在关闭时自动清理。

```go
package main

import (
	"context"
	"log"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

func main() {
	// 默认即 Standalone 模式
	client, err := loconvert.New()
	if err != nil {
		log.Fatalf("初始化客户端失败: %v", err)
	}
	defer func() { _ = client.Close() }()

	res, err := client.Convert(context.Background(), &loconvert.Request{
		InputPath:    "input.docx",
		OutputPath:   "output.pdf",
		OutputFormat: "pdf",
	})
	if err != nil {
		log.Fatalf("转换失败: %v", err)
	}

	log.Printf("转换成功：%s（%d 字节）", res.OutputPath, res.Size)
}
```

运行前准备一个 `input.docx`（或替换成你自己的文件路径）即可。

如果希望连接已有实例而不是由 SDK 管理进程，请使用 **Remote** 模式，并预先启动一个无头实例：

```sh
soffice --headless --norestore --nodefault --nofirststartwizard \
  '-env:UserInstallation=file:///tmp/loctl-profile' \
  '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'
```

端口安全、独立 Profile 与生产部署约定见[部署契约](docs/deployment.md)。

## 命令行工具 loctl

`loctl` 与 SDK 同仓库发布，默认同样是 Standalone 模式；加上 `--remote --endpoint host:port` 可连接已有实例。

```sh
# 单文件转换
loctl convert --format pdf input.docx output.pdf

# 连接已有实例转换
loctl --remote --endpoint 127.0.0.1:2002 --timeout 90s convert --format pdf input.docx output.pdf

# 批量转换
loctl batch --format pdf --outdir ./out a.docx b.xlsx c.pptx

# 转换加密文档
loctl convert --format pdf --password 'secret' encrypted.docx out.pdf

# 批量转换并为各文件分别指定密码（空项表示无密码）
loctl batch --format pdf --passwords 'pass1,,pass3' a.odt plain.docx b.docx

# 查看实例支持的格式与 Filter
loctl filters

# 检查实例连通性与健康状态
loctl --remote --endpoint 127.0.0.1:2002 health

# 导出首页 PDF、提取文本、启动本机 HTTP 转换服务
loctl preview input.docx preview.pdf
loctl extract input.xlsx
loctl serve --listen 127.0.0.1:8080 --workers 2

# 查看版本信息
loctl --version
```

说明：

- 全局选项（`--remote`、`--endpoint`、`--timeout`、SSH 相关选项等）写在子命令之前；各子命令的完整参数可用 `loctl help <command>` 查看。
- `--endpoint` 接受 `host:port` 或 `pipe://NAME`，默认 `127.0.0.1:2002`，可用环境变量 `LO_ENDPOINT` 覆盖；`--timeout` 默认 90s。
- 通过 SSH 连接时，同时指定 `--remote --ssh-address HOST:22 --ssh-user USER --ssh-key FILE --ssh-known-hosts FILE`；跨主机且没有共享目录时再加 `--transfer-files`。
- 密码建议通过 `-P`/`--password-file` 从文件读取（文件权限须为 `0600`），避免留在命令行历史或进程列表中：`convert` 读取首行（支持 `LO_PASSWORD` 兜底），`batch` 按文件顺序逐行读取，`-` 表示从标准输入读取。密码只传给负责解密的 LibreOffice 进程（本地或经 `--remote`/SSH 配置的远端），不落盘、不写日志。
- `serve` 仅监听回环地址，单次请求输入输出各限 64 MiB；`--workers` 设置本地 LibreOffice 进程数（默认 1）。

退出码：

| 退出码 | 含义 |
| --- | --- |
| 0 | 成功 |
| 1 | 参数或配置错误 |
| 2 | 转换任务失败 |
| 3 | 批量任务部分失败 |
| 4 | 健康检查不健康（仅 `health` 子命令） |

## 进阶用法

- **加密文档**：把密码填到 `Request.Password`，解密在 LibreOffice 进程内完成，不会在磁盘留存，也不会出现在日志或错误信息中。
- **导出参数**：通过 `Request.FilterData` 传递过滤器级参数（如 PDF 页面范围、图片压缩质量），可用类型化的 `PDFExportOptions` 构建：

  ```go
  filterData := loconvert.PDFExportOptions{
      Quality: loconvert.Ptr(int32(90)),
  }.FilterData()
  ```

  `Request.LoadOptions` / `Request.StoreOptions` 用于传递更底层的加载与保存属性。
- **错误处理**：所有错误统一封装为 `*loconvert.Error`，保留完整的底层因果链，可按错误码判断类型：

  ```go
  if errors.Is(err, &loconvert.Error{Code: loconvert.ErrDocumentLoad}) { ... }
  ```
- **批量与流式**：`ConvertBatch` 并行处理一批请求；`ConvertStream` 接收 `<-chan *Request` 并返回 `<-chan *Result`（按提交顺序交付，最多同时缓冲 `MaxWorkers + Prefetch` 项）；`ConvertIter` 提供 `iter.Seq2` 迭代形式。字节流输入输出使用 `Request.SourceReader` / `Request.DestinationWriter`。

更多可直接运行的示例见 [examples/](examples/README.md)，涵盖流式管道、多密码批量、交互策略、能力探测、监控指标与 Worker 调优等 15 个场景（除 `standalone` 外，示例需要先按上文启动一个无头实例）：

```sh
go run ./examples scenes    # 查看全部场景
go run ./examples basic     # 运行基础转换
```

## 使用须知

- **文件可见性**：默认文件通道要求 LibreOffice 能访问源文件、暂存目录与输出目录。Remote 跨主机时可配置 `Remote.SharedPaths` 映射共享目录，或开启 `Remote.TransferFiles` 通过 SSH 隧道传输文件。
- **加密与损坏文档**：密码错误或文件损坏时，SDK 会直接返回加载错误，不会弹窗挂起进程。需要程序化应答交互（如由回调提供密码）时可注入 `InteractionHandler`，未注入时保持默认的无头处理行为。
- **重试**：`Config.Retry.MaxAttempts` 默认为 0。开启后，仅当路径型任务在首次派发前确认连接中断时，才会换一个空闲 Worker 重试，且所有尝试共享同一截止时间；遇到 `TaskUnknown` 时请先确认目标文件状态再决定是否重试。
- **Windows**：Standalone 子进程纳入 Job Object 管理，关闭时先请求 UNO 退出，超时后回收自有进程树；导出刷新数据后在同卷内替换目标文件。
- **远程 SSH**：经 SSH 隧道连接远端实例的行为已在 CI 中用真实 sshd 与 LibreOffice 覆盖（正常转换、host key 不匹配、认证失败、转发被拒），详见[兼容性记录](docs/compatibility.md)。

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

提交代码前请通过以下本地门禁：

```sh
# 安装仓库锁定的 golangci-lint 版本
make lint-install

# 完整质量门禁（配置校验、构建、golangci-lint 代码检查、含竞态检测的单元测试与覆盖率）
make check

# 六平台 CGO_ENABLED=0 交叉编译
make cross
```

需要运行依赖真实 LibreOffice 的集成测试时，用环境变量 `LO_TEST_ENDPOINT` 指向专用测试实例，详细说明见 [SDK 开发指南 · 测试](docs/sdk-guide.md#8-测试)。

## 许可证

本项目基于 [Apache-2.0](LICENSE) 许可发布。
