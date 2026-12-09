# P4 — 网关合并

前置：P3 通过。

## 现状（`plans/inventory-gateway.md` 实测）

| 事实 | 数值 |
|---|---|
| 根 mux 注册路由 | **430**（`gateway_router.go:147`，含 1 条 SPA 兜底、2 条前缀挂载） |
| adminMux 子路由 | **68**（`admin.go` 57 + `admin_ops.go` 11，经 `StripPrefix("/v1/admin")` 外挂，不可独立寻址） |
| 静态注册点合计 | **498** |
| 流式端点 | **32**：必须走 Events 的 5 条，不能整包缓冲的 27 条 |
| 鉴权 | authMW 392 / 内部 token 25 / 无鉴权 13 |
| 全局中间件 | 9 层 |
| handler 树构建入口 | `api.NewGatewayRouter`（`gateway_router.go:138`），7 个显式参数 |
| 唯一调用点 | `cmd/chiron/main.go:232` |

## 目标

本地模式不再监听任何 TCP 端口。远程模式保留 HTTP 监听。两态共用同一份 handler 树。

## 关键约束（决定设计的三条）

### 1. handler 树只能构建一次

`NewGatewayRouter` 构建即产生副作用：`SetCORSAllowOrigin`、`monitor.RegisterExtraStats`、
`SetProjectIsolationRoot`、`serviceModeEnabled.Store`、`emailBloom` 订阅、`StartDeviceFSRouting`、
`StartSettingsSubscriber`、`im.NewRuntime().Start`。

重复构建会让 `ServeMux.Handle` 重复 pattern **panic**。所以 local / remote 两态
**共享同一个实例**，用启动开关控制是否额外起 TCP 监听，绝不构建两棵树。

### 2. 桥分三档，不是一档

`httptest.ResponseRecorder` 只对整包请求成立。实测 32 条流式端点里有 5 条用它必炸：

- SSE（`GET /events`、`GET /v1/events`、`GET /v1/agent/interactions/stream`）：
  `handleSSE` 用 `http.Flusher` + `for/select <-r.Context().Done()` 常驻，
  recorder 的 `Flush` 不阻塞、ctx 不取消 → 死循环撑爆 body
- WebSocket（`GET /ws/device-fs`）：需要 `Hijacker`，recorder 不支持
- `POST /v1/chat/completions` 的 `stream=true`：逐 token 推送

因此桥分三档，不合并成一档：

| 档 | 覆盖 | 实现 |
|---|---|---|
| A 整包 | 466 条 | `httptest.NewRecorder` 复用 handler |
| B 流式 | 27 条（`ForwardRequest` 透传 16、二进制直出 3、请求体流式上传 3、CSV 导出 3、WebDAV / device-browser 各 1） | handler 的 `Write` 回调推给前端，前端拼回流 |
| C 特殊 | 5 条 | SSE 走 Wails Events；`/ws/device-fs` 直接从 Go Service 暴露，不经 HTTP |

### 3. 鉴权必须透传真 token

`AuthMiddleware` 只认 `chiron_token` cookie、`Authorization: Bearer`、`X-API-Key`。
**不认** `X-User-Id` / `X-Tenant-Id`。

本地模式下前端本来就持有 device token（`window.chironDesktop.deviceToken`，
`src/api/index.ts` 用它发请求）。桥的做法是把调用方带来的 token 原样转成
`Authorization: Bearer <token>` 塞进 `req.Header`，复用现有中间件。

不要新增身份头，不要信任任何自报身份——那等于在进程内开一个免鉴权后门，392 条路由会全 401 或全放行。

## 任务

### 4a 整包桥

`internal/shell/bridge/http.go`：

```go
type HTTPBridge struct{ h http.Handler }

type Resp struct {
    Status  int
    Body    []byte
    Headers map[string]string
}

func (b *HTTPBridge) Do(method, path string, body []byte, headers map[string]string) (Resp, error) {
    rec := httptest.NewRecorder()
    req := httptest.NewRequest(method, "http://local"+path, bytes.NewReader(body))
    for k, v := range headers {
        req.Header.Set(k, v)
    }
    b.h.ServeHTTP(rec, req)
    return Resp{rec.Code, rec.Body.Bytes(), flatten(rec.Header())}, nil
}
```

