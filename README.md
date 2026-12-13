# Chiron Desktop

**Windows 桌面 AI 工作台：纯 Go 运行时，本地优先，开箱即用。**

<p align="center">
  <img src="assets/appicon/appicon-256.png" alt="Chiron 应用图标" width="128" height="128">
</p>

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26.12-00ADD8.svg)](go.mod)
[![Wails](https://img.shields.io/badge/Wails-v3-DF0000.svg)](https://wails.io)
[![PRs Welcome](https://img.shields.io/badge/PRs-welcome-brightgreen.svg)](docs/contributing.md)

Chiron 把 AI 编码代理做成了一个本地应用：Wails v3 桌面壳 + Vue 3 前端 +
**纯 Go 网关与代理循环**，内置 PostgreSQL 与 Redis，数据不出本机。

## 特性

- **纯 Go 运行时**：不再依赖 Python 引擎；安装包只带 `migrations / pg / redis / zcode-plugins`。
- **本地优先**：会话、记忆、知识库、媒体都落在本机 PostgreSQL，Redis 负责队列与事件。
- **Go 代理循环**：运行注册表、审批、上下文压缩、检查点、目标续跑、子代理委派。
- **安全边界**：SSRF 校验、沙箱环境白名单、破坏性工具审批、检查点受保护路径、
  本地 PG 仅监听 loopback。
- **可观测**：`/metrics`（请求、LLM、工具、SSE、进程指标）与 `/v1/admin/metrics/catalogue`。
- **Windows 安装包**：NSIS 打包，内置 PG/Redis，无需预装数据库。
- **自绘桌面壳**：Wails v3 无边框窗口 + 应用内菜单栏（文件/编辑/视图/帮助、窗口控制、
  键盘可达、RTL 镜像）；`CHIRON_NATIVE_TITLEBAR=1` 可退回系统标题栏。

## 品牌与图标

图标直接取自仓库里的品牌资源 [assets/chiron-logo-detail.svg](assets/chiron-logo-detail.svg)
（赤陶 `#d97757` + 米白 `#f5f4f1` 的线描半人马 + 手写体 `chiron` 字标），按尺寸分两档，
不是两套 logo：

| 尺寸 | 图形 | 原因 |
|---|---|---|
| ≥ 64 px | 赤陶圆角底 + 米白**手写字标** | 线描半人马在 64 px 以下必然糊成一团；字标是品牌最强的资产 |
| < 64 px | 赤陶圆角底 + 米白**粗体 C** | 16~48 px 只剩 2~3 个"面"能被辨认；裁出来的手写 `c` 会被读成 `cl` |

两档共用同一块赤陶底与同一份墨色，所以在任务栏、开始菜单、资源管理器大图标之间切换时
看起来仍是一套图标。

产物与接线：

| 文件 | 用途 |
|---|---|
| `assets/appicon/appicon.png`（1024） | 运行时窗口/任务栏图标（`application.Options.Icon`，`go:embed`） |
| `assets/appicon/appicon.ico`（256→16 多尺寸） | exe 资源（`wails3 generate syso`）与 NSIS 安装包 `Icon`/`MUI_ICON` |
| `assets/appicon/appicon-{512,256,128,64,48,32}.png` | 前端菜单栏图标、文档与商店物料 |
| `frontend-vue/src/assets/app-icon.png` | 自绘菜单栏左上角的应用图标 |

重新生成：图形源在 `assets/appicon/appicon.png`（1024 母版），换图后跑

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/build-appicon.ps1
wails3 task generate:syso   # 只在 .ico 变化时需要，build/package 会作为依赖自动跑
```

## 快速开始

### 使用安装包

从 [Releases](https://github.com/JulyZ0/chiron-desktop/releases) 下载最新的
Windows 安装包，运行后按向导完成初始化。

### 从源码构建

需要 **Go 1.26.12**（见 `go.mod`）、**Node 26**、**pnpm 12** 与 `wails3`：

```powershell
# 前端
cd frontend-vue
pnpm install --frozen-lockfile
pnpm run build
cd ..

# 桌面壳（wails3 内嵌 go-task，不需要另装 task）
wails3 task build:release
```

安装包需要 PG/Redis 的 Windows 二进制（不进仓库）：

```powershell
$env:CHIRON_PG_PACK_DIR = '<pginstall 目录>'
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1
```

安装包始终是纯 Go 载荷；`-GoOnly` 保留为兼容开关，只影响打包自检。

## 验证

```powershell
go build ./... ; go vet ./...
go test ./internal/... ./cmd/... -count=1
go run ./cmd/chiron-check gofmt          # 按 git blob 校验，避开 CRLF 假红灯
go run ./cmd/chiron-check encoding
go run ./cmd/chiron-check doclinks
```

> 不要直接用 `gofmt -l internal cmd`：Windows 工作区是 CRLF，会全部误报。

## 关键开关

| 环境变量 | 作用 |
|---|---|
| `CHIRON_ALLOW_NO_ENGINE=1` | 允许无引擎启动（纯 Go 模式）；引擎代理路径回 `503 engine_not_configured` |
| `CHIRON_GO_AGENT_LOOP=1/0` | 显式覆盖代理循环开关（缺省已开启） |
| `CHIRON_NATIVE_TITLEBAR=1` | 退回系统标题栏（自绘无边框窗口出问题时的逃生阀） |
| `CHIRON_SQL_BOOTSTRAP=0` | 关闭 Go 侧自动建库（缺省开启） |
| `CHIRON_ALLOW_PY_LAUNCHER=0` | 禁止回退 Python 引导器（缺省允许，回退会打 WARN） |
| `CHIRON_ALLOW_SCHEMA_DRIFT` | 诊断用：schema 不匹配时仍启动 |

## Scoop 应用的已知限制

内置 Scoop 把应用装在 `<dataDir>\scoop`：运行时只读共享、包按 workspace 隔离，但以下边界无法消除：

1. 安装脚本（`installer.script`）在本机以当前用户权限执行，来源限于白名单 bucket 的固定 commit。
   我们提供 manifest 预览、显式确认与审计；执行档位按事实上报：低完整性可用时是
   `low_il（已隔离）`，不可用时降级并给出原因（`/v1/system/scoop/status` 的 `execution`
   字段与管理页状态条）。要拿到 `low_il` 需要进程具备 `SeIncreaseQuotaPrivilege`
   （以管理员身份启动）且 Scoop 目录可写。
2. 写注册表或注册 Windows 服务的应用不支持“仅影子模式可见”。
3. GUI 应用不受 PATH 隔离影响，按用户全局安装对待。
4. `persist\<app>` 是所有 workspace 共享的目录；安装后发现已有数据会显式告警，需要隔离的应用应改用项目内配置或环境变量注入。
5. 离线安装需预置 `SCOOP_CACHE` 或配置内网 bucket 镜像；版本可复现依赖 bucket commit pin。

## 架构一览

```
chiron-desktop.exe（Wails v3 单进程）
├── WebView（go:embed 的 Vue 前端）+ 自绘菜单栏
├── 本地栈：PostgreSQL + Redis（Go 直接拉起，端口动态分配）
└── HTTP 网关（进程内，同时提供 SPA 深链回退）
    ├── Go 代理循环 → LLM（provider/key 来自「后台-服务商管理」） → 工具执行 / 审批 / 检查点
    ├── 建库：migrations/sql/*.sql（Go 执行）
    └── 已删除的 Python 引擎路径统一回结构化错误，不再静默转圈
```

包依赖方向与一次对话的完整路径见 [docs/architecture.md](docs/architecture.md)。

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

文档站本地预览：`cd docs && pnpm install && pnpm docs:dev`（构建用 `pnpm docs:build`）。

## 贡献

欢迎 Issue 与 PR。动手前请读 [docs/contributing.md](docs/contributing.md)；
安全漏洞请按 [SECURITY.md](SECURITY.md) 私下上报。

## 许可证

[MIT](LICENSE) © 2026 雅典娜
