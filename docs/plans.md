# Chiron Desktop 迁移计划与现状（v3）

> **迁移已完成**（2026-12-10）。本文件是唯一的计划与现状来源。
> 逐轮施工记录（约 1900 行，含每次踩坑的原始证据）已随精简移出本文件，
> 需要追溯时看 git 历史里本文件更早的版本。
> 修改后请跑：`python scripts/check_doc_links.py`、`python scripts/check_doc_line_refs.py`。

## 1. 结论

`python-engine` 的运行时职责已全部由 Go（标准库 + Go 库）接管，仓库里的
`python-engine` 已删除（432 个跟踪文件），安装包不再包含任何 Python 运行时。

| 完成判据 | 结果 |
|---|---|
| 16 条转发路径由 Go 实现、引擎不再被调用 | ✅ 代理循环默认走 Go（`agent_loop_default.go` 缺省 true） |
| 安装包内无 `python-runtime` / `uv` / `python-engine` | ✅ `-GoOnly` 载荷只剩 `migrations / pg / redis / zcode-plugins` |
| 真实模型下对话 / 工具 / 知识库 / 检查点可跑通 | ⚠️ **未验证**：真实 LLM endpoint 与 key 始终没有提供（见 §8） |

另外三项需求的状态：

| 需求 | 状态 |
|---|---|
| 安装包内置 PostgreSQL 与 Redis | ✅ 二进制随包，Go 直接 initdb / 启动 / 停止 |
| 去掉语音专业工具（`av` / `ctranslate2` / `faster-whisper` / `onnxruntime`） | ✅ 不再随包；策略表里的工具名也已清理 |
| 浏览器能力改为扩展 | ✅ 不再注入 `PLAYWRIGHT_BROWSERS_PATH`、不再打包 Chromium |

## 2. 目标架构（即当前实现）

```
chiron-desktop.exe（Wails 壳 + 内嵌前端）
└── Go 进程（单进程）
    ├── HTTP 网关（498 条路由，本地/远程两态共享同一 handler 树）
    ├── 本地栈（Go 原生）
    │   ├── resources/pg      ← 内置 PostgreSQL 二进制
    │   ├── resources/redis   ← 内置 Redis 二进制
    │   ├── initdb / 启动 / 健康检查 / 停止（Go 直接 exec）
    │   └── 建库（静态 SQL，migrations/sql/0001..0026 + head.txt）
    ├── agent 主循环、工具执行、会话、知识库、市场、检查点（全部 Go）
    └── runtime 插件接口（预留，未实现）
         runtime-python / runtime-nodejs / runtime-jdk
```

要点：

- **没有 Python 运行时**：`resources/` 里没有 `python-runtime`、`uv`、`python-engine`。
- **PG/Redis 由 Go 启动**：数据目录 `<userData>/local/pg`、`<userData>/local/redis`，
  端口动态分配并写回 `runtime-state.json`（沿用原格式，前端无需改）。
- **纯 Go 模式的入口**：`CHIRON_ALLOW_NO_ENGINE=1`（无引擎启动）+ 默认开启的 Go 代理循环。
- **本地栈两条路**：内置 PG/Redis 齐备时 100% 走 native；缺失时回退 Python 引导器
  并打 WARN（`CHIRON_ALLOW_PY_LAUNCHER=0` 可禁止回退）。回退路径的实际走向会以
  `localStackPath` 暴露出来。

## 3. 迁移矩阵（16 条路径 → 现状）

口径：`internal/api` 非测试文件、排除行注释。**全部已本地化或明确降级**。

| # | 路径 | 现状 |
|---|---|---|
| 1–4 | `/v1/agent/{answer,approval,interrupt,steer}` | Go 代理循环（`internal/agent` + `internal/llm`），默认路径 |
| 5 | `/v1/agents/dispatch` | `RunSubagent` 进程内委派（同步；后台委派明确不支持） |
| 6 | `/v1/context/condense` | `internal/context` 压缩，接入循环（`compaction` 事件） |
| 7 | `/v1/internal/session/title` | Go 本地生成（`llm.TitleRuntime`） |
| 8 | `/v1/tools` | Go 工具目录（`internal/tools`），20 个工具 |
| 9 | `/v1/kb`（列表/详情/创建/更新/删除/文档） | Go 本地实现（`kb_*_local.go`） |
| 10–11 | `/v1/checkpoints/{restore,gc}`、`/v1/checkpoints/{index,patch}` | Go 本地（plain + git 双后端） |
| 12–13 | `/v1/internal/market/{fetch,kb-import}` | Go 本地（`market_fetch_local.go` 等） |
| 14 | `/v1/internal/shadow/active-root` | Go 本地（`shadow_active_root.go`） |
| 15 | `/info` | 已退出使用面：监控面板改 `engine` 词条，纯 Go 模式标 `go-only` |
| 16 | `/internal/diagnostics/extensions` | 未移植（`internal/plugins` 有扫描逻辑，未接线） |

