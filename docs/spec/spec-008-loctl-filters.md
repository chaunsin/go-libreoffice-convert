# SPEC：loctl filters 筛选、多格式输出与文件重定向增强

> 输入来源：`docs/prd/prd-005-loctl-filters.md`（v1.0，2026-12-29 已定稿）
> 文档状态：可实施（PRD §8.1 七项决策与 AC-318、AC-328 测试口径均已确认并同步 PRD；2026-12-29 三视角只读审查发现的问题已全部修订闭环，无未决技术契约）
> 生成日期：2026-12-29 | 目标分支：master | 已检查提交：`980ed9f`（检查时工作区另有其他未提交改动，已按磁盘现状核对代码契约）

> **实现状态补记（2027-01-01）**：正文保留为设计时基线，不改写原接口/AC 文本。落地实现相对本 SPEC 的精简已在 `docs/prd/prd-001-fr-ac.md` §C.4 登记：① `-o/--output` 合法值精简为 `table`/`csv`/`json`（`cmd/loctl/filters.go` 中 `filterOutputTable`/`filterOutputCSV`/`filterOutputJSON`），`plain` 已移除且传 `-o plain` 返回用法错退出 `1`；② 未按 §4/§5 拆出 `renderTable`/`renderPlain`/`renderCSV`/`renderJSON` 四个顶层函数，渲染统一内联在 `renderFilters(format string, w io.Writer, filters []loconvert.FilterView) error`（外层 `writeFiltersOutput` 负责包装写出与错误传播，`filterRow`/`filterFlags` 负责行映射），CSV 仍用 `encoding/csv` 并检查 `Flush` 后 `Error()`。正文中的 `table|plain|json|csv` 集合、`renderPlain`/`renderTable` 函数签名及要求“直调 `renderPlain` 单测”的测试指导（含 AC-302/AC-329 中按四函数直调的写法）均以当前代码与 §C.4 为准；`writeFiltersOutput` 层 `ENOSPC` 错误传播与 stdout/stderr 契约不变。

## 1. 概述

### 1.1 目标与范围

本规格落实 PRD-005 的 `FR-01~FR-05`，在 **CLI 展示层（仅 `cmd/loctl`，`package main`）** 重构 `loctl filters`（含别名 `capabilities`）的查询与输出能力：

1. 新增 6 个筛选维度（`--name`、`--service`、`--ext`、`--import`、`--export`、`--default`），全部同时提供短选项（`-n`、`-s`、`-x`、`-i`、`-E`、`-d`）与长选项；跨维度 AND、同维度逗号分隔多值 OR；显式传入但规范化后无有效值时在启动 LibreOffice 前报错退出 `1`。
2. 新增 `-o, --output`，支持 `table`（默认，`text/tabwriter` 对齐）、`plain`（无表头纯 `\t` TSV）、`csv`（`encoding/csv` RFC 4180 转义，带表头）、`json`（2 空格缩进 PascalCase 字段 JSON 数组）。渲染采用「筛选与渲染解耦 + 统一签名渲染函数 + 单一入口 `switch case` 分发」结构。
3. stdout 只写所选格式的纯数据，runtime/匹配数摘要统一写 stderr；原生支持 `loctl filters -o json > filter.json` 与 `loctl filters -o csv > filters.csv` 等 shell 重定向。所有渲染与 `Write`/`Flush` 错误完整检查，写失败退出码 `2` 并正常 `Close()` 清理资源。
4. 同步更新 `filtersUsage()`、全局 `usage()` 与包注释、双语 README、`skills/loctl` 两份指南、`CHANGELOG.md` 及 `docs/prd/prd-001-fr-ac.md` 补记。

明确不包含（与 PRD §1.2 一致）：

- 不修改根包 `loconvert` 公共类型（`Capabilities`、`FilterView` 等）与任何 SDK API，不修改 `internal/engine`、`internal/uno` 的 Filter 发现、`ResolveFilter`、`matchesFormat` 逻辑，不触碰 `health` 子命令。
- 不支持按重定向文件名后缀自动推断格式，不新增 `--output-file`/`--sort`/`--type`/`--regex`/分页参数，不支持位置参数作为搜索词。
- 不引入 `glctl` 命令、别名、二进制或软链接；`glctl` 已确认为 `loctl` 的笔误。
- 不引入第三方依赖，不使用工厂注册表/接口插件框架（本期固定 4 种编译期格式，`switch case` 已满足扩展要求）。
- 不自动执行 git commit、tag 推送或发布（是否并入 `1.0.0`、提交批次如何划分由维护者决定，见 PRD §8.1 第 6 项）。

### 1.2 输入来源与追溯

| 来源 | 类型 | 版本或决策状态 | 相关内容 |
| --- | --- | --- | --- |
| `docs/prd/prd-005-loctl-filters.md` | PRD | v1.0 已定稿（2026-12-29） | `FR-01~FR-05`、`AC-301~AC-330`、§4 方案对照、§5 别名表与示例、§8.1 已确认决策、§8.2 风险 |
| 维护者 2026-12-29 会话指令 | 决策 | 已确认 | 增加 `csv` 导出类型；渲染考虑工厂模式或 `switch case`；子命令参数支持短/长形式；选择方案 A 确认全部推荐值并转 SPEC |
| `cmd/loctl/{filters.go,main.go,args.go,content.go}`、`cmd/loctl/{main_test.go,filters_test.go}`、`internal/uno/filter.go`、`internal/engine/types.go`、`AGENTS.md` | 工程现状 | 已在工作区核对（HEAD `980ed9f` + 工作区未提交改动） | `parseFlags` 契约、`newConverter` 接缝、`closeConverter`/`failUsage`、`FilterView` 字段、`NormalizeFormat` 公式、测试工具函数与未提交改动边界 |

| 来源引用 | 需求、决策或约束 | 确认状态 | 对应 SPEC 章节 |
| --- | --- | --- | --- |
| PRD FR-01 / AC-305~AC-314、AC-327、AC-328 | 6 组筛选参数、短/长双名、组合规则、空值/位置参数前置拦截、避开全局 `-e/-t/-v` | 已确认 | §3.2、§4.1、§4.2、§5.1、§5.2 |
| PRD FR-02 / AC-301~AC-304、AC-325、AC-326、AC-329、AC-330 | `-o/--output` 四种格式、CSV 转义与 Flush 错误、JSON 字段契约、`switch case` 可扩展分发 | 已确认 | §3.3、§4.2、§5.3 |
| PRD FR-03、FR-04 / AC-301、AC-316~AC-318、AC-321 | stdout/stderr 分离、0 匹配行为、重定向纯净、写错误返回 `2`、资源清理 | 已确认 | §4.2、§4.3、§5.1、§5.4、§5.5、§6 |
| PRD FR-05 / AC-315、AC-320、AC-323 | `capabilities` 别名一致、`filtersUsage` 与全局帮助更新、文档与技能同步 | 已确认 | §4.4、§5.6 |
| PRD §6 非功能 / AC-319、AC-322、AC-324 | 快照只读与顺序稳定、真实 LO 冒烟、`make check`（覆盖率 ≥85%、0 lint）与 `make cross`、纯标准库 | 已确认 | §6、§7、§8、§9 |
| PRD §8.1 第 1~7 项 | 七项推荐决策（`loctl` 名、默认 `table`、显式 `-o json` 落盘、0 匹配退出 `0`、`--name` 双字段、排期由维护者定、短选项映射） | 已确认 | §1.3 及对应契约章节 |

### 1.3 关键设计决策

| 决策 | 选择 | 理由与依据 | 状态 |
| --- | --- | --- | --- |
| 改动边界 | 仅改 `cmd/loctl` 展示层与测试、当前有效文档/技能；零 SDK/引擎/UNO 逻辑改动 | PRD 目标「零后端侵入」；`Capabilities()` 已返回全量内存快照（约 252 条），内存筛选足够 | 来源已确认 |
| 筛选与渲染分层 | 纯函数 `filterViews`（输入快照与查询条件，返回新切片）+ 4 个独立渲染函数 + 统一 `renderFilters` 入口 | AGENTS.md 单一职责、高内聚低耦合；筛选与渲染可各自独立表驱动单测 | 已确认（PRD FR-02） |
| 格式分发方式 | `switch case` 分发 + 共享格式常量与合法值切片 `filterOutputFormats` | 4 种固定内部格式下最简结构，符合 YAGNI；共享常量与合法值列表消除「校验放行但 `switch` 漏写」漂移（AC-330） | 已确认（PRD FR-02） |
| `--ext` 规范化函数 | **直接 import 模块内部包 `internal/uno`，复用 `uno.NormalizeFormat`**，不复制字符串处理代码，也不新增封装层 | `NormalizeFormat` 是 `strings.ToLower(strings.TrimLeft(strings.TrimSpace(s), "."))`；直接复用与引擎 `matchesFormat` 同一函数防漂移。AGENTS.md 第 7 条（优先复用）与第 12 条（允许直接依赖 `internal/` 导出值，只要公共 API 不暴露 internal 类型；`cmd/loctl` 为 `package main`，符合）明确允许 | 本规格定稿 |
| `--ext` 规范化后为空的值（`.`、`..`） | 与空白段一并视为空段丢弃；若显式传入 `--ext` 但丢弃后无剩余有效值，报 `--ext value must not be empty` 退出 `1` | 否则 `--ext .` 规范化成 `""` 后，`NormalizeFormat(f.Type) == ""` 会误命中 `Type` 为空的记录；与 `internal/engine/task.go` `ResolveFormat` 拒绝非空白却规范化为空的输入口径一致 | 本规格定稿（已同步 PRD FR-01/AC-313） |
| 参数解析入口 | 新建 `flag.NewFlagSet("filters", flag.ContinueOnError)`，`fs.Usage = filtersUsage`，复用 `parseFlags`（不经过 `parseFileArgs`/`reorderArgs`） | `filters` 拒绝一切位置参数，无需像 `convert`/`batch` 那样把文件参数重排到 flags 后；沿用 `parseNoArgCommand` 原有的 `parseFlags` 语义，`TestFlagParseErrorsUseLoctlPrefix` 自动保持通过 | 已确认（PRD FR-01） |
| `cmdFilters` 函数签名与 stdout 访问 | **保持 `cmdFilters(ctx context.Context, args []string, cfg func() []loconvert.Option) int` 不变**；stdout 在函数体内运行时读取 `os.Stdout` 传入 `writeFiltersOutput`，stderr 直接写 `os.Stderr` | 不改 `main.go` 调用点，也不改 `main_test.go` / 既有 `filters_test.go` 的调用签名；运行时读取 `os.Stdout` 使测试可像既有 `captureStderr` 一样替换 `os.Stdout` 捕获，无需新增生产代码测试钩子变量 | 本规格定稿 |
| 写错误与原子落盘 | 在 `writeFiltersOutput` 内先用 `bytes.Buffer` 完成全部渲染（含 `Flush` 与 JSON 换行），再一次 `w.Write(buf.Bytes())` 并检查 `err` 与短写（`n != len` 返回 `io.ErrShortWrite`） | 数百条记录仅数百 KB；避免格式化/编码中途失败在 stdout 留下半个 JSON 或半张表；一次 `Write` 让 ENOSPC 类错误集中暴露在返回点（PRD FR-04） | 已确认 |
| 输出与摘要顺序 | 先写 stdout 数据，**成功后再写 stderr 摘要行**；若 stdout 写失败，stderr 只输出 `write output` 错误行并返回 `2` | 避免磁盘写满失败时终端同时出现“matched 成功摘要”与错误提示造成误导；PRD AC-318 仅要求 stderr 含 `write output`（允许无摘要行） | 本规格定稿 |
| 短/长选项错误中的 flag 名 | 显式空值报错统一用规范长名（`--name`/`--service`/`--ext`），即使用户传的是 `-n ""` 或 `-x ""` | 脚本断言和错误排查信息稳定，不因用户使用短/长形式而变化（PRD FR-01 规则 3 补充说明） | 已确认（已写入 PRD） |
| 既有测试文件保护 | **不修改 `cmd/loctl/main_test.go`**（经逐条核对既有断言全部兼容）；新增测试替身与捕获辅助函数全部放在 `cmd/loctl/filters_test.go` | `main_test.go` 当前有其他未提交改动，不动它可避免冲突；现有 `fakeConverterClient.Close()` 不记录次数，用嵌入它的本地测试替身计数即可 | 本规格定稿 |

## 2. 架构设计

### 2.1 系统上下文

`filters` 是 `cmd/loctl` 下的只读查询子命令。它在分层架构中的位置不变：

```text
shell（loctl [全局 flags] filters [子命令 flags] [> 文件] [| jq/cut]）
  └─ cmd/loctl：main.run → cmdFilters（参数解析校验 → newConverter → Capabilities → filterViews → writeFiltersOutput/renderFilters → stdout；摘要 → stderr；defer closeConverter）
       └─ 根包 loconvert（未改动）：Converter.Capabilities(ctx) → *loconvert.Capabilities（Filters []FilterView 快照）
            └─ internal/engine → internal/uno（Filter 发现、Name 排序、Extensions 规范化均保持现状，未改动）
```

- `cmd/loctl` 对 `internal/uno` 的唯一新引用是函数值 `uno.NormalizeFormat`（纯字符串函数，零网络/UNO 副作用）；不调用 `internal/uno` 的任何远程接口。
- LibreOffice 运行时生命周期完全由既有 `newConverter`（默认 Standalone 自启本地 LO，`--remote` 连已有实例）与 `defer closeConverter(c)` 管理，`filters` 不自行拉起或 kill `soffice` 进程。

### 2.2 组件与模块

| 组件 / 函数 | 所在文件 | 新增 / 复用 / 修改 | 职责边界 |
| --- | --- | --- | --- |
| `cmdFilters` | `cmd/loctl/filters.go` | 修改 | 唯一子命令入口（`filters` 与 `capabilities` 共用）。串起：解析校验参数 → `defaultCtx` → `newConverter` → `defer closeConverter` → `Capabilities` → `filterViews` → `writeFiltersOutput`（stdout）→ 摘要（stderr）。不含具体格式拼接代码 |
| `filterQuery`（未导出 struct） | `cmd/loctl/filters.go` | 新增 | 持有校验后的规范化筛选条件与输出格式（见 §3.2） |
| `parseFilterArgs(args []string) (filterQuery, int, bool)`（建议签名，三返回值语义同 `parseFlags`：query、退出码、是否继续） | `cmd/loctl/filters.go` | 新增 | 独立 `FlagSet` 双名注册、`parseFlags`、`fs.Visit` 显式传入检测、位置参数与取值校验、拆分规范化；纯参数逻辑，不创建 Converter |
| `serviceAliases`（包级只读 `map[string]string`） | `cmd/loctl/filters.go` | 新增 | 5 项 `writer`/`calc`/`sheet`/`impress`/`draw` 小写别名 → 精确 `DocumentService` 字符串（见 §5.2） |
| `filterViews(filters []loconvert.FilterView, q filterQuery) []loconvert.FilterView` | `cmd/loctl/filters.go` | 新增 | 纯内存过滤，输出新切片、保持原顺序、不改输入底层数组；内部调用 `matchFilterName` / `matchFilterService` / `matchFilterExt` 小辅助函数（或内联私有闭包/方法，按可读性取舍，不额外抽象接口） |
| `filterTextHeader`（`var []string{"Name","UIName","Service","Type","Flags","Extensions"}`）与 `filterRow(f loconvert.FilterView) []string` | `cmd/loctl/filters.go` | 新增 | `table`、`plain`、`csv` 三种文本格式共享的表头与 6 列值提取（第 5 列复用既有 `filterFlags(f)`，第 6 列 `strings.Join(f.Extensions, ",")`） |
| `writeFiltersOutput(w io.Writer, format string, filters []loconvert.FilterView) error` | `cmd/loctl/filters.go` | 新增 | 创建 `bytes.Buffer` → 调 `renderFilters(format, &buf, filters)` → 成功后一次 `w.Write(buf.Bytes())`，检查 `err` 与 `io.ErrShortWrite` |
| `renderFilters(format string, w io.Writer, filters []loconvert.FilterView) error` | `cmd/loctl/filters.go` | 新增 | 唯一格式分发入口：`switch format`（4 个 `case` 常量 + `default` 未知格式 `fmt.Errorf` 兜底），直接 `return` 对应渲染函数的 `error` |
| `renderTable` / `renderPlain` / `renderCSV` / `renderJSON` | `cmd/loctl/filters.go` | 新增 | 统一签名 `func(io.Writer, []loconvert.FilterView) error`，各自独立完成一种格式的序列化与内部 Flush |
| `filterFlags(f loconvert.FilterView) string` | `cmd/loctl/filters.go` | **原样复用，不修改** | `IMPORT`/`EXPORT`/`DEFAULT` 逗号拼串；`TestFilterFlags` 6 个用例保持原样全绿 |
| `filtersUsage()` | `cmd/loctl/filters.go` | 修改 | 更新 Flags 与新增 Examples，保留既有测试断言的全部固定子串（见 §4.4） |
| `parseFlags`、`failUsage`、`closeConverter`、`defaultCtx`、`newConverter` | `cmd/loctl/{args.go,main.go}` | **原样复用，不修改** | 与现有 CLI 错误前缀、help 退出码、Converter 关闭语义完全一致 |
| `parseNoArgCommand` | `cmd/loctl/main.go` | 保留不动（`filters` 不再调用） | `health`、`version` 仍调用它，不删除以免影响无关命令 |

