# P6 未接线清单：哪些实现了但没启用

> 第 231 轮。这份文档回答一个比「还差多少行」更有用的问题：
> **哪些代码写完了，但运行路径上走不到。**

## 一、先纠正一个我自己写错的判断

第 216–230 轮我反复说「组装层（`main.py` 的 2352 行 FastAPI assembly）尚未迁移」，
并据此把大量模块归为「等组装层」。

**这个判断是错的。** 本轮核实 `cmd/chiron/main.go`（530 行）发现服务端组装
相当完整：

```go
router, err := db.NewDatabaseRouter(ctx, cfg.PostgresDSN, cfg.PostgresReadDSNs, poolCfg)
redisClient, redisErr := db.NewRedisClient(redisCfg)
atomicRedis = db.NewAtomicRedis(redisClient)
auditSink := db.NewDefaultAuditSink()
go func() { _ = db.NewAuditConsumer(db.Redis, auditSink.Handle).Start(lifecycleCtx) }()
eventHub = broadcast.NewHub(db.Redis)
pythonClient = engine.NewPythonClientWithTimeout(cfg.PythonEngineTimeout, addrs...)
fileStore, err := storage.NewStore(cfg.StorageBackend, ...)
sessionMgr = session.NewManager(db.Pool, db.Redis)
router = api.NewGatewayRouter(lifecycleCtx, cfg, pythonClient, eventHub, sessionMgr, atomicStore, atomicRedis)
```

Postgres 主从、Redis、审计消费者、广播、存储、会话、路由——**全在**。

`cmd/` 下已经五个可执行程序：

| 程序 | 行数 |
|---|---|
| `cmd/chiron`（服务端） | 530 + 110 |
| `cmd/chiron-acp` | 623 |
| `cmd/chiron-cli`（10 个文件） | ~1200 |
| `cmd/chiron-desktop`（Wails 壳） | 253 + 313 |

## 二、真实状态：双引擎并存，Go 侧是「第二实现」

```
pythonClient = engine.NewPythonClientWithTimeout(cfg.PythonEngineTimeout, addrs...)
```

这一行是关键。`internal/api` 里 **39 个文件、227 处**调用 `pythonClient`：

```
28  gateway_router.go      15  deps_admin.go        14  routes_proxy.go
13  admin_extras.go        12  system_handler.go    11  skill_handler.go
11  jobs_handler.go        10  openai_compat.go      8  plugin_oauth.go
 7  session_branch.go       6  conversation.go       6  diagnostics_summary.go
...
```

所以现在的架构是：

```
HTTP 请求
  → Go 服务端（路由、鉴权、DB、Redis、存储、会话）
      → 227 处转发 → Python 引擎（LLM 调用、工具执行、技能、知识库…）
```

而 Go 侧**已经实现了这些的第二份**：

| Go 包 | 行数 | 对应 Python | 状态 |
|---|---|---|---|
| `internal/gateway` | 5 694 | `gateway/` 3 703 | 实现完整，**`Orchestrator` 从未实例化** |
| `internal/tools` | 14 908 | `tools/` 14 657 | 实现完整，通过 API 暴露但执行仍走 Python |
| `internal/skill` | 5 767 | `skill/` 2 026 | 实现完整，`skill_handler` 仍转发 |
| `internal/knowledge` | 2 881 | `knowledge/` 1 982 | 实现完整 |
| `internal/core` | 4 782 | `core/` 2 834 | 实现完整（纯逻辑，无外部依赖） |

**这才是 P6 剩余工作的真实地图：不是「缺代码」，是「没切换」。**

## 三、因此「未接线」分成三类

### A 类：有能力，缺一个实例化

`gateway.Orchestrator` — 290 行 + `ops.go` 343 行的完整编排器：

- 构造点：**0 处**（`Orchestrator{` 与 `NewOrchestrator` 在非测试代码里零命中）
- 回调 `OnUsage` / `OnError` / `OnSpanStart` / `OnSpanEnd`：**从未被设置**

后果：`monitor` 的 `IncLLMCall` / `IncLLMError` / `RecordLLMDuration`
从未被调用，管理后台看到的 LLM 调用数与错误数**永远是 0**。

