# 交接文档：Reasonix 差距追赶

> 分支：`faster` · 最后更新：2026-12-08
> 参照物：`tmp/deepseek-reasonix`（已停维护，最终版 v2.61.0，**仅供设计借鉴**）

## 一、背景与硬约束

目标是盘点 Chiron 与 Reasonix 的差距并追赶。7 个维度（Agent 运行时、工具与沙箱、
状态检查点、模型与预算、扩展生态、前端桌面、工程质量）已由并行子 agent 对比完成。

- Reasonix **已停止维护**：只借设计，不抱「追赶上游」的心态。
- 「快 100 倍 / 删一半代码」两个原始目标都不成立（本分支早期已验证）。
- **子 agent 报「完成」不等于可运行**：本轮两次出现调用不存在的方法（`PathVerdict`、
  `_discover_prompts_and_resources`）。合并前必须跑 `ruff` / `go build` / 真实用例，
  留半成品比不做更糟。
- 删文件/改结构后要连带检查以「文件清单」为输入的门禁：`check_source_encoding.py`
  用 `git ls-files` 枚举（未跟踪文件天然跳过），删目录后它会立刻报「无法读取」。

## 二、仓库现状（**先看这里**）

### 已提交（`ab516e2` 之后）

| 提交 | 内容 |
|---|---|
| `01eccda` | CI 签名接线（准备 + 验签两步）；#6 统一链路计量（`applyResolvedLLMConfig`）；#2 内联代码参与准入；`projfs_enable.ps1` 中文字符串修复 |
| `034ebf8` | #8 对话级 rewind（后端 API + 存储层 + 前端「回到这里」）；移除 `brainstorming` / `using-superpowers` 两个内置技能 |
| `e284e84` | `ponytail` + 5 个按需子技能（`ponytail-{audit,debt,gain,help,review}`），`auto_inject: false` |

更早的 `5177cf9`…`3d8f567` 见 `git log`。

### HTTP 传输批次（已提交 `76ba912`，三端已复验）

> HTTP MCP 传输 + OAuth 授权配置面，四端已接通（Go 配置面 / Python 配置面与连接 /
> 前端编辑器 / 三语）。复验：`go build` + `go vet ./internal/{api,market}`、
> `go test ./internal/api`、`vue-tsc --noEmit` + `PluginsView.spec.ts`、
> Python `test_mcp_{oauth,transport_config,pool_transport,lifecycle}.py`（52 passed）。

- Go：`internal/api/plugin_handler.go`、`plugin_validation.go`、`plugin_approval.go`、
  `market_install.go`，新增 `plugin_http_probe.go`
- Python：`app/plugins/store.py`、`app/plugins/pool.py`、`mcp_broker.py`、
  `app/mcp/client.py`，新增 `app/mcp/oauth.py`
- 前端：`views/PluginsView.vue`（传输方式 + URL 字段）、三语 `locales/*/index.ts`
- 测试：`plugin_http_probe_test.go`、`plugin_transport_test.go`、
  `tests/test_mcp_oauth.py`、`tests/test_mcp_transport_config.py`、`tests/test_mcp_pool_transport.py`

## 三、已完成项的技术要点（细节看代码，别重复实现）

**#6 成本下发**：两条链路共用 `applyResolvedLLMConfig(ctx, llmConfig, cfg)`
（写 `mode`/`tools_mode`/`model` → `applyCostDefaults` → 非空才写 `provider`）。
新增链路**只用这一个入口**，不要再手拼 map —— 本模块的历史事故正是「两条链路各拼
一份 llm_config」。回归：`internal/api/session_runtime_llm_config_test.go`。
`applyCostDefaults` 在缺价时**不写**（缺价 ≠ 免费）。

**#4 代码签名**：`.github/workflows/desktop.yml` 的 build job 有 job 级 `env`
（`WIN_CSC_LINK` / `WIN_CSC_KEY_PASSWORD`）；`Package desktop app` **前**加
`Prepare code signing certificate`，**后**加`Verify installer signature`，两步都带
`if: ${{ env.WIN_CSC_LINK != '' }}`。无证书则整体跳过、构建照常成功。
**坑**：绝不能在 `electron-builder.yml` 里写 `${env.WIN_CSC_LINK}` —— 未定义环境变量会让
`macroExpander` 抛异常，把「跳过签名」变成「构建硬失败」。