### 2.3 模块协作

调用顺序与依赖（严格串行，无并发 goroutine，无新增锁）：

1. `main.run` 解析全局 flags 并完成 `flags.config()` 校验后，按 `rest[0]` 分发 `"filters"` 或 `"capabilities"` 到 `cmdFilters(ctx, rest[1:], cfg)`（此分发逻辑现状已存在，无需改动）。
2. `cmdFilters` 首先调用 `parseFilterArgs(args)`。若返回 `ok == false`，直接返回 `status`（`0` 表示已打印 help，`1` 表示参数错误），**不进入** `defaultCtx`/`newConverter`。
3. 参数通过后，`cmdCtx, cancel := defaultCtx(ctx)`、`defer cancel()`，调用 `newConverter(cmdCtx, cfg()...)`；失败沿用 `failUsage("configuration error: %v", err)` 返回 `1`；成功后立即 `defer closeConverter(c)`。
4. 调用 `c.Capabilities(cmdCtx)`；失败输出 `loctl: filters: <err>` 到 stderr 并返回 `exitFailed(2)`（此时 `defer closeConverter` 正常执行）。
5. 内存筛选得 `matched := filterViews(caps.Filters, q)`，调用 `writeFiltersOutput(os.Stdout, q.output, matched)`；失败向 stderr 输出 `loctl: filters: write output: <err>` 并返回 `exitFailed(2)`。
6. stdout 写成功后，向 `os.Stderr` 输出一行摘要（精确格式见 §4.3 首行），返回 `exitOK(0)`。函数返回时 `defer cancel()` 与 `defer closeConverter(c)`（LIFO：先 `closeConverter` 后 `cancel`，与现有 `filters.go` 中声明顺序一致）执行清理。

### 2.4 文件结构

```text
go-libreoffice-convert/
├── cmd/loctl/
│   ├── filters.go                  # 修改：参数解析/校验、filterQuery/filterViews、4 个渲染函数 + 分发、writeFiltersOutput、cmdFilters、filtersUsage
│   ├── filters_test.go             # 修改：保留并扩充测试；新增本地计数替身、captureStdout 辅助、AC-301~AC-330 单元测试
│   └── main.go                     # 最小修改：仅包注释 Usage 行与 usage() 中 filters 行（不动 run 分发、不动 parseNoArgCommand、不动其他逻辑）
├── README.md                       # 修改：loctl filters 示例块补充筛选与重定向示例（约第 129~130 行）
├── README.zh-CN.md                 # 修改：与 README.md 同步（约第 129~130 行）
├── CHANGELOG.md                    # 修改：[1.0.0] - 未发布 下「新增（Added）」与「变更（Changed）」各追加条目
├── docs/prd/prd-001-fr-ac.md        # 修改：仅在文件末尾 C.3 之后追加 C.4 补记（不改 FR-11/AC-005/AC-011 正文与 C.1~C.3）
├── docs/prd/prd-005-loctl-filters.md # 已更新至 v1.0 定稿（本次随 SPEC 一并落盘，不再改需求语义）
├── docs/spec/spec-008-loctl-filters.md # 新增：本文档
└── skills/loctl/
    ├── SKILL.md                    # 修改：第 60、66 行附近 filters 说明与示例（第 128 行核对表述一致）
    └── guides/commands.md          # 修改：``### `filters` `` 专节（第 133~142 行）重写为新契约
```

明确**不修改**的文件：`go.mod`、`go.sum`、根目录所有 `.go` 文件、`internal/**`、`transport/**`、`cmd/loctl/main_test.go`、`cmd/loctl/{batch,convert,content,health,serve,version}.go`、`.github/**`、`Makefile`、`.goreleaser.yaml`。

> 工作区并行改动提醒：开始实施前工作区已存在未提交改动（`cmd/loctl/main.go`、`CHANGELOG.md`、`README*.md`、`docs/prd/prd-001-fr-ac.md`、`skills/loctl/*` 等）。实施上述修改时必须基于**当前磁盘最新内容**做局部 Edit/追加，不得 `git checkout` 或整文件覆盖。

## 3. 数据模型

### 3.1 存储结构变化

不适用。本功能不读写数据库、配置文件或本地持久化状态；输出到文件完全由 shell 重定向完成。CLI 仅读取 `Capabilities()` 返回的只读内存快照。

### 3.2 内部查询模型与输入实体

输入 Filter 实体为根包公开类型别名 `loconvert.FilterView`（实际定义在 `internal/engine/types.go`，本规格不修改）：

| 字段 | Go 类型 | 含义 | 参与哪些筛选 / 输出 |
| --- | --- | --- | --- |
| `Name` | `string` | UNO Filter 内部名（如 `writer_pdf_Export`） | `--name` 子串匹配；全部 4 种格式输出 |
| `UIName` | `string` | 界面显示名（可能含 `,`、`&`、双引号、本地化字符） | `--name` 子串匹配；全部 4 种格式输出 |
| `DocumentService` | `string` | 文档服务名（如 `com.sun.star.text.TextDocument`） | `--service` 匹配；`table`/`plain`/`csv` 第 3 列 `Service`，JSON 键 `DocumentService` |
| `Type` | `string` | UNO TypeDetection 类型标识（如 `writer_pdf_Export` 或 `MS Word 2007 XML`） | `--ext` 规范化精确匹配（之一）；`table`/`plain`/`csv` 第 4 列 `Type`、JSON 键 `Type` |
| `Import` | `bool` | 可导入能力 | `--import` 约束；`filterFlags`；JSON 键 `Import` |
| `Export` | `bool` | 可导出能力 | `--export` 约束；`filterFlags`；JSON 键 `Export` |
| `Default` | `bool` | LO 默认 Filter 标志 | `--default` 约束；`filterFlags`；JSON 键 `Default` |
| `Extensions` | `[]string` | 扩展名列表（上游 `internal/uno/capabilities.go` 已做 `NormalizeFormat` 去点转小写、去重排序；测试 mock 可能为 `nil` 或未规范化值） | `--ext` 规范化精确匹配（之一）；文本格式 `strings.Join(..., ",")`；JSON `Extensions`（nil 转 `[]`） |

内部筛选查询结构（`filters.go` 未导出类型，字段契约如下，字段名为本规格约定）：

| 字段 | 类型 | 解析完成后的不变量 | 未启用时的值 |
| --- | --- | --- | --- |
| `name` | `[]string` | 按 `,` 切分，每段 `strings.ToLower(strings.TrimSpace(seg))`，丢弃空串；至少 1 个元素才启用 | `nil` 或长度 `0` |
| `service` | `[]string` | 按 `,` 切分，每段 `strings.ToLower(strings.TrimSpace(seg))`，丢弃空串；至少 1 个元素才启用 | `nil` 或长度 `0` |
| `ext` | `[]string` | 按 `,` 切分，每段 `uno.NormalizeFormat(seg)`，丢弃规范化后为 `""` 的段（含 `.`、`..`、`" "`）；至少 1 个元素才启用 | `nil` 或长度 `0` |
| `importOnly` | `bool` | 对应 `-i`/`--import` 布尔值；`true` 要求 `f.Import == true` | `false` |
| `exportOnly` | `bool` | 对应 `-E`/`--export` 布尔值；`true` 要求 `f.Export == true` | `false` |
| `defaultOnly` | `bool` | 对应 `-d`/`--default` 布尔值；`true` 要求 `f.Default == true` | `false` |
| `output` | `string` | `strings.ToLower(strings.TrimSpace(raw))`，必属于 `{"table","plain","json","csv"}` | 默认值 `"table"` |

> 注意：`import` 是 Go 关键字，struct 字段不得命名为 `import`；`--name` 保留原始大小写无意义（匹配统一走小写子串），解析阶段直接预转小写可使匹配热循环省去重复转换。

### 3.3 JSON 输出实体契约

JSON 渲染使用独立的未导出结构体 `filterJSONItem`（不直接序列化 `loconvert.FilterView`，以便显式固定 JSON tag、控制 `Extensions` 非 nil 与字段顺序）：

| 字段顺序 | Go 字段与类型 | JSON tag | 序列化约束 |
| --- | --- | --- | --- |
| 1 | `Name string` | `json:"Name"` | 原值直出，不去空白、不截断 |
| 2 | `UIName string` | `json:"UIName"` | `SetEscapeHTML(false)`，`&`、`<`、`>` 原样输出（引号按 JSON 规范转 `\"`） |
| 3 | `DocumentService string` | `json:"DocumentService"` | 原值直出 |
| 4 | `Type string` | `json:"Type"` | 原值直出 |
| 5 | `Import bool` | `json:"Import"` | 布尔字面量 `true`/`false` |
| 6 | `Export bool` | `json:"Export"` | 布尔字面量 `true`/`false` |
| 7 | `Default bool` | `json:"Default"` | 布尔字面量 `true`/`false` |
| 8 | `Extensions []string` | `json:"Extensions"` | 当 `f.Extensions == nil` 时赋空非 nil 切片 `[]string{}` 再赋给 item；长度 `0` 一律编码为 `[]`（元素原样保留上游顺序，不在 CLI 重排） |

- 顶层值始终是 JSON **数组**：构造 item 切片统一使用 `items := make([]filterJSONItem, 0, len(filters))` 配合 `for _, f := range filters` + `append`（`len(filters) == 0` 时 `items` 为非 nil 空切片，编码为 `[]` 而非 `null`；若改用定长 `make([]filterJSONItem, len(filters))` 则必须按下标 `items[i] = ...` 赋值，严禁再 `append` 导致长度翻倍与首段空对象）。循环写法优先 `for _, f := range`（不写 `for i := 0; i < len(...); i++`，避免 `intrange` lint）。
- `Extensions` 的 nil 归一化必须显式写：`exts := f.Extensions; if exts == nil { exts = []string{} }`。**严禁简化成 `slices.Clone(f.Extensions)` 或 `append([]string(nil), f.Extensions...)`**——这两种写法对 `nil` 输入仍返回 `nil`，会编码出 `null`，违反 AC-303。
- 编码参数：`enc := json.NewEncoder(&buf)`、`enc.SetEscapeHTML(false)`、`enc.SetIndent("", "  ")`，单次 `enc.Encode(items)`。
  - `Encode` 自带末尾单个 `\n`，无需再额外追加换行。
  - 非空数组：2 空格缩进、对象字段顺序即 struct 字段声明顺序（如上 1~8），元素间为 `  },\n  {`。
  - 空数组：Go `encoding/json` 在 `SetIndent` 下对空 slice 输出 **`[]\n`**（无内部换行）。

### 3.4 迁移方案

不涉及数据迁移。仅有 CLI 默认文本输出格式与 stdout 前言位置的不兼容变化（见 §4.4），在 `CHANGELOG.md`「变更（Changed）」中说明迁移方式：脚本需纯 `\t` 无表头数据用 `-o plain`，需结构化数据用 `-o json` 或 `-o csv`。

## 4. 接口与交互契约

### 4.1 命令行接口清单

| 命令形式 | 类型 | 职责 | 调用方与权限 | 输入 | 输出与退出码 |
| --- | --- | --- | --- | --- | --- |
| `loctl [global flags] filters [flags]` | CLI 子命令 | 查询并筛选当前 Runtime 的导入/导出 Filter 能力表 | 本地 shell / 脚本；权限取决于 LO 进程与端点可达性（本命令只读） | 全局 flags（须前置）+ 下表子命令 flags | stdout 纯数据、stderr 摘要或错误；退出码 `0`/`1`/`2` |
| `loctl [global flags] capabilities [flags]` | CLI 别名 | 与 `filters` 完全相同（共用 `cmdFilters` 与 `filtersUsage`） | 同上 | 同上 | 与 `filters` 字节级一致（AC-320） |
| `loctl help filters`、`loctl help capabilities`、`loctl filters -h/--help`、`loctl capabilities -h/--help` | CLI 帮助 | 输出更新后的 `filtersUsage()` 到 stderr | 同上 | 无 | 退出码 `0`，不创建/连接 LibreOffice |

子命令 FlagSet（名称 `"filters"`，`flag.ContinueOnError`，`Usage = filtersUsage`）注册项（短/长双名绑定同一变量）：

| 短选项 | 长选项 | Go flag 类型 | 默认值（两次注册须传同一默认值） | 匹配/作用目标 | 规则摘要 |
| --- | --- | --- | --- | --- | --- |
| `-n` | `--name` | `string` | `""` | `Name`、`UIName` | 大小写不敏感子串，匹配任一字段即命中该词；逗号多词 OR；跨维度 AND |
| `-s` | `--service` | `string` | `""` | `DocumentService` | 小写后命中别名表则精确等于映射服务名，否则对 `DocumentService` 做大小写不敏感子串匹配；逗号多值 OR |
| `-x` | `--ext` | `string` | `""` | `Extensions`、`Type` | 各段经 `uno.NormalizeFormat` 后与 `NormalizeFormat(Type)` 或 `NormalizeFormat(ext)` **精确相等**；逗号多值 OR |
| `-i` | `--import` | `bool` | `false` | `Import` | `true` 时要求 `f.Import`；`--import=false`/`-i=false` 不启用筛选（不反向排除） |
| `-E` | `--export` | `bool` | `false` | `Export` | `true` 时要求 `f.Export`；`--export=false`/`-E=false` 不启用筛选（大写 `E`，非小写 `e`） |
| `-d` | `--default` | `bool` | `false` | `Default` | `true` 时要求 `f.Default`；`--default=false`/`-d=false` 不启用筛选 |
| `-o` | `--output` | `string` | `"table"` | 输出格式分发 | 合法值 `table`、`plain`、`json`、`csv`（去首尾空白并转小写后比较） |
| （Go flag 自动支持）`-h` / `--help` | 同左 | 内置 help | — | 打印 `filtersUsage` 到 stderr | 由 `parseFlags` 拦截 `flag.ErrHelp` 输出 usage 并返回 `exitOK` |

FlagSet 注册**禁区**（AC-328）：不得注册名为 `"e"`、`"t"`、`"v"` 的 flag（Go `flag` 注册名不含横线，注册 `"e"` 即同时对应 `-e` 和 `--e` 两种命令行写法）。`-e`/`-t`/`-v` 保留全局含义；当它们出现在**首个位置参数与 `--` 之前的 flag 区域**时，必须报 `flag provided but not defined` 退出 `1`（若其前方已出现位置参数，标准库 `flag` 提前停止解析，则落入位置参数报错分支，同样退出 `1` 且不启动 LibreOffice，见 §5.5 E-21）。

### 4.2 输入校验与四种输出字节契约

#### 4.2.1 参数校验规则与精确错误文本（全部在 `newConverter` 前执行）

按以下**固定顺序**校验，先命中先返回（保证多参数同时非法时错误输出可预测）：

| 顺序 | 校验项 | 失败条件 | stderr 内容 | 退出码 | `newConverter` 调用次数 |
| --- | --- | --- | --- | --- | --- |
| 1 | Flag 解析（`parseFlags(fs, args)`） | 未知 flag、value flag 缺值、bool 值非合法 bool（如 `--export=abc`） | `loctl: <flag 包原始 err>\n` + 紧跟 `filtersUsage()` 全部内容（`parseFlags` 既有行为，stderr 前缀 `loctl: `） | `1` | `0` |
| 1' | `-h` / `--help`（`parseFlags` 内部 `errors.Is(err, flag.ErrHelp)`） | 用户请求帮助，且 `-h`/`--help` 位于首个位置参数之前（若在位置参数之后，`flag` 包不解析它，落入顺序 2） | 仅 `filtersUsage()`（无 `loctl:` 错误行） | `0`（`ok=false` 直接返回 `exitOK`） | `0` |
| 2 | 位置参数拒绝 | `fs.NArg() > 0`（含首个位置参数之后的所有未解析 token） | `failUsage("filters accepts no arguments, got %q", fs.Arg(0))` 输出 `loctl: filters accepts no arguments, got "<首个参数>"\n`，随后调用 `filtersUsage()` | `1` | `0` |
| 3 | 输出格式合法性 | `norm := strings.ToLower(strings.TrimSpace(outputRaw))` 不在 `filterOutputFormats`（含空串、`-o yaml`、`-o xml`） | 调用 `failUsage("filters: invalid --output %q (want table, plain, json, or csv)", outputRaw)`（`%q` 填 `outputRaw` 原始未规范化值）。例如 `-o yaml` 实际输出一行 `loctl: filters: invalid --output "yaml" (want table, plain, json, or csv)\n` | `1` | `0` |
| 4a | `--name` / `-n` 显式空值 | `nameSet`（`visited["name"] \|\| visited["n"]`）为 true 且按 `,` 切分、TrimSpace+ToLower 并丢空段后列表长度为 `0` | `failUsage("filters: --name value must not be empty")` → `loctl: filters: --name value must not be empty\n` | `1` | `0` |
| 4b | `--service` / `-s` 显式空值 | 同上规则对 `serviceSet`（`"service"` 或 `"s"`）判定成立 | `failUsage("filters: --service value must not be empty")` | `1` | `0` |
| 4c | `--ext` / `-x` 显式空值 | 同上规则对 `extSet`（`"ext"` 或 `"x"`）判定成立（每段经 `uno.NormalizeFormat` 后丢空串，如 `"."`、`".."`、`","`、`""` 均落入空列表） | `failUsage("filters: --ext value must not be empty")` | `1` | `0` |