第 223 轮写了 `api.AttachGatewayMonitor(orchestrator)` 把它接上并测通
（6 个用例），但**组装层还没有 Orchestrator 可传**。

### B 类：实现了完整功能，调用方在 Python 侧

这些不是包装、是真实现，删掉要重写：

| 位置 | 功能 | 为什么没接 |
|---|---|---|
| `api:codeStore` + `redisCodeStore` | 验证码存储（8 件事） | 发码/校验在 `api/auth.py` |
| `api:recordToolCall` 链 | 工具调用落库 | 工具执行在 Python |
| `api:maskPhone` | 手机号脱敏 `138****78` | 登录响应在 Python |
| `api:localDataDirKey` | 数据目录稳定键 | 实例标识在 Python |
| `api:assetObjectKey` | 媒体存储对象键 | 媒体 CRUD 在 Python |
| `auth:buildAuthURL` | OAuth 授权地址 | OAuth 流程在 Python |
| `im:sendApproval` | 审批消息（QQ 内联键盘） | IM 卡片在 Python |

`code_store.go` 第 224 轮加了 12 个用例（含 `db.RedisClient` 的 mock），
所以它有测试覆盖但仍然无调用方。

### C 类：写了一半，缺设计决策

**`market.RemoteFetcher.verify`**（ed25519 签名验证）：

- 完整实现：查信任密钥 → base64 解码 → `ed25519.Verify`
- `fetchAndParse` 做的是**存在性检查**：

```go
items[i].Signed = items[i].Signature != nil
if !items[i].Signed { unsigned++ }
if unsigned > 0 { warns = append(..., Warning{Reason: "unsigned_items"}) }
```

一个带 `"signature": {"key_id":"x","value":"y"}` 的条目会被标成
`Signed: true`——**哪怕签名是随便编的**。`trustedKeys` 从未被读取。

没接的原因：`Item.Signature` 是每个条目的签名，而 `fetchAndParse` 只有
整份文档的 `raw`。要验单个条目需要拿到该条目的原始 JSON 片段——
`parseRemoteItem(raw json.RawMessage, ...)` 里的 `raw` 正好是它，但没向上
传递。接线要先改它的返回或给 `Item` 加未导出字段。**digest 算错会让所有
验证失败**，所以这是设计决策不是顺手改动。

补充：`python-engine` 没有 market 目录，也没有任何 ed25519 用法。**这不是
迁移遗漏，是 Go 侧新写但未完成的能力。**

## 四、`golangci-lint --enable=unused` 的现状

从 79 降到 **10**（第 224–230 轮，减 87%）：

```
code_store.go        codeStore 接口（文件头注释）
tool_handler.go      toolOutputMaxBytes / truncateToolOutput / recordToolCall
                     ← 传递性：recordToolCall 未被调用
market/external.go   RemoteFetcher.verify
五个业务实现（maskPhone / localDataDirKey / assetObjectKey /
              buildAuthURL / sendApproval）
```

**这 10 个都不该删**——它们是「已实现、未启用」的完整功能。

52 个已删除的分三类：薄包装（`return json.Unmarshal(...)` 这类）、
重复实现（`nullableStr` 写三遍）、测试辅助放错文件（`remoteExecOnce`
在非测试文件里）。

## 五、要切换需要做什么

按依赖顺序，切换一个模块需要三步：

1. **组装层构造它**（如 `NewOrchestrator(selector, cache, budget, keys)`）
2. **接上回调/指标**（`AttachGatewayMonitor`）
3. **把 `api` 里对应的 `pythonClient` 调用改成 Go 实现**

第 3 步是主体工作量：227 处调用分布在 39 个文件。每处的风险不同——
读路径（列表、详情）风险低，写路径（创建、更新、删除）风险高。

**没有一步能靠「继续迁移行数」完成。** 这是一个开关切换，不是补代码。

## 六、给下一轮的判断依据

看到「某函数 unused」时，先判断它属于哪一类：

- **A 类**（缺实例化）→ 写接线函数 + 测试，等组装层
- **B 类**（调用方在 Python）→ 加注释说明，不删
- **C 类**（缺设计决策）→ 记录决策点，不硬接
- **包装/重复/放错地方** → 删

第 224–230 轮删掉的 52 个全是最后一类。剩下 10 个是第一到第三类。
