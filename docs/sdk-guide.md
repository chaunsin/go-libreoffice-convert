# SDK 开发指南

> 适用 v1.0；公共 API 形状以根包 `loconvert`（仓库根目录 `*.go`）源码为准，转换引擎在 `internal/engine`。入门示例见 [README](../README.md)，结构与协议见 [架构](architecture.md) / [URP 协议](protocol.md)。

## 1. 创建与关闭

公共 SDK 是根包 `loconvert`（`import loconvert "github.com/chaunsin/go-libreoffice-convert"`）。`New` 校验配置 → 启动所选 Runtime → 经 Runtime 的 Transport 连接引擎 → 捕获 LibreOffice 版本与首次能力快照（探测失败**明确报错**，AC-023）。`Close` 幂等：Standalone 只关闭自有进程，Remote 只关闭连接。

```go
// Standalone：SDK 发现/启动/管理本机 LibreOffice（仅 loopback、仅自有进程）
c, err := loconvert.New(loconvert.WithConfig(loconvert.Config{
    Mode: loconvert.ModeStandalone,
    Standalone: loconvert.StandaloneConfig{
        WorkerCount: 2,
        // Executable 留空时自动探测 soffice，可用 LO_EXECUTABLE 覆盖
    },
    Pool:    loconvert.PoolConfig{MaxWorkers: 2, QueueSize: 64},
    Timeout: loconvert.TimeoutConfig{TaskTimeout: 90 * time.Second},
}))
if err != nil { /* 配置/启动/连接/能力探测失败 */ }
defer func() { _ = c.Close() }()
```

```go
// Remote：经 SSH 隧道连接部署侧单独启动的 LibreOffice
c, err := loconvert.New(loconvert.WithConfig(loconvert.Config{
    Mode: loconvert.ModeRemote,
    Remote: loconvert.RemoteConfig{
        Endpoints: []loconvert.Endpoint{{ID: "lo-1", Network: "tcp", Address: "127.0.0.1:2002"}},
        SSH: transport.SSHConfig{
            Address: "bastion.example.com:22", User: "convert",
            PrivateKeyPath: "/home/convert/.ssh/id_ed25519",
            KnownHostsPath: "/home/convert/.ssh/known_hosts",
        },
    },
}))
```

`Mode` 只有 `ModeStandalone` / `ModeRemote`。Remote 的 SSH 与自定义 `Transport` 互斥；没有安全 Transport 时 `New` 拒绝降级为明文 TCP。`Endpoint.Address` 是 **SSH 服务器可达**的地址，不是 Go 客户端的公网地址。

## 2. 配置（根包 `options.go`）

`Config` 字段（用 `WithConfig` 整体设置，或 `WithLogger` 注入日志）：

| 字段 | 说明 |
| --- | --- |
| `Mode` | `ModeStandalone` / `ModeRemote` |
| `Standalone` | `StandaloneConfig`：`Executable`/`WorkerCount`/`RuntimeDir`/`ProfileDir`/`StartupTimeout`/`ShutdownTimeout`/`RestartLimit`/`RestartBackoff` |
| `Remote` | `RemoteConfig`：`Endpoints`/`SSH`/`Transport`/`ConnectTimeout` |
| `Pool` | `PoolConfig`：`MaxWorkers`/`QueueSize`/`MaxTasksPerWorker`/`MaxWorkerLifetime` |
| `Timeout` | `TimeoutConfig`：`TaskTimeout`（每任务上限，与调用方 `ctx` 取最严格） |

`StandaloneConfig.RestartLimit`（≤0 默认 3）/`RestartBackoff`（≤0 默认 1s）约束 worker 进程意外退出后的重启；重启复用同一 loopback 端口，引擎重连重建 UNO 会话（design.md §6.1/§18.4）。`PoolConfig.QueueSize` 必须为正，池从不无界排队；`MaxTasksPerWorker`/`MaxWorkerLifetime` 为可选回收阈值（design.md §19），0 关闭。

> 引擎级调优（目录白名单、大小上限、staging 缓冲/spill/配额、健康检查节奏、重连退避、`Metrics`）位于 `internal/engine`，由 Runtime 与引擎默认值管理，**不在根包公共 API 暴露**。需要这些开关的内部调用方直接使用 `internal/engine.Option`。

## 3. Request / Result

`Request`（design.md §8.6，v1.0 为本地路径转换）：

