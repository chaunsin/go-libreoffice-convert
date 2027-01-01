# PRD: loctl filters 筛选、多格式输出与文件重定向增强

- 最后更新: 2026-12-29
- 模块: CLI（`cmd/loctl` 的 `filters` 子命令及其别名 `capabilities`）、文档与 `skills/loctl`
- 状态: 已定稿（v1.0，2026-12-29；在 v0.2 基础上由维护者选择方案 A 确认 §8.1 全部推荐值，仅更新确认状态，无需求语义变更）
- 关联: `docs/prd/prd-001-fr-ac.md`（FR-11 / AC-005 / AC-011）、`docs/prd/prd-004-loctl-cli-goreleaser.md`（CLI 更名 `loctl` 与技能定位）、`docs/spec/spec-007-loctl-cli-goreleaser.md`、`skills/loctl/SKILL.md`
- 编号约定: 本 PRD 使用 `FR-01~FR-05`（独立编号，引用时须带本文档名）与 `AC-301~AC-330`，避开既有 PRD 的 `AC-001~AC-130` 与 `AC-201~AC-219`
- 修订记录: v0.1 初稿（2026-12-29，`FR-01~FR-05` / `AC-301~AC-324`）；v0.2 按维护者反馈增加 `csv` 输出格式（含 RFC 4180 转义与 `Flush` 错误检查）、可扩展渲染分发要求（对比工厂模式与 `switch case`）、全部筛选与输出参数支持短/长双形式（短选项避开全局 `-e`/`-t`/`-v`），AC 扩展至 `AC-330`；2026-12-29 定稿审查后经维护者确认，将 AC-328 的 FlagSet `Lookup` 白盒检查明确为等价的黑盒行为断言（验收意图不变，避免测试依赖内部 FlagSet 结构）；同轮确认在 AC-318 Given 明确跨平台等价注错口径（`cmdFilters` 命令层用 `O_RDONLY` 注入 `EBADF`、`writeFiltersOutput` 层用 `errWriter` 注入 `ENOSPC`，退出码与 `Close` 要求不变）

> **命名前提说明**：需求原文中的 `glctl` 按笔误处理。仓库现行 CLI 名称为 **`loctl`**（依据 `prd-004` 由 `lo-convert` 更名而来，且明确不保留旧命令别名），本 PRD 全文命令均为 `loctl`，不新增 `glctl` 二进制、别名或软链接。若确有改名意图请在评审时提出。

> **实现状态补记（2027-01-01）**：正文保留为决策时基线，不改写原 FR/AC 文本。实施时精简结果与本文正文的差异已在 `docs/prd/prd-001-fr-ac.md` §C.4 登记：`-o/--output` 实际合法值为 `table`/`csv`/`json` 三种（默认 `table`），原规划的 `plain` 格式在落地时已移除，传入 `-o plain` 按参数非法报错退出 `1`；表格/CSV/JSON 渲染内联于 `cmd/loctl/filters.go` 的 `renderFilters`（经 `writeFiltersOutput` 调用，辅以 `filterRow`/`filterFlags`），未拆分为独立的 `renderPlain` 函数。凡本文涉及 `plain` 取值、`plain` 专属 AC 子项（如 AC-302/AC-304/AC-316 等中的 `plain` 部分）或 `renderPlain` 的指导，均以精简后实现与 §C.4 为准；其余筛选维度、stdout/stderr 分离、`-o json`/`csv` 导出与退出码契约不变。

## 1. 背景与目标

`loctl filters`（别名 `capabilities`）是使用者查询当前 LibreOffice Runtime 导入/导出能力、确定 `convert`/`batch` 的 `-f/--format` 与 `-n/--filter` 参数的可发现性入口（PRD-001 FR-11 / AC-011）。实测 LO 26.8.3.1 返回约 **252 个 Filter**。

当前实现（`cmd/loctl/filters.go`）存在四个影响实际使用的痛点：

1. **全量倾倒、无法筛选**：不接受任何子命令参数（由 `parseNoArgCommand` 强制拒绝一切 flag 与位置参数），一执行就打印全部 252 条记录。使用者只想知道“Writer 能导出哪些格式”或“名字里带 pdf 的 Filter 全名是什么”，必须在 252 行里肉眼翻找或手工外接 `grep`。
2. **“空格缩进”视觉错位**：每行用 `fmt.Fprintf("%s\t%s\t...", ...)` 直接拼接 `\t`，未使用 `text/tabwriter` 做列宽对齐。在多数终端宽度设置下，长短不一的 `UIName`、`DocumentService` 会把后续列挤得参差不齐；再叠加超长逗号分隔的 `Extensions`，表格难以扫读。
3. **stdout 混入说明性前言，重定向文件被污染**：当前 stdout 先打印 `runtime: <产品> <版本> (endpoint ..., connected ...)` 和 `filters: N` 两行文本及空行，再打印表头和数据。执行 `loctl filters > filter.json` 时，这些非数据行一并落入文件，文件内容**不是合法 JSON**，也无法被 `jq` 或 JSON 解析器直接消费。
4. **输出写入错误被静默忽略**：所有输出语句均为 `_, _ = fmt.Fprintf(...)`，忽略写入错误。当重定向目标磁盘写满（`ENOSPC`）或管道异常时，进程可能返回退出码 `0`（假成功），产生截断的 `filter.json` 而不告警。

本需求在**不改动 SDK 公共 API、UNO 能力发现与引擎 Filter 解析逻辑**的前提下，纯在 CLI 展示层补齐「筛选 + 输出格式 + 纯净重定向」能力。当前处于 v1.0.0 正式发布前窗口（`CHANGELOG.md` 中 `[1.0.0]` 仍标记“未发布”），适合同步收敛默认输出体验。

### 1.1 目标

- **精准筛选（短/长双形式参数）**：支持按名称关键字（`-n, --name`）、文档类别/服务（`-s, --service`，支持 `writer`/`calc`/`impress` 等友好别名）、格式/扩展名（`-x, --ext`）、导入/导出/默认方向（`-i, --import`/`-E, --export`/`-d, --default`）筛选，**每个参数同时支持短选项与长选项**，维度间取交集（AND），同一参数多值取并集（OR）。
- **四种可扩展输出格式**：`-o, --output` 支持 `plain`（普通打印）、`json`（JSON 结构化打印）、`table`（列对齐表格打印）、`csv`（CSV 表格数据导出），取值大小写不敏感，非法值在启动 LibreOffice 前报错退出；渲染层与筛选解耦并支持按统一分发结构扩展新格式。
- **文件输出（shell 重定向）**：四种格式写入 stdout 的内容均为纯净数据，说明性元信息（runtime 版本、端点、匹配计数）统一走 stderr，确保 `loctl filters -o json > filter.json` 与 `loctl filters -o csv > filters.csv` 产出的文件可直接被 JSON/CSV 解析器消费；写入失败（含缓冲 Flush 失败）必须返回非零退出码。
- **零后端侵入**：过滤与格式化全部基于 `Converter.Capabilities()` 返回的内存快照完成，不新增远程 UNO 调用、不修改根包 `loconvert` 类型、不触碰 `internal/uno` 的 Filter 发现与 `ResolveFilter` 解析规则。

### 1.2 非目标

- **不支持按重定向文件名自动嗅探格式**：不实现“看到 `> filter.json` 就自动输出 JSON”的逻辑（原因与替代用法见 §4.3 与 §8.1）。输出格式只由 `-o/--output` 决定。
- **不新增内置写文件参数**（如 `--output-file`）：文件创建、覆盖、追加权限交由 shell 的 `>` / `>>` 完成，与现有 `loctl extract` 纯 stdout 输出的 Unix 惯例一致（若评审要求内置文件参数再单独评估，见 §8）。
- **不暴露正则表达式、数字 Flags 位掩码、`--type`（UNO Type 字段单独筛选）或分页参数**：子串+别名筛选已覆盖主要场景；`--type` 易与“文档类别”或“输出格式”混淆；单实例约 252 条记录无需分页。
- **不支持位置参数作为搜索词**（如 `loctl filters pdf`）：保持现有 `filters accepts no arguments` 契约与既有测试 `TestFiltersRejectsPositionalArguments` 不变，降低参数歧义。
- **不修改根包 `loconvert` 的 `Capabilities`/`FilterView` 结构**，也不补充 `TypePreferred`/`FilterPreferred` 到 SDK 快照（引擎内部消歧属性保持不变；`--default` 仅基于现有公开的 `FilterView.Default`）。
- **不修改 `health` 子命令的 filters 计数探针逻辑**，不为 `glctl` 建立任何兼容入口。
- **不支持 `.xlsx` 二进制工作簿、YAML 等更多输出格式**：本期 `-o/--output` 固定为 `table`/`plain`/`json`/`csv` 四种；渲染层保留可扩展分发结构，但不提前实现其他格式。

## 2. 用户故事（User story）

### US-001: 按文档类别和方向只看关心的转换能力

**描述**：作为文档转换集成开发者，我经常只需要知道当前 LibreOffice 对 Word（Writer）或 Excel（Calc）支持哪些导出格式。面对 252 条混杂了导入专用、导出专用和其他文档模块的 Filter，我希望一条命令就能筛出“这一类文档 + 可导出”的列表，并且不用去背 `com.sun.star.text.TextDocument` 这种冗长的 UNO 服务名。

**验收标准**：

