# Chiron Desktop

Windows 桌面 AI 工作台：Wails v3 壳 + 内嵌前端 + **纯 Go 运行时**（内置 PostgreSQL 与 Redis）。

## 现状（一句话）

`python-engine` 已删除，代理循环、工具、检查点、知识库、市场抓取全部由 Go 实现；
安装包不含任何 Python 运行时。详见 [docs/plans.md](docs/plans.md)。

## 构建

需要 Go 1.26.6（见 `go.mod`）、Node ≥ 22、pnpm。

```powershell
# 前端
cd frontend-vue; pnpm install --frozen-lockfile; pnpm run build; cd ..

# 桌面壳（wails3 内嵌 go-task，不需要另装 task）
wails3 task build:release
```

安装包（需要 PG/Redis 的 Windows 二进制，不进仓库）：

```powershell
$env:CHIRON_PG_PACK_DIR = '<pginstall 目录>'
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1
```

不含任何 Python 侧目录的验证包：追加 `-GoOnly`。

## 验证

```powershell
go build ./... ; go vet ./...
go test ./internal/... ./cmd/... -count=1
python scripts/check_gofmt.py          # 按 git blob 校验，避开 CRLF 假红灯
python scripts/check_text_encoding.py
python scripts/check_doc_links.py
```

> 直接 `gofmt -l internal cmd` 在 Windows 上会把每个 `.go` 都报成未格式化——
> 工作区是 CRLF（autocrlf），而 gofmt 期望 LF。用上面的脚本判断真实格式问题。

## 关键开关

| 环境变量 | 作用 |
|---|---|
| `CHIRON_ALLOW_NO_ENGINE=1` | 允许无引擎启动（纯 Go 模式）；引擎相关的代理路径回 `503 engine_not_configured` |
| `CHIRON_GO_AGENT_LOOP=1/0` | 显式覆盖代理循环开关（缺省已开启） |
| `CHIRON_SQL_BOOTSTRAP=0` | 关闭 Go 侧自动建库（缺省开启） |
| `CHIRON_ALLOW_PY_LAUNCHER=0` | 禁止回退 Python 引导器（缺省允许，回退会打 WARN） |
| `CHIRON_ALLOW_SCHEMA_DRIFT` | 诊断用：schema 不匹配时仍启动 |

## 文档

| 文件 | 内容 |
|---|---|
| [docs/architecture.md](docs/architecture.md) | 进程模型、包依赖方向、一次对话的路径、本地栈与建库、检查点 |
| [docs/development.md](docs/development.md) | 环境准备、常用命令、提交前检查、测试要点 |
| [docs/configuration.md](docs/configuration.md) | 环境变量（分组 + 完整清单怎么枚举） |
| [docs/troubleshooting.md](docs/troubleshooting.md) | 现象 → 原因 → 处理 |
| [docs/release.md](docs/release.md) | 版本号、发布步骤、产物构成、回滚、发布限制 |
| [docs/ci.md](docs/ci.md) | CI/CD 流水线、本地等价命令、已知约束 |
| [docs/contributing.md](docs/contributing.md) | 分支与提交、代码约定、文档约定、已知坑 |
| [docs/plans.md](docs/plans.md) | **当前规划**：影子模式配套运行时（按需下载 / Python-UV 多环境 / Node / JDK） |
| [CHANGELOG.md](CHANGELOG.md) | 变更日志 |
| [SECURITY.md](SECURITY.md) | 漏洞上报与安全边界 |

## 发布

打 `v*` tag 会触发 [release.yml](.github/workflows/release.yml)：跑质量门禁、
构建 `chiron-desktop.exe`、创建 GitHub Release 并上传资产。

安装包不在 CI 里产出（需要不进仓库的 PG/Redis 二进制），构建方式见
[docs/release.md](docs/release.md)。
