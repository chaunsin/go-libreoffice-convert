---
name: lo-source-reference
description: 纯 Go LibreOffice 文档转换 SDK 的官方源码导航与开发规范。当任务涉及 DOCX/XLSX/PPTX 转 PDF、soffice socket/UNO URL 连接、Go UNO/URP 客户端、UNO 类型编码、XComponentLoader、XStorable、FilterName/FilterFactory、binaryurp 或 LibreOffice 多版本兼容时使用；指导 AI 从本地官方源码定位协议、IDL、示例和验证依据。
---

# LibreOffice Go 转换 SDK — 官方源码参考与开发规范

> **权威基线**：本 Skill 只负责"源码研究方法与协议依据定位"。产品决策、硬约束、里程碑、CI 兼容矩阵以 `AGENTS.md` 与 `docs/design.md`（v1.0 技术设计基线，含 D14/D16/D19 决议及 `docs/decisions-and-open-questions.md` 记录的 PRD 修订）为准；如有冲突以 `AGENTS.md` / `docs/design.md` 当前基线为准并上报，不得自行取舍。

## 1. 项目定位

本项目目标是实现一个**最小、独立、纯 Go 的 LibreOffice 客户端 SDK**，不是移植 C++ 源码，也不是实现完整 UNO SDK：

- 通过 TCP Socket 连接 LibreOffice
- 实现 Go 版 UNO/URP 远程协议客户端
- 实现最小 UNO 类型系统与远程方法调用
- 调用 `XComponentLoader` 加载文档、`XStorable` 导出文档
- 探测 Filter，适配多个 LibreOffice 版本

## 2. 本地源码参考路径（权威依据）

官方源码已通过 Git Sparse Checkout 拉取到本地，**仅限本地阅读参考，禁止提交/上传到任何 Git 仓库**（已在项目 `.gitignore` 中忽略）：

```
references/libreoffice/core        # 项目内统一使用此相对路径
# 当前开发机绝对路径：/Users/chaunsin/code/go-libreoffice-convert/references/libreoffice/core
```

- 检出方式：`git clone --depth 1 --filter=blob:none --sparse`（经 GitHub 加速镜像克隆）
- **开始研究时先执行 `git rev-parse HEAD` 记录 commit**；引用 master 代码时不得只写"最新版"。
- **浅克隆注意**：本地默认无历史、无 tag。做版本差异分析时按**精确 tag** 补充抓取（tag 是四段式完整版本号，先用 `git ls-remote --tags origin` 确认存在）：
  ```bash
  git fetch --depth 1 origin tag libreoffice-25.8.2.1
  git diff HEAD libreoffice-25.8.2.1 -- binaryurp/
  ```
- `blob:none` 仓库读取未缓存 blob、diff 或扩展 sparse-checkout 可能需要联网；离线分析前确认对象已在本地。
- 在源码中检索时直接使用 Grep/Glob 工具指向上述路径，例如：
  - `binaryurp/source/*.cxx` → URP 协议实现
  - `udkapi/com/sun/star/uno/` → UNO 核心 IDL
  - `offapi/com/sun/star/frame/XStorable.idl` → 接口签名
- 需要补充模块时执行（在 `references/libreoffice/core` 内）：
  ```bash
  git sparse-checkout add <module>
  ```

## 3. 已检出模块与研究优先级

