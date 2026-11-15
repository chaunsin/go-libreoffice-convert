# go-libreoffice-convert

纯 Go、零第三方依赖的 LibreOffice 文档转换 SDK 与 CLI：通过 **UNO/URP** 直连同主机已运行的 headless LibreOffice，把 DOCX/XLSX/PPTX 等文档导出为 PDF 等目标格式。

- **不启动 LibreOffice**：Runtime 由部署侧单独启动，SDK/CLI 只连 URP 端口（AGENTS.md H3 / D2）。
- **纯 Go**：`CGO_ENABLED=0` 六平台编译通过，无 cgo、无 Python/Java、无本地 LO 动态库（[AC-012 报告](docs/reports/ac-012-purego.md)）。
- **能力驱动**：Filter 从运行时 `FilterFactory × TypeDetection` 探测，不按版本号做业务分支；能力探测失败明确报错，不降级。
- **生产级生命周期**：Worker 池与健康检查、可配置重连、超时三层取最严格、错误分类 1:1、输出校验与原子落盘、目录白名单与大小上限、临时文件配额与背压。
- **流式与批量**：`Convert` / `ConvertBatch` / `ConvertStream` / `ConvertIter`，大批量场景逐项产出、背压可取消。

## 状态与兼容性

| 项 | 状态 |
| --- | --- |
| LibreOffice **26.8.3.1** | ✅ 实测通过（FR-16 六步矩阵、三类文档导出、1000 次稳定性）——见 [兼容性记录](docs/compatibility.md) |
| LibreOffice **26.2.x** | ⚠️ **未验证（待 CI）**；本机未获得可运行发行包，CI 矩阵 job 已就位但结果未回填，**不宣称兼容** |
| 24.x / 25.x | 不纳入 v1.0 矩阵（A3） |
| Go | **1.26+**；CI 覆盖 1.26 与当前稳定版 |
| 平台 | Linux amd64/arm64、macOS amd64/arm64 主测；Windows 仅 `CGO_ENABLED=0` 编译校验，不做运行时功能验证（A4） |
| 许可证 | Apache-2.0 |

## 前置条件：启动 LibreOffice（SDK 不会替你启动）

SDK 通过 `file://` URL 让 LO 读写文件，因此 **LO 与 SDK 必须同主机、共享文件系统**。示例（独立 Profile + loopback 端口，避免干扰桌面实例）：

```sh
soffice --headless --norestore --nodefault --nofirststartwizard \
  '-env:UserInstallation=file:///tmp/lo-convert-profile' \
  '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'
```

更多部署约束（端口安全、临时目录/配额、责任划分）见 [部署契约](docs/deployment.md)。

## 安装

```sh
# 作为库
go get github.com/chaunsin/go-libreoffice-convert

# CLI
go install github.com/chaunsin/go-libreoffice-convert/cmd/lo-convert@latest
```

Go Module 由 git tag 直接解析，无需独立发布动作；CLI 与 SDK 同仓库同 tag 发布（A15）。

## SDK 快速开始

```go
package main

import (
	"context"
	"log"

	"github.com/chaunsin/go-libreoffice-convert/converter"
)

func main() {
	c, err := converter.New(converter.WithEndpoint("127.0.0.1:2002"))
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	res, err := c.Convert(context.Background(), converter.Request{
		Source:           "invoice.docx",
		Destination:      "invoice.pdf",
		Format:           "pdf", // ".PDF" / " PDF " 等价
		AutoDetectFilter: true,  // 按目标格式解析运行时 Filter
		ReadOnly:         true,
	})
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("%s -> %s (%d bytes, filter %s)", res.Source, res.Destination, res.Size, res.FilterName)
}
```

错误用 `errors.Is(err, converter.ErrEncryptedDocument)` 等哨兵判断，`*converter.Error` 携带 `Op` / `Code` / `Source`；完整 API、配置表与错误码见 [SDK 开发指南](docs/sdk-guide.md)。

**更多场景示例**：[examples/](examples/README.md) 提供 11 个可直接运行的场景（基础转换、字节流、批量、流式管道、迭代器、能力查询、生产级配置、错误分类、Metrics、多密码、多 Worker）：

```sh
go run ./examples scenes      # 列出场景
go run ./examples basic       # 需已启动 LibreOffice
```

## CLI

```sh
lo-convert --endpoint 127.0.0.1:2002 --timeout 90s convert --format pdf input.docx output.pdf
lo-convert --endpoint 127.0.0.1:2002 batch --format pdf --outdir out/ a.docx b.xlsx c.pptx
lo-convert --endpoint 127.0.0.1:2002 filters     # 运行时版本 + Filter 表（别名 capabilities）
lo-convert --endpoint 127.0.0.1:2002 health      # 健康检查
lo-convert version                              # 版本 / 构建时间 / commit hash（可选探测 Runtime）
lo-convert --version                            # 仅打印构建信息并退出，不需要 COMMAND 或 LO
```

