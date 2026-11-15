# examples — 各种场景的 SDK 使用示例

一个可直接运行的示例程序，按子命令切换场景。除 `standalone` 外，**示例不会启动 LibreOffice**，只连接已经运行的 headless URP 实例；`standalone` 演示根包 `loconvert` 的 Standalone 模式，会自行发现并启动本机 LibreOffice。

## 前置条件

```sh
# 1. 独立 Profile + loopback 端口启动 LibreOffice（SDK 不会替你启动）
soffice --headless --norestore --nodefault --nofirststartwizard \
  '-env:UserInstallation=file:///tmp/lo-convert-profile' \
  '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'

# 2. 在仓库根目录运行（默认从 converter/testdata 读取 sample.docx/xlsx/pptx）
go run ./examples basic
go run ./examples scenes      # 列出全部场景
```

转换产物写入系统临时目录（`lo-example-*`），打印路径，不污染仓库。

## 场景一览

| 场景 | 覆盖的 API / 概念 |
| --- | --- |
| `basic` | 最小完整流程：`New` → `Convert`（路径→PDF）→ `Close`，`Result` 的 FilterName/Size/阶段耗时 |
| `stream-io` | `SourceReader` + `DestinationWriter` 字节流输入输出；说明 LO 侧仍需 `file://` staging |
| `filter-data` | 按文档类型的个性化导出参数：`Request.FilterData`（`PageRange`/`Quality`/`ExportBookmarks`）编码为 `sequence<PropertyValue>`；根包另有类型化助手 `loconvert.PDFExportOptions` |
| `batch` | `ConvertBatch` 等长同序、单项失败落在 `Result.Err`（其中一个请求故意指向不存在的文件） |
| `pipeline` | `ConvertStream` 提交 20 个请求 + 慢消费，演示逐项产出与背压；注释说明 `ctx` 取消行为 |
| `iter` | `ConvertIter`（`iter.Seq2`），消费 3 个后 `break` 取消剩余生产（取消后在途任务按各自期限收敛，出现 `CONNECTION` 日志属预期） |
| `capabilities` | `Runtime` / `Capabilities` / Filter 表 / `RefreshCapabilities`，BuildID 恒空的原因 |
| `options` | 生产级配置：logger、超时、健康检查、重连策略、目录白名单、大小上限、缓冲/spill/配额、`TempDir` |
| `errors` | 错误分类：`*engine.Error` 的 `Code`/`Op` 与 `errors.Is` 哨兵（不存在的源、未知格式、已取消的 ctx） |
| `metrics` | `Converter.Metrics()`：任务计数、spill、staged/buffered、背压等待、在册临时文件 |
| `passwords` | 多文件不同密码：`ConvertBatch` 每个 Request 独立 `Password`，参数成对传入（普通文件用 `""` 占位） |
| `multiworker` | `WithEndpoints` 每 endpoint 一个 Worker；设置 `EXAMPLE_ENDPOINTS` 可跑真实并发 |
| `standalone` | 根包 `loconvert` Standalone 模式：`New` 自行启动/管理 LibreOffice，`Version`/`Convert`/`Close`（需本机安装 LO 或 `LO_EXECUTABLE`） |
| `remote` | 根包 `loconvert` Remote 模式：通过显式 `Transport`（演示用 TCP）连接已有实例，`HealthCheck`/`Convert`；真实部署改用 `Remote.SSH` |

## 环境变量

| 变量 | 默认 | 用途 |
| --- | --- | --- |
| `LO_ENDPOINT` / `EXAMPLE_ENDPOINT` | `127.0.0.1:2002` | URP endpoint（`LO_ENDPOINT` 优先） |
| `EXAMPLE_FIXTURE_DIR` | `internal/engine/testdata`（自动兼容包目录内运行） | 从仓库外运行时指定素材目录 |
| `EXAMPLE_ENDPOINTS` | 未设置（退化为单 endpoint 并明确提示） | `multiworker` 场景的逗号分隔 endpoint 列表 |

也可直接把源文件路径作为参数传入，例如 `go run ./examples batch /path/a.docx /path/b.xlsx`（参数作为**源**，`batch` 会为每个源生成 PDF，并额外附加一个故意失败项）。

> `batch /path/a.docx` 只转换该文件 + 一个故意失败项；`basic /path/a.docx` 用指定文件做单任务转换。

## 运行示例

```sh
go run ./examples basic
go run ./examples stream-io ./internal/engine/testdata/sample.docx
go run ./examples pipeline
go run ./examples errors
go run ./examples passwords enc-a.odt alpha enc-b.docx beta plain.docx ""
EXAMPLE_ENDPOINTS=127.0.0.1:2002,127.0.0.1:2003 go run ./examples multiworker
```

## 相关文档

- [README](../README.md) — 项目概览与快速开始
- [SDK 开发指南](../docs/sdk-guide.md) — 完整 API、配置表与错误码
- [流式与缓冲策略](../docs/streaming.md) — 背压、配额与 `Metrics()`
- [部署契约](../docs/deployment.md) — Runtime 启动参数与责任划分