| 模块 | 优先级 | 研究目的 |
|------|--------|----------|
| `binaryurp/` | P0 | URP 二进制协议实现（wire protocol 的唯一权威实现） |
| `bridges/` | P0 | 主要参考 C++ ABI/JNI/.NET 语言桥；URP 消息与远程代理优先以 `binaryurp/` 为准，**不要**把整个 `bridges/` 当 wire protocol 实现通读 |
| `udkapi/` | P0 | UNO 核心接口 IDL |
| `offapi/` | P0 | LibreOffice 应用层接口 IDL |
| `include/uno/`、`include/com/sun/star/uno/` | P0 | UNO C API 及 Any/Type/Sequence 等公共定义（**当前 HEAD 不存在顶层 `uno/`**，运行时实现需补检 `cppu/`） |
| `io/` | P0 | 重点阅读 `io/source/connector/connector.cxx`、`ctr_socket.cxx` 和 `io/source/acceptor/`，提取 socket 参数、完整读写、EOF 与错误语义；普通 TextInputStream/TextOutputStream 不是 URP 帧协议 |
| `stoc/` | P0 | 重点看 `stoc/source/servicemanager/` 及相关 IDL，理解服务创建语义；纯 Go 客户端调用**远端** XMultiComponentFactory，不移植本地 stoc 运行时 |
| `framework/` | P1 | Desktop、文档加载框架 |
| `filter/` | P1 | 文档导入导出过滤器 |
| `registry/` | P1 | UNO 类型注册表 |
| `unoidl/` | P1 | UNO IDL 类型描述 |
| `codemaker/` | P2 | UNO 类型代码生成参考 |
| `odk/` | P2 | 官方 SDK 示例及开发文档 |
| `jurt/` | P2 | jurt 打包与本地 pipe 支持；**Java URP 主体实现位于 `ridljar/`**，需按需补检 |

按需扩展（涉及对应方向时再 add，不要预拉取）：

- 协议实现补充模块：
  ```bash
  git sparse-checkout add cppu cppuhelper remotebridges ridljar
  ```
  - `cppu/source/uno/`、`cppu/source/typelib/`：UNO 运行时和类型描述
  - `cppuhelper/source/unourl.cxx`：UNO URL 解析
  - `remotebridges/source/unourl_resolver/unourl_resolver.cxx`：URL 解析后的远程连接与初始对象解析
  - `ridljar/com/sun/star/lib/uno/bridges/java_remote/`：Java URP 对照实现
- DOCX 导入：`oox`、`sw`、`xmloff`（当前 HEAD 的 Writer 过滤器位于 `sw/source/writerfilter/`；分析旧版本时先用 `git ls-tree -d <tag> -- writerfilter` 核对是否仍存在顶层 `writerfilter/`）
- XLSX：`sc`、`scaddins`
- PPTX：`sd`、`slideshow`
- PDF 导出：`vcl`、`svx`、`sfx2`

> 注意：稀疏检出只控制工作目录文件，这些模块无法独立编译；本项目只读源码，不需要构建 LibreOffice。

## 4. URP 协议重点文件（最高优先级）

目录 `binaryurp/source/`，实现 Go URP 客户端时逐文件对照：

| 文件 | 研究内容 |
|------|----------|
| `bridge.cxx` / `bridge.hxx` | Bridge 生命周期、远程调用 |
| `bridgefactory.cxx` | Bridge 创建与启动入口 |
| `marshal.cxx` / `marshal.hxx` | UNO 类型编码 |
| `unmarshal.cxx` / `unmarshal.hxx` | UNO 类型解码 |
| `reader.cxx` / `reader.hxx` | 协议读取、8 字节块头、消息边界 |
| `writer.cxx` / `writer.hxx` | 协议写入、块头写入、functionId 发送 |
| `binaryany.cxx` / `binaryany.hxx` | Any 的编码与解码 |
| `incomingrequest.cxx` | 接收远程调用 |
| `incomingreply.hxx` | 接收远程响应 |
| `outgoingrequest.hxx` | 发起远程请求 |
| `outgoingrequests.cxx` | 请求管理 |
| `proxy.cxx` / `proxy.hxx` | 远程对象代理 |
| `cache.hxx`、`readerstate.hxx`、`writerstate.hxx` | type/OID/TID 三类缓存及方向性状态 |
| `currentcontext.cxx` / `currentcontext.hxx` | CurrentContext 协商与兼容分支 |
| `specialfunctionids.hxx` | queryInterface/release/requestChange/commitChange 等特殊函数标识 |

