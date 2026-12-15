# go-libreoffice-convert

纯 Go 实现的 LibreOffice 文档转换 SDK 与 CLI。通过 LibreOffice 原生 **UNO/URP** 二进制网络协议直接与实例通信，支持将 DOCX、XLSX、PPTX 等常见办公文档导出为 PDF 及其他目标格式。

不同于传统通过子进程频繁调用 `soffice --convert-to` 的方案，本项目基于协议层常驻长连接通信，无冷启动开销，且**无需 CGO、无需 Python-UNO 桥接、无需 Java 环境**。唯一直接 Go 模块依赖是用于 SSH 隧道的 `golang.org/x/crypto`，`golang.org/x/sys` 为间接依赖。

- **两种运行模式**：
  - **Standalone**：由 SDK 自动发现、启动并管理本机 LibreOffice 进程（使用独立配置目录与回环地址端口），随用随起、自动回收。
  - **Remote**：连接独立部署的 LibreOffice 服务实例（支持直连或通过 SSH 隧道转发）。
- **纯 Go 实现**：`CGO_ENABLED=0` 跨平台原生支持，无本地动态库绑定。
- **动态能力探测**：启动时自动与 LibreOffice 通信探测支持的 Filter 与文档类型映射，不依赖硬编码的版本分支；探测失败明确报错，不静默降级。
- **生产级生命周期管理**：内置 Worker 连接池、健康检查、连接恢复、多层超时保护、原子落盘校验与流式背压控制。
- **丰富的转换能力**：支持单文件转换、批量并行转换、IO 流式处理（`io.Reader`/`io.Writer`）与通道迭代器；支持按请求指定文档密码与导出参数（如 PDF 页面范围、压缩质量等）。

## 运行环境与兼容性

| 项目 | 要求与支持范围 |
| --- | --- |
| **Go 版本** | Go 1.26 及以上（CI 覆盖 1.26 与当前稳定版） |
| **LibreOffice** | 开发回归使用 **26.8.x + 26.2.x**。私有仓库首次发布 v1.0.0 前须完成正式版 **27.2.x + 26.8.x** 的全量验收。详见[兼容性记录](docs/compatibility.md) |
| **支持平台** | Linux、macOS、Windows，均提供 amd64 / arm64 纯 Go 构建。实际运行验证的系统和版本见[兼容性记录](docs/compatibility.md) |
| **外部依赖** | 纯 Go（`CGO_ENABLED=0`），无运行时 C 库或外部解释器依赖 |
| **开源协议** | Apache-2.0 |

## 运行模式与前置条件

默认文件通道要求 LibreOffice 能访问源文件、暂存目录和输出目录。共享存储的挂载点不同时可用 `Remote.SharedPaths` 映射目录。独立文件系统可启用 `Remote.TransferFiles`，通过 SSH 隧道传输文档。

- **Standalone 模式（默认）**：SDK 会自动探测本机安装的 `soffice` 可执行文件（亦可通过环境变量 `LO_EXECUTABLE` 或配置项指定），并在回环地址（`127.0.0.1`）上以独立的隔离 Profile 启动无头（Headless）进程。SDK `Close` 时会自动清理自身创建的进程，无需手动干预。
- **Remote 模式**：连接预先部署的 LibreOffice 实例。可通过自定义 Transport 或 SSH 隧道建立连接。手动启动受管实例的示例命令（使用独立 Profile 避免干扰桌面配置）：

```sh
soffice --headless --norestore --nodefault --nofirststartwizard \
  '-env:UserInstallation=file:///tmp/lo-convert-profile' \
  '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'
```

详细的端口安全建议、权限控制与生产部署约定请参考 [部署契约](docs/deployment.md)。

## 安装

### 作为 Go 依赖库

```sh
go get github.com/chaunsin/go-libreoffice-convert
```

### 安装命令行工具（CLI）

