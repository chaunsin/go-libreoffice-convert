# SDK 开发指南

> 适用 v1.0；API 形状以 `converter/` 源码为准。入门示例见 [README](../README.md)，结构与协议见 [架构](architecture.md) / [URP 协议](protocol.md)。

## 1. 创建与关闭

```go
c, err := converter.New(
    converter.WithEndpoint("127.0.0.1:2002"),
    converter.WithLogger(slog.Default()),
)
if err != nil { /* New 阶段完成全部配置校验与首次能力探测 */ }
defer func() { _ = c.Close() }()
```

`New()` 会：校验全部 Option → 连接每个 endpoint → 构建不可变能力快照（探测失败**明确报错**，AC-023）→ 创建/校验 0700 私有临时目录 → 启动健康检查。`Close()` 幂等，关闭后所有入口返回 `ErrClosed`；进行中任务按各自 `ctx` 收敛。

`WithEndpoint` 与 `WithEndpoints` **互斥**；每个 endpoint 绑定一个 Worker（A2），`MaxWorkers` 默认等于 endpoint 数，允许更小但不能超过。

## 2. 配置表（`converter/options.go`）

| Option | 默认 | 说明 |
| --- | --- | --- |
| `WithEndpoint(addr)` / `WithEndpoints([]string)` | 必填 | URP `host:port` |
| `WithMaxWorkers(n)` | endpoint 数 | 并发上限，≤ endpoint 数 |
| `WithWorkerTimeout(d)` | `90s` | L3 任务超时 |
| `WithReconnectPolicy(pool.ReconnectPolicy)` | 3 次 / 200ms 起 / ×2 / 上限 5s / 总窗口 30s | 次数或窗口任一先到即耗尽 |
| `WithLogger(*slog.Logger)` | `slog.Default()` | 结构化日志注入，不可为 nil |
| `WithLimits(maxInput, maxOutput, allowedDirs...)` | 0（不限）/ 无白名单 | 输入/输出字节上限、目录白名单（默认关闭，文档须提示） |
| `WithStreamBufferSize(n)` | `64 KiB` | staging/复制块大小 |
| `WithMaxBufferSize(n)` | `8 MiB` | 块大小上限 |
| `WithSpillThreshold(n)` | `8 MiB` | staged 输入 ≥ 阈值计为 L3 spill |
| `WithMaxTempFileSize(n)` | `256 MiB` | 单 staging 文件上限 |
| `WithTempFileQuota(n)` | `1 GiB` | 全部任务暂存字节总量；超配额背压等待（可 `ctx` 取消） |
| `WithTempDir(path)` | 系统临时目录下 0700 子目录 | 自建时 `Close` 自动删除 |
| `WithStreamPrefetch(n)` | `min(MaxWorkers, 2)` | 流式结果缓冲深度 |
| `WithHealthCheck(interval, timeout, failures)` | `10s / 5s / 3` | 摘除仲裁节奏 |
| `WithRetryPolicy(p)` | 空 | FR-13 占位：仅校验，**v1.0 不执行任务级重试** |

校验约束：`SpillThreshold ≥ StreamBufferSize`、`MaxBufferSize ≥ StreamBufferSize`、超时/大小为正、重连策略合法。非法值在 `New()` 报错，不推迟到首次转换（AC-013）。

