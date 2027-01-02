# Changelog

本文件记录本项目的所有重要变更，格式遵循 [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)，
版本号遵循 [语义化版本](https://semver.org/spec/v2.0.0.html)。

> 条目标题不带 `v` 前缀（`## [1.0.0]`），对应的 git tag 为 `v1.0.0`（`docs/release.md` §1 的前缀约定）。

## [1.0.0] - 未发布

首个正式发布版本。纯 Go 实现的 LibreOffice 文档转换 SDK（根包 `loconvert`）与 CLI（`cmd/loctl`），
通过 UNO/URP 二进制协议与 LibreOffice 常驻长连接通信，无需 CGO、Python-UNO 或 Java。

### 新增（Added）

- `Config.Retry` 及 `TaskRetries`/`TasksRetried`，支持任务派发前的有限重试。
- `Request.DirectStream`、SSH 文件传输和共享目录映射。Pipe 地址使用 `pipe://NAME`，端点可配置各自的传输。
- Standalone RSS 超限回收、Windows Job Object、周期能力刷新与部署侧身份信息。
- 首页 PDF 预览、Writer 正文及表格段落、Calc 工作表和 Impress 幻灯片文本提取。组合形状按文档顺序读取。
- `loctl serve --workers N` 支持按本地进程数并发转换、限制排队和慢下载。Prometheus 指标兼容 OpenTelemetry Collector 的 Prometheus receiver。
- **两种运行模式**：Standalone（SDK 自动发现、启动并回收本机 LibreOffice 进程）与 Remote（SSH 隧道或自定义 `transport.Transport`）。
- **四种调用入口**：`Convert`、`ConvertBatch`（等长同序）、`ConvertStream`（`<-chan *Request` → `<-chan *Result`）、`ConvertIter`（`iter.Seq2`）。
- **流式 IO**：`Request.SourceReader` / `Request.DestinationWriter`，私有 staging 目录、临时文件配额与可取消背压。
- **可编程交互策略**：`InteractionHandler`（配置级 `WithInteractionHandler` 与请求级 `Request.InteractionHandler`），由 LibreOffice 经 URP 反向回调；零注入时不导出对象、行为与 v1.0 兼容路径一致。
- **开放式属性扩展**：`Request.LoadOptions`（加载期 `MediaDescriptor` 属性）、`Request.StoreOptions`（导出期顶层属性）、`Request.FilterData`（过滤器级属性）+ `PDFExportOptions` 助手；`engine.ValidatePropertyMaps` 按字典序确定性校验并拒绝保留键。
- **结构化错误**：22 个公共 `ErrorCode`（`errors.Is` / `errors.As` 可判），含 2026-12-11 合入的 `WRONG_PASSWORD`。
- **可观测性**：`Converter.Metrics()`（任务计数、staging 记账、背压、IO 泄漏、Worker 快照、导出耗时分布）与 `Converter.Runtime()` / `Capabilities()` / `RefreshCapabilities()`。
- **CLI**：`convert` / `batch` / `filters` / `health` / `version`，`--password` / `--passwords` / `--password-file`、`--filter-data` / `--load-options` / `--store-options`、`--interaction-policy` / `--interaction-log`，退出码 0/1/2/3/4。
- `loctl -v`、`loctl --version` 和 `loctl version` 统一输出 CLI 版本、构建时间、Git 提交、Go 版本和目标系统/架构。五个字段的值按列对齐。原先从首行截取版本号的脚本请改读 `version` 字段。需要原 `runtime:` 行中的 LibreOffice 版本时，运行 `loctl health`。前三项由 `-ldflags` 注入，缺失时从 `runtime/debug.ReadBuildInfo()` 读取模块或 VCS 信息，最后回退到 `dev` / `unknown`。
- **本地构建/安装入口**：新增 `make buildinfo` 与 `make install`（安装 `loctl` 到 `GOBIN`/`GOPATH/bin`），与 `make build-cli` 共享同一组 git 推导的 `LDFLAGS`（支持环境变量或 Make 参数传 `BUILD_VERSION=...` 覆盖）并在执行前打印 `buildinfo`；`make build` 仍为 `CGO_ENABLED=0 go build ./...` 纯 Go 编译门禁。
- **示例程序**：`examples/` 提供可直接运行的场景集（`go run ./examples <scene>`）。
- **`loctl filters` 筛选与多格式输出**：`loctl filters`（及别名 `capabilities`）新增筛选参数（`--name`/`-n`、`--service`/`-s`、`--ext`/`-x`、`--import`/`-i`、`--export`/`-E`、`--default`/`-d`）与输出格式选项（`-o`/`--output`：`table`、`csv`、`json`），筛选结果与 Runtime/格式摘要分别输出到 stdout 和 stderr，支持通过 `>` 重定向导出纯净 JSON/CSV 文件（重定向到普通文件且未显式传 `-o` 时在 stderr 提示默认写入了 `table` 格式及格式与扩展名不一致的风险）。

### 破坏性变更（Breaking）

- **CLI 更名为 `loctl`（不保留别名）**：命令行工具及导入路径由 `cmd/lo-convert` / `lo-convert` 更名为 `cmd/loctl` / `loctl`，不提供旧名软链接或包装脚本。迁移：将脚本、CI 与文档中的 `lo-convert` 全部替换为 `loctl`，安装命令改为 `go install github.com/chaunsin/go-libreoffice-convert/cmd/loctl@latest`。SDK 包 `loconvert`、Go Module 路径与 `loconvert_*` 指标不变；CLI 子命令、参数、退出码与运行行为不变，错误输出统一以 `loctl: ` 开头（含 `flag.Parse` 解析错误）。发布产物命名同步调整：旧 `lo-convert-<tag>-<os>-<arch>.(tar.gz|zip)` 改为 `loctl_<version>_<Os>_<arch>.tar.gz`（Windows 为 `.zip`），校验和保持 `SHA256SUMS`。
- **移除 `Request.Options` 及其 `applyOption`**（提交 `bac3754`）：原 6 键封闭白名单从未透传给 LibreOffice，改由强类型字段承载——`Password` / `FilterName` / `Timeout` / `ReadOnly` / `Overwrite` / `InteractionHandler`；开放式属性走 `LoadOptions` / `StoreOptions` / `FilterData`。
- **`Request.ReadOnly` 未设置时默认 `true`**（A4，提交 `bac3754`）：与 CLI `-r/--read-only` 默认值及 `docs/design.md` §14.1「只读加载原始文档」一致，避免默认在源文件旁产生 `.~lock`；需要可写加载时显式传 `Request.ReadOnly = new(false)`。`ReadOnly` / `Overwrite` 均为 `*bool`，`nil` 表示未设置。
- **公共错误码 21 → 22**：新增 `WRONG_PASSWORD`（引擎 `CodeWrongPassword` / `ErrWrongPassword`），既有 21 个码的字符串值与 `errors.Is` 语义不变。

### 变更（Changed）

- **`loctl batch` 的 `--filter` 扩展名推导与冲突校验**：只传 `--filter` 时不再仅剥离源扩展名生成无扩展名文件，而是从该过滤器在实时能力快照中的 TypeDetection 扩展名推导目标扩展名；`--filter` 与 `--format` 同传时必须匹配过滤器的 `Type` 或扩展名，过滤器不存在、不可导出、`--format` 冲突或无法推导扩展名时按用法错退出 `1`（`--filter` 校验在连接 LibreOffice 读取能力快照后进行）。
- **`pipe://` 端点去重按平台区分大小写**：`ValidateEndpoints` 对 `pipe://NAME` 仅在 Windows 下按大小写不敏感判重，Unix 域套接字路径保留大小写区分（`pipe://Foo` 与 `pipe://foo` 在 Unix 上不再误判重复）。
- **`OutputFormat` 条件选填与 CLI `convert` 的 `--format` 可选**：目标格式优先级为 `FilterName` > `OutputFormat` > `OutputPath` 扩展名。`FilterName` 为空时 `OutputPath` 带有效文件扩展名可省略 `OutputFormat`（后缀归一化后回填 `Result.OutputFormat`）；`OutputFormat` 与后缀归一化不一致报 `INVALID_CONFIG`（`ErrInvalidConfig`）；`OutputPath` 无扩展名（含点文件 `.hidden`、尾点 `out.`）及流模式仍需 `OutputFormat` 或 `FilterName` 之一。`loctl convert` 同样支持省略 `--format` 由 `DST` 后缀推断；`loctl batch` 与 `serve` 契约不变（`batch` 仍要求 `--format` 或 `--filter`）。`Preview` 强制 PDF，路径模式 `OutputPath` 带非 `.pdf` 后缀时同样按冲突拒绝（CLI `preview` 启动前预检）。不做文件内容魔术探测输出格式。
- **`ResolveFilter` 三级运行时快照消歧**：多命中依次按 `DEFAULT` 位、`TypeDetection.Preferred`（新增 `Filter.TypePreferred`，复用既有 `TypeDetection.getByName` 零额外 URP 往返采集）、`PREFERED` 位（`0x10000000`）收窄（仅非空且严格缩小时采用）。`.docx`/`.xlsx`/`.pptx` 等后缀及显式 `OutputFormat: "docx"` 不再因 `Office Open XML Text` 等候选误报 `ErrAmbiguousFilter`（`soffice --convert-to` 对齐到 `Office Open XML Text`）；真正多方言后缀（如 `html`/`xml`）仍报 `ErrAmbiguousFilter` 并列出候选，不引入静态 Filter 映射表。
- **发布改为 GoReleaser**：新增 `.goreleaser.yaml`，由 GoReleaser 构建多平台矩阵并生成归档（`loctl_<version>_<Os>_<arch>.tar.gz`，Windows 为 `.zip`；归档包含 `loctl`/`loctl.exe` 与 `LICENSE`）、`SHA256SUMS` 与 GitHub Release。构建身份通过 `-X main.Version={{ .Tag }}`、`-X main.Commit={{ .FullCommit }}`、`-X main.BuildTime={{ .CommitDate }}` 注入，对应 `.Tag` / `.FullCommit` / `.CommitDate`；`make release-check` 校验发布配置，`make release-snapshot` 生成本地快照归档。
- 版本标识约定：发布产物版本等于 git tag（带 `v`，如 `v1.0.0`，`release.yml` 默认 tag 为 `v1.0.0`），CHANGELOG 标题不带 `v`（`## [1.0.0]`）；ldflags 变量统一为 `main.Version` / `main.Commit` / `main.BuildTime`（取代早期 `main.version` / `main.buildTime` / `main.commitHash`），源码与 Makefile 不再硬编码默认版本。
- 加载失败分类改用交互通道的三态证据 + 有界容器兜底探测（CFB 流名 / ODF manifest），损坏的 legacy `.doc` 不再被误判为加密。
- `codeOf` 错误分类优先级修复：ctx 取消/超时、连接类、`net.OpError`、`io.EOF`、已识别的密码异常前移到加密证据判定之前。
- Standalone 进程在 acceptor 就绪前退出时映射为公共码 `PROCESS_EXITED`（提交 `9d4a523`）。
- CI 质量门：`make check` 增加 ≥85% 语句覆盖率门禁（`make cover-check`，不含 `examples/`）；`lo-matrix` 以 26.8.3.1 与 26.2.7.2 双版本为硬门禁，并新增稳定性/基准小值冒烟与 26.2.7.2 破坏性用例 step。
- 构建门禁简化：移除纯 Go 静态检查脚本与 `make purego`，`make cross` 仅执行六平台 `CGO_ENABLED=0` 交叉编译。
- `loctl filters` 默认输出改为 `tabwriter` 列对齐表格（`table`），原先的 `runtime`/`filters` 前言从 stdout 移至 stderr；脚本结构化消费请改用 `-o json` 或 `-o csv`。

### 修复（Fixed）

- Standalone 崩溃自愈修复：进程监督在每次重启尝试前按 `RestartBackoff` 退避，单次启动失败或就绪超时会继续重试，累计尝试达 `RestartLimit`（成功恢复不清零）后才退出监督并保持该进程下线；非 RSS 重连在拨号前先等托管进程监督拉起并就绪（首次就绪等待不计入 `TotalWindow`，循环内后续拨号前也会复查就绪但不延长 `TotalWindow` 截止时间），避免监督拉起前或二次崩溃退避期内耗尽重连次数导致 Worker 永久 `removed`。Remote 不注入进程就绪等待，行为不变。
- RSS 计划内回收改为单事件单次尝试并支持取消传播：`MaxMemoryBytes` 触发的单次 RSS 恢复只重启尝试 1 次（不占也不检查 `RestartLimit` 累计额度），其墙钟上界收敛为一次停启周期而非多轮预算叠加；action 的 `restartCtx` 取消（或 action 提前退出）会立即中止重试退避与 `waitReady` 并清理未就绪进程，RSS 失败或取消后监督按原契约退出、Pool 在非关闭状态下将 Worker 置 `removed`。RSS 回收标记改为在 action 执行时登记，修复 action 未被调用时残留标记卡死后续 RSS 采样的缺陷，并处理采样后进程先退出时的交接等待。进程停止失败时保留回收请求，迟到的进程退出只停止监督而不再按意外崩溃重启已被下线的 Worker；取消结果保留 `context.DeadlineExceeded` 等真实原因：监督循环起点与 action 关闭分支返回 `errRuntimeClosed`，若 Runtime 关闭打断退避/`waitReady` 则映射为 `context.Canceled`；`restartWorker` 发布新进程后取消才并发发生时以发布为准，监督继续看护该进程而不再退出。
- 文档补充 `RestartLimit`/`RestartBackoff` 累计尝试语义（RSS 计划内回收不占累计额度）与空闲进程崩溃的「假 idle」窗口说明（前 `Health.Failures-1` 次探针失败仍可租、旧会话不可自愈、错误码分布、`Drain` 加速恢复与 `Health.Interval`/`Health.Failures` 调参取舍），详见 `docs/deployment.md` §4 与 `docs/sdk-guide.md` §2。
- `ConvertStream` 和 `ConvertIter` 对等待交付的请求统一限流。首项阻塞时，后续结果和校验错误合计受 `MaxWorkers + Prefetch` 约束。
- Worker 首次重连立即拨号，首次失败后等待 `InitialInterval`。总时限覆盖拨号、探测和退避。所有 Worker 下线后，等待任务保留最后的恢复错误。
- 启动失败按错误类型分类，共享目录解析保留文件系统错误。`Metrics.Workers` 可通过 `loconvert.WorkerMetric` 引用，`WritePrometheus` 检测短写。
- `preview` 和 `extract` 复用文件参数解析。CLI 拒绝同时指定本机管道和 SSH 网关。
- 读取器型转换分阶段申请暂存配额，支持并行读取和加载。配额紧张时仍给单项导出留足可用空间。
- 文件与回调通道均按配置分块写出，保留短写和输入读取错误的原始原因。
- 文档关闭失败时摘除 Worker 并重新探活。若任务已有错误，调用方仍可识别原始错误。
- 注册 `XInteractionHandler2`，加载分类保留远端错误（提交 `378432d`）。
- `queryInterface` 的「不支持」以 void any 表达，误发 `setPassword` 会导致整条 bridge 关闭；现校验 `Any.Value` 非空。
- 导出对象内联实现 `XInterface.queryInterface`，避免 `TypeAny` 编码错误。

### 兼容性与验证口径

- 开发回归使用 **26.8.x + 26.2.x**。v1.0.0 发布门槛为正式版 **27.2.x + 26.8.x**。
- 实测记录以 `docs/compatibility.md` 为准（矩阵、长稳、基准、故障场景与质量门）。
- 本轮新增的 `windows-smoke` 与 `ssh-e2e` CI 阻断作业、以及 26.2.7.2 破坏性用例 step 的结论，同样以 `docs/compatibility.md` 的回填为准；未验证项不写入本文。

### 首发验收

任务级重试、RSS 回收、FR-18 后续候选、Windows 生命周期及兼容矩阵切换均纳入首发验收。以 [SPEC-006 §12](docs/spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12) 的逐项证据为准。