```sh
go install github.com/chaunsin/go-libreoffice-convert/cmd/lo-convert@latest
```

> CLI 与 SDK 代码同仓库管理，发布版本保持一致。

## SDK 快速上手

### 基础文件转换

```golang
package main

import (
	"context"
	"log"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

func main() {
	// 创建客户端（默认 Standalone 模式，自动拉起本机 LibreOffice 进程）
	client, err := loconvert.New(loconvert.WithConfig(loconvert.Config{
		Mode: loconvert.ModeStandalone,
	}))
	if err != nil {
		log.Fatalf("初始化客户端失败: %v", err)
	}
	defer func() { _ = client.Close() }()

	// 执行文档转换（默认只读加载源文档）
	res, err := client.Convert(context.Background(), &loconvert.Request{
		InputPath:    "input.docx",
		OutputPath:   "output.pdf",
		OutputFormat: "pdf",
	})
	if err != nil {
		log.Fatalf("文档转换失败: %v", err)
	}

	log.Printf("转换成功: %s -> %s (%d 字节)", res.InputPath, res.OutputPath, res.Size)
}
```

### 进阶功能与配置

- **密码保护文档**：在 `Request.Password` 中设置密码，密码将透传给 LibreOffice 进行内存解密，不会在磁盘留存或记录在日志中。
- **加载与导出参数定制**：通过 `Request.FilterData` 传递过滤器级导出参数（如 PDF 页面范围、图片压缩质量等，并提供类型化辅助构建器 `PDFExportOptions`），通过 `Request.LoadOptions` / `Request.StoreOptions` 传递开放式顶层 `MediaDescriptor` 属性（如 `FilterOptions`、`SelectionOnly`、`NoThumbnail`）；CLI 对应 `--filter-data` / `--load-options` / `--store-options`：
  ```go
  filterData := loconvert.PDFExportOptions{
      Quality: loconvert.Ptr(int32(90)),
  }.FilterData()
  ```
- **结构化错误分类**：错误统一封装为 `*loconvert.Error`，保留完整的底层调用因果链。按公开错误码匹配用 `errors.Is(err, &loconvert.Error{Code: loconvert.ErrDocumentLoad})`（`ErrorCode` 是字符串类型，须包装成 `*Error` 才能用于 `errors.Is`）。
- **批量与流式处理**：提供 `ConvertBatch`（并行批量转换）、`ConvertStream`（`<-chan *Request` → `<-chan *Result` 的流式管道，按序交付，最多同时保留 `MaxWorkers + Prefetch` 项）与 `ConvertIter`（按需迭代）；字节流通过 `Request.SourceReader` / `Request.DestinationWriter` 字段传入。

> **完整代码示例**：[examples/](examples/README.md) 提供了 15 个可直接运行的场景（包含流式管道、批量多密码、自定义交互策略、能力探测、监控指标与 Worker 调优等）：
> ```sh
> go run ./examples scenes      # 查看支持的所有示例场景
> go run ./examples basic       # 运行基础转换示例（需本地已启动 LibreOffice）
> ```

## CLI 命令行工具

通过 `lo-convert` 命令行工具可以直接在终端或脚本中执行文档转换及服务探测。

### 常用命令

```sh
# 单文件转换
lo-convert --remote --endpoint 127.0.0.1:2002 --timeout 90s convert --format pdf input.docx output.pdf

# 批量转换指定目录中的多个文件
lo-convert --remote --endpoint 127.0.0.1:2002 batch --format pdf --outdir ./out a.docx b.xlsx c.pptx

# 单文件带密码解密转换
lo-convert convert --format pdf --password 'secret' encrypted.docx out.pdf

# 批量转换时为各文件分别指定密码（按文件顺序对应，空项表示未加密）
lo-convert batch --format pdf --passwords 'pass1,,pass3' a.odt plain.docx b.docx

# 查看目标 LibreOffice 实例支持的格式与 Filter 表
lo-convert --remote --endpoint 127.0.0.1:2002 filters

# 检查服务实例连通性与健康状态
lo-convert --remote --endpoint 127.0.0.1:2002 health

# 导出第一页 PDF、提取文本和启动本机 HTTP 服务
lo-convert preview input.docx preview.pdf
lo-convert extract input.xlsx
lo-convert serve --listen 127.0.0.1:8080 --workers 2

# 打印 CLI 构建版本信息
lo-convert --version
```