- [ ] `loctl filters --service writer --export` 仅输出 `DocumentService` 为 `com.sun.star.text.TextDocument` 且 `Export=true` 的记录。
- [ ] `loctl filters --service calc --export` 命中 `com.sun.star.sheet.SpreadsheetDocument`，`--service impress` 命中 `com.sun.star.presentation.PresentationDocument`，不因别名与底层字符串字面不同而漏报。
- [ ] 同时传入 `--import --export` 时只保留同时具备双向能力的 Filter（AND 语义）。

### US-002: 按名称或格式找 `-n` / `-f` 参数并排查歧义报错

**描述**：作为 CLI 使用者，当我执行 `loctl convert` 遇到 `AMBIGUOUS_FILTER`（如 `html` 匹配多个导出器）或 `FILTER_NOT_FOUND` 时，需要快速查到可传给 `-n/--filter` 的精确 `FilterName`；或者我只记得 Filter 名里带 `pdf` 或界面显示名里带 `Word`，希望模糊搜出完整 `Name`。

**验收标准**：

- [ ] `loctl filters --name pdf --export` 对 `Name` 与 `UIName` 做大小写不敏感子串匹配，快速缩小候选范围。
- [ ] `loctl filters --ext html --export` 列出所有格式标识匹配 `html` 且可导出的候选 Filter 及其 `Flags`（`DEFAULT` 标志一目了然），帮助用户决定 `-n` 该填哪个 `Name`。
- [ ] 输出结果保留精确的 `Name` 字段原值，不被截断或改写，可直接复制到 `loctl convert -n <Name>`。

### US-003: 用表格读、用纯文本接管道

**描述**：作为日常在终端排查问题的人，我希望裸跑 `loctl filters` 时看到列宽对齐的表格；而当我写 shell 脚本想用 `cut -f1` 或 `awk` 提取 Filter 名时，希望能显式切换到无表头、无对齐填充空格的普通文本格式。

**验收标准**：

- [ ] `loctl filters -o table` 使用标准库 `text/tabwriter` 对齐各列并输出表头，列间至少 2 个空格分隔。
- [ ] `loctl filters -o plain` 输出纯 `\t` 分隔的数据行，无表头、无前言、无对齐填充空格，可直接供 `cut`/`awk` 按字段提取。
- [ ] 两种格式下 stdout 均不包含 `runtime:` 等说明性文本，诊断摘要统一在 stderr。

### US-004: 导出 JSON 到文件做环境存档与跨版本对比

**描述**：作为维护者/运维人员，我想在 LO 26.2 与 LO 26.8 环境分别执行 `loctl filters -o json > filter.json` 保存能力快照，然后用 `jq` 查询或 `diff` 对比两个 Runtime 的 Filter 差异，或者交给脚本做上线前格式支持检查。文件里绝不能混入非 JSON 文本，0 匹配时也必须输出合法 JSON（空数组 `[]` 而非 `null`），磁盘写满时必须报错退出而非留下半截文件还报成功。

**验收标准**：

- [ ] `loctl filters -o json > filter.json` 生成的文件是合法 JSON 数组，可直接被 `json.Unmarshal` 与 `jq` 解析。
- [ ] 无匹配 Filter 时退出码仍为 `0`，JSON 输出 `[]`（非 `null`），其他格式 stdout 不输出任何提示性错误文案。
- [ ] stdout 写入失败（如底层 Writer 返回 `ENOSPC`）时，命令向 stderr 输出错误并以退出码 `2` 结束，且正常执行 `Converter.Close()` 清理本地进程资源。

### US-005: 导出 CSV 用表格软件查看与分享

**描述**：作为不熟悉 JSON 的运维或项目协作成员，我希望把筛选出的 Filter 清单导出成 `.csv` 文件，直接用 Excel、Numbers 或在线表格软件打开并按文档类别、Flags 排序筛选。即使某些 `UIName` 本身含有英文逗号或双引号，`Extensions` 也是逗号连接的列表，打开后每一列也必须对齐、不能错列；我喜欢用短参数快速敲命令（如 `-s writer -E -o csv`）。

**验收标准**：

- [ ] `loctl filters -o csv > filters.csv` 生成带表头的标准 CSV 文件，可直接被 `encoding/csv` 或表格软件解析。
- [ ] 字段内含英文逗号、双引号时按 CSV 规范正确加引号与转义，列数始终为 6 列不错位。
- [ ] 所有筛选参数与 `-o/--output` 均支持短选项和长选项，同一组条件的短选项写法与长选项写法输出完全一致。

## 3. 功能需求

整体数据流如下（过滤与格式化完全在 CLI 进程内存中完成）：

```mermaid
flowchart LR
    A["loctl [全局 flags] filters [筛选/输出 flags]"] --> B["解析并校验子命令参数<br/>失败：exit 1，不启动 LO"]
    B --> C["newConverter + Capabilities(ctx)<br/>失败：exit 1(配置) 或 exit 2(能力获取)"]
    C --> D["内存过滤（不修改原快照切片）<br/>维度间 AND，同参数逗号多值 OR"]
    D --> E{"-o/--output<br/>table / plain / json / csv"}
    E --> F["stdout：纯数据输出<br/>检查 Write/Encode/Flush 错误"]
    D --> G["stderr：runtime 摘要 + 匹配数/总数"]
    F --> H["defer Close() 清理后返回退出码<br/>写失败 exit 2，其余 exit 0"]
```

### FR-01: [P0] 筛选参数与组合规则

`filters` 及其别名 `capabilities` 使用独立的 `flag.FlagSet`（`flag.ContinueOnError`）解析子命令参数，复用现有 `parseFlags`（保持 `loctl: <err>` 前缀、usage 输出和 `-h/--help` 返回 `exitOK` 的契约）。不再调用 `parseNoArgCommand` 拒绝全部 flag，但仍拒绝任何位置参数。

**参数清单**（所有筛选参数均**同时注册短选项与长选项**，双名绑定同一底层变量，支持 `-n pdf` 与 `--name pdf` 任意混用；下文规则中的 `--xxx` 长名均同时适用于其短选项）：

| 参数（短, 长） | 类型 | 默认值 | 匹配目标 | 匹配规则 |
| --- | --- | --- | --- | --- |
| `-n, --name` | string（逗号分隔多值） | `""`（不启用） | `FilterView.Name`、`FilterView.UIName` | 去首尾空白后，大小写不敏感的**子串**匹配（任一字段命中即算该值命中）；多值间 OR |
| `-s, --service` | string（逗号分隔多值） | `""`（不启用） | `FilterView.DocumentService` | **内置别名精确映射优先**，未命中别名时回退为对 `DocumentService` 的**大小写不敏感子串**匹配；多值间 OR。别名表见 §5.1 |
| `-x, --ext` | string（逗号分隔多值） | `""`（不启用） | `FilterView.Extensions`、`FilterView.Type` | 每个值直接复用 `uno.NormalizeFormat`（`strings.ToLower(strings.TrimLeft(strings.TrimSpace(s), "."))`，与 `convert --format` 的 `matchesFormat` 同一函数）规范化，与同样经 `NormalizeFormat` 处理的 `Extensions` 元素或 `Type` **精确相等**；规范化后为空的段（如 `.`、`..`）与空白段一并忽略；多值间 OR |
| `-i, --import` | bool | `false` | `FilterView.Import` | 为 `true` 时要求 `Import == true`；传 `--import=false`（或 `-i=false`）表示不启用该筛选开关 |
| `-E, --export` | bool | `false` | `FilterView.Export` | 为 `true` 时要求 `Export == true`；传 `--export=false`（或 `-E=false`）表示不启用该筛选开关 |
| `-d, --default` | bool | `false` | `FilterView.Default` | 为 `true` 时要求 `Default == true`（即 LO 默认 Filter 标志） |

**短选项分配约束（重要）**：
- **刻意避开全局短选项 `-e`/`-t`/`-v`**：`-e` 已全局绑定 `--endpoint`。若 `filters` 把 `-e` 分配给 `--ext`，用户一旦把全局参数误放在子命令后（`loctl filters -e 127.0.0.1:2002`），`-e` 会把 IP:端口当扩展名吞掉并静默返回 0 匹配；而保留 `-e` 未定义则能立即报 `flag provided but not defined: -e` 帮用户纠正位置。同理避开 `-t`、`-v`。故 `--ext` 短选项用 **`-x`**（取 `eXt`），`--export` 短选项用 **`-E`**（大写，避开 `-e` 且不占用 `-x`）。
- 子命令内短选项集合为 `{n, s, x, i, E, d, o}`（外加 `-h` 帮助），互不重复（Go `flag` 区分大小写，`E` 与未使用的 `e` 不冲突，注册时仍须确保无重复注册 panic）。
- **与 `convert -n` 的语义差异须在 help 写明**：`filters -n` 是模糊子串筛选名称，而 `convert -n` 是精确指定 FilterName，避免老用户凭肌肉记忆误解。

> 关于布尔 flag 的 `=false` 语义：采用 Go `flag` 包的自然语义（值为 `false` 即该筛选开关未开启），**不引入**“传 `=false` 表示排除该能力”的隐式反向语义，避免使用者误读。只需支持“只筛导入/只筛导出”的正向过滤即可满足核心场景。

**组合与边界规则**：

