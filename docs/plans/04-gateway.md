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
