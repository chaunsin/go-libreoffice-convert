# Copyright (c) 2026 chaunsin
# SPDX-License-Identifier: Apache-2.0

GO ?= go
GOLANGCI_LINT ?= golangci-lint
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
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'

.PHONY: build
build: ## 纯 Go 构建（CGO_ENABLED=0）
	CGO_ENABLED=0 $(GO) build ./...

.PHONY: vet
vet: ## go vet 静态检查
	$(GO) vet ./...

.PHONY: test
test: ## 运行单元测试（无需 LibreOffice）
	$(GO) test ./...

.PHONY: race
race: ## 竞态检测（需要启用 cgo 的工具链）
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

.PHONY: lint-config
lint-config: ## 校验 golangci-lint 配置
	$(GOLANGCI_LINT) config verify --config $(LINT_CONFIG)

.PHONY: lint
lint: ## 代码质量检查，不修改代码（含测试文件）
	$(GOLANGCI_LINT) run --config $(LINT_CONFIG) ./...

.PHONY: lintfix
lintfix: ## 代码质量检查 + 自动修复问题代码
	$(GOLANGCI_LINT) run --config $(LINT_CONFIG) --fix ./...

.PHONY: fmt
fmt: ## 按配置格式化代码
	$(GOLANGCI_LINT) fmt --config $(LINT_CONFIG)

.PHONY: build-cli
build-cli: ## 构建带版本/构建时间/commit hash 的 CLI 二进制
	mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 $(GO) build -trimpath \
		-ldflags "-s -w -X main.version=$(VERSION) -X main.buildTime=$$(date -u +%Y-%m-%dT%H:%M:%SZ) -X main.commitHash=$$(git rev-parse HEAD 2>/dev/null || echo unknown)" \
		-o $(BUILD_DIR)/lo-convert ./cmd/lo-convert

.PHONY: cross
cross: ## 六平台 CGO_ENABLED=0 交叉编译
	@set -eu; \
	for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do \
		os=$${target%/*}; \
		arch=$${target#*/}; \
		printf 'build %s/%s\n' "$$os" "$$arch"; \
		CGO_ENABLED=0 GOOS="$$os" GOARCH="$$arch" $(GO) build ./...; \
	done

.PHONY: check
check: lint-config build vet test race cover-check lint ## 提交前完整检查

.PHONY: clean
clean: ## 清理构建与覆盖率产物
	$(GO) clean
	rm -f coverage.out