1. **跨维度 AND**：一条 Filter 必须同时满足所有已启用的筛选参数才会保留。例如 `--name pdf --service writer --export` = (`Name` 或 `UIName` 含 `pdf`) **且** `DocumentService == com.sun.star.text.TextDocument` **且** `Export == true`。
2. **同参数多值 OR（逗号分隔）**：`--service writer,calc` 命中 `writer` 别名或 `calc` 别名的并集；`--ext pdf,html` 表示匹配 `pdf` 或 `html`。同一 flag 重复出现时按 Go `flag` 包标准行为取最后一次值（last-wins），多值诉求通过逗号表达，与项目现有 `--passwords` 等参数风格一致。
3. **显式空值拒绝（Fail Fast）**：若用户显式传入了 `--name ""`、`--service " "`、`--ext ","` 或 `--ext "."`（`"."` 经 `NormalizeFormat` 去前导点后也是空串）这类“按各自规则规范化并去除空段后没有任何有效值”的参数（区别于“根本没传这个 flag”），判定为用法错误：stderr 输出 `loctl: filters: --<flag> value must not be empty`（无论用户使用短选项还是长选项传入，错误消息中的 flag 名统一用规范长名 `name`/`service`/`ext`），返回 `exitUsage(1)`，**不连接/启动 LibreOffice**。这样可防止脚本中 `$FMT` 变量未定义时意外退化成全量打印 252 条，也避免空扩展名误命中空 `Type` 的记录。
   - 实现提示：判断“是否显式传入”可通过 `fs.Visit` 记录已设置 flag 集合实现（注意 `-n` 与 `--name` 任一出现都会写同一变量，`Visit` 回调需同时识别短名与长名）；逗号分隔列表中的纯空白段（如 `pdf,,html`）忽略空段后仍有有效值则合法。
4. **执行顺序与校验前置**：所有 flag 解析、`-o` 合法性校验、显式空筛选值校验、位置参数拒绝，必须全部在 `newConverter` 调用**之前**完成。参数错误不得拉起本地 `soffice` 进程或尝试连接远程端点。
5. **位置参数拒绝**：若解析后 `fs.NArg() > 0`，报错 `loctl: filters accepts no arguments, got %q`（沿用原 `parseNoArgCommand` 文案格式）并返回 `exitUsage(1)`，同时输出 `filtersUsage()`。
6. **排序与快照只读**：结果顺序保持 `Capabilities().Filters` 原有相对顺序（上游已按 `Name` 字典序排序，见 `internal/uno/capabilities.go`），**不原地排序或修改 `caps.Filters` 底层数组**，过滤结果写入新分配的切片。不提供 `--sort` 参数，保证输出确定性、可重复、可 `diff`。

### FR-02: [P0] 输出格式 `-o, --output` 与可扩展渲染结构

- 注册 `-o` 与 `--output` 两个名字绑定同一变量（沿用 `main.go` 中 `endpoint`/`e` 双注册的既有写法），默认值为 **`table`**（§8.1 已确认）。
- 合法取值（共 4 种）：`table`、`plain`、`json`、`csv`。解析时去首尾空白并转小写（`JSON`、`Table`、`CSV` 均可识别）。
- **非法取值**：如 `-o yaml`、`-o xml`、`-o ""`，stderr 输出 `loctl: filters: invalid --output %q (want table, plain, json, or csv)`，返回 `exitUsage(1)`，且在 `newConverter` 之前失败。
- **短选项无冲突说明**：`-o` 属于 `filters` 自己的 `FlagSet`，与 `batch` 子命令的 `-o/--outdir`、全局 `-e/--endpoint` 互不干扰；全局参数仍须放在子命令之前（如 `loctl --remote -e 127.0.0.1:2002 filters -o csv`）。

四种格式的精确定义（四者共用同一份过滤后结果集）：

| 格式 | 定位 | 表头 | 列分隔与排版 | 字段与内容 |
| --- | --- | --- | --- | --- |
| `table` | 人眼在终端阅读（默认推荐） | 有：`Name`、`UIName`、`Service`、`Type`、`Flags`、`Extensions` | 标准库 `text/tabwriter`（建议 `minwidth=0, tabwidth=8, padding=2, padchar=' ', flags=0`），**必须 `Flush()` 并检查错误**；不画竖线边框 | 6 列，与原字段语义一致：`Name`、`UIName`、`DocumentService`、`Type`、`filterFlags(f)`、`strings.Join(Extensions, ",")`；**不截断任何字段**，每行一条记录 |
| `plain` | 普通文本打印 / 管道与脚本处理 | 无 | 每行 6 个字段用**单个 `\t`** 直接拼接（不做宽度填充），行尾 `\n`；无空行、无前后修饰 | 与 `table` 完全相同的 6 列内容与顺序，形成干净的 TSV 流，可直接 `cut -f1`、`awk -F'\t'` |
| `csv` | CSV 表格数据导出（Excel/Numbers/表格软件或 CSV 工具消费） | 有，与 `table` 相同的 6 个表头列名，用英文逗号分隔 | 标准库 **`encoding/csv`**（`csv.NewWriter`），遵循 RFC 4180 引号转义，行尾 `\n`（`UseCRLF` 保持默认 `false`），UTF-8 **无 BOM**；写完全部行后**必须调用 `Flush()` 并检查 `Error()` 的返回值** | 数据列与 `table`/`plain` 完全相同（`Name`、`UIName`、`DocumentService`、`Type`、`filterFlags(f)`、`strings.Join(Extensions, ",")`），每行一条记录。含逗号的 `Flags`/`Extensions`/`UIName` 由 `csv.Writer` 自动加双引号包裹，**严禁手写 `strings.Join(cols, ",")` 拼 CSV** |
| `json` | 结构化数据 / 程序集成 / 落盘存档 | 不适用（数组元素） | `encoding/json`：`SetIndent("", "  ")`（2 空格缩进），`SetEscapeHTML(false)`（`UIName` 中的 `&`、`<`、`>` 不转义为 `\uXXXX`），末尾带换行 `\n` | 输出 JSON **数组**（非 envelope 包装对象），元素字段见下 |

**`csv` 格式补充约束**：
- 表头固定 6 列：`Name,UIName,Service,Type,Flags,Extensions`（与 `table` 表头一致；写表头本身也要走 `csv.Writer.Write` 而非 `Fprintln`，保证所有列输出路径统一）。
- **缓冲错误必须经 `Flush` + `Error` 捕获**：`csv.Writer` 内部带缓冲，调用 `Write` 时通常只写进内存缓冲而不触发底层 IO 错误；若漏掉 `Flush()` 后的 `Error()` 检查，重定向到磁盘写满的文件会静默返回退出码 `0` 并产出 0 字节或半截文件。
- 不输出 UTF-8 BOM（避免程序用 `csv.ReadAll` 读取时首列表头被加上 `\ufeff` 前缀），与项目现有 UTF-8 纯文本输出一致。

**可扩展渲染分发要求（工厂模式 vs `switch case` 的落地约束）**：
1. **筛选与渲染解耦**：`cmdFilters` 主流程只负责「解析校验参数 → 获取 `Capabilities` → 内存筛选出 `[]loconvert.FilterView` → 按输出格式调用渲染器写入缓冲 → 写 stdout / stderr 摘要」，主流程内不得散落各格式的字符串拼接细节。
2. **统一渲染函数签名**：每种格式封装为一个职责单一的渲染函数，采用统一签名（建议形如 `func renderXxx(w io.Writer, filters []loconvert.FilterView) error`，或写入调用方提供的 `io.Writer` 并返回 `error`），内部自行完成 `Flush`（`tabwriter`/`csv.Writer`）并返回 `error`，由统一调用点捕获错误映射为 `exitFailed(2)`。
3. **本期采用 `switch case` 集中分发，不上工厂注册框架**：在单一入口函数（如 `renderFilters(format string, w io.Writer, filters []loconvert.FilterView) error`）内用 `switch format` 的 4 个 `case` 分发到上述 4 个独立渲染函数，与参数校验共用的合法格式集合保持单一事实来源（避免校验通过了一个格式但 `switch` 漏写 `case`；`default` 分支兜底返回非法格式错误）。**新增一种输出格式时，只需新增 1 个渲染函数 + 在 `switch` 加 1 个 `case` + 更新合法值清单与 help/文档**，无需改动筛选逻辑或 `cmdFilters` 主流程。为什么不本期引入工厂注册表见 §4.1 方案对照。

**`json` 元素字段契约**（显式指定 PascalCase `json` tag，与现有 `loctl extract` 输出 `{"Name":...,"Text":...}` 的 PascalCase 风格保持一致，同时固定 JSON 契约不随 Go 字段重命名漂移）：

| JSON 键 | 类型 | 来源/约束 |
| --- | --- | --- |
| `Name` | string | `FilterView.Name` |
| `UIName` | string | `FilterView.UIName` |
| `DocumentService` | string | `FilterView.DocumentService` |
| `Type` | string | `FilterView.Type` |
| `Import` | boolean | `FilterView.Import` |
| `Export` | boolean | `FilterView.Export` |
| `Default` | boolean | `FilterView.Default` |
| `Extensions` | string 数组 | `FilterView.Extensions`；为空/nil 时必须序列化为 `[]`，**禁止输出 `null`** |

> 为什么 JSON 不输出 `Flags` 字符串而保留 `Import`/`Export`/`Default` 三个布尔值：布尔字段是结构化数据的本征表达，便于 `jq 'map(select(.Export and .Default))'` 直接判断；文本格式的 `Flags` 拼串（`IMPORT,EXPORT,DEFAULT`）复用现有 `filterFlags()`，保证 `TestFilterFlags` 无需修改。

### FR-03: [P0] stdout 与 stderr 职责分离、空匹配行为