### 4.1 连接初始化与消息解码顺序

按以下调用链研究，**不要仅从 marshal/unmarshal 推测完整协议**：

1. `include/cppuhelper/unourl.hxx` 和 `io/source/connector/connector.cxx`
   → UNO URL 解析、socket 描述符和 TCP 连接建立。
2. `binaryurp/source/bridgefactory.cxx` → `bridge.cxx` 的 `Bridge::start()`
   → `reader.cxx` 的 `Reader::execute()`、`writer.cxx` 的读写循环。
   不要假设存在 HTTP 式握手；重点跟踪 `requestChange`、`commitChange`
   协议属性协商及 `CurrentContext` 模式。
3. `reader.cxx` 的 `execute()`、`readMessage()` 与 `writer.cxx` 的
   `sendRequest()`、`sendReply()`、`sendMessage()`
   → 8 字节块头（大端 size/count）、短头/长头、请求/响应 flags、
   functionId、TID/OID/type 的压缩引用与复用。
4. `marshal.cxx` / `unmarshal.cxx` → UNO 值编码；配合 `binaryany.cxx/.hxx` 研究 Any。
5. `cache.hxx`、`readerstate.hxx`、`writerstate.hxx` → 三类缓存及方向性状态。
6. `currentcontext.cxx/.hxx`、`specialfunctionids.hxx`
   → CurrentContext 和 queryInterface/release/requestChange/commitChange。

TCP 读取必须按协议长度完整读取，**不能假定一次 socket read 返回完整块**。

## 5. UNO 类型与服务研究要点

- **类型系统**：
  - IDL：`udkapi/com/sun/star/uno/TypeClass.idl`、`Exception.idl`、
    `RuntimeException.idl`、`XInterface.idl`、`XComponentContext.idl`。
  - 转换参数：`udkapi/com/sun/star/beans/PropertyValue.idl` 和 `PropertyState.idl`。
  - 内建类型公共定义：`include/com/sun/star/uno/Any.hxx`、`Type.hxx`、
    `Sequence.hxx`，以及 `include/typelib/typeclass.h`、`typedescription.h`。
  - Struct/Enum/Interface 是 UNO **类型类别**，不要查找同名 `Struct.idl`、`Enum.idl`、`Interface.idl`；
    Any/Type/Sequence 是内建类型，**不存在** `Any.idl`/`Type.idl`/`Sequence.idl`。
  - 线上编码仍以 `binaryurp/source/marshal.cxx`、`unmarshal.cxx` 为准，
    不得把 C++ 内存布局当成 URP 编码。
- **functionId 映射（实现任何远程调用前必须完成）**：
  不得按 IDL 方法声明顺序猜测 functionId。以
  `include/typelib/typedescription.h` 中的 `pMapMemberIndexToFunctionIndex`、
  `pMapFunctionIndexToMemberIndex`，以及 `binaryurp/source/writer.cxx` 的
  `sendRequest()`、`reader.cxx` 的 `readMessage()` 为准。
  必须覆盖继承成员、attribute getter/setter、普通方法、queryInterface/release
  和协议属性特殊函数。为每个目标接口输出"functionId—成员—参数/返回类型"对照表，
  再通过真实 LibreOffice 调用验证。
- **转换链路关键接口**：
  - `com.sun.star.frame.Desktop` + `XComponentLoader.loadComponentFromURL()`
  - `com.sun.star.frame.XStorable.storeToURL()`
  - `com.sun.star.util.XCloseable`、`com.sun.star.lang.XComponent`
