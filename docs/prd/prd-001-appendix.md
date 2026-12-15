# PRD-001 · 附录：架构决策记录（ADR）与评审档案

- 所属主文档: [`prd-001-go-libreoffice-uno-urp-converter.md`](prd-001-go-libreoffice-uno-urp-converter.md)
- 姊妹文档: [`prd-001-fr-ac.md`](prd-001-fr-ac.md)（功能需求与验收指标）
- 版本: v1.2（由 v1.1 单文档拆分，内容未删减）
- 最后更新: 2026-11-15
- 承载: 背景/痛点/方案对照（Why）、最高风险与 R1~R8、矛盾消解 CR-1~CR-10、评审档案、官方参考
- 引用约定: `D/H/A/US/M/G` 见主文档；`FR-xx` / `AC-xxx` 见子文档 A

> **历史状态注记（2026-12-12 及后续）**：本附录保留为 2026-11-15 v1.2 的附录与 CR 快照。首次发布范围、验收门槛及现行实现约定以 [SPEC-006 §12](../spec/spec-006-v1.0-release-readiness.md#12-首次发布验收清单2026-12-12) 与 [SDK 开发指南](../sdk-guide.md)、[架构落地说明](../architecture.md)、[兼容性记录](../compatibility.md) 为准；后续范围调整见[决策记录 §6.30](../decisions-and-open-questions.md)。

---

<a id="adr-a"></a>

## A. 背景、痛点与方案取舍

> 关键决策的**结论**保留在主文档 §4.2；本附录只承载论证依据与备选方案对照。

### A.1 现状与痛点

Go 服务需要把 Office 文档高保真转为 PDF（或其他格式）时，目前可用的路径都有明确缺陷（2026-11-14 检索结论，未发现成熟的 pure-Go UNO/URP 客户端实现）：

| 现有路径 | 做法 | 主要问题 |
| --- | --- | --- |
| `os/exec` + `soffice --headless --convert-to` | 每次转换起子进程 | 进程启动开销大、并发需自己管 Profile、超时难以真正中断、容器内进程管理复杂、无法复用常驻会话 |
| Python `unoconv` / pyuno、Java JODConverter | Go 侧跨语言中转 | 引入额外运行时与依赖、部署体积与运维成本上升、语言栈割裂 |
| LibreOfficeKit 绑定（如 `github.com/docgo/libreofficekit`，purego 动态加载） | 加载本地 `liblibreofficekit.so` | 虽无 cgo，但仍是**本地**动态库依赖，不支持远程 Runtime；LOK C API 非线程安全、需全局串行化，且需本地完整 LO 安装路径 |
| 纯 Go 文档库（unioffice / gooxml 系） | 自己渲染导出 | 复杂表格、公式、嵌入对象、字体排版保真度不足 |
| 云端转换 API | HTTP 上传 | 数据出网、按量计费、合规与延迟不可控 |

**用户真实痛点**：需要一个能被 Go 服务直接 `import`、单二进制部署、可长期常驻复用、故障可隔离的文档转换能力；同时不希望在 Go 进程里再塞一套 Python/Java 或 cgo 依赖。


### A.2 方案对照与取舍

| 方案 | 优点 | 缺点 | 结论 |
| --- | --- | --- | --- |
| **Pure-Go UNO/URP 客户端 + 外部 Headless Runtime** | 纯 Go、无 cgo、无语言中转、常驻会话可复用、流式数据管道资源可控；URP 本身是远程协议，但 **v1.0 仅支持同主机共享文件系统（D3）** | URP 线协议无完整公开规范，实现风险与工作量最高 | **采用**（本 PRD） |
| `exec.Command` + `--convert-to` | 实现最快、社区资料多 | 违反 H3；启动开销、超时不可中断、Profile 冲突 | 不采用 |
| Python/Java UNO 桥接 | 官方 SDK 成熟 | 违反 H3；额外运行时与部署成本 | 不采用 |
| LibreOfficeKit / purego 绑定 | 无 cgo，API 面较广 | 依赖本地 `.so`、非远程、LOK 非线程安全、需本地安装路径 | **不采用**；切换 LOK 属产品定位变更，须独立提案（§0.2），不是本 PRD 的备选路径 |
| 纯 Go 渲染库 | 单二进制、无外部依赖 | 复杂排版保真度不足 | 不采用 |
| 云转换 API | 免运维 | 数据出网、成本与合规问题 | 不采用 |


---

<a id="adr-b"></a>

## B. 关键取舍论证

> 主文档 §4.2 的 10 条关键决策为定稿结论。方案级优缺点对照见 A.2，取舍理由（H3/D2 边界、H8 能力表数据来源、D5 流式边界、M0 一票否决）已写入主文档 §0.2 与 §4.2，此处不重复。

---

<a id="adr-c"></a>

## C. 风险档案

### C.1 最高风险与 M0 必验技术风险（R1~R8）

**Go 实现 URP 客户端的工作量及协议兼容性，是项目成败的决定因素。** UNO API 文档相对完整，但 URP 作为底层远程对象协议缺少可直接实现客户端的完整公开线协议规范；握手、消息编码、远程对象标识、类型描述与调用关联必须依据 `binaryurp` / `bridges` 源码与实测。里程碑 M0 的统一门槛（FR-01）即为此设置：未通过即停止 URP 路线后续开发并触发方案复评；任何替代路线（含 LibreOfficeKit、LO 侧零落地流式）须独立提案，不得用不完整实现勉强推进。

**M0/M2 必验技术风险**（评审补充，未验证不得宣称已解决）：

| # | 风险 | 缓解 / 验证 |
| --- | --- | --- |
| R1 | 固定协议测试向量拿不到官方参考字节流 | 与官方 SDK 客户端交叉验证；无法取得时在 M0 报告说明替代方案，不宣称已验证 |
| R2 | **能力表拼装**：官方 Filter 属性无 `Extensions`，`Type` 为内部名 | 联合 `TypeDetection`；M0 实测 `getByName` 返回集；H8 禁止虚构字段（FR-04） |
| R3 | `Flags` 位值 / `DocumentService` 判定跨版本稳定性 | 查官方源码确认，由 SPEC 定稿常量 |
| R4 | `close(false)` 被 veto、LO 内部转换无法被 `context` 中断 | 有限重试 + 状态不确定摘除 + 「可接受新加载」探针（FR-05 / FR-09） |
| R5 | 重连到未重启实例存在残留任务 | 全量重建对象链 + 探针失败保持摘除，交部署系统 kill-restart |
| R6 | 落盘原子性（Windows / 跨 FS / 符号链接） | 临时输出与目标同目录 + 随机后缀；Windows 降级文档化（FR-06） |
| R7 | `CGO_ENABLED=0` 下纯标准库 `net` 承载 URP 长连接与大块二进制 | 双版本 CI + 多平台交叉编译 + 大文件集成测试 |
| R8 | **流式路径**（D5）：背压死锁、配额并发安全、临时文件在所有失败路径清理、LO 侧 `file://` 边界被误读为「零落地」 | FR-19/FR-20 + AC-027~AC-030 + `go test -race`；边界写入 §0.2 与文档 |

其余风险：Filter 配置存在但转换仍失败（缓解：运行时校验 + 保留 LO 异常上下文）；不可信文档的 SSRF/宏/资源消耗（缓解：FR-12 + 部署侧隔离）；跨版本 Filter 差异（缓解：能力驱动 + 矩阵回归）。

---

<a id="adr-d"></a>

## D. 矛盾消解档案

> 编号使用 `CR-x`，与主文档 §6 的里程碑 `M0~M5` 分属不同命名空间。

### D.1 原方案内部矛盾消解记录（CR-1~CR-10）

> 编号使用 **CR-x**，与 §6 的里程碑 M0~M5 分属不同命名空间，避免 `M1~M5` 双关。

| 编号 | 原矛盾 | 本 PRD 的处理 |
| --- | --- | --- |
| CR-1 | §9「SDK 不管进程」 vs §8「崩溃后重建」 | D2 + FR-09：SDK 只重连既有 endpoint，进程重建归部署系统；H3 不放宽 |
| CR-2 | 单 `WithEndpoint` vs `WithMaxWorkers(2)` | A2：一个 endpoint 对应一个 Worker，`MaxWorkers ≤ endpoint 数`，两者互斥 |
| CR-3 | 跨主机 URP vs 本地 `file://` 路径 | D3：v1.0 限定同主机共享文件系统；跨主机列为已知限制与非目标，且不得作为卖点 |
| CR-4 | `ConvertBatch` 是否纳入 v1.0 | D1：纳入，FR-10 定义部分失败语义与顺序；D5 追加流式接口（FR-19） |
| CR-5 | `Format` / `FilterName` / `AutoDetectFilter` 映射缺失 | D4 + FR-04：能力表驱动解析、歧义报错、`AutoDetectFilter=false` 分支补齐 |
| CR-6 | 三层超时优先级与超时后是否重连 | A9 + FR-08/FR-09/FR-12：**L1 `ctx` / L2 `Options.Timeout` / L3 `WithWorkerTimeout`，有效超时取最严格者**；超时一律摘除，仅连接断开/崩溃触发重连 |
| CR-7 | 「有限重试」与错误表「通常否」冲突 | FR-07/FR-09/FR-13：拆成「连接重连（P0）」与「任务重试（v1.0 不实现）」两类，各有上限 |
| CR-8 | `close` / `dispose` 兜底判定未定义 | FR-05：补 `CloseVetoException` 有限重试、清理失败不静默成功、状态不确定摘除；具体常量由 SPEC 定稿 |
| CR-9 | 能力表把官方 IDL 未列出的 `Extensions` 写成确定字段（评审 P0） | FR-04 + H8：联合 `TypeDetection` 获取扩展名线索，M0 实测数据来源；`Flags` 位值由 SPEC 定稿 |
| CR-10 | 「流式处理」与 UNO URL 语义的边界（本轮 D5 引入） | §0.2 + FR-19/FR-20：流式 = SDK 侧任务流与数据管道；LO 侧仍经同主机 `file://`；零落地流式须独立提案（FR-18） |

---

<a id="adr-e"></a>

## E. 评审档案（2026-11-15）

### E.1 三份独立评审结论与处置

由 3 个独立子 agent 从产品 / 技术 / 一致性视角只读评审，结论与处置：

| 视角 | 总体结论 | 关键发现 | 本轮处置 |
| --- | --- | --- | --- |
| 产品 | 需修改后发布，无 P0 阻塞 | 超时后 Worker 口径 5 处冲突、AC-010 Then 不可判定、M0 门槛四种表述、AC 关键场景漏项、v1.0 范围偏重 | FR-08 统一「一律摘除」+ 失败闭环表；AC-010 改为确定结论；FR-01 统一 M0 标准；新增 AC-021~AC-030；FR-13 明确 v1.0 不实现 |
| 技术 | 路线可行，但 FR-04 有结构性硬伤 | **`FilterFactory` 官方属性表无 `Extensions`、`Type` 为内部名**；FR-06 签名数据无来源；`CloseVetoException` 未处理；清理失败静默成功；重连到不干净 Runtime；能力表并发；密码文档；临时文件/Windows 原子性 | FR-04 重写为 FilterFactory + TypeDetection + M0 实测（新增 H8）；FR-05/06/07/08/09/12 逐项补齐；新增 AC-022~AC-026；R1~R7 风险表 |
| 一致性 | 可定稿，但需修文本与引用 | `M` 编号双命名空间、M2→M4 误引、FR-06 悬空引用、错误码 10 vs 12、三层超时三种写法、能力表刷新时机、术语残留、验收关联断链 | 本附录 D；修正 M2→M4；错误码 1:1；三层超时统一；FR-13~18 补验收关联；主文档 §8.3 升级为决策记录；主文档 §8.4 收敛 |

**本轮补充需求（用户 D5）**：流式处理。已新增 D5、G7、US-007、FR-19 / FR-20、A18~A22、AC-027~AC-030，并撤销 §1.4 中「字节流接口不做」的非目标；同时在 §0.2 明确「LO 侧仍经 `file://`、零落地流式须独立提案」的诚实边界（R8 / CR-10）。

**评审后结论**：原 1 处 P0 结构性硬伤与 3 处 P1 矛盾已全部闭合，编号/引用与 A 项已定稿，文档可进入 SPEC 阶段；剩余 2 项事实确认不阻塞开发启动。

---

---

<a id="adr-f"></a>

## F. 官方参考

### F.1 官方参考文档与资料

| 资料 | 用途 |
| --- | --- |
| [binaryurp — UNO Remote Protocol](https://docs.libreoffice.org/binaryurp.html) | URP 协议模块说明（实现主要依据之一） |
| [LibreOffice bridges](https://docs.libreoffice.org/bridges.html) | UNO 远程对象桥接 |
| [LibreOffice Core 源码](https://git.libreoffice.org/core) | 研究 URP 握手、消息编码、引用与类型描述的主要依据 |
| [LibreOffice SDK API Reference](https://api.libreoffice.org/) | 官方 UNO API 总入口 |
| [LibreOffice Developer's Guide](https://wiki.documentfoundation.org/Documentation/DevGuide) | UNO、文档加载、Filter、生命周期 |
| [XComponentLoader](https://api.libreoffice.org/docs/idl/ref/interfacecom_1_1sun_1_1star_1_1frame_1_1XComponentLoader.html) | 文档加载接口定义 |
| [XStorable](https://api.libreoffice.org/docs/idl/ref/interfacecom_1_1sun_1_1star_1_1frame_1_1XStorable.html) | 文档导出接口定义 |
| [XCloseable](https://api.libreoffice.org/docs/idl/ref/interfacecom_1_1sun_1_1star_1_1util_1_1XCloseable.html) | 关闭接口：`close(boolean DeliverOwnership) raises (CloseVetoException)`；`false` 时保留所有权，veto 后应稍后重试 |
| [XComponent](https://api.libreoffice.org/docs/idl/ref/interfacecom_1_1sun_1_1star_1_1lang_1_1XComponent.html) | `dispose()` 资源释放（仅对象所有者可调用） |
| [FilterFactory](https://api.libreoffice.org/docs/idl/ref/servicecom_1_1sun_1_1star_1_1document_1_1FilterFactory.html) | 运行时 Filter 能力探测入口；官方属性表为能力表数据来源的复核依据（2026-11-15 核实） |
| [TypeDetection](https://api.libreoffice.org/docs/idl/ref/servicecom_1_1sun_1_1star_1_1document_1_1TypeDetection.html) | 类型条目与扩展名线索，与 FilterFactory 联合构建能力表（FR-04） |
| [MediaDescriptor](https://api.libreoffice.org/docs/idl/ref/servicecom_1_1sun_1_1star_1_1document_1_1MediaDescriptor.html) | 加载/导出属性定义（含宏执行、更新模式等） |
| [LibreOffice Release Notes](https://www.libreoffice.org/release-notes/) | 版本矩阵事实来源（查询于 2026-11-14，须由 CI 可用发行包复核） |
| 用户输入《技术方案 v1.0》 | 本 PRD 的需求基线 |
| 仓库 `LICENSE` | Apache License 2.0 |
| 3 份独立评审结论（产品 / 技术 / 一致性） | 2026-11-15 修订依据，摘要见本附录 E |

> 官方源码建议研究顺序：`binaryurp` → `bridges` → `io` → `uno` → `stoc` → `framework` → `filter` → `sfx2`。本文不对任何未验证的接口、协议字段或版本兼容结论做断言；标注为「M0 必验」「移交 SPEC」的项在验证/定稿前不得视为既成事实。
