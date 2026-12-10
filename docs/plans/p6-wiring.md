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

这一行是关键。`internal/api` 里 **30 个文件、173 次**引用 `pythonClient`（含注释），
其中 **75 行方法调用**、**18 处 `GetJSON` 调用点**（第 246 轮订正口径，见§十九）：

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
      → 18 处 GetJSON 转发 → Python 引擎（LLM 调用、工具执行、技能、知识库…）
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

第 3 步是主体工作量：18 处 `GetJSON` 分布在 30 个文件。每处的风险不同——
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

## 八、切片验证通过（第 233 轮）

上一节找到的技能目录切片，本轮补齐 Go 侧能力并做了跨语言对比。

### 补上的能力：单文件技能

核实 Python 的 `_iter_search` 时发现它**有两个来源**：

```python
for d, scope in self._roots.search:
    if not d.is_dir():
        continue
    for p in sorted(d.glob("*.skill.json")):        # ← 来源一
        try:
            yield self._load(p), scope
        except Exception as e:
            self._warnings.append(...)
    for skill_dir in iter_skill_dirs(d):            # ← 来源二
        try:
            yield load_skill_dir(skill_dir), scope
        except Exception as e:
            self._warnings.append(...)
```

**Go 侧只有来源二**（`IterSkillDirs` 只找 `SKILL.md` 目录）。

而且这两个 `.skill.json` 完全不是一回事：

    SkillSidecarSuffix = ".skill.json"   → `root/名字.skill.json`      一个完整技能
    SkillMetaFileName  = ".skill.json"   → `root/技能目录/.skill.json`  元数据覆盖

名字差一个前导点，语义完全不同。所以原样切换会**漏掉所有单文件技能**。

本轮补了两个函数（`internal/skill/loaddir.go`）：

```go
func IterSkillSidecarFiles(root string) []string
func LoadSkillSidecarFile(path string) (*SkillDef, error)
```

`LoadSkillSidecarFile` 对应 Python 的 `_load(p)`，16 个字段，三处细节：

1. `exec` 是**嵌套对象**，`ExecType` 与 `Source` 从它里面取；缺省 `exec_type` 是 `"prompt"`
2. `enabled` 与 `auto_inject` 缺省都是 **true**
3. `SourceDir` 取自 JSON 里的 `source_dir`，**不从文件路径推断**（源实现如此）

`Scope` 不在这里设——它由调用方按「这个文件来自哪个根」赋值，与 Python 的
`_iter_search` 在 yield 时带出 scope 一致。

12 个用例覆盖：只匹配直系子文件、裸名 `.skill.json` 跳过、不递归、根不存在、
16 字段全量解析、缺省值、name 缺失四种情形、非法 JSON、文件不存在、
`exec` 不是对象时退回缺省、`SourceDir` 不从路径推断、两种形式共存、
去重先出现者赢。

### 跨语言对比：逐项一致

造了一棵四根技能树：

    root-user:    alpha.skill.json（单文件） + beta/SKILL.md
    root-tenant:  alpha.skill.json（同名，应被忽略）
    root-shared:  gamma/SKILL.md
    root-builtin: delta/SKILL.md + broken/SKILL.md（name 与目录名不符）

Python 侧（`app.skill.skillmd` 的 `iter_skill_dirs` + `load_skill_dir` +
`Path.glob`，复现 `SkillStore.list()` 的逻辑）：

    count: 4
      alpha  [json] root-user     来自用户层的单文件
      beta   [md  ] root-user     来自用户层的目录
      delta  [md  ] root-builtin  来自内置层
      gamma  [md  ] root-shared   来自共享层
    warnings: 1
      broken/SKILL.md: frontmatter name 'wrong-name' must equal directory name 'broken'

Go 侧（`IterSkillSidecarFiles` + `LoadSkillSidecarFile` + `IterSkillDirs` +
`LoadSkillDir`，同样的遍历顺序）：

    count: 4
      alpha  [json] root-user      来自用户层的单文件
      beta   [md  ] root-user      来自用户层的目录
      delta  [md  ] root-builtin   来自内置层
      gamma  [md  ] root-shared    来自共享层
    warnings: 1
      broken/SKILL.md: frontmatter name "wrong-name" must equal directory name "broken"

**五项全部一致**：

| 项 | 结果 |
|---|---|
| 数量 | 4 = 4 |
| 名字 | alpha/beta/delta/gamma 同级同序 |
| 来源形式 | json / md 标记一致 |
| 所在根 | 四项各自一致 |
| 描述 | 中文描述逐字一致 |
| 去重优先级 | alpha 都取 user 层，tenant 层被忽略 |
| warning | 都是 1 条，同一技能同一原因 |

**唯一差异**是 warning 消息里的引号样式——Python 的 `%q`（其实是 f-string
里的 `{name!r}`）给单引号，Go 的 `%q` 给双引号。这是消息格式的细节，
不影响任何判定。

### 但本轮仍然没改 api 层

验证通过只说明「同样的树 → 同样的结果」。改成实际调用还差两件事：

1. **`api` 层怎么拿到 skill root** —— Python 的 `_store_for(user_id, tenant_id)`
   读配置，Go 侧要先确认 `cfg` 里有对应字段
2. **Python 不可用时的降级** —— 现在是「Python 断线就报错」，换成 Go 原生后
   这个分支要重新定义

这两件是切换本身的决策，不是实现。下一轮做。

### 从这次验证得到的经验

**先跑一遍对比，再决定改不改。** 如果按上一节的判断直接切换，会漏掉所有
单文件技能——而那正是「数据源相同」这个判断不够精确的地方：**都读同样的
目录，但枚举规则可以不同**。

对比脚本本身也踩了一个坑：`go run ./tmp/xxx` 的工作目录是仓库根，我一开始
写成 `filepath.Join("..", "..", "tmp", ...)`，结果 Go 侧返回 0 个技能而
Python 返回 4 个。差点误判成「实现有 bug」——实际是路径错了。

## 九、切片前的三个障碍（第 234 轮）

上一节说「改成实际调用还差两件决策」。本轮核实后：**决策都不难，但发现了
三个 Go 侧缺的东西**。

### 决策一：api 层怎么拿 skill root —— 不需要拿

Python 那边：

```python
def _store_for(user_id="", tenant_id=0, scope=""):
    return SkillStore(tenant_id=tenant_id, user_id=user_id, scope=scope)
```

`SkillStore.__init__` 的 `root` 参数默认 `None`，然后
`resolve_skill_roots(None, ...)` 走默认配置。也就是说**调用方不传 root**。

Go 的 `ResolveSkillRoots(root, tenantID, userID, scope)` 传空串同样走默认
（`SKILL_STORE_PATH` 环境变量，否则 `./data/skills`）。逐段对照：

| 步骤 | Python | Go |
|---|---|---|
| 显式 root | `search=((root, ROOT),)` | 同，`ScopeRoot` |
| 默认 base | `os.getenv("SKILL_STORE_PATH", DEFAULT_SKILL_ROOT)` | 同 |
| 身份段校验 | `_safe_segment` | `ValidateSkillIdentitySegment` |
| 无身份 → 全局共享 | `write=global_shared` | 同 |
| tenant scope 无 tid | `raise ValueError` | `return error` |
| search 顺序 | user → tenant → shared | **同** |
| write_scope 三支 | tenant / user / tenant | **同** |

**结论：`api` 层直接传空串即可，与 Python 行为一致。**

### 决策二：Python 不可用时的降级 —— 反而变好

现在是：

```go
if h.python == nil {
    return nil, fmt.Errorf("python engine unavailable, cannot verify skills")
}
```

换成 Go 原生后**不需要 Python**，这个分支可以去掉。Python 挂掉时技能校验
仍能工作——这是**可用性提升**，不是风险。

但 `catalog.tools` 那部分仍需要 Python（工具定义来自 Python，见第七节），
所以那个分支保留。效果是：Python 挂掉时 tools 校验失败、skills 校验通过。

### 但发现了三个缺口

#### 缺口一：`ResolveSkillRoots` 不追加内置源（本轮已补）

Python 的 `resolve_skill_roots` 每个 return 点都用 `_with_builtin_source(search)`
包一层：

```python
def _with_builtin_source(search):
    for root in builtin_skill_roots():
        search.append((root, SCOPE_BUILTIN))
    return search
```

Go 的 `ResolveSkillRoots` **从未调用** `BuiltinSkillsRoot()`——虽然那个函数
就在同一个包里。

后果：Go 的 search 只有 user/tenant/shared 三层，**没有内置技能**。原样切换
会让所有内置技能消失。

本轮补了 `withBuiltinSource(search)`，两个 return 点都套上（显式 root 那个
不套——源实现如此，`if root: return` 直接返回）。

8 个用例覆盖：内置追加在末尾、有用户身份时顺序是 user→tenant→shared→builtin、
显式 root 不追加、没有内置目录时不追加、路径重复时不重复追加，以及
`withBuiltinSource` 自身的三个边界（空列表、追加到末尾、已存在）。

