<!--
Copyright (c) 2026 chaunsin
SPDX-License-Identifier: Apache-2.0
-->

# GitHub Issue Submission Guidelines for AI & Contributors

> 本规范专门面向使用终端 CLI (`gh`)、GitHub MCP 工具 (`issue_write`) 或自动化脚本发起 Issue 的 AI Agent 与协同开发者。

---

## 1. 提交前强制自检流程 (Pre-flight Checklist)

在调用任何工具（如 `gh issue create` 或 MCP `issue_write`）创建 Issue 之前，**必须**按顺序完成以下动作：

### 1.1 查重检索 (Deduplication Check)
严禁未搜索直接建单。必须通过 CLI 或 MCP 检索是否已有相同或相关的已开启/已关闭 Issue：
- **CLI 检索**：
  ```bash
  gh issue list --search "<关键错误关键词或功能词>" --state all --limit 10
  ```
- **MCP 检索**：调用 `search_issues` 工具搜索关键词。
- 若已有相同问题，应在其下方补充信息，或在标题与描述中引用关联 Issue。

### 1.2 提取真实系统与运行环境 (Collect Real Environment)
严禁自行编造、假设或直接留空环境信息。对于 Bug 报告，必须在本地获取真实数据并填入：
- **Go 版本**：执行 `go version` 获取；
- **代码提交版本**：执行 `git rev-parse --short HEAD` 获取；
- **操作系统与架构**：如 `macOS darwin/arm64`、`Linux amd64`；
- **LibreOffice 运行时版本**（如适用）：执行 `soffice --version` 获取；
- **运行模式**：区分 Standalone 还是 Remote (SSH)。

### 1.3 准备最小复现用例 (Minimal Reproducible Example)
- 必须提供一段自包含、尽量无额外外部依赖的代码段；
- 若涉及文档转换故障，明确说明源文件格式（如 `.docx`, `.xlsx`, `.pptx`）、大致大小以及异常出现的阶段（如连接阶段、加载阶段、导出阶段）。

---

## 2. 工具调用契约 (Tool Calling Contracts)

### 2.1 针对 GitHub CLI (`gh`)
- **严禁行为**：严禁直接调用未经排版、包含单行混乱文本的命令，如 `gh issue create --title "bug" --body "something wrong"`。
- **合规方式 1（推荐）**：使用内置模板参数对应目标场景：
  ```bash
  # Bug 缺陷报告
  gh issue create --template 1-bug-report.yml
  # 功能需求提案
  gh issue create --template 2-feature-request.yml
  # 使用咨询 / 性能异常 / 文档建议
  gh issue create --template 3-question.yml # 或 4-performance.yml / 5-documentation.yml
  ```
- **合规方式 2（批量或复杂内容）**：先在本地临时文件或标准输出中生成格式完整的 Markdown 文件，再通过 `--body-file` 提交：
  ```bash
  gh issue create --title "[Bug]: <清晰简短的问题概述>" --body-file /tmp/issue_content.md --label "kind/bug"
  ```

### 2.2 针对 GitHub MCP (`issue_write`)
GitHub MCP 工具只接收纯文本参数（`title`, `body`, `labels`），**不会自动加载仓库的表单模板**。
因此在调用 `issue_write` 工具前：
1. **第一步**：使用 `read_file` 工具读取 [ISSUE_TEMPLATE/](ISSUE_TEMPLATE/) 下对应的模板定义（例如 Bug 读 `1-bug-report.yml`，Feature 读 `2-feature-request.yml`）；
2. **第二步**：提取模板中定义的字段段落与必填要求，按照结构化小节组织 Markdown 内容；
3. **第三步**：将拼接完成的结构化 Markdown 字符串作为 `body` 参数传递给 `issue_write`。

---

## 3. 标准 Issue 内容结构 (Standard Issue Body Format)

通过 AI 发起的所有 Bug 报告，其 `body` 必须包含以下 Markdown 小节（对应 `1-bug-report.yml` 表单结构）：

```markdown
### 涉及领域 / Component
- SDK (Go Library / loconvert) 或 CLI (lo-convert binary) 或 Both / Core Engine

### 错误描述 / Bug Description
[简明扼要地说明遇到了什么问题、在什么操作流程下触发]

### 重现步骤 / Steps to Reproduce
1. 初始化 SDK / 准备转换命令 ...
2. 执行转换输入文件 'test.docx' ...
3. 发生错误或崩溃 ...

### 最小复现代码或命令 / Minimal Reproduction
<!-- 对于 SDK 场景提供最小 Go 代码 -->
```go
package main

import (
    "context"
    "log"
    loconvert "github.com/chaunsin/go-libreoffice-convert"
)

func main() {
    c, err := loconvert.New()
    if err != nil {
        log.Fatal(err)
    }
    defer c.Close()
    // 最小复现代码
}
```

<!-- 对于 CLI 场景提供最小执行命令 -->
```bash
lo-convert convert --format pdf input.docx output.pdf
```

### 期望行为 / Expected Behavior
[说明正常的期望输出或表现]

### 实际行为与日志 / Actual Behavior & Logs
[说明实际出现的错误输出或异常现象]

<details>
<summary><b>查看详细堆栈与日志 / View Stack Trace & Logs</b></summary>

```log
[粘贴相关日志输出，注意移除私密或敏感信息]
```
</details>

### 环境信息 / Environment Information
- **Component Version**: `loconvert <commit-hash>` 或 `lo-convert version <version>`
- **Go Version**: `go1.26.x ...`
- **OS & Arch**: `darwin/arm64` / `linux/amd64`
- **LibreOffice Version**: `LibreOffice 26.8.x ...`
- **Runtime Mode**: `Standalone` / `Remote (SSH)`

### 初步排查与补充信息 / Additional Context (可选)
[指出可能相关的内部包，例如 internal/urp, internal/worker, internal/runtime 等]
```

---

## 4. 标签 (Labels) 选用规范

| 标签 | 适用场景 |
| :--- | :--- |
| `kind/bug` | 软件缺陷、崩溃、死锁、内存泄漏或数据不一致 |
| `kind/feature` | 新功能提案、API 扩展建议 |
| `kind/performance` | 性能退化、高并发瓶颈、内存占用异常或转换超时 |
| `kind/documentation` | 文档错误、说明缺失或示例代码缺陷 |
| `kind/question` | 使用疑问、集成咨询或方案探讨 |
| `area/protocol` | 涉及 URP/UNO 协议编解码、握手与通信问题 |
| `area/runtime` | 涉及 Standalone 进程管理或 Remote SSH 隧道编排 |
| `area/engine` | 涉及转换引擎任务编排、并发控制与 Worker 状态机 |
| `status/needs-more-info` | 关键信息缺失，等待提单者或 AI 补充（工作流自动管理） |
