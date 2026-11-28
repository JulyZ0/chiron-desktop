# PRD：Chiron

> 产品范围、能力、决策与剩余工作的唯一入口。运行/部署细节见
> [ops-runbook.md](ops-runbook.md) 与 [team-domain-deployment.md](team-domain-deployment.md)。

## 1. 定位

可私有化部署的 **AI Agent 工作台**，面向在真实代码库里长期使用 Agent 的个人与团队：
开发者可审阅/干预/回滚；管理员统一模型、密钥、配额与审计；敏感组织可全部留在自有主机。

**不做**：通用聊天机器人、公有 SaaS 多租户平台、第三方代码的不可信执行市场。

## 2. 形态与硬边界

| 形态 | 说明 |
|---|---|
| Windows 桌面（唯一部署形态） | Electron 壳 + Go 网关 + Python 引擎 + embedded PG/Redis |
| 团队 Web | 同一程序作为服务端，Caddy/Nginx 终止 TLS，成员浏览器登录 |
| 远程模式 | 桌面只保留界面，`/v1` 发往自托管服务端 |

- 单机无副本冗余：宕机即中断，保障靠备份/恢复演练，不做 HA。
- 无内嵌终端。可做**人触发**的 Git 本地写（N5）与受控 push（N8：仅当前分支、无 force/tag/delete）；
  始终不提供 `reset --hard`、rebase、merge、冲突解决与历史改写。
- Linux 容器/WSL 编排不承诺；Kiri container 代码具备、真机未验。
- 发布签名未接入（只校验发布清单 SHA-512）。

## 3. 已交付

- **Agent**：多轮循环、工具批处理、五轴预算、取消/断流恢复、压缩回读；steer；子 Agent
  委派/并行/看板；主/子 Agent 统一审批票据；验证闭环 N6/N6.1（失败/未验证自动补一轮）。
- **工作台**：文件树/预览、改动与 diff、提交历史、内容搜索、还原点回滚；N2 审阅意见
  一键送 Agent 并自动重拉 diff；N5 暂存/提交/丢弃/分支；N7 多项目标签与现场恢复；
  N8 Git 交付（凭据管理器、当前分支 push、prepare/create PR）。
- **知识与记忆**：PageIndex 自托管/Cloud、批量导入、去重、页码深链；条目管理、
  冲突待裁决、整理摘要、保存为记忆；删除为软删（立即停召回）+ 可验证物理清除。
- **扩展与团队**：技能/Agent/MCP/市场（安装前权限清单）；账号/邀请/角色、分享、
  会话地图、后台（用户/模型/配额/审计/监控）。
- **安全**：执行隔离 fail-closed；分享密码失败短锁；Provider 密钥信封加密 + KMS 轮换；
  `no_retention`；审计、敏感操作审批、日费用熔断。

## 4. 非功能基线

- JWT + 撤销纪元；存储故障 503，不伪装成登出。
- SSE 逐帧期限、退避重连、心跳看门狗、断线补拉与跨实例重放。
- 队列消费组 + 幂等键 + 围栏；停机排空；DLQ 不裁剪 PEL。
- 提交/续跑共享 run 上限（429）；DB 操作 30s 兜底。
- schema 不匹配拒绝启动（只开诊断端口）；迁移由发布流程执行。
- `/metrics`、`/health`、`/ready` 与 `deploy/prometheus-alerts.yml`。

## 5. 剩余工作

### 5.1 可靠性与运维

| ID | 事项 | 判据 |
|---|---|---|
| L26 | 备份/恢复演练 | 空环境恢复 + `team_smoke` 通过 |
| L28 | 升级/回滚演练 | 含迁移失败回滚 |

### 5.2 功能

| ID | 事项 | 现状 |
|---|---|---|
| F11 | 共享会话 fork | 未做；需 token→调用者工作区的复制接口、权限与审计 |

### 5.3 需环境 / 待决策

| 项 | 内容 | 状态 |
|---|---|---|
| C1/C1b/C2/C3 | 真实集成、Kiri E2E、多实例、租户删除、观测 | 需团队主机/Linux |
| H2 | Linux 内核级隔离 + G25 | **不做**（本版本仅 Windows） |
| H51 | 发布签名根 | **暂缓**（仅清单 SHA-512） |
| H19/H22 | ACP 完整协议、构造性只读子 Agent | 待产品决策（建议暂缓） |
| E4 | a11y 运行时检查（axe） | **只进 CI**，不进运行时 |