补充说明：

- **未显式传入与传空值的区分**：`fs.Visit` 仅访问命令行中实际出现过的 flag（不含默认值）。例如未传 `-n` 时 `nameRaw` 为默认 `""` 但 `nameSet == false`，不报错、不筛选；传 `-n ""` 时 `nameSet == true` 且有效段为 0，报错。若同时写了 `-n pdf --name ""`，因绑定同一变量，`nameRaw` 最终为 `""`，`nameSet == true` → 按空值报错（与 Go flag last-wins 一致）。
- **重复传同一 flag**：Go `flag` 标准行为 last-wins（例如 `--service calc -s writer` 最终 `serviceRaw = "writer"`），不合并多次出现的值；多值通过逗号表达（与项目 `--passwords` 等参数一致）。`fs.Visit` 按注册名字典序遍历内部已设置集合：同一注册名（如 `"name"`）重复传多次只回调一次；若短名（`"n"`）与长名（`"name"`）都出现在命令行，会各回调一次，因此用 `visited["name"] || visited["n"]` 即可完整判断显式传入。
- **合法含空白/空段的值**：`-x "pdf, , .html"` 有效段为 `["pdf", "html"]`（`" "` 为空段丢弃，`".html"` 规范化为 `"html"`），合法通过。
- **非交错解析（标准库 `flag` 原生行为，不改用 `parseFileArgs`）**：`parseFlags` 直接执行 `fs.Parse(args)`，遇到首个非 `-` 开头 token 或 `--` 即停止解析，其后所有 token（包括 `-o json`、`--help`、`-e 127.0.0.1` 等看似 flag 的写法）全部进入 `fs.Args()`。因此 `loctl filters extra -o yaml` 报的是位置参数 `extra`（顺序 2）而非 `invalid --output`（顺序 3），`loctl filters extra --help` 返回退出码 `1` 而非 `0`。底线安全：均在 `newConverter` 之前返回，绝不静默忽略后置参数执行查询（见 §5.5 E-21）。
- **string flag 消费下一个 `-` 开头 token**：`-n`/`-s`/`-x`/`-o` 以空格分隔取值时，只要后面还有 token 就无条件消费（即使以 `-` 开头），如 `loctl filters -n --export` 会把 `"--export"` 当成 `--name` 搜索词正常执行；只有 string flag 是最后一个 token 无值可消费时才报 `flag needs an argument` 退出 `1`（§4.2.1 顺序 1 的「value flag 缺值」特指此场景）。搜索以 `-` 开头的关键词应写 `-n=-foo`（见 §5.5 E-22）。
- **`parseFlags` 对 `fs.Output` 的处理**：`parseFlags`（`args.go:28-53`）在 `Parse` 期间临时 `fs.SetOutput(io.Discard)` 并把 `fs.Usage` 置为 no-op，结束后只恢复 `Usage` 不恢复 `Output`。flag 原始错误文本由 `parseFlags` 捕获 `Parse` 返回的 `err` 后用 `fmt.Fprintf(os.Stderr, "loctl: %v\n", err)` 自行输出。**`parseFilterArgs` 不得自行调用 `fs.SetOutput(&buf)` 去截取 flag 错误输出**（会被 `parseFlags` 覆盖且永远为空），保持 §5.1 直接调用 `parseFlags(fs, args)` 即可。

#### 4.2.2 `table` 格式字节契约（默认）

- 表头：向 `tabwriter` 写入 `Name\tUIName\tService\tType\tFlags\tExtensions\n`（最后一列 `Extensions` 后不加 `\t`）。表头文本使用 `filterTextHeader` 的 6 个元素 `strings.Join(filterTextHeader, "\t")` 构造，保证与 `csv` 表头列名同源。
- 数据行：每行向 `tabwriter` 写入 `strings.Join(filterRow(f), "\t") + "\n"`（推荐 `io.WriteString(tw, ...)` 并检查返回 `error`，禁止循环内 `s += ...` 拼串），其中 `filterRow(f)` 为 `[f.Name, f.UIName, f.DocumentService, f.Type, filterFlags(f), strings.Join(f.Extensions, ",")]`。字段**不截断、不加引号、不额外转义控制字符**（常规元数据下保证一行一条、6 列；异常含 `\t`/`\v`/`\f`/`0xff` 等控制字符字段对 `tabwriter` 的影响见 §5.5 E-15）。
- `tabwriter` 参数：`tabwriter.NewWriter(w, 0, 8, 2, ' ', 0)`（`minwidth=0, tabwidth=8, padding=2, padchar=' ', flags=0`），不画边框竖线，列间最小间距为 2 个空格，按每列最宽单元格对齐。
- 所有 `Fprintln`/`Fprintf` 的返回 `error` 均检查（非 nil 立即返回该 `error`）；循环结束后必须执行并返回 `tw.Flush()` 的 `error`。
- 0 匹配：仅写入表头并 `Flush()`，stdout 内容非空且只有一行表头文本（各列名间至少 2 空格分隔）。

#### 4.2.3 `plain` 格式字节契约

- 无表头、无前言、无对齐填充空格。
- 每条 Filter 一行：向 `w` 写入 `strings.Join(filterRow(f), "\t")` 加 `"\n"`（统一用 `io.WriteString(w, ...)` 并检查 `error`；**禁止在循环里用 `s += ...` 累积整表字符串**，会触发 `perfsprint` 的 `loop-other-ops` 检查）。
- 字段顺序与 `table`/`csv` 完全一致：`Name`、`UIName`、`DocumentService`、`Type`、`filterFlags(f)`、`strings.Join(Extensions, ",")`。
- 0 匹配：不写入任何字节（stdout 0 字节）。
- 若 `strings.Join(Extensions, ",")` 含逗号，在 `plain` 中原样保留逗号（列分隔符仍是单个 `\t`，因此在各字段不含 `\t`/`\n`/`\r` 控制字符时，按 `\t` 切分恰好 6 列；这也是常规夹具下 AC-325 可用 `strings.Split(line, "\t")` 与 `csv.Read` 交叉比对一致性的基础。若字段异常含控制字符则按 E-15 原样直出，不适用于 AC-302/AC-325 的按行切分断言）。

#### 4.2.4 `csv` 格式字节契约

- 必须使用标准库 `encoding/csv` 的 `csv.NewWriter(w)`，默认配置：`Comma = ','`、`UseCRLF = false`（行尾 `\n`），**不写入 UTF-8 BOM**。
- 第一行必须调用 `cw.Write(filterTextHeader)`（即 `["Name","UIName","Service","Type","Flags","Extensions"]`），检查返回 `error`。
- 每条 Filter 调用 `cw.Write(filterRow(f))` 并检查返回 `error`；严禁使用 `strings.Join(row, ",")`、`fmt.Fprintf` 逗号模板等手写拼接。
- 全部写完后**必须依次执行 `cw.Flush()` 与 `return cw.Error()`**（或 `cw.Flush()` 后取 `err := cw.Error(); if err != nil { return err }`）；若 `Flush()` 后 `Error()` 非 nil，必须返回非 nil 错误。若中途 `cw.Write` 已返回非 nil error，立即返回该 error（无需继续写剩余行）。
- 转义效果：字段含 `,`、`"` 或换行符时由 `csv.Writer` 自动用 `"` 包裹并将内部 `"` 双写为 `""`（例如 `filterFlags` 为 `EXPORT,DEFAULT` 时输出 `"EXPORT,DEFAULT"`）。用 `encoding/csv` 的 `ReadAll()` 读回时每行恰好 6 列。
- 0 匹配：仅输出表头一行，精确为 `Name,UIName,Service,Type,Flags,Extensions\n`（表头 6 列均不含逗号，不会被加引号）。
- **AC-329 测试分层强制约束**：`csv.Writer` 内部包了一层 `bufio.NewWriter(w)`（默认缓冲 4096B，`Write` 仅在缓冲满或直写超大块时才触达底层 `w`，`Flush()` 写入缓冲并留下粘性错误，`Error()` 取出该错误）。由于 `writeFiltersOutput` 先渲染到 `bytes.Buffer`（其 `Write` 恒成功），真实 stdout 的写错误只会在最后一次 `w.Write` 暴露。因此验证「漏写 `cw.Flush()`/`cw.Error()` 会导致静默丢错」的 AC-329 **必须直接调用 `renderCSV(errWriter{err: syscall.ENOSPC}, rows)`**（`renderTable` 的 `tw.Flush()` 分支同理直调 `renderTable`），**严禁通过 `writeFiltersOutput` 或 `cmdFilters` 验证该分支**（否则即使漏写 `cw.Error()`，最终 `w.Write` 也会报错使测试假绿）。夹具还须保证**表头 + 全部数据行的 CSV 总字节数 `< 4096`**（仅限制单行 `<4096` 不够），确保所有 `cw.Write` 都不提前 flush。

#### 4.2.5 `json` 格式字节契约

- 元素结构与 tag 见 §3.3，顶层为数组；编码器配置 `SetEscapeHTML(false)` + `SetIndent("", "  ")`，`Encode` 一次到调用方传入的 writer（在 `writeFiltersOutput` 中即内存 `bytes.Buffer`），返回 `Encode` 的 `error`。
- 末尾有且仅有一个 `\n`。
- 0 匹配：精确为 `[]\n`（UTF-8 字节 `0x5b 0x5d 0x0a`），**严禁 `null`**。
- JSON 中不输出 `Flags` 字符串字段、不输出 `runtime`/`matched` 包装层（envelope）。

#### 4.2.6 各格式对照速查

| 维度 | `table`（默认） | `plain` | `csv` | `json` |
| --- | --- | --- | --- | --- |
| 表头 | 有（6 列，`tabwriter` 对齐） | 无 | 有（6 列逗号分隔，精确固定串） | 不适用（键名即列语义） |
| 列/字段数 | 6 文本列（字段不含控制字符时，见 E-15） | 6 文本列（同上） | 每行解析后 6 列 | 每对象 8 个键（含 3 个布尔 + `Extensions` 数组） |
| `Flags` 文本 | 有（如 `EXPORT,DEFAULT`） | 有 | 有（自动引号包裹） | 无（拆为 `Import`/`Export`/`Default` 布尔） |
| 空结果 stdout | 一行表头（非空） | 空（0 字节） | `Name,UIName,Service,Type,Flags,Extensions\n` | `[]\n` |
| 非空结果行/对象顺序 | 与 `caps.Filters` 原相对顺序一致 | 同左 | 同左 | 同左 |
| 底层机制 | `text/tabwriter` | `strings.Join` + `\t` | `encoding/csv` | `encoding/json` Encoder |

### 4.3 错误契约（进程退出码、stderr 文本、stdout 残留与清理）

| 场景 | 退出码 | stderr 内容 | stdout 内容 | `defer closeConverter(c)` 是否执行 |
| --- | --- | --- | --- | --- |
| 执行成功（含匹配 `> 0` 与 0 匹配） | `0`（`exitOK`） | 恰好 1 行摘要：`loctl: filters: runtime <ProductName> <Version> (endpoint <Endpoint>), matched <M>/<Total> filters\n`（M=`len(matched)`、Total=`len(caps.Filters)`，均十进制整数；注意**不含旧版的 `connected <时间>` 字段与 `filters: N` 行**） | 所选格式完整内容 | 是（已创建 converter） |
| `-h`/`--help`、`loctl help filters` | `0`（`exitOK`） | 仅 `filtersUsage()` 文本 | 空 | 否（未创建 converter） |
| 未知 flag / flag 缺值 / 非法 bool 值 | `1`（`exitUsage`） | `loctl: <flag err>\n` + `filtersUsage()` | 空 | 否 |
| 多余位置参数 | `1` | `loctl: filters accepts no arguments, got "<arg>"\n` + `filtersUsage()` | 空 | 否 |
| 非法 `-o` / 显式空筛选值 | `1` | 对应 `loctl: filters: ...` 单行错误（见 §4.2.1） | 空 | 否 |
| 全局配置组合错误（`main.run` 阶段 `flags.config()` 失败，如 `--ssh-address` 缺 `--remote`） | `1` | `loctl: <配置错误>\n`（`main.go` 既有行为，未进入 `cmdFilters`） | 空 | 否 |
| `newConverter` 失败（含 `invalidConfig`） | `1`（`exitUsage`） | `loctl: configuration error: <err>\n`（沿用 `filters.go` 现状 `failUsage("configuration error: %v", err)`，不改用 `contentFailure`） | 空 | 否（`c == nil`，未进入 defer） |
| `c.Capabilities(cmdCtx)` 失败 | `2`（`exitFailed`） | `loctl: filters: <err>\n` | 空（此时尚未写 stdout） | 是，恰好 1 次 |
| 渲染失败或最终 `os.Stdout.Write` 失败 / 短写 | `2`（`exitFailed`） | `loctl: filters: write output: <err>\n`（`<err>` 为底层错误如 `write ...: bad file descriptor` / `no space left on device`，外层统一前缀为 `loctl: filters: write output: `） | 因内存缓冲后一次写，渲染失败时 stdout **0 字节**；落盘设备在写入中途 ENOSPC 时可能已写入部分字节（操作系统层面不可避免），但进程明确返回 `2` 告警 | 是，恰好 1 次（即使 `Close()` 自身报错也只额外打印 `loctl: <close err>` 到 stderr，不覆盖返回码 `2`） |

> 关于 stderr 行数的统一约定：上表中「stderr 内容」均指**主流程**打印的内容。凡已创建 converter 的分支（成功、`Capabilities` 失败、写 stdout 失败），`defer closeConverter(c)` 在 `c.Close()` 返回非 nil 时都会额外向 stderr 追加一行 `loctl: <close err>\n`，且不改变已确定的退出码。因此 §9.2 中要求 stderr **精确等于**单行摘要的测试用例，其测试替身的 `Close()` 必须返回 `nil`（`Close` 失败追加行的场景单独用例覆盖）。

补充管道行为说明（与 PRD §8.2 一致）：下游 `| head -5` 提前关闭管道导致的 `EPIPE` 在 Go 运行时中对真实 fd 1 默认走标准 `SIGPIPE` 终止（shell 看到 141），属 Unix 标准语义，不改写为自定义捕获逻辑。

### 4.4 帮助文本与兼容性契约

#### 4.4.1 `filtersUsage()` 文本契约

输出目标为 `os.Stderr`（与现状一致，`captureStderr` 可直接捕获）。必须保留以下既有子串（`TestFiltersUsage`、`main_test.go` 断言依赖）：

- `Usage:\n  loctl filters`（本规格写为 `Usage:\n  loctl filters [flags]`，子串断言继续通过）
- `Aliases:\n  capabilities`
- `-h, --help`
- `List available import/export filters.`
- `Global flags such as -e/--endpoint and -t/--timeout must precede the`（Notes 段首句保持原样）

必须包含的新内容：

1. Flags 区采用 `  -n, --name LIST` 这类「短, 长」并排样式（参照 `main.go` `usage()` 的 `  -f, --format F` 对齐风格），逐项包含以下精确短长名对（AC-315 按子串断言）：
   - `-n, --name`、`-s, --service`、`-x, --ext`、`-i, --import`、`-E, --export`、`-d, --default`、`-o, --output`、`-h, --help`
   - 每个参数说明写清：匹配字段与规则（如 `-n` 是 `Name/UIName` 模糊子串，不同于 `convert -n` 精确 FilterName；`-s` 支持 `writer/calc/impress/draw` 别名与子串回退；`-x` 匹配扩展名或规范化 `Type`，可写 `.pdf`；布尔项 `=false` 关闭筛选而非反向排除；`-x` 不用 `-e` 因 `-e` 是全局 `--endpoint`）。
   - `-o, --output` 说明列出 `table|plain|json|csv` 四值与 `(default "table")`（或等价英文表述含 `table`/`plain`/`json`/`csv` 和默认 `table`），并写明 stdout 只输出数据、runtime 摘要输出到 stderr、按文件名后缀猜测格式的行为不存在。
