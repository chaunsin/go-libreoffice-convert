# SPEC：M2 最小 UNO 转换链路与运行时 Filter 解析

> 输入来源：`docs/prd/` PRD v1.2 文档族、`docs/decisions-and-open-questions.md`、现有 `uno`/`urp` 实现与本地 LibreOffice/core 官方源码。
> 文档状态：可实施；仅限 M2。生成日期：2026-11-15；已检查项目提交：`11870aeb8affd6fb0faa9598d396b56cf620172c`（工作树含尚未提交的 M0/M1 实现）；官方源码基线：`34554daa75201720d66f503661ab6a6ea558eb73`。

## 1. 概述

### 1.1 目标与范围

在已通过 M0 的 URP 会话上，补齐 M2 的底层能力：本地路径转 UNO URL、读取 Runtime 信息、联合 FilterFactory 与 TypeDetection 构建能力快照、按已加载文档服务解析导出 Filter，以及真实 DOCX/XLSX/PPTX 加载、PDF 导出和关闭。

本轮不实现 `converter.New/Convert`、Worker 池、任务超时与重连、Batch、CLI 或流式管道；它们属于 M3。密码文档、close veto 的完整失败处置及版本矩阵分别在 M3/M4 验证，不能由本轮成功路径推定通过。

### 1.2 输入来源与追溯

| 来源 | 相关内容 | 对应章节 |
| --- | --- | --- |
| PRD 主文档 D3/D4、H1~H8、M2 | 同主机文件、运行时能力驱动、分层与 M2 门槛 | 全部 |
| FR-03~FR-06 | FileURL、能力表、Filter 解析、加载导出关闭 | 2~7 |
| AC-002~AC-007、AC-021~AC-023 | 三类文档、路径、Filter、能力探测与失败行为 | 9 |
| 实现记录 D1/D4、Q2~Q5 | 公开底层包、functionId 规则、已实测数据来源 | 2~4 |
| 官方 IDL 与 `documentconstants.hxx` | 方法编号、参数、异常、Flags 位值 | 4、6 |

M2 的 `Result.FilterName` 通过底层解析结果验证；高层 `converter.Result` 在 M3 才存在，不在本轮虚构。

### 1.3 关键设计决策

| 决策 | 选择 | 理由 | 状态 |
| --- | --- | --- | --- |
| 能力来源 | FilterFactory 全量枚举，按 `Type` 联合 TypeDetection | 已在 M0 对真实 Runtime 证实 | 已确认 |
| Format 匹配 | 规范化扩展名或完整内部 Type 的精确匹配 | 禁止硬编码映射或模糊后缀猜测 | 本规格定稿 |
| 文档服务 | 使用加载后 `XServiceInfo.getSupportedServiceNames`，与候选精确相交 | 同为 PDF 的 Writer/Calc/Impress 必须分流 | 已确认 |
| 快照 | 一次探测构造后不再修改；对外枚举返回深拷贝 | M3 可用原子指针持有同一不可变快照 | 本规格定稿 |
| BuildID | 无已确认稳定远程 UNO 来源时留空，不读客户端本机文件冒充 | 官方 BuildID 来自 Runtime 安装目录 `version.ini/versionrc` | 已知限制 |
| 生命周期 | 集成测试所有已加载文档均注册关闭；关闭失败使测试失败 | 本轮只验证正常关闭，不宣称 veto 已验收 | 本规格定稿 |

## 2. 架构设计

### 2.1 组件与模块

复用 `urp.Conn`、`uno.Session`、`uno.Object` 与现有类型注册表，不增加协议层抽象。

- `uno/interfaces.go`：持有 M2 所需 IDL 类型、functionId、异常和构造器。
- `uno/fileurl.go`：本地绝对路径到 `file://` URL；不检查文件存在性或目录权限。
- `uno/config.go`：经 ConfigurationProvider → ConfigurationAccess → XNameAccess 读取 `/org.openoffice.Setup/Product`。
- `uno/capabilities.go`：执行远程探测并生成 `Capabilities` 快照；包含 Runtime 信息与 `Filter` 记录。
- `uno/filter.go`：纯内存的 Format 规范化、Filter 校验与歧义处理，不发起 I/O。

