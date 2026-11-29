# PRD：Chiron

> 产品范围、能力、决策与剩余工作的唯一入口。运行/部署细节见
> [ops-runbook.md](ops-runbook.md) 与 [team-domain-deployment.md](team-domain-deployment.md)。

## 1. 定位与硬边界

可私有化部署的 **AI Agent 工作台**：开发者在真实代码库里审阅/干预/回滚；管理员统一模型、
密钥、配额与审计；敏感组织可全部留在自有主机。**不做**通用聊天机器人、公有 SaaS 多租户
平台、第三方代码的不可信执行市场。

| 形态 | 说明 |
|---|---|
| Windows 桌面（唯一部署形态） | Electron 壳 + Go 网关 + Python 引擎 + embedded PG/Redis |
| 团队 Web | 同一程序作为服务端，Caddy/Nginx 终止 TLS，成员浏览器登录 |
| 远程模式 | 桌面只保留界面，`/v1` 发往自托管服务端 |

- 单机无副本冗余：宕机即中断，保障靠备份/恢复演练，不做 HA。
- 无内嵌终端。只提供**人触发**的 Git 本地写（N5）与受控 push/PR（N8：仅当前分支、
  无 force/tag/delete）；始终不提供 `reset --hard`、rebase、merge、冲突解决与历史改写。
- Linux 容器/WSL 编排不承诺；Kiri container 代码具备、真机未验。发布签名未接入（仅清单 SHA-512）。

## 2. 已交付

- **Agent**：多轮循环、工具批处理、五轴预算、取消/断流恢复、压缩回读；steer；子 Agent
  委派/并行/看板；统一审批票据；验证闭环 N6/N6.1。
- **工作台**：文件树/预览、diff、提交历史、内容搜索、还原点回滚；N2 审阅意见回送；
  N5 暂存/提交/丢弃/分支；N7 多项目标签与现场恢复；N8 凭据管理器、当前分支 push、PR。
- **知识与记忆**：PageIndex 自托管/Cloud、批量导入、去重、页码深链；条目管理、冲突裁决、
  整理摘要、保存为记忆；N10 删除为软删（立即停召回）+ 可验证物理清除。
- **团队与安全**：账号/邀请/角色、分享、会话地图、后台（用户/模型/配额/审计/监控）；
  执行隔离 fail-closed；Provider 密钥信封加密 + KMS 轮换；`no_retention`；日费用熔断；
  N13 成本建议（只读，不自动切模型）；N15 IM 机器人（P0 飞书/Lark/钉钉/QQ/微信私聊）。
- **IM 机器人（N15 P0）**：网关内置 Runtime；连接只属于创建者，绑定码绑定远端 owner；
  消息映射为普通 Chiron 会话；默认 `tools_mode=ask`；审批/提问可回传；飞书使用
  WebSocket/钉钉 Stream，无需公网回调。

## 3. 非功能基线

- JWT + 撤销纪元；存储故障 503，不伪装成登出。
- SSE 逐帧期限、退避重连、心跳看门狗、断线补拉与跨实例重放。
- 队列消费组 + 幂等键 + 围栏；停机排空；DLQ 不裁剪 PEL。
- 提交/续跑共享 run 上限（429）；DB 操作 30s 兜底。
- schema 不匹配拒绝启动（只开诊断端口）；迁移由发布流程执行；期望 head 从迁移文件解析，
  同时兼容 Alembic 的 `revision = ...` 与 `revision: str = ...` 两种写法。
- `/metrics`、`/health`、`/ready` 与 `deploy/prometheus-alerts.yml`。

## 4. 剩余工作

| ID | 事项 | 判据 / 现状 |
|---|---|---|
| L26 | 备份/恢复演练 | 空环境恢复 + `team_smoke` 通过 |
| L28 | 升级/回滚演练 | 含迁移失败回滚 |
| F11 | 共享会话 fork | 未做；需 token→调用者工作区的复制接口、权限与审计 |
| C1/C1b/C2/C3 | 真实集成、Kiri E2E、多实例、租户删除、观测 | 需团队主机/Linux |

待决策/明确不做：

- **H2** Linux 内核级隔离 + G25：不做（本版本仅 Windows）。
- **H51** 发布签名根：暂缓（仅清单 SHA-512）。
- **H19/H22** ACP 完整协议、构造性只读子 Agent：待产品决策（建议暂缓）。
- **E4** a11y 运行时检查：只进 CI，不进运行时。
- **N1/N3/N4**：N1/N4 暂不做，N3 不做。
- **N9/N11/N12**：跨项目知识库、市场签名治理、项目级策略中心，明确不做。

## 5. N8：Git 交付

- **凭据**：HTTPS Token / Basic / SSH Key；仅个人、可绑定项目；网关信封加密；列表/详情
  只回元数据，任何接口不回传密钥。
- **push**：仅当前分支、无 force/tag/delete、人触发；host 与凭据一致；服务端受控子进程
  执行；审计只记 `credential_id`。
- **PR**：始终生成 compare URL + 标题正文草稿；HTTPS Token 且 github.com/gitlab.com 时
  经 Python SSRF 出口建 PR 并回填；SSH 只做 compare；已建 PR 可手动刷新 state + CI，
  不做后台轮询。
