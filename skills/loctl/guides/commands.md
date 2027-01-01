# 命令与密码参考

在执行 `convert`、`batch`、`preview`、`extract`、`filters`、`health` 或 `version` 时读取本文件。它补充入口技能中的速查表，参数以当前 `loctl help` 输出和实现为准。

## 1. 全局 flag

全局 flag 必须位于子命令之前。

| flag | 说明 |
| --- | --- |
| `--remote` | 连接已有 LibreOffice，不启动本地实例 |
| `-e, --endpoint ADDRESS` | Remote 端点，支持 `host:port` 或本机 `pipe://NAME`。默认 `127.0.0.1:2002`，可由 `LO_ENDPOINT` 覆盖 |
| `--ssh-address HOST:PORT` | SSH 网关，必须与 `--remote` 一起使用 |
| `--ssh-user USER` | SSH 登录用户，必须与 `--ssh-address` 一起使用 |
| `--ssh-key FILE` | SSH 私钥路径，必须与 `--ssh-address` 一起使用 |
| `--ssh-known-hosts FILE` | OpenSSH `known_hosts` 路径，必须与 `--ssh-address` 一起使用 |
| `--transfer-files` | 经 SSH 隧道传输文档内容，必须同时有 `--remote` 和 `--ssh-address` |
| `-t, --timeout DURATION` | 单任务 worker 超时，默认 `1m30s` |
| `-v, --version` | 只打印 CLI 构建信息后退出，与 `loctl version` 相同 |
| `-h, --help` | 显示帮助 |

`--endpoint` 在 Standalone 模式会被忽略。全局 flag 写在子命令之后会被子命令视为未知 flag。

## 2. `convert` 和 `batch`

两个命令共享以下转换参数：

| flag | 说明 |
| --- | --- |
| `-f, --format F` | 目标格式，例如 `pdf`；`convert` 在 `DST` 带文件扩展名时可省略，`batch` 要求与 `--filter` 至少传一个，与 `--filter` 同传时须匹配 |
| `-n, --filter N` | 显式指定内部过滤器名；`batch` 单独使用时会用它的扩展名作为输出扩展名 |
| `-r, --read-only` | 只读方式加载源文件，默认 `true`。需要可编辑加载时写 `-r=false` |
| `--filter-data JSON` | UNO `FilterData`（PDF 与图形导出参数，如 `{"Quality":90}`） |
| `--load-options JSON` | MediaDescriptor 加载属性 |
| `--store-options JSON` | 顶层 store 保存属性（含 CSV/TXT 的 `FilterOptions`） |
| `--interaction-policy P` | `observe`、`abort` 或 `password`，默认 `password` |
| `--interaction-log F` | 脱敏交互事件日志，只在 `observe` 时写入 |
| `-P, --password-file F` | 密码文件（权限须 0600，`-` 表示 stdin）。`convert` 读首行（未传 `-p` 且未传 `-P` 时回落 `LO_PASSWORD`）；`batch` 逐行读取且行数须等于 `FILE` 个数，与 `--passwords` 互斥 |

`convert` 另有 `-p, --password P`，`batch` 另有 `--passwords P` 和 `-o, --outdir D`。

`batch` 至少需要 `--format` 或 `--filter` 之一。`convert` 的目标格式优先级为 `--filter` > `--format` > `DST` 文件扩展名：`DST` 带有效扩展名（如 `out.docx`）时可省略 `--format`（`.html`/`xml` 等多方言后缀若解析出多个 Filter 仍需显式 `--filter`）；`--format` 与 `DST` 后缀归一化不一致（含 `jpg`/`.jpeg` 等别名差异）会报用法错退出 1；`DST` 无扩展名（含 `.hidden`、`out.`）且未给 `--format`/`--filter` 也报用法错退出 1。flag 可以出现在路径之前或之后，使用 `--` 可把以 `-` 开头的路径作为位置参数。

### JSON 选项：`--filter-data` 和 `--store-options` 该用哪个

三个 JSON flag 都只收单个对象，值只能是字符串、布尔或数字；数组、嵌套对象和 `null` 会被拒绝。CLI 把整数按范围转成 UNO 的 long / hyper，小数转 double。需要精确指定 UNO 类型（比如 short）就走 SDK。

先说最容易让人挠头的一件事：`--filter-data` 和 `--store-options` 不是「导出选项 / 存储选项」这种分类，它们对应 LibreOffice 里两个不同的 UNO 属性。

- `--filter-data` 填顶层 `FilterData`，它的值是一组 `PropertyValue`。PDF 和 PNG/JPG/SVG/WebP 从这里读参数。
- `--store-options` 填 `storeToURL` 的顶层属性。CSV、TXT（已编码文本）用的 `FilterOptions` 是一整个逗号分隔字符串，放在这一层；`SelectionOnly`、`NoThumbnail` 也在这一层。