#### 缺口二：`ResolveSkillRoots` 不追加插件技能根（未补）

Python 的 `builtin_skill_roots()` 返回**多个**根：

```python
def builtin_skill_roots() -> list[Path]:
    override = os.getenv(BUILTIN_SKILLS_ENV, "").strip()
    roots = []
    base = builtin_skills_root()
    if base is not None:
        roots.append(base)
    if not override:
        from app.plugins.zcode_packages import enabled_skill_roots
        roots.extend(enabled_skill_roots())    # ← 插件提供的根
    # 按 resolve 后的路径去重
```

Go 侧有对应能力：`plugins.EnabledZcodeSkillRoots(root string) []string`。

但两点不同：

1. **它需要一个 `root` 参数**（zcode 包目录），Python 的 `enabled_skill_roots()`
   不接受参数、自己找位置
2. **它从未被调用**（只有定义和注释）

而且 `plugins` 与 `skill` **互不依赖**（本轮核实了两个方向的 import 都是零），
所以 `skill` 引用 `plugins` 不会循环。但需要先想清楚 `root` 从哪来——
那是配置项，`skill` 包不该知道。

**本轮没补这一块。** 它是切片的第二个前置条件，需要单独一轮做决策
（`skill` 是否接受一个「额外根提供器」参数，还是由 `api` 层组装）。

#### 缺口三：`EnabledZcodeSkillRoots` 自己也是孤岛

它导出了但零调用——`golangci-lint --enable=unused` 不报导出符号，所以
第 224–230 轮那轮清理没发现它。

这说明那轮的 unused 清理有个盲区：**只报了未导出的符号**。导出但无调用的
在库包里不报。缺口二和缺口三其实是同一件事的两面。

### 所以本轮的状态

| 项 | 状态 |
|---|---|
| 决策一（root 来源） | 已确定：传空串 |
| 决策二（降级） | 已确定：去掉 Python 依赖 |
| 缺口一（内置基础根） | **已补 + 8 用例** |
| 缺口二（插件技能根） | 未补，需决策 |
| 实际切片 | **未做** |

比上一轮更接近了，但还差一个决策。**不因为「差一点」就跳过验证直接改**
——那正是第 233 轮学到的教训。

## 十、额外根支持已就位，但切片又遇到第四个缺口（第 235 轮）

### 补上的：额外根参数

上一轮说「倾向方案是 skill 接受一个可选参数 ExtraRoots，由 api 层填好传进来」。
本轮照做了：

```go
func ResolveSkillRootsWith(
    root string, tenantID int64, userID, scope string, extraRoots []string,
) (SkillRoots, error)
```

`ResolveSkillRoots` 保持不变（等价于 `extraRoots=nil`）。`withBuiltinSource`
改成接受 `extraRoots`，内部用一个 `appendUniqueRoot` 处理去重与空串。

三条设计决定：

1. **额外根的作用域一律 `builtin`** —— 它们与内置技能同级，被用户/租户/
   共享层同名覆盖
2. **显式 root 时不追加额外根**（与不追加内置根同一道理）
3. **不做 `CHIRON_BUILTIN_SKILLS_PATH` 那个条件判断** —— Python 只在没有
   环境变量覆盖时才追加插件根，但「有没有插件根」由调用方决定，本包不该知道

5 个用例：额外根追加在内置之后（5 层顺序 tenant→shared→builtin→plugin1→
plugin2）、额外根与内置同级被前面覆盖、显式 root 忽略额外根、空列表与
`ResolveSkillRoots` 等价、重复或空的额外根被跳过。

### 两个测试期望写错了

第一版 `TestResolveSkillRootsWithExtra` 期望 4 层，实际 5 层。
`TestResolveSkillRootsWithDuplicateExtra` 期望 2 层，实际 3 层。

原因：`tenantID=0` 会经 `fmt.Sprint` 得到 `"0"`（**非空**），所以走的是
「有身份」分支，包含 tenant 层——`tenantSegment == ""` 那个「全局共享」
分支其实不可达。

这正是第 206 轮记录过的源实现特征。我写测试时忘了。

### 第四个缺口：zcode 包目录的默认值

`api` 层怎么拿到 zcode 根？查了之后：

```go
pluginHandler := NewPluginHandler(cfg, authenticator, pythonClient)
zcodePluginsHandler := NewZcodePluginsHandler(pythonClient)     // ← 只接 pythonClient
```

**`api` 层没有 zcode 包目录的配置。**

`plugins` 那边有：

```go
func ZcodeBundledRoot(defaultRoot string) string {
    override := strings.TrimSpace(os.Getenv(ZcodeBundledRootEnv))
    root := override
    if root == "" {
        root = defaultRoot
    }
    if root == "" {
        return ""        // ← 环境变量没设、默认值也没给，就是空
    }
    ...
}
```

所以 `ZcodeBundledRoot("")` 在没设 `CHIRON_ZCODE_PLUGINS_PATH` 时返回 `""`，
而 `EnabledZcodeSkillRoots("")` 的行为未定义（`LoadZcodePackages("", ...)`
拿空 root 会怎样，没核实过）。

Python 那边 `load_packages(root=None)` 会自己找默认位置（大概在包安装目录
附近）。Go 侧没有对应的「默认 zcode 包目录」定义。

**这是切片前的第四个缺口**，与前三个不同的是：它需要一个**新的配置项**，
而不是补一个函数调用。

### 所以本轮也没切片

| 项 | 状态 |
|---|---|
| 决策一（root 来源） | ✅ 传空串 |
| 决策二（降级） | ✅ 去掉 Python 依赖 |
| 缺口一（内置基础根） | ✅ 第 234 轮 |
| 缺口二（插件技能根） | ✅ 本轮：`ResolveSkillRootsWith` |
| 缺口三（`EnabledZcodeSkillRoots` 零调用） | ⏸ 切片时会自动解决 |
| 缺口四（zcode 默认目录） | ⏸ 需新配置项 |
| 实际切片 | ⏸ 未做 |

### 这条链说明的事

从第 232 轮决定切片到现在，每解决一个缺口就露出下一个：

```
「数据源相同」→ 发现枚举规则不同（单文件技能）
  → 补了 IterSkillSidecarFiles
「多根按优先级」→ 发现缺内置基础根
  → 补了 withBuiltinSource
「还缺插件根」→ 发现缺额外根参数
  → 补了 ResolveSkillRootsWith
「api 拿不到 zcode 根」→ 发现缺默认配置
  → 待做
```

四个缺口都不是「原来想错了」，而是**原来不知道有这些层**。每一次补完，
对「切换一个调用点」实际需要什么的理解就更准一层。

这也解释了为什么 P6 的剩余工作量按行数估算一直不准：**代码行数衡量的是
「写了多少」，而这些缺口衡量的是「接上了多少」**，两者没有换算关系。

## 十一、第一个切片完成（第 236 轮）

### 补上的：第四个缺口

Python 的默认 zcode 根来自：

```python
root = Path(__file__).resolve().parents[3] / "bundled" / "zcode-plugins"
```

`parents[3]` 就是仓库根（`__file__` 在 `python-engine/app/plugins/` 下）。
Go 编译成二进制后没有 `__file__`，所以新增了 `plugins.ResolveZcodeRoot()`，
三级查找：

1. **环境变量** `CHIRON_ZCODE_PLUGINS_PATH`（覆盖一切）
2. **可执行文件同级** `bundled/zcode-plugins`（部署后）
3. **当前工作目录** `bundled/zcode-plugins`（开发时，工作目录是仓库根）

可执行文件优先于工作目录：一个已部署的二进制不该因为恰好在仓库根下跑
就读到开发版的插件。

6 个用例：环境变量覆盖、环境变量指向不存在目录时返回空（**不回退**，
显式配错不该被默认值掩盖）、从工作目录找、全都不存在时返回空、
两个候选的结构、本仓库的 `bundled/zcode-plugins` 与 `manifest.json` 存在。

### 切掉的：`im_profile_bindings.go` 的 skills 部分

```go
// 改动前
if h.python == nil {
    return nil, fmt.Errorf("python engine unavailable, cannot verify skills")
}
target := "/v1/skills?user_id=" + url.QueryEscape(claims.UserID) + ...
if err := h.python.GetJSON(ctx, target, &out); err != nil { ... }
for _, skill := range out.Skills { catalog.skills[skill.Name] = struct{}{} }

// 改动后
extraRoots := plugins.EnabledZcodeSkillRoots(plugins.ResolveZcodeRoot())
roots, err := skill.ResolveSkillRootsWith(
    "", int64(claims.TenantID), claims.UserID, "", extraRoots)
for _, entry := range roots.Search {
    rootDir := entry[0]
    for _, path := range skill.IterSkillSidecarFiles(rootDir) { ... }
    for _, skillDir := range skill.IterSkillDirs(rootDir) { ... }
}
```