- **验收**：临时 PG 从空库跑到 `0018`；本地 bare 仓真实 push；`Athenavi/test` 真实
  push + PR #1；GitHub/GitLab 状态解析与 token 脱敏有单测。桌面端迁移/网关已恢复，
  UI 凭据推送走查仍可补。
- **环境备注**：Steam++ 等 GitHub 加速器的自签 CA 需加入 Python 信任链，否则
  `api.github.com` 会 `CERTIFICATE_VERIFY_FAILED`。

## 6. N13：成本建议

- **端点**：`GET /v1/billing/routing-suggestions?range=7d|30d|90d`，按当前用户聚合
  `usage_events`，与 `model_prices` 参考价比对。
- **输出**：候选模型、参考单价、预计节省 credits/百分比、置信度（同厂商/可比/跨厂商）。
- **边界**：`auto_switch: false`，不写用户设置、不改请求路由；跨厂商降为低置信度。
  至少便宜 5% 且节省 ≥1 credit 才提示，最多 5 条。
- **UI**：计费页「成本建议（仅建议）」卡片，明确提示换模型前自行评估能力差异。

## 7. IM 机器人（N15）

- **P0 已落地**：飞书/Lark/钉钉/QQ/微信私聊；设置页创建连接、`/bind` 一次性绑定 owner、chat→session
  映射、文本流式回复、审批/提问回传、测试发送、启停与解绑。
- **P1 已落地**：每个已启用机器人在 `/agents` 有独立 Tab；Profile 支持模型、工具、技能、插件、
  知识库（多选）、人格、System Prompt、模式/回复风格/回复语言/思考语言/思考档位/温度/回合数；
  工具/技能/插件可锁定为“仅所选”。标签置顶与拖拽排序仅本地记忆，不落库。
- **架构**：Runtime 在网关进程内，通过进程内 HTTP 调用 Chiron 自己的 API；事件直接订阅
  `broadcast.Hub`，因此鉴权、限流、费用熔断、会话 run 锁与桌面端完全一致。
- **默认安全**：单连接单 owner；陌生人拒绝；默认私聊，群聊需显式开启；`tools_mode=ask`。
- **后续**：群聊 @、图片/文件、飞书/Lark 扫码注册；Profile 的模型有效性/工具名服务端强校验。群聊 @、图片/文件、扫码注册。
- 使用说明：[im-bots.md](im-bots.md)。

## 8. 推进顺序

1. 已交付：F10、L31、L08、L29、N6/N6.1、N7 v1、N2 v1/v2、N5 P0–P3、N14、N8、N10、N13。
2. 当前：N15 P0 已落地；下一步群聊与媒体。
3. 后续：N15 P1 钉钉 → QQ → 微信；N8 桌面 UI 凭据推送走查。
4. 待环境：L26/L28、C1/C1b/C2/C3；H19/H22 待决策。
5. 明确不做：N1/N3/N4、N9/N11/N12、H2。

合入后跑跨包回归（Go `./internal/...`、Python 相关套件、前端 `check:ui` + vitest），
并从本文件删除对应行。

## 9. 已定决策

- **部署/密钥**：仅 Windows 桌面；信封加密 + 可插拔 KMS，不引云 SDK。
- **隔离**：none / job / low_il / container（Kiri）；旧档位映射到 low_il；不可用即拒跑。
- **插件/MCP**：不做“一切皆可替换”；不合并 MCP 注册表；不做定时触发原语。
- **共享会话**：分享页只读；F11 需单独设计，不默认放开。
- **Git 写入（N5）**：人触发；禁 hook/filter/签名；路径只取当前 status；仅服务端项目 +
  owner/绑定者；不做 push/force/历史改写。
- **凭据与 push（N8）**：三类凭据；个人所有 + 项目绑定；写入即单向；push 只带
  `credential_id`；仅当前分支、无 force、host 绑定、审计不含密钥；凭据硬删。
- **记忆删除（N10）**：软删（立即停召回）→ 到期或确认后硬删 + 审计；硬删回读剩余行数。
- **成本（N13）**：只给建议，不自动切模型；预算到线沿用熔断/硬停。
- **IM 机器人（N15）**：单连接单 owner；绑定码绑定，陌生人拒绝；默认私聊、群聊需显式开启；
  默认 `tools_mode=ask`；所有 Agent 动作经网关 HTTP 入口，不绕过鉴权/限流/费用熔断；
  飞书/Lark 默认 WebSocket，钉钉 Stream，QQ WebSocket，微信 iLink 扫码 + 长轮询。
  微信 iLink 属非官方个人微信接入，存在账号/协议风险，需在界面明确提示。
- **H2/H51/E4**：H2 不做；H51 暂缓；E4 只进 CI。

## 10. 验收与文档

- 外部验收入口：`scripts/team_acceptance.py`（0=无 FAIL 且有 PASS，1=有 FAIL，77=全 SKIP；
  SKIP 不当 PASS）。
- 契约：[desktop-local/contracts.md](desktop-local/contracts.md)；部署：
  [team-domain-deployment.md](team-domain-deployment.md)；运行：[ops-runbook.md](ops-runbook.md)。