> ⚠️ **配额边界**：`TempFileQuota` 不要小于 `MaxWorkers × 典型输入大小`，否则并发 staging 可能形成 hold-and-wait（可 `ctx` 取消但不自愈）。见 [兼容性记录](compatibility.md#23-配置边界本轮发现)。

## 3. Request / Result

`Request` 关键字段：

| 字段 | 说明 |
| --- | --- |
| `Source` / `SourceReader` | 二选一：本地路径或 `io.Reader`（字节流先 staging） |
| `Destination` / `DestinationWriter` | 二选一：本地路径或 `io.Writer` |
| `Format` | 目标格式，`.PDF` / ` PDF ` / `pdf` 等价；只参与能力表匹配 |
| `FilterName` | 显式内部 Filter 名（优先级最高） |
| `AutoDetectFilter` | 字面量零值为 false；**通常需显式置 true**，否则必须给 `FilterName` |
| `ReadOnly` | load 属性，默认 false；建议 true 避免 LO 生成锁文件 |
| `Password` | 加密文档密码，按请求作为 `MediaDescriptor.Password` 传给 LO；**解密在 LO 进程内完成**，SDK 不接触明文/密钥、不落盘/缓存/记录日志。空值不传该属性 |
| `Timeout` | L2 请求级超时（0 关闭） |
| `Overwrite` | spec 声明但当前无实际效应（导出总是替换 SDK 自有临时文件，目标原子替换） |

`Result`：`Source/Destination/Format/FilterName`、`Duration`/`LoadDuration`/`ExportDuration`、`Size`、`OutputValidated`（静态签名表命中）、`Err`（批量/流式用，nil 即成功）。`Convert` 同时把 `Err` 作为第二个返回值。

## 4. API 一览

| 方法 | 语义 |
| --- | --- |
| `Convert(ctx, Request) (Result, error)` | 单任务完整生命周期 |
| `ConvertBatch(ctx, []Request) ([]Result, error)` | 等长同序，单项失败在 `Result.Err`；整体 `error` 仅表 `CLOSED`/`WORKER_UNAVAILABLE` |
| `ConvertStream(ctx, <-chan Request) <-chan Result` | 逐项产出、同序、并发 ≤ MaxWorkers、背压、取消可终止 |
| `ConvertIter(ctx, func(yield)) iter.Seq2[Result, error]` | 迭代器形式，break 即取消生产 |
| `Capabilities(ctx) (*Capabilities, error)` | 不可变能力快照视图（含 Filter 表） |
| `Runtime(ctx) (*RuntimeInfo, error)` | 产品名/版本（BuildID 恒空） |
| `RefreshCapabilities(ctx) error` | 显式重建快照；重连成功也会自动重建 |
| `Metrics() Metrics` | 累计资源计数器（见 [流式文档](streaming.md)） |
| `Close() error` / `Closed() bool` | 幂等关闭 / 状态查询 |

批量示例：

```go
results, err := c.ConvertBatch(ctx, []converter.Request{
    {Source: "a.docx", Destination: "a.pdf", Format: "pdf", AutoDetectFilter: true},
    {Source: "b.xlsx", Destination: "b.pdf", Format: "pdf", AutoDetectFilter: true},
})
if err != nil { /* 整体不可用 */ }
for _, r := range results {
    if r.Err != nil { /* 单项失败，不影响其他项 */ }
}
```

流式示例（`ConvertStream`）：生产端通过 channel 逐项提交，消费端放慢速度即自动背压；`ctx` 取消时停止派发、结果集返回已完成任务状态。

**加密文档 / 多文件不同密码**：官方 `MediaDescriptor.idl:317-328` 的 `Password` 属性同时用于加载与存储，26.8.3.1 实测 ODF（zip + manifest `encryption-data`）与 OOXML（OLE2 加密包）都能用正确密码直接加载。因此 SDK **不做应用层解密**（避免引入第三方加密库、破坏零依赖与纯 Go 约束，也不产生临时明文文件）。每个 Request 独立携带密码，批量与流式天然支持混合明文/不同密码的文件：

```go
results, err := c.ConvertBatch(ctx, []converter.Request{
    {Source: "a.odt", Destination: "a.pdf", Format: "pdf", AutoDetectFilter: true, Password: "alpha"},
    {Source: "b.docx", Destination: "b.pdf", Format: "pdf", AutoDetectFilter: true, Password: "beta"},
    {Source: "plain.docx", Destination: "plain.pdf", Format: "pdf", AutoDetectFilter: true},
})
// 单项密码错误 → 该项 Result.Err 为 ErrEncryptedDocument，其余正常完成
```

CLI 对应 `convert --password P` 与 `batch --passwords 'alpha,,beta'` / `--password-file F`（按 FILE 顺序一一对应，详见 [README](../README.md)）。完整实测矩阵见 [决策文档](decisions-and-open-questions.md)（§6.10）。

## 5. 错误码

每个失败都是 `*converter.Error{Op, Code, Source, Err}`，用 `errors.Is(err, ErrXxx)` 判断哨兵；`Code` 字符串是稳定契约（日志、CLI、测试都按它匹配）。

| Code | 哨兵 | 典型原因 |
| --- | --- | --- |
| `CLOSED` | `ErrClosed` | `Close()` 后调用 |
| `WORKER_UNAVAILABLE` | `ErrWorkerUnavailable` | 无可用 Worker / 重连耗尽 |
| `UNSUPPORTED_FORMAT` | `ErrUnsupportedFormat` | Format 无匹配 EXPORT Filter（错误含可用线索） |
| `FILTER_NOT_FOUND` | `ErrFilterNotFound` | 显式 FilterName 不存在 |
| `INVALID_REQUEST` | `ErrInvalidRequest` | 配置/路径/大小/白名单拒绝 |
| `AMBIGUOUS_FILTER` | `ErrAmbiguousFilter` | 多 Filter 匹配且无法 DEFAULT 消歧 |
| `TIMEOUT` | `ErrTimeout` | `ctx` / `Request.Timeout` / `WorkerTimeout` 任一到期 |
| `PROTOCOL` | `ErrProtocol` | URP/UNO 解码或未知类型 |
| `CONNECTION` | `ErrConnection` | TCP 断开 / `urp.ErrClosed` / LO 被终止 |
| `OUTPUT_INVALID` | `ErrOutputInvalid` | 输出签名校验失败 |
| `IO` | `ErrIO` | 文件读写、损坏文档（无加密证据的空引用） |
| `ENCRYPTED_DOCUMENT` | `ErrEncryptedDocument` | 加密文档缺密码或密码错误（容器嗅探有证据；ODF 空引用 / OOXML `IllegalArgumentException` 统一归类） |
| `CLEANUP_FAILED` | `ErrCleanupFailed` | close veto 重试耗尽 |
| `INTERNAL` | 无（仅日志兜底） | 未分类错误 |

`Op` 取值：`stage/acquire/load/filter/export/close/validate/finalize/cleanup/reconnect/capabilities`，标识失败阶段。分类器优先级固定（ctx 超时 > 连接 > 类型化 IO > 本地哨兵 > 文本兜底），`net.Error` 与 `os.PathError` 的区分见 `converter/errors.go`。

## 6. 三层超时（A9）

有效任务期限 = **调用方 `ctx` 剩余期限、`Request.Timeout`(L2)、`WithWorkerTimeout`(L3) 三者中最严格者**。超时任务一律摘除 Worker、不默认重试、不对存活 endpoint 直接发起重连；「一律摘除」后由健康检查仲裁是否回池。按 FR-08 失败闭环表，密码/格式/IO/输出校验等请求级失败**立即回池保持可复用**（不会让批量中的下一个任务等待健康检查周期）。

## 7. 安全限制（FR-12 / AC-018）

- 目录白名单默认关闭，开启后路径按解析后的绝对路径比较（关闭 `..` 穿越与符号链接目录 TOCTOU），在 URP 调用前拒绝。
- `MaxInputSize` 在 validate/stage 阶段拒绝；`MaxTempFileSize` 限制单 staged 输入；`MaxOutputSize` 限制导出。
- 私有临时目录 `0700`，临时文件 `0600`、随机后缀；导出临时文件与目标同目录同 FS 以便原子替换。
- **责任划分**：SDK 提供限制开关，部署侧负责容器/OS 级内存与网络隔离；流式与 spill 路径同样受白名单/大小上限/配额约束，不是绕过限制的旁路。

## 8. 测试

```sh
make check          # 单元测试无需 LibreOffice
LO_TEST_ENDPOINT=127.0.0.1:2002 go test ./uno ./converter -run 'TestM2|TestVersionMatrix|TestIntegration' -count=1
LO_TEST_ENDPOINT=127.0.0.1:2002 go test ./converter -run TestStabilityConversions -v  # 1000 次
LO_TEST_ENDPOINT=127.0.0.1:2002 LO_TEST_ENDPOINTS=127.0.0.1:2008,127.0.0.1:2009 \
  LO_TEST_BENCH_N=50 go test ./converter -run TestBenchChannels -v
```

环境变量：`LO_TEST_ENDPOINT`（scratch 实例）、`LO_TEST_ENDPOINTS`（双实例多 Worker）、`LO_TEST_SOFFICE`（respawn 用二进制）、`LO_TEST_STABILITY_N`（默认 1000）、`LO_TEST_BENCH_N`（默认 50）。

⚠️ `TestIntegrationReconnectLifecycle` 与 `TestStabilityMidFlightDisconnect` **会 kill 端口上的进程**，必须指向一次性 scratch 实例、最后单独运行。多个 Converter 的 pool 并存连同一 LO 实例时组件探针可能互相看到对方文档，测试需拉长 `HealthCheckInterval` 或用不同端口。

## 9. 已知限制

- LO 侧恒经 `file://`，不实现 LO 内部零落地流式（FR-18 候选）。
- 加密/损坏文档靠容器嗅探区分；支持 `Request.Password` 静态透传，但无 `InteractionHandler`，**不提供交互式/回调式密码输入**，也不做应用层解密。
- `BuildID` 恒空；`Overwrite` 暂无实际效应；任务级重试 v1.0 不做。
- Windows 仅 `CGO_ENABLED=0` 编译校验，不做运行时功能验证（A4）；原子替换在 Windows 的降级见 FR-06。
- 26.2.x 未验证（待 CI 矩阵回填），不得宣称兼容。

## 10. 兼容性 / 发布

见 [兼容性记录](compatibility.md)、[发布流程](release.md)、[流式与缓冲策略](streaming.md)、[部署契约](deployment.md)。