2. `Examples:` 区块**完整逐字包含 PRD §5.3 的 4 组注释与全部 8 条示例命令**（原文块如下，可直接放入 `filtersUsage()`；AC-315 断言其中的关键命令子串）：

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

   > 若采用原始字符串字面量嵌入 `filtersUsage()` 的 `fmt.Fprint(os.Stderr, ...)`，注意不要为上面代码块的 Markdown 缩进而多出前导空格：写入 stderr 的文本每行顶格（`Examples:` 顶格，注释与命令行前各 2 空格），保证 `loctl filters -o json > filter.json` 等子串断言精确命中。

#### 4.4.2 `main.go` 帮助与包注释最小修改

- 文件顶部 doc 注释第 12 行 `//	loctl [global flags] filters` 改为 `//	loctl [global flags] filters [flags]`。
- `usage()` 函数 `Commands:` 段中的 `  filters                                list available import/export filters` 一行，改为 `  filters  [flags]` 开头、列对齐后接 `list and filter available import/export filters`（保持与相邻 `convert`/`batch` 行说明起始列对齐；保留连续子串 `"filters"`，`main_test.go` 断言 `filters` 继续通过）。
- 不在全局 `usage()` 新增整段 `Filters Flags:`（详细 flag 由 `loctl help filters` 承载，遵循最小改动）。

#### 4.4.3 兼容性变化与迁移

| 变化点 | 旧行为 | 新行为 | 影响与迁移方式 |
| --- | --- | --- | --- |
| stdout 前言 | stdout 首两行 `runtime: ... (endpoint ..., connected ...)`、`filters: N` 加空行 | stdout 无前言，stderr 单行摘要 `loctl: filters: runtime ...` | 裸跑终端体验不变（前言仍可见，改在 stderr）；旧脚本若 grep stdout 的 `runtime:` 需改读 stderr。因 v1.0.0 未发布且旧 stdout 未承诺机器契约，允许在 1.0.0 前收敛，CHANGELOG 明示 |
| 裸跑默认排版 | 未用 `tabwriter` 的裸 `\t` 拼接（视觉错位）+ 表头 | `tabwriter` 对齐 6 列表格（列间距 ≥2 空格） | 肉眼可读性修复；需要纯 `\t` TSV 的旧解析逻辑改用 `-o plain`（同样无表头，但不再含 stdout 前两行 `runtime`/`filters` 行） |
| 子命令 flags | 仅接受 `-h`/`--help`（`parseNoArgCommand` 内注册 0 个业务 flag），传任何 flag 报 `flag provided but not defined` | 接受 §4.1 全部筛选/格式 flag，仍拒绝位置参数、`-e`/`-t`/`-v` 后置 | 向后兼容旧合法调用 `loctl filters` / `loctl filters --help` / `loctl capabilities` |
| 参数错误时的 usage 输出 | `parseFlags` 在未知 flag 时输出 usage；位置参数时 `parseNoArgCommand` 只调 `failUsage` 不输出 usage | 未知 flag 仍输出 usage；位置参数现在也附加输出 `filtersUsage()`（PRD FR-01 规则 5 明确要求） | 仅 stderr 诊断信息增多，退出码仍为 `1`，无脚本兼容风险 |
| 退出码、全局参数、SDK | 0/1/2 及 `capabilities` 别名、`--remote`、`-e` 前置规则 | 完全保留；新增语义仅「0 匹配退出 `0`」与「写 stdout 失败退出 `2`」 | 无 SDK 版本/API 变化 |

## 5. 业务逻辑

### 5.1 参数解析与 `cmdFilters` 主流程（结构化伪代码）

`parseFilterArgs` 伪代码（描述契约步骤，实现时可微调局部变量名，但校验顺序、错误文本、退出码不得改变）：

```text
FUNCTION parseFilterArgs(args):
    fs = flag.NewFlagSet("filters", flag.ContinueOnError)
    fs.Usage = filtersUsage

    nameRaw, serviceRaw, extRaw = "", "", ""
    outputRaw = "table"
    q = filterQuery{}

    // 短/长双名绑定同一变量，默认值实参两次保持一致（参照 main.go newGlobalFlagSet）
    fs.StringVar(&nameRaw,    "name",    "", helpNameLong);    fs.StringVar(&nameRaw,    "n", "", helpNameShort)
    fs.StringVar(&serviceRaw, "service", "", helpSvcLong);     fs.StringVar(&serviceRaw, "s", "", helpSvcShort)
    fs.StringVar(&extRaw,     "ext",     "", helpExtLong);     fs.StringVar(&extRaw,     "x", "", helpExtShort)
    fs.BoolVar(&q.importOnly,  "import",  false, helpImpLong); fs.BoolVar(&q.importOnly,  "i", false, helpImpShort)
    fs.BoolVar(&q.exportOnly,  "export",  false, helpExpLong); fs.BoolVar(&q.exportOnly,  "E", false, helpExpShort)
    fs.BoolVar(&q.defaultOnly, "default", false, helpDefLong); fs.BoolVar(&q.defaultOnly, "d", false, helpDefShort)
    fs.StringVar(&outputRaw,  "output",  "table", helpOutLong); fs.StringVar(&outputRaw, "o", "table", helpOutShort)
    // 严禁注册 "e"、"t"、"v"

    IF status, ok := parseFlags(fs, args); !ok THEN
        RETURN q, status, false            // -h/--help -> (exitOK,false)；解析错误 -> (exitUsage,false)

    IF fs.NArg() > 0 THEN
        failUsage("filters accepts no arguments, got %q", fs.Arg(0))
        filtersUsage()
        RETURN q, exitUsage, false

    format = strings.ToLower(strings.TrimSpace(outputRaw))
    IF NOT slices.Contains(filterOutputFormats, format) THEN
        RETURN q, failUsage("filters: invalid --output %q (want table, plain, json, or csv)", outputRaw), false
    q.output = format

    visited = empty set
    fs.Visit(f => add f.Name to visited)

    // 固定顺序 name -> service -> ext 做空值校验与拆分规范化
    q.name, errMsg = splitAndClean(nameRaw, visited.has("name") || visited.has("n"), cleanNameTerm, "name")
    IF errMsg != "" THEN RETURN q, failUsage("%s", errMsg), false
    q.service, errMsg = splitAndClean(serviceRaw, visited.has("service") || visited.has("s"), cleanServiceTerm, "service")
    IF errMsg != "" THEN RETURN q, failUsage("%s", errMsg), false
    q.ext, errMsg = splitAndClean(extRaw, visited.has("ext") || visited.has("x"), uno.NormalizeFormat, "ext")
    IF errMsg != "" THEN RETURN q, failUsage("%s", errMsg), false

    RETURN q, exitOK, true

// splitAndClean 契约（可用普通函数返回 ([]string, error) 而非字符串，由调用方转成 failUsage）：
// - 按 "," 切分 raw，对每段调用 clean(term)，丢弃结果 == "" 的段，保留非空段相对顺序（重复词去不去重均可，匹配语义不变）。
// - 若显式传入 set == true 且结果长度为 0：返回 error，消息精确为 fmt.Sprintf("filters: --%s value must not be empty", canonicalLongName)。
// - cleanNameTerm(s)   = strings.ToLower(strings.TrimSpace(s))
// - cleanServiceTerm(s)= strings.ToLower(strings.TrimSpace(s))
// - ext 的 clean 直接传 uno.NormalizeFormat（不在 cmd/loctl 另写 TrimLeft(".") 逻辑）
// - 返回值不采用命名返回值（nonamedreturns linter 禁止）
```

> `unparam` 防护说明（本仓库 `unparam` 启用）：① 若把 `splitAndClean` 提取为带 `clean func(string) string` / `canonicalLongName string` 参数的通用函数，单测调用点须传入 ≥2 个不同常量参数值（表驱动测 `"name"`/`"service"`/`"ext"` 三种），避免被 `unparam` 报 `always receives`；`canonicalLongName` 字符串常量本身不参与比较计算以外逻辑时须被实际使用（本契约已用它拼错误消息，符合）。② 若直接在 `parseFilterArgs` 内联三段切分校验（仅约 10 行循环封装小闭包），也可完全省去 `splitAndClean` 的参数化，两种写法任选其一，均须保持上述校验顺序与错误文本不变。`parseFilterArgs` 的单测统一用表驱动并断言返回的 `filterQuery` 与 `status`，不要写多个 `_, _, ok :=` 调用点丢弃非 error 返回值。

`cmdFilters` 主流程伪代码：

```text
FUNCTION cmdFilters(ctx, args, cfg) int:
    q, status, ok = parseFilterArgs(args)
    IF !ok THEN RETURN status

    cmdCtx, cancel = defaultCtx(ctx)
    defer cancel()

    c, err = newConverter(cmdCtx, cfg()...)
    IF err != nil THEN RETURN failUsage("configuration error: %v", err)
    defer closeConverter(c)

    caps, err = c.Capabilities(cmdCtx)
    IF err != nil THEN
        fmt.Fprintf(os.Stderr, "loctl: filters: %v\n", err)
        RETURN exitFailed

    matched = filterViews(caps.Filters, q)
    IF err = writeFiltersOutput(os.Stdout, q.output, matched); err != nil THEN
        fmt.Fprintf(os.Stderr, "loctl: filters: write output: %v\n", err)
        RETURN exitFailed

    fmt.Fprintf(os.Stderr, "loctl: filters: runtime %s %s (endpoint %s), matched %d/%d filters\n",
        caps.ProductName, caps.Version, caps.Endpoint, len(matched), len(caps.Filters))
    RETURN exitOK
```

> 边界防御：`caps == nil` 在真实 `Converter.Capabilities` 成功返回时不会发生（返回非 nil 快照指针）；若测试 mock 传 `nil, nil`，实现时可防御性按空 `Filters` 与空产品信息处理（或直接不解引用 nil，避免 panic），本 SPEC 不要求为非法 mock 增加专门分支，但测试夹具必须提供非 nil `caps`。

### 5.2 筛选匹配规则与别名表（`filterViews` 伪代码）

`serviceAliases` 精确映射表（键全部小写；来源 PRD §5.1，仅这 5 项，不臆造未实测的 Math/Base 服务全名）：

| 小写键 `term` | 精确 `DocumentService` 值 | 为什么必须靠别名 |
| --- | --- | --- |
| `"writer"` | `"com.sun.star.text.TextDocument"` | 真实字符串只有 `text`/`TextDocument`，不含 `writer` |
| `"calc"` | `"com.sun.star.sheet.SpreadsheetDocument"` | 真实字符串只有 `sheet`/`Spreadsheet`，不含 `calc` |
| `"sheet"` | `"com.sun.star.sheet.SpreadsheetDocument"` | 显式别名（语义明确为精确匹配该服务） |
| `"impress"` | `"com.sun.star.presentation.PresentationDocument"` | 真实字符串只有 `presentation`，不含 `impress` |
| `"draw"` | `"com.sun.star.drawing.DrawingDocument"` | 精确映射该服务，避免仅子串碰到非 Draw 文档服务中偶然含 `draw` 的串 |

单条 Filter 匹配判定伪代码（维度间 AND，同维度词表 OR；词表为空或 nil 表示该维度未启用、直接通过）：

```text
FUNCTION matchFilter(f FilterView, q filterQuery) bool:
    IF q.importOnly  AND NOT f.Import  THEN RETURN false
    IF q.exportOnly  AND NOT f.Export  THEN RETURN false
    IF q.defaultOnly AND NOT f.Default THEN RETURN false

    // 1) 名称维度：小写后子串匹配 Name 或 UIName
    IF len(q.name) > 0 THEN
        nameLower, uiLower = strings.ToLower(f.Name), strings.ToLower(f.UIName)
        hit = false
        FOR term IN q.name:
            IF strings.Contains(nameLower, term) OR strings.Contains(uiLower, term) THEN
                hit = true; BREAK
        IF NOT hit THEN RETURN false

    // 2) 服务维度：别名命中 -> 精确等于映射服务名；别名未命中 -> 大小写不敏感子串匹配
    IF len(q.service) > 0 THEN
        svcLower = strings.ToLower(f.DocumentService)
        hit = false
        FOR term IN q.service:
            IF canonical, ok := serviceAliases[term]; ok THEN
                IF f.DocumentService == canonical THEN hit = true; BREAK
            ELSE IF strings.Contains(svcLower, term) THEN
                hit = true; BREAK
        IF NOT hit THEN RETURN false

    // 3) 格式/扩展名维度：与 internal/uno matchesFormat 同口径（NormalizeFormat(Type) 或任一 NormalizeFormat(Extensions[i]) 精确等于 term）
    //    注意：比较的是规范化后的 Type 全串精确相等，不是对 Type 做子串匹配！
    //    例如 Type="writer_pdf_Export" 规范化后为 "writer_pdf_export"（含 ToLower），--ext pdf 不会命中该 Type（除非其 Extensions 含 pdf）；
    //    而 Type="pdf" 规范化后为 "pdf"，--ext pdf 会命中 Type 分支。AC-309 测试夹具据此构造。
    IF len(q.ext) > 0 THEN
        normType = uno.NormalizeFormat(f.Type)
        hit = false
        FOR term IN q.ext:
            IF normType == term OR slices.ContainsFunc(f.Extensions, ext => uno.NormalizeFormat(ext) == term) THEN
                hit = true; BREAK
        IF NOT hit THEN RETURN false

    RETURN true

FUNCTION filterViews(filters []FilterView, q filterQuery) []FilterView:
    out = make([]FilterView, 0, len(filters))
    FOR f IN filters:
        IF matchFilter(f, q) THEN out = append(out, f)
    RETURN out   // 不排序、不修改 filters 元素、不共享向 out 追加时覆盖 filters 的底层数组
```

> `--ext` 与 `matchesFormat` 的细节对齐确认：已核对 `internal/uno/filter.go:174-182`，引擎 `matchesFormat` 为 `NormalizeFormat(f.Type) == format || slices.ContainsFunc(f.Extensions, ext => NormalizeFormat(ext) == format)`。本规格 `--ext` 与其**逐字等价**（`FilterView.Type` 对应 `Filter.Type`）。PRD AC-309 中 B 记录 `Type="pdf", Extensions=[]` 正是为了验证 `Type` 匹配分支（真实 LO 中 `Type` 常等于内部 Filter 名如 `writer_pdf_Export`，此时靠 `Extensions` 匹配 `pdf`，二者任一命中即可）。`--name` 用子串包含，而 `--ext` 用规范化后**精确相等**（不是子串，`pdf` 不会匹配 `pdfa`），帮助文案需写明这一点避免误解。

### 5.3 渲染分发与各渲染器契约（`switch case` 单一事实来源）

共享格式常量与合法值列表（定义在 `filters.go` 包级）：

| 名称 | 值 / 内容 | 使用位置 |
| --- | --- | --- |
| `filterOutputTable` | `"table"` | `filterOutputFormats` 元素、`switch case`、`fs.StringVar` 默认值引用 |
| `filterOutputPlain` | `"plain"` | 同上 |
| `filterOutputJSON` | `"json"` | 同上 |
| `filterOutputCSV` | `"csv"` | 同上 |
| `filterOutputFormats` | `[]string{filterOutputTable, filterOutputPlain, filterOutputJSON, filterOutputCSV}` | 参数合法性校验 `slices.Contains(filterOutputFormats, format)` |

`renderFilters` 分发伪代码：

```text
FUNCTION renderFilters(format string, w io.Writer, filters []FilterView) error:
    SWITCH format:
        CASE filterOutputTable: RETURN renderTable(w, filters)
        CASE filterOutputPlain: RETURN renderPlain(w, filters)
        CASE filterOutputCSV:   RETURN renderCSV(w, filters)
        CASE filterOutputJSON:  RETURN renderJSON(w, filters)
        DEFAULT:                RETURN fmt.Errorf("unsupported filters output format %q", format)
```

- `default` 分支不可省略：它是 `renderFilters` 作为独立函数被直接调用时的防御契约（AC-330 审查项）。
- 新增第 5 种格式的步骤（写入代码注释一句说明即可，不写成运行时机制）：新增 `filterOutputXxx` 常量并加入 `filterOutputFormats` → 编写 `func renderXxx(w io.Writer, filters []loconvert.FilterView) error` → 在 `renderFilters` 增加 `case filterOutputXxx:` → 更新 `filtersUsage`/README/SKILL/CHANGELOG 与测试。不改动 `filterViews`、`parseFilterArgs` 结构或 `cmdFilters` 主流程。

`writeFiltersOutput` 契约：

```text
FUNCTION writeFiltersOutput(w io.Writer, format string, filters []FilterView) error:
    var buf bytes.Buffer
    IF err = renderFilters(format, &buf, filters); err != nil THEN
        RETURN err                     // 渲染失败时 buf 内容丢弃，绝不写入 w
    data = buf.Bytes()
    n, err = w.Write(data)             // 一次 Write；即使 data 长度为 0（plain 0 匹配），写 0 字节对正常 writer 返回 (0, nil)
    IF err != nil THEN RETURN err
    IF n != len(data) THEN RETURN io.ErrShortWrite
    RETURN nil
```