| 字段 | 说明 |
| --- | --- |
| `InputPath` / `OutputPath` | 必填：源/目标本地路径（LO 经 `file://` 读写，须同主机共享文件系统） |
| `InputFormat` | 仅信息性；引擎自动探测输入类型 |
| `OutputFormat` | 目标格式，`.PDF` / ` PDF ` / `pdf` 等价；只参与能力表匹配 |
| `Options` | 可选每任务设置（见下） |
| `FilterData` | 按文档类型的导出参数 `map[string]any`（编码为 `sequence<PropertyValue>`） |
| `LoadOptions` | 可选加载属性 `map[string]any`（`Hidden`/`MacroExecutionMode`/`UpdateDocMode` 由引擎固定，不可覆盖） |

`Options` 支持的键（未知键或类型不符在 `Convert` 拒绝，`INVALID_CONFIG`）：

| 键 | 类型 | 说明 |
| --- | --- | --- |
| `"password"` | `string` | 加密文档密码，作为 `MediaDescriptor.Password` 传给 LO；**解密在 LO 进程内完成**，SDK 不接触明文/密钥、不落盘/缓存/记录日志 |
| `"filter"` | `string` | 显式内部 FilterName（优先级最高，覆盖格式匹配） |
| `"readOnly"` | `bool` | 只读加载，建议 true 避免 LO 生成锁文件 |
| `"overwrite"` | `bool` | 替换已存在目标 |
| `"timeout"` | `time.Duration` | 每任务期限（L2） |

`Result`：`InputPath/OutputPath/InputFormat/OutputFormat`、`Size`、`Duration`、`WorkerID`、`LibreOfficeVersion`、`Err`（批量/流式/迭代器的单项失败，nil 即成功）。`Convert` 同时把失败作为第二个返回值。

### 3.1 按文档类型的个性化参数

LibreOffice 不同过滤器接受不同导出/加载参数。SDK 采用**动态 map 底座 + 类型化助手**（不用泛型）：

- `Request.FilterData`：name→value，Go 值类型选择 UNO 类型（`string`→string、`int32`/`int`→long、`int64`→hyper、`bool`→boolean、`float32`→float、`float64`→double 等），必须与过滤器声明一致；nil 保持过滤器默认。
- `Request.LoadOptions`：加载阶段的 `MediaDescriptor` 属性。
- `loconvert.PDFExportOptions`：常见 PDF 导出的类型化、可选字段助手，只渲染非 nil 字段：

```go
req := &loconvert.Request{
    InputPath: "report.docx", OutputPath: "report.pdf", OutputFormat: "pdf",
    FilterData: loconvert.PDFExportOptions{
        PageRange:       loconvert.Ptr("1-3"),
        Quality:         loconvert.Ptr(int32(90)),
        ExportBookmarks: loconvert.Ptr(true),
    }.FilterData(),
}
```

`PDFExportOptions` 覆盖 `PageRange`/`Quality`/`MaxImageResolution`/`ExportBookmarks`/`ExportNotesPages`/`UseTaggedPDF`/`ExportFormFields`/`PDFUACompliance`/`ReduceImageResolution`/`SinglePageSheets`/`IsSkipEmptyPages`/`ExportPlaceholders`（依据 `filter/source/pdf/pdfexport.cxx`，references commit `34554daa75201720d66f503661ab6a6ea558eb73`）。其它过滤器直接设 `FilterData`。CLI 对应 `--filter-data JSON` / `--load-options JSON`（JSON 数字按范围映射为 long/hyper/double）。

## 4. API 一览

| 方法 | 语义 |
| --- | --- |
| `Convert(ctx, *Request) (*Result, error)` | 单任务完整生命周期 |
| `ConvertBatch(ctx, []*Request) ([]*Result, error)` | 等长同序，单项失败在 `Result.Err`；整体 `error` 仅表整体不可用（全部 `SDK_CLOSED`/`WORKER_UNHEALTHY`） |
| `ConvertStream(ctx, <-chan *Request) <-chan *Result` | 逐项产出、同序、背压、`ctx` 取消可终止；关闭输入 channel 结束流 |
| `ConvertIter(ctx, func(yield func(*Request) bool)) iter.Seq2[*Result, error]` | 迭代器形式，break 即取消生产 |
| `HealthCheck(ctx) error` | 是否有健康 Worker 可达 |
| `Version() VersionInfo` | 连接时捕获的 LibreOffice 版本 |
| `Capabilities(ctx) (*Capabilities, error)` | 不可变能力快照视图（含 Filter 表） |
| `Close() error` | 幂等关闭引擎与 Runtime |

