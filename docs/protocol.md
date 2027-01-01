# URP 协议实现记录与 UNO 类型系统

> 官方源码基线：本地 `references/libreoffice/core` @ `34554daa75201720d66f503661ab6a6ea558eb73`（仅用于源码研究，不进提交）。M0 报告见 `docs/decisions-and-open-questions.md` §5，M0 实测 Runtime 为 LibreOffice 26.8.3.1；26.2.7.2 验证见[兼容性记录](compatibility.md)。

## 1. 连接与握手

- UNO URL：`uno:socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext`。URP 层只做 TCP 连接、不启动进程（进程管理属 Standalone 运行时层，D14）；URL 解析口径与官方 `unourl.cxx` / `connector.cxx` 逐行核对（M0 结论）。初始 TCP 拨号默认 **10s 超时**（`internal/urp/conn.go` `defaultDialTimeout`）；worker 池另以 `DialTimeout`（默认 15s）约束「拨号 + 握手 + 能力发现」整体，后台 `context.Background` 也不会无界挂起。
- `internal/urp/handshake.go` 完成协议握手与 `CurrentContext` 协商；`StarOffice.ComponentContext` 初始对象引用由 `internal/uno/session.go` 的 `(*Session).resolveInitial` 经 `queryInterface` 解析；`internal/urp/conn.go` 维护长连接、请求/回复匹配与关闭语义，**TCP_NODELAY 已确认非问题**。
- M0 门槛（AC-001）：完整会话初始化 + 一次无参 UNO 调用，返回值与官方 SDK 客户端一致；golden 向量取自官方实现真实字节流，保存在 `internal/uno/wirecapture_test.go` / `internal/urp/message_test.go`（及 `internal/urp/encode_test.go`），非手写猜测。
- 连接断开由 `internal/urp.ErrClosed` / `*net.OpError` / `io.EOF` 上抛，`internal/engine` 映射为 `CONNECTION`，`internal/worker` 触发重连。

## 2. 消息与编解码（`internal/urp/`）

| 文件 | 职责 |
| --- | --- |
| `message.go` / `reader.go` / `writer.go` | 消息头、请求/回复帧与块帧封装写入（连接读块循环 `readBlocks` 在 `conn.go`）；`writer.go` 含大帧归还阈值丢弃（`> 64 KiB` 不回池） |
| `encode.go` / `decode.go` | 标量、`Any`、`Struct`、`Sequence`、接口引用、异常回复的编解码；`encode.go` 含 `simpleClass` 线编码谓词（D20）与空 `tid`/`any<any>` 拒绝 |
| `type.go` | 协议私有类型（握手 / CurrentContext、`XProtocolProperties` 常量与方法表）；UNO 类型词汇、注册表、内置类型、序列类型构造在 `internal/unotype`（D20） |
| `errors.go` | `ErrProtocol` / `ProtocolError` / `MarkProtocol`（供上层 `errors.Is(err, urp.ErrProtocol)` 分类），以及 `ErrClosed` / `ErrQueueFull` / `RemoteError` / `remoteException` |
| `cache.go` | 基于定长槽位与侵入式双向链表的类型/对象 LRU 缓存（配合 `cacheUndo` 日志实现零堆克隆事务回滚） |
| `conn.go` / `handshake.go` | 连接生命周期、握手（含 `modeInit` / `started` 状态门控）、请求分发；`conn.go` 另含导出对象表、入站回调队列与延迟回复 |
| `export.go` | `ExportedObject` / `IncomingCall` / 客户端命名空间 OID（M6 双向能力） |

编解码规则：复合类型的字段按 **基类成员在前、自身成员按 IDL 声明顺序**（`marshal.cxx:272-296`、`unmarshal.cxx:463-484`）排列；未知类型名**报错而非猜测**（PRD H8）。协议层不打印日志、不理解业务语义。

### 2.1 wire 驱动的资源加固（代码审查修复落地）

对端可控的输入一律有界，防止恶意/异常 Runtime 撑爆 SDK 内存：