依赖方向仍为 `uno → urp`；M3 的 `converter` 可在 `uno` 之上包装业务 API，本轮不反向依赖 `converter`。

### 2.2 调用顺序

1. `DiscoverCapabilities` 创建 FilterFactory 与 TypeDetection，并读取产品配置。
2. 枚举 Filter 名称，逐条 `getByName`，解码必需属性。
3. 以每条 Filter 的 `Type` 精确调用 TypeDetection；缓存相同 Type 的扩展名查询，避免三个 PDF Filter 重复读取。
4. 加载文档后调用 `getSupportedServiceNames`，再对发起时取得的快照执行 Filter 解析。
5. `storeToURL` 使用解析出的内部 `FilterName`；输出检查与文档关闭分开报告错误。

本轮不周期刷新，不在 `Session` 内隐式缓存第二份能力表。M3 连接/重连后显式调用探测并原子替换快照。

## 3. 数据模型

### 3.1 实体定义

```go
type RuntimeInfo struct {
    ProductName string
    Version     string // ooSetupVersionAboutBox 的原始字符串，不假定四段数字
    BuildID     string // 无可靠远程来源时为空
}

type Filter struct {
    Name            string
    UIName          string
    DocumentService string
    Type            string
    Flags           int32
    Extensions      []string // 仅来自 TypeDetection.Extensions
}

type Capabilities struct { /* 私有 Runtime 与已排序、去重的 Filter 切片 */ }
```

`Capabilities.Runtime()` 返回值拷贝；`Capabilities.Filters()` 返回 Filter 切片及每个 Extensions 的深拷贝。枚举结果按 Filter.Name 排序，Extensions 规范化后排序去重，不能依赖 XNameAccess 未定义的返回顺序。

Flags 使用位测试：`IMPORT=0x00000001`、`EXPORT=0x00000002`、`DEFAULT=0x00000100`、`PREFERED=0x10000000`（`FilterPreferred`，上游 `SfxFilterFlags` 拼写）。前三个来源：`include/comphelper/documentconstants.hxx`；`PREFERED` 对应上游 `SfxFilterFlags::PREFERED`（`0x10000000`），并经 26.8.3.1 运行时 `Filter.Flags` 属性实测核对。

### 3.2 数据关系与迁移

`Filter.Type == TypeDetection` 条目内部名；`Extensions` 与 `TypePreferred`（取自类型条目的 `Preferred` 布尔属性，可选）只经该关系获得。`Preferred` 是 `TypeDetection` 配置条目的运行时布尔属性（`filtercache.cxx` `sTypeProps`/`PROPNAME_PREFERRED`，未列于 `TypeDetection.idl` 文档字段表，实测存在）。类型条目的 `PreferredFilter`（字符串，指明该类型的首选 Filter）不参与导出解析。无数据库、无迁移。（2026-12-29 D23 修订：`Preferred` 布尔属性用于导出格式消歧；官方 `filtercache.cxx` 同样按 `bPreferred` 将类型排在扩展名候选首位，`soffice --convert-to docx` 实测选中 `Office Open XML Text`，与 `writer_OOXML` 条目的 `Preferred=true` 一致。）

## 4. 接口与交互契约

### 4.1 接口清单

| 接口 | 输入 | 输出/错误 |
| --- | --- | --- |
| `ConfigNode(ctx, session, nodepath)` | 非空配置节点路径 | 已查询 XNameAccess 的远程对象；保留调用链错误 |
| `Session.DiscoverCapabilities(ctx)` | 已建立会话 | 非空不可变快照；任一必需服务、枚举或属性失败即报错 |
| `Capabilities.ResolveFilter(documentServices, format, filterName, autoDetect)` | 已加载文档服务及请求字段 | 唯一 `Filter` 或可分类错误 |
| `FileURL(path)` | 非空本地路径 | 规范化绝对路径对应的 file URL |

### 4.2 M2 UNO 方法表

