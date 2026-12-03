# Chiron

<p align="center"><img src="assets/chiron-logo-detail.svg" width="180" alt="Chiron"></p>

[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![Python](https://img.shields.io/badge/Python-3.11+-3776AB?logo=python&logoColor=white)
![Vue](https://img.shields.io/badge/Vue-3-4FC08D?logo=vue.js&logoColor=white)
![Electron](https://img.shields.io/badge/Electron-desktop-47848F?logo=electron&logoColor=white)

**Chiron 是一个可私有化部署的 AI Agent 工作台。** 桌面端以 Windows 账户为身份，在本机拉起
完整的「网关 + 引擎 + 数据栈」；同一个后端也可以作为团队服务运行，成员用浏览器访问。

## 核心能力

- **深度 Agent 循环**：多轮规划与工具调用、运行中追加指令（steer）、预算/轮次/时长门禁、
  断流恢复、上下文压缩（含压缩后回读最近文件）。
- **子 Agent 协作**：模型自主委派，或用户在面板里直接「＋委派」；支持 nested run、并行、
  独立预算与只读回放，可停止、重试、追加指令。
- **工作区隔离**：每个 Git 项目可创建影子工作区，Agent 的改动先落在影子里，应用前真实项目
  不变；网络访问（默认 / 禁外网）与凭证可见性（标准 / 隔离）是项目默认 + 会话覆盖的独立属性。
- **后台任务**：长命令经 `run_in_background` 异步执行，`job_list` / `job_output` / `job_kill`
  查询与终止；聊天页顶栏的“后台任务”面板实时展示运行状态、输出预览与退出码。
- **工作台**：文件树与只读预览、改动列表与单文件 diff、提交历史与 diff、项目搜索、本回合改动、
  还原点回滚；diff 意见一键回发 Agent；Git 本地写闭环（暂存 / 提交 / 丢弃 / 分支切换）
  与受控 push/PR（凭据只传 id，支持 HTTPS Token / Basic / SSH）；多项目标签与现场恢复。
- **知识与记忆**：PageIndex 自托管或 Cloud；批量/文件夹导入、去重、页码深链；结构化记忆条目、
  冲突裁决、整理与摘要。
- **扩展**：技能、Agent Profile、MCP 插件、资源市场（安装前展示权限声明）。
- **IM 机器人**：飞书/Lark/钉钉/QQ/微信私聊；飞书扫码创建、`/bind` 绑定 owner；群聊 @ 门控
  与媒体能力按平台支持（缺口见 [开发计划](docs/plan.md)）。
- **团队与安全**：账号/邀请/角色、会话分享、会话地图、后台运维（用户/配额/审计/模型/服务商）；
  Provider 密钥信封加密 + 可插拔 KMS + 轮换、审计日志、`no_retention` 隐私模式、敏感操作审批。

## 范围与非目标

- 部署：Windows 桌面是唯一承诺形态；同一程序可作团队 Web（浏览器 + 本机反代）；
  容器/WSL/Kiri 真机编排不承诺。
- 单机无副本冗余：宕机即中断，保障靠备份/恢复演练，不做 HA。
- Git 只提供**人触发**的本地写（暂存/提交/丢弃/分支）与受控 push/PR；不提供
  `reset --hard`、rebase、merge、冲突解决或历史改写；无内嵌终端。
- 不做公有 SaaS 多租户、第三方代码的不可信执行市场。
- 发布只校验同一仓库清单的 SHA-512，未接入发布签名。

## 架构

```
Electron（Windows 桌面）
  ├─ Go 网关（唯一业务入口，默认 :8080）
  ├─ Python 引擎（FastAPI，Agent/工具/知识库/记忆，默认 :8000）
  ├─ PageIndex 服务（文档索引与检索，默认 :8100）
  └─ 本地数据栈（embedded PostgreSQL + bundled Redis）

团队模式：浏览器 ──TLS/反代──► Go 网关 ──► Python 引擎 + PostgreSQL + Redis
```

- **Go 网关**：认证、租户隔离、路由、SSE 事件、用量与配额、管理端 API。
- **Python 引擎**：Agent 循环、工具执行、子 Agent、知识库、记忆、队列消费者。
- **Vue 3 + Pinia + Ant Design Vue**：桌面与 Web 共用同一套前端。
- **PostgreSQL** 是权威存储；**Redis** 承担队列、限流、事件扇出与会话运行态。

## 快速开始（源码开发）

前置：Go 1.26、Python 3.11+、Node 22 + pnpm 10、PostgreSQL、Redis。

```bash
cp .env.example .env               # 至少设置 APP_SECRET（≥32 字符）
python scripts/init.py             # 交互式生成密钥、写 .env、自检依赖
python run.py setup                # 安装引擎/前端依赖
python -m alembic upgrade head     # 建库（迁移由发布流程执行，应用不自动迁移）
python run.py start                # 网关 + 引擎 + PageIndex（+ 可选 MCP Broker）

cd frontend-vue && pnpm install && pnpm dev   # http://localhost:5173
```

源码态首次注册的账号自动成为 owner；桌面安装包没有注册入口，身份绑定 Windows 账户
（见[本地模式契约](docs/desktop-local/contracts.md)）。

> 本机没有沙箱服务时需在 `.env` 设 `SANDBOX_BACKEND=local`：默认 `service` 且不可用会
> **拒绝启动**（这是有意的 fail-closed）。

## 部署

当前版本**只支持 Windows 桌面端部署**（Electron + 本机反向代理）：

```powershell
# 管理员 PowerShell：登录自启 + 崩溃重启
.\deploy\windows\install-autostart.ps1 -AppPath "$env:LOCALAPPDATA\Programs\Chiron\Chiron.exe"

# 停机一致性备份
.\deploy\windows\backup.ps1 -BackupDir D:\ChironBackups
```

- 团队 Web（域名/TLS/反代）、备份恢复、升级回滚、告警、故障速查、KMS 轮换：
  [运维手册](docs/ops-runbook.md)
- 升级前必须先跑 `alembic upgrade head`；schema 不匹配时网关拒绝启动。

## 目录结构

```
cmd/               网关与 CLI
internal/          Go 网关（api/auth/session/engine/storage/monitor…）
python-engine/     引擎（agent/queue/tools/knowledge/memory/subagent…）
frontend-vue/      Vue 3 前端 + Electron 主进程
desktop-local/     本地数据栈引导器（embedded PG + bundled Redis）
migrations/        Alembic 迁移（单一 head）
market/skills/     内置技能资产
pageindex-service/ 文档索引服务
sandbox-service/   独立执行沙箱服务
scripts/           初始化、集成测试、备份/恢复、依赖审计
deploy/            Windows 部署脚本、Prometheus 告警规则
```

## 测试与质量门禁

```bash
make check          # Go build/vet/test + 文档守卫
make check-all      # 再加 Python(pytest/ruff/mypy) 与前端(build/test)
make smoke          # 与 CI 同口径的冒烟（可加 --fast）
make integration    # 需要 docker：submit→usage→checkpoint→分享→知识库→隔离档
make integration-static
make dep-audit      # govulncheck / pip-audit / pnpm audit（缺工具记 SKIP）
```

前端另有 `pnpm run check:ui`：主题 token、z-index、动效、字号棘轮、i18n、a11y 静态契约、
transcript 单写者、RTL 逻辑属性。

## 文档

| 想知道 | 去哪 |
|---|---|
| **接下来的开发任务与验收判据** | [开发计划](docs/plan.md) |
| 本地模式契约（运行模式、preload、数据隔离、组件、推理代理） | [desktop-local/contracts.md](docs/desktop-local/contracts.md) |
| 开发环境、配置、常用命令、注释约定 | [CONTRIBUTING.md](CONTRIBUTING.md) |
| 团队 Web 部署 / 备份恢复 / 升级回滚 / 告警 / 故障处置 | [ops-runbook.md](docs/ops-runbook.md) |
| 安全漏洞报告流程与范围 | [SECURITY.md](SECURITY.md) |

前端主题 token、i18n/RTL 等约定以 `frontend-vue/src/style.css` 的分节注释、
`src/i18n/languages.ts` 与 `pnpm run check:ui` 的守卫为准（不再单独维护说明文档）。

## 致谢

设计思想或开源代码参考：

- deepseek-harness:super-agents — <https://www.bilibili.com/opus/1265361021143351318>
- 会话地图 — <https://github.com/liangmianya/dsh-synapse>

## 许可

MIT（见 [LICENSE](LICENSE)）。第三方组件许可清单见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
