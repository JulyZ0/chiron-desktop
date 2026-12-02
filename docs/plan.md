# 后续开发计划

> **未完成工作的唯一入口**。已完成项从这里删除（历史见 git）；产品范围与硬边界见
> 仓库根 [README](../README.md)，部署/运维见 [ops-runbook.md](ops-runbook.md)。
>
> 状态：`待开始` · `进行中` · `待环境` · `待决策`。P0 按“无外部环境也能推进”排序。

## P0：下一版必须完成

### 开发（无需额外主机）

| ID | 任务 | 验收判据 | 主要区域 / 依赖 |
|---|---|---|---|
| IM-1 | 多平台 IM 入站能力对齐（以飞书为基线）：钉钉补**入站图片/文件**；QQ/微信补**群聊 @ 门控 + 媒体**。现状：飞书/钉钉有 @ 门控，媒体仅飞书完整 | 每个平台各有单测：群聊未 @ 不触发、@ 后触发；图片/文件进入同一 `InboundMessage.Media` 通道；下载失败回一条可读提示，不让会话静默卡住 | `internal/im/{dingtalk,qq,weixin}`、`internal/im/runtime.go` |
| IM-2 | IM Profile 服务端强校验：`model/provider` 必须在 provider 目录内且当前用户可用；`tools/skills/plugins` 名称必须存在且对用户可见（KB/人格已有归属校验） | `PUT /v1/im/connections/{id}/profile` 对不存在的模型/工具返回 400 并点名字段；保存成功后运行期不再出现 `unknown tool` / `no usable key` | `internal/api/im_profile.go`、`internal/im/profile.go`、目录/注册表 |
| CP-1 | 检查点元数据降级可见：引擎已回传 `metadata_failed`（ACL/ADS/硬链接/mtime 写回失败）；补前端类型与结果块，并对 `metadata_tier` 未采集的属性给出降级提示 | `restore` 响应包含 `metadata_failed`（必要时增加 `metadata_degraded[]`）；前端结果块逐条列出；引擎与前端测试覆盖（Go 仅透传） | `python-engine/app/api/checkpoints.py`、`internal/api/checkpoint_restore.go`、`frontend-vue/src/api/checkpoints.ts`、`CheckpointTimeline.vue` |

### 验收（实现已落地，需真机/真实链路）

| ID | 任务 | 验收判据 | 依赖 |
|---|---|---|---|
| UI-1 | ZCode 皮肤真机视觉验收：48px 顶栏、264px 侧栏、6px 面板、无边框 Composer、zcode-light/dark、100%/125%/150% DPI | 打包后的 Electron 在 1204×804 下逐项截图比对；≤1024px 抽屉模式不遮住主操作；记录偏差与修复项 | 桌面端；无后端也可看壳层 |
| BG-1 | 后台任务链路 E2E：真实 worker 消费队列 + 网关 SSE 中继 + 浏览器四态可见 | 运行中/完成/失败/取消四态可见；跨刷新列表仍在；跨会话不能读取或终止；输出预览与完整输出一致。数据层（索引/执行/`/internal/jobs`/kill/事件发布）已用真实 Redis 验证 | Redis + 引擎 + 网关 + 前端 |
| N8-1 | 桌面端凭据 push/PR 端到端走查：HTTPS Token / Basic / SSH 三种凭据的保存、push、compare/PR、失败提示 | 打包后的桌面端按清单逐项通过；UI 与日志不出现密钥明文；结果记录在本文件或发布说明 | 桌面端 + N8 现有端点 |

## P1：体验与性能（无需额外主机）

| ID | 任务 | 验收判据 | 依赖 |
|---|---|---|---|
| CP-2 | 检查点设置入口统一：`index_mode/trust_filters/extra_blacklist/metadata_tier` 除时间线面板外，在项目/设置页也有一处入口 | 设置页与时间线读写同一 API、保存后即时生效；前端测试覆盖入口存在与保存 | 前端 |
| UI-4 | ZCode 其余页面视觉收口：Home / Login / Settings / Admin 的 48px 页头、卡片圆角、空状态与列表行高 | 与聊天页同一套 token 和密度；不引入新的硬编码色/字号 | 前端 |
| SH-1 | 影子懒拷贝延迟哈希：未物化条目只存 `size+mtime_ns`，diff 时按需算 sha256，把创建从 3.64 s 再降一档 | 2410 文件项目创建 ≤1 s；未物化路径的 diff 结论与 full 模式一致；单测覆盖“读后未改不算修改” | `python-engine/app/shadow/lazy.py`、`app/shadow/manifest`、`app/shadow/read_through.py` |
| PF-1 | ProjFS 零拷贝影子决策：只保留能力探测（`status.volume.projfs`），四条门禁未验证，本机无 ProjFS DLL | 先回答“典型回合跑不跑构建”：跑构建 ⇒ 不做；不跑构建 ⇒ 先做 SH-1。结论记入本节；若不做，删除探测以外的入口文案；若要做，另立 3–5 天 PoC 任务并写四条门禁 | 产品 + Windows 主机 |