**`net/url` import 一并去掉了**——那个文件里 `url.QueryEscape` 只在这一处用。

### 端到端验证

用真实仓库跑：

```
zcode 额外根: 5 个
搜索层: 9 层
  [user]     data\skills\1\demo-user
  [tenant]   data\skills\1\_shared
  [shared]   data\skills\_shared
  [builtin]  market\skills
  [builtin]  bundled/zcode-plugins/visualize/0.1.2/skills
  [builtin]  bundled/zcode-plugins/design/0.8.0/skills
  [builtin]  bundled/zcode-plugins/skill-creator/0.1.0/skills
  [builtin]  bundled/zcode-plugins/browser-use/0.5.3/skills
  [builtin]  bundled/zcode-plugins/computer-use/0.6.6/skills

单文件技能 0 个，目录技能 15 个
去重后共 15 个技能:
  browser-use, computer-use, design, ponytail, ponytail-audit,
  ponytail-debt, ponytail-gain, ponytail-help, ponytail-review,
  requesting-code-review, skill-creator, systematic-debugging,
  test-driven-development, visualize, writing-plans
```

9 层里第 1–3 层在 `data/skills` 下（本仓还没建，所以是空的），第 4 层
`market/skills` 提供 6 个 `ponytail` 技能，后 5 层由 zcode 插件提供 9 个。

### 这是 P6 的第一个实际切换点

第 224–230 轮清理 unused 时发现「大量实现未接线」，第 231 轮把原因定位为
「双引擎并存：`api` 里大量转发给 Python」（当时记作 227 处，第 246 轮订正为 173 次引用 / 18 处 GetJSON），
第 232 轮挑出最低风险的候选，
第 233–235 轮补了三个缺口，本轮补第四个并完成切换。

**七个轮的准备工作换来一个调用点**。这个比例说明切换的成本不在写代码，
在**搞清楚每一层的行为**。

四个缺口里没有一个是我「想错了」，全部是**原来不知道有这些层**：

| 缺口 | 发现方式 |
|---|---|
| 单文件技能 | 读 Python 的 `_iter_search` |
| 内置基础根 | 逐段对照 `resolve_skill_roots` |
| 额外根参数 | 追 `builtin_skill_roots()` 的第二个来源 |
| zcode 默认目录 | 追 `load_packages(None)` → `bundled_plugins_root()` |

一处 `pythonClient` 调用背后有四层配置。这解释了为什么「按行数估算剩余
工作量」一直不准：**代码行数衡量「写了多少」，缺口衡量「接上了多少」**。

### 剩下 226 处

`internal/api` 里 `GetJSON` 调用点从 25 处降到 24 处（本轮只切了
`GetJSON` 的那一处）。剩下的 226 处里：

- `GetJSON` 剩 24 处，其中 `deps_admin.go`(5)、`diagnostics_summary.go`(3)、
  `interactions.go`(2)、`jobs_handler.go`(2) 等都是 Python 侧独有的逻辑，
  Go 侧没有对应能力
- `PostJSON`(28) / `ForwardRequest`(11) 是写路径与通用代理，风险更高
- `ToolDiscovery` 那条（`/v1/tools`）明确不可切（工具定义来自 Python）

**下一个候选**：`im_profile_bindings.go:86` 的 `/v1/tools`——不行，那也一样
不可切。真正可切的候选需要重新找：找「Go 侧有数据源」的只读端点。

## 十二、第二个切片：zcode 插件列表（第 237 轮）

### 为什么这个比第一个简单

第一个切片（技能列表）要补四个缺口才敢动。这个不用——因为 Python 侧的实现
就是一行：

```python
@router.get("/v1/plugins/zcode")
async def zcode_plugin_packages(request: Request) -> dict[str, Any]:
    verify_gateway_key(request)
    from app.plugins.zcode_packages import package_descriptors
    return {"packages": package_descriptors()}

def package_descriptors(root: Path | None = None) -> list[dict[str, Any]]:
    return [pkg.descriptor() for pkg in load_packages(root)]
```

而 Go 侧 `plugins.ZcodePackage.Descriptor()` 已经存在，字段一一对应：

| Python `descriptor()` | Go `Descriptor()` |
|---|---|
| `name` / `version` / `license` | 完全相同 |
| `license_status` / `tier` | 完全相同 |
| `skills` / `commands` / `sha256` | `nullableString(...)`（空 → null） |
| `mcp` / `ui` | `!= nil`（**bool**） |
| `ui_meta` | `p.UI`（**内容**） |
| `loadable` / `blocked_reason` / `load_error` | 完全相同 |

`load_packages(None)` → `bundled_plugins_root()`，正是第 236 轮做的
`ResolveZcodeRoot()`。

所以切换是：

```go
root := plugins.ResolveZcodeRoot()
packages := plugins.LoadZcodePackages(root, plugins.ZcodeVerifyOptions{Verify: true})
items := make([]map[string]any, 0, len(packages))
for _, pkg := range packages {
    items = append(items, pkg.Descriptor())
}
OK(w, map[string]any{"packages": items})
```

`h.python == nil` 的检查去掉了——这个端点的数据源是 `bundled/zcode-plugins`
下的文件，不是引擎进程状态。

### 端到端验证

```
packages: 9
  visualize      v0.1.2    tier=skill           loadable=true   skills=skills
  design         v0.8.0    tier=skill           loadable=true   skills=skills
  skill-creator  v0.1.0    tier=skill           loadable=true   skills=skills
  pdf            v0.2.11   tier=skill+mcp+ui    loadable=false  skills=<nil>
  documents      v0.2.10   tier=skill+mcp+ui    loadable=false  skills=<nil>
  presentations  v0.2.10   tier=skill+mcp+ui    loadable=false  skills=<nil>
  spreadsheets   v0.2.10   tier=skill+mcp+ui    loadable=false  skills=<nil>
  browser-use    v0.5.3    tier=skill+native    loadable=true   skills=skills
  computer-use   v0.6.6    tier=skill+native    loadable=true   skills=skills
```

**这组数字交叉验证了第 236 轮的技能枚举**：上一轮得到 5 个 zcode 技能根
（visualize / design / skill-creator / browser-use / computer-use），
正是本轮 9 个包里 `loadable=true` 且 `skills` 非空的那 5 个。4 个
`loadable=false` 的包（pdf / documents / presentations / spreadsheets）
没有 skills 字段，所以不在技能枚举里。

两条独立路径得到互相印证的结果——这是切片正确性的最强证据。

### 累计

| 轮次 | 动作 | `pythonClient` 调用数 |
|---|---|---|
| 236 前 | — | 227 |
| 236 | 技能列表改 Go 原生 | 226 |
| 237 | zcode 插件列表改 Go 原生 | **225** |

### 下一个候选

三个 `GetJSON` 已切两个，还差 `zcode_plugins_handler.go:44` 的
`/v1/commands`——它走 Python 的 `command_descriptors()`。

需要核实 Go 侧有没有对应能力。`internal/plugins` 里有 `zcode.go`，
`command_descriptors()` 对应的是 `zcode_commands.py`。如果 Go 侧没迁过
那个模块，就不是「切片」而是「要先迁移」。

**这就是判断规则第 3 条的用法：有包不等于有能力，要看它实现的是哪部分。**

## 十三、第三个切片：插件命令列表（第 238 轮）

### 能力已齐全，所以只用了几个工具调用

`zcode_plugins_handler.go:44` 的 `/v1/commands` 走 Python 的
`command_descriptors()`。核实 Go 侧发现 `plugins.ZcodeCommandDescriptors`
已经存在，`LoadZcodeCommands` 与 `load_commands` 逐段一致：

| 步骤 | Python `load_commands` | Go `LoadZcodeCommands` |
|---|---|---|
| 遍历包 | `load_packages(root)` | `LoadZcodePackages(root, ...)` |
| 过滤 | `if not package.loadable: continue` | `if !pkg.Loadable() { continue }` |
| 命令目录 | `_commands_root(package)` | `ZcodeCommandsRoot(pkg)` |
| 文件枚举 | `_command_files`（`rglob("*.md")` 排序） | `ZcodeCommandFiles` |
| 名字 | `_command_name` | `ZcodeCommandNameFromPath` |
| 解析 | `parse_command_text` | `ParseCommandText` |
| 去重 | `seen` 集合，先出现者赢 | 同 |
| 坏文件 | 记 warning 后 continue | continue |

`ZcodeCommand.Descriptor()` 的 8 个字段与 `command.descriptor()` 一一对应。

切换本身只有两行（去掉 `h.python == nil` 检查，改成
`plugins.ZcodeCommandDescriptors(plugins.ResolveZcodeRoot())`）。

### 但端到端返回 0 个命令

```
commands: 0
```