> 说明：`plain` 0 匹配时 `buf` 长度为 0，`w.Write([]byte{})` 对 `*os.File`、`bytes.Buffer` 均返回 `(0, nil)`；若注入的测试 writer 对任何 `Write`（包括空切片）都报错，同样会返回 `2`（AC-318 的 `errWriter` 对非空数据返回错误即可；测试中对 `plain` 用非空 mock 结果保证覆盖非空写失败路径，或空切片也返回错误的 `errWriter` 两者均兼容本契约）。

各渲染器内部契约汇总（详细字节格式见 §4.2）：

| 渲染函数 | 输入 `w` 写入内容 | 内部缓冲与 Flush | 错误传播 |
| --- | --- | --- | --- |
| `renderTable` | 表头行（`strings.Join(filterTextHeader, "\t")` + `\n`）+ 每行 `strings.Join(filterRow(f), "\t")` + `\n` | 内部创建 `tabwriter.NewWriter(w, 0, 8, 2, ' ', 0)` | 每次写 `tw` 检查 `err`（非 nil 立即返回）；最后 `return tw.Flush()` |
| `renderPlain` | 每行 `io.WriteString(w, strings.Join(filterRow(f), "\t")+"\n")`；无表头、禁止循环 `+=` 拼串 | 无内部缓冲（直接写调用方 `w`） | 每次写检查 `err` 并立即返回 |
| `renderCSV` | `cw.Write(filterTextHeader)` + 每条 `cw.Write(filterRow(f))` | 内部创建 `csv.NewWriter(w)`（`UseCRLF` 默认 `false`，无 BOM） | `cw.Write` 出错立即返回；全部写完后 `cw.Flush()` 再 `return cw.Error()` |
| `renderJSON` | 单个 JSON 数组 + 末尾 `\n` | 内部构造 `[]filterJSONItem`（nil `Extensions` → `[]string{}`；item slice 非 nil），用 `json.NewEncoder(w)`（`SetEscapeHTML(false)`、`SetIndent("", "  ")`）`Encode(items)` | `return enc.Encode(items)` |

### 5.4 生命周期与资源清理

- `filterViews`、`render*`、`writeFiltersOutput`、`parseFilterArgs` 全部为**纯内存/纯 IO 函数**，无包级可变状态（`serviceAliases`、`filterOutputFormats`、`filterTextHeader` 初始化后只读，代码与测试中均不修改其值或切片元素），因此这些函数可在测试中安全并行（不过因 `cmdFilters` 读写 `os.Stdout`/`os.Stderr` 与全局 `newConverter`，**涉及 `os.Stdout`/`os.Stderr`/`newConverter` 替换的测试函数一律不得调用 `t.Parallel()`**，与现有 `main_test.go` 测试一致）。
- `cmdFilters` 的 `defer closeConverter(c)` 在 `newConverter` 成功后立即注册，覆盖其后所有返回分支（`Capabilities` 失败、渲染/写 stdout 失败、成功），确保任何退出路径下本地 Standalone `soffice` 子进程与临时 profile 恰好关闭一次。
- `defaultCtx(ctx)` 保留现状：单次执行上下文上限 1 小时，同时响应 `main.run` 注入的 `SIGINT`/`SIGTERM` 取消信号；参数校验阶段不创建 `cmdCtx`，参数非法时立即返回，零后台 goroutine/定时器开销。

### 5.5 边缘情况（Edge Cases）闭环表

| 编号 | 边缘场景 | 处理规则与预期表现 |
| --- | --- | --- |
| E-01 | `--name "pdf"` 与 `--name " PDF "` | 后者 TrimSpace 后为 `"pdf"`，二者输出完全一致；`--name "ooxml"` 可命中 `Name` 或 `UIName` 含该片段的记录 |
| E-02 | `--service Writer`、`--service WRITER` | 解析阶段 `strings.ToLower` 成 `"writer"`，命中别名精确映射 `com.sun.star.text.TextDocument`；大小写不敏感 |
| E-03 | `--service writer,com.sun.star.text.TextDocument` | 两个值分别在 OR 分支中：第 1 个走别名精确等值，第 2 个不在别名表走子串包含（恰好包含完整服务名故命中相同集合），并集仍为 `TextDocument` |
| E-04 | `--service text` | `text` 不在别名表 → 回退子串匹配 `strings.Contains(lower(DocumentService), "text")`，命中 `com.sun.star.text.TextDocument`（若存在其他含 `text` 的服务也一并命中，符合“非别名回退子串”定义） |
| E-05 | `--service "com.sun.star.text.TextDocument "`（首尾带空格） | TrimSpace 后正常匹配；`f.DocumentService` 本身不做 Trim（上游快照字段干净） |
| E-06 | `-x .PDF`、`-x ...pdf`、`-x " .PDF "` | `uno.NormalizeFormat` 去首尾空白、去**全部**前导 `.` 并转小写，三种均得到 `"pdf"` |
| E-07 | `-x "."`、`-x ".."`、`-x " , . , .. "` | 各段经 `NormalizeFormat` 后全为 `""` 被丢弃 → 有效列表为空且显式传入 → 报 `loctl: filters: --ext value must not be empty` 退出 `1`，不启动 LO |
| E-08 | `-x "pdf,..,html"` | 丢弃空规范化段 `..`，保留 `["pdf","html"]` → 合法，按 `pdf` OR `html` 筛选 |
| E-09 | `--name pdf --name html`（重复 flag） | Go `flag` last-wins，`nameRaw` 为 `"html"`，仅按 `html` 筛选；若需 OR 应写 `--name pdf,html`（在 help 说明用逗号多值） |
| E-10 | `--export=false`、`-E=false`、`-i=false` | 布尔变量值为 `false`，对应维度视为未启用；若同时传 `-E --export=false`，last-wins 为 `false`（不筛选 Export） |
| E-11 | `--export yes`（bool flag 后空格跟非 `=value` 参数） | Go `flag` 对布尔 flag 不消费下一个 token：`--export` 置 `true`，`yes` 成为位置参数 → 触发位置参数拒绝 `loctl: filters accepts no arguments, got "yes"` 退出 `1`（不会静默成功） |
| E-12 | 过滤结果在 `caps.Filters` 中原本无序（例如 mock 逆序给出） | `filterViews` 保持输入相对顺序输出，**不自行排序**；真实快照已由上游 `internal/uno/capabilities.go` 按 `Name` 排好序，因此真实输出天然按 `Name` 有序且稳定可 `diff` |
| E-13 | 某条 `FilterView.Extensions == nil` | 文本三种格式 `strings.Join(nil, ",")` 得到 `""`（该列为空字符串，`csv` 中第 6 列为空字段）；`json` 中该字段为 `[]` 而非 `null` |
| E-14 | 某条 Filter `Import=false, Export=false, Default=false` | `filterFlags` 返回 `""`：文本三格式 `Flags` 列为空；若传 `--import`/`--export`/`--default` 任一 `true` 则该记录被过滤掉；不带方向筛选时仍正常出现在全量结果中 |
| E-15 | 字段含控制字符（异常/特殊 `UIName`，含 `\t`、`\n`、`\r`、`\v`、`\f`、`0xff`） | `csv` 由 `encoding/csv` 加引号原样保留、`json` 由 `encoding/json` 安全转义（`\t`→`\t`、`\n`→`\n`、其余 `<0x20` 控制字符转 `\u00xx`），读回均与原始字段一致；`table`/`plain` **不额外转义**（与现状一致）：`plain` 中 `\t` 会多出切分列、`\n` 会多出行；`table` 的 `tabwriter` 将 `\t`/`\v` 视为列终止、`\n`/`\f` 视为换行（`\f` 还会触发立即 flush 并输出 `\n`）、`0xff`（`Escape`，`flags=0` 未设 `StripEscape`）为成对转义起止符且字节原样输出。因此「一行一条、6 列、AC-302/AC-325 切分比对」仅在字段不含上述控制字符时成立；含换行用例只用 `csv.Reader`/`json.Unmarshal` 验证（AC-326），不对 `plain` 按行切分断言 |
| E-16 | `-o " JSON "`、`-o CSV`、`-o Table` | `TrimSpace` + `ToLower` 后分别规范为 `"json"`、`"csv"`、`"table"`，正常输出 |
| E-17 | `-o yaml`、`-o ""`、`-o " "` | 规范化后不在 `filterOutputFormats` → `invalid --output` 退出 `1`，`newConverter` 调用 0 次；注意不根据重定向文件名（如 `> a.json`）改变这一结果 |
| E-18 | stdout 被 shell `>>` 追加到已有 JSON 文件 | CLI 每次只写本次调用的完整 JSON 数组；`>>` 多次数组拼接成多段 JSON 是 shell/使用者行为，CLI 不介入也不承诺拼接后整体是单个 JSON 文档（README/SKILL 引导单次快照用 `>`） |
| E-19 | `caps.Filters` 为空（极端空 Runtime 能力表）且不传筛选参数 | `len(matched)=0, Total=0`，退出码 `0`，四种格式分别输出对应空结果，stderr 为 `matched 0/0 filters`（不报错，与 `health` 对空表判不健康是不同的命令契约） |
| E-20 | 位置参数以 `-` 开头（如 `loctl filters -- -weird`） | `flag` 遇到 `--` 停止解析后续 flag，`"-weird"` 进入 `fs.Args()` → `fs.NArg() > 0` → 报 `accepts no arguments` 退出 `1` |
| E-21 | 位置参数在前、看似 flag 的参数在后（`loctl filters extra -o yaml`、`loctl filters extra --help`、`loctl filters extra -e 127.0.0.1`） | 标准库非交错 `flag` 遇 `extra` 即停止解析，后续全部 token 进入 `fs.Args()`（`NArg()=3`、`Arg(0)="extra"`）→ 顺序 2 报 `loctl: filters accepts no arguments, got "extra"` 退出 `1`（即使带 `--help` 也是 `1` 而非 `0`）；不进入 `-o` 校验也不触发 `flag provided but not defined`，`newConverter` 调用 0 次 |
| E-22 | string flag 空格后紧跟 `-` 开头 token（`loctl filters -n --export` vs `loctl filters -n`） | 前者 `-n` 无条件消费 `"--export"` 作为搜索值（`exportOnly=false`），正常执行查询（通常 0 匹配、退出 `0`）；后者 `-n` 为末尾无值 token，报 `loctl: flag needs an argument: -n` 退出 `1` 并附 usage。需搜索 `-` 开头词用 `-n=-foo` |

### 5.6 文档同步精确契约（FR-05 展开，供工作项 W4 直接执行）

内容与 PRD FR-05 一一对应，所有修改基于文件当前磁盘内容局部替换/追加，不覆盖工作区其他未提交改动。

1. **`README.md` 与 `README.zh-CN.md`**（两份文件第 129~130 行附近的同一 CLI 示例代码块，保持中英文同步）：
   - 保留原 `loctl filters` 行，在其后紧邻补充 3~4 行示例与简短注释：
     - 按类别与方向筛选（短选项示例，如 `# Filter Writer export filters (or use long flags --service writer --export)` + `loctl filters -s writer -E`）
     - 导出 JSON 到文件（`# Save pure JSON to a file (metadata summary goes to stderr)` + `loctl filters -o json > filter.json`）
     - 导出 CSV 到文件（`loctl filters -o csv > filters.csv`）
     - 如需普通 TSV 可加一句注释提示 `-o plain`（供脚本 `cut`/`awk` 使用，无表头）。
   - 中文 README 对应注释用中文（如 `# 筛选 Writer 导出过滤器（长选项：--service writer --export）` 等），命令本身与英文版逐字一致。
2. **`skills/loctl/SKILL.md`**：
   - 第 60 行路由表 `filters` 行：`用途` 更新为「查询并筛选导入/导出过滤器（支持 `-o` 多格式）」，最小示例可保留 `loctl filters` 或写 `loctl filters -s writer -E`。
   - 第 66 行（`filters` 也接受别名 `capabilities`…）附近扩写或紧接着增加 `filters` 要点列表，写明：7 组短/长筛选与输出 flag（`-n/--name`、`-s/--service`、`-x/--ext`、`-i/--import`、`-E/--export`、`-d/--default`、`-o/--output`）、`-o` 四种取值及默认 `table`、`--service` 的 `writer/calc/impress/draw` 别名、跨维度 AND 与逗号 OR、stdout 只输出数据而 runtime/计数摘要在 stderr、0 匹配退出码仍为 `0`、写 JSON/CSV 文件的正确完整命令 `loctl filters -o json > filter.json` / `loctl filters -o csv > filters.csv`、格式只由 `-o` 决定而非文件后缀。明确提示 `filters -n` 是模糊子串而 `convert -n` 是精确 Filter 名，避免智能体误用。
   - 第 128 行附近排障第 2 步提到「用 `filters` 核对过滤器」处，可顺带补充示例 `loctl filters --ext pdf --service writer --export`（保持编号列表格式整洁）。
   - 全文不得出现 `glctl`。
3. **`skills/loctl/guides/commands.md`**（重写第 133~142 行 ``### `filters` `` 专节，定位替换时注意实际标题带内层反引号）：
   - **必须删除**旧句「输出包含 Runtime 行和过滤器表格」，改为说明：stdout 只输出所选格式的过滤器数据；Runtime 版本、端点与 `matched M/N` 摘要输出到 stderr。
   - 给出 `filters` / `capabilities` 基本命令、筛选参数表（短、长、匹配字段与规则）、`-o` 四种格式说明与重定向/管道示例（至少含 `loctl filters -s writer -E`、`loctl filters -o json > filter.json`、`loctl filters -o csv > filters.csv`、`loctl filters -E -o json | jq -r '.[].Name'`、`loctl filters -s calc -E -o plain | cut -f1`）。
   - 保留并更新退出码说明：配置/参数错误（含非法 `-o`、空筛选值、多余位置参数）退出 `1`；能力探测失败或 stdout 写入失败退出 `2`；正常执行（含 0 匹配）与 `-h/--help` 退出 `0`。保留全局 flag 须在子命令前的提醒。
4. **`CHANGELOG.md`**（`## [1.0.0] - 未发布` 下）：
   - `### 新增（Added）` 追加一条：`- loctl filters（及别名 capabilities）新增筛选参数（--name/-n、--service/-s、--ext/-x、--import/-i、--export/-E、--default/-d）与输出格式选项（-o/--output：table、plain、csv、json），筛选结果与 Runtime 摘要分别输出到 stdout 和 stderr，支持通过 > 重定向导出纯净 JSON/CSV 文件。`
   - `### 变更（Changed）` 追加一条：`- loctl filters 默认输出改为 tabwriter 列对齐表格（table），原先的 runtime/filters 前言从 stdout 移至 stderr；脚本如需无表头纯制表符文本请改用 -o plain，结构化消费请用 -o json。`
5. **`docs/prd/prd-001-fr-ac.md`**：只在文件末尾（`### C.3` 表格之后）追加 `### C.4 实现状态补记（2026-12-29，CLI filters 筛选与多格式输出）`，引用块沿用「PRD 正文保留为决策时基线；本补记只登记 CLI 行为演进，不改写 FR-11/AC-005/AC-011 编号与原始验收文本。依据：`docs/prd/prd-005-loctl-filters.md`、`docs/spec/spec-008-loctl-filters.md`。」，表格登记 FR-11 / AC-005 / AC-011 现状：CLI 支持筛选与四种 `-o` 格式、stdout 纯数据 stderr 摘要、默认 `table`、退出码 0/1/2 不变（含 0 匹配为 0）。

## 6. 错误处理

### 6.1 错误分类与传播方式

错误处理严格遵循 AGENTS.md 第 10 条（Fail fast、边界返回、不层层 log-and-rethrow）：内部纯函数只 `return err`，不自行打印到 stderr；统一由 `cmdFilters` 边界打印一次并映射退出码。

| 错误来源 / 类型 | 内部函数行为 | `cmdFilters` 边界处理 | stderr 前缀/格式 | 退出码 |
| --- | --- | --- | --- | --- |
| `flag` 解析错误（`flag.ErrHelp` 除外） | `parseFlags` 处理 | 返回 `parseFlags` 的 `exitUsage` | `loctl: <err>\n` + `filtersUsage()` | `1` |
| `flag.ErrHelp` | `parseFlags` 调用 `filtersUsage` | 返回 `exitOK` | `filtersUsage()`（无前缀） | `0` |
| 参数语义校验错误（位置参数、非法 `-o`、空筛选值） | `parseFilterArgs` 用 `failUsage` 格式化并返回 `exitUsage` | 直接返回该 code | `loctl: filters: ...`（位置参数为 `loctl: filters accepts...`） | `1` |
| `newConverter` 错误 | 不处理 | `failUsage("configuration error: %v", err)` | `loctl: configuration error: <err>` | `1` |
| `Capabilities` 错误 | 不处理 | 打印 stderr，返回 `exitFailed` | `loctl: filters: <err>` | `2` |
| `renderTable`：`Fprintf/Fprintln` 写 `tabwriter` 失败 或 `tw.Flush()` 失败 | `return err` | `writeFiltersOutput` 原样 `return err` | `loctl: filters: write output: <err>` | `2` |
| `renderPlain`：写行失败 | `return err` | 同上 | `loctl: filters: write output: <err>` | `2` |
| `renderCSV`：`cw.Write` 返回 err，或 `Flush` 后 `cw.Error()` 非 nil | `return err` | 同上 | `loctl: filters: write output: <err>` | `2` |
| `renderJSON`：`enc.Encode` 序列化/写入失败 | `return err` | 同上 | `loctl: filters: write output: <err>` | `2` |
| `writeFiltersOutput` 最终 `w.Write` 失败或短写 | `return err` 或 `io.ErrShortWrite` | 打印 stderr，返回 `exitFailed` | `loctl: filters: write output: <err>` | `2` |
| `closeConverter` 的 `c.Close()` 错误（异步清理边界） | 无（defer 调用） | 由既有 `closeConverter` 打印 `loctl: <err>`，**不修改已确定的返回值** | `loctl: <close err>`（追加在已有 stderr 之后） | 保持主流程返回值（成功路径仍 `0`，失败路径仍对应非零码） |