**#2 内联代码判定**：判定层 `app/shellsafe/inline_code.py` 穿透包装器
（`nohup`/`env`/`sudo`/`command`/`xargs`/`find -exec`）；执行层
`sandbox._inline_code_denial`（`sandbox.py:1088`，在 `_run_in_sandbox_impl` 里消费）与
`_command_text_reason` 拒绝非 Python 解释器携带的代码；`tool_policy.tool_level` 在
「安全简单命令降级」**之前**先判内联代码。
回归：`python-engine/tests/test_shellsafe_inline_code_admission.py`。
**边界**：它做的是「拒绝执行无法静态检查的代码」，**不是沙箱隔离**。

**#8 rewind**：
- 请求体 `{keep, rollback_checkpoint?, checkpoint_id?, force?, mode?, stash_dirty?}`，
  `keep` 是 **1 基**、「保留到第 keep 条（含）」；另有 `message_id` 锚点形式，两者同时
  给出时**以 message id 为准**。
- 存储层 `internal/session/manager_rewind.go`：`PreviewRewind`（只读预检）+
  `RewindSession`（单事务）。按 `seq` 删 `messages`，按**回合**删 `tool_calls`
  （该表只有 `turn_id`），清被污染的 `session_folds`，刷新 `updated_at` 并清 Redis 热层。
- API 层 `internal/api/conversation_rewind.go`：先停 run（与 Delete 同链），可选回滚
  工作区（复用 `CheckpointRestoreHandler`，不另写一份 409 语义），最后截断；
  回滚失败则**整体中止**、对话原样保留。
- **约束**：`project_checkpoints.seq` **不是** `messages.seq`，两者不能混用；检查点与消息
  的关联键是 `(session_id, turn_id)`。默认只截断对话；`rollback_checkpoint=true` 才写磁盘；
  找不到还原点返回 `workspace.degraded=true`，不静默降级。
- 入口：`POST /v1/conversations/{id}/rewind`（`routes_conversation.go:28`）。

**技能目录**：`market/skills/` 现有 `ponytail` + 5 个子技能 + 4 个第三方技能
（`requesting-code-review` / `systematic-debugging` / `test-driven-development` /
`writing-plans`）。按需加载的机制是**旁挂 `.skill.json` 的 `auto_inject: false`**
（`app/skill/skillmd.py` 读取，`META_FILE` 是本机状态而非技能内容）。子技能目录名
`ponytail-*` 以 `-` 分隔，与主技能的 `/ponytail` 命名空间不同，注意别按前缀误判成
同一技能。

**HTTP MCP 传输（`76ba912`）**：`MCPPlugin`/`ServerConfig` 增加 `transport`（`""` = stdio，
`"http_sse"`）与 `url`；`url` 与 `env` 同等按**敏感**对待（列表脱敏 + 计入审批摘要）。
`plugins.json` 读取一律用 `s.get(...)` —— 用 `s["command"]` 会让无 `command` 的
`http_sse` 条目 `KeyError` 后被**静默丢弃**。broker 侧改走 `active_servers()`
（总开关 + 逐条 approved），只取 `read_only=False` 的条目。

## 四、未完成项

**#10 MCP OAuth（全链路已打通）**
Python：`app/mcp/oauth.py`（discovery RFC 9728 → 8414、PKCE S256、加密 token 存储、
自动刷新）接入 `HTTPSSEConnection` 与 `MCPClient(oauth_user_id=...)`；新增
`app/mcp/oauth_flow.py` 承载「待授权会话」——`begin` 探测授权服务器并落盘
`state` + `code_verifier`（`PENDING_TTL_SECONDS` = 600），`complete` 用 `code` 换
token，另有 `status` / `revoke`。HTTP 面在 `app/api/internal_mcp_oauth.py`
（`/v1/internal/mcp-oauth/{begin,complete,status,{name}}`，`verify_gateway_key` 保护）。

Go：`internal/api/plugin_oauth.go` + `routes_plugin.go` 的四条路由
（`begin` / `status` / `DELETE oauth` 走 `authMW`，`callback` **公开**）。
`MCPPlugin.OAuth`（`client_id` / `client_secret` / `scopes` / `redirect_uri`）是
**插件级**字段而非全局配置。前端：`PluginsView.vue` 的编辑弹窗有 OAuth 三项、
卡片上有「已授权 / 需授权」徽标与授权/撤销按钮（仅配了 `client_id` 的 http_sse 显示）。

