# Copyright (c) 2026 chaunsin
# SPDX-License-Identifier: Apache-2.0

GO ?= go
GORELEASER ?= goreleaser
GOLANGCI_LINT_VERSION_FILE := .golangci-version
GOLANGCI_LINT_DIR ?= .
GOLANGCI_LINT_EXE := $(if $(filter Windows_NT,$(OS)),.exe,)
GOLANGCI_LINT ?= $(GOLANGCI_LINT_DIR)/golangci-lint$(GOLANGCI_LINT_EXE)
GOLANGCI_LINT_VERSION_RAW := $(strip $(shell [ -f "$(GOLANGCI_LINT_VERSION_FILE)" ] && tr -d '\r' < "$(GOLANGCI_LINT_VERSION_FILE)"))
GOLANGCI_LINT_VERSION := $(if $(GOLANGCI_LINT_VERSION_RAW),v$(patsubst V%,%,$(patsubst v%,%,$(GOLANGCI_LINT_VERSION_RAW))),)
LINT_CONFIG := .golangci.yaml
# VERSION is the ldflags-injected build identity and equals the git tag (with
# the "v" prefix), matching release.yml artifacts. VERSION=dev make build-cli
# keeps a development build.
VERSION ?= v1.0.0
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

.PHONY: build-cli
build-cli: ## 构建带版本/构建时间/commit hash 的 CLI 二进制
	mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 $(GO) build -trimpath \
		-ldflags "-s -w -X main.version=$(VERSION) -X main.buildTime=$$(date -u +%Y-%m-%dT%H:%M:%SZ) -X main.commitHash=$$(git rev-parse HEAD 2>/dev/null || echo unknown)" \
		-o $(BUILD_DIR)/loctl ./cmd/loctl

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