为什么这么别扭？LibreOffice 的过滤器不是同一批人、同一个年代写的。CSV 这类老过滤器当年就把全部选项压进 `FilterOptions` 一个字符串，命令行 `--convert-to "csv:...:44,34,76,..."` 传的也是它。PDF 的选项多、类型杂，改用结构化的 `FilterData`。图形导出更晚，直到 LibreOffice 26.2 才让 `soffice --convert-to` 的 JSON 参数真正生效（[tdf#157668](https://bugs.documentfoundation.org/show_bug.cgi?id=157668)）——不过 loctl 是直接走 UNO 传 `FilterData`，不受这个命令行限制。官方开发文档把 `FilterOptions` 叫作 *"an old format for some filters"*，同时写明 `FilterData` 是给 `FilterOptions` 装不下的时候用的。两套机制一直沿用下来，loctl 只是如实露出来，没在中间另造一套分类。

所以不用按「这算什么参数」去猜，照目标格式查表就行：

| 目标格式 | 建议 `-n/--filter` | 用哪个 flag | 常用键 / 参数 |
| --- | --- | --- | --- |
| PDF | 通常省略，让引擎按源文档选 `writer_pdf_Export` / `calc_pdf_Export` 等 | `--filter-data` | `PageRange`、`Quality`、`MaxImageResolution`、`SelectPdfVersion`、`UseTaggedPDF`、`ExportNotes`、`ExportHiddenSlides` |
| CSV | `Text - txt - csv (StarCalc)` | `--store-options` 的 `FilterOptions` | 5~15 个逗号分隔 token：字段分隔符、文本分隔符、编码、起始行、列格式、语言、BOM、导出公式等 |
| TXT（指定编码） | `Text (encoded)` | `--store-options` 的 `FilterOptions` | 编码、行尾、字体、语言、BOM，如 `UTF8,LF,,,false` |
| PNG / JPG / SVG / WebP | `[writer\|impress\|calc\|draw]_[png\|jpg\|svg\|webp]_Export` | `--filter-data` | `PixelWidth`、`PixelHeight`、`Quality`、`Translucent`、`PageNumber`、`AntiAliasing` |
| DOCX / DOC / XLSX / XLS / PPTX / PPT / RTF | `MS Word 2007 XML`、`MS Word 97`、`Calc MS Excel 2007 XML`、`Impress MS PowerPoint 2007 XML` | 一般不用 | 这些格式没有公开的 `FilterData` 键表，行为多由 LibreOffice 全局设置决定；要换兼容版本就靠 `--filter` 选变体 |
| HTML | `HTML (StarWriter)`、`XHTML Writer File` | 一般不用 | 导出字符集走 LibreOffice 的「加载/保存 → HTML 兼容性」全局设置；导入可用 `xhtmlns=` 之类的 `FilterOptions` |

直接能抄的命令：

```sh
# PDF：只导第 1~3 页，JPEG 质量 90
loctl convert --filter-data '{"PageRange":"1-3","Quality":90}' input.docx output.pdf

# CSV：逗号分隔、双引号、UTF-8、带 BOM（token 顺序见官方 CSV 参数表）
loctl convert -n 'Text - txt - csv (StarCalc)' \
  --store-options '{"FilterOptions":"44,34,76,1,,0,false,true,true,false,false,false,0,false,true"}' \
  input.ods output.csv

# PNG：指定宽高
loctl convert -n writer_png_Export \
  --filter-data '{"PixelWidth":800,"PixelHeight":600}' input.odt output.png

# TXT：UTF-8、LF 换行、不带 BOM
loctl convert -n 'Text (encoded)' \
  --store-options '{"FilterOptions":"UTF8,LF,,,false"}' input.docx output.txt

# DOCX / HTML：多数时候挑对 filter 就够了
loctl convert -n 'MS Word 2007 XML' input.odt output.docx
loctl convert -n 'HTML (StarWriter)' input.docx output.html
```

两个坑提前说清楚：

- LibreOffice 碰到不认识的键通常直接忽略，不报错也不影响退出码。把 CSV 参数塞进 `--filter-data`，结果就是导出一份默认设置的 CSV，很容易误以为 loctl 没生效。按表选 flag，别猜。
- `-n/--filter` 按内部名精确匹配、区分大小写，拿不准先跑 `loctl filters -x csv -E` 查。输出加密参数（`EncryptFile`、`DocumentOpenPassword` 等）目前不支持，SDK 校验阶段会拦下。

键名和取值以 LibreOffice 官方文档为准：

- [Filter Options（DevGuide，两套属性的来历）](https://wiki.documentfoundation.org/Documentation/DevGuide/OfficeDev/Filter_Options)
- [MediaDescriptor 服务定义](https://api.libreoffice.org/docs/idl/ref/servicecom_1_1sun_1_1star_1_1document_1_1MediaDescriptor.html)
- [FilterName 总表](https://help.libreoffice.org/latest/en-US/text/shared/guide/convertfilters.html)
- [PDF 导出参数](https://help.libreoffice.org/latest/zh-CN/text/shared/guide/pdf_params.html)
- [CSV 参数（15 个 token 的完整定义）](https://help.libreoffice.org/latest/zh-CN/text/shared/guide/csv_params.html)
- [图形导出参数](https://help.libreoffice.org/latest/zh-CN/text/shared/guide/graphic_export_params.html)

### 路径和输出

路径支持绝对路径、相对路径和 `~/...`，`~<username>` 会被拒绝。`convert` 不允许输出覆盖源文件。

`batch` 默认把输出放在源文件所在目录。指定 `--format` 时使用同基名和 `--format` 扩展名；只指定 `--filter` 时按该过滤器在 LibreOffice 实时能力中的首个 TypeDetection 扩展名命名（如 `writer_png_Export` 生成 `.png`；过滤器无已知扩展名时需显式传 `--format`）。`--filter` 与 `--format` 同传时，`--filter` 决定导出过滤器，`--format` 必须与该过滤器的 `Type` 或扩展名匹配（归一化后比较，含大小写与点前缀归一化），否则按参数冲突报错退出 1。过滤器不存在、无导出能力（无 `EXPORT` 位）也在连接 LibreOffice 读取能力后按用法错退出 1。`--outdir` 必须已经存在，输出不能覆盖源文件（同名同扩展名时需用 `--outdir` 区分），多个输入不能映射到同一个输出路径。

```sh
mkdir -p ./out
loctl batch --format pdf --outdir ./out a.docx b.xlsx c.pptx
```

成功输出类似下面的形式：

```text
input.docx -> output.pdf (writer_pdf_Export, 12345 bytes)
OK input.docx -> output.pdf (writer_pdf_Export, 12345 bytes)
```

`batch` 每个文件输出一行 `OK` 或 `FAIL`。全部成功退出 0，部分失败退出 3，全部失败或流水线中断退出 2。

## 3. 密码和交互策略

### `convert`

- `-P/--password-file F` 读取首行，`-P -` 从 stdin 读取首行。
- `-p/--password P` 会出现在进程列表和 shell 历史中，只适合受控环境。
- `--password` 与 `--password-file` 互斥。
- 两者都未提供时回退到 `LO_PASSWORD`。
- 临时密码文件用完及时删除，不要提交到脚本仓库。

```sh
umask 077 && printf '%s\n' 'secret' > ~/.secrets/doc.pw
loctl convert --format pdf --password-file ~/.secrets/doc.pw encrypted.docx out.pdf

printf '%s\n' 'secret' | loctl convert --format pdf -P - encrypted.docx out.pdf
```

### `batch`

`batch` 不读取 `LO_PASSWORD`。密码只能来自 `--passwords` 或 `-P/--password-file`。

- `--passwords P` 是按 `FILE...` 顺序排列的逗号分隔值，空项表示无密码。
- `--password-file F` 每行一个密码，行数必须等于文件数。它适合包含逗号的密码。
- `--passwords` 与 `--password-file` 互斥。
- `--passwords` 会出现在进程参数和 shell 历史中，优先使用 `--password-file`。

```sh
loctl batch --format pdf --outdir ./out \
  --passwords 'pass1,,pass3' a.odt plain.docx b.docx

printf 'pass1\n\npass3\n' | loctl batch --format pdf --outdir ./out \
  -P - a.odt plain.docx b.docx
```

### 交互策略

- `password` 只回答密码请求，其他交互请求会中止。
- `observe` 记录交互事件后中止，`--interaction-log` 只在此模式写入。其他策略使用 `--interaction-log` 时会告警并忽略。
- `abort` 直接中止所有交互请求。

交互日志以 `0600` 创建并收紧权限，不含密码，但可能包含文档标识或路径。

## 4. 常用命令

### 单文件转换

```sh
loctl convert --format pdf input.docx output.pdf
loctl convert --filter writer_pdf_Export input.docx output.pdf
```

### 预览和文本提取

```sh
loctl preview input.docx preview.pdf
loctl extract input.xlsx > sections.json
```

`preview` 只导出首页为 PDF。`extract` 把文本分段 JSON 写到 stdout。两个命令没有转换密码、格式、过滤器或交互策略 flag。

### `filters`

```sh
loctl filters
loctl capabilities
loctl filters -s writer -E
loctl filters -o json > filter.json
loctl filters -o csv > filters.csv
loctl filters -E -o json | jq -r '.[].Name'
```

`Name` 列就是 `convert -n/--filter` 要传的精确名称。LibreOffice 官方的 FilterName 对照表见 [File Conversion Filter Names](https://help.libreoffice.org/latest/en-US/text/shared/guide/convertfilters.html)。

`stdout` 只输出所选格式的过滤器数据；Runtime 版本、端点、`matched M/N` 与实际格式 `format <fmt>` 摘要输出到 `stderr`。输出格式仅由 `-o/--output` 决定，不按重定向文件名后缀推断；当重定向到普通文件且未显式传入 `-o` 时，`stderr` 会额外给出提示，说明已按默认 `table` 格式写入以及实际格式与文件扩展名不一致可能导致解析/展示异常。全局 flag（如 `--remote`、`-e/--endpoint`、`-t/--timeout`）必须放在子命令之前。

| 短选项 | 长选项 | 作用与匹配规则 |
| --- | --- | --- |
| `-n` | `--name` | 逗号分隔的大小写不敏感子串，匹配 `Name` 或 `UIName`（不同于 `convert -n/--filter` 的精确 Filter 名） |
| `-s` | `--service` | 逗号分隔的文档服务；`writer`/`calc`/`sheet`/`impress`/`draw` 精确匹配 UNO 服务，其余值按子串匹配 |
| `-x` | `--ext` | 逗号分隔的扩展名或规范化 `Type`（可带前导 `.`，如 `.pdf`；规范化后精确匹配；`-e` 为全局 `--endpoint`） |
| `-i` | `--import` | 仅保留支持导入的过滤器（`=false` 关闭筛选，不做反向排除） |
| `-E` | `--export` | 仅保留支持导出的过滤器（`=false` 关闭筛选，不做反向排除） |
| `-d` | `--default` | 仅保留带 LibreOffice `DEFAULT` 标志的过滤器（各文档模块的原生 ODF 默认格式，如 `odt`/`ods`/`odp`，不含 `pdf`/`docx` 等外部格式；`=false` 关闭筛选，不做反向排除） |
| `-o` | `--output` | 输出格式：`table`（默认，`tabwriter` 列对齐 6 列表格）、`csv`（RFC 4180 转义带表头）、`json`（2 空格缩进 PascalCase JSON 数组） |

跨维度使用 AND 组合，同维度逗号多值使用 OR 组合。文本格式列为 `Name`、`UIName`、`Service`、`Type`、`Flags`、`Extensions`；0 匹配时仍退出 `0`（`table` 仅输出表头、`csv` 仅表头一行、`json` 输出 `[]`）。

正常执行（含 0 匹配）与 `-h/--help` 退出 0；参数或配置错误（含非法 `-o`、显式空筛选值、多余位置参数或误后置的 `-e`/`-t`/`-v`）在启动 LibreOffice 前退出 1；能力探测失败或 stdout 写入失败退出 2。

### `health`

健康的条件是 `Capabilities` 成功且过滤器表非空。成功输出类似：

```text
healthy: <ProductName> <Version>, <N> filters, endpoint <addr>
```

探测失败或过滤器为空退出 4。命令分发前的参数组合错误仍退出 1。

### `version`

```sh
loctl -v
loctl --version
loctl version
```

三种写法均可离线使用，输出格式见[发布流程 §1](../../../docs/release.md)。查看 LibreOffice 实例的版本可运行 `loctl health`。

脚本可以按字段名提取 CLI 版本号。精确匹配 `version:` 可避免误读 `go_version:`。

```sh
loctl -v | awk '$1 == "version:" { print $2 }'
```

## 5. 常见错误码

转换失败行会带公共错误码，常见含义如下：

- `WRONG_PASSWORD`：提供的密码被 LibreOffice 拒绝。
- `DOCUMENT_LOAD_FAILED`：文件缺少可用密码、损坏或不可读。
- `UNSUPPORTED_FORMAT`：没有匹配的导入或导出过滤器。
- `DOCUMENT_EXPORT_FAILED`：导出或写入目标文件失败。
- `CONVERSION_TIMEOUT`：任务超过 `--timeout`。
- `OUTPUT_INVALID`：导出结果校验失败。
- `LO_NOT_FOUND`、`PROCESS_START_FAILED`、`PROCESS_EXITED`：Standalone Runtime 启动问题。
- `SSH_AUTH_FAILED`、`SSH_HOST_KEY_INVALID`、`SSH_FORWARD_FAILED`：SSH 隧道问题。

如果输出含 `status=unknown`，远程执行结果无法确认，先检查目标端状态再决定是否重试。