### 4b 流式桥

`DoStream(method, path string, body io.Reader, headers map[string]string, emit func(chunk []byte) error) (status int, err error)`。

用 `http.ResponseWriter` 的最小实现把 `Write` 转成 `emit`，`Flush` 转成一次 flush 信号，
ctx 与调用方的取消信号联动。B 档 27 条全走这里。

### 4c SSE 与 Events

5 条 C 档里 4 条 SSE 改走 `application.Events.Emit`，事件名与现有 SSE event 名一致。
前端用适配器把 `EventSource` 换成 `Events.On`，业务代码不动。

### 4d WebSocket

`GET /ws/device-fs` 是唯一一条 WS。不经桥：由 2d 组把 `device-fs` 的能力暴露成
Wails Service 方法，前端 device-fs 客户端直接调 Service。
`StartDeviceFSRouting` 在本地模式不启动。

### 4e 启动开关

`--mode=local|remote`：local 不起 TCP 监听（`8080`/`8000` 都不出现），remote 保持现状。
两态共用同一棵 handler 树，开关只影响监听器。

### 4f 进程级前置

`NewGatewayRouter` 的 7 个参数（`lifecycleCtx`、`cfg`、`pythonClient`、`eventHub`、
`sessionMgr`、`fileStore`、`atomicRedis`）与进程级单例（`db.Pool`、`db.GlobalDBManager`、
`db.Redis`、`monitor.Init()`、`auth.InitJWTAuth()`、`api.StartAuditLogWorker`、各 relay/flusher）
必须在 Wails 应用启动阶段按 `cmd/chiron/main.go:211-232` 的现有顺序就绪，再构建树。

任一参数为 nil 会导致部分路由静默不注册（`pythonClient` nil → 9 条不注册；
`atomicRedis` nil → 限流降级 + `/v1/traces*` 3 条不注册）。启动时对 nil 参数**报错退出**，
不静默降级。

## 不复现的现有缺陷

| 缺陷 | 证据 | 处置 |
|---|---|---|
| `GET /v1/admin/usage/catalog` 恒 404 | `routes_admin.go:52` 有注册，adminMux 无对应子路由 | 迁移时补上或删除该注册，不要带着 404 走 |
| `admin.go:103-107` 的 `/api-keys` 4 条子路由从未外挂 | adminMux 未 `StripPrefix` 挂载它们 | 同上，挂上或删掉 |
| `routes_admin.go` 有 1 条死外挂 | 22 条直连 handler + 1 条无效 | 清理 |

## 验收

1. 本地启动后 `netstat -ano | findstr ":8080 :8000"` 为空
2. 全部页面与功能跑通
3. 远程模式对 498 条路由做一次 curl 冒烟（按 inventory 表逐条，不抽样）
4. `git log --oneline internal/api/` 在本阶段无提交（证明没分叉）
5. 4 条 SSE 延迟与现在同量级；`/ws/device-fs` 换 Service 后功能等价
6. 未鉴权请求仍被拒（拿掉 token 后 392 条鉴权路由必须 401，不能变成 200）

## 回滚

`--mode=remote` 即回到旧拓扑。桥代码保留但不启用。

---

# P4-2：进程内化的真实工作量

读 `cmd/chiron/main.go` 的实现后确认：把网关搬进 Wails 进程不是「new 一个 router」，
而是复现约 200 行进程级初始化。P4 因此分两段，**P4-1（桥）先落地，P4-2（切换）后做**。

## 依赖链（必须按序复现）

