# Copyright (c) 2026 chaunsin
# SPDX-License-Identifier: Apache-2.0

GO ?= go
GOLANGCI_LINT ?= golangci-lint
LINT_CONFIG := .golangci.yaml
VERSION ?= dev
BUILD_DIR ?= dist/bin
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

.PHONY: purego
purego: ## 纯 Go 静态校验（无 cgo / 零依赖 / 不启动 LO）
	sh scripts/check-purego.sh --check-only

.PHONY: cross
cross: ## 纯 Go 全量：六平台 CGO_ENABLED=0 交叉编译 + 静态校验
	sh scripts/check-purego.sh

.PHONY: check
check: lint-config build vet test race lint ## 提交前完整检查

.PHONY: clean
clean: ## 清理构建与覆盖率产物
	$(GO) clean
	rm -f coverage.out