核实了才发现这是**对的**：`bundled/zcode-plugins/manifest.json` 里所有 9 个
包的 `commands` 字段都是 `null`，包目录下也没有 `commands` 子目录。Python
的 `command_descriptors()` 同样返回 0。

**「空集一致」证明力不足**——它只说明两边都没东西，没验证到解析逻辑。

### 所以补了一个解析器对比

造了 5 个命令文本，两边各自解析后走 `Descriptor()` 序列化，逐字段比对：

```
[OK] body-only-desc        (8 字段)
[OK] inline-shell-rejected (2 字段，错误)
[OK] no-desc-no-body       (2 字段，错误)
[OK] shell-block-rejected  (8 字段)
[OK] with-frontmatter      (8 字段)
差异项：0 / 5
```

覆盖的边界：

- **with-frontmatter**：`description` / `argument-hint` / `skills: [alpha, beta]`
- **body-only-desc**：没有 frontmatter 的 description 时取正文第一行
- **no-desc-no-body**：两者都没有 → 报错
- **inline-shell-rejected**：内联 `` !`ls` `` → 报错
- **shell-block-rejected**：```` ```bash ```` 块 → **通过**（这个 case 我名字起错了，
  源实现只拒内联 shell，不拒 fence 块）

### 一次对比方法的偏差

第一版对比直接读 `cmd.Skills` 字段，得到两处差异：

```
body-only-desc:        skills: py=[] go=None
shell-block-rejected:  skills: py=[] go=None
```

原因是 Go 的 `ZcodeCommand.Skills` 在没解析到 skills 时是 `nil` 切片，JSON
序列化成 `null`；Python 是空列表 `[]`。

但 `Descriptor()` 里做了：

```go
skills := make([]string, len(c.Skills))
copy(skills, c.Skills)
```

所以 **API 端点输出的永远是 `[]` 而不是 `null`**。改用 `Descriptor()` 对比后
差异归零。

**教训**：跨语言对比要看「端点实际输出什么」，不是「结构体字段是什么」。
`nil` 切片与空列表在 Go 里行为不同，但在 JSON 里应该一致——这需要序列化
那一层来保证。

### 累计

| 轮次 | 动作 | `pythonClient` 调用数 |
|---|---|---|
| 236 前 | — | 227 |
| 236 | 技能列表 | 226 |
| 237 | zcode 插件列表 | 225 |
| 238 | 插件命令列表 | **224** |

### 三个切片用了三种不同的难度

| 切片 | 难度 | 原因 |
|---|---|---|
| 技能列表 | 补 4 个缺口 | Python 有分层的根解析，Go 只迁了一半 |
| zcode 插件列表 | 补 1 个缺口 | 能力已齐，只缺默认目录 |
| 插件命令列表 | 零缺口 | 能力与默认目录都已就位 |

**难度差别不在端点复杂度，在「Go 侧的对应实现迁到了哪一层」。**

## 十四、重新给剩余候选分级（第 239 轮）

### 先修正了一个扫描假阳性

第一遍扫剩余 `GetJSON` 得到 25 处，但其中 3 处（`/v1/skills`、
`/v1/plugins/zcode`、`/v1/commands`）是**我在注释里写的对比代码**——
切片时把原实现留在注释里说明改了什么。

排除以 `//` 开头的行后是 **22 处**。

### 按「Go 侧迁到哪一层」分级

| 端点 | Go 侧能力 | 级别 |
|---|---|---|
| `/v1/plugins/builtin` | `BuiltinPlugins` / `AvailableBuiltinPlugins` | **A：可切** |
| `/v1/system/egress-capability` | `isolation.BuildEgressCapability` | **A：可切** |
| `/v1/internal/knowledge-runtime` | `knowledge.HealthCheck` / `InterpretProbe` | **B：需核实** |
| `/v1/tools` ×2 | `ToolFetcher` 由 Python 注入 | C：不可切 |
| `/info` | 引擎进程信息 | C |
| `/internal/deps/*` ×5 | 依赖管理 | C |
| `/internal/diagnostics/tables` | 无对应 | C |
| `/v1/system/browser-status` | 无对应 | C |
| jobs ×2 | 只有 `IsTerminalJobStatus`（判定函数，非列表） | C |
| 通用代理 ×3 | 无单点 | 不可切 |

**A 级两个，B 级一个，其余是 C 或不可切。**

## 十五、第四个切片：内置插件列表（第 239 轮）

### 结构对不上，但字段能对上

Python 的输出是手拼的 8 字段，其中 `available` 是算出来的：

```python
async def builtin_plugin_list(request):
    available = {p.name for p in available_builtin_plugins()}
    items = []
    for plugin in builtin_plugins():
        items.append({
            "name": plugin.name, "command": plugin.command,
            "args": list(plugin.args), "description": plugin.description,
            "version": plugin.version, "read_only": plugin.read_only,
            "available": plugin.name in available,
            "install_hint": plugin.install_hint,
        })
    return {"plugins": items}
```

Go 的 `BuiltinPlugin` 有那些字段（还多了 `Env` / `DenyTools`），但**没有
`Descriptor()` 方法**。

所以这里不新增 `Descriptor()`——`available` 是上下文相关的（要看 PATH），
放进 `Descriptor()` 会让它需要参数。改为在 `api` 层手拼，与 Python 的结构
一致。

### 一个类型不匹配

`plugins.LookPath` 的定义是：

```go
type LookPath func(command string) (string, bool)
```

而 `exec.LookPath` 是 `func(string) (string, error)`。**语义相同但签名不同**
——`plugins` 用 `bool` 表达「找不到」，标准库用 `error`。

所以需要一个适配器：

```go
lookPath := plugins.LookPath(func(command string) (string, bool) {
    path, err := exec.LookPath(command)
    if err != nil {
        return "", false
    }
    return path, true
})
```

直接 `plugins.LookPath(exec.LookPath)` 编译失败——Go 不允许在不同签名的
函数类型之间转换。

### 一个已知差异写进了注释

Python 从应用配置读 XERJ 地址：

```python
url = (getattr(settings, "xerj_mcp_url", "") or "").strip() or XERJ_DEFAULT_URL
```

Go 侧我读环境变量 `XERJ_URL`（与 `plugins.XerjURLEv` 常量一致），空则用
`XerjDefaultURL`。

**两者都空时结果相同**（都用默认 `http://127.0.0.1:9200`）；只有在配置
文件里设了而环境变量没设时才不同。要完全对齐需要把 `xerj_mcp_url` 那个
配置项也迁过来——那是独立的一件事，写进注释了。

### 严格字段对比：0 差异

两边各自输出 JSON 后逐字段比对：

```
Python: 1 个   Go: 1 个
字段差异：0
```

内容是 XERJ 插件：`args: ["mcp", "--disable-feedback"]`、
`read_only: true`、`available: true`、`version: ""`。

### 累计

| 轮次 | 动作 | `pythonClient` |
|---|---|---|
| 236 前 | — | 227 |
| 236 | 技能列表 | 226 |
| 237 | zcode 插件列表 | 225 |
| 238 | 插件命令列表 | 224 |
| 239 | 内置插件列表 | **223** |

### 剩下 1 个 A 级候选

`isolation_settings.go:297` 的 `/v1/system/egress-capability`，对应
`isolation.BuildEgressCapability`。下一轮核它的字段。

那之后 A 级就空了——剩下的全是 C 级（Go 侧没有对应能力，要先迁移）和
不可切（通用代理、Python 定义的运行时状态）。

## 十六、第五个切片：出站能力判定（第 240 轮）

### 结构逐行对应，但差一个字

Python 的 `egress_capability()` 与 Go 的 `BuildEgressCapability()` 是同一
套逻辑两个写法：`enforced` 分支 4 字段（无 `limitation`）、`cooperative`
分支 5 字段。Go 侧靠 `Limitation` 的零值 + `omitempty` 达到同样的 JSON。

切换后 api 层变成：

```go
built := isolation.BuildEgressCapability()
out := egressCapability{
    Level:              built.Level,
    EffectiveIsolation: built.EffectiveIsolation,
    ContainerAvailable: built.ContainerAvailable,
    Reason:             built.Reason,
    Limitation:         built.Limitation,
    Source:             "local",
}
```

**行为变化写进注释了**：`Source` 从 `"engine"` / `"no-engine"` /
`"unreachable"` 三类变成单一的 `"local"` —— 本地计算不会失败，所以没有
「读不到」这个分支。缓存逻辑保留（`egressCapabilityTTL`）。

### 跨语言对比抓到一个错字

两边各自输出 JSON 后逐字段比对：

```
Python 字段: 5   Go 字段: 5
字段集合相同: True
差异:
  reason: py='生效档位是 low_il，它不管网络；本机也没有可用的 container 档'
          go='生效档位是 low_il，它不置管网络；本机也没有可用的 container 档'
```

**Go 多了一个「置」字**，而且是语序不同（「不管」vs「不置管」）。这是用户
可见文案，不影响功能，但两个实现应该看起来一致。

