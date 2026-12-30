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
| `-f, --format F` | 目标格式，例如 `pdf`；`convert` 在 `DST` 带文件扩展名时可省略 |
| `-n, --filter N` | 显式指定内部过滤器名 |
| `-r, --read-only` | 只读方式加载源文件，默认 `true`。需要可编辑加载时写 `-r=false` |
| `--filter-data JSON` | 过滤器导出选项 |
| `--load-options JSON` | MediaDescriptor 加载属性 |
| `--store-options JSON` | MediaDescriptor 保存属性 |
| `--interaction-policy P` | `observe`、`abort` 或 `password`，默认 `password` |
| `--interaction-log F` | 脱敏交互事件日志，只在 `observe` 时写入 |
| `-P, --password-file F` | 从文件首行或 stdin 读取密码。文件组和其他用户权限必须为 0，`-` 表示 stdin |

`convert` 另有 `-p, --password P`，`batch` 另有 `--passwords P` 和 `-o, --outdir D`。

`batch` 至少需要 `--format` 或 `--filter` 之一。`convert` 的目标格式优先级为 `--filter` > `--format` > `DST` 文件扩展名：`DST` 带有效扩展名（如 `out.docx`）时可省略 `--format`（`.html`/`xml` 等多方言后缀若解析出多个 Filter 仍需显式 `--filter`）；`--format` 与 `DST` 后缀归一化不一致（含 `jpg`/`.jpeg` 等别名差异）会报用法错退出 1；`DST` 无扩展名（含 `.hidden`、`out.`）且未给 `--format`/`--filter` 也报用法错退出 1。flag 可以出现在路径之前或之后，使用 `--` 可把以 `-` 开头的路径作为位置参数。

### JSON 选项

`--filter-data`、`--load-options` 和 `--store-options` 必须是单个 JSON 对象。每个值只能是字符串、布尔值或数字。数组、嵌套对象和 `null` 会被拒绝。CLI 会把常见整数转换为 UNO 兼容的整数类型，精确类型控制请使用 SDK。

```sh
loctl convert --format pdf \
  --filter-data '{"Quality":90}' input.docx output.pdf
```

### 路径和输出

路径支持绝对路径、相对路径和 `~/...`，`~<username>` 会被拒绝。`convert` 不允许输出覆盖源文件。

`batch` 默认把输出放在源文件所在目录。指定 `--format` 时使用同基名和新扩展名。只指定 `--filter` 时会去掉源扩展名。`--outdir` 必须已经存在，多个输入不能映射到同一个输出。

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
```

输出包含 Runtime 行和过滤器表格，列为 `Name`、`UIName`、`Service`、`Type`、`Flags` 和 `Extensions`。

配置错误退出 1，能力探测失败退出 2。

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