四条设计约束（改这块前先读，都是踩过的）：
- **回调端点不能要 Bearer**：浏览器从第三方跳回来带不了头。它由一次性 `state` 认证，
  `state → (user, plugin)` 存在 `oauth_state.json`（0600），10 分钟过期、用后即删。
- **顺序不能反**：`begin` 要求该插件已 `approved`（否则 409）。没同意在这台机器上运行
  这个 server 之前，不该先替它去第三方换凭据。「授权插件执行」与「OAuth 授权」是两个概念。
- **回调用自包含 HTML 结果页，不是 302 回前端**：桌面端 `loadFile` + hash 路由，网关根
  路径在没配 `CHIRON_WEB_ROOT` 时没有页面可跳，302 过去是 404，反而像授权失败。动态内容
  一律 `html.EscapeString`（插件名是用户输入 = 存储型 XSS）。前端在 `window focus` 时
  重拉 `oauth/status`。
- **`client_secret` 缺席 = 保持原值，显式空串才清空**：列表/Update 响应都把它脱敏成
  `redacted`，前端拿不到原值；若按「缺席即清空」处理，用户只改 scopes 保存一次就会把
  机密客户端的 secret 悄悄抹掉，直到下次连接才以 401 暴露。

审批摘要已升到 **v3**（`oauth` 计入执行输入，改 client 身份即作废旧授权）；`scopes` 按
**集合**归一（`normalizeScopes` 排序去重）——只调顺序不作废授权。空 `oauth` 归一成 `nil`，
否则前端每次保存都让 `plugins.json` 抖动。回归：`plugin_oauth_test.go`、
`plugin_oauth_update_test.go`、`tests/test_mcp_oauth.py`、`tests/test_mcp_oauth_flow.py`。

**#5 Host 侧判定权（已完成 P0→P3）**
设计见 `docs/plan-host-adjudication.md`，四块全部落地：

| 块 | 提交 | 内容 |
|---|---|---|
| P0 | `abfa6a6` | 回合 verify 冻结：改而未验的路径跨轮累计，第 2 轮仍无验证即拒绝收尾 |
| P1 | `fb61573` | 验收证据报告：`Acceptance(goalBefore, report, collector)` 纯投影，未验证项显式披露 |
| P2 | `6b0ed44` | plan-mode 只读门：`planning` 阶段禁写，门在模式判定**之前**（yolo 不可覆盖），未知 phase fail-closed |
| P3 | `e94c221` | 计划审批与修订 diff：Redis `plan:{sid}`，Lua CAS 审批，改稿即失效，stale epoch 由 broker 拒 |

三条贯穿性原则（改动时别破坏）：
- **判定权在 host**：引擎只上报自己持有的凭据，不读存储、不自授权。
- **失效方向按语义定**：`goal` 读不到 fail-soft（重跑一轮），`plan` 读不到 fail-closed
  （拒绝 `executing`）—— 因为 plan 是「允许改代码」的授权。
- **裸 `GET`+`SET` 不叫 CAS**：审批走单条 Lua `Eval`，否则并发下两个请求都读到旧
  revision、「revision 不匹配即 409」形同虚设。

**已知遗留**（不影响后端可用性）：前端尚无计划批准/驳回 UI 与 diff 展示入口，
目前只能经 API 使用；`chat-history.ts` 的历史留痕只存 outcome/reasons，不含
`acceptance.unverified`（实时可见、刷新后不可见）。

**#1 出网传输层约束（工作量大，高风险）**
`network=offline` 只是工具级拦截（`NETWORK_TOOL_NAMES`，见 `app/isolation_policy.py`），
沙箱内子进程**没有出网边界** —— `python -c "urllib.request.urlopen(...)"` 是现成绕过路径。
Reasonix 的做法是 `internal/safety/egress/`：带随机 token 的本地代理 + 策略 + 拒绝回执。
**单独立项设计，不要顺手改。**

**#9 进程外扩展运行时（工作量大）**
三种互不相通的清单（部署级 `extensions.json`、内置 `manifest.json`、市场 catalog item），
部署扩展是进程内 `import`，插件无法贡献 tool/provider/interceptor/theme。
前置依赖是统一清单契约，否则会设计成又一套私有协议。

## 五、踩过的坑