**仍走代理、没有本地实现**的路径会返回 `503 engine_not_configured`（未配置引擎）
或 `503 engine_unreachable`（配置了但连不上）。这两类**不再是 500**——
依赖不可用不等于服务器故障。

## 4. 关键决策（含被推翻的判断）

| 议题 | 决定 | 理由 |
|---|---|---|
| 迁移范围 | `python-engine` + `desktop-local` + `sandbox-service/service.py` + `migrations/*.py`；`pageindex-service` 不含 | pageindex 依赖第三方 `pageindex==0.4.4`（纯 Python SDK），无 Go 等价物 |
| `pageindex-service` 归宿 | 保留 Python，首次用知识库时按需下载 `runtime-python` | 重写它等于重写那个 SDK |
| 离线要求 | 本地栈全离线；只有调模型需要网络 | — |
| PG/Redis 形态 | 二进制随包，Go 直接 initdb / 启动 / 停止 | 去掉首启下载与 Python 依赖 |
| 依赖政策 | 标准库优先；新增第三方 Go 库逐条批准 | — |
| 引擎删除时机 | **先让 Go 成为默认路径，再删** | 见下方"被推翻的判断" |

### 被推翻的判断（值得记住的三个）

1. **删除顺序**：原计划"先删引用、最后删目录"是错的。那些管理面标签当时**是准确的**
   （引擎确实还在跑），先删等于谎报现状。正确顺序是"先切默认路径→再删"。

2. **建库靠谁**：一直以为"静态 SQL 已随包"就够了。端到端冒烟才发现
   `migrations/sql/*.sql` **没有执行者**——`schema_version.go` 只解析 Alembic 的
   `.py` 算 head，真正建表靠 `alembic upgrade head`（Python）。这是"安装包仍依赖
   Python"的真残留，补齐后才算删得掉。

3. **恒假的红灯**：`check_tool_policy_parity.py` 早已失效（读一个不存在的符号），
   却一直报 FAIL。曾拿它当"不许改策略表"的理由——那是偷懒。**永久红的检查比没有
   检查更糟**，它会掩盖真正的漂移。已改为"对照物不存在时明确 SKIP"。

## 5. 依赖矩阵（两种安装形态）

| 功能 | 完整包 | `-GoOnly` 包 |
|---|---|---|
| 聊天 / 工具 / 检查点 / 目标续跑 / 子代理 | ✅ | ✅ |
| 建库（静态 SQL）、PG、Redis | ✅ | ✅ |
| 知识库检索（pageindex） | ✅ | ❌ 需 `runtime-python` |

`-GoOnly` 的载荷只有四项：`migrations`（纯 SQL）、`pg`、`redis`、`zcode-plugins`。
`pythondeps_test.go` 把这条矩阵钉死，其中 `TestKnowledgeServiceRequiresPythonRuntime`
**恒为 true**——改成 false 的前提是完成 SDK 移植。

## 6. 体积账（实测）

| 项 | 数值 |
|---|---|
| 完整包（含 `desktop-local` + `pageindex-service` 源码） | 85.2 MB |
| `-GoOnly` 包 | **60.3 MB** |
| `-GoOnly` 载荷（未压缩） | 241.5 MB |
| 相比迁移前（71.0 MB 且 PG 靠首启下载） | 体积下降 24.7 MB，且不再需要任何 Python |

**与原目标 ≤40 MB 有差距，如实说明原因**：前端资产内嵌在 exe 里（去重后 ~111 MB 原始），
PG 二进制原始 53 MB。要降到 40 MB 需把前端改按需加载或把 PG 拆成可选组件——
那是产品决策，不在本次迁移范围。

## 7. 验证与 CI

质量门禁与构建流水线见 [ci.md](ci.md)（`ci.yml` / `wails-build.yml`）。

本地一条命令级别的检查：

```powershell
go build ./... ; go test ./internal/... ./cmd/... -count=1 ; gofmt -l internal cmd
python scripts/check_doc_links.py ; python scripts/check_doc_line_refs.py
python scripts/inventory_python_engine_refs.py --check
```

迁移相关的一次性证据（已记录在 git 历史的早期版本里，此处只留结论）：