1. **stdout 只写数据**：四种格式下，stdout 均只包含对应格式的 Filter 结果内容，不包含 `runtime:` 行、`filters: N` 行、“无匹配”提示、进度或错误文案。
2. **stderr 输出诊断摘要**：成功获取 `Capabilities()` 后，向 stderr 输出一行简明摘要（建议格式：`loctl: filters: runtime <ProductName> <Version> (endpoint <Endpoint>), matched <M>/<Total> filters`）。
   - 用户在终端直接执行 `loctl filters` 时，终端同时展示 stdout 与 stderr，因此依然能看到“数据来自哪个 LO 实例/版本、共多少条、筛出多少条”。
   - 当用户执行 `> filter.json`、`> filters.csv` 或 `| jq` 时，stderr 仍显示在终端供人确认，而落盘/进管道的 stdout 保持 100% 纯净。
   - 若用户主动把 stderr 也重定向到文件（如 `2>&1`），属于用户显式合并流的行为，不在本需求约束内。
3. **0 匹配（空结果）行为**：
   - **退出码为 `exitOK`（0）**：空匹配是正常的查询结果，不等同于命令执行失败（采用 `kubectl get` 空结果返回 0 的惯例，而非 `grep` 的 1）。
   - `json`：stdout 输出格式化后的空数组 `[]`（含末尾换行），**严禁输出 `null`**。
   - `table`：stdout 输出表头行后正常 `Flush()`（即一张只有表头的表，方便重定向到文件后仍知各列含义）。
   - `csv`：stdout 仅输出表头一行（`Name,UIName,Service,Type,Flags,Extensions\n`）并完成 `Flush()`（方便表格软件打开空结果时仍显示列名）。
   - `plain`：stdout 不输出任何字节（0 字节文件）。
   - stderr 摘要行正常输出 `matched 0/<Total> filters`，不额外打印模拟错误的告警行，避免干扰。

### FR-04: [P0] 文件重定向支持与写入错误处理

1. **原生支持标准重定向与管道**：
   - `loctl filters -o json > filter.json`：stdout 全量写入文件，内容为合法 JSON。
   - `loctl filters -o table > filters.txt`、`loctl filters -o plain > filters.tsv` 与 `loctl filters -o csv > filters.csv`：同样生成纯净内容文件。
   - `loctl filters -E -o json | jq '.[].Name'`：管道消费无前言干扰。
   - 文件不存在时由 shell 负责创建，已存在时由 shell `>` 截断或 `>>` 追加；文件权限/路径错误由 shell 自身报错，CLI 无需介入文件打开逻辑。
   - 输出格式完全由 `-o/--output` 决定，**不检查也不猜测 stdout 重定向目标的文件名后缀**（例如重定向到 `filters.csv` 文件时，仍需显式传 `-o csv` 才会输出 CSV 格式）。
2. **完整检查写入链路错误**：
   - 渲染函数内部的序列化、`tabwriter.Writer.Flush()`、`csv.Writer.Flush()` + `csv.Writer.Error()` 返回的 `error` 都必须检查并向上传递（不得再用 `_, _ =` 丢弃错误；stderr 自身诊断打印的错误仍可按现状忽略，避免递归报错）。
   - 任一格式化/序列化/Flush 失败，以及最终内存缓冲 `Write` 到 stdout 失败（如 `ENOSPC`、底层 pipe 写入错误）：向 stderr 输出 `loctl: filters: write output: <err>`，返回 `exitFailed(2)`，不再继续输出。
   - 失败返回前，`defer closeConverter(c)` 仍正常执行，确保本地 Standalone LibreOffice 子进程与临时 profile 被回收（`Close` 自身报错按现有 `closeConverter` 逻辑打 stderr，不覆盖已确定的非零退出码）。
3. **内存缓冲后一次落盘**：先完成过滤并在内存 buffer（如 `bytes.Buffer`）中完成所选格式的全部渲染（含 `tabwriter.Flush`、`csv.Flush` 与 JSON 末尾 `\n`），确认渲染 `error == nil` 后，再一次性 `Write` 到 `os.Stdout` 并检查写入字节数与 error。这样即使渲染中途失败，stdout 也不会残留半个 JSON 或半张 CSV 表；数百条记录仅数百 KB，内存缓冲成本可忽略。

### FR-05: [P1] 帮助信息、别名与文档同步

1. **别名一致性**：`capabilities` 与 `filters` 走同一个 `cmdFilters` 入口，支持完全相同的筛选参数、`-o/--output` 和重定向行为。使用别名执行时，错误前缀与 stderr 摘要中的命令名仍统一用 `filters`（与现状 `cmdFilters` 中 `loctl: filters:` 前缀一致）。
2. **`filtersUsage()` 更新**：
   - Usage 行改为 `Usage:\n  loctl filters [flags]`（保留 `Usage:\n  loctl filters` 前缀，现有 `main_test.go` 的 `strings.Contains` 断言继续通过）。
   - 保留 `Aliases:\n  capabilities`、`-h, --help`、`List available import/export filters.` 及全局参数须前置的 `Notes`（保留原句 `Global flags such as -e/--endpoint and -t/--timeout must precede the`，保证 `TestFiltersUsage` 全绿）。
   - Flags 区以 `-n, --name` 这种「短, 长」并排格式列出全部参数（沿用 `main.go` 现有 `  -f, --format F` 帮助排版风格），写明 `-n, --name` 匹配 `Name/UIName` 子串、`-s, --service` 支持 `writer/calc/impress/draw` 别名及子串回退、`-x, --ext` 匹配扩展名/Type（注明不用 `-e` 因其保留给全局 `--endpoint`）、`-i, --import`/`-E, --export`/`-d, --default` 含义、`-o, --output` 四选一（`table|plain|json|csv`）及默认值。
   - 增加 `Examples:` 区块，包含 §5.3 的示例（其中明确写出 `loctl filters -o json > filter.json` 与 `loctl filters -o csv > filters.csv`）。
3. **全局帮助与包注释**：`cmd/loctl/main.go` 顶部 `Usage` 注释中的 `loctl [global flags] filters` 改为 `loctl [global flags] filters [flags]`；`usage()` 文本中 `filters` 行的说明补充 `[flags]` 及简述，保持各命令行风格对齐。
4. **文档与技能同步（当前有效文档必须一致）**：
   - `README.md` 与 `README.zh-CN.md`：保持两份 README 同步原则，在 `loctl filters` 示例附近补充常用筛选（含短选项示例）与 `-o json > filter.json`、`-o csv > filters.csv` 示例。
   - `skills/loctl/SKILL.md`：更新 `filters` 子命令说明（当前第 60、66、128 行附近），写明全部短/长参数、`-o` 四种格式、重定向到 JSON/CSV 的正确命令与 stdout/stderr 约定，示例不得出现 `glctl`。
   - `skills/loctl/guides/commands.md`：更新 `### filters` 专节（当前第 133 行附近），删去旧“输出包含 Runtime 行”的过时描述，改为说明 Runtime 摘要走 stderr、stdout 仅数据，并列出短/长筛选参数、`-o table|plain|json|csv` 与落盘示例。
   - `CHANGELOG.md`：在 `[1.0.0] - 未发布` 的 `新增（Added）`（或变更条目区）追加 `loctl filters` 筛选（短/长参数）、四种输出格式、stdout/stderr 分离的说明，并注明默认输出对齐方式的变化。
   - `docs/prd/prd-001-fr-ac.md`：不改写历史 FR-11 / AC-005 / AC-011 原文与编号；按该文件末尾既有“补记”表格惯例追加一条补记，说明 `filters` 已支持筛选参数与 `-o table|plain|json|csv`、stdout 仅输出数据。

## 4. 产品方案

### 4.1 关键决策与方案对照

