# Copyright (c) 2026 chaunsin
# SPDX-License-Identifier: Apache-2.0

GO ?= go
GORELEASER ?= goreleaser
EXE := $(if $(filter Windows_NT,$(OS)),.exe,)
GOLANGCI_LINT_VERSION_FILE := .golangci-version
GOLANGCI_LINT_DIR ?= .
GOLANGCI_LINT ?= $(GOLANGCI_LINT_DIR)/golangci-lint$(EXE)
GOLANGCI_LINT_VERSION_RAW := $(strip $(shell [ -f "$(GOLANGCI_LINT_VERSION_FILE)" ] && tr -d '\r' < "$(GOLANGCI_LINT_VERSION_FILE)"))
GOLANGCI_LINT_VERSION := $(if $(GOLANGCI_LINT_VERSION_RAW),v$(patsubst V%,%,$(patsubst v%,%,$(GOLANGCI_LINT_VERSION_RAW))),)
LINT_CONFIG := .golangci.yaml
# Shared local build identity (evaluated only for buildinfo/build-cli/install).
# BUILD_VERSION is the exact tag on HEAD, else the current branch, else "dev"
# (detached HEAD without a tag or a non-git source tree). COMMIT_HASH is the
# 7-char short SHA with "-dirty" when the worktree differs (matching Go's
# vcs.modified), or "unknown" outside git. Non-empty overrides via env or Make
# arguments (e.g. `BUILD_VERSION=v1.2.3 make build-cli` or
# `make build-cli BUILD_VERSION=v1.2.3`) win verbatim; empty/blank overrides
# fall back so printed buildinfo always matches the binary.
ifneq ($(filter buildinfo build-cli install,$(MAKECMDGOALS)),)
CURRENT_BRANCH := $(shell git rev-parse --abbrev-ref HEAD 2>/dev/null)
ifeq ($(strip $(BUILD_VERSION)),)
override BUILD_VERSION := $(or $(shell git describe --tags --exact-match 2>/dev/null),$(filter-out HEAD,$(CURRENT_BRANCH)),dev)
endif
ifeq ($(strip $(COMMIT_HASH)),)
override COMMIT_HASH := $(shell rev=$$(git rev-parse --short=7 HEAD 2>/dev/null) || { echo unknown; exit 0; }; \
	if [ -n "$$(git status --porcelain 2>/dev/null)" ]; then rev="$$rev-dirty"; fi; \
	printf '%s\n' "$$rev")
endif
ifeq ($(strip $(BUILD_TIME)),)
override BUILD_TIME := $(shell date "+%Y-%m-%d %H:%M:%S%z")
endif
LDFLAGS := -X 'main.Version=$(BUILD_VERSION)' -X 'main.Commit=$(COMMIT_HASH)' -X 'main.BuildTime=$(BUILD_TIME)' -s -w
endif
BUILD_DIR ?= dist/bin
MIN_COVERAGE ?= 85.0
# examples/ is a runnable demo program that needs a live LibreOffice instance,
# so it is excluded from the coverage metric.
COVER_PKGS := $(filter-out %/examples,$(shell $(GO) list ./...))
.DEFAULT_GOAL := help

.PHONY: help
help: ## 显示可用命令
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}'

.PHONY: build
build: ## 纯 Go 构建（CGO_ENABLED=0）
	CGO_ENABLED=0 $(GO) build ./...

.PHONY: test
test: ## 运行单元测试与竞态检测（无需 LibreOffice）
	$(GO) test -race ./...

.PHONY: cover
cover: ## 生成覆盖率报告 coverage.out（不含 examples 演示程序）
	$(GO) test -coverprofile=coverage.out $(COVER_PKGS)
	$(GO) tool cover -func=coverage.out | tail -1

.PHONY: cover-check
cover-check: ## 校验语句覆盖率不低于阈值（不含 examples 演示程序）
	@set -eu; \
	tmp="$${TMPDIR:-/tmp}"; \
	profile=$$(mktemp "$${tmp%/}/go-libreoffice-convert-cover.XXXXXX"); \
	trap 'rm -f "$$profile"' EXIT; \
	$(GO) test -coverprofile="$$profile" $(COVER_PKGS); \
	summary=$$($(GO) tool cover -func="$$profile" | tail -n 1); \
	printf '%s\n' "$$summary"; \
	pct=$$(printf '%s\n' "$$summary" | awk '{gsub(/%/, "", $$NF); print $$NF}'); \
	if awk -v pct="$$pct" -v min="$(MIN_COVERAGE)" 'BEGIN { exit !(pct ~ /^[0-9]+(\.[0-9]+)?$$/ && min ~ /^[0-9]+(\.[0-9]+)?$$/ && pct + 0 >= min + 0) }'; then \
		printf 'PASS: coverage %s%% >= %s%%\n' "$$pct" "$(MIN_COVERAGE)"; \
	else \
		printf 'FAIL: coverage %s%% is below minimum %s%%\n' "$$pct" "$(MIN_COVERAGE)" >&2; \
		exit 1; \
	fi

.PHONY: lint-install
lint-install: ## 安装 .golangci-version 指定版本到 GOLANGCI_LINT_DIR（默认当前目录）
	@if [ -z "$(GOLANGCI_LINT_VERSION)" ]; then \
		echo "missing or empty $(GOLANGCI_LINT_VERSION_FILE)" >&2; \
		exit 1; \
	fi; \
	if $(MAKE) --no-print-directory lint-check >/dev/null 2>&1; then \
		echo "golangci-lint $(GOLANGCI_LINT_VERSION) already installed at $(GOLANGCI_LINT)"; \
		exit 0; \
	fi; \
	mkdir -p "$(GOLANGCI_LINT_DIR)"; \
	tmp=$$(mktemp) || exit 1; \
	trap 'rm -f "$$tmp"' EXIT; \
	curl -sSfL https://golangci-lint.run/install.sh -o "$$tmp" && \
	sh "$$tmp" -b "$(GOLANGCI_LINT_DIR)" "$(GOLANGCI_LINT_VERSION)" && \
	$(MAKE) --no-print-directory lint-check