批量示例：

```go
results, err := c.ConvertBatch(ctx, []*loconvert.Request{
    {InputPath: "a.docx", OutputPath: "a.pdf", OutputFormat: "pdf"},
    {InputPath: "b.xlsx", OutputPath: "b.pdf", OutputFormat: "pdf"},
})
if err != nil { /* 整体不可用 */ }
for _, r := range results {
    if r.Err != nil { /* 单项失败，不影响其他项 */ }
}
```

流式（`ConvertStream`）：生产端通过 channel 逐项提交，消费端放慢即自动背压；`ctx` 取消停止派发。`ConvertIter` 是其 `iter.Seq2` 形式，`break` 取消剩余生产并释放 Worker/临时文件。

**加密文档 / 多文件不同密码**：官方 `MediaDescriptor.idl:317-328` 的 `Password` 同时用于加载与存储，26.8.3.1 实测 ODF（zip + manifest `encryption-data`）与 OOXML（OLE2 加密包）都能用正确密码直接加载。SDK **不做应用层解密**（避免第三方加密库、破坏纯 Go 约束，也不产生临时明文文件）。每个 Request 经 `Options["password"]` 独立携带密码，批量/流式天然支持混合明文/不同密码：

```go
results, err := c.ConvertBatch(ctx, []*loconvert.Request{
    {InputPath: "a.odt", OutputPath: "a.pdf", OutputFormat: "pdf", Options: map[string]any{"password": "alpha"}},
    {InputPath: "b.docx", OutputPath: "b.pdf", OutputFormat: "pdf", Options: map[string]any{"password": "beta"}},
    {InputPath: "plain.docx", OutputPath: "plain.pdf", OutputFormat: "pdf"},
})
// 单项密码错误 → 该项 Result.Err 为 DOCUMENT_LOAD_FAILED，其余正常完成
```

CLI 对应 `convert --password P` 与 `batch --passwords 'alpha,,beta'` / `--password-file F`（按 FILE 顺序一一对应，详见 [README](../README.md)）。完整实测矩阵见 [决策文档](decisions-and-open-questions.md)（§6.10）。

## 5. 错误码

每个失败都是 `*loconvert.Error{Code, Op, WorkerID, Message, Cause}`，`Cause` 保留完整错误链供 `errors.Is`/`errors.As` 遍历。按类别匹配用 `errors.Is(err, &loconvert.Error{Code: loconvert.ErrXxx})`；`Code` 字符串是稳定契约（design.md §13，日志/CLI/测试都按它匹配）。

| Code | 常量 | 典型原因 |
| --- | --- | --- |
| `INVALID_CONFIG` | `ErrInvalidConfig` | 配置/路径/Options 键值拒绝 |
| `LO_NOT_FOUND` | `ErrLibreOfficeNotFound` | Standalone 探测不到 soffice |
| `PROCESS_START_FAILED` | `ErrProcessStart` | Standalone 启动失败 |
| `PROCESS_EXITED` | `ErrProcessExit` | 自有进程意外退出 |
| `TRANSPORT_DIAL_FAILED` | `ErrTransportDial` | TCP 拨号失败 |
| `SSH_AUTH_FAILED` | `ErrSSHAuthentication` | SSH 公钥认证失败 |
| `SSH_HOST_KEY_INVALID` | `ErrSSHHostKey` | Host Key 校验失败 |
| `SSH_FORWARD_FAILED` | `ErrSSHForward` | SSH 端口转发被拒 |
| `UNO_CONNECT_FAILED` | `ErrUNOConnect` | UNO 握手/连接失败 |
| `UNO_PROTOCOL_ERROR` | `ErrUNOProtocol` | URP/UNO 解码或未知类型 |
| `QUEUE_FULL` | `ErrQueueFull` | 有界队列已满 |
| `CONVERSION_TIMEOUT` | `ErrTimeout` | `ctx`/`Options["timeout"]`/`TaskTimeout` 任一到期 |
| `CONVERSION_CANCELED` | `ErrCanceled` | `ctx` 取消 |
| `UNSUPPORTED_FORMAT` | `ErrUnsupportedFormat` | Format 无匹配 EXPORT Filter / FilterName 不存在 / 歧义 |
| `DOCUMENT_LOAD_FAILED` | `ErrDocumentLoad` | 加载失败、加密文档缺密码或密码错误、损坏文档 |
| `DOCUMENT_EXPORT_FAILED` | `ErrDocumentExport` | 导出/落盘失败 |
| `OUTPUT_INVALID` | `ErrOutputInvalid` | 输出签名校验失败 |
| `WORKER_UNHEALTHY` | `ErrWorkerUnhealthy` | 无可用 Worker / 重连耗尽 / 清理失败 |
| `EXECUTION_UNKNOWN` | `ErrExecutionUnknown` | 执行结果不确定，**不盲目重试** |
| `SDK_CLOSED` | `ErrClosed` | `Close()` 后调用 |