| 决策点 | 方案 | 优点 | 缺点 | 结论 |
| --- | --- | --- | --- | --- |
| “按某类（文档类型）筛选”如何匹配 `DocumentService` | **A. 内置别名精确映射 + 未命中回退子串匹配** | 输 `writer`/`calc`/`impress` 必中（解决真实 Service 名不含这些词的问题）；输完整 UNO 名、冷门模块词（如 `chart`）也能中；无需维护穷举表 | 别名映射表需覆盖最常用的几个名称并在测试中锁定 | **采纳（推荐）** |
| 同上 | B. 纯 `DocumentService` 子串匹配 | 零别名表、实现最简单 | **实测会漏**：`writer` 匹配不到 `com.sun.star.text.TextDocument`，`calc` 匹配不到 `...SpreadsheetDocument`，`impress` 匹配不到 `...PresentationDocument` | 否决 |
| 同上 | C. 仅接受完整 UNO Service 名精确匹配 | 零歧义、零映射 | 用户需手敲/查询 32+ 字符的 `com.sun.star.text.TextDocument`，违背“直觉易用”原则 | 否决 |
| 输出格式参数名 | **A. `-o, --output <table\|plain\|json\|csv>`** | kubectl/docker 通用心智；不占用 `filters` 的 `--format`；短选项 `-o` 在 `filters` 下无冲突 | 与 `batch -o`（outdir）含义不同，但因 FlagSet 隔离且子命令语境不同，不会混淆 | **采纳（推荐）** |
| 输出渲染分发方式（可扩展性） | **A. `switch case` 集中分发 + 每种格式独立渲染函数（统一签名 `func(io.Writer, []FilterView) error`）** | 4~6 种内置固定格式下最直观，无注册器/接口工厂样板，编译期即可看清全部分支；新增格式只加 1 个 `case` + 1 个渲染函数；天然契合 AGENTS.md YAGNI/Simplicity 原则 | 格式数量膨胀到几十种且需运行时插件动态挂载时，`switch` 会显得集中（当前无此场景） | **采纳（推荐）** |
| 同上 | B. 工厂模式（`Renderer` 接口 + `map[string]Renderer` 工厂注册表 / `NewRenderer(format)`） | 面向接口编程，支持外部包通过 `Register("yaml", ...)` 在 `init` 中动态注册格式；新增格式无需改动分发函数本身 | 当前格式为编译期固定的 4 种内部枚举值，没有第三方动态注册需求；引入接口、工厂构造函数和 map 查找属于薄抽象，增加理解与测试成本 | 备选（本期不采用；若未来格式开放外部插件再演进） |
| 同上 | C. 在 `cmdFilters` 内直接堆砌 `if/else` 内联拼接各格式字符串 | 文件数最少 | 主流程混杂参数解析、筛选、4 套格式化细节，违背单一职责，难以独立单测各格式边界（CSV 转义/Flush 等） | 否决 |
| 筛选参数短选项分配 | **A. `-n/-s/-x/-i/-E/-d/-o`，避开全局 `-e/-t/-v`** | 所有参数均有短长双形式；保留子命令后误传 `-e` 时立即报“未知 flag”的防错保护，避免 endpoint 被当扩展名静默吞掉 | `--ext` 短选项为 `-x`、`--export` 为 `-E` 而非首字母小写 `e`（已在 help 明确列出） | **采纳（推荐）** |
| 同上 | B. `--ext` 用 `-e`、`--export` 用 `-E` | `-e` 看着像 `ext` 首字母 | `loctl filters -e host:port`（误把全局 endpoint 后置）会被当作扩展名查询并退出 0 返回空结果，掩盖用户参数位置错误 | 否决 |
| 同上 | B. `--format` 表示输出格式 | 部分 CLI 使用 | 与本项目 `convert --format`（目标文档格式 pdf/docx）概念冲突；且若用 `--format` 筛文档格式又会和“输出 json”打架 | 否决 |
| 文件输出方式 | **A. 纯数据 stdout + shell `>`/`>>` 重定向** | 符合 Unix 哲学与 `loctl extract` 现状；天然支持管道、`>>` 追加；跨平台零差异；stdout/stderr 分离后 `filter.json` 100% 纯净 | 用户需写全 `-o json`（由文档/help 示例明确引导） | **采纳（推荐）** |
| 同上 | B. 按 `>` 目标文件名后缀自动切 JSON | 用户只敲 `> filter.json` 看似省事 | CLI 无法可靠跨平台获知重定向文件名（管道/软链场景失效）；隐式行为反直觉 | 否决 |
| 同上 | C. 新增 `--output-file F` 参数由 CLI 自己建文件 | 不依赖 shell | 与 `>` 重定向形成两套文件写入/错误语义；需额外处理文件权限、覆盖确认、`.json` 后缀推断规则，YAGNI | 否决（本期） |
| Runtime 元信息去向 | **A. 统一写 stderr** | 终端直跑仍可见；重定向/管道 stdout 完全纯净；JSON 无需外包一层 envelope，`jq '.[]'` 直接可用，与 `loctl extract` 纯数组一致 | 若旧脚本解析首行 `runtime:` 会受影响（旧 stdout 格式未承诺稳定机器契约，且 v1.0 未发布） | **采纳（推荐）** |
| 同上 | B. 保留在 stdout 顶部 | 肉眼看单文件时有上下文 | 直接破坏 `> filter.json` 与管道 JSON 解析（本次核心痛点之一） | 否决 |
| 同上 | C. JSON 改为 `{runtime, filters}` 对象，text 保留在 stdout | JSON 自包含 runtime 信息 | 各格式结构不再同构；偏离 `loctl extract` 纯数组惯例；`> filter.txt` 仍被污染 | 否决 |
| 0 匹配退出码 | **A. 退出 0 + 空结果（`[]`/表头/空输出）** | 脚本 `set -e` 下不会因“格式暂不支持”误判为 CLI 崩溃；结果本身即可判断数量（`jq length == 0`） | 习惯 `grep -q` 退出码判断的用户需改用 `jq`/长度判断 | **采纳（推荐）** |
| 同上 | B. 退出非 0（如 2 或专用码） | 可仅凭退出码判断格式是否存在 | 与“执行失败/LO 异常”混用退出码，破坏现有退出码 0/1/2/4 语义 | 否决 |

### 4.2 为什么筛选字段这样选（场景 → 字段推导）

结合引擎真实的 `ResolveFilter` 解析逻辑（`internal/uno/filter.go`）与 CLI 使用链路，筛选字段建议的推导依据如下：

- **使用者查 `filters` 的终点，几乎总是为了给 `convert`/`batch` 填对参数或判断“能不能转”**：
  - `convert -n <FilterName>`（`--filter`）→ 按 `Name` **精确、区分大小写**匹配，且必须 `Export=true`、`DocumentService` 与已加载文档服务匹配。
  - `convert -f <format>`（`--format`）→ 规范化（小写、去前导 `.`）后匹配 **`Extensions` 或 `Type`**，且 `Export=true`、服务匹配；多候选按 `Default` 等消歧，仍歧义则报 `ErrAmbiguousFilter`。
- 因此建议的筛选参数直接围绕这条决策链设计：
  1. **`--name`（找 `-n` 要填的名字）**：人记得的往往是 `pdf`、`html`、`ooxml`、`word` 这类片段或界面上的英文 UI 名，不可能精确背出 `writer_pdf_Export` 的大小写。所以用**大小写不敏感子串匹配**，同时搜 `Name` 和 `UIName`（两者都是“名字”，避免用户纠结该搜哪个字段而多记一个 flag）。
  2. **`--service`（回答“某类文档”）**：对应引擎里的 `DocumentService`。引擎判断一个 Filter 能不能处理某文档，核心就是看 `DocumentService` 是否匹配已加载文档的服务（`matchesDocumentService`）。所以“按类别筛”最准确、最不会误导的维度就是 `DocumentService`，而不是含义模糊的内部 `Type` 字符串。
  3. **`--ext`（回答“这个格式能不能读/写、`-f` 能不能填”）**：直接对齐 `convert -f` 的匹配口径（`Extensions` 或规范化 `Type`），且自动容忍用户输入 `.pdf`（带点）或 `PDF`（大写）。用户在脚本里写 `loctl filters --ext docx --service writer --export` 就能立即验证目标环境是否支持导出 docx。
  4. **`--import` / `--export`（方向过滤）**：LO 的 FilterFactory 里大量 Filter 只用于导入（Import）不能导出（Export）。而 `convert`/`batch` 的产出依赖 `Export=true`。提供 `--export` 一键砍掉纯导入噪声，是提升信噪比最直接的手段。
  5. **`--default`（低成本增强）**：映射 LibreOffice 过滤器位标志 `SfxFilterFlags::DEFAULT`（各文档模块的原生 ODF 默认格式，如 `writer8`/`calc8`/`impress8`）。遇到 `.odt`/`.ods`/`.odp` 等同时存在标准 ODF 与 Flat XML 候选的扩展名时，`--ext odt --export --default` 能直接显示引擎自动消歧第一优先级（`FilterDefault`）偏好的候选（注意 `pdf`/`docx`/`html`/`xml` 等外部格式不带 `DEFAULT` 标志，实测 LO 26.8.3.1 仅 10 个 ODF 原生过滤器含该标志）。
- **刻意不建议的字段**：
  - 不建议单独做 `--type` 去匹配 `FilterView.Type`：`Type` 是 UNO TypeDetection 内部标识（如 `writer8`），对普通用户是黑盒，且 `--ext` 已经覆盖了 `Type` 的有效匹配面；单独做 `--type` 还会与“文档类别（`--service`）”、“输出格式（`-o`）”三者名字打架。
  - 不建议做 `--regex`：子串 + 逗号多值 OR + 类别筛选组合已能覆盖“批量匹配某几类”的场景；正则易写错、报错处理繁琐，非核心诉求。

### 4.3 关于 `loctl filters > filter.json` 的预期对齐

用户提出“采用类似于 `glctl filters > filter.json` 的形式”输出到文件。需要在使用引导上明确一个预期：

- **输出 JSON 文件的标准用法是 `loctl filters -o json > filter.json`**（显式指定 `-o json`，落盘即为纯 JSON）。
- 若只执行 `loctl filters > filter.json`，因为默认格式是 `table`（§8.1 已确认），文件里保存的将是表格文本而不是 JSON。
- 之所以坚持显式 `-o json` 而不根据 `.json` 后缀猜测，是因为 Unix 下 stdout 只是一根 fd：它可能来自管道、已打开文件的任意偏移位置、终端设备或被多层脚本包装，CLI 去读 `fd` 指向的路径再猜格式属于不可靠的平台 hack，也会让用户无法把非 JSON 内容重定向进任意后缀的日志文件。配合 `--help` 示例与 README 明示，用户一次即可记住 `loctl filters -o json > filter.json`。

## 5. 关键规格与示例

### 5.1 `--service` 友好别名表与回退规则

匹配时先将每个逗号分隔值去首尾空白并转小写，按下表判断：

