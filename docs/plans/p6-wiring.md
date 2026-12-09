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

## 七、切片可行性验证（第 232 轮）

上一节说切换的第 3 步是「把 `api` 里对应的 `pythonClient` 调用改成 Go 实现」。
本轮实际验证了三个候选，结论一正两负。

### 先看调用形态的分布

`internal/api` 里 `pythonClient` 的方法调用共 **82 处**、13 个方法：

```
28  PostJSON        25  GetJSON        11  ForwardRequest
 4  DeleteJSON       3  IsConnected     2  StaticAddresses
 2  PutJSON          2  HealthCheck     1  PostResponse
 1  PostStreamResponse  1  PatchJSON    1  RunSSE
 1  GetText
```

只读的 `GetJSON` 有 25 处，是最低风险的候选。

### 候选一：`tool_handler.go:43` 的 `/v1/tools` —— **不可切**

`ListTools` 现在这样做：

```go
if h.python != nil && h.python.IsConnected() {
    if err := h.python.GetJSON(r.Context(), "/v1/tools", &py); err == nil { ... }
    else { slog.Warn("tool list: python fallback failed", "error", err) }
}
OK(w, map[string]interface{}{"tools": result})
```

Python 断开时返回**空数组**，没有 Go 原生回退。看起来是个明显的改进点。

但核实 `internal/tools`（14 908 行）后发现：它**没有工具定义表**。

```go
// internal/tools/discovery.go
type ToolFetcher func() ([]map[string]any, error)

type ToolDiscovery struct {
    mu       sync.Mutex
    cache    map[string]map[string]any
    fetcher  ToolFetcher          // ← 定义由外部注入
    ...
}
```

`ToolDiscovery` 从**注入的 fetcher** 拉工具定义并缓存——也就是说**工具定义来自 Python**。

`internal/tools` 实现的是**运行时策略框架**：沙箱隔离、SSRF 白名单、输出截断、内联代码检测、结果落盘。这些是「拿到工具之后怎么安全执行」，不是「有哪些工具」。

**结论：工具定义与实现都在 Python 侧，Go 侧无法独立列出工具。**

这是本轮最重要的负面结果：它说明「Go 侧有这个包」≠「能替代这个调用」。
`tools` 包 14 908 行看起来比 Python 的 14 657 行还多，但它覆盖的是不同的东西。

### 候选二：`skill_handler.go:197` —— **不可切**

看代码是一个 GET/POST/PUT 都转发的**通用代理**：

```go
switch r.Method {
case "GET":
    err = h.python.GetJSON(r.Context(), path, &result)
case "POST", "PUT":
    ...
    err = h.python.PutJSON(...) / PostJSON(...)
}
```

路径是 `strings.TrimSuffix(r.URL.Path, "/")` 原样转发。它不区分技能列表、详情、
安装、注册——所以没有「一个端点」可以单独替换。

### 候选三：`im_profile_bindings.go:110` 的技能目录 —— **可切**

这段只需要技能的 **name 列表**：

```go
target := "/v1/skills?user_id=" + url.QueryEscape(claims.UserID) + ...
var out struct{ Skills []struct{ Name string `json:"name"` } `json:"skills"` }
if err := h.python.GetJSON(ctx, target, &out); err != nil { return nil, ... }
for _, skill := range out.Skills {
    if name := strings.TrimSpace(skill.Name); name != "" {
        catalog.skills[name] = struct{}{}
    }
}
```

Python 侧 `/v1/skills` 的实现是：

```python
store = _store_for(user_id, tenant_id)
skills = store.list()
return {"skills": [_skill_payload(s) for s in skills], "count": len(skills)}
```

而 `SkillStore.list()`：

```python
def list(self) -> list[SkillDef]:
    self._warnings = []
    seen: dict[str, SkillDef] = {}
    for skill, scope in self._iter_search():
        if skill.name not in seen:
            _apply_scope_origin(skill, scope)
            seen[skill.name] = skill
    return [seen[k] for k in sorted(seen)]
```

**数据源是文件系统，不是数据库。**

Go 侧能力齐备：

```go
func ResolveSkillRoots(root string, tenantID int64, userID, scope string) (SkillRoots, error)

type SkillRoots struct {
    Write      string        // 可写目录
    Search     [][2]string   // (目录, 作用域) 的优先顺序列表
    WriteScope string
}

func IterSkillDirs(root string) []string
func LoadSkillDir(skillDir string) (*SkillDef, error)
```

`Search` 那个 `[][2]string` 正是 Python `_iter_search()` 的「多根按优先级」，
`LoadSkillDir` 得到 `SkillDef`（含 `Name`），去重与排序在调用方两行就能补上。

**结论：这是第一个可以安全切换的切片**——同一数据源、同一语义、Go 侧能力完整。

### 但本轮不动代码

切换需要先证明「Go 的结果与 Python 一致」。验证需要：

1. 一个真实的技能目录（含用户层/租户层/共享层/内置层多个根）
2. 两边的 name 列表逐项对比

没有这个对比就改代码，等于把一个能工作的代理换成一个没验证过的实现。

**所以本轮只记录结论，不改代码。** 下一轮的第一步是搭那个对比：用临时目录造多根技能树，
让 Python 的 `store.list()` 与 Go 的 `ResolveSkillRoots + IterSkillDirs + LoadSkillDir`
各自输出 name 列表，逐项比对。

### 从三个候选得到的判断规则

判断一个 `pythonClient` 调用能不能切，看三件事：

1. **数据源在哪** —— 文件系统/Postgres/Redis 的可以直接切；由 Python 进程内状态提供的不能
2. **是不是专用端点** —— 通用代理（`routes_proxy.go`、`skill_handler.go` 那种）没有单点可换
3. **Go 侧有对应能力吗** —— 有包不等于有能力，要看它实现的是「数据」还是「策略」

`tools` 那条就是第 3 条的典型：包很大，但实现的是策略不是数据。