- 空库 → Go 静态 SQL 建到 `0026_sessions_list_indexes` → `required tables verified count=9`
  → `/health` 200、`/v1/kb` 200、`/v1/tools` 200、`/v1/capabilities` 503。
- `internal/db` 的真库测试 `TestApplyStaticSQLOnRealDatabase`（需 `CHIRON_TEST_PG_DSN`）：
  建库 → 断言关键表 → 断言版本=head → 再跑一次幂等。

## 8. 已知残留与债务

| 项 | 说明 | 建议 |
|---|---|---|
| 真实模型未验证 | 整个迁移期间没有提供真实 LLM endpoint / key，所以"多轮对话、审批、中断、steer 在真实模型下的行为"**没有实测** | 提供一套 endpoint 后跑一轮端到端 |
| 空的 `python-engine/` 目录 | 内容已删（`git ls-files python-engine` 为 0），但目录对象被某进程当工作目录锁住，`rmdir` 要等它退出 | 进程退出后 `rd /q python-engine` |
| `json:"python_engine"` 字段名 | 对外 JSON 契约，前端按此读取；语义已变为"运行时统计"（`mode=go-only`） | 改名需前端同步发版 |
| `PYTHON_ENGINE_ADDRESS` 环境变量名 | 同样是既有契约，保留 | 同上 |
| `/internal/diagnostics/extensions` | 未移植 | 需要时接 `internal/plugins` |
| 子代理后台委派 | 明确不支持（返回错误），同步委派可用 | 需要时补运行存储 + 进度查询 |
| `prune_refs`（检查点 GC） | 返回 `ref prune not implemented in Go yet` | — |
| `golangci-lint unused` 7 条 | 全在本迁移未触碰的文件（auth / code_store / instance_identity / media / oauth_profiles / im.cards / market.external），各属独立功能 | 独立清理，别顺手删 |
| `check_comment_hygiene.py` 既存 error | 注释分隔线一类，已作为 CI 非门槛项 | 债务清理完再收紧 |

## 9. 风险

1. **office/pptx 与 typst 渲染**：Go 侧无等价库，前端 wasm 只能覆盖预览，导出/转换可能降级。
2. **`pageindex-service` 仍是 Python**：知识库检索依赖首次按需下载的 `runtime-python`；
   未下载时必须给出明确降级提示，而不是笼统报错。
3. **PG 内置的许可与体积**：PostgreSQL License（可再分发），原始 53 MB。
4. **CI 的 Go 工具链**：`go.mod` 要求 `go 1.26.6`。runner 上没有该版本时 `setup-go`
   会失败——这是故意的（更旧工具链会带已知 stdlib CVE）。

## 附录 A 设计约束（仍然有效）

1. **handler 树只构建一次**：`ServeMux` 重复 pattern 会 panic；本地/远程两态共享同一实例。
2. **双通道**：本地模式不开监听端口，但网关仍分配端口供回调（`GATEWAY_INTERNAL_URL`）。
3. **498 条路由三档桥**：httptest 桥 / 流式 `Write` 回调 / SSE-WS。
4. **只交付 Windows 壳**，非 Windows 走降级分支。
5. **能力缺口 G5/G6/G8**：Wails 与 Electron 在若干窗口能力上不等价，已在壳层做替代实现。
6. **方法论**：实现序=拓扑序、删除序=反向拓扑；先定口径再数数；
   纯函数要读透"它假设调用方已经做了什么"。
7. **已证伪的旧判断**：Wails 不需要 CGO；`dist` 全量嵌入可行。

## 附录 B 文档变迁

| 文件 | 现状 |
|---|---|
| `plans.md`（本文件） | 计划与现状来源；P7-1..P7-5 全部并入 §1/§2/§3/§5 |
| `architecture.md` | 当前实现：进程模型、依赖方向、对话路径、本地栈、建库、检查点 |
| `development.md` | 本地开发与提交前检查 |
| `configuration.md` | 环境变量分组与枚举方法 |
| `troubleshooting.md` | 按现象排障 |
| `release.md` | 版本号、发布步骤、产物、回滚、发布限制 |
| `ci.md` | CI/CD 流水线、本地等价命令、已知约束 |
| `contributing.md` | 分支与提交、代码与文档约定、已知坑 |
| P0–P6 时期的 15 份计划文档 | 已删除（历史在 git）；约束进附录 A |
| 旧 `inventory-*.md` | 清单已过期；结论并入 §3 |

逐轮施工记录（P7-3 逐条路径、P7-4 十二步、P7-5 每一步的取证与踩坑）
保留在 git 历史中本文件的 v2 版本里——**代码与测试是它的最终产物**，
文档本身不该继续膨胀。