- **Filter 探测与导出**：
  不在 Go 中仅凭扩展名猜测 FilterName。需要探测时通过远端
  `com.sun.star.document.TypeDetection` 和 `FilterFactory` 查询；
  `FilterName` 使用 LibreOffice **内部过滤器名称**，而非 UI 显示名或文件扩展名。
  - IDL：`offapi/com/sun/star/document/TypeDetection.idl`、`XTypeDetection.idl`、
    `FilterFactory.idl`、`MediaDescriptor.idl`。
  - 实现：`filter/source/config/cache/typedetection.cxx`、`filterfactory.cxx`、`filtercache.cxx`。
  - 配置：`filter/source/config/fragments/filters/` 和 `types/`。
  - PDF 示例：`filter/source/config/fragments/filters/writer_pdf_Export.xcu`，
    对应 `FilterName=writer_pdf_Export`。
  - 加载与导出完整示例：`odk/examples/cpp/Convertor/Convertor.cxx`。
  - 导出使用 `XStorable.storeToURL()`；不要把示例中的 `storeAsURL()` 与纯导出语义混用。
- **服务管理**：ComponentContext、ServiceManager、ServiceFactory；
  纯 Go 客户端调用远端服务，不移植本地 stoc 运行时。
- **连接初始化**（比研究 XStorable 更靠前）：
  纯 Go 客户端**不实现** C++ Bootstrap；重点研究 UNO URL、TCP connector、
  URP bridge 和初始对象解析。典型 URL：
  `uno:socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext`。
  - URL 语法：`include/cppuhelper/unourl.hxx`。
  - socket 连接：`io/source/connector/connector.cxx`、`ctr_socket.cxx`。
  - Resolver 接口：`udkapi/com/sun/star/bridge/XUnoUrlResolver.idl`。
  - Resolver 实现：`remotebridges/source/unourl_resolver/unourl_resolver.cxx`（需补检 `remotebridges`）。
  - 完整 API 示例：`odk/examples/python/DocumentHandling/DocumentConverter.py`
    和 `odk/examples/cpp/Convertor/Convertor.cxx`。
  ODK 示例只用于理解 UNO API 调用链，**不作为 URP 字节编码依据**。
  UnoUrlResolver 不是 HTTP/XML-RPC 服务。

## 6. 开发规范与研究原则（强制）

1. LibreOffice 官方源码是协议实现的主要依据。
2. 官方 IDL（`udkapi/`、`offapi/`）是 UNO 接口和类型定义的依据。
3. 查询公开接口签名用 API Reference：<https://api.libreoffice.org/>；查模块文件职责用 <https://docs.libreoffice.org/>。
4. **禁止**根据第三方封装推测 URP 协议。
5. **禁止**自行假设线上编码：UNO 值与 Any 编码以 `marshal.cxx`/`unmarshal.cxx` 为准；
   块头、请求/响应 flags 和消息边界以 `reader.cxx`/`writer.cxx` 为准；
   functionId 以 typelib 映射和 `specialfunctionids.hxx` 为准。
6. 跨版本行为必须通过源码差异 + 真实运行测试双重验证，不能仅凭源码变化断定协议不兼容。
7. 不为阅读源码而构建 LibreOffice；不将 LibreOffice 源码复制进 Go 项目仓库（`references/` 已被 gitignore）。
8. 实现每个行为时，在代码注释/文档中记录：源码文件路径、相关接口、参考版本（精确到 commit 或完整 tag），保证可追溯。

## 7. 多版本兼容基线

> ⚠️ **与 PRD 的边界**：本节版本基线仅用于**源码差异研究**。CI 矩阵与对外兼容宣称以 `AGENTS.md` 当前基线（继承 PRD A3 / §5.3）为准：v1.0 仅 26.8.x（主）+ 26.2.x（兼容下限）；24.x/25.x 不纳入 CI 矩阵、不得宣称兼容。

本地源码不能只跟随 master。建议维护的版本基线（以实际可部署测试的发行版为准）：

| 基线 | 用途 |
|------|------|
| 24.2 / 24.8 | 较早版本兼容性参考 |
| 25.2 / 25.8 | 中间版本参考 |
| 26.x / master | 新版本与未来 API 变化跟踪 |