### 5.4 N8：Git 交付（已实现，待桌面端验收）

- **凭据**：HTTPS Token / Basic / SSH Key；仅个人、可绑定项目；网关信封加密；
  写入即单向——列表/详情只回元数据，任何接口不回传密钥。
- **push**：仅当前分支、无 force/tag/delete、人触发；host 与凭据一致；服务端受控子进程
  执行；审计只记 `credential_id`。
- **PR**：始终生成 compare URL + 标题正文草稿；HTTPS Token 且 github.com/gitlab.com 时
  经 Python SSRF 出口建 PR 并回填；SSH 只做 compare。已建 PR 支持手动刷新状态
  （PR state + CI checks）；不做后台轮询。
- **验收**：临时 PG 从空库跑到 `0017`；本地 bare 仓真实 push；`Athenavi/test` 真实
  push + PR #1；状态刷新端点单测覆盖 GitHub/GitLab 解析与 token 脱敏。待桌面端
  「重建 gateway + 迁移 + UI 建凭据推送 + 刷新状态」完整验收。
- **环境备注**：Steam++ 等 GitHub 加速器的自签 CA 需加入 Python 信任链，否则
  `api.github.com` 会 `CERTIFICATE_VERIFY_FAILED`。

### 5.5 候选池

| ID | 事项 | 决策 |
|---|---|---|
| N1 | 检索质量评测 | **暂不做** |
| N3 | 定时/触发任务 | **不做** |
| N4 | 项目级 RBAC | **暂不做** |
| N13 | 成本治理与模型路由 | **只给建议，不自动切**；未排期 |

明确不做：N9 跨项目知识库、N11 市场签名治理、N12 项目级策略中心。

## 6. 推进顺序

1. 已交付：F10、L31、L08、L29、N6/N6.1、N7 v1、N2 v1/v2、N5 P0–P3、N14、N8、N10。
2. 当前：N8 桌面端完整验收（重建 gateway、跑 0017、UI 真实推送）。
3. 待环境：L26/L28、C1/C1b/C2/C3；H19/H22 待决策。
4. 候选池：N13（决策已定，待排期）；N1/N4 暂不做，N3 不做。
5. 明确不做：N9、N11、N12。

合入后跑跨包回归（Go `./internal/...`、Python 相关套件、前端 `check:ui` + vitest），
并从本文件删除对应行。

## 7. 已定决策

- **部署/密钥**：仅 Windows 桌面；信封加密 + 可插拔 KMS，不引云 SDK。
- **隔离**：none / job / low_il / container（Kiri）；旧档位映射到 low_il；不可用即拒跑。
- **插件/MCP**：不做“一切皆可替换”；不合并 MCP 注册表；不做定时触发原语。
- **共享会话**：分享页只读；F11 需单独设计，不默认放开。
- **Git 写入（N5）**：人触发；禁 hook/filter/签名；路径只取当前 status；仅服务端项目 +
  owner/绑定者；不做 push/force/历史改写。
- **凭据与 push（N8）**：三类凭据；个人所有 + 项目绑定；写入即单向；push 只带
  `credential_id`，服务端解密；仅当前分支、无 force、host 绑定、审计不含密钥；
  凭据硬删（审计留 id）。
- **记忆删除（N10）**：软删（tombstone 立即停检索）→ 到期或用户确认后硬删 + 审计；
  硬删回读剩余行数作为可验证证据。
- **成本（N13）**：只给建议，不自动切模型；预算到线沿用熔断/硬停。
- **H2/H51/E4**：H2 不做；H51 暂缓；E4 只进 CI。
- **演进取舍**：不做 N9/N11/N12；N1/N4 暂不做；N3 不做。

## 8. 验收与文档

- 外部验收入口：`scripts/team_acceptance.py`（0=无 FAIL 且有 PASS，1=有 FAIL，77=全 SKIP；
  SKIP 不当 PASS）。
- 契约：[desktop-local/contracts.md](desktop-local/contracts.md)；部署：
  [team-domain-deployment.md](team-domain-deployment.md)；运行：[ops-runbook.md](ops-runbook.md)。