### 参数与行为说明

- `--remote` 连接已运行的 LibreOffice，`--endpoint` 接受 `host:port` 或 `pipe://NAME`，默认 `127.0.0.1:2002`，可由 `LO_ENDPOINT` 覆盖。`--timeout` 默认 90s。全局选项放在子命令之前。
- 通过 SSH 连接时，同时指定 `--remote --ssh-address HOST:22 --ssh-user USER --ssh-key FILE --ssh-known-hosts FILE`，再按需加 `--transfer-files`。`pipe://NAME` 指向本机，CLI 会拒绝同时指定 SSH 网关。
- `convert`、`preview` 和 `extract` 都支持 `~/` 和 `--` 后的文件名。`convert` 与 `preview` 会在启动 LibreOffice 前拒绝输入和输出指向同一文件的请求。
- `serve --workers N` 设置本地 LibreOffice 进程数，默认 1。Remote 模式按端点数量确定并发度。服务仅监听回环 IP，输入和输出各限 64 MiB。详见[部署契约](docs/deployment.md)。
- **密码安全**：当密码包含特殊字符或不希望出现在命令行历史中时，可使用 `-P`/`--password-file` 从文件读取密码：`convert` 仅读取文件首行（支持环境变量 `LO_PASSWORD` 兜底），`batch` 按 `FILE` 顺序逐行读取（每行对应一个文件，空行表示无密码）。文件权限须为 `0600`（group/other 位非零即报错退出，`-` 读 stdin 不适用）；密码仅作为属性直接传给同机 LibreOffice，SDK 不在本地解密、不落盘、不打印日志。
- **退出状态码**：
  - `0`：成功
  - `1`：参数或配置错误
  - `2`：转换任务失败
  - `3`：批量任务部分失败
  - `4`：健康检查不健康（仅 `health` 子命令）

## 使用须知与技术边界