引擎内部 `internal/engine.Error{Op, Code, Source, Err}` 用 13 个哨兵细分（`ENCRYPTED_DOCUMENT`/`IO`/`CONNECTION` 等），根包按固定优先级映射为上表 20 个公共码；`Op` 标识失败阶段（`stage/acquire/load/filter/export/close/validate/finalize/cleanup/reconnect/capabilities`）。映射实现见根包 `errors.go`。

## 6. 超时（A9）

有效任务期限 = **调用方 `ctx` 剩余期限、`Options["timeout"]`(L2)、`Timeout.TaskTimeout`(L3) 三者中最严格者**。超时任务一律摘除 Worker、不默认重试；摘除后由健康检查仲裁是否回池。密码/格式/IO/输出校验等请求级失败**立即回池保持可复用**（FR-08），不会让批量中的下一个任务等待健康检查周期。

## 7. 安全限制（FR-12 / AC-018）

- 引擎默认私有临时目录 `0700`、临时文件 `0600` 随机后缀；导出临时文件与目标同目录同 FS 以便原子替换。
- 目录白名单、输入/输出大小上限、staging 配额由 `internal/engine` 管理；流式与 spill 路径同样受约束，不是绕过限制的旁路。
- SSH 仅公钥认证 + `known_hosts` 校验，无 `InsecureIgnoreHostKey`、无口令认证、不记录私钥/口令/文档内容。
- **责任划分**：SDK 提供限制开关，部署侧负责容器/OS 级内存与网络隔离。

## 8. 测试

```sh
make check          # 单元测试无需 LibreOffice
LO_TEST_ENDPOINT=127.0.0.1:2002 go test ./internal/uno ./internal/engine -run 'TestM2|TestVersionMatrix|TestIntegration' -count=1
LO_TEST_ENDPOINT=127.0.0.1:2002 go test ./internal/engine -run TestStabilityConversions -v  # 1000 次
LO_TEST_ENDPOINT=127.0.0.1:2002 LO_TEST_ENDPOINTS=127.0.0.1:2008,127.0.0.1:2009 \
  LO_TEST_BENCH_N=50 go test ./internal/engine -run TestBenchChannels -v
```

环境变量：`LO_TEST_ENDPOINT`（scratch 实例）、`LO_TEST_ENDPOINTS`（双实例多 Worker）、`LO_TEST_SOFFICE`（respawn 用二进制）、`LO_TEST_STABILITY_N`（默认 1000）、`LO_TEST_BENCH_N`（默认 50）。

⚠️ `TestIntegrationReconnectLifecycle` 与 `TestStabilityMidFlightDisconnect` **会 kill 端口上的进程**，必须指向一次性 scratch 实例、最后单独运行。多个 Converter 的 pool 并存连同一 LO 实例时组件探针可能互相看到对方文档，测试需拉长 `HealthCheckInterval` 或用不同端口。

## 9. 已知限制

- LO 侧恒经 `file://`，不实现 LO 内部零落地流式（FR-18 候选）；根包 v1.0 为路径转换，字节流 IO（`SourceReader`/`DestinationWriter`）在 `internal/engine`。
- 加密/损坏文档靠容器嗅探区分；支持 `Options["password"]` 静态透传，但无 `InteractionHandler`，**不提供交互式/回调式密码输入**，也不做应用层解密。
- `VersionInfo.BuildID` 恒空（无稳定远程 UNO 来源）；任务级重试 v1.0 不做。
- Windows 仅 `CGO_ENABLED=0` 编译校验，不做运行时功能验证（A4）；原子替换在 Windows 的降级见 FR-06。
- 26.2.x 未验证（待 CI 矩阵回填），不得宣称兼容。

## 10. 兼容性 / 发布

见 [兼容性记录](compatibility.md)、[发布流程](release.md)、[流式与缓冲策略](streaming.md)、[部署契约](deployment.md)。