| 用户输入（小写后） | 精确匹配的 `DocumentService` | 说明 | 是否依赖内置别名（否则子串会漏） |
| --- | --- | --- | --- |
| `writer` | `com.sun.star.text.TextDocument` | LibreOffice Writer（文字/Word 类文档） | **是**（Service 里只有 `text` 没有 `writer`） |
| `calc` | `com.sun.star.sheet.SpreadsheetDocument` | LibreOffice Calc（表格/Excel 类文档） | **是**（Service 里是 `sheet`/`Spreadsheet` 没有 `calc`） |
| `sheet` | `com.sun.star.sheet.SpreadsheetDocument` | Calc 的显式别名（与回退子串结果一致） | 否（子串 `sheet` 亦可命中） |
| `impress` | `com.sun.star.presentation.PresentationDocument` | LibreOffice Impress（演示/PPT 类文档） | **是**（Service 里只有 `presentation`） |
| `draw` | `com.sun.star.drawing.DrawingDocument` | LibreOffice Draw（绘图类文档） | 否（子串 `draw` 亦可命中，精确别名语义更直观） |

**回退规则**：当某个值**不等于**上表任意左列时，不对该值做别名转换，而是直接对每条 Filter 的 `DocumentService` 做**大小写不敏感的子串匹配**。由此自然获得以下能力，无需额外配置：

- 传完整 UNO 服务名：`--service com.sun.star.text.TextDocument` → 精确命中对应字符串。
- 传其他模块子串：`--service chart` → 命中 `com.sun.star.chart.ChartDocument` 等包含 `chart` 的服务；`--service spreadsheet` → 命中 `SpreadsheetDocument`。

> 约束：别名表只保留经代码库与运行时实证的核心映射（上表 5 项），不臆造未实测的 UNO 服务全名（如 Math/Base 的内部服务字符串不硬编码进别名表，交给回退子串处理）。SPEC 阶段如需增补 `math` 等别名，须先在 LO 26.8.3.1 与 26.2.7.2 实测确认 `DocumentService` 返回值。

### 5.2 输出示例（字段值基于测试夹具风格示意，实际以所连 LO 快照为准）

假设执行 `loctl filters --name pdf --service writer --export -o table` 筛出 1 条：

- **stdout**（示意经 `tabwriter` 列宽对齐后的形态，各列左边缘对齐、列间距 ≥2 空格）：

```text
Name               UIName                        Service                        Type               Flags            Extensions
writer_pdf_Export  PDF - Portable Document Format com.sun.star.text.TextDocument  writer_pdf_Export  EXPORT,DEFAULT   pdf
```

- **stderr**：

```text
loctl: filters: runtime LibreOffice 26.8.3.1 (endpoint 127.0.0.1:2002), matched 1/252 filters
```

同一查询执行 `-o plain` 的 **stdout**（`\t` 分隔、无表头）：

```text
writer_pdf_Export	PDF - Portable Document Format	com.sun.star.text.TextDocument	writer_pdf_Export	EXPORT,DEFAULT	pdf
```

同一查询执行 `-o json` 的 **stdout**：

```json
[
  {
    "Name": "writer_pdf_Export",
    "UIName": "PDF - Portable Document Format",
    "DocumentService": "com.sun.star.text.TextDocument",
    "Type": "writer_pdf_Export",
    "Import": false,
    "Export": true,
    "Default": true,
    "Extensions": [
      "pdf"
    ]
  }
]
```

同一查询执行 `-o csv`（或短选项写法 `loctl filters -n pdf -s writer -E -o csv`）的 **stdout**（含逗号的 `Flags` 字段被 `csv.Writer` 自动加双引号包裹）：

```csv
Name,UIName,Service,Type,Flags,Extensions
writer_pdf_Export,PDF - Portable Document Format,com.sun.star.text.TextDocument,writer_pdf_Export,"EXPORT,DEFAULT",pdf
```

若某条 `UIName` 为 `PDF, "Portable" Export`，则该行第 2 列在 CSV 中输出为 `"PDF, ""Portable"" Export"`（用标准 `encoding/csv` 读取后原样还原）。

### 5.3 `--help` 中建议提供的 Examples

```text
Examples:
  # Filter by document category and export direction (-s/-E short for --service/--export)
  loctl filters --service writer --export
  loctl filters -s writer -E

  # Find filters by name fragment (-n) or extension (-x)
  loctl filters -n pdf -E
  loctl filters -x .html -s writer

  # Save JSON or CSV to a file (format is chosen by -o, not the filename)
  loctl filters -o json > filter.json
  loctl filters -o csv > filters.csv
  loctl filters -E -o json | jq -r '.[].Name'

  # Plain TSV output for cut/awk
  loctl filters -s calc -E -o plain | cut -f1
```

## 6. 非功能性需求

### 6.1 性能要求

- 过滤与格式化在内存中完成，针对 250~1000 条 Filter 记录，纯过滤+格式化+序列化耗时 `< 10ms`（不包含 `newConverter`/`Capabilities()` 获取快照的既有耗时）。
- 筛选不增加任何额外的 UNO 方法调用、不触发 `RefreshCapabilities()`，每次 `filters` 执行仍只走既有的单次 `Capabilities(ctx)` 快照读取。

### 6.2 安全与资源清理要求

- 参数校验失败、能力获取失败、输出写入失败时，凡已创建的 `Converter` 实例都必须通过 `defer closeConverter(c)` 正常关闭，保证 Standalone 本地 LibreOffice 子进程退出、临时 staging/profile 目录被清理。
- `filters` 不涉及密码或文档内容，输出字段仅限现有能力表公开字段，不新增敏感信息暴露面；错误信息不得包含环境变量敏感值。

### 6.3 兼容性要求

- **命令与全局参数契约不变**：`filters` 主名与 `capabilities` 别名保留；全局参数（`--remote`、`-e/--endpoint`、`--ssh-*`、`-t/--timeout`）仍置于子命令之前，语义不变；`-e/--endpoint` 仍仅在 `--remote` 下生效。
- **退出码契约对齐 `main.go`**：
  - `0`：执行成功（含 0 匹配结果）或 `-h/--help`。
  - `1`：子命令参数/取值错误（含非法 `-o`、显式空筛选值、多余位置参数、未知 flag）、全局配置校验失败（`newConverter` 返回配置错误时沿用现有 `failUsage` 返回 1 的逻辑）。
  - `2`：`Capabilities(cmdCtx)` 获取失败（沿用现状返回 `exitFailed`）或 **stdout 写入/序列化/Flush 失败**。
  - `3`（批量部分失败）与 `4`（health 不健康）不在 `filters` 中产生。
- **默认输出变化说明**：裸跑 `loctl filters` 的输出由“`\t` 未对齐文本 + stdout runtime 前言”变为“`tabwriter` 对齐表格 + stderr runtime 摘要”（默认 `table` 已确认）。由于 v1.0.0 尚未发布且旧 stdout 格式未承诺机器解析契约，该变化在 `CHANGELOG.md` 明示；依赖纯文本脚本的使用者应显式使用 `-o plain`（无表头纯 `\t` 数据行）或 `-o json`。
- **SDK 与纯 Go 约束**：保持 `CGO_ENABLED=0` 六平台交叉编译通过；仅用标准库（`flag`、`text/tabwriter`、`encoding/json`、`bytes`、`strings` 等）实现，不新增第三方依赖。

### 6.4 可用性要求

- `loctl filters --help`、`loctl help filters`、`loctl capabilities --help` 均输出更新后的完整帮助并以 `0` 退出，不启动 LibreOffice。
- 未知 flag 报错沿用 `parseFlags` 统一格式：`loctl: flag provided but not defined: -xxx` 后跟 `filtersUsage()`，返回 `1`。
- 帮助文案中的参数命名、字段名称与 `FilterView` / 实际输出列名保持术语一致，不自造未在本文定义的新概念。

## 7. 验收指标

> 以下 Given/When/Then 同时作为单元测试（基于 `withMockConverter` 注入 `fakeConverterClient` 与可控 stdout/stderr writer）与真实 LibreOffice 集成验证的依据。AC 编号从 `AC-301` 起，与既有 PRD 无重叠。

