# Chiron Desktop

<p align="center"><img src="assets/appicon/appicon-256.png" alt="Chiron 应用图标" width="128" height="128"></p>

[![CI](https://github.com/JulyZ0/chiron-desktop/actions/workflows/ci.yml/badge.svg)](https://github.com/JulyZ0/chiron-desktop/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/JulyZ0/chiron-desktop?style=flat-square)](https://github.com/JulyZ0/chiron-desktop/releases)
[![Downloads](https://img.shields.io/github/downloads/JulyZ0/chiron-desktop/total?style=flat-square)](https://github.com/JulyZ0/chiron-desktop/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26.12-00ADD8.svg)](go.mod)
[![Wails](https://img.shields.io/badge/Wails-v3-DF0000.svg)](https://wails.io)

**让 AI Agent 在你电脑上干活 —— 但每一步都要你点头。**

Windows 本地优先的 AI 工作台：沙箱执行、审批、检查点，数据不出本机；纯 Go 单进程，安装包内置 PostgreSQL / Redis，不需要另装 Python、Node 或数据库。

[中文](README.md) · [English](README.en.md)

<!-- 首发前必须录好 demo.gif（分镜与录制要求见 .github/demo-shotlist.md），否则此处会显示破图。 -->
<p align="center"><img src="docs/assets/demo.gif" alt="Chiron 桌面端演示：Agent 规划任务 → 危险动作弹审批 → 沙箱内执行 → 写入结果并生成检查点" width="880"></p>

## 它解决什么

- **Agent 真的能操作你的电脑**（读文件、跑命令、改代码），但默认受限权限 + 受保护路径，碰不到系统目录。
- **危险动作必须先审批**：弹窗给出完整命令与影响面，可以逐次放行或拒绝，全部留审计。
- **数据只在本机**：内置 PostgreSQL/Redis，本地栈、不要账号、不上云；密钥只存在你自己的库里。
- **纯 Go 单进程**：沙箱、网关、代理循环、建库全在同一个 exe 里，Wails v3 自绘壳。
## 快速开始

### 用安装包（推荐）

1. 从 [Releases](https://github.com/JulyZ0/chiron-desktop/releases) 下载 `Chiron-Desktop-Setup-<版本>.exe`；
2. 按向导初始化（内置 PostgreSQL / Redis，无需预装）；
3. 在「后台 - 服务商管理」填任意 OpenAI 兼容的 API Key，即可开始对话。

界面支持 **简体中文 / English / العربية**。

### 从源码构建

需要 **Go 1.26.12**（见 `go.mod`）、**Node 26**、**pnpm 12**、`wails3`：

```powershell
# 前端
cd frontend-vue
pnpm install --frozen-lockfile
pnpm run build
cd ..

# 桌面壳（wails3 内嵌 go-task，不需要另装 task）
wails3 task build:release
```

安装包要 PG/Redis 的 Windows 二进制（不进仓库）；`-GoOnly` 只影响打包自检：

```powershell
$env:CHIRON_PG_PACK_DIR = '<pginstall 目录>'
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1
```

## 验证

```powershell
go build ./... ; go vet ./...
go test ./internal/... ./cmd/... -count=1
go run ./cmd/chiron-check gofmt          # 按 git blob 校验，避开 CRLF 假红灯
go run ./cmd/chiron-check encoding
go run ./cmd/chiron-check doclinks
```

> 别用 `gofmt -l internal cmd`：Windows 工作区是 CRLF，会全部误报。

## 特性

纯 Go 运行时、本地优先（数据存本机 PostgreSQL，Redis 管队列与事件）、Go 代理循环（注册表、审批、压缩、检查点、目标续跑、子代理）、安全边界（SSRF、沙箱白名单、审批、受保护路径、PG 仅 loopback）、可观测（`/metrics`、`/v1/admin/metrics/catalogue`）、NSIS 安装包内置 PG/Redis、Wails v3 自绘壳（`CHIRON_NATIVE_TITLEBAR=1` 退回系统标题栏）。详见 [docs/architecture.md](docs/architecture.md)。

## 关键开关

| 环境变量 | 作用 |
|---|---|
| `CHIRON_ALLOW_NO_ENGINE=1` | 无引擎启动（纯 Go 模式）；引擎代理路径回 `503 engine_not_configured` |
| `CHIRON_GO_AGENT_LOOP=1/0` | 覆盖代理循环开关（缺省开启） |
| `CHIRON_NATIVE_TITLEBAR=1` | 退回系统标题栏（自绘窗口异常时的逃生阀） |
| `CHIRON_SQL_BOOTSTRAP=0` | 关闭 Go 侧自动建库（缺省开启） |
| `CHIRON_ALLOW_PY_LAUNCHER=0` | 禁止回退 Python 引导器（缺省允许，回退打 WARN） |
| `CHIRON_ALLOW_SCHEMA_DRIFT` | 诊断用：schema 不匹配时仍启动 |

## Scoop 应用的已知限制

内置 Scoop 装在 `<dataDir>\scoop`（运行时只读共享、包按 workspace 隔离）：

1. 安装脚本（`installer.script`）以当前用户权限执行，来源限于白名单 bucket 的固定 commit，配 manifest 预览、确认与审计。执行档位按事实上报：可用则 `low_il（已隔离）`，否则降级给原因（`/v1/system/scoop/status` 的 `execution` 字段与管理页状态条）；拿 `low_il` 需 `SeIncreaseQuotaPrivilege`（管理员启动）且 Scoop 目录可写。
2. 写注册表或注册服务的应用不支持"仅影子模式可见"；GUI 应用不受 PATH 隔离影响。
3. `persist\<app>` 是 workspace 共享目录，安装后发现已有数据会告警，需隔离的应用改用项目内配置或环境变量；离线安装需 `SCOOP_CACHE` 或内网 bucket 镜像，版本复现依赖 bucket commit pin。

## 架构一览

```
chiron-desktop.exe（Wails v3 单进程）
├── WebView（go:embed 的 Vue 前端）+ 自绘菜单栏
├── 本地栈：PostgreSQL + Redis（Go 直接拉起，端口动态分配）
└── HTTP 网关（进程内，同时提供 SPA 深链回退）
    ├── Go 代理循环 → LLM（provider/key 来自「后台-服务商管理」） → 工具执行 / 审批 / 检查点
    ├── 建库：migrations/sql/*.sql（Go 执行）
    └── 已删除的 Python 引擎路径统一回结构化错误
```

## 文档

| 文件 | 内容 |
|---|---|
| [docs/architecture.md](docs/architecture.md) | 进程模型、包依赖、对话路径、本地栈、检查点 |
| [docs/development.md](docs/development.md) | 环境准备、常用命令、提交前检查 |
| [docs/configuration.md](docs/configuration.md) | 环境变量 |
| [docs/troubleshooting.md](docs/troubleshooting.md) | 现象 → 原因 → 处理 |
| [docs/roadmap.md](docs/roadmap.md) | 产品方向与代码库优化路线 |
| [docs/performance.md](docs/performance.md) | 关键路径基准与回归门禁 |
| [docs/platform-support.md](docs/platform-support.md) | 跨平台现状、四块工作与建议顺序 |
| [docs/plugin-ecosystem.md](docs/plugin-ecosystem.md) | 插件/命令/技能的现状与边界 |
| [docs/release.md](docs/release.md) | 版本号、发布步骤、产物构成 |
| [docs/ci.md](docs/ci.md) | CI 流水线与本地等价命令 |
| [docs/contributing.md](docs/contributing.md) | 分支、提交、代码约定 |
| [CHANGELOG.md](CHANGELOG.md) | 变更日志 |
| [SECURITY.md](SECURITY.md) | 漏洞上报与安全边界 |

文档站预览：`cd docs && pnpm install && pnpm docs:dev`（构建用 `pnpm docs:build`）。

## 贡献

欢迎 Issue 与 PR。动手前读 [docs/contributing.md](docs/contributing.md)；安全漏洞按 [SECURITY.md](SECURITY.md) 私下上报。

## 许可证

[MIT](LICENSE) © 2026 雅典娜
