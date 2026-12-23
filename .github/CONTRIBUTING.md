<!--
Copyright (c) 2026 chaunsin
SPDX-License-Identifier: Apache-2.0
-->

# Contributing to go-libreoffice-convert

Thank you for your interest in contributing to `go-libreoffice-convert`! This document provides essential guidelines for both human contributors and AI Agents (Claude Code, Cursor, Copilot, Antigravity, etc.).

---

## 1. AI Agents & Automated Workflow Guidelines

Our project is designed for seamless collaboration with AI Agents. If you are an AI or using an AI assistant to make changes or create issues/PRs:

- **AI Repository Guidelines**: Please review [AGENTS.md](../AGENTS.md) (or [CLAUDE.md](../CLAUDE.md)) for code conventions, architecture rules, and testing standards.
- **Issue Submission Protocol**: Before opening an issue via GitHub CLI (`gh`) or GitHub MCP (`issue_write`), you **MUST** follow [ISSUE_GUIDELINES.md](ISSUE_GUIDELINES.md).

---

## 2. Issue Reporting

We use structured GitHub Issue Forms for all reports:

1. **Bug Report**: Use `1-bug-report.yml` (`[Bug]: ...`).
2. **Feature Request**: Use `2-feature-request.yml` (`[Feature]: ...`).
3. **General Question**: Use `3-question.yml` (`[Question]: ...`).
4. **Performance Issue**: Use `4-performance.yml` (`[Perf]: ...`).
5. **Documentation**: Use `5-documentation.yml` (`[Docs]: ...`).

Please do not open blank issues. All automated submissions must adhere to the requirements in [ISSUE_GUIDELINES.md](ISSUE_GUIDELINES.md).

---

## 3. Development Workflow & Quality Gates

Every pull request must strictly pass our non-negotiable quality gates before merging:

```bash
# 1. Install the repository-pinned golangci-lint version
make lint-install

# 2. Verify golangci-lint configuration
make lint-config

# 3. Check code formatting and static analysis (zero lint errors & warnings)
make lint

# 4. Cross-platform CGO_ENABLED=0 build verification
make cross

# 5. Full pre-commit test & verification suite (lint-config, build, unit tests with race detector, >= 85% coverage gate, lint)
make check

# 6. Generate local coverage.out report excluding examples/ (threshold enforced by make cover-check / make check)
make cover
```

---

## 4. Commit Message Guidelines

We follow the [Conventional Commits](https://www.conventionalcommits.org/) specification:

- `feat(scope): ...` for new features
- `fix(scope): ...` for bug fixes
- `test(scope): ...` for tests
- `docs(scope): ...` for documentation
- `chore(scope): ...` for build, tooling, or dependency maintenance

Keep commits focused on a single logical change with concise, imperative subjects.
