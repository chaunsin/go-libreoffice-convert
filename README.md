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
| **LibreOffice** | 推荐 **26.8.x**（2026-12-11 于最终 HEAD 在本机 macOS arm64 复测：FR-16 六步矩阵、非破坏性集成、1000 次长稳、三通道基准与故障套件全部通过；A17「首尾段均值差 ≤15%」未达标，见兼容性说明）；**26.2.7.2** 作为兼容下限已通过 CI 版本矩阵与非破坏性集成验证，并于 2026-12-11 在本机补跑 1000 次长稳、三通道基准与两个破坏性用例（全部 PASS，上游已于 2026-11-30 EOL）。本轮新增的 26.2.7.2 破坏性用例与稳定性/基准小值冒烟为 CI 阻断 step，已在 run `48779221869` 全绿，详见 [兼容性说明](docs/compatibility.md) |
| **支持平台** | Linux (amd64 / arm64)、macOS (amd64 / arm64)；Windows 支持静态交叉编译，并通过 `windows-smoke` 真机冒烟 CI 阻断作业（run `48779221869` 全绿）。Windows 已知限制见「使用须知与技术边界」 |
| **外部依赖** | 纯 Go（`CGO_ENABLED=0`），无运行时 C 库或外部解释器依赖 |
| **开源协议** | Apache-2.0 |

## 运行模式与前置条件

LibreOffice 本身通过文件系统路径（`file://`）加载和保存文档，因此 **LibreOffice 进程需要与运行转换代码的机器共享文件系统访问**。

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

```go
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
- **批量与流式处理**：提供 `ConvertBatch`（并行批量转换）、`ConvertStream`（`<-chan *Request` → `<-chan *Result` 的流式管道，逐项流控）与 `ConvertIter`（按需迭代）；字节流通过 `Request.SourceReader` / `Request.DestinationWriter` 字段传入。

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

# 打印 CLI 构建版本信息
lo-convert --version
```

### 参数与行为说明

- **全局选项**：`--remote` 连接已运行的 LibreOffice（默认自行发现并启动本地实例）；`--endpoint host:port`（默认 `127.0.0.1:2002`，也可用环境变量 `LO_ENDPOINT` 覆盖）仅在 `--remote` 下生效；`--timeout`（默认 90s）。以上选项需置于子命令之前。
- **密码安全**：当密码包含特殊字符或不希望出现在命令行历史中时，可使用 `-P`/`--password-file` 从文件读取密码：`convert` 仅读取文件首行（支持环境变量 `LO_PASSWORD` 兜底），`batch` 按 `FILE` 顺序逐行读取（每行对应一个文件，空行表示无密码）。文件权限须为 `0600`（group/other 位非零即报错退出，`-` 读 stdin 不适用）；密码仅作为属性直接传给同机 LibreOffice，SDK 不在本地解密、不落盘、不打印日志。
- **退出状态码**：
  - `0`：成功
  - `1`：参数或配置错误
  - `2`：转换任务失败
  - `3`：批量任务部分失败
  - `4`：健康检查不健康（仅 `health` 子命令）

## 使用须知与技术边界

- **输入输出与磁盘缓冲**：虽然 SDK 向上提供了基于 `io.Reader` / `io.Writer` 的流式接口，但在与 LibreOffice 交互层，LibreOffice 引擎本身依赖文件系统路径（`file://`）。SDK 会在受控的临时目录中自动处理落盘缓冲与事后原子清理，无需业务层手动维护中间文件。
- **加密与损坏文档识别**：解密完全在 LibreOffice 进程内执行，若密码错误或文件损坏，SDK 会快速返回加载错误，不会弹出 GUI 交互窗口挂起进程。M6 起支持注入 `InteractionHandler` 策略，由 LO 通过 UNO 反向回调程序化应答密码请求，并可精确区分 `WRONG_PASSWORD`；损坏的旧版 `.doc` 不再因 OLE2 magic 被误判为加密。未注入策略时行为与 v1.0 一致（有界容器兜底探测）。
- **超时与连接管理**：若转换任务超时，SDK 将主动中断并剔除对应的 Worker 连接，防止异常进程挂起。业务层可根据错误码按需实现上层重试逻辑；但 `Result.Status` 为 `TaskUnknown`（导出派发点之后效果无法确认）的任务**不应盲目重试**，应先检查目标路径。
- **Windows 平台边界（已知限制，非缺陷）**：Standalone 模式在 Windows 上以 `Kill` 结束进程（无优雅关闭语义），且不回收进程树——`soffice.exe` 派生的 `soffice.bin` 可能在 `Close()` 后残留，需由部署侧清理；`syncDir` 在 Windows 上降级为仅 payload 落盘（无目录项 fsync）。真机冒烟由 `windows-smoke` CI 阻断作业覆盖，已在 run `48779221869` 通过，详见 [兼容性说明](docs/compatibility.md)。
- **Remote SSH 端到端**：仓库新增 `ssh-e2e` CI 阻断作业（真实 sshd + 真实 LibreOffice，覆盖正常转换、host key 不匹配、认证失败与转发被拒四类路径）。本机未实测（本地非 root 无法完成 sshd 沙箱初始化），但已在 `ssh-e2e` CI 阻断作业 run `48779221869` 通过四个子路径；隧道层本身另有 `transport/ssh_test.go` 的进程内服务端单测覆盖。

## 文档索引

| 分类 | 核心文档 | 内容说明 |
| --- | --- | --- |
| **使用指南** | [SDK 开发指南](docs/sdk-guide.md) | 完整 API 说明、配置项列表、错误码规范与流式接口细节 |
| | [可运行示例集](examples/README.md) | 涵盖单文件、流式、批量、监控、密码与交互策略等 15 个场景 |
| | [流式与缓冲策略](docs/streaming.md) | 数据流动路径、临时文件配额、背压机制与性能配置建议 |
| **部署与运维** | [部署契约](docs/deployment.md) | 实例启动参数、隔离 Profile 配置、端口安全与环境约定 |
| | [版本兼容性说明](docs/compatibility.md) | 版本测试矩阵、长稳测试验证结果与环境要求 |
| | [性能基准报告](docs/reports/m4-bench-report.md) | 并发转换吞吐量、延迟表现与基准测试数据 |
| | [纯 Go 验证报告](docs/reports/ac-012-purego.md) | 跨平台静态编译与依赖纯净度验证 |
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

# 验证六平台静态交叉编译与纯 Go 规范检查
make cross
```

如需运行集成测试，请通过环境变量 `LO_TEST_ENDPOINT` 指向专用的测试实例。详细说明请参考 [SDK 开发指南 - 测试部分](docs/sdk-guide.md#测试)。

## 许可证

本项目采用 [Apache-2.0](LICENSE) 许可证发布。