**PowerShell + 中文**：`check_source_encoding.py` 禁止 BOM，所以不能靠加 BOM 修 PS 5.1
乱码。无 BOM 的 UTF-8 `.ps1` 在 PS 5.1 下按 **CP936** 解码：字符串字面量里的中文会吞掉
结尾引号，裸 LF 行尾会让注释里的中文吞掉下一行代码。修法：字符串字面量用 ASCII +
**CRLF** 行尾（中文注释可保留），改完用 `[Parser]::ParseFile` 在 PS 5.1 下复验：
`sign-windows.ps1` / `projfs_enable.ps1` 均已按此修好。

**Windows MAX_PATH**：pytest 不加 `--basetemp=C:/pt/x` 会顶到 MAX_PATH，表现为随机
`Filename too long`。

**指纹不能进日志**：`pool._fingerprint` 含 `env`/`url` 后，日志必须走 `_log_label()`
（`safe_label(server)#sha256[:8]`），否则 userinfo/query 里的凭据会直接落盘。

**跨语言一致性靠脚本断言，不靠自觉**：`check_tool_policy_parity.py`（工具分级 / 对话
模式 / provider 目录 / tools_mode / 子 Agent 终态 / Redis 键前缀）、`check_ci_gates.py`
（18 条门禁存在性）、`tests/test_tool_policy_coverage.py`。**不许改解析规则迁就漂移。**

## 六、常用命令

```bash
# Go
go build -mod=mod ./... && go vet -mod=mod ./... && go test -mod=mod ./internal/... -count=1

# Python（三个环境变量必需，缺了会在收集阶段整片报错）
cd python-engine
JWT_SECRET=dev-only-please-change-0123456789abcdef \
APP_SECRET=dev-only-please-change-0123456789abcdef \
INTERNAL_TOKEN=dev-only-please-change-0123456789abcdef \
python -m pytest tests -q -p no:cacheprovider \
  -m "not live and not integration and not network" \
  -n 4 --dist loadfile --basetemp=C:/pt/x

# 前端
cd frontend-vue && npx vitest run src --reporter=dot && npx vue-tsc --noEmit

# 门禁自检 / 编码
make check-ci-gates && python scripts/check_source_encoding.py
```

**本轮复验范围（三侧全量已跑，可作为基线）**：`go build -mod=mod ./...` +
`go vet -mod=mod ./...` + `go test ./internal/...`（全部 ok，`internal/api` 74s）、
Python 全量 `5647 passed, 1 skipped`、前端全量 `236 files / 2303 passed`（另有 2 expected fail）、
`npx vue-tsc --noEmit`、`ruff check app`、`check_ci_gates.py`（18 条门禁）、
`check_source_encoding.py`、`git diff --check` 均通过。

#10 的回归：`plugin_oauth_test.go`（begin/callback/status/revoke、state 一次性与过期、
HTML 转义）、`plugin_oauth_update_test.go`（secret 缺席沿用原值、显式空串清空、
`oauth:null` 清空、脱敏值不落盘）、`tests/test_mcp_oauth_flow.py`（14 用例）。

**全量回归抓到过一个遗留缺陷**（值得记的教训）：`app/plugins/pool.py` 给
`MCPClient` 传了 `oauth_user_id=uid`（凭据按用户隔离，正确的设计），但
`tests/test_plugins.py` 的 `_FakeMCPClient.__init__(self, servers)` 没跟上签名，
两个用例报 `TypeError: unexpected keyword argument 'oauth_user_id'`。这类失败报的是
TypeError 而不是断言失败，很容易被当成"功能坏了"去改生产代码 —— 修的是替身：
显式接住 `role` / `oauth_user_id`，其余关键字用 `**_kwargs` 吞掉，以后生产代码再加
可选构造参数不会再整片崩。**这也是「针对性测试跑绿 ≠ 可合并」的实证**：上一轮只跑了
MCP 四个测试文件，正好绕过了 `test_plugins.py`。

## 七、下一步

1. **#5 已闭环**（P0→P3 全部提交，见第三节）。剩余的是**前端入口**：计划批准/驳回
   UI 与修订 diff 展示——后端四个端点已就绪，但用户在界面上还点不到。另需补
   `chat-history.ts` 的 `acceptance.unverified` 历史留痕。
2. **#1** / **#9** 工作量大、风险高，设计先行，不要顺手改。
3. **#10** 已闭环，剩可选的打磨：OAuth `state` 目前存本地文件（多副本部署下不共享，
   需要粘性会话或改 Redis）；token 撤销只删本地，未调授权服务器的 revocation 端点。