.PHONY: lint-version
lint-version: ## 查看当前本地 golangci-lint 版本
	@bin="$(GOLANGCI_LINT)"; \
	case "$$bin" in \
		*/*) ;; \
		*) bin=$$(command -v "$$bin" 2>/dev/null) ;; \
	esac; \
	if [ -z "$$bin" ] || [ ! -f "$$bin" ] || [ ! -x "$$bin" ]; then \
		echo "golangci-lint not found: $(GOLANGCI_LINT)" >&2; \
		echo "run 'make lint-install' to install $(GOLANGCI_LINT_VERSION)" >&2; \
		exit 1; \
	fi; \
	"$$bin" --version

.PHONY: lint-check
lint-check: ## 校验本地 golangci-lint 与 .golangci-version 是否一致
	@if [ -z "$(GOLANGCI_LINT_VERSION)" ]; then \
		echo "missing or empty $(GOLANGCI_LINT_VERSION_FILE)" >&2; \
		exit 1; \
	fi; \
	bin="$(GOLANGCI_LINT)"; \
	case "$$bin" in \
		*/*) ;; \
		*) bin=$$(command -v "$$bin" 2>/dev/null) ;; \
	esac; \
	if [ -z "$$bin" ] || [ ! -f "$$bin" ] || [ ! -x "$$bin" ]; then \
		echo "golangci-lint not found: $(GOLANGCI_LINT)" >&2; \
		echo "run 'make lint-install' to install $(GOLANGCI_LINT_VERSION)" >&2; \
		exit 1; \
	fi; \
	actual=$$("$$bin" version --short 2>/dev/null || "$$bin" --version 2>/dev/null | awk '{print $$4}'); \
	actual=$$(printf '%s\n' "$$actual" | head -n 1 | tr -d '\r' | sed 's/^[[:space:]]*//;s/[[:space:]]*$$//'); \
	if [ -z "$$actual" ]; then \
		echo "failed to detect golangci-lint version from $$bin" >&2; \
		exit 1; \
	fi; \
	case "$$actual" in \
		[0-9]*) actual="v$$actual" ;; \
		V[0-9]*) actual="v$${actual#V}" ;; \
	esac; \
	if [ "$$actual" != "$(GOLANGCI_LINT_VERSION)" ]; then \
		echo "golangci-lint version mismatch" >&2; \
		echo "expected: $(GOLANGCI_LINT_VERSION)" >&2; \
		echo "actual:   $$actual" >&2; \
		echo "run 'make lint-install' to install $(GOLANGCI_LINT_VERSION)" >&2; \
		exit 1; \
	fi

.PHONY: lint-config
lint-config: lint-check ## 校验 golangci-lint 配置
	"$(GOLANGCI_LINT)" config verify --config $(LINT_CONFIG)

.PHONY: lint
lint: lint-check ## 代码质量检查，不修改代码（含测试文件）
	"$(GOLANGCI_LINT)" run --config $(LINT_CONFIG) ./...

.PHONY: lintfix
lintfix: lint-check ## 代码质量检查 + 自动修复问题代码
	"$(GOLANGCI_LINT)" run --config $(LINT_CONFIG) --fix ./...

.PHONY: fmt
fmt: lint-check ## 按配置格式化代码
	"$(GOLANGCI_LINT)" fmt --config $(LINT_CONFIG)

.PHONY: buildinfo
buildinfo: ## 打印当前版本、分支、提交哈希和构建时间
	@echo "Current Version: $(BUILD_VERSION)"
	@echo "Current Branch: $(or $(CURRENT_BRANCH),unknown)"
	@echo "Current Commit Hash: $(COMMIT_HASH)"
	@echo "Current Build Time: $(BUILD_TIME)"

.PHONY: build-cli
build-cli: buildinfo ## 构建带版本信息的 CLI 到 BUILD_DIR/loctl（默认 dist/bin/loctl）
	mkdir -p "$(BUILD_DIR)"
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o "$(BUILD_DIR)/loctl$(EXE)" ./cmd/loctl

.PHONY: install
install: buildinfo ## 安装 loctl 到 GOBIN / GOPATH/bin（与 build-cli 共享版本信息）
	CGO_ENABLED=0 $(GO) install -trimpath -ldflags "$(LDFLAGS)" ./cmd/loctl

.PHONY: cross
cross: ## 六平台 CGO_ENABLED=0 交叉编译
	@set -eu; \
	for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do \
		os=$${target%/*}; \
		arch=$${target#*/}; \
		printf 'build %s/%s\n' "$$os" "$$arch"; \
		CGO_ENABLED=0 GOOS="$$os" GOARCH="$$arch" $(GO) build ./...; \
	done

.PHONY: release-check
release-check: ## 校验 GoReleaser 配置
	$(GORELEASER) check

.PHONY: release-snapshot
release-snapshot: ## 本地生成快照归档（不发布）
	$(GORELEASER) release --snapshot --skip=publish --clean

.PHONY: check
check: lint-config build test cover-check lint ## 提交前完整检查

.PHONY: clean
clean: ## 清理构建与覆盖率产物（含 dist/）
	$(GO) clean
	rm -f coverage.out
	rm -rf dist