| 加固点 | 边界 | 位置 |
| --- | --- | --- |
| 类型注册表派生 | wire 名 Lookup：序列深度 ≤ **8**（`maxSequenceDepth`）、名长 ≤ **4096**（`maxTypeNameLen`）、注册表条目 ≤ **4096**（`maxRegistryEntries`）；`Register` 只接受可信本地类型、不设上限 | `internal/unotype/registry.go` |
| sequence 预分配 | 声称长度 n 不直接 `cap=n` 预分配，按 `min(n, 1024)` 起步、随已校验元素增长 | `decode.go` |
| 写侧缓存事务化 | 一条消息编码失败时缓存不留副作用（对端按位置解析缓存索引，半更新会错位） | `writer.go` |
| pending 表 TTL | 超时调用保留 pending 表项供迟到回复解码，**30s TTL**（`pendingReplyTTL`）清扫；空闲连接也由后台 ticker 以 `pendingReplyTTL/2`（15s）周期回收过期项，表不会无限增长（B9） | `conn.go` |
| 写队列上限 | 出站队列 ≤ **1024**（`maxQueueLen`），对端不读时返回 `ErrQueueFull` 而非无界堆积 | `conn.go` |
| 拨号超时 | 初始 TCP dial 默认 **10s**（`defaultDialTimeout`） | `conn.go` |

## 3. 类型系统（`internal/unotype`）

UNO 类型词汇（TypeClass / Type / Any / Struct / Interface / Method / Registry）位于协议无关的底层包 `internal/unotype`（D20，2026-11-23 自 `internal/urp` 抽离，知识来源为 typelib 而非 binaryurp）；`urp` 仅保留协议私有类型与线编码。

```go
type Type struct {
    Class TypeClass          // interface/struct/exception/enum/sequence/...
    Name  string             // canonical UNO name, e.g. "[]com.sun.star.beans.PropertyValue"
    Elem  *Type              // sequence element
    Base  *Type              // struct/exception 基类
    Fields []Field           // 自身成员（声明顺序）
    Values []int32           // enum 合法值
}
type Any struct { Type *Type; Value any }
type Struct struct { Type *Type; Values []any }   // wire order = Type.MemberTypes()
type Interface struct { OID string; Type *Type } // OID 为空 = 空引用
type Method struct { Name; FunctionID; In; Out; Return; OneWay; Exceptions }
```

- `MemberTypes()` 递归展开基类成员，保证异常/结构体解码顺序正确。
- Registry 链：`unotype.NewRegistry()`（内置+核心类型）→ `urp.NewRegistry()`（+协议类型，握手自足）→ `uno.NewRegistry()`（+业务类型）；`NewConn` / `Dial` / `DialConn` 接受 `*unotype.Registry`。`unotype.Registry.Lookup` 错误消息带 `"unotype: "` 前缀（presentation detail；协议边界错误由 `urp.MarkProtocol` 标记，调用方统一用 `errors.Is(err, urp.ErrProtocol)` 分类，不匹配文本前缀）。
- **FunctionID 编号规则**（`cppu/source/typelib/typelib.cxx:297-359`）。按 `ppAllMembers` 顺序编号，基接口方法在前，自身方法按 IDL 声明顺序，读写属性各占额外槽位。`XInterface` 贡献 `queryInterface=0`、`acquire=1`（保留）、`release=2`。方法编号按官方 IDL 与 typelib 映射推导，注册表测试见 `internal/uno/interfaces_test.go`，已经实测的调用及回调见第 7 节。
- `go generate ./internal/uno` 从 `references/libreoffice/core` 的 `udkapi/com/sun/star/io` 生成 `stream_idl.go`。生成器校验 core `34554daa75201720d66f503661ab6a6ea558eb73` 的 `XInputStream.idl`、`XOutputStream.idl` 和 `XSeekable.idl` 原始字节 SHA-256。任一文件变化即报错。`go test ./internal/uno/idlgen` 检查参数方向、方法顺序、生成文件一致性和输入变更拒绝路径。

## 4. 接口与方法表（`internal/uno/interfaces.go`、`internal/uno/interaction.go`）

已注册并实测的接口（均基于稳定 UNO 接口，不按版本分支）：