## P2：需要主机/环境

| ID | 任务 | 验收判据 | 依赖 |
|---|---|---|---|
| L26 | 备份/恢复演练 | 空环境恢复后 `team_smoke` 通过；记录 RTO/RPO 与失败点 | Windows 主机、备份介质 |
| L28 | 升级/回滚演练 | 含迁移失败回滚；旧版本可回退且数据可读 | 可重建的测试主机 |
| OPS-1 | 生产 compose 入库（gateway/engine/pageindex/pg/redis） | healthcheck、资源上限、卷、迁移 job、反代示例齐全；`docker compose config` 通过 | Docker/Linux |
| OPS-2 | retention 扩展到媒体/知识库 blob/日志/审计 | 后台可配置保留期；到期清理有审计与 dry-run | 与现有 GC 口径一致 |
| C1 | 真实集成与压测 | 团队主机跑真实回合；记录并发/延迟/失败率 | 团队主机 |
| C1b | 影子工作区真机 E2E | Git 项目创建影子、diff/apply/discard 与漂移中止均通过；lazy 模式物化后 shell 恢复 | Windows 主机 |
| C2 | 多实例验证 | 两副本下 run 锁、SSE 重放、队列围栏、撤销校验均正确 | 两台实例 + 共享 PG/Redis |
| C3 | 租户删除与观测走查 | 删除租户后无残留数据；关键面板指标齐全 | 团队主机 |

## P3 / 待决策

| ID | 任务 | 说明 |
|---|---|---|
| F11 | 共享会话 fork | 需 token→调用者工作区的复制接口、权限与审计；单独设计，不默认放开 |
| H51 | 发布签名根 | 当前仅清单 SHA-512；接入签名需发布链路改造 |
| H19/H22 | ACP 完整协议 / 构造性只读子 Agent | 待产品决策（当前建议暂缓） |
| CP-3 | 设备侧 ACL/硬链接协议 | 设备代理目前已回传 mtime/mode；ACL/ADS/硬链接仍需读安全描述符/建链接的协议支持 |
| CP-4 | `project_checkpoints.branch_before` 列 | 仅为审计直查方便；现有 `head_before + branch_from + transition` 已够用 |
| BG-3 | 定时/周期后台任务（cron 语义） | 当前 `run_in_background` 只负责立即执行；周期调度需要持久化、时区、错过补偿与并发策略，单独设计后再开工 |
| BG-4 | 作业历史跨重启/长期保留 | 目前结果与索引 24h TTL；若要长期可查，需要落库与 retention 口径，和现有 GC 一起设计 |

## 明确不做

- H2 Linux 内核级隔离；G25。
- N1 / N3 / N4；N9 跨项目知识库；N11 市场签名治理；N12 项目级策略中心。
- `reset --hard`、rebase、merge、冲突解决、历史改写；内嵌终端。

## 推进顺序

1. P0 开发先收 IM-1/IM-2/CP-1；再做 UI-1/BG-1/N8-1 三项真机验收；最后跑跨包回归
   （Go `./internal/...`、Python 相关套件、前端 `check:ui` + vitest）。
2. P1 的 CP-2/UI-4/SH-1 可穿插进行；PF-1 只做决策，不默认排期。
3. 有主机后并行做 L26/L28，再排 OPS-1/OPS-2；C1/C1b/C2/C3 按可用性插入，不阻塞 P0。
4. 合入后：从本文件删除对应行；不需要保留“已完成”清单（git 历史即记录）。

## 更新规则

- 新任务只加在本文件，不散落到注释或临时设计稿。
- 设计结论写进代码注释（解释“为什么”）与测试；不保留单独的设计/规划文档。
- 改完跑：`python scripts/check_doc_links.py`、`python scripts/check_comment_refs.py`、
  `python scripts/check_comment_hygiene.py --strict`。