以下编号来自官方 IDL 继承顺序与 `typelib.cxx` 的 `pMapMemberIndexToFunctionIndex`，须由真实 Runtime 回归：

| 接口成员 | functionId | 关键签名 |
| --- | ---: | --- |
| XComponentLoader.loadComponentFromURL | 3 | string,string,long,sequence<PropertyValue> → XComponent |
| XStorable.storeToURL | 8 | string,sequence<PropertyValue> → void；IOException |
| XCloseable.close | 5 | boolean → void；CloseVetoException；继承两个 broadcaster 方法 |
| XNameAccess.getByName/getElementNames/hasByName | 5/6/7 | 继承 XElementAccess 的两个方法 |
| XServiceInfo.getSupportedServiceNames | 5 | → sequence<string> |
| XMultiServiceFactory.createInstanceWithArguments | 4 | string,sequence<any> → XInterface |

加载属性至少显式包含 `Hidden=true`、`ReadOnly=true`、`MacroExecutionMode=short(0)`、`UpdateDocMode=short(0)`；导出包含 `FilterName=string` 与 `Overwrite=boolean`。

### 4.3 输入规则与错误契约

- `FilterName` 是精确、区分大小写的内部名；显式指定时不回退到 Format 猜测。首尾空白按空值以外的无效内部名处理，不静默改写成另一 Filter。
- Format 先做 `strings.TrimSpace`，再去除所有前导 ASCII `.`，最后 `strings.ToLower`；规范化后为空返回 `ErrInvalidRequest`。
- `FilterName` 与 Format 均空，或 `autoDetect=false` 且 FilterName 空：`ErrInvalidRequest`。
- 显式 Filter 不存在：`ErrFilterNotFound`；存在但无 EXPORT 或文档服务不匹配：`ErrUnsupportedFormat`。
- 自动解析仅保留 EXPORT 且 DocumentService 与已加载文档服务相交的 Filter。Format 与规范化 Extensions 之一相等，或与完整内部 Type 的规范化形式相等才命中；不解析 MIME、UIName、FilterName 后缀或静态别名。
- 多命中时依次按三级快照属性消歧（2026-12-29 D23 修订，替代原“仅保留 DEFAULT，否则歧义”规则）：① `Flags & DEFAULT != 0`；② `TypePreferred`（即 `TypeDetection.Preferred`）；③ `Flags & PREFERED != 0`。每级仅当子集非空且严格小于当前候选集时收窄；任一阶段后恰好剩 1 个即采用，否则继续下一阶段；三级后仍多命中（如 `html`/`xml` 等多方言后缀）报 `ErrAmbiguousFilter` 并列出剩余候选 Filter 名。全程只读快照字段，不查静态 Filter 映射表，保持 `ResolveFilter` 纯函数。
- 零命中为 `ErrUnsupportedFormat`，附当前文档服务内可用 Format 线索，排序去重；能力探测失败不得误报为该错误。
- M3 的 `converter.Error` 再包装/映射这些底层错误；本轮不提前建立第二套业务错误体系。

### 4.4 兼容性变化

`uno`/`urp` 是已决定公开的底层包（实现记录 Q2）；本轮只增加底层 API，不修改 M0/M1 行为。PRD 与 AGENTS 中“公共 API 不暴露 UNO 类型”的既有措辞冲突仍由原记录跟踪，本规格不擅自修改 PRD。

## 5. 业务逻辑与生命周期

能力表任一 Filter 缺少或错型 `Name/UIName/DocumentService/Type/Flags` 时返回含 Filter 名、属性与阶段的错误，不静默跳过。TypeDetection 服务不可用、枚举为空或联合查询失败返回错误；单一条目没有 Extensions 字段按空线索处理（字段存在但类型错误仍失败）。

Filter 解析失败不得调用导出或创建输出；已加载文档仍必须关闭。M2 正常路径调用一次 `close(false)`。veto 有限重试、dispose 所有权与 Worker 摘除属后续 M3，不由本轮宣称完成。

## 6. 错误处理与恢复