修正后重新对比：**差异数 0**。

### 三次定位才找到那一个字

第一次按整行 `fmt.Sprintf("生效档位是 %s，它不置管网络；", d.Effective)`
替换 → MISS。原因是我猜的文案与实际不完全一致。

第二次读 `repr` 仍是乱码（PowerShell 控制台对 UTF-8 中文的显示问题）。

第三次导出**每个字符的码点**才看清：

```
U+5B83 它
U+4E0D 不
U+7F6E 置     ← Python 没有这个
U+7BA1 管
U+7F51 网
U+7EDC 络
```

然后做**字符级替换**（`它不置管网络` → `它不管网络`）成功。

**教训**：中文文案的差异定位不能依赖控制台显示，要导码点或写文件再用
`read` 工具看。

### 一次重复造测试

写测试时用了 `TestBuildEgressCapabilityCooperative` 与
`TestBuildEgressCapabilityEnforced` 两个名字，编译报错——`status_test.go`
里**已有同名测试**且已覆盖 level / limitation / effective_isolation / socket。

这是第 212 轮「先对账再动手」那条规则又犯了一次。删掉重复部分，只保留
三条新增价值的断言：

1. `TestEgressCapabilityReasonMatchesPython` —— 前缀与 Python 一致，且不含
   已修正的错字「不置管」
2. `TestEgressCapabilityOtherLevels` —— `none` / `job` 档也是 cooperative
   （`status_test.go` 只测了 low_il 与 container）
3. `TestEgressCapabilityEnforcedReason` —— enforced 的 reason 提到
   `container` 与 `--network none`

### 累计

| 轮次 | 动作 | `pythonClient` |
|---|---|---|
| 236 前 | — | 227 |
| 236 | 技能列表 | 226 |
| 237 | zcode 插件列表 | 225 |
| 238 | 插件命令列表 | 224 |
| 239 | 内置插件列表 | 223 |
| 240 | 出站能力判定 | **222** |

**五个切片，222 / 227。A 级候选清零。**

### A 级清零意味着什么

剩下 21 处 `GetJSON` 全是 C 级或不可切：

- **C 级**：`/internal/deps/*`(5)、`/info`、`/internal/diagnostics/tables`、
  `/v1/system/browser-status`、jobs(2)、`knowledge-runtime` —— Go 侧**没有**
  对应能力，要先迁移代码，不是重新接线
- **不可切**：`/v1/tools`(2)（工具定义由 Python 注入）、通用代理(3)

**「切换」这条路到这里走完了。** 再往前是「迁移新代码」，那是另一种工作
性质：不是验证两个实现等价，而是**实现一个还不存在的实现**。

## 十七、第六个切片：必需表诊断（第 241 轮）

### 上一轮的「A 级清零」要打个补丁

第 240 轮我说「A 级候选清零」，但把 `knowledge-runtime` 标成「B 级需核实」
就跳过去了。本轮补核实，并顺带把 C 级清单逐项验了一遍——**结果发现一个
被我误判为 C 级的项其实是 B 级**。

### knowledge-runtime：确实是 B 级（需组装三处）

Python 的端点做三件事：

```python
state = runtime.state()              # 1. 运行时状态（service_url / mode）
state.update(_builtin_facts())       # 2. 设置存储里的 builtin_service_url / default_provider
state["probe"] = await _probe(target)  # 3. **HTTP 探测**
```

Go 侧 `knowledge.Runtime` 有 `State()` / `CurrentMode()` / `CurrentURL()` /
`BootstrapURLOf()`，但**没有** `BuiltinServiceURL` / `DefaultProvider`
（那是设置存储里的项）。

所以是可切的，但要组装三处：运行时状态 + 两个设置项 + 探测。**不是零成本。**

### 一个被我误判的项

`/internal/diagnostics/tables` 我原本归为 C 级（「无对应」）。本轮核实发现
`db.CheckMissingTables` 已经存在：

```go
func CheckMissingTables(ctx context.Context) ([]string, error) {
    rows, err := Pool.Query(ctx, `
        SELECT t.name
          FROM unnest($1::text[]) AS t(name)
         WHERE to_regclass('public.' || t.name) IS NULL`, RequiredTables)
    ...
}
```

Python 那边是「列出 `information_schema.tables` 全部 public 表，再与
`REQUIRED_TABLES` 对比」——**两种查法，同一个结果**。

`present_count = len(required) - len(missing)` 也能算出来。

所以这是 B 级，可以直接切。

### 切换

```go
requiredCount := len(db.RequiredTables)
missing, err := db.CheckMissingTables(ctx)
if err != nil {
    return tablesItem(engineTablesResult{
        Checked:       false,
        RequiredCount: requiredCount,
        Detail:        "无法读取 information_schema: " + err.Error(),
    }, nil)
}
```

`h.pythonClient == nil` 的检查去掉——诊断表不需要引擎，只需要数据库连接。

### 一个细节：nil 切片会序列化成 null

`Missing` 是 `[]string`，`CheckMissingTables` 在没缺失时返回 `nil`。Go 的
`encoding/json` 把 nil 切片写成 `null`，而 Python 输出 `[]`。

诊断页面可能直接展示这个数组，所以强制成空切片：

```go
if missing == nil {
    missing = []string{}
}
```

### 一个源实现的笔误，写进注释了

Python 的失败分支返回的字段名与成功分支**不一致**：

```python
# 成功
{"checked": True, "required_count": N, "present_count": M, "missing": [...], ...}
# 失败
{"checked": False, "required_count": N, "present": [], "missing": [], ...}
                      ^^^^^^^^^                          ^^^^^^^^
                      字段名不同！                        不是 present_count
```

看上去是笔误。本端只被 `tablesItem` 消费，它读的是 `Checked` 与 `Detail`，
所以这个差异不影响诊断结果。写在注释里了。

### 验证的限制

`db.Pool` 在本机是 nil（没起 Postgres），所以只验证到**失败分支**：

```
db.Pool == nil: true
len(db.RequiredTables) = 9
CheckMissingTables error: database pool not initialized
→ {"checked": false, "required_count": 9, "detail": "无法读取 information_schema: ..."}
```

成功分支（有 9 张表、missing 为空、`present_count: 9`）**没有端到端验证**，
因为需要真实数据库。这是本轮切片的已知局限。

### 本轮核实结果：C 级清单

| 项 | Go 侧 | 判定 |
|---|---|---|
| `deps/*` ×5 | `DeploymentDescriptors`（部署描述符，不是依赖管理） | **C** |
| `/info` | 无 | **C** |
| `browser-status` | 无 | **C** |
| jobs ×2 | 只有 `IsTerminalJobStatus`（判定，非列表） | **C** |
| `knowledge-runtime` | 有 `State()` / `HealthCheck()`，缺 2 个设置项 | **B（需组装）** |
| `diagnostics/tables` | ✅ 本轮切了 | — |

### 累计

| 轮次 | 动作 | `pythonClient` |
|---|---|---|
| 236 前 | — | 227 |
| 236 | 技能列表 | 226 |
| 237 | zcode 插件列表 | 225 |
| 238 | 插件命令列表 | 224 |
| 239 | 内置插件列表 | 223 |
| 240 | 出站能力判定 | 222 |
| 241 | 必需表诊断 | **221** |

### 一条至今重复了四次的教训

第 212、233、240 轮都因为「没先核对现有代码/测试」而出过问题，本轮是第四次
（把 `diagnostics/tables` 误判为 C 级）。

**每次都是同一个原因：凭「包名里没有关键词」就断定没有能力。**
`db.CheckMissingTables` 的名字里既没有 `diagnostics` 也没有 `tables` 的关键词，
但它是那个端点真正的实现。

以后核实「Go 侧有没有能力」时，不能只搜关键词，要**读 Python 侧的实现
看它查什么数据**，再去 Go 侧找那个数据源。

## 十八、剩余工作的规模评估（第 242 轮）

六个切片做完，`GetJSON` 调用点从 25 降到 19。本轮把剩下 19 处的**真实规模**
量出来了——这是「切换」和「新迁移」的分界线，所以值得单独记一笔。

### knowledge-runtime：从 B 级降回 C 级

上一轮我说它是「B 级，需组装三处」。本轮核实后发现实际是**五处**，而且其中
一处要新写：

```python
async def internal_knowledge_runtime(url="", probe=True):
    state = runtime.state()                  # 1
    state.update(_builtin_facts())           # 2
    if not probe: return state
    target = url or state["service_url"]
    state["probe"] = await _probe(target)    # 3（HTTP 探测）
```

拆开看：

| 部分 | Go 侧 | 结论 |
|---|---|---|
| `runtime.state()`（4 字段） | `Runtime.State()` 逐字段对应 | ✅ 有 |
| `builtin_service_url()` | = 应用配置 `knowledge_service_url` | 需接配置 |
| `default_provider()` | = 有 URL 时 `"selfhosted"` | 需确认常量 |
| `registry.selfhosted_health()` | `knowledge.HealthCheck(RemoteConfig)` | 需构造 7 字段的 config |
| `_probe(url)`（GET /healthz，10s，解析 body.ok） | `InterpretProbe` 只接受**已有**探测结果 | **需新写 HTTP 探测** |