### 6.2 重试与恢复

不适用。`filters` 单次调用执行一次 `Capabilities(ctx)` 快照读取与一次内存渲染写 stdout，**不新增任何重试机制**（PRD 非目标与 YAGNI；引擎侧自身已有的任务重试逻辑与本查询无关且不被触发）。

### 6.3 依赖失败与降级

- LibreOffice 未安装/不可达（Standalone 启动失败）或远端端点不可连（`--remote`）：由 `newConverter` 或 `Capabilities` 返回错误，分别按退出码 `1`（`newConverter` 失败沿用现状 `configuration error` 映射）或 `2` 失败退出，**不降级为空表假装成功**，也不回退去读本地缓存的能力文件。
- 磁盘写满/文件系统只读：文件创建失败由 shell 在启动 CLI 前报错（非 CLI 职责）；已打开文件写入阶段 ENOSPC 由 `w.Write` 捕获，返回 `2`，不做删除已写部分文件的尝试（CLI 并不知道目标文件路径）。

## 7. 安全设计

### 7.1 身份与权限

- 无新增鉴权概念。远端连接权限沿用全局 `--remote` / `--ssh-*` 参数与既有配置校验；本命令只读 `Capabilities()`，不加载/修改用户文档、不写文档目标路径，不需要密码参数。

### 7.2 输入安全

- 所有子命令 flag 值仅作为内存字符串匹配或输出格式选择使用，**不拼 shell 命令、不构造文件路径、不发起动态 UNO 方法名调用**，因此不存在命令注入或路径穿越面。
- `--name`/`--service` 只做 `strings.Contains` 字面量子串匹配，**不使用 `regexp`**，天然杜绝 ReDoS（正则拒绝服务）风险；任意长/特殊字符输入不会触发正则编译 panic。
- `--ext` 使用精确相等匹配，非法控制字符至多导致 0 匹配，无安全风险。
- 输出到 stdout 的 `UIName` 等字段来源于所连 LibreOffice 实例的 FilterFactory 元数据：若连接的是不可信远端实例，`table`/`plain` 原样输出文本（与现状一致）；如终端担心控制序列，可用 `-o json` 查看 JSON 转义结果（在 §11.2 风险表登记，不增加额外转义逻辑以免破坏 `table` 可读性契约）。

### 7.3 数据保护

- 输出内容仅 Filter 元数据与 Runtime 产品名/版本/端点地址，不含文档正文、密码或密钥。
- 错误信息不打印环境变量全集；stderr 摘要仅含 `ProductName`、`Version`、`Endpoint`（`Endpoint` 与旧实现 stdout `runtime:` 行中已公开的内容相同）。

## 8. 性能设计

### 8.1 负载与目标

- 数据规模：LO FilterFactory 实测约 252 条 `FilterView`（PRD §6.1 目标区间 250~1000 条）。
- 性能目标（不含 `newConverter` 与 `Capabilities()` 既有的进程启动/远程快照获取耗时）：对 1000 条记录执行一次 `filterViews` + `writeFiltersOutput`（内存 buffer 内渲染）总耗时 **`< 10ms`**。该目标为保守余量估计，通过基准或单测耗时粗测验证（不要求在 CI 写硬编码 `time.Now()` 脆弱计时断言导致抖动，可用 Go `BenchmarkFilterViewsAndRender` 作为可选测量手段，非强制交付门禁；验收以算法复杂度与无多余 UNO 调用审查为准）。
- 内存开销：输出 `bytes.Buffer` 在 1000 条 JSON 全量下约数百 KB（< 2MB），与既有 CLI 常驻内存相比可忽略，不引入流式分段 flush 或临时文件落盘缓冲。

### 8.2 实现策略

- **零额外 UNO 调用**：每次执行严格只调用 1 次 `Capabilities(ctx)`（不调用 `RefreshCapabilities()`、不调用 `Runtime(ctx)`），筛选维度判断全在本地内存完成。
- **字符串预处理前置**：`--name`/`--service` 词表在 `parseFilterArgs` 阶段一次性完成 `ToLower` 与规范化，避免在 `O(记录数 × 词数)` 内循环里对每个词重复转小写；`f.Name`/`f.UIName`/`f.DocumentService` 的小写化在每条记录的维度判断内只做一次（仅在该维度词表非空时计算），`normType` 同样仅在 `q.ext` 非空时计算一次。
- **切片预分配**：`filterViews` 结果用 `make([]FilterView, 0, len(filters))` 预分配容量避免多次扩容（拷贝的是 `FilterView` 值结构体；不修改其中的 `Extensions` 切片，满足 AC-319 不污染原快照要求）；JSON item 切片同样预分配长度。
- **复杂度**：过滤 `O(N × (|T_name| + |T_svc| + |T_ext| × |Ext|))`，渲染 `O(M)`（N≤1000，M≤N），无线性外膨胀。

### 8.3 数据访问

不适用（无 SQL/ORM/文件索引访问）。

## 9. 测试与验证

### 9.1 单元测试基础设施与约束（全部新增在 `cmd/loctl/filters_test.go`，不改 `main_test.go`）

仓库质量门要求总语句覆盖率 ≥ 85%（当前基线约 87.7%~90%），`cmd/loctl` 新增代码必须配套充分单测且保证 `make check` 0 lint issues（遵循 `.golangci.yaml` 规则，先 `make fmt` / `make lintfix` 再 `make lint`）。

1. **不改共享测试文件**：
   - `main_test.go` 中 `TestGlobalUsage`、`TestRunCommandDispatch`、`TestHelpExitsZero`、`TestHelpCommand`、`TestFlagParseErrorsUseLoctlPrefix`、`TestCommandConfigFailures` 等已核对全部兼容（`"Usage:\n  loctl filters"` 前缀子串匹配、未知 flag 错误文案、`-h`/`--help` 退出 `0`、`invalidConfig` 退出 `1`），**保持不动**。
   - `filters_test.go` 既有函数 `TestFilterFlags`、`TestFiltersUsage`、`TestFiltersRejectsPositionalArguments`、`TestCmdFiltersHelp`、`TestCmdFiltersInvalidFlags`、`TestCmdFiltersConfigFailure`、`TestCmdFiltersSuccess`、`TestCmdFiltersCapabilitiesError` 保留。注意 **`TestCmdFiltersSuccess`（`filters_test.go:78`）现有夹具是 `ProductName: "LibreOffice"`、`Version: "26.8.0.0"`、`Filters` 仅 1 条 `writer_pdf_Export`，且调用参数传 `invalidConfig`（靠 `withMockConverter` 替换 `newConverter` 忽略 `cfg` 才成功）**。扩充它时用临时文件捕获 `os.Stdout` 断言输出内容，stderr 期望串**按夹具字段动态拼接**，不要硬编码其他用例的 `26.8.3.1`/`matched 3/3`：

     ```go
     wantSummary := fmt.Sprintf("loctl: filters: runtime %s %s (endpoint %s), matched %d/%d filters\n",
         caps.ProductName, caps.Version, caps.Endpoint, len(caps.Filters), len(caps.Filters))
     ```
2. **本地测试替身与写错误 writer（定义在 `filters_test.go`，不修改 `main_test.go` 的 `fakeConverterClient`）**：
   - 嵌入覆写替身：`type filtersMockConverter struct { *fakeConverterClient; closeCalls int; capsCalls int }`（注意**嵌入字段与下方普通字段之间必须空一行**，否则触发已启用的 `embeddedstructfieldcheck` `empty-line: true`）。覆写 `Close()` 时执行 `m.closeCalls++; return m.fakeConverterClient.Close()`（直接复用内嵌的 `closeErr` 字段，不要在外层另声明同名 `closeErr` 字段）；覆写 `Capabilities(ctx)` 时 `m.capsCalls++` 后委托 `m.fakeConverterClient.Capabilities(ctx)`。纯复用 `withMockConverter(t, m)` 场景直接调既有函数；需要统计 `newConverter` 调用次数（如 AC-305 `newCalls == 0`）时另写本地 `withCountingConverter(t, client cmdConverter) *int`（闭包计数并将 `*int` 返回，计数变量逃逸到堆安全），内部 `t.Cleanup` 恢复原始 `newConverter`（不要在同一测试里叠加调用两个都会改 `newConverter` 的 helper 又误以为互不覆盖）。
   - `errWriter` 与 `shortWriter` **仓库现有代码中并不存在**，必须在 `filters_test.go` 自行定义，精确代码如下（全文统一用带字段名的 `errWriter{err: syscall.ENOSPC}`）：

     ```go
     type errWriter struct{ err error }

     func (e errWriter) Write([]byte) (int, error) { return 0, e.err }

     type shortWriter struct{}

     func (shortWriter) Write(p []byte) (int, error) {
         if len(p) == 0 {
             return 0, nil
         }

         return len(p) - 1, nil
     }
     ```

     （`shortWriter` 对 `len(p)==0` 返回 `(0, nil)`，避免 `-1`；`errWriter` 用未命名参数 `[]byte` 避免未使用参数告警；类型不写 doc 注释以符合仓库非导出声明惯例——仓库 `godoclint`/`godot` 仅在有注释时约束首词与句号。）
3. **stdout/stderr 捕获工具（防管道缓冲死锁、防恢复时机错误）**：
   - **严禁用「先同步执行 `fn()`、再 `io.Copy` 读 `os.Pipe()` 读端」的朴素管道写法捕获 stdout**：macOS/Linux 管道默认缓冲为 16KB~64KB，全量 252 条 `json`/`csv` 输出可达 50KB~150KB，一旦写满管道缓冲，`fn()` 会在 `Write` 处永久阻塞造成测试死锁。临时文件写法无缓冲上限且跨平台。既有 `captureStderr`（`main_test.go:690`）用 pipe 捕获数 KB 的 stderr/usage 远低于缓冲上限，可继续用于纯 stderr 场景。
   - **恢复时机硬约束**：必须在执行 `fn()` 后**立即显式恢复** `os.Stdout`（外层 `defer` 仅作 panic/异常兜底），然后再 `Seek` + `ReadAll`。若只靠 `t.Cleanup` 或外层 `defer` 恢复，函数返回前 `os.Stdout` 仍指向临时文件，同一测试内第二次调用会把上一次的临时文件误存为 `orig`。参照下方已通过本仓库 lint 的骨架实现：

     ```go
     func captureStdout(t *testing.T, fn func()) string {
     	t.Helper()

     	tmp, err := os.CreateTemp(t.TempDir(), "stdout-*")
     	if err != nil {
     		t.Fatalf("create temp stdout: %v", err)
     	}

     	orig := os.Stdout
     	os.Stdout = tmp

     	defer func() {
     		os.Stdout = orig
     		_ = tmp.Close()
     	}()

     	fn()

     	os.Stdout = orig

     	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
     		t.Fatalf("seek stdout: %v", err)
     	}

     	data, err := io.ReadAll(tmp)
     	if err != nil {
     		t.Fatalf("read stdout: %v", err)
     	}

     	return string(data)
     }
     ```

   - 同一测试既要捕获 stdout 又要精确捕获 stderr 时，编写 `captureBoth(t, fn func() int) (stdout, stderr string, code int)`：同样用两个 `os.CreateTemp` 文件分别赋给 `os.Stdout`/`os.Stderr`，`fn()` 返回后立即同时恢复两个变量再读回字节（避免 `captureStderr` pipe 写端 fd 赋值/嵌套恢复的时序耦合）。涉及替换 `os.Stdout`、`os.Stderr`、`newConverter` 的测试函数**一律不得调用 `t.Parallel()`**（`cmd/loctl` 现状即全部串行）。
4. **安全的 stdout 写失败注入（AC-318 命令层，等价注错口径已同步 PRD）**：
   - 等价原理：`cmdFilters` 对 `writeFiltersOutput` 的错误只做 `err != nil` 判断（无 `errors.Is(err, syscall.ENOSPC)` 特判），因此 `O_RDONLY` 返回的 `EBADF` 与磁盘满的 `ENOSPC` 进入**完全相同**的退出码 `2`、stderr 输出与 `defer closeConverter` 分支。本组合注错口径（命令层 `O_RDONLY` `EBADF` + 函数层 `errWriter` `ENOSPC`）已经维护者确认并写入 PRD AC-318 Given。
   - 测试 `cmdFilters` 整体写失败路径时，将 `os.Stdout` 替换为**以只读模式打开的普通文件句柄**（`os.Open(path)` 以 `O_RDONLY` 打开，`t.Cleanup` 恢复原 `os.Stdout` 并 `_ = f.Close()`；`(*os.File).Close` 已在 `errcheck.exclude-functions` 中，测试里 `defer f.Close()` 或 `_ = f.Close()` 均可通过）。向 `O_RDONLY` fd 调用 `Write` 会进入内核返回 `EBADF`（Windows 为访问拒绝错误；即使 `plain` 0 匹配写 `len(p)==0` 也会执行底层 `write` 并返回 `EBADF`），**不经过 `EPIPE` 分支、不触发任何信号**，四格式行为一致。
   - **SIGPIPE 机理准确说明**（更正早期草稿表述）：Go `os` 包在 `NewFile` 创建 `*os.File` 时按**真实数字 fd 是否为 1 或 2** 设置内部 `stdoutOrErr`（`os/file_unix.go`），`epipecheck` 仅在 `err == EPIPE && file.stdoutOrErr` 时调用运行时 `sigpipe()`。因此：① 真实进程 `./loctl ... | head -1` 管道关闭时触发 `SIGPIPE`（§4.3 预期，shell 见 141）；② 测试里把 `os.Pipe()` 写端（fd > 2，`stdoutOrErr=false`）赋给变量 `os.Stdout`，遇到关读端只会正常返回 `EPIPE` error，**不会**杀 `go test` 进程——但它依赖管道关闭时序、且仅 Unix 方便，不如 `O_RDONLY` 普通文件语义直接、跨平台（含 Windows CI 的 `windows-smoke`），故仍统一规定用 `O_RDONLY` 文件注入。
   - 另直接单测 `writeFiltersOutput(errWriter{err: syscall.ENOSPC}, format, rows)` 与 `writeFiltersOutput(shortWriter{}, ...)`（断言 `errors.Is(err, io.ErrShortWrite)` 为 true；禁止写 `err != io.ErrShortWrite` 直接比较，会被 `errorlint` 拦截）。
5. **测试与实现代码 lint 约束速查（本仓库 `linters.default: all`，`make check` 要求 0 issues）**：
   - **`wsl_v5`**（`after-defer` 开启，`disable` 列表中该项被注释）：连续 `defer` 集中放，最后一个 `defer` 后若还有代码**必须空一行**；函数体 `{` 后紧跟语句、`}` 前不得留空行；各语句块之间遵循仓库现有文件风格（先跑 `make lintfix`，`wsl_v5`/`gofumpt` 类格式问题大多可自动修，再 `make lint` 复查）。
   - **`perfsprint`**（`loop-other-ops: true`）：禁止在循环里用 `s += ...` 拼字符串（包括测试里拼期望多行文本）；改用 `strings.Builder` 或 `[]string` 收集后 `strings.Join`，渲染用 `io.WriteString`。多参数 `fmt.Sprintf` 与含非首尾文本的格式串（如 `"filters: --%s value must not be empty"`）不触发 `strconcat`。
   - **`nonamedreturns`**：函数签名不得写命名返回值（如 `(status int, ok bool)` 非法写法，写 `(int, bool)`）。
   - **`gocritic`**（`enable-all`）：`paramTypeCombine` 要求相邻同类型参数合并（写 `(raw, canonical string)`，不写 `raw string, canonical string`）；`importShadow`/`builtinShadow` 要求局部变量/参数不得命名 `json`、`csv`、`flag`、`slices` 或 `new`、`len`、`copy`、`cap` 等（`format`、`q`、`cw`、`enc` 均安全）。`ifElseChain` 对带初始化语句的 `if x, ok := ...; ok` 不计数，但无初始化且多层嵌套 `else if` 建议改用 `switch`。
   - **`unparam`**：多返回值函数（如 `parseFilterArgs`）测试统一表驱动在单一代码位置接收并断言所有返回值，避免在 ≥2 个调用点用 `_` 丢弃非 error 结果；带字符串/函数参数的私有辅助函数（如 `splitAndClean`）测试入参须覆盖多个不同值，避免 `always receives`。4 个渲染器本身尾调用透传 `error` 不触发 `unparam`。
   - **`godoclint` + `godot` + `intrange`**：非导出声明不写注释可通过；一旦写 doc 注释，首词必须是完整声明名（如 `// filterQuery ...`），末字符为 `.`，单行 ≤128 字符。遍历切片用 `for _, f := range filters`（`for i := 0; i < n; i++` 会触发 `intrange`）。
   - **`errorlint` / `errcheck` / `forcetypeassert` / `nolintlint`**：错误比较用 `errors.Is(err, target)`；类型断言必须 comma-ok（`w, ok := v.(*bytes.Buffer)`，禁裸 `v.(*bytes.Buffer)`）；`os.WriteFile` 权限用 `0o600`（避免 G306）；非写不可的抑制注释必须写成 `//nolint:具体linter // 具体原因`（`require-specific`、`require-explanation` 均开启，禁止裸 `//nolint`）。