| 接口 | 用途 | 关键方法 |
| --- | --- | --- |
| `XComponentLoader` | Desktop 加载文档 | `loadComponentFromURL` |
| `XStorable` | 导出 | `storeToURL` |
| `XCloseable` / `XComponent` | 关闭 / 释放 | `close(false)`、`dispose` |
| `XServiceInfo` | 读加载文档的服务名 | `getSupportedServiceNames` |
| `XMultiServiceFactory` / `XMultiComponentFactory` | 创建服务（配置提供者等） | `createInstanceWithArguments`、`createInstanceWithContext`、`createInstanceWithArgumentsAndContext`、`getAvailableServiceNames` |
| `XNameAccess` / `XElementAccess` | 配置节点、FilterFactory/TypeDetection 条目 | `getByName`、`getElementNames`、`hasByName` |
| `XDesktop` / `XEnumerationAccess` / `XEnumeration` | 「可接受新加载」探针 | `getComponents`、`createEnumeration`、`hasMoreElements`、`nextElement` |
| `XInteractionHandler` | 客户端导出交互处理器（LO 反向回调入口） | `handle` |
| `XInteractionRequest` | 交互请求对象 | `getRequest`、`getContinuations` |
| `XInteractionContinuation` / `XInteractionApprove` / `XInteractionDisapprove` / `XInteractionAbort` / `XInteractionRetry` | 交互续延与选择子接口 | `select` |
| `XInteractionPassword` | 密码交互续延接口 | `select`、`setPassword`（`SetPassword`） |

UNO 注册表也登记了 `XInteractionHandler2`，包括继承的 `handle`（FID 3）和返回 `boolean` 的 `handleInteractionRequest`（FID 4）。转换任务导出的处理器声明 `XInteractionHandler`，实际回调使用 `handle`。注册关系见 `TestInteractionHandlerTypesRegistered`。

结构体/异常：`PropertyValue`、`NamedValue`、`PropertyState`、`IOException`、`IllegalArgumentException`、`DisposedException`、`CloseVetoException`、`NoSuchElementException`、`WrappedTargetException`；密码交互异常链（`PasswordRequest` / `DocumentPasswordRequest(2)` / `DocumentMSPasswordRequest(2)` / `MasterPasswordRequest` / `ClassifiedInteractionRequest` / `InteractionClassification` / `PasswordRequestMode`）；以及 `internal/uno/interaction.go` 注册的交互异常族（`ErrorCodeRequest` / `ErrorCodeRequest2`、`DocumentMacroConfirmationRequest`、`InteractiveIOException` / `InteractiveAugmentedIOException`，及辅助类型 `XStorage` / `XCertificate` / `XGraphic` / `DocumentSignatureInformation` / `IOErrorCode`，须在 `NewConn` 前注册以保证 `getRequest()` 遇未知交互请求时降级为 `"unhandled"` 而不撕断 bridge）。

媒体描述符常量（官方 IDL 核验）：`MacroExecutionMode.NEVER_EXECUTE = 0`、`UpdateDocMode.NO_UPDATE = 0`；Filter 位含 `EXPORT`（`0x2`）/ `DEFAULT`（`0x100`）/ `PREFERED`（`0x10000000`，上游 `SfxFilterFlags` 拼写）（`writer_pdf_Export` 实测 `Flags=0x80042`）。

## 5. 能力表来源（FR-04 / AC-022）

```
ConfigurationProvider → /org.openoffice.Setup/Product (Runtime 名称/版本)
FilterFactory.getElementNames() → 逐个 getByName() → PropertyValue 序列 → Filter 记录
TypeDetection.getByName(Type) → Extensions 关联 → 规范化后并入 Filter
```

- 26.8.3.1 实测 **252 个 Filter**（本机 macOS arm64，CI Ubuntu 26.04 为 254 个），26.2.7.2 实测 **253 个 Filter**（CI Ubuntu 26.04）。每个文档服务对 PDF 只有唯一 EXPORT Filter。
- `internal/uno/filter.go` 的 `NormalizeFormat` / `ResolveFilter` 是纯函数：显式 `FilterName` 优先，否则按规范化后的扩展名/内部 Type 精确匹配；多个候选时依次按 `DEFAULT` 位、`TypeDetection.Preferred`（建快照时关联到 `Filter.TypePreferred`，复用既有 `TypeDetection.getByName` 调用、零额外 URP 往返）、`Filter.Flags` 的 `PREFERED` 位三级消歧（仅当子集非空且严格小于当前候选集时收窄），仍歧义则报 `ErrAmbiguousFilter` 并列出候选。`TypeDetection` 的 `Preferred` 为可选属性（不存在时视为 `false`，非 boolean 则报错）。
- 能力快照不可变、访问器深拷贝；`Extensions` 等字段**只来自 TypeDetection 关联**，不虚构。