最后一项是关键：Go 的 `InterpretProbe(body ProbeResult, mode, endpoint)`
接受的是**探测结果**，不是 URL。所以要先写一个「GET /healthz 得到
ProbeResult」的函数——那是新增代码，不是接线。

**所以它是 C 级，不是 B 级。**

### 五项的规模

| 端点 | Python 实现 | 行数 |
|---|---|---|
| `/internal/deps/*`（5 处调用） | `api/deps.py` | **1753** |
| `/v1/system/browser-status` | `tools/browser.py` | **826** |
| `/v1/internal/knowledge-runtime` | `api/internal_knowledge.py` | 76 + 新增探测 |
| `/internal/jobs`（2 处） | `api/jobs.py` | 49 + queue 逻辑 |
| `/info` | 引擎进程信息 | 小 |
| `/v1/tools`（2 处） | 工具定义由 Python 注入 | — |
| 通用代理（3 处） | — | — |

**约 2700 行**（不含 queue 的作业列表逻辑）。

### 量出规模后才知道「deps」为什么一直没动

`api/deps.py` 1753 行做的是一整套包管理子系统：

```
resolve_uv_bin / resolve_package_tool    找 uv 或 pip
build_uv_command / build_pip_action_command  构造命令
_run_process / _drain / _run_pip / _run_uv   子进程执行与输出收集
parse_pip_list                          解析 pip list 输出
_fetch_pypi / _lookup_pypi              PyPI 查询（带缓存）
_prune_jobs                             作业生命周期
```

这 5 处 `GetJSON` 背后是整个子系统。**它不是「接线」，是一个独立项目。**

### browser-status 的名字陷阱

Go 的 `internal/shell/webview` 有 `BrowserViewStatus`——看起来正是它。
但 Python 那边：

```python
async def browser_status():
    from app.tools.browser import browser_runtime_status
    return browser_runtime_status()
```

`browser_runtime_status()` 检查的是 **Playwright**：

```python
try:
    import playwright
    playwright_installed = True
except ImportError:
    playwright_installed = False
bundled = os.getenv("PLAYWRIGHT_BROWSERS_PATH", "")
cdp = os.getenv("CHIRON_BROWSER_CDP_URL", "")
rejected = os.getenv("CHIRON_BROWSER_EXECUTABLE", "")
```

而 `BrowserViewStatus` 是 Wails WebView 的视图状态。**两个完全不同的东西，
只是名字都带 Browser。**

这是本轮第五次遇到「名字相似但对象不同」（前四次：
`WorkstationType` vs `TargetWorkstation`、`ModeAsk` 是 checkpoint 索引、
`.skill.json` 两种含义、`EnabledSkillRoots` 需要参数）。

### 结论：切换路线到此为止

| 类别 | 数量 | 性质 |
|---|---|---|
| 已切 | 6 个端点 | GetJSON 25 → 19 |
| C 级 | 12 处 | **约 2700 行新迁移** |
| 不可切 | 5 处 | 工具定义注入 / 通用代理 |

**「切换」和「新迁移」的分界在这里**：

- 切换 = 验证 Go 侧实现与 Python 等价，改调用点。六个切片做完了。
- 新迁移 = Go 侧**还没有**这个实现，要按 Python 的行为写出来。

后者的成本不是「改几行」，而是「1753 行」这个量级。这也是为什么按行数估算
P6 剩余工作一直不准——**代码行数衡量「写了多少」，剩余缺口衡量「接上了多少」，
而接不上的那部分其实还需要「再写多少」。**

### 本轮没有代码改动

量规模本身是这轮的产出。强行切 `knowledge-runtime` 会引入未验证的 HTTP 探测
代码，比不切更糟——第 233 轮定的规矩是「验证通过才改代码」，而探测那条没有
可对比的基线。

## 十九、一处持续了六轮的数字订正（第 246 轮）

### 错在哪

从第 236 轮起，我在提交信息和文档里一直写「`pythonClient` 调用从 227
降到 221」。第 245 轮核实后发现**这个数字是错的，基准和口径都不对**。

真实统计（`internal/api`，不含 `_test.go`，第 245 轮时点）：

| 指标 | 数量 |
|---|---|
| `pythonClient` 字样（含注释） | **173** |
| `pythonClient` 字样（不含注释） | 166 |
| `h.python` 字样 | 47 |
| 方法调用行（两种写法合计） | **75** |
| 其中 `GetJSON` 调用点 | **18** |

227 既不是引用数也不是调用数。它可能是更早某轮的某个口径，但那次统计没有
留下记录，所以无法复核。

### 为什么这个错误能持续六轮

因为它**看起来连贯**：每切一个端点就减 1，得到 226、225、224、223、222、221
——一个单调递减的数列。数字本身自洽，所以从来没被质疑。

**但基准错了，减得再一致也是错的。**

真实的变化是 `GetJSON` 调用点：

| 时点 | 数量 | 动作 |
|---|---|---|
| 231 轮 | 25 | （起点） |
| 236–238 | 22 | 技能列表 / zcode 插件 / 插件命令 |
| 239–241 | 19 | 内置插件 / 出站能力 / 必需表 |
| 245 | **18** | 知识库运行时 |

七个端点，减少 7 处。这个数列是**可核对的**——每个数字都对应一个已提交的
端点切换。

### 三个教训

1. **报数字要能说清口径。** 「引用」与「调用」差三倍多（173 vs 75），混用
   会让进度看起来比实际更可观。
2. **自洽的数列不等于正确的数列。** 每次减 1 从错误的基数出发，得到的序列
   依然「合理」。
3. **一个数字如果没人能复核，它就不该被写进进度报告。** 227 这个数字在
   11 个文档位置出现过，但没有任何一处说明它是怎么数出来的。

### 已修改的位置

| 文件 | 处数 |
|---|---|
| `p6-conclusion.md` | 5 |
| `p6-progress.md` | 2 |
| `p6-remaining.md` | 1 |
| `p6-wiring.md` | 3 |

此后统一用「**`GetJSON` 调用点**」这个口径，因为它与端点切换一一对应。

## 二十、jobs 为什么一直没切：能力在，接口没开（第 247 轮）

按第 241 轮的教训（名字里没关键词不代表没能力），这轮读了 Python 的
`api/jobs.py` 与 `tools/jobs.py`，再去 Go 侧找数据源。

### Python 侧：薄路由 + 418 行实现

`api/jobs.py` 只有 48 行，全是路由。实际逻辑在 `tools/jobs.py`（418 行），
**数据源是 Redis**：

```python
TASK_STREAM = rkey("engine:tasks")
_JOB_TTL_HOURS = 24

def index_key(session_id):
    return rkey(f"job:index:{session_id or 'default'}")

async def _list_jobs(session_id, limit=20):
    limit = max(1, min(int(limit or 20), 100))
    sid = session_id or "default"
    ids = await redis.zrevrange(index_key(sid), 0, limit - 1)
    for raw in ids:
        meta = await redis.hgetall(meta_key(job_id))
        raw_result = await redis.get(result_key(job_id))
        ...
```

**Redis 优先，进程内字典兜底**。8 个字段，`output` 截断 4096。

### Go 侧：能力竟然已经 80% 齐

`internal/tools/joblisting.go`（338 行）已有：

| 能力 | Go |
|---|---|
| 索引键 | `JobIndexKey(sessionID)` —— 对应 `index_key` |
| 限幅 | `ClampJobListLimit` —— 对应 `max(1, min(limit or 20, 100))` |
| 条目结构 | `JobListEntry` + `Dict()` —— 8 字段与 Python 逐一对应 |
| 组装 | `BuildJobList(entries, sessionID)` —— 返回 `{jobs, count, session_id}` |
| 解码 | `DecodeJobValue` / `DecodeJobMeta` / `ParseJobResultBlob` |
| 作业状态 | `LocalJobStatus` / `PreviewJobOutput` |
| 元信息键 | `JobMetaKey` / `JobResultKey`（在 `jobrunner.go`） |

`Dict()` 的实现：

```go
out := map[string]any{
    "job_id": e.JobID, "command": e.Command, "status": e.Status,
    "created_at": e.CreatedAt, "updated_at": e.UpdatedAt,
    "output": e.Output, "output_truncated": e.OutputTruncated,
}
if e.ExitCode != nil { out["exit_code"] = *e.ExitCode } else { out["exit_code"] = nil }
```

与 Python 的 8 字段完全一致（`None` ↔ `nil`）。

### 缺的不是实现，是接口

`db.RedisClient` 是一个**最小接口**：

