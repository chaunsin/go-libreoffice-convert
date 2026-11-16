# AI 协同 Issue 提交规范与多层引导架构设计

> 本文档总结了在全 AI / Agent 协同开发模式下，如何通过**四层立体引导机制**与**软链接（Symlink）同步策略**，最大概率促使各类 AI 工具（GitHub CLI `gh`、GitHub MCP、Claude Code、Cursor、Copilot 等）在发起 Issue 时主动加载、读取并严格遵守规范。

---

## 1. 背景与核心问题

### 1.1 现状与痛点
在当前深度依赖 AI 辅助开发的项目环境中，Issue 和 PR 的编写已逐渐由人类手工转变为 AI Agent 自动化执行。AI 通常采用两种主要途径发起 Issue：
1. **终端命令行**：执行 GitHub CLI 命令（如 `gh issue create`）；
2. **协议化工具**：调用 GitHub MCP 服务（如 `issue_write` 工具）。

然而，AI 在自动化提 Issue 时存在以下固有弱点：
- **无视网页表单模板**：直接使用 `gh issue create --title "..." --body "..."` 或 MCP `issue_write`，完全绕过了 GitHub 网页端预设的 YAML Form 字段约束与必填验证；
- **环境信息缺失或编造**：不执行本地系统探测，导致缺失真实的 Go 版本、LibreOffice 运行时版本、操作系统与架构等关键调试信息；
- **缺乏最小复现代码 (MRE)**：仅提供模糊的文本概括，未附带自包含的可运行代码或清晰的输入文件复现用例；
- **重复提交**：在提单前不主动执行搜索检索，导致同类 Bug 反复建单。

### 1.2 解决目标
1. **最大概率触达**：无论开发者使用哪种 AI 工具（Claude Code, Cursor, Copilot Workspace, Antigravity, Roo/Cline 等），均能在触发 Issue 创建前强制或自然触发规范阅读；
2. **单一真实源 (SSOT)**：规范文本只在一个地方维护，所有工具入口通过软链接或引用同步，杜绝多份配置不同步；
3. **闭环兜底**：即使 AI 偶然遗漏前置规范，服务端也能自动检测并引导其修正，形成完整闭环。

---

## 2. 四层立体引导架构设计

为了确保规范在各种异构工具与 Agent 下均能被最大概率加载，系统设计为四层互为补充的立体网络：

```mermaid
flowchart TD
    subgraph Layer1["第 1 层：Agent 核心入口拦截 (前置触发，覆盖率 95%+)"]
        A1["AGENTS.md (通用 Agent 标准，轻量指针引用)"]
        A2["CLAUDE.md (软链接 -> AGENTS.md)"]
        A3[".github/copilot-instructions.md (软链接 -> ../AGENTS.md)"]
        A4[".cursor/rules/issue-protocol.mdc (Cursor 专用按需规则)"]
    end

    subgraph Layer2["第 2 层：标准规范与模板实体 (单一真实源 SSOT)"]
        G[".github/ISSUE_GUIDELINES.md (AI 专用提交规范)"]
        T[".github/ISSUE_TEMPLATE/*.yml (表单模板)"]
        C[".github/CONTRIBUTING.md (社区约定)"]
    end

    subgraph Layer3["第 3 层：工具调用契约约束 (执行期规范)"]
        CLI["CLI: gh issue create --template ...<br/>或使用 --body-file /tmp/issue.md"]
        MCP["MCP: 先 read_file 模板与规范<br/>-> 组装完整 Markdown body<br/>-> 调用 issue_write"]
    end

    subgraph Layer4["第 4 层：服务端自动化校验闭环 (兜底机制 100%)"]
        GH["GitHub 接收 Issue 提交"]
        ACT["GitHub Actions: issue-validator.yml"]
        BOT["自动回复指引评论 + 打 incomplete 标签<br/>驱动 AI 通过 gh issue edit / MCP 修复"]
    end

    Layer1 -->|"强制前置调用 read_file"| Layer2
    Layer2 -->|"规范工具执行行为"| Layer3
    Layer3 -->|"提交至仓库"| Layer4
    ACT -->|"校验不通过"| BOT
```

### 2.1 第 1 层：Agent 核心入口拦截（Layer 1）
- **定位**：最高优先级的行为拦截网。
- **机制**：现代主流 Agent（Claude Code, Antigravity, Copilot, Cursor）在会话启动时会无条件加载项目根目录或配置目录的专用指令文件。
- **策略**：在指令中显式注入“行为前置锁”：
  > *“在执行 `gh issue create` 或调用 GitHub MCP `issue_write` 前，必须先调用读取工具阅读 `.github/ISSUE_GUIDELINES.md`，严禁直接提交未排版的裸内容。”*

### 2.2 第 2 层：标准规范与模板实体（Layer 2）
- **定位**：规范内容本身的唯一定义地（SSOT）。
- **文件**：
  - `.github/ISSUE_GUIDELINES.md`：核心行为准则，声明排重检查（`gh issue list --search`）、环境提取指令（`go version` 等）、最小复现标准；
  - `.github/ISSUE_TEMPLATE/*.yml`：结构化字段定义；
  - `.github/CONTRIBUTING.md`：LLM 对开源协作的先验默认读取文件，作为补充索引。

### 2.3 第 3 层：工具调用行为约束（Layer 3）
针对 AI 使用的具体协议进行细化约定：
- **针对 `gh` CLI**：
  - 推荐：根据意图指定具体模板 `gh issue create --template <template-file>`（支持 `1-bug-report.yml`、`2-feature-request.yml`、`3-question.yml`、`4-performance.yml`、`5-documentation.yml`）；
  - 或本地先生成符合规范的 Markdown 文件，再执行 `gh issue create --title "..." --body-file <文件>`。