所有 UNO 异常沿用 URP 错误链，外层使用 `%w` 添加 service、op、条目与属性上下文。配置或能力读取无降级为空表。M2 不做任务重试、自动重连、输出原子替换或 veto 重试；真实测试失败时显式报告，不用跳过替代失败。

## 7. 安全设计

SDK 不启动 LO；真实测试只连接预先启动的独立 profile/端口。路径不得直接字符串拼接成 URL。宏与外部更新采用第 4 节的显式禁止值。目录白名单、文件大小限制、密码交互处理及临时文件策略属于 M3，不能因本轮未实现而宣称满足 AC-018/AC-021 全部内容。

## 8. 性能设计

本轮不设吞吐目标。相同 Type 的 TypeDetection 查询在一次探测中复用；每次探测仍是完整新快照，不做增量合并。三类文档的加载、导出、关闭与端到端耗时可由集成测试日志记录，不据此宣称 M4 基准已完成。

## 9. 测试与验证

### 9.1 单元测试

使用标准库 `testing`、命名子测试，无需 LO：

- 所有 M2 functionId、类型注册、PropertyValue/NamedValue 字段顺序。
- FileURL 中文、空格、`#`、`%`、`?`、相对路径与 Windows 形状。
- Format 的 `.PDF`、` PDF `、空值、多点前缀；显式 Filter 各失败分支；三级消歧（`DEFAULT`/`TypePreferred`/`PREFERED` 各自的唯一命中、子集不缩小、跨阶段优先级）；扩展名和 Type 精确匹配；服务隔离；错误线索稳定性；返回快照深拷贝。
- 属性解码的缺失、错型、空表与 TypeDetection 联合失败；纯解析失败无外部副作用。

### 9.2 集成测试

仅在 `LO_TEST_ENDPOINT` 存在时运行，连接 LibreOffice 26.8.3.1：

1. 配置与完整能力表读取，确认 PDF Flags/Type/Extensions 和产品信息。
2. 对 DOCX/XLSX/PPTX 各加载一次，取得服务名，从能力表自动解析 `.PDF`，导出中文/空格/`#` 路径 PDF，检查 `%PDF-`，并关闭文档。
3. 至少一个输入文件路径包含中文、空格、`#`；不能仅覆盖输出路径。
4. 记录实际 FilterName、服务名、输出大小与 Runtime 信息；26.2.x 不在本机测试中宣称通过。

### 9.3 需求映射

| 来源 | 本轮验证 | 尚未覆盖 |
| --- | --- | --- |
| AC-002 | 三类文档经能力表解析并转 PDF | 高层 `converter.Result` 属 M3 |
| AC-003 | FileURL 单测 + 特殊字符输入/输出实测 | — |
| AC-004 | 成功与导出失败路径均注册关闭 | veto 属 AC-024 |
| AC-005 | 完整底层快照与 Runtime 信息 | CLI、BuildID 稳定来源 |
| AC-006/007/021 | 纯解析单测与真实 Filter 使用 | AutoDetect 的高层 API、密码文档 |
| AC-022 | 快照不可变、同源联合、并发读取副本与 race | M3 重连 singleflight |
| AC-023 | 空表、服务/属性失败的明确错误 | M3 建连策略 |

## 10. 实施计划

先补 ConfigNode 使已有探针可编译，并完成官方接口契约核验；随后实现快照与纯 Filter 解析及单测；再扩展真实三类转换并修复协议偏差；最后执行 `make check`（其中 `make test` 含 `-race`）与真实 Runtime 回归，更新实现记录。没有发布或 Git 提交步骤。

## 11. 未决问题与风险

- BuildID 尚无稳定远程 UNO 来源，本轮留空并记录；不得读取客户端安装文件替代远端事实。
- `close(false)` veto、密码交互、Worker 超时摘除与重连是后续范围，未验证前保持未完成。
- 本机仅 26.8.3.1；26.2.x 兼容性须由后续矩阵实测。
- M2 的底层错误与 M3 `converter.Error` 的映射在实施 M3 时统一，避免形成两套真相。