```go
type RedisClient interface {
    Get / Set / Del / Incr / Expire / Ping / Subscribe / Close / Stats
    Do / Scan / Eval / EvalSha / ScriptExists / ScriptLoad
    XAdd / XAck / XGroupCreateMkStream / XReadGroup / XRange / XLen
    XPendingExt / XClaim
    Exists / Publish / ScanAll / ForEachMaster
}
```

**没有 `ZAdd` / `ZRevRange` / `HSet` / `HGetAll`** —— sorted set 与 hash 操作
全都不在接口里。

而 Python 的作业索引与元信息正是靠这两类：

```python
redis.zadd(index_key(sid), {job_id: created_at})     # 写索引
redis.zrevrange(index_key(sid), 0, limit - 1)        # 读索引（按时间倒序）
redis.hset(meta_key(job_id), mapping={...})          # 写元信息
redis.hgetall(meta_key(job_id))                      # 读元信息
```

**这就是「为什么 jobs 一直没切」的真实原因**：不是没有实现，是 Redis 抽象层
没开放那四个方法。

### 两条路，都需要决定

1. **扩展 `RedisClient` 接口**（加 `ZAdd` / `ZRevRange` / `HSet` / `HGetAll`）
   —— 类型安全，但会破坏所有实现与 mock（`code_store_test.go` 里的
   `fakeRedis` 嵌了 nil `db.RedisClient`，扩展接口会让它编译失败）。
2. **用 `Do(ctx, args...)` 绕过** —— 不改接口，但命令是字符串拼的，失去类型
   检查，也让 mock 变复杂。

两者都不是「读一遍代码就能决定」的事。**这一轮只把评估做完，不做选择。**

### 与 deps 的对比

| 项 | 为什么没切 |
|---|---|
| `deps/*`（1753 行） | **没实现** —— 一整套包管理子系统 |
| `browser-status`（826 行） | **没实现** —— Playwright 运行时探测 |
| `jobs`（418 行） | **实现了，但接口没开** |

三种不同的阻塞原因。按行数排 `deps` 最大，但 `jobs` 可能是最容易的——如果
决定扩展接口，剩下的只是把 `_list_jobs` 的 77 行翻成 Go。

### 又一次「名字里没关键词」

`joblisting.go` 在 `internal/tools` 下，不在 `internal/queue`，文件名里也没有
`jobs`（是 `joblisting`）。第 239 轮我在 `queue` 包里搜 `ListJobs` 得到 0，
就把它归为 C 级。

**这是第 241 轮那条教训的第二次应用**：读 Python 的实现看它查什么数据
（Redis 的 `job:index:*`），再搜 Go 侧那个键名，才找到 `JobIndexKey`。

## 二十一、jobs 列表切完了（第 249 轮）

上一轮加了 `ZRevRange` / `HGetAll`，这轮把列表端点接上。

### 新增的只有一个函数

`internal/api/job_list_redis.go` 的 `loadJobListFromRedis(ctx, redis, sessionID, limit)`。
解码与装配全部复用 `internal/tools` 里已有的纯函数：

| 步骤 | 复用 |
|---|---|
| 限幅 | `tools.ClampJobListLimit` |
| 索引键 | `tools.JobIndexKey` |
| 元信息键 | `tools.JobMetaKey` |
| 结果键 | `tools.JobResultKey` |
| 解码元信息 | `tools.DecodeJobMeta` |
| 解析结果 | `tools.ParseJobResultBlob` |
| 构造条目 | `tools.BuildJobListEntry`（含四个回退链） |
| 组装响应 | `tools.BuildJobList` |

**这就是 247 轮说的「能力 80% 齐」的具体含义**：新增代码只有「读 Redis」那
一段，约 50 行。

### 一处必须做的转换

`HGetAll` 在 go-redis v9 返回 `map[string]string`，而 `DecodeJobMeta` 要
`map[string]any`。转一层：

```go
metaInput := make(map[string]any, len(rawMeta))
for key, value := range rawMeta {
    metaInput[key] = value
}
meta := tools.DecodeJobMeta(metaInput)
```

Python 那边 `hgetall` 返回 bytes、`_decode` 之后成为 str，所以不存在这一步——
是 Go 的类型化返回值带来的。

### 没有进程内回退

Python 的 `_list_jobs` 在 Redis 不可用或返回空时会退到 `_jobs` 字典（引擎
进程内的 asyncio Task 表）。**Go 侧没有那张表**——作业由引擎进程执行，Go
只读它们的持久记录。

所以 `redis == nil` 返回 `errRedisUnavailable`（503），而不是空列表。这是
**行为差异**，但方向是对的：宁可报「存储不可用」，也不假装「没有作业」。

写在注释里了。

### 调用链的三处改动

```
JobsHandler        + redis db.RedisClient
NewJobsHandler     + redis 参数（1 个调用点）
registerAgentRoutes + redis 参数（11 → 12 个参数）
gateway_router.go  传 atomicRedis
```

`Get` / `Kill` 两个方法**仍然走 Python**——它们是写路径（输出流、发信号），
不在「列表」这个切片的范围内。

### 一次删 import 前没查全

改 `List` 时我把 `net/url` 从 import 里删了（因为 `url.QueryEscape` 那两处
没了），编译报 `undefined: url` —— `Get` / `Kill` 里还在用。

**这是同一个错误的第 4 次**（前三次：`processQueryLimitedInformation`、
`TokenUserSID`、`qqSendURL`）。规则一直没有变成习惯：**删任何符号前先搜全部
引用**。

### 数字

`GetJSON` 调用点：**18 → 17**。

七次改造后的序列：

```
231 轮     25
236-238    22
239-241    19
245        18   知识库运行时
249        17   作业列表
```

### 8 个用例

`fakeJobRedis` 仿 `code_store_test.go` 的 `fakeRedis`：嵌入 nil 接口，只覆盖
`ZRevRange` / `HGetAll` / `Get`。覆盖：nil Redis、索引读失败、空索引、正常
两作业、limit 四种夹法、单条元信息坏掉、空 job_id、空会话走 default。

**「单条坏掉只跳过那一条」** 这条值得说：Python 的 `_list_jobs` 里每条都有
try/except，外层还有一个大的 catch。Go 侧我把它做成 `continue` 跳过单条
——**与 Python 的粒度一致**（不是整个列表失败）。

## 二十二、清理 backlog 的两次统计错误（第 251 轮）

`jobs` 全套切完后想顺手做「清理已切 handler 的 pythonClient 字段」。两次统计
都错了，记下来。

### 第一次：按文件计数

扫 `internal/api` 得到「**15 个文件**零 pythonClient 调用但仍有字段」，准备
批量清理。第一个动手的 `plugin_handler.go` 编译失败：

```
plugin_oauth.go:199: h.python undefined (type *PluginHandler has no field or method python)
```

`PluginHandler` 的方法分散在两个文件里——`plugin_handler.go` 与
`plugin_oauth.go`。按文件统计看不到另一半。

**同一个类型的代码可以在多个文件里**，这不是 Go 的特殊之处，只是统计时容易
忘记。

### 第二次：按类型聚合，但正则被签名干扰

改成「按接收者类型聚合所有方法体里的调用」，得到「只有 1 个零调用：
`IsolationHandler`」。核实后又错：

```go
// isolation_settings.go:745
func (h *IsolationHandler) shadowCall(w http.ResponseWriter, r *http.Request,
    path string, body map[string]interface{}, out *map[string]interface{}) bool {
    if h.python == nil {            // :746
    if err := h.python.PostJSON(    // :750
```

根因在找方法体的方式：

```
func \(\w+ \*Type\)[^{]*\{
```

`[^{]*` 假设「签名里没有花括号」，但 `shadowCall` 的签名里有
`map[string]interface{}` —— **签名自带一对花括号**。于是 `[^{]*` 在那里断掉，
方法体扫描从错误位置开始，那几行 `h.python.*` 落在扫描范围之外。

### 结论

| 方式 | 错法 |
|---|---|
| 按文件数 | 漏掉跨文件的同类方法 |
| 按类型聚合 + 花括号配对 | 正则被签名里的 `interface{}` 干扰 |

**Go 的方法体边界不能靠正则找。** 三个选择：

1. `go/ast` —— 正确，但要写几十行
2. `gopls` 的 reference 查询
3. **人工看** —— 对「这个字段还有没有用」这种判断，人工看 761 行的文件也就
   几分钟

本会话里我对这类判断已经犯过两次同源错误（第 246 轮「引用 vs 调用」、本轮
「按文件 vs 按类型」）。**共同点是：用一个自己写的、没验证过的统计脚本去
支撑一个「看起来整洁」的结论。**

### 本轮实际清理了 1 个

| handler | 结果 |
|---|---|
| `ZcodePluginsHandler` | ✅ 字段与构造参数都删了 |
| `PluginHandler` | ❌ 还有 4 处（`plugin_oauth.go`） |
| `IsolationHandler` | ❌ 还有 1 处（`shadowCall`） |