## 6. 文件 URL（`internal/uno/url.go`）

本地路径转 `file://` URL 时按官方 `unourl.cxx` 口径编码；实测中文、空格、`#` 路径均可正常加载/导出（M2 验收：`样 本#1.docx` → `中文 输出#1.pdf`）。目录白名单与符号链接穿越由 `internal/engine/limits.go` 在 URP 调用前拦截，不向 LO 传递任意用户 URL。

## 7. 实测事实与边界（M2/M3/M4）

| 事实 | 结论 |
| --- | --- |
| 无 `InteractionHandler` 的 headless 加载失败 | `loadComponentFromURL` 可能返回空引用或 UNO 异常，例如 OOXML 的类型检测中止。`Object.Call` 保留远程异常。缺少明确故障与交互证据时，加载分类使用 `container.ProbeEncrypted` 检查 CFB 加密流名或 ODF manifest 的 `encryption-data`。 |
| 导出对象与反向回调（M6，26.8.3.1 实测） | Go 可导出 `XInteractionHandler` 并把 OID 放进 `MediaDescriptor`；LO 在 load 期间以**同一 TID** 回调 `handle`(FID=3)。`queryInterface` 的「不支持」用 **void any（nil 值）** 表示而非异常，误判后向 Abort continuation 发 `setPassword`(FID=4) 会让 binaryurp 断开 bridge。细节见 [M6 报告](reports/m6-interaction-report.md) |
| 垃圾字节/空 `.docx` | LO 文本回退会**成功导入**，不能作为失败素材；确定性失败素材 = 合法 zip 含非文档条目 |
| `BuildID` / `Platform` | 无稳定远程 UNO 来源（references 裁剪树不含 officecfg/Setup.xcs），`internal/uno` 探测层 `BuildID` 与 `Platform` 恒空，不用本地 `version.ini` / 客户端 OS 冒充（PRD H8）；根包在能力快照与 `RuntimeInfo` 上以部署方配置的 `Standalone.Metadata` / `Endpoint.Metadata` 回填 `BuildID` / `Platform`，并在 `Result.LibreOfficeVersion` 回填 `BuildID`，未配置时保留空值（见 [SDK 指南 §9](sdk-guide.md) 与 `convert.go` `applyRuntimeMetadata`） |
| 「可接受新加载」探针 | 必须通过 `XDesktop.getComponents()` 枚举计数为 0；早期用 `createEnumeration` 直接探测曾误伤 bridge，已修复（决策文档 §6） |
| 26.2.7.2（26.2.x） | CI Ubuntu 26.04 x86_64 通过 FR-16 六步（253 个 Filter）、加密文档与 M6 双向回调等非破坏性集成、稳定性/基准小值冒烟与破坏性断链重连，并升级为硬门禁；本机 macOS arm64 补齐 1000 次长稳、三通道基准与两个破坏性用例，并通过 2026-12-12/13 首发扩展、并发与长稳复测（各轮未重跑项见对应小节）；上游已于 2026-11-30 EOL。详见[兼容性记录](compatibility.md) §1.2、§2、§3、§7、§8 |

## 8. 参考

- 官方文档/源码：`references/libreoffice/core` 下 `offapi/com/sun/star/**/*.idl`、`udkapi/com/sun/star/**/*.idl`、`cppuhelper/source/`、`remotebridges/`（sparse-checkout，本地研究用）。
- 测试向量：`internal/urp/*_test.go`（`message_test.go` / `encode_test.go` 等 golden 字节流）、`internal/uno/wirecapture_test.go`、`internal/uno/conversion_test.go`（真实 Runtime 接口编号验证）、`internal/uno/interfaces_test.go`（FunctionID 与 IDL 锁定）。
- 决策与偏差：`docs/decisions-and-open-questions.md` §5/§6。
