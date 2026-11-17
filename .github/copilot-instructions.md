<!--
Copyright (c) 2026 chaunsin
SPDX-License-Identifier: Apache-2.0
-->

# GitHub Copilot Instructions

This repository is optimized for autonomous and human-in-the-loop AI collaboration. Follow these instructions when operating within this workspace.

---

## 1. General Architecture & Coding Guidelines

For core repository guidelines, module layering (`loconvert` -> `internal/engine` -> `internal/worker` -> `internal/uno` -> `internal/urp`), pure-Go requirements (zero CGO), coding styles, and quality gates (`make check`), refer directly to the repository instructions:
- [AGENTS.md](../AGENTS.md)

---

## 2. GitHub Issues & AI Protocol

When creating, updating, or triaging issues via GitHub CLI (`gh`) or GitHub MCP tools (`issue_write`):
- You **MUST** strictly follow the protocol and template requirements defined in [ISSUE_GUIDELINES.md](ISSUE_GUIDELINES.md).
- All deduplication rules, environment collection requirements, template selections (from `ISSUE_TEMPLATE/`), and standard body formatting are centralized in that guide.

---

## 3. Copilot-Specific Tailoring

*(Reserved for future GitHub Copilot Chat, Workspace, and Code Review customizations)*