### 剩下的清理 backlog（数字只当线索）

`AdminHandler` 10 处、`DepsHandler` 9 处、`SkillHandler` 5 处、
`SubmitHandler` 5 处、`PluginHandler` 4 处、`SystemHandler` 4 处、
`InteractionHandler` 3 处、`ProjectGitDeliveryHandler` 2 处、
`ToolHandler` 2 处，以及 `AgentHandler` / `ConversationHandler` / `IMHandler` /
`SuperagentHandler` / `SessionMapHandler` 各 1 处、`IsolationHandler` 1 处。

**这些数字来自那个不可靠的正则**，只能当「去哪里找」的线索，不能当
「还剩多少」的结论。

## 二十三、剩余规模的复核：2700 行应修正为约 1500 行（第 253 轮）

第 251 轮证明我的统计脚本不可靠，所以「约 2700 行」这个数字也该人工复核。
逐行看了 `deps.py` 与 `browser.py`。

### deps：1463 行代码、9 个端点，全部被使用

`python-engine/app/api/deps.py`：

```
1753 行总数
  290 行空白
    0 行注释（项目要求 strip 注释）
 1463 行代码
    9 个端点
```

9 个端点与 `internal/api/deps_admin.go` 的 9 个路由一一对应：

| Python | Go 路由 | api 侧调用 |
|---|---|---|
| `GET /list` | `GET /v1/admin/deps/list` | `GetJSON` |
| `GET /search` | `GET /v1/admin/deps/search` | `GetJSON` |
| `GET /jobs` | `GET /v1/admin/deps/jobs` | `GetJSON` |
| `GET /jobs/{id}` | `GET /v1/admin/deps/jobs/{id}` | `GetJSON` |
| `GET /snapshots` | `GET /v1/admin/deps/snapshots` | `GetJSON` |
| `POST /install` | `POST /v1/admin/deps/install` | `PostJSON` |
| `POST /uninstall` | `POST /v1/admin/deps/uninstall` | `PostJSON` |
| `POST /snapshots` | `POST /v1/admin/deps/snapshots` | `PostJSON` |
| `POST /snapshots/{id}/restore` | （路由在 :498 处） | `PostJSON` |

**内容是可移植的**，不是「Python 特有」：

| 部分 | 做什么 | Go 怎么做 |
|---|---|---|
| `resolve_uv_bin` / `resolve_package_tool` | 找 uv 或 pip 可执行文件 | `exec.LookPath` |
| `build_uv_command` / `build_pip_action_command` | 拼命令行 | `exec.Command` |
| `_run_process` / `_drain` / `_run_pip` / `_run_uv` | 子进程 + 输出收集 | `os/exec` + goroutine |
| `parse_pip_list` | 解析 `pip list` 输出 | 纯字符串处理 |
| `_fetch_pypi` / `_lookup_pypi` | 查 PyPI（带缓存） | `net/http` + 缓存 |
| `validate_pip_spec` / `validate_package_name` | 输入校验 | 纯逻辑 |
| `_prune_jobs` / `_cache_get` / `_cache_put` | 内存表与缓存 | `sync.Map` 或 Redis |

**所以 deps 是「1463 行可移植逻辑」，不是「2700 行不可移植」。**

### browser-status：45 行里 1 个字段卡住整个端点

`tools/browser.py` 826 行（702 行代码），但 `/v1/system/browser-status`
只调 `browser_runtime_status()` —— **45 行**：

```python
def browser_runtime_status():
    try:
        import playwright          # ← 唯一 Python 特有的判断
        playwright_installed = True
    except ImportError:
        playwright_installed = False
    bundled = os.getenv("PLAYWRIGHT_BROWSERS_PATH")
    bundled_ok = bundled目录存在且含 chromium-*
    cdp = os.getenv("CHIRON_BROWSER_CDP_URL")
    rejected = os.getenv("CHIRON_BROWSER_EXECUTABLE")
    source = "cdp" if cdp else ("bundled" if bundled_ok else "unavailable")
    available = playwright_installed and source != "unavailable"
    ...
    return {playwright_installed, source, bundled_path, bundled_available,
            system_browser: "", explicit_executable, cdp_url, available, hint}
```

9 个字段里 **8 个能从环境变量算出**，只有 `playwright_installed` 是
「Python 的包是否装了」。

**这一项 Go 侧无法自己判断**（它不知道 Python 环境里装了什么），除非：

1. 从文件系统推断（找 `site-packages/playwright`）—— 依赖部署结构，脆
2. 从 `PLAYWRIGHT_BROWSERS_PATH` 推断 —— 不精确（包和浏览器是两件事）
3. 问引擎 —— 那就还是 `GetJSON`，白切

**所以这个端点不值得切**：8/9 个字段本地算得出来，剩 1 个仍要调引擎，
「切」只是把一次 RPC 换成一次更小的 RPC。

这与 `deps` 的情况不同：

| 项 | 卡点 |
|---|---|
| `deps` | 无卡点，1463 行都可移植，只是量大 |
| `browser-status` | **1 个字段卡住整个端点** |

### 修正后的规模

```
deps        1463 行   必须新迁移（9 个端点全用）
browser       45 行   不值得（1 个字段要问引擎）
其余（jobs）  已切完
```

**所以「约 2700 行」应该修正为「约 1460 行」。**

第 242 轮我把 `browser.py` 的 826 行算进了剩余规模，但那个端点的实际依赖
只有 45 行，而且那 45 行里有 1 行拿不到。**按文件行数估算是错的，按「端点
实际调用的那部分」才是对的。**

这是同一个错误的第 3 次变体：

| 轮次 | 错法 |
|---|---|
| 246 | 「引用」当「调用」（227 vs 75） |
| 251 | 「按文件」当「按类型」（15 vs 2） |
| 253 | 「按文件行数」当「按端点依赖」（2700 vs 1460） |

**共同点：用一个容易数但对不上口径的量去估算。**

### 但 deps 仍然做不完

1463 行、9 个端点、子进程 + PyPI + 快照，即使方向清楚，也不是剩下几轮能
完成的。**结论没变：P6-B 未完成，只是剩余量的估计从 2700 修正到 1460。**

## 二十四、文档乱码检测：我一直在用的方法有 5 处误报（第 254 轮）

会话里每次改完 CJK 文档都要检查乱码。我用的是「GBK 往返」：

```python
t.encode("gbk").decode("utf-8")   # 能成功 => 判为乱码
```

第 254 轮做最终验证时它报了 2 个旧文档（`05-removal.md`、
`inventory-gateway.md`）各 1 处。查了之后发现**两处都是假阳性**：

| 位置 | 内容 | 为什么误报 |
|---|---|---|
| `inventory-gateway.md:11` | `## 0. 摘要` | 「摘要」两字的 GBK 编码恰好是合法 UTF-8 |
| `05-removal.md:30` | 一行 `grep` 命令 | 纯 ASCII 行，但行内某个字节序列碰巧可解 |

这已经是第 5 次同类误报：

1. `// 前`（「前」的 GBK `0xC7 0xB0` 是合法 UTF-8，解出来是 `ǰ`）
2. `// 后`（同上）
3. 表格单元格里的「同」（`0xCD 0xAC` → `ͬ`）
4. 表格单元格里的「状态」
5. 「摘要」，以及一个纯 ASCII 的 grep 行

## 第二次尝试更糟

换成「找典型乱码字符」——把 `鐨`、`鏄`、`涓` 这类 GBK 误解码后的产物列为标记：

```python
BAD_CHARS = set("…")   # 用字面的乱码字符，这里省略
```

结果报出 44 处「可疑」，其中绝大多数是**正常文本里的常用汉字**——我
把 `重`、`装`、`删` 也列进了 BAD_CHARS，而它们是「重要」「安装」「删除」。

**第二次比第一次更糟**：第一次只在小片中文上误报，第二次在整篇文档上误报。

## 可靠的方法只有两条判据

```python
raw = open(path, "rb").read()
try:
    text = raw.decode("utf-8")      # 1. 严格解码不抛异常
except UnicodeDecodeError:
    text = ""
if "U+FFFD" in text:                # 2. 没有替换字符
    ...
```

用这两条重验 15 个文档：**全部 OK，0 处问题**。

`U+FFFD` 是「某个字节序列解码失败」的唯一可靠信号；而 GBK 往返只在
「整行都是乱码」时才可靠，小片中文必然误报。

## 为什么这个错误值得记

它影响的是**验证环节本身**。200 轮里我改了几十次 CJK 文档，每次都用那个
不可靠的方法检查。误报让我多改了几处本来正确的文字（第 236、239、247 轮
各改了一次措辞），而**真正的乱码一次也没被抓到过**——因为如果真出现乱码，
它会是 `U+FFFD` 或解码异常，而不是「某几个字恰好能 GBK 编码」。

换句话说：**这个检测方法从头到尾只产生过误报，没有产生过真阳性。**