- **数据通道**：默认文件通道带暂存配额。显式 `Request.DirectStream` 使用 UNO 流回调。Remote 支持共享目录映射，也可经 SSH 传输输入和输出，LibreOffice 过滤器的内部临时空间由部署管理。
- **加密与损坏文档识别**：解密完全在 LibreOffice 进程内执行，若密码错误或文件损坏，SDK 会快速返回加载错误，不会弹出 GUI 交互窗口挂起进程。M6 起支持注入 `InteractionHandler` 策略，由 LO 通过 UNO 反向回调程序化应答密码请求，并可精确区分 `WRONG_PASSWORD`；损坏的旧版 `.doc` 不再因 OLE2 magic 被误判为加密。未注入策略时保持默认无头兜底行为（有界容器兜底探测）。
- `Config.Retry.MaxAttempts` 默认为 0。开启后，路径型任务在首次派发前确认连接中断时，可换另一个空闲 Worker 重试。所有尝试共享原截止时间。遇到 `TaskUnknown` 时先核查目标文件，再决定后续操作。
- **Windows 生命周期**：Standalone 将子进程纳入 Job Object。关闭时请求 UNO 退出，超时后回收自管进程树。导出刷新文件数据后执行同卷替换。Windows 的目录项持久性由文件系统决定。
- **Remote SSH 端到端**：`ssh-e2e` CI 阻断作业（真实 sshd + 真实 LibreOffice）覆盖正常转换、host key 不匹配、认证失败与转发被拒四类路径（run `48779221869`），并在验证分支 run `48945540796`（2026-12-12，commit `8e7aec1`，七作业通过）的独立挂载命名空间中隐藏 SDK 输入路径后，仍通过实际 SSH 隧道完成输入/输出传输。本机未实测（本地非 root 无法完成 sshd 沙箱初始化）；隧道层本身另有 `transport/ssh_test.go` 的进程内服务端单测覆盖。详见[兼容性记录 §7](docs/compatibility.md#7-首发扩展范围本机验证2026-12-12)。

## 文档索引

| 分类 | 核心文档 | 内容说明 |
| --- | --- | --- |
| **使用指南** | [SDK 开发指南](docs/sdk-guide.md) | 完整 API 说明、配置项列表、错误码规范与流式接口细节 |
| | [可运行示例集](examples/README.md) | 涵盖单文件、流式、批量、监控、密码与交互策略等 15 个场景 |
| | [流式与缓冲策略](docs/streaming.md) | 数据流动路径、临时文件配额、背压机制与性能配置建议 |
| **部署与运维** | [部署契约](docs/deployment.md) | 实例启动参数、隔离 Profile 配置、端口安全与环境约定 |
| | [版本兼容性说明](docs/compatibility.md) | 版本测试矩阵、长稳测试验证结果与环境要求 |
| | [M4 资源上界基准报告](docs/reports/m4-bench-report.md) | 磁盘/内存/流式/配额压力四形态的 staging 峰值、spill 与背压等待资源上界（AC-030）；最新复测见[兼容性记录 §3](docs/compatibility.md#3-资源上界基准ac-030) 与 [§8](docs/compatibility.md#8-并发与资源复测2026-12-13) |
| | [纯 Go 验证报告](docs/reports/ac-012-purego.md) | 跨平台 `CGO_ENABLED=0` 编译与纯 Go 约束记录 |
| | [M6 交互处理器报告](docs/reports/m6-interaction-report.md) | URP 双向回调实测、CFB 兜底基准与密码误判修复 |
| | [M6 跨项目调研](docs/reports/m6-interaction-research.md) | 上游转换工具的密码处理与 M6 选型依据 |
| **需求与规格** | [PRD-002 交互处理器](docs/prd/prd-002-interaction-handler.md) | 双向交互能力需求、AC-031~040 与文档同步清单 |
| | [SPEC-005 M6 实施规格](docs/spec/spec-005-m6-interaction-handler.md) | M6a/M6b/M6c 分阶段设计、协议门禁与验收口径 |
| **架构与协议** | [系统架构设计](docs/architecture.md) | 分层包设计、转换生命周期、Worker 状态机与错误流转 |
| | [URP 协议与类型系统](docs/protocol.md) | UNO/URP 二进制握手、数据编解码与类型映射实现 |
| | [技术设计基准](docs/design.md) | 项目统一技术方案设计与实现映射 |
| | [架构与代码审查报告（2026-11-21）](docs/reports/architecture-review-2026-11-21.md) | 分层/API/并发/安全/性能审查结论与逐条复核明细 |
| **开发与维护** | [贡献指南](.github/CONTRIBUTING.md) | 本地开发流程、Issue/PR 提交规范与质量门禁 |
| | [发布流程](docs/release.md) | 语义化版本规则与持续集成构建产物 |

## 本地开发与质量门禁

本项目要求严格的代码质量保证，在提交代码前请通过本地门禁验证：

```sh
# 运行完整质量门禁（配置校验、构建、静态分析、单元测试、数据竞争检测、覆盖率门禁与代码检查）
make check

# 验证六平台 CGO_ENABLED=0 交叉编译
make cross
```

如需运行集成测试，请通过环境变量 `LO_TEST_ENDPOINT` 指向专用的测试实例。详细说明请参考 [SDK 开发指南 - 测试部分](docs/sdk-guide.md#8-测试)。

## 许可证

本项目采用 [Apache-2.0](LICENSE) 许可证发布。