```
config.Load()                          ← 从环境变量读，见下方「cfg 来源」
config.ValidateRenamedAgentEnv()
db.NewDatabaseRouter(ctx, DSNs, pool)  ← 或 db.ConnectPostgres 兜底
  db.Pool = router.Write()
  verifySchemaVersion(ctx, cfg)        ← 见下方「schema 漂移」
db.EnsureDefaultTenant(ctx, db.Pool)
applyDBSettingsAfterConnect(ctx, cfg)
db.NewRedisClient(cfg) → db.NewAtomicRedis() → db.Redis
api.HydrateProviderKeysets(ctx, cfg)
db.NewAuditConsumer(...).Start(ctx) ; api.StartAuditLogWorker(ctx)
monitor.Init()
auth.InitJWTAuth()
engine.New(...) → pythonClient
broadcast.NewHub()
storage.* → atomicStore
session.NewManager(db.Pool, db.Redis)
9 个 api.Start*（blacklist / retention / rollup / pubsub / 三类 relay / sessionMap 两个 / gc）
db.GlobalDBManager.StartAutoTuner(ctx)
api.NewGatewayRouter(ctx, cfg, pythonClient, eventHub, sessionMgr, atomicStore, atomicRedis)
```

## 三处必须在 Wails 下重新设计的点

### 1. `fatalExit` 不能杀进程

原网关里 PG 不可用、Redis 不可用（非降级模式）都是 `fatalExit` 直接退。在桌面壳里这
意味着用户点开图标、窗口闪一下就没了，什么信息都看不到。

**改法**：`gatewayboot.Build()` 返回 `(handler, error)`。失败时壳照常开窗，前端展示一个
「后端不可用 + 具体原因」的状态页，并允许重试。这与现有 `stack` 组「拉起失败只记日志、
窗口仍可用」的行为一致。

### 2. `serveSchemaMismatchAndWait` 会阻塞

schema 版本漂移时，原网关会**阻塞**并 serve 一个错误页，等人处理。放到 Wails 的启动路径里
会把整个 `ServiceStartup` 卡死（和之前 icacls 那个坑同一类）。

**改法**：内嵌时把漂移降级成 error 返回，走 1 的错误页路径；不阻塞、不 await。

### 3. `cfg` 来源要从环境变量改成显式传入

`config.Load()` 只读进程环境变量。而这些变量在 P4-2 之后不再由「拉起网关子进程」注入，
而是由 `stack` 在拉起 embedded PG / Redis 后拿到（`runtime-state.json` 里的 DSN / 端口）。

**改法**：`stack.StartLocalBackend` 跳过拉起网关这一步，把准备好的连接信息交给
`gatewayboot.Build(opts)`；`opts` 显式携带 DSN / Redis 地址 / APP_SECRET / JWT_SECRET 等，
`config.Load()` 只在缺少显式值时兜底。

## `stack` 组要改的部分（P4-2 的范围）

| 现状 | P4-2 之后 |
|---|---|
| 拉起 launcher → PG + Redis → 迁移 | 不变 |
| 拉起 `chiron.exe` 网关子进程 | **删除**（网关在进程内） |
| 拉起 python-engine | 不变（P6 才收缩） |
| 停止顺序 网关 → 引擎 → 知识库 → launcher | 改为 引擎 → 知识库 → launcher，网关由进程退出自然结束 |

`cmd/chiron` 本身**保留**：远程模式与 CLI 仍要用它。P5 只删 Electron，不删它。

## P4-2 的验收（比 P4-1 严格）

1. **前端路径不经过任何网络端口**（`window.chironDesktop` 直接调 Service）。
   注意：引擎回调用的回环端口**仍然存在**，见下方「双通道」
2. 498 条路由在进程内全部可达（按 inventory 表逐条冒烟，不抽样）
3. 未鉴权请求仍被拒（拿掉 token 后 392 条鉴权路由必须 401）
4. PG 不可用时：窗口能开，前端显示原因，不是进程闪退
5. schema 漂移时：同上，不阻塞启动
6. 远程模式（`cmd/chiron` 独立进程）行为一行不变

### 双通道（对原设计的修正）

原计划写「本地模式不再监听任何 TCP 端口」，这条**在 Python 引擎迁完之前不成立**。

原因：引擎是独立进程，它通过 `GATEWAY_INTERNAL_URL` **回调**网关的 `/v1/internal/*`、
`/v1/agent/*` 等端点上报进度、写 usage。网关 handler 进了进程内，引擎仍然只能用 HTTP 找回来。

所以 P4-2 的正确形态是两条通道：

| 通道 | 用途 | 传输 |
|---|---|---|
| 前端 → 网关 | 全部用户请求 | Wails Service 绑定（进程内，无网络） |
| 引擎 → 网关 | 内部回调、事件上报 | 回环 HTTP（`127.0.0.1:<临时端口>`，同一个 handler 树） |