### 9.2 单元测试清单（无 LO 依赖，纳入 `make check` / `go test -race ./...`）

按被测单元分组（表驱动优先，命名清晰可读）：

| 分组 | 覆盖函数 | 关键测试用例（对应 AC） |
| --- | --- | --- |
| 参数解析与前置校验 | `parseFilterArgs` / `cmdFilters`（配 `newCalls` 计数 mock） | 默认 `q.output == "table"` 且筛选全空（未显式传 flag 的默认 `""` 不误判为空值错误）；7 对短/长选项在 `parseFilterArgs` 层比较归一化后的 `filterQuery`（及 `status`）等价（含 `-i=false`/`--import=false`、`-E=false`），stdout 字节等价对比放在 `cmdFilters` 层（AC-327）；非法 `-o yaml`/`-o ""` 退出 `1` 且 `newCalls == 0`（AC-305）；`-o` 大小写与空格容忍 `-o " CSV "`（AC-304）；显式 `--name ""`/`--service " "`/`--ext ","` 及 `-n ""`/`-x "."` 退出 `1` 且错误用规范长名 `--name`/`--ext`（AC-312、AC-313、E-07）；`--ext "pdf, , html"`、`-x "pdf,..,html"` 合法（AC-313、E-08）；位置参数 `extra` 与 `-- -weird` 退出 `1` 且含 `accepts no arguments`（AC-314、E-20）；位置参数在前的非交错边界 `extra --help`/`extra -e ...` 退出 `1`（E-21）及 `-n --export` 吞值行为（E-22）；未知 flag 与 `--export=abc` 退出 `1`（AC-314）；在 `cmdFilters` 层分别执行 `[]string{"-e", "127.0.0.1:2002"}`、`[]string{"-t", "5s"}`、`[]string{"-v"}`，三者 stderr 均含 `flag provided but not defined`（且含 `-e`、`-t`、`-v` 对应 flag 名）、退出码均为 `1` 且 `newCalls == 0`（AC-328 纯黑盒断言，不调 `Lookup`）；重复 flag last-wins（E-09）；bool 后空格裸词视为位置参数报错（E-11）；`-h`/`--help` 退出 `0` 且 `newCalls == 0`（AC-315） |
| 纯筛选逻辑 | `filterViews` | `--name` 对 `Name` 与 `UIName` 的大小写不敏感子串及 OR（AC-306、E-01）；5 个别名（`writer`/`calc`/`sheet`/`impress`/`draw` 及大写 `WRITER`）精确命中对应服务不漏报（AC-307、E-02）；完整 UNO 服务名与 `spreadsheet`/`chart`/`text` 子串回退（AC-308、E-03、E-04）；`--ext .DOCX` 命中 `Extensions`、`--ext PDF` 命中 `Type="pdf"`、`--ext pdf` 不匹配 `Type="writer_pdf_Export"`（验证是精确等值非子串，AC-309）；`--import`/`--export`/`--default`/`--import --export` AND（AC-310）；跨维度 AND + 同维度逗号 OR（AC-311）；`Extensions=nil` 与空标志组合（E-13、E-14）；快照只读：传入逆序切片并深拷贝备份（含 `Extensions` 切片元素副本），验证输出保序、`caps.Filters` 元素与顺序零变化、连续两次 `filterViews` 后经 `renderJSON` 渲染的输出字节一致（AC-319、E-12） |
| 渲染与分发 | `renderTable`/`renderPlain`/`renderCSV`/`renderJSON`/`renderFilters`/`writeFiltersOutput` | `table` 默认含 6 列名且经 tabwriter 对齐（解析列起始位置或断言多空格分隔、无 `runtime:`）（AC-301）；`plain` 无表头 6 列单 `\t`、无填充空格（AC-302）；`json` 八字段 PascalCase、`&` 不转义为 `\u0026`、nil `Extensions` → `[]`、末尾 `\n`、可 `json.Unmarshal`（AC-303）；`csv` `csv.ReadAll` 读回 `N+1` 行 × 6 列且与 `plain` 按 `\t` 切分列逐值一致、表头精确（AC-325，夹具字段**不含 `\t`/`\n` 等控制字符**）；`csv` 含 `PDF, "Portable" Format`、`Line1\nLine2` 的 `UIName` 与 `["doc","docx"]` 扩展名经 RFC 4180 转义且经 `csv.ReadAll`/`json.Unmarshal` 读回原值（AC-326，**不用于 `plain` 按行切分比对**）；四种格式 0 匹配精确输出（`json` 为 `[]\n` 非 `null`、`table` 仅表头、`csv` 精确表头一行、`plain` 0 字节）（AC-316）；`renderFilters` 传入 `"yaml"` 触发 `default` 分支返回非 nil error 且不写 `w`（AC-330）；`writeFiltersOutput` 传 `errWriter{err: syscall.ENOSPC}` 与 `shortWriter{}` 分别返回 ENOSPC 与 `errors.Is(err, io.ErrShortWrite)`（AC-318 单元层）；**`renderCSV`/`renderTable` 直调错误路径**（严禁经 `writeFiltersOutput`/`cmdFilters` 测）：① `renderCSV(errWriter{err: syscall.ENOSPC}, rows)` 与 `renderTable(errWriter{err: syscall.ENOSPC}, rows)` 用「表头+全部行总字节 `< 4096`」的小行夹具（测试先渲染到 `bytes.Buffer` 断言 `buf.Len() < 4096`）验证 `Flush`/`Error()` 分支（AC-329）；② 早退分支补齐：`renderCSV` 传单行 `> 4096` 字节记录到 `errWriter`（覆盖 `cw.Write` 非 nil 立即返回）、`renderPlain` 用第 2 次 `Write` 才失败的 writer 配 2 行数据（覆盖中途返回）、`renderTable` 用字段内嵌 `\f`（触发 `tabwriter` 在 `Write` 阶段内部 flush）配 `errWriter` 覆盖 `tw.Write` 立即返回分支 |
| `cmdFilters` 端到端（mock converter） | `cmdFilters` / `run` | 默认 `table` 成功路径：stdout 无 `runtime:`、含夹具全部记录，stderr 摘要用 `fmt.Sprintf("loctl: filters: runtime %s %s (endpoint %s), matched %d/%d filters\n", caps.ProductName, caps.Version, caps.Endpoint, len(caps.Filters), len(caps.Filters))` 动态生成后精确相等（夹具 `Close` 返回 nil），`Close` 恰好 1 次（AC-301）；7 对短/长参数在 `cmdFilters` 层逐一对比退出码与 stdout 字节 + 混用例（AC-327 字节层）；stdout 替换为只读 `*os.File` 时四种格式均返回 `2`、stderr 含 `write output`、`Close` 恰好 1 次（AC-318 命令层）；`Capabilities` 报错返回 `2`、stdout 为空、`Close` 1 次（AC-321）；`invalidConfig` 返回 `1`、`Close` 未调用（AC-321）；重定向到真实临时文件：令 `os.Stdout` 指向 `os.Create(path)`（`path := filepath.Join(t.TempDir(), "filter.json")`，检查 `os.Create` 的 `error`）执行 `cmdFilters(t.Context(), []string{"-o", "json"}, invalidConfig)`（配 `withCountingConverter`），读文件字节与 `captureStdout` 捕获的同条件 stdout 完全一致且 `json.Unmarshal` 成功（AC-317） |
| 帮助与全局帮助 | `filtersUsage`、`usage` | `filtersUsage` 包含全部既有保留子串 + 全部 7 组短长参数名对 + `loctl filters -o json > filter.json` 与 `loctl filters -o csv > filters.csv`（AC-315）；`loctl help filters`、`loctl help capabilities`、`loctl capabilities -h` 退出 `0` 且 `newCalls == 0`（AC-315、AC-320）；全局 `usage()` 仍含 `filters` 与 `[flags]` |

### 9.3 集成测试与真实 LibreOffice 冒烟验证

1. **`LO_TEST_ENDPOINT` 门禁的真实 LO 测试（建议加入 `filters_test.go`，默认 `go test ./...` 自动 Skip，不影响无 LO 环境）**：
   - 读取 `endpoint := os.Getenv("LO_TEST_ENDPOINT")`，为空则 `t.Skip("set LO_TEST_ENDPOINT to a disposable LibreOffice instance")`（环境变量与 skip 文案出处为**仓库根目录** `content_test.go:107-110` 的 `TestIntegrationTextContent` 及 `internal/uno/integration_test.go:45` 的 `endpointEnv` 常量——注意仓库另有同名的 `cmd/loctl/content_test.go`，它不是该出处；`cmd/loctl` 目录当前尚无 `LO_TEST_ENDPOINT` 测试，本次为新增首个）。
   - 令 `os.Stdout` 指向临时文件，调用 `run([]string{"--remote", "-e", endpoint, "filters", "-s", "writer", "-E", "-o", "json"})`（也可同时覆盖 `-o csv` 经 `csv.ReadAll` 校验列数），断言退出码 `0`、`json.Unmarshal` 成功、结果长度 `> 0` 且每条 `Export == true`、`DocumentService == "com.sun.star.text.TextDocument"`，文件内不含 `runtime:` 文本（AC-322、AC-317 真实环境版）。
   - 注意：测试连接的是**一次性 scratch 实例**（按仓库工作约定：独立 profile、独立端口 2002~2010、后台方式启动，不占用其他进程正在使用的端口；`filters` 只读不 kill 实例，但仍按 scratch 隔离原则使用独立端口）。
2. **本地二进制级冒烟命令（在 LO 26.8.3.1 与 26.2.7.2 scratch 实例上人工/脚本验收，回填验收结果）**：
   - 启动 scratch headless 实例监听 `127.0.0.1:2010` 后，构建本地 CLI（`make build-cli` 产物 `dist/bin/loctl`）执行：
     - `loctl --remote -e 127.0.0.1:2010 filters` → 肉眼确认对齐表格、stderr 显示 runtime 与 `matched N/N`。
     - `loctl --remote -e 127.0.0.1:2010 filters -s writer -E -o json > /tmp/filter.json && jq length /tmp/filter.json` → 退出码 `0`，`jq` 正常解析且长度 `> 0`，`jq 'all(.[]; .Export and .DocumentService == "com.sun.star.text.TextDocument")'` 为 `true`（AC-322）。
     - `loctl --remote -e 127.0.0.1:2010 filters -x pdf -E -o csv > /tmp/filters.csv` → 用 Python `csv.reader` 或 Go 小段校验每行 6 列，终端仍能看到 stderr `matched M/N` 摘要。
     - `loctl --remote -e 127.0.0.1:2010 filters -n no_such_zzz -o json` → 退出码 `0`，stdout 为 `[]`。
     - `loctl filters -e 127.0.0.1:2010` → 报 `flag provided but not defined: -e` 退出 `1`（未误连端点）。
     - 不带 `--remote` 直接 `loctl filters -s impress -E -o json`（Standalone 自启本地 LO 后自动回收）：退出码 `0`，执行后无残留 `soffice` 子进程。
   - **AC-322 版本范围与验收证据约束（更正早期草稿的 CI 兜底表述）**：PRD AC-322 的 Given 为「本地可启动 LibreOffice **26.8.3.1**」，即 AC-322 的必测目标版本是 **26.8.3.1**。经核实 `.github/workflows/ci.yml:172` 的 LO 版本矩阵只执行 `go test -p 1 ./internal/uno ./internal/engine . -run '...'`，**不包含 `./cmd/loctl`**，因此在 `filters_test.go` 新增的 `LO_TEST_ENDPOINT` 测试**在现有 CI 矩阵中永远不会被运行**，CI 不能作为任何版本的兜底验证手段（且 §2.4 明确本需求不修改 `.github/**`）。验收规则：AC-322 必须在真实安装了 26.8.3.1 的环境上运行上述 `LO_TEST_ENDPOINT` 测试或二进制冒烟并取得退出码 `0` 的结果后方可标记通过；若实施机只有其他版本（如 26.2.7.2）而无 26.8.3.1，可在其他版本上做附加冒烟并在交付说明中如实记录实测版本，同时把 AC-322 明确标为「待 26.8.3.1 环境实测回填」，交由具备 26.8.3.1 环境的维护者补验，**严禁虚报 26.8.3.1 已测或用 CI 名义替代实测**。

### 9.4 需求与验收标准验证映射

