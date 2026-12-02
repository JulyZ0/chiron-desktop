# 后续开发计划

> **未完成工作的唯一入口**。已完成项从这里删除（历史见 git）；产品范围与硬边界见
> 仓库根 [README](../README.md)，部署/运维见 [ops-runbook.md](ops-runbook.md)。
>
> 状态：`待开始` · `进行中` · `待环境` · `待决策`。P0 按“无外部环境也能推进”排序。
>
> **当前阻塞**：本地 `main` 无法推送到 `JulyZ0/chiron-desktop`（当前凭据无写权限）；
> 合入后需由有权限的账号推送，否则 CI 不会看到这些提交。

## P0：下一版必须完成

### 开发（无需额外主机）

| ID | 状态 | 任务 | 验收判据 | 主要区域 / 依赖 |
|---|---|---|---|---|
| BC-1 | 进行中 | 浏览器 / 桌面控制真实链路收口：Playwright 组件安装状态展示与系统 Chrome/Edge 回退已落地；剩余 `browser_*`、`computer_*` 在真实 Agent 回合中的 E2E | 真实回合能完成 navigate/read/click/type/screenshot；Windows 上 computer_* 能观察窗口并完成一次点击/输入；按 `tenant:user` 隔离 context；offline / credential=isolated 下被明确拒绝；100%/125%/150% DPI 与多显示器有记录 | `python-engine/app/tools/browser.py`、`computer.py`、组件安装器、桌面端 E2E |
| LIC-1 | 进行中 | 开源发布许可证收尾：全文、守卫与 overrides 已落地；剩余确认 `market/skills` 每个文件的可追溯来源，并把 `psycopg2-binary` 的 LGPL 声明与动态导入形态写入分发说明 | `market/skills` 有来源清单/哈希；psycopg2 合规说明落盘；`make check-licenses` 保持 PASS | `THIRD_PARTY_NOTICES.md`、`market/skills/`、`scripts/check_licenses.py` |

### 验收（实现已落地，需真机/真实链路）

| ID | 状态 | 任务 | 验收判据 | 依赖 |
|---|---|---|---|---|
| UI-1 | 待环境 | ZCode 皮肤真机视觉验收：48px 顶栏、264px 侧栏、6px 面板、无边框 Composer、zcode-light/dark、100%/125%/150% DPI | 打包后的 Electron 在 1204×804 下逐项截图比对；≤1024px 抽屉模式不遮住主操作；记录偏差与修复项 | 桌面端；无后端也可看壳层 |
| BG-1 | 待环境 | 后台任务链路 E2E：真实 worker 消费队列 + 网关 SSE 中继 + 浏览器四态可见 | 运行中/完成/失败/取消四态可见；跨刷新列表仍在；跨会话不能读取或终止；输出预览与完整输出一致。数据层已用真实 Redis 验证 | Redis + 引擎 + 网关 + 前端 |
| N8-1 | 待环境 | 桌面端凭据 push/PR 端到端走查：HTTPS Token / Basic / SSH 三种凭据的保存、push、compare/PR、失败提示 | 打包后的桌面端按清单逐项通过；UI 与日志不出现密钥明文；结果记录在发布说明 | 桌面端 + N8 现有端点 |

## P1：体验与兼容性补全（无需额外主机）

| ID | 状态 | 任务 | 验收判据 | 依赖 |
|---|---|---|---|---|
| ZP-2 | 待开始 | 资源市场插件条目：新增 `plugin` kind（或 bundle 安装器），把技能/命令/MCP/UI 作为一个插件安装、启停、卸载；userConfig 表单 | 安装/卸载幂等；blocked 包拒绝安装并显示原因；启停即时生效；前端市场/插件页有测试 | `internal/market/`、`internal/api/plugin_handler.go`、`PluginsView.vue` |
| UI-4 | 待开始 | ZCode 其余页面视觉收口：Home / Login / Settings / Admin 的 48px 页头、卡片圆角、空状态与列表行高 | 与聊天页同一套 token 和密度；不引入新的硬编码色/字号 | 前端 |
| PF-1 | 待决策 | ProjFS 零拷贝影子决策：只保留能力探测（`status.volume.projfs`），四条门禁未验证，本机无 ProjFS DLL | 先回答“典型回合跑不跑构建”：跑构建 ⇒ 不做；不跑构建 ⇒ SH-1 已完成，维持懒拷贝即可 | 产品 + Windows 主机 |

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
| ZP-3 | Office 四件套接入 | `pdf`/`documents`/`presentations`/`spreadsheets` 上游 skill 写 Proprietary、LICENSE 写 Apache-2.0；授权确认后 vendor 内容并接 `ui://` 面板 |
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

1. 先收 BC-1：把已落地的 `browser_*`/`computer_*` 放进真实 Agent 回合跑 E2E，补组件安装状态与 DPI/多显示器记录；
   同时收 LIC-1 的 `market/skills` 溯源与 psycopg2 说明。窗口可用时做 UI-1/BG-1/N8-1 三项真机验收。
2. P1 按 ZP-2 → UI-4 推进；PF-1 只做决策，不默认排期。
3. 有主机后并行做 L26/L28，再排 OPS-1/OPS-2；C1/C1b/C2/C3 按可用性插入，不阻塞 P0。
4. 合入后：从本文件删除对应行；不需要保留“已完成”清单（git 历史即记录）。

## 更新规则

- 新任务只加在本文件，不散落到注释或临时设计稿。
- 设计结论写进代码注释（解释“为什么”）与测试；不保留单独的设计/规划文档。
- 改完跑：`python scripts/check_doc_links.py`、`python scripts/check_comment_refs.py`、
  `python scripts/check_comment_hygiene.py --strict`。