全局 flag 必须放在子命令之前：`--endpoint host:port`（默认 `127.0.0.1:2002`，可用 `LO_ENDPOINT` 覆盖）、`--timeout d`（默认 90s）、`--version`（打印构建信息并退出，不需要子命令或运行中的 LO）。`convert` 支持 `--filter NAME`（显式内部 Filter 名）、`--read-only`、`--password P`（加密文档密码）；`batch` 支持 `--outdir` 与**每文件不同密码**：

```sh
# 单文件加密文档
lo-convert convert --format pdf --password 'secret' enc.docx out.pdf

# 多文件、每个文件不同密码（空项表示该文件未加密；也可 --password-file 逐行给出）
lo-convert batch --format pdf --passwords 'alpha,,beta' a.odt plain.docx b.docx
```

`--passwords` 按 FILE 顺序一一对应，数量必须相等；密码含逗号或不想出现在 shell history 时用 `--password-file`（每行一个密码，空行表示无密码，与 `--passwords` 互斥）。密码只作为 URP 加载属性传给同主机 LibreOffice，SDK 不解密、不落盘、不缓存、不写日志。

构建信息由 ldflags 注入 `version` / `buildTime` / `commitHash` 三个变量；release workflow 与 `make build-cli` 自动注入 git tag、UTC 构建时间与 `git rev-parse HEAD`。未注入的开发构建显示 `unknown`。`lo-convert version` 在构建信息之后还会尝试连接 Runtime 并打印其版本（连接失败不算错误）。

退出码：`0` 成功、`1` 参数/配置错误或健康异常、`2` 转换失败、`3` 批量部分失败。CLI 与库共用配置与错误码，且不会启动任何 `soffice`。

## 已知边界

- LO 侧始终经 `file://` 读取/写出，**流式不等于 LO 内部零落地**；零落地流式属 FR-18 后续候选。
- **加密文档**：`Request.Password` 按请求透传给 LibreOffice 的 `MediaDescriptor.Password`，解密在 LO 进程内完成（ODF 与 OOXML 加密包均实测支持）；批量/流式里每个文件可用不同密码。无密码或密码错返回 `ErrEncryptedDocument`，不挂起等待交互，Worker 保持可复用。
- 无 `InteractionHandler` 时，加密文档与损坏文件都可能返回空引用：SDK 用容器嗅探区分（`ENCRYPTED_DOCUMENT` / `IO`）；legacy `.doc`（也是 OLE 复合文件）加载失败可能被误判为加密，属已知限制。
- `RuntimeInfo.BuildID` 恒为空：无稳定远程 UNO 来源，不伪造本地版本号。
- 任务级重试（FR-13）v1.0 不做；超时任务一律摘除 Worker，不默认重试。

## 文档

| 文档 | 内容 |
| --- | --- |
| [SDK 开发指南](docs/sdk-guide.md) | API、配置、错误码、批量/流式、已知限制 |
| [示例集](examples/README.md) | 11 个可运行场景（basic / stream-io / batch / pipeline / iter / capabilities / options / errors / metrics / passwords / multiworker） |
| [架构](docs/architecture.md) | 四层包结构、转换生命周期、Worker 状态机、错误分类 |
| [URP 协议与 UNO 类型](docs/protocol.md) | 握手/字节流、类型系统与接口表、能力表来源 |
| [流式与缓冲策略](docs/streaming.md) | 三级数据通道、配额/背压、Metrics、配置建议 |
| [部署契约](docs/deployment.md) | Runtime 启动参数、Profile/端口、临时目录与配额、责任划分 |
| [兼容性记录](docs/compatibility.md) | 版本矩阵、1000 次稳定性、A17 阈值、配置边界 |
| [AC-030 基准报告](docs/reports/m4-bench-report.md) / [AC-012 报告](docs/reports/ac-012-purego.md) | 实测数据 |
| [发布流程](docs/release.md) | 语义化版本、tag、CI 与产物 |
| [SPEC / PRD](docs/spec/) / [PRD](docs/prd/) | 规格与验收口径 |

## 开发

```sh
make check   # lint-config / build / vet / test / race / lint
make cross   # 六平台 CGO_ENABLED=0 交叉编译 + AC-012 校验
```

集成测试需 `LO_TEST_ENDPOINT` 指向一次性 scratch 实例；会 kill 端口监听者的重连/断链测试必须最后单独运行。详见 [SDK 开发指南](docs/sdk-guide.md#测试)。

## 许可证

Apache-2.0，见 [LICENSE](LICENSE)。
