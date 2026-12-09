.PHONY: all build run clean test lint fmt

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
	@echo "本地开发依赖：README「快速开始（源码开发）」"
	@echo "只起 PG/Redis: docker compose -f docker-compose.integration.yml up -d postgres redis"
	@echo "  PostgreSQL: postgresql://chiron:chiron@127.0.0.1:15432/chiron"
	@echo "  Redis:      127.0.0.1:16379"

dev-up-scale:
	@echo "本版本只支持 Windows 单机桌面部署；多副本验证见 scripts/integration。"

dev-down:
	docker compose -f docker-compose.integration.yml down

hooks:
	bash scripts/install-git-hooks.sh

docs-check:
	python scripts/check_doc_links.py
	python scripts/check_comment_refs.py
	python scripts/check_doc_line_refs.py
	python scripts/check_md_tables.py
	python scripts/check_source_encoding.py

check-go:
	go build -mod=mod ./...
	go vet -mod=mod ./...
	go test -mod=mod ./internal/... -count=1

check-licenses:
	python scripts/check_licenses.py

check-ci-gates:
	python scripts/check_ci_gates.py

check: check-ci-gates check-go docs-check
	@echo "check: OK（全量请用 make check-all）"

check-py:
	cd python-engine && python -m pytest -q && ruff check . && mypy app/

check-web:
	cd frontend-vue && npm run build && npm test

dep-audit:
	bash scripts/dep_audit.sh

dep-audit-sbom:
	bash scripts/dep_audit.sh --sbom .artifacts/sbom

smoke:
	bash scripts/ci-smoke.sh

smoke-fast:
	bash scripts/ci-smoke.sh --fast

release-ready:
	bash scripts/check-release-ready.sh

integration:
	bash scripts/integration/run.sh

integration-static:
	python scripts/integration/test_assets.py

verify-after-build:
	bash scripts/verify-after-build.sh

verify-after-build-json:
	bash scripts/verify-after-build.sh --json

check-all: check check-py check-web
	@echo "check-all: OK"

docker-build:
	@echo "未提供生产 Dockerfile：本版本只支持 Windows 桌面部署。"
	@echo "集成测试镜像见 docker-compose.integration.yml（scripts/integration）。"
	@exit 2

docker-run:
	docker compose up -d

.PHONY: all build run clean test lint fmt dev dev-up dev-up-scale dev-down hooks \
	docs-check check-go check check-py check-web check-all smoke smoke-fast \
	check-ci-gates check-licenses release-ready integration integration-static \
	integration integration-static verify-after-build verify-after-build-json \
	docker-build docker-run