| 场景ID | 验收点 | 前置条件(Given) | 触发动作(When) | 预期结果(Then) |
| --- | --- | --- | --- | --- |
| AC-301 | 默认表格输出与流分离 | mock `Capabilities` 含 3 条不同服务 Filter | 执行 `loctl filters`（不传 `-o` 与筛选参数） | 退出码 `0`；stdout 含表头 `Name`/`UIName`/`Service`/`Type`/`Flags`/`Extensions` 且列对齐、无 `runtime:` 行；stderr 含 runtime 版本与 `matched 3/3` 摘要；converter 被 Close |
| AC-302 | `plain` 格式纯净 TSV | 同上 mock 数据 | 执行 `loctl filters -o plain` | 退出码 `0`；stdout 恰好 3 行、每行 6 个 `\t` 分隔字段、无表头无前言无对齐填充空格；stderr 含摘要行 |
| AC-303 | `json` 格式合法且字段契约完整 | mock 数据含 `UIName` 带 `&`、某条 `Extensions` 为 nil 的记录 | 执行 `loctl filters -o json` | 退出码 `0`；stdout 可被 `json.Unmarshal` 解析为 slice；字段键为 PascalCase 八字段（`Name`/`UIName`/`DocumentService`/`Type`/`Import`/`Export`/`Default`/`Extensions`）；`&` 未被转义为 `\u0026`；nil 的 `Extensions` 序列化为 `[]` 而非 `null`；末尾有换行 |
| AC-304 | `-o` 大小写与长短名兼容 | mock converter 正常 | 分别执行 `--output JSON`、`-o Table`、`-o Plain`、`--output CSV` | 四者均退出 `0`，输出分别等价于 `json`、`table`、`plain`、`csv` |
| AC-305 | 非法 `-o` 前置拦截（不启动 LO） | `newConverter` 替换为计数 mock（记录调用次数） | 执行 `loctl filters -o yaml` 及 `-o ""` | 均退出 `1`；stderr 含 `invalid --output` 与合法取值提示；`newConverter` 调用次数为 `0` |
| AC-306 | `--name` 双字段子串匹配 | mock 含 `Name="writer_pdf_Export", UIName="Portable Document"` 与 `Name="calc8", UIName="PDF Document"` | 执行 `loctl filters --name PDF -o json` | 两条均命中（分别因 `Name` 与 `UIName` 含大小写无关的 `pdf`），输出恰好 2 条 |
| AC-307 | `--service` 友好别名不漏核心模块 | mock 含 `com.sun.star.text.TextDocument`、`com.sun.star.sheet.SpreadsheetDocument`、`com.sun.star.presentation.PresentationDocument` 各 1 条 | 分别执行 `--service writer`、`--service calc`、`--service impress -o json` | 三次分别精确命中对应 TextDocument / SpreadsheetDocument / PresentationDocument 记录，各返回 1 条，不因字面差异返回 0 条 |
| AC-308 | `--service` 完整名与子串回退 | 含多个不同 `DocumentService` 的 mock | 分别执行 `--service com.sun.star.text.TextDocument` 与 `--service spreadsheet` | 前者命中全部 `DocumentService` 为该完整值的记录；后者回退子串匹配命中 `SpreadsheetDocument` 记录 |
| AC-309 | `--ext` 规范化与 Type 匹配 | mock 含 A：`Extensions=["docx"], Type="MS Word 2007 XML"`；B：`Extensions=[], Type="pdf"` | 分别执行 `--ext .DOCX` 与 `--ext PDF -o json` | `--ext .DOCX` 规范化后命中 A（`Extensions` 匹配分支）；`--ext PDF` 规范化后命中 B（`Type` 匹配分支） |
| AC-310 | 方向与默认标志筛选 | mock 含仅 Import、仅 Export、Import+Export 且 Default=true 三类记录 | 分别执行 `--import`、`--export`、`--default`、`--import --export` | `--import` 仅留 `Import=true`；`--export` 仅留 `Export=true`；`--default` 仅留 `Default=true`；`--import --export` 仅留双向皆 true（AND）的记录 |
| AC-311 | 跨维度 AND 与同维度逗号 OR | mock 含 writer/calc 下不同 pdf/html 记录 | 执行 `loctl filters --service writer,calc --ext pdf --export -o json` | 仅返回 `(DocumentService 为 TextDocument 或 SpreadsheetDocument) 且 Extensions/Type 匹配 pdf 且 Export=true` 的记录；其他组合均被排除 |
| AC-312 | 显式空筛选值拦截 | `newConverter` 计数 mock | 分别执行 `--name ""`、`--service " "`、`--ext ","` | 均退出 `1`；stderr 指明对应 flag 值不能为空；`newConverter` 调用次数为 `0` |
| AC-313 | 逗号内空白段/点号容忍与全空拦截 | mock 正常；`newConverter` 计数 mock | 执行 `--ext "pdf, , html"`；另分别测 `--name " , "`、`-x "."`、`-x " . , .. "` | `--ext "pdf, , html"` 忽略空白段，按 `pdf` 或 `html` 过滤成功；其余三种无有效规范化值，退出 `1`、stderr 分别含 `--name`/`--ext value must not be empty`，且不创建 converter |
| AC-314 | 位置参数与未知 flag 拒绝 | 无 | 执行 `loctl filters extra` 与 `loctl filters --no-such-flag` | 均退出 `1`；`extra` 报错含 `accepts no arguments`；未知 flag 报错带 `loctl:` 前缀并输出 usage；均不启动 converter |
| AC-315 | 帮助输出完整且免启动 LO | 无 | 执行 `loctl filters --help`、`loctl help filters`、`loctl capabilities -h` | 均退出 `0`；stderr usage 包含 `Usage:\n  loctl filters`、`Aliases:\n  capabilities`、全部参数的短/长形式（`-n, --name`、`-s, --service`、`-x, --ext`、`-i, --import`、`-E, --export`、`-d, --default`、`-o, --output`）及 `loctl filters -o json > filter.json`、`loctl filters -o csv > filters.csv` 示例；不启动 converter |
| AC-316 | 0 匹配在四种格式下的表现 | mock 正常快照，过滤条件确保 0 命中 | 分别执行 `--name no_such_zzz` 搭配 `-o table`、`-o plain`、`-o json`、`-o csv` | 四者退出码**均为 `0`**；`json` stdout 为 `[]`（非 `null`）且解析后为非 nil 空切片；`table` 仅有表头；`csv` 仅有表头一行 `Name,UIName,Service,Type,Flags,Extensions`；`plain` stdout 为空；stderr 显示 `matched 0/N`；stdout 无提示文案 |
| AC-317 | 重定向落盘为合法 JSON 文件 | 可控测试环境 | 将 `cmdFilters` 的 stdout 重定向（或子进程 `>`）到临时文件执行 `loctl filters -o json > filter.json` | 退出码 `0`；读取 `filter.json` 字节与直接捕获的 stdout 完全一致，且能直接 `json.Unmarshal` 成功（文件内无 `runtime:` 文本） |
| AC-318 | stdout 写入失败返回非零且清理资源 | 注入 stdout 写入必失败的测试对象（生产代码只判 `err != nil` 不区分错误码，采用跨平台等价注错：`cmdFilters` 命令层将 `os.Stdout` 指向 `O_RDONLY` 只读文件句柄注入 `EBADF` 验证完整退出码与 `Close` 联动，`writeFiltersOutput` 函数层用 `errWriter` 注入 `ENOSPC` 验证错误透传）；mock converter 记录 `Close` 调用且 `Close()` 默认返回 `nil` | 分别对 `-o plain`、`-o table`、`-o json`、`-o csv` 执行 | 四者均返回 `exitFailed(2)` 而非 `0`；stderr 含 `write output` 错误信息；`Close` 被调用 1 次 |
| AC-319 | 顺序稳定且不污染原快照 | mock `caps.Filters` 初始按固定顺序排列，预先深拷贝备份 | 连续两次执行带筛选的 `-o json` 并比较 | 两次 stdout 字节完全一致；调用后 `caps.Filters` 的元素内容与顺序与备份完全一致（未被原地重排或修改） |
| AC-320 | 别名 `capabilities` 行为一致 | 同一 mock converter | 分别执行 `loctl filters --service writer --export -o json` 与 `loctl capabilities --service writer --export -o json` | 两次退出码均为 `0` 且 stdout 内容字节级一致 |
| AC-321 | 配置与能力获取失败退出码不回归 | `invalidConfig` 配置；`fakeConverterClient{capsErr: errors.New("probe failed")}` | 分别执行 `loctl filters -o json` | 配置错误仍退出 `1`；能力获取失败退出 `2`，stderr 含 `loctl: filters:` 错误信息且 stdout 为空 |
| AC-322 | 真实 LO 冒烟（26.8.3.1） | 本地可启动 LibreOffice 26.8.3.1 | 运行 `loctl filters --service writer --export -o json > /tmp/f.json && jq length /tmp/f.json` | 退出码 `0`；`jq length` 正常执行且结果 `> 0`；每条 `Export` 均为 `true` 且 `DocumentService` 均为 `com.sun.star.text.TextDocument` |
| AC-323 | 文档与技能同步无遗漏 | 实施与文档同步完成 | 检查 `README.md`、`README.zh-CN.md`、`skills/loctl/SKILL.md`、`skills/loctl/guides/commands.md`、`CHANGELOG.md`、`docs/prd/prd-001-fr-ac.md` 及 `loctl help filters` | 均包含新参数与 `-o json > filter.json`（或 CSV/格式说明）正确示例；中英 README 同步；`commands.md` 已删除“stdout 含 Runtime 行”的旧描述；无 `glctl` 字样（本 PRD 对笔误的说明除外）；历史 AC-011 原文未删改、补记已添加 |
| AC-324 | 完整质量门与交叉编译 | 全部代码与测试完成 | 执行 `make check` 与 `make cross` | lint-config/build/test(race)/cover-check(≥85%)/lint 全部通过（0 lint issues）；六平台 `CGO_ENABLED=0` 交叉编译通过；仅使用标准库、`go.mod` 无新增依赖 |
| AC-325 | `csv` 正常输出与结构 | mock 含 N=3 条 Filter（含多扩展名与 `IMPORT,EXPORT` 等 Flags） | 执行 `loctl filters -o csv` | 退出码 `0`；stdout 可被标准库 `encoding/csv` 的 `ReadAll` 无错解析为 `N+1` 行、每行恰好 6 列；第 1 行为表头 `Name,UIName,Service,Type,Flags,Extensions`；后续每行各列值与 `-o plain` 对应行按 `\t` 切分后的 6 个字段完全一致 |
| AC-326 | `csv` 特殊字符 RFC 4180 转义 | mock 含 `UIName` 为 `PDF, "Portable" Format`、含换行 `Line1\nLine2` 的 Filter，`Extensions=["doc","docx"]` | 执行 `loctl filters -o csv` | 输出字符串中相应字段被双引号正确包裹、内部 `"` 转义为 `""`；用 `csv.ReadAll` 读回后每行仍恰好 6 列，且各字段值与原始输入逐字符相等（未手搓逗号拼接导致错列） |
| AC-327 | 全部参数短/长形式等价 | mock 含 Writer/Calc 多条记录 | 对 `-n`/`--name`、`-s`/`--service`、`-x`/`--ext`、`-i`/`--import`、`-E`/`--export`、`-d`/`--default`、`-o`/`--output` 逐对执行相同值（含 `-i=false` 与 `--import=false` 等 bool 写法及混用短长参数） | 每一对短选项与长选项调用的退出码与 stdout 字节完全一致；混用（如 `-n pdf --service writer -E`）正常解析 |
| AC-328 | 短选项不吞全局 `-e`/`-t` | 无（不依赖真实 LO，用替换 `newConverter` 的计数 mock 断言未创建 converter） | 分别执行 `loctl filters -e 127.0.0.1:2002`、`loctl filters -t 5s` 与 `loctl filters -v`（黑盒行为断言，不检查内部 FlagSet 注册表） | 三者 stderr 均含 `flag provided but not defined`、`newConverter` 调用次数均为 `0` 且退出码均为 `1`——能报未定义即等价证明子命令 FlagSet 未注册 `"e"`/`"t"`/`"v"`，不会把 IP 或时长当筛选值静默吞掉返回空结果 |
| AC-329 | `csv` Flush 阶段缓冲错误不静默 | 直接调用 CSV 渲染函数并传入底层 `Write` 恒返回 `ENOSPC` 错误的 `errWriter`；mock 数据单条 CSV 行长度 `< 4096` 字节（小于 `csv.Writer` 内部 `bufio` 默认缓冲，确保 `csv.Write` 阶段不触发底层 IO） | 调用 `renderCSV(errWriter, rows)`（或对应渲染函数） | `csv.Write` 阶段把数据留在缓冲中不报错，渲染函数末尾通过显式 `Flush()` + `Error()` 捕获到该 `ENOSPC` 并向调用方返回非 nil `error`（若漏写 `Flush`/`Error` 此测试会返回 nil 从而失败） |
| AC-330 | 渲染分发可扩展性与单一事实来源 | 查看代码实现结构 | 审查 `cmdFilters` 与渲染入口代码并检查未知格式兜底 | `cmdFilters` 不含各格式内联格式化细节；格式分发集中在统一入口（`switch case` 到统一签名渲染函数），参数校验合法值与分发分支一致（不存在“校验放行某格式但分发报不支持”的分裂）；`switch` 存在未知格式兜底错误分支 |