版本差异分析命令（在 `references/libreoffice/core` 内，tag 必须使用四段式完整名称）：

```bash
# 只读发现远程标签，不批量抓取
git ls-remote --tags origin 'refs/tags/libreoffice-25.8.2*'

# 示例使用已确认存在的完整标签名
OLD_TAG=libreoffice-25.8.2.1
NEW_TAG=libreoffice-25.8.2.2
git fetch --depth 1 origin tag "$OLD_TAG" tag "$NEW_TAG"

git diff "$OLD_TAG" "$NEW_TAG" -- binaryurp/   # URP 消息编码变化
git diff "$OLD_TAG" "$NEW_TAG" -- bridges/     # Bridge 变化
git diff "$OLD_TAG" "$NEW_TAG" -- udkapi/ offapi/  # 接口变化
```

差异分析重点：URP 消息编码、握手与远程对象引用、UNO 类型系统兼容性、
`XComponentLoader` 等接口签名、Filter 配置。选一个版本（如 25.8）作为主要开发基线。

每个目标版本至少执行以下验证：

1. **单元/golden 测试**：参考 `binaryurp/qa/test-cache.cxx` 和 `test-unmarshal.cxx`，
   覆盖大端整数、压缩长度、UTF-8、Any、sequence、struct 继承、缓存、
   短/长头、异常响应、短读和畸形长度。
2. 使用独立 profile 和端口启动每个 LibreOffice 版本（测试环境准备可由人工/脚本执行，
   或由 Standalone runtime 管理；转换路径必须走 UNO/URP，严禁 shell out 到
   `soffice --convert-to` 或语言桥接。边界见 AGENTS.md 与 docs/design.md D14：
   Standalone 由 `internal/runtime/standalone` 在本机回环端口发现、启动并管理进程，
   Remote 连接独立部署的实例或 SSH 隧道），例如：
   ```bash
   soffice --headless --norestore --nodefault --nofirststartwizard \
     '-env:UserInstallation=file:///tmp/lo-go-sdk-test-profile' \
     '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'
   ```
   不同版本使用不同 profile 和端口，并记录 `soffice --version`。
3. 集成链路：解析 ComponentContext → 创建 Desktop → loadComponentFromURL →
   storeToURL → XCloseable/XComponent 关闭。
4. 并发与生命周期：并发请求 TID 对应、异常返回、queryInterface、release、
   服务端断连和超时。
5. 测试记录必须包含 LibreOffice 实际版本、core tag/commit、输入文件、
   FilterName 和结果；不得仅凭源码 diff 判定兼容或不兼容。

## 8. 官方仓库与资源

- 官方 Git 仓库：<https://git.libreoffice.org/core>
  （自动工具访问可能遇到反爬验证；优先使用已检出的本地源码和 GitHub 镜像，不要反复抓取官方页面）
- GitHub 只读镜像：<https://github.com/LibreOffice/core>（本地 `references/` 即镜像克隆）
- API Reference：<https://api.libreoffice.org/>
- 模块文档：<https://docs.libreoffice.org/>

只需要 `core` 一个仓库。`online`/`dictionaries`/`help`/`noa-libre`/`libvisio` 等仓库与本项目无关，不要拉取。

## 9. 推荐研究拆分

1. **URP 协议研究**：`binaryurp`（+ 按需 `cppu`/`remotebridges`）→ 按第 4.1 节调用链整理
   连接初始化、消息格式、类型编码、远程调用，输出 Go 实现对应表
   （哪些 C++ 行为需移植、哪些可省略、对应 Go 测试用例）。
2. **UNO API 研究**：`udkapi` + `offapi` + `stoc` → 确定转换链路所需接口、类型与服务，
   输出各接口 functionId 对照表。
3. **文档转换研究**：`framework` + `filter` + `odk` → 梳理加载、导出、Filter 发现、资源关闭流程。