| 来源引用 | 验收标准或约束摘要 | 验证方式 | 对应测试 / 检查点 | SPEC 章节 | 确认状态 |
| --- | --- | --- | --- | --- | --- |
| AC-301 | 默认 `table` 输出对齐且 stdout/stderr 分离、资源 Close | 单元测试 | `filters_test.go` 默认参数用例 + `TestCmdFiltersSuccess` 扩充 | §4.2.2、§5.1 | 已确认 |
| AC-302 | `plain` 纯 `\t` TSV 无表头无填充 | 单元测试 | `renderPlain` 单测（列数与分隔符精确断言） | §4.2.3 | 已确认 |
| AC-303 | `json` PascalCase 八字段、不转义 `&`、nil `Extensions`→`[]`、末尾换行 | 单元测试 | `renderJSON` 单测 + `json.Unmarshal` | §3.3、§4.2.5 | 已确认 |
| AC-304 | `-o` 大小写与长短名兼容 | 单元测试 | 表驱动 `--output JSON`、`-o Table`、`-o Plain`、`--output CSV` | §4.1、§4.2 | 已确认 |
| AC-305 | 非法 `-o` 前置拦截不启动 LO | 单元测试 | `-o yaml`、`-o ""` + `newCalls == 0` | §4.2.1 | 已确认 |
| AC-306 | `--name` 双字段子串大小写不敏感 | 单元测试 | `filterViews` 用例 | §5.2 | 已确认 |
| AC-307 | `--service` 核心别名不漏 Writer/Calc/Impress | 单元测试 | `writer`/`calc`/`impress` 三用例 | §5.2 | 已确认 |
| AC-308 | `--service` 完整名与子串回退 | 单元测试 | 完整 `TextDocument` 与 `spreadsheet` 用例 | §5.2 | 已确认 |
| AC-309 | `--ext` 规范化、`Extensions` 与 `Type` 两分支精确匹配 | 单元测试 | A（`Extensions=["docx"]`）与 B（`Type="pdf"`）用例 | §5.2 | 已确认 |
| AC-310 | 方向与 Default 筛选及 `--import --export` AND | 单元测试 | 四类布尔组合用例 | §5.2 | 已确认 |
| AC-311 | 跨维度 AND、同维度逗号 OR | 单元测试 | `--service writer,calc --ext pdf --export` | §5.2 | 已确认 |
| AC-312 | 显式空筛选值拦截 | 单元测试 | `--name ""`、`--service " "`、`--ext ","` + `newCalls == 0` | §4.2.1 | 已确认 |
| AC-313 | 空白段/全空值边界 | 单元测试 | `--ext "pdf, , html"` 成功；`--name " , "`、`-x "."` 等退出 `1` 且不建 converter | §4.2.1、§5.5 | 已确认 |
| AC-314 | 位置参数与未知 flag 拒绝 | 单元测试（含既有 `TestFiltersRejectsPositionalArguments`、`main_test.go` 未知 flag 用例） | `extra`、`--no-such-flag`，`newCalls == 0` | §4.2.1、§4.3 | 已确认 |
| AC-315 | 帮助完整且免启动 LO | 单元测试 | `TestFiltersUsage` + `filters --help`/`help filters`/`capabilities -h` | §4.4.1 | 已确认 |
| AC-316 | 0 匹配四种格式输出与退出码 `0` | 单元测试 | 四种格式 0 匹配表驱动测试（`json` 精确 `[]\n`） | §4.2、§5.3 | 已确认 |
| AC-317 | 重定向落盘为合法 JSON 文件 | 单元测试（临时文件重定向）+ 真实 LO 冒烟（`>`） | 文件字节与直接 stdout 捕获一致、`json.Unmarshal`/`jq` 成功 | §4.2、§5.3、§9.3 | 已确认 |
| AC-318 | stdout 写失败返回 `2` 且 `Close` 1 次 | 单元测试（等价注错口径已同步 PRD） | 命令层：只读 `*os.File`（`O_RDONLY`）赋给 `os.Stdout`（返回 `EBADF`、不经 `EPIPE`、全平台无信号），夹具 `Close()` 返回 nil，四格式均退 `2` 且 stderr 含 `write output`、`Close` 恰好 1 次；函数层：`writeFiltersOutput` 传 `errWriter{err: syscall.ENOSPC}` 验证 `ENOSPC` 透传 + `shortWriter{}` 验证 `io.ErrShortWrite` | §4.3、§9.1、§9.2 | 已确认 |
| AC-319 | 顺序稳定且不污染原快照 | 单元测试 | 深拷贝对比 `caps.Filters`、两次输出字节比对 | §5.2 | 已确认 |
| AC-320 | `capabilities` 别名一致 | 单元测试 | `filters` 与 `capabilities` stdout 字节比对 | §4.1、§4.4 | 已确认 |
| AC-321 | 配置错误退 `1`、能力获取失败退 `2` 不回归 | 单元测试（含既有 `TestCmdFiltersConfigFailure`、`TestCmdFiltersCapabilitiesError`） | `invalidConfig` 与 `capsErr` 用例 | §4.3 | 已确认 |
| AC-322 | 真实 LO 26.8.3.1 冒烟 | `LO_TEST_ENDPOINT` 集成测试 + 真实二进制 + `jq` 验证（须在装有 26.8.3.1 的环境实测） | §9.3 步骤；现有 CI 矩阵不运行 `./cmd/loctl` 测试，不能作为兜底；未实测 26.8.3.1 前不得标通过 | §9.3 | 已确认（环境依赖，未实测前状态为「待 26.8.3.1 实测」） |
| AC-323 | 文档与技能同步完整 | 审查 / grep 检查 | 检查 `README.md`、`README.zh-CN.md`、`skills/loctl/SKILL.md`、`skills/loctl/guides/commands.md`、`CHANGELOG.md` 5 份文档及 `prd-001-fr-ac.md` 补记 + `loctl help filters`；`grep -rn glctl README* skills docs/prd/prd-001-fr-ac.md` 无残留；确认 PRD-001 正文 FR-11/AC-011 未删改 | §5.6 | 已确认 |
| AC-324 | `make check`、`make cross` 全绿且零新依赖 | 命令验证 | `make fmt`/`make lintfix` 后执行 `make check`（含 lint-config/build/race test/cover-check ≥85%/lint 0 issues）与 `make cross`；实施前后分别记录 `git hash-object go.mod go.sum` 值并比对完全一致（比 `git diff` 为空更稳，不受工作区既有基线影响） | §10.2 | 已确认 |
| AC-325 | `csv` 结构、表头与 `plain` 列值同源 | 单元测试 | 常规无控制字符字段夹具下 `csv.ReadAll` 与 `plain` 按 `\t` 切分逐值比对（含控制字符夹具按 AC-326 单独用解析器验证） | §4.2.4、§5.3、E-15 | 已确认 |
| AC-326 | `csv` RFC 4180 特殊字符转义 | 单元测试 | 逗号、双引号、换行、多扩展名 `Extensions` 往返断言 | §4.2.4 | 已确认 |
| AC-327 | 全部 7 对短/长参数等价及混用 | 单元测试 | `cmdFilters` 层（mock converter）逐一对比退出码与 stdout 字节 + 混用例；`parseFilterArgs` 层补充对比归一化 `filterQuery` | §4.1、§4.2、§9.2 | 已确认 |
| AC-328 | 不吞全局 `-e`/`-t`（及 `-v`） | 单元测试（黑盒行为断言，已同步 PRD） | `cmdFilters` 分别传 `-e 127.0.0.1:2002`、`-t 5s`、`-v`：stderr 均含 `flag provided but not defined`，退出码均为 `1` 且 `newCalls == 0`（未创建 converter） | §4.1、§4.2.1、§9.2 | 已确认 |
| AC-329 | `csv` Flush 阶段缓冲错误不静默 | 单元测试（直调渲染函数） | **直调** `renderCSV(errWriter{err: syscall.ENOSPC}, rows)`（`renderTable` 同理），夹具「表头+全部行」总字节 `< 4096`（测试先断言参考输出 `< 4096`），严禁经 `writeFiltersOutput`/`cmdFilters` 验证该分支；另配 `> 4096` 大行用例覆盖 `cw.Write` 早退 | §4.2.4、§5.3、§9.2 | 已确认 |
| AC-330 | 分发可扩展、单一事实来源、`default` 兜底 | 代码审查 + 单测 | 审查 `cmdFilters` 无内联格式化、`filterOutputFormats` 与 `switch` 共用常量；单测未知 format 走 `default` 报错 | §5.3 | 已确认 |

| PRD 功能需求 | 优先级 | SPEC 落实章节 | 主要 AC |
| --- | --- | --- | --- |
| FR-01 筛选参数与组合规则 | P0 | §3.2、§4.1、§4.2.1、§5.1、§5.2 | AC-305~AC-314、AC-327、AC-328 |
| FR-02 输出格式与可扩展渲染 | P0 | §3.3、§4.2.2~§4.2.6、§5.3 | AC-301~AC-304、AC-325、AC-326、AC-329、AC-330 |
| FR-03 stdout/stderr 分离与空匹配 | P0 | §4.2、§4.3、§5.1 | AC-301、AC-316、AC-321 |
| FR-04 文件重定向与写错误处理 | P0 | §4.3、§5.1、§5.3、§5.4 | AC-317、AC-318 |
| FR-05 帮助、别名与文档同步 | P1 | §4.1、§4.4、§5.6 | AC-315、AC-320、AC-323 |

## 10. 实施计划

### 10.1 阶段与依赖

执行顺序：`W1（核心筛选与渲染）` → `W2（cmdFilters 接线、帮助文本与 main.go 最小更新）` → `W3（单元测试与真实 LO 验证）` → `W4（文档/技能/CHANGELOG/PRD-001 补记同步）` → `W5（全量质量门、交叉编译与验收核对）`。

- W1 与 W2 都在 `cmd/loctl/filters.go`（W2 额外碰 `main.go` 两行），应由同一实施者连续完成，避免并行改同一文件冲突。
- W4 只改 Markdown 文档，可在 W1/W2 完成后与 W3 并行进行，但提交/交付前须统一核对命令示例与实际 help 一致。
- 开始 W1 前先记录 `git status --short`，保留工作区已有的他人未提交改动；只对本 SPEC §2.4 列出的文件做局部修改。

### 10.2 工作项映射（本地工作项编号，非外部任务系统 Issue）

| 工作项 | 内容 | SPEC 章节 | 优先级 | 依赖 |
| --- | --- | --- | --- | --- |
| W1：查询与渲染核心 | 定义 `filterOutput*` 常量与 `filterOutputFormats`、`serviceAliases`、`filterQuery`；实现 `parseFilterArgs`、`filterViews`/`matchFilter`、`filterTextHeader`/`filterRow`、4 个渲染函数、`renderFilters`、`writeFiltersOutput` | §3、§4.1~§4.2、§5.1~§5.3 | P0（高） | — |
| W2：命令入口与帮助接线 | 重写 `cmdFilters` 主流程（保留 `filterFlags` 不动）；更新 `filtersUsage()`（含 Examples 与短长双名说明）；最小修改 `main.go` 包注释第 12 行与 `usage()` 的 `filters` 行 | §4.2、§4.3、§4.4、§5.1 | P0（高） | W1 |
| W3：测试与冒烟 | 在 `filters_test.go` 新增计数替身、`captureStdout`/`captureBoth`（临时文件式）、`errWriter`/`shortWriter`、表驱动单测覆盖 AC-301~AC-321、AC-325~AC-330；加 `LO_TEST_ENDPOINT` 冒烟测试；本机有 scratch LO 时执行 §9.3 二进制级冒烟（AC-322 须 26.8.3.1 实测，缺 26.8.3.1 环境时如实标待回填，不以 CI 兜底） | §9.1、§9.2、§9.3 | P0（高） | W2 |
| W4：文档与技能同步 | 更新 `README.md`（约 129~130 行示例块）、`README.zh-CN.md`（同位置同步翻译）、`skills/loctl/SKILL.md`（60、66 及 128 行附近）、`skills/loctl/guides/commands.md`（133~142 行 ``### `filters` `` 专节）、`CHANGELOG.md`（`[1.0.0]` 的「新增（Added）」与「变更（Changed）」）、`docs/prd/prd-001-fr-ac.md`（文件末尾追加 `### C.4 实现状态补记（2026-12-29，CLI filters 筛选与多格式输出）`，格式仿照 C.3 两列表格 `| 项 | 状态 |`，引用 PRD-005 与 SPEC-008，不改 C.1~C.3） | 见 §5.6 文档同步契约 | P1（高，发布前必做） | W2（需最终 help 文本口径） |
| W5：质量门与交付核对 | 实施前先记录 `git hash-object go.mod go.sum` 基线；随后 `make fmt`（或 `golangci-lint fmt`）→ `make lintfix` → `make lint` → `make check`（确认覆盖率 ≥85% 且 lint 0 issues）→ `make cross` → `git diff --stat` 与 `git status` 审查改动范围最小且 `go.mod`/`go.sum` 哈希与基线一致 → 核对 AC-323 | §9、§10.3 | P0（高） | W3、W4 |

### 10.3 增量交付与发布策略

- **功能开关 / 灰度**：不需要。`loctl filters` 新参数与 `-o` 全部向后兼容旧合法调用，默认输出改进随 `loctl` 二进制整体发布。
- **兼容期**：旧 stdout 格式从未承诺为机器契约，且 `CHANGELOG.md` 中 `[1.0.0]` 仍为「未发布」，因此默认输出直接切换为 `table` + stderr 摘要，不保留 `--legacy` 等过渡开关（YAGNI）。机器调用方在文档引导下显式使用 `-o plain` 或 `-o json`。
- **版本归属与提交边界**：本 SPEC 不执行 `git add`/`commit`/`tag`/`push`/`release`。是否纳入 `1.0.0` 发布说明（当前已写入 `[1.0.0] - 未发布` 草稿，最终归属版本由维护者发版时确认）以及与工作区其他未提交改动的提交批次划分，由维护者决定。

## 11. 未决问题与风险

### 11.1 未决问题

**无未决技术契约或测试口径问题。** PRD §8.1 的 7 项产品决策已由维护者确认全部按推荐值执行（见 §1.3）。三视角审查发现的问题已全部修订闭环，其中两项涉及 PRD 字面测试口径的修改均于 2026-12-29 经维护者拍板并同步至 PRD-005：

1. **AC-328**：明确为纯黑盒行为断言（`-e`/`-t`/`-v` 均报 `flag provided but not defined`、退出 `1`、`newConverter` 调用 `0` 次），不再要求 `FlagSet.Lookup` 白盒检查。
2. **AC-318**：明确跨平台等价注错——`cmdFilters` 命令层用 `O_RDONLY` 文件注入 `EBADF`（验证退出码 `2`、stderr 含 `write output`、`Close` 1 次），`writeFiltersOutput` 层用 `errWriter` 注入 `ENOSPC` 与 `shortWriter` 验证错误透传，生产代码零测试钩子。

非阻塞性的维护者保留事项（不属于技术契约待定项，不在 SPEC 内擅自决定）：

- 是否将本功能正式归入 `1.0.0` 发布说明（代码与文档草稿默认写入 `[1.0.0] - 未发布` 节，维护者若调整目标版本仅需移动 CHANGELOG 条目位置，不影响代码实现）。
- 本功能提交与工作区其他未提交改动的批次切分方式（提交动作由维护者执行或在实施任务明确授权后另行处理）。

### 11.2 技术风险

| 风险 | 影响 | 缓解方式 |
| --- | --- | --- |
| 工作区已有大量未提交改动（`main.go`、`CHANGELOG.md`、`README*`、`prd-001-fr-ac.md`、`skills/loctl/*`），编辑时误覆盖他人改动 | 中（丢失并行工作成果或产生冲突） | 严格使用基于最新磁盘内容的局部 Edit；禁止 `git checkout --` / 整文件 Write 覆盖已有文件；交付前 `git diff` 检查仅包含预期 hunk |
| 大输出用同步 `os.Pipe` 捕获导致测试写满 16KB~64KB 管道缓冲后死锁，或写失败注入方式跨平台不稳定（真实 fd 1 管道 `EPIPE` 才触发 `SIGPIPE`） | 中（测试挂起/平台差异，排查困难） | SPEC §9.1 明确强制：stdout/stderr 大输出捕获一律用 `os.CreateTemp` 临时文件并在 `fn()` 后立即恢复；写失败命令层注入用 `O_RDONLY` 普通文件（返回 `EBADF`、不经 `EPIPE` 分支、全平台无信号）+ 纯函数层 `errWriter` |
| 使用者在 `plain`/`table` 模式下漏写 `-o json` 直接 `> filter.json` 后得到非 JSON 内容 | 中（用户预期偏差，非程序 bug） | PRD 已明确不做后缀嗅探；`filtersUsage` Examples、README、SKILL 全部统一展示完整写法 `loctl filters -o json > filter.json` 并注明「格式由 `-o` 决定」 |
| 漏写 `csv.Flush()` 后的 `cw.Error()` 检查导致磁盘写满返回假成功；或 AC-329 测试层级/夹具字节数不当造成「假绿」 | 高（产生静默损坏的 CSV） | SPEC §4.2.4/§5.3/§9.2 强制：AC-329 直调 `renderCSV(errWriter{err: syscall.ENOSPC}, rows)` 且夹具「表头+全部行」总字节 `< 4096`（防 `bufio` 中途 flush 走 `cw.Write` 分支或 `bytes.Buffer` 掩盖错误），漏写 `Error()` 必导致该测试失败 |
| 用户把短选项 `-e` 当作 `--ext` 输入（因 `e` 是 ext 首字母） | 低（报错信息清晰） | `filtersUsage()` 在 `-x, --ext` 行内和 Notes 中明确说明「`-e` 是全局 `--endpoint`，扩展名筛选请用 `-x`/`--ext`」；`-e` 后置立即报未知 flag（AC-328）而非静默空结果 |
| `table` 列含超长 `Extensions`（部分 Filter 有几十个扩展名）导致窄终端视觉折行 | 低（仅视觉宽度，信息完整） | 按 PRD 不截断字段保证一行一条完整信息；宽表场景引导用户先用 `-s`/`-x`/`-E` 收窄，或选 `-o plain` / `-o csv` / `-o json` |
| 不可信远端 LO 返回带 ANSI 控制符的 `UIName` | 低（终端显示干扰） | `table`/`plain` 保持原文输出；对不可信远端可用 `-o json`（JSON 自动转义控制字符）查看（§7.2） |

### 11.3 假设

- **假设 1**：`Capabilities()` 返回的 `Filters` 字段包含公开快照所需的全部 8 个字段（`Name`、`UIName`、`DocumentService`、`Type`、`Import`、`Export`、`Default`、`Extensions`）。依据：已在 `internal/engine/types.go:183-192` 核对结构体字段完全一致，`loconvert.FilterView` 是其类型别名。验证方式：编译即锁定类型。
- **假设 2**：上游真实快照中 `DocumentService` 使用标准 UNO 服务全名（如 `com.sun.star.text.TextDocument`）。依据：既有代码 `matchesDocumentService` 用精确 map key 匹配、`internal/uno` 测试与既有 mock 均使用该字面值、PRD §5.1 已确认。验证方式：`LO_TEST_ENDPOINT` 真实冒烟测试 AC-307/AC-322。
- **假设 3**：CI/本机执行 `make check` 与 `make cross` 的环境具备 Go 1.26+ 与 `.golangci-version` 指定版本的 golangci-lint（或可按 `make lint-install` 安装），以及六平台交叉编译所需的纯 Go 工具链（`CGO_ENABLED=0` 无外部 C 依赖）。依据：`AGENTS.md` 与 `Makefile` 既有门禁配置。验证方式：W5 实际运行命令退出码为 `0`。
- **假设 4**：本机默认无 `LO_TEST_ENDPOINT` 环境变量时，常规单元测试完全离线可跑、不访问真实 LibreOffice。依据：所有 `cmdFilters` 单测均通过 `withMockConverter`/自定义计数替身替换 `newConverter`；真实冒烟测试显式检查 `LO_TEST_ENDPOINT` 为空则 `t.Skip`。验证方式：无 LO 进程环境下执行 `go test -race ./cmd/loctl/...` 全部通过。