## 8. 决策确认与风险

### 8.1 已确认决策（2026-12-29 维护者选择方案 A，全部按推荐值定稿）

| 序号 | 决策点 | 已确认结论 | 说明 |
| --- | --- | --- | --- |
| 1 | 命令名 `glctl` vs `loctl` | 视为笔误，仅在 **`loctl`** 实现 | 不引入 `glctl` 别名、软链接或新二进制 |
| 2 | 默认输出格式（不传 `-o` 时） | **`table`**（`tabwriter` 对齐带表头表格） | 裸跑面向人眼阅读；机器处理显式 `-o plain` / `-o json` / `-o csv` |
| 3 | JSON 文件落盘的触发方式 | **显式 `loctl filters -o json > filter.json`** | 格式只由 `-o` 决定，不猜测文件名后缀，不新增 `--output-file` 参数 |
| 4 | 0 匹配时的退出码 | **退出码 `0`** | stdout 输出对应空结果（`[]`/表头/空），stderr 输出 `matched 0/N`，不模拟 `grep` 非零退出 |
| 5 | `--name` 匹配范围 | **同时匹配 `Name` 和 `UIName`** | 大小写不敏感子串匹配，任一字段命中即算命中 |
| 6 | 与工作区未提交改动及 v1.0 发布节奏的排期 | 功能规格按本 PRD 定稿独立实施与验收；是否并入 `1.0.0`、提交批次如何划分由维护者在提交/发布时决定 | 当前工作区已有其他未提交改动（`main.go`、`CHANGELOG.md`、`docs/prd/prd-001-fr-ac.md` 等存在交集），实施与提交时只做局部追加、不覆盖他人未提交改动；发布排期属维护者动作，不阻塞 SPEC 实施 |
| 7 | 短选项具体字母映射 | **`-n`/`--name`、`-s`/`--service`、`-x`/`--ext`、`-i`/`--import`、`-E`/`--export`、`-d`/`--default`、`-o`/`--output`** | 刻意不占用小写 `-e`（保留全局 `--endpoint` 误后置时的未知 flag 防错能力） |

### 8.2 风险与缓解

| 风险 | 影响 | 缓解措施 |
| --- | --- | --- |
| 默认输出格式变化导致既有脚本解析失败 | 低（v1.0 未发布，旧格式未作为机器契约承诺；且当前 `parseNoArgCommand` 下多数用法只是人看或粗 grep） | CHANGELOG 明确说明；保留 `-o plain` 提供无表头纯 `\t` 数据行；README/SKILL 指导机器消费改用 `-o json` |
| 用户敲 `loctl filters > filter.json`（漏写 `-o json`）误以为文件应是 JSON | 中（预期偏差） | `filtersUsage()` Examples、README、SKILL.md 统一把 `loctl filters -o json > filter.json` 作为完整示例展示，强调 `-o` 决定格式 |
| `DocumentService` 别名表遗漏或未来 LO 服务名变化 | 低 | 别名表仅 5 项经实证核心映射，其余全部回退子串匹配（天然支持完整服务名与未来新增服务名）；用真实 LO 26.8.3.1 冒烟测试（AC-322）兜底 |
| 极长 `UIName`/`Extensions` 导致 `table` 单行超宽换行 | 低（仅影响超宽行在窄终端的视觉折行，数据本身完整） | 明确 `table` 不截断字段（保证信息完整与“一行一条”）；宽表场景引导用筛选收窄结果或用 `-o plain` / `-o json` 查看完整字段 |
| 管道下游提前退出（如 `\| head -5`）触发 SIGPIPE/EPIPE | 低 | Go 运行时对 fd 1 的 EPIPE 默认触发 SIGPIPE（退出码 141），属标准 Unix 管道行为，不视为本需求的“假成功”缺陷；对普通文件写入错误（ENOSPC 等）由显式 `Write` 错误检查兜底返回 `2` |

## 9. 参考

### 9.1 术语与定义

| 名词 | 说明 |
| --- | --- |
| Filter / FilterView | LibreOffice FilterFactory 中的过滤器条目及其公开快照视图（`FilterView` 含 `Name`、`UIName`、`DocumentService`、`Type`、`Import`、`Export`、`Default`、`Extensions`） |
| `Name` / FilterName | UNO 内部过滤器名（如 `writer_pdf_Export`），`loctl convert -n/--filter` 按此值精确匹配 |
| `UIName` | 过滤器的界面显示名（如 `PDF - Portable Document Format`），可读性高于 `Name` |
| `DocumentService` | 过滤器适用的 UNO 文档服务名（如 Writer 为 `com.sun.star.text.TextDocument`、Calc 为 `com.sun.star.sheet.SpreadsheetDocument`），表示“文档类别” |
| `Type` | UNO TypeDetection 类型标识（如 `writer8`），`convert -f/--format` 解析时除 `Extensions` 外也会匹配规范化后的 `Type` |
| `Flags`（文本列） | 由 `Import`/`Export`/`Default` 拼成的逗号分隔字符串（`IMPORT`/`EXPORT`/`DEFAULT`），用于 `plain`、`table` 与 `csv` 的紧凑展示 |
| `plain` / `table` / `csv` / `json` | `-o/--output` 的四种取值：普通纯文本（TSV、无表头）、对齐表格（带表头）、CSV 逗号分隔数据（带表头、RFC 4180 转义）、结构化 JSON 数组 |
| `capabilities` | `loctl filters` 的既有子命令别名，行为与 `filters` 完全一致 |

### 9.2 参考文档与代码

- `cmd/loctl/filters.go` — 当前 `filters` 实现（`parseNoArgCommand`、`\t` 拼接、`filterFlags`）
- `cmd/loctl/main.go`、`cmd/loctl/args.go` — 全局参数解析、`parseFlags`/`reorderArgs` 契约、退出码常量（`exitOK=0`/`exitUsage=1`/`exitFailed=2`/`exitPartial=3`/`exitUnhealth=4`）
- `cmd/loctl/content.go` — 现有 `extract` 子命令纯 stdout JSON 数组输出惯例（`json.NewEncoder(os.Stdout).Encode`）
- `internal/uno/filter.go` — `ResolveFilter` / `ResolveFormat` 相关格式与 Filter 匹配规则（`NormalizeFormat`、`matchesFormat`、`matchesDocumentService`）
- `internal/uno/capabilities.go` — `DiscoverCapabilities` 排序（按 `Name`）与 `Extensions` 规范化；`Filter` 属性来源（`Name`/`UIName`/`DocumentService`/`Type`/`Flags`）
- `internal/engine/types.go`、`convert.go` — `FilterView` 与 `Capabilities` 公开视图定义（根包为类型别名）
- `docs/prd/prd-001-fr-ac.md` — FR-11（CLI）与 AC-005、AC-011（能力查询与 CLI 可发现性基线）及文末补记惯例
- `docs/prd/prd-004-loctl-cli-goreleaser.md` — CLI 更名 `loctl`、独立 FR 编号与分段 AC 编号约定、技能定位
- `skills/loctl/SKILL.md`、`skills/loctl/guides/commands.md` — 面向使用者的 `loctl` 操作指南与命令细则（需随本功能同步）
- `docs/spec/spec-008-loctl-filters.md` — 本 PRD 对应的技术规格文档（SPEC-008）
