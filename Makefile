.PHONY: all build run clean test lint fmt dev dev-up dev-down hooks docs-check \
	check-go check check-web check-all dep-audit smoke release-ready docker-build docker-run

APP=chiron
BUILD_DIR=build
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")

all: fmt lint test build

build:
	mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 go build -mod=mod -ldflags="-s -w" -o $(BUILD_DIR)/$(APP) ./cmd/$(APP)
	@echo "build: $(BUILD_DIR)/$(APP)"

run:
	go run -mod=mod ./cmd/$(APP)

test:
	go test -mod=mod ./... -v -count=1 -timeout=30s

lint:
	go vet -mod=mod ./...
	@test -f $(shell which golangci-lint 2>/dev/null) && golangci-lint run || echo "golangci-lint not installed, skipping"

fmt:
	go fmt -mod=mod ./...

clean:
	rm -rf $(BUILD_DIR)

dev:
	@echo "starting dev server..."
	@echo "  Ensure .env file exists with POSTGRES_DSN and REDIS_ADDR configured"
	@echo "  See .env.example for reference"
	$(MAKE) run

dev-up:
	@echo "本地依赖：使用完整安装包（内置 PG/Redis），或自备 PostgreSQL/Redis 并写 .env"
	@echo "  PostgreSQL: postgresql://chiron:chiron@127.0.0.1:15432/chiron"
	@echo "  Redis:      127.0.0.1:16379"

dev-down:
	@echo "无需清理：本地依赖不由 Makefile 启动"

hooks:
	bash scripts/install-git-hooks.sh

docs-check:
	go run ./cmd/chiron-check doclinks
	go run ./cmd/chiron-check encoding

check-go:
	go build -mod=mod ./...
	go vet -mod=mod ./...
	go test -mod=mod ./internal/... ./cmd/... -count=1

check: check-go docs-check
	go run ./cmd/chiron-check gofmt
	go run ./cmd/chiron-check pyrefs
	@echo "check: OK（全量请用 make check-all）"

check-web:
	cd frontend-vue && npm run build && npm test

dep-audit:
	bash scripts/dep_audit.sh

smoke:
	bash scripts/ci-smoke.sh

release-ready:
	bash scripts/check-release-ready.sh

check-all: check check-web
	@echo "check-all: OK"

docker-build:
	@echo "未提供生产 Dockerfile：本版本只支持 Windows 桌面部署。"
	@exit 2

docker-run:
	@echo "未提供 docker-compose：本地栈由安装包内的 PG/Redis 或自备服务提供。"
	@exit 2