- **针对 GitHub MCP (`issue_write`)**：
  - 由于 MCP 工具不会自动拉取模板，Agent 必须先读取 `.github/ISSUE_TEMPLATE/` 对应场景的模板定义，提取必填字段，按段落拼接生成标准 Markdown 格式的 `body` 参数。

### 2.4 第 4 层：服务端自动化兜底与反向闭环（Layer 4）
- **定位**：防止不可控的偶发遗漏与不合规提交。
- **机制**：通过 GitHub Actions 监听 `issues: [opened, edited, reopened]`，运行结构校验脚本；
- **闭环机制**：
  1. 若发现正文过短、缺失环境信息或复现步骤，自动添加 `status/needs-more-info` 标签并发表指引评论（带跨页查重保护与动态更新）；
  2. 具备任务跟踪能力的 AI Agent 或提单者在接收到 Issue 反馈后，可直接调用 `gh issue edit` 补充信息；
  3. 信息补齐后，工作流在 `edited` 时复检通过，**自动移除 `status/needs-more-info` 标签**，完成完整闭环。

---

## 3. 软链接（Symlink）同步策略

为避免在不同 Agent 的配置文件中重复拷贝规范而导致后续维护脱节，全面采用**符号软链接（Symlink）**建立单一事实源结构。

### 3.1 软链接拓扑设计

```
仓库根目录 /
├── AGENTS.md                              (主开发规则实体，仅保留对 Issue 规范的轻量引用)
├── CLAUDE.md ---------------------------> AGENTS.md (软链接，已存在)
├── .github/
│   ├── ISSUE_GUIDELINES.md                (AI Issue 独立规范实体，SSOT)
│   ├── copilot-instructions.md ---------> ../AGENTS.md (相对路径软链接)
│   ├── CONTRIBUTING.md                    (开源协作入口，指向 AGENTS.md 与 ISSUE_GUIDELINES.md)
│   ├── ISSUE_TEMPLATE/
│   │   ├── config.yml                     (配置规范外链与禁止空白 issue)
│   │   └── *.yml                          (5 种场景化 Issue 模板)
│   └── workflows/
│       └── issue-validator.yml            (自动化校验闭环工作流)
└── .cursor/
    └── rules/
        └── issue-protocol.mdc             (Cursor 专用按需规则，声明 alwaysApply: false，精准引用 ISSUE_GUIDELINES.md)
```

### 3.2 规避 Token 重复加载与上下文膨胀原则

1. **Cursor 差异化按需加载（避免全量双读）**：
   - Cursor 默认会读取根目录的 `AGENTS.md`。若在 `.cursor/rules/` 下再软链接整个 `AGENTS.md`，会导致 Cursor 在每次提问时**双重装载完全一致的大文件**，极度浪费上下文 Token。
   - **优化方案**：`.cursor/rules/` 不软链根目录主文件，而是放置针对 Issue 的独立按需规则文件（`.cursor/rules/issue-protocol.mdc`），配置 `alwaysApply: false` 与语义 description。仅在用户发起提单或 Issue 维护时按需调起，日常编码 0 Token 消耗。
2. **轻量指针引用，物理独立解耦**：
   - 根目录 `AGENTS.md` 仅保留对 `.github/ISSUE_GUIDELINES.md` 的前置协议指示，详细字段要求与模板约定全部独立在 `.github/ISSUE_GUIDELINES.md`；
3. **软链接统一使用相对路径**：
   - `CLAUDE.md` 与 `.github/copilot-instructions.md` 必须使用相对路径（如 `../AGENTS.md`），保证跨机器与 CI 环境无断链。

---

## 4. 实施落地清单

| 序号 | 变更文件 / 路径 | 操作类型 | 内容简述 |
| :--- | :--- | :--- | :--- |
| 1 | `docs/ai-issue-guidelines-design.md` | 新增 | 本设计总结文档 |
| 2 | `.github/ISSUE_GUIDELINES.md` | 新增 | 面向 AI 的规范实体（排重、环境探测、复现要求、模板映射） |
| 3 | `AGENTS.md` | 追加 | 增加 `## GitHub Issues Protocol for AI` 强制前置约束 |
| 4 | `.github/copilot-instructions.md` | 软链接 | `ln -s ../AGENTS.md .github/copilot-instructions.md` |
| 5 | `.github/ISSUE_TEMPLATE/config.yml` | 更新 | 在 `contact_links` 中增加指向 `ISSUE_GUIDELINES.md` 的指引入口 |
| 6 | `.github/workflows/issue-validator.yml` | 新增 | 自动化检验 Issue 完整性并引导 AI 修复的 GitHub Actions 闭环工作流 |
| 7 | `.github/CONTRIBUTING.md` | 新增 | 开源协作准则与 AI 索引指引（包含质量门禁与规范跳转） |
| 8 | `.cursor/rules/issue-protocol.mdc` | 新增 | Cursor 专用按需规则（避免全量双读 AGENTS.md，声明 alwaysApply: false） |

---

## 5. 验收标准

1. **链接有效性**：所有新建软链接在 `ls -l` 下均能正确解析，且 `read_file` 工具能完整读取目标文件内容；
2. **质量门禁验证**：执行 `make check`，确保代码风格、静态检查、纯 Go 约束不受新增文档和配置影响；
3. **Agent 感知验证**：模拟 AI 提单指令时，AI 能正确命中 `AGENTS.md` 中的前置规则并主动发起对 `.github/ISSUE_GUIDELINES.md` 的读取。