也就是：**同一棵 handler 树，同时挂在 Wails 绑定和本进程内的 `http.Server` 上**。
端口从 8080 改成随机回环端口，只对 127.0.0.1 可达。

「无监听端口」这个目标要等 P6 把引擎迁到 Go 之后才真正成立——到那时引擎也在进程内，
回环 server 才能撤掉。这条写进 P6 的收尾条件。

---

## 4f 接线的 9 个坑（写桥时实测出来的）

`internal/shell/gatewaybridge/` 落地后暴露的问题。按「会真出事故」到「只是噪声」排序。

### 会出事故的三条

**1. `/ws/device-fs` 走桥不会报错，只会静默变 500。**

gorilla v1.5.4 的 `Upgrade` 用 `http.NewResponseController(w).Hijack()`，桥没有 `Hijacker` →
它 `returnError(…, 500, "websocket: hijack: …")` 直接写一个普通 500。**`ErrUpgrade` 根本不会
触发**（没有任何 handler 走到 101）。

所以 4d 的结论必须真的执行：这条路由要在**桥外**，不能指望「桥会拒绝」。2d 已把 device-fs
能力改成绑定方法，P4-2 还要在 handler 树里把这条路由摘掉，否则前端一旦调它就是 500。

**2. `POST /v1/chat/completions` 的流式要按请求体判，不是按路径。**

`stream=true` 时才走 SSE。桥在写头那一刻才知道要拒绝，而此时上游 LLM 请求已经发出去了。

4f 必须在**进桥前**解析 body 的 `stream` 字段，直接改走 Events，不要依赖事后报错。

**3. `RemoteAddr` 所有桥内请求都是同一个值**（`192.0.2.1:1234`，且不在 `TrustedProxyCIDRs`
里，`X-Forwarded-For` 不被采信）。

后果：本地限流按同一个「IP」累计，批量 RPC 容易撞 429；日志里的客户端 IP 也是假的。
要保「本机」语义，要么给桥加 `RemoteAddr` 选项，要么在路由前套一层还原真实来源。

### 设计约束的两条

**4. handler 树只能构建一次。** local 分支重跑 `NewGatewayRouter` 会 panic（重复 pattern），
并且 8 处副作用会叠出双份 goroutine/订阅。`Bridge.Handler()` 就是给这条做启动断言用的。

**5. `(ANY) /` 的 SPA 兜底会把「接口不存在」伪装成 200 + `index.html`。** 连 `GET /v1/models`
上发 POST 也是这样。桥无法区分——4f 要么按前缀白名单在桥外判 404，要么接受前端永远进不了
404 分支。

### 契约与观感的三条

**6. 流式响应头比 body 晚到**：`StreamResult.Header` 是流结束才有的，下载类端点前端此时已收到
数据。文件名/类型要么按端点表静态给定，要么给 `emit` 加 meta 首帧（动 4b 契约，和 4c 一起定）。

**7. 请求体长度是 -1**（传未知 `io.Reader` 时）。`/v1/media/upload`、`/v1/uploads` 靠
`MaxBytesReader` 兜住，但读 `r.ContentLength` 做进度/上限的 handler 会拿到 -1。

**8. `Do` 没有 ctx。** 用户切页要中断的下载必须走 `DoStreamContext`；`Do` 里的 ctx 只为
「发现 SSE 时终止 handler」而存在。

**9. 双重缓冲。** `SanitizeResponseMiddleware` 已对 `/v1/admin/*`、`/v1/auth/login|register`
整包缓冲打码，`Do` 再缓冲一次——内存 2×，语义不变，不要误判成漏打码。

### 桥本身的两个契约增量（比原约定多出来的）

- `Resp.Values map[string][]string`：`Headers` 是单值 map，`Set-Cookie` 会被 `", "` 合并坏，
  所以另给逐条原值。
- `DoStreamContext` + `StreamResult{Status, Header}`：`DoStream` 只有 `(status, err)`，
  放不下响应头和 ctx；`DoStream` 是它的 `context.Background()` 简写。
