# examples — 各种场景的 SDK 使用示例

一个可直接运行的示例程序，按子命令切换场景，**只使用根包 `loconvert` 与 `transport` 的公共 API**（不 import 任何 `internal/` 包）。除 `standalone` 外，**示例不会启动 LibreOffice**，只连接已经运行的 headless URP 实例；`standalone` 演示根包 `loconvert` 的 Standalone 模式，会自行发现并启动本机 LibreOffice。不带参数运行 `go run ./examples` 会打印场景表。

## 前置条件

```sh
# 1. 为远程示例启动独立 Profile 和回环端口的 LibreOffice 实例
soffice --headless --norestore --nodefault --nofirststartwizard \
  '-env:UserInstallation=file:///tmp/lo-convert-profile' \
  '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'

# 2. 在仓库根目录运行（默认从 internal/engine/testdata 读取 sample.docx/xlsx/pptx）
go run ./examples basic
go run ./examples scenes      # 列出全部场景
```

转换产物写入系统临时目录（`lo-example-*`），不污染仓库；`basic`、`filter-data`、`interaction`、`standalone`、`remote` 等场景会打印输出文件路径，`passwords` 打印输出目录，其余场景打印结果摘要、状态或指标。

## 场景一览

| 场景 | 覆盖的 API / 概念 |
| --- | --- |
| `basic` | 最小完整流程：`New` → `Convert`（路径→PDF）→ `Close`，`Result` 的 FilterName/Size/阶段耗时 |
| `stream-io` | `SourceReader` + `DestinationWriter` 字节流输入输出；说明 LO 侧仍需 `file://` staging |
| `filter-data` | 按文档类型的个性化导出参数：`Request.FilterData`（`PageRange`/`Quality`/`ExportBookmarks`）编码为 `sequence<PropertyValue>`；根包另有类型化助手 `loconvert.PDFExportOptions` |
| `batch` | `ConvertBatch` 等长同序、单项失败落在 `Result.Err`（其中一个请求故意指向不存在的文件） |
| `pipeline` | `ConvertStream` 提交 20 个请求，慢消费时最多接收 `MaxWorkers + Prefetch` 个未交付项，生产者监听 `ctx.Done()` |
| `iter` | `ConvertIter`（`iter.Seq2`），消费 3 个后 `break` 取消剩余生产与在途任务（取消传播中止在途调用，出现 `CONNECTION` 日志属预期） |
| `capabilities` | `Runtime` / `Capabilities` / Filter 表 / `RefreshCapabilities`；BuildID/Platform 在 UNO 层无稳定远端来源时为空（PRD H8），可由 `Standalone.Metadata` 或 `Endpoint.Metadata` 回填（本场景未配置，输出为空） |
| `options` | 生产级配置（根包 `With*` 选项）：`WithLogger`、`WithTaskTimeout`、`WithHealthCheck`、`WithReconnectPolicy`、`WithLimits` 目录白名单与大小上限、缓冲/spill/配额、`WithTempDir`；非法值在 `New` 即拒绝 |
| `errors` | 错误分类：`*loconvert.Error` 的公共 `Code`/`Op` 与 `errors.Is(err, &loconvert.Error{Code: ...})`（不存在的源→`INVALID_CONFIG`、未知格式→`UNSUPPORTED_FORMAT`、已取消的 ctx→`CONVERSION_CANCELED`） |
| `metrics` | `Converter.Metrics()`：任务计数、spill、staged/buffered、背压等待、在册临时文件 |
| `passwords` | 多文件不同密码：`ConvertBatch` 每个 Request 独立 `Request.Password`，参数成对传入（普通文件用 `""` 占位）；密码不进日志/错误消息 |
| `interaction` | `Request.InteractionHandler` 接收 LibreOffice 回调，首次请求时提供密码，收到再次请求时中止 |
| `multiworker` | `Config.Remote.Endpoints` 每 endpoint 一个 Worker（`Pool.MaxWorkers`）；设置 `EXAMPLE_ENDPOINTS` 可跑真实并发 |
| `standalone` | 根包 `loconvert` Standalone 模式：`New` 自行启动/管理 LibreOffice，`Version`/`Convert`/`Close`（需本机安装 LO 或 `LO_EXECUTABLE`） |
| `remote` | 根包 `loconvert` Remote 模式：通过显式 `Transport`（演示用 TCP）连接已有实例，`HealthCheck`/`Convert`；真实部署改用 `Remote.SSH` |

## 环境变量

| 变量 | 默认 | 用途 |
| --- | --- | --- |
| `LO_ENDPOINT` / `EXAMPLE_ENDPOINT` | `127.0.0.1:2002` | URP endpoint（`LO_ENDPOINT` 优先） |
| `LO_EXECUTABLE` | 自动探测 `soffice` | 仅 `standalone` 场景使用，显式覆盖本机 LibreOffice 可执行文件路径 |
| `LO_PASSWORD` | 未设置 | `interaction` 场景必填，提供示例文档的打开密码 |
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

### 自定义交互策略

用 LibreOffice 保存一份启用了打开密码的测试 ODT 文档。启动前置条件中的 headless 实例，并在本次运行的环境中设置 `LO_PASSWORD`。

```sh
go run ./examples interaction /path/to/encrypted.odt
```

回调只打印事件类型和密码请求模式。收到 `PASSWORD_ENTER` 时，回调提供环境变量中的密码，验证通过后会打印导出的 PDF 路径。用错误的密码再次运行会收到 `PASSWORD_REENTER`，回调中止加载，命令以 `WRONG_PASSWORD` 报错。

## 相关文档

- [README](../README.md) — 项目概览与快速开始
- [SDK 开发指南](../docs/sdk-guide.md) — 完整 API、配置表与错误码
- [流式与缓冲策略](../docs/streaming.md) — 背压、配额与 `Metrics()`
- [部署契约](../docs/deployment.md) — Runtime 启动参数与责任划分
