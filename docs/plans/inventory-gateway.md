# Go 网关路由与契约清单（P4 台账）

> 用途：P4 要把 `internal/api` 的整棵 HTTP handler 树在进程内复用（`httptest.NewRecorder` + 原 handler，绝不重写 handler）。本文件是路由、中间件、流式端点、构建入口的穷举台账。
>
> 口径：逐文件静态枚举 `mux.Handle` / `mux.HandleFunc` / `r.HandleFunc` 注册点（Go 1.22「方法 + 路径」模式），每条回溯到 `文件:行`；handler 名取自注册处的内层表达式（剥掉 `authMW` / `rlMW` / 权限 / 限流 / `http.HandlerFunc` 包装），不靠运行期反射、不靠猜测。
>
> 只读声明：生成本清单期间未修改任何源码，未执行 `git add` / `git commit`。

---

## 0. 摘要

| 指标 | 数值 | 依据 |
| --- | --- | --- |
| 根 mux 路由注册数 | **430** | `internal/api/gateway_router.go:147` 的 `http.NewServeMux()`；含 1 条 SPA 兜底 `(ANY) /`、2 条前缀型挂载 |
| adminMux 子路由数 | 68 | 经 `http.StripPrefix("/v1/admin", adminMux)` 挂载（`routes_admin.go:28`），不可独立寻址，见 §1.2 |
| 需身份鉴权（authMW） | 392 | `authMW` 379 + 权限装饰 12 + MetricsToken 1 |
| 内部 token 鉴权（internalTokenMW） | 25 | `/v1/internal/*` 与 `/v1/device-webdav|browser` |
| 无鉴权 / 自校验 | 13 | `/health`、`/ready`、`/v1/share/{id}`、`/media/s/{assetID}`、`/ws/device-fs`（票根自校验）、`/v1/auth/` 的 5 条未鉴权口、`/v1/plugins/oauth/callback`、`(ANY) /` SPA 兜底 |
| 流式端点 | **32** | SSE 4 + WebSocket 1 + 非 SSE 流式 27，见 §3 |
| 全局中间件层数 | **9** | `gateway_router.go:209-221`，见 §2 |
| 构建入口 | 1 个函数 | `api.NewGatewayRouter`，7 个显式参数，见 §4 |

方法分布：`GET` 187、`POST` 170、`PUT` 39、`DELETE` 28、`PATCH` 4、`(ANY)` 2（前缀/兜底挂载）。

---

## 1. 路由总表（430 条，穷举）

表内约定：

- `(ANY)` = 注册时未限定方法的前缀/兜底挂载。
- `newProxy/xxx` = `routes_proxy.go:82-163` 的共享代理闭包（`kbP` / `previewP` / `chatP` / `capP` / `memP`），最终按请求方法调 `engine.PythonClient.GetJSON / PostJSON / PutJSON / DeleteJSON`，**响应整体反序列化后 `OK(w, resp)`，不是流**。
- `inline func` = 注册处内联闭包。
- `xxx｜admin.go:N` = 该外部路径挂到 `adminStrip`，真正 handler 在 `admin.go:N` 的子 mux 上。
- 鉴权列：`是` = `authMW`（JWT cookie / `Authorization: Bearer` / `X-API-Key`）；`是·PermX` = 另加权限位；`内部 token` = `internalTokenMW`；`否` = 该路由无 authMW（可能自带签名校验）。

| method | path | 证据（注册文件:行） | handler 函数 | 鉴权 | 流式 |
| --- | --- | --- | --- | --- | --- |
| `GET` | `/v1/api-keys` | api_keys_handler.go:89 | `APIKeyHandler.List` | 是 | — |
| `POST` | `/v1/api-keys` | api_keys_handler.go:90 | `APIKeyHandler.Create` | 是 | — |
| `DELETE` | `/v1/api-keys/{id}` | api_keys_handler.go:91 | `APIKeyHandler.Revoke` | 是 | — |
| `GET` | `/v1/admin/deps/list` | deps_admin.go:491 | `DepsHandler.List` | 是 | — |
| `GET` | `/v1/admin/deps/search` | deps_admin.go:492 | `DepsHandler.Search` | 是 | — |
| `GET` | `/v1/admin/deps/jobs` | deps_admin.go:493 | `DepsHandler.Jobs` | 是 | — |
| `GET` | `/v1/admin/deps/jobs/{id}` | deps_admin.go:494 | `DepsHandler.Job` | 是 | — |
| `GET` | `/v1/admin/deps/snapshots` | deps_admin.go:495 | `DepsHandler.ListSnapshots` | 是 | — |
| `POST` | `/v1/admin/deps/install` | deps_admin.go:496 | `DepsHandler.Install` | 是 | — |
| `POST` | `/v1/admin/deps/uninstall` | deps_admin.go:497 | `DepsHandler.Uninstall` | 是 | — |
| `POST` | `/v1/admin/deps/snapshots` | deps_admin.go:498 | `DepsHandler.CreateSnapshot` | 是 | — |
| `POST` | `/v1/admin/deps/snapshots/{id}/restore` | deps_admin.go:499 | `DepsHandler.RestoreSnapshot` | 是 | — |
| `GET` | `/v1/models` | gateway_router.go:271 | `ListUserModels` | 是 | — |
| `POST` | `/v1/conversations/{id}/fork` | gateway_router.go:312 | `ForkConversationHandler` | 是 | — |
| `POST` | `/v1/conversations/{id}/branch` | gateway_router.go:313 | `BranchConversationHandler` | 是 | — |
| `POST` | `/v1/conversations/{id}/branch/retry` | gateway_router.go:314 | `BranchRetryHandler` | 是 | — |
| `GET` | `/v1/activities` | gateway_router.go:318 | `handleActivities` | 是 | — |
| `POST` | `/v1/audio/transcribe` | gateway_router.go:331 | `AudioTranscribeHandler` | 是 | chunked 透传（ForwardRequest） |
| `GET` | `/v1/audio/availability` | gateway_router.go:332 | `AudioAvailabilityHandler` | 是 | chunked 透传（ForwardRequest） |
| `GET` | `/v1/agents` | gateway_router.go:336 | `AgentHandler.List` | 是 | — |
| `POST` | `/v1/agents` | gateway_router.go:337 | `AgentHandler.Create` | 是 | — |
| `GET` | `/v1/agents/{id}` | gateway_router.go:338 | `AgentHandler.Get` | 是 | — |
| `PUT` | `/v1/agents/{id}` | gateway_router.go:339 | `AgentHandler.Update` | 是 | — |
| `DELETE` | `/v1/agents/{id}` | gateway_router.go:340 | `AgentHandler.Delete` | 是 | — |
| `PUT` | `/v1/agents/{id}/visibility` | gateway_router.go:341 | `AgentHandler.SetVisibility` | 是 | — |
| `POST` | `/v1/agents/{id}/run` | gateway_router.go:342 | `AgentHandler.Run` | 是 | — |
| `GET` | `/v1/agents/sessions` | gateway_router.go:343 | `AgentHandler.ListSessions` | 是 | — |
| `GET` | `/v1/agents/sessions/{id}` | gateway_router.go:344 | `AgentHandler.GetSession` | 是 | — |
| `GET` | `/v1/sessions/{session_id}/runtime` | gateway_router.go:350 | `SessionRuntimeHandler.GetRuntime` | 是 | — |
| `PUT` | `/v1/sessions/{session_id}/runtime` | gateway_router.go:351 | `SessionRuntimeHandler.PutRuntime` | 是 | — |
| `GET` | `/v1/sessions/{session_id}/metrics` | gateway_router.go:352 | `SessionRuntimeHandler.GetMetrics` | 是 | — |
| `GET` | `/v1/billing/usage` | gateway_router.go:354 | `GetUsage` | 是 | — |
| `GET` | `/v1/billing/usage/export.csv` | gateway_router.go:355 | `ExportUsageCSV` | 是 | chunked CSV |
| `POST` | `/v1/billing/backfill-provider` | gateway_router.go:356 | `BackfillUsageProvider` | 是 | — |
| `GET` | `/v1/billing/prices` | gateway_router.go:357 | `ListModelPrices` | 是 | — |
| `GET` | `/v1/billing/routing-suggestions` | gateway_router.go:358 | `GetRoutingSuggestions` | 是 | — |
| `POST` | `/v1/agents/dispatch` | gateway_router.go:359 | `inline func` | 是 | — |
| `GET` | `/v1/git/credentials` | git_credentials.go:86 | `GitCredentialHandler.List` | 是 | — |
| `POST` | `/v1/git/credentials` | git_credentials.go:87 | `GitCredentialHandler.Create` | 是 | — |
| `PATCH` | `/v1/git/credentials/{id}` | git_credentials.go:88 | `GitCredentialHandler.Update` | 是 | — |
| `POST` | `/v1/git/credentials/{id}/rotate` | git_credentials.go:89 | `GitCredentialHandler.Rotate` | 是 | — |
| `DELETE` | `/v1/git/credentials/{id}` | git_credentials.go:90 | `GitCredentialHandler.Delete` | 是 | — |
| `GET` | `/v1/git/credentials/available` | git_credentials.go:91 | `GitCredentialHandler.Available` | 是 | — |
| `GET` | `/v1/im/connections` | im_handler.go:50 | `IMHandler.List` | 是 | — |
| `POST` | `/v1/im/connections` | im_handler.go:51 | `IMHandler.Create` | 是 | — |
| `PATCH` | `/v1/im/connections/{id}` | im_handler.go:52 | `IMHandler.Update` | 是 | — |
| `DELETE` | `/v1/im/connections/{id}` | im_handler.go:53 | `IMHandler.Delete` | 是 | — |
| `POST` | `/v1/im/connections/{id}/rotate` | im_handler.go:54 | `IMHandler.Rotate` | 是 | — |
| `POST` | `/v1/im/connections/{id}/bind-code` | im_handler.go:55 | `IMHandler.BindCode` | 是 | — |
| `POST` | `/v1/im/connections/{id}/unbind` | im_handler.go:56 | `IMHandler.Unbind` | 是 | — |
| `POST` | `/v1/im/connections/{id}/test` | im_handler.go:57 | `IMHandler.Test` | 是 | — |
| `GET` | `/v1/im/connections/{id}/chats` | im_handler.go:58 | `IMHandler.Chats` | 是 | — |
| `POST` | `/v1/im/weixin/login/start` | im_handler.go:60 | `IMHandler.WeixinLoginStart` | 是 | — |
| `POST` | `/v1/im/weixin/login/poll` | im_handler.go:61 | `IMHandler.WeixinLoginPoll` | 是 | — |
| `POST` | `/v1/im/feishu/registration/start` | im_handler.go:62 | `IMHandler.FeishuRegisterStart` | 是 | — |
| `POST` | `/v1/im/feishu/registration/poll` | im_handler.go:63 | `IMHandler.FeishuRegisterPoll` | 是 | — |
| `GET` | `/v1/im/connections/{id}/profile` | im_profile.go:14 | `IMHandler.GetProfile` | 是 | — |
| `PUT` | `/v1/im/connections/{id}/profile` | im_profile.go:15 | `IMHandler.PutProfile` | 是 | — |
| `GET` | `/v1/system/workspace-isolation` | isolation_settings.go:320 | `IsolationHandler.GetGlobal` | 是·PermAdminRead | — |
| `PUT` | `/v1/system/workspace-isolation` | isolation_settings.go:321 | `IsolationHandler.PutGlobal` | 是·PermAdminWrite | — |
| `GET` | `/v1/system/pulse` | isolation_settings.go:322 | `IsolationHandler.Pulse` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/isolation` | isolation_settings.go:324 | `IsolationHandler.GetProject` | 是 | — |
| `PUT` | `/v1/session-map/projects/{id}/isolation` | isolation_settings.go:325 | `IsolationHandler.PutProject` | 是 | — |
| `GET` | `/v1/sessions/{id}/isolation` | isolation_settings.go:326 | `IsolationHandler.GetSession` | 是 | — |
| `PUT` | `/v1/sessions/{id}/isolation` | isolation_settings.go:327 | `IsolationHandler.PutSession` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/shadow` | isolation_settings.go:329 | `IsolationHandler.ShadowStatus` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/shadow/diff` | isolation_settings.go:330 | `IsolationHandler.ShadowDiff` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/shadow/apply` | isolation_settings.go:331 | `IsolationHandler.ShadowApply` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/shadow/sync` | isolation_settings.go:332 | `IsolationHandler.ShadowSync` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/shadow/discard` | isolation_settings.go:333 | `IsolationHandler.ShadowDiscard` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/shadow/rebuild` | isolation_settings.go:334 | `IsolationHandler.ShadowRebuild` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/shadow/migrate` | isolation_settings.go:335 | `IsolationHandler.ShadowMigrate` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/shadow/migrate/abort` | isolation_settings.go:336 | `IsolationHandler.ShadowMigrateAbort` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/shadow/materialize` | isolation_settings.go:337 | `IsolationHandler.ShadowMaterialize` | 是 | — |
| `POST` | `/v1/system/workspace-isolation/shadow-config` | isolation_settings.go:338 | `IsolationHandler.ShadowConfigCheck` | 是·PermAdminWrite | — |
| `GET` | `/v1/system/workspace-isolation/shadows` | isolation_settings.go:339 | `IsolationHandler.ShadowList` | 是·PermAdminRead | — |
| `POST` | `/v1/system/workspace-isolation/shadows/sweep` | isolation_settings.go:340 | `IsolationHandler.ShadowSweep` | 是·PermAdminWrite | — |
| `GET` | `/v1/market/catalog` | market_handler.go:20 | `MarketHandler.Catalog` | 是 | — |
| `GET` | `/v1/market/items/{source}/{id}` | market_handler.go:21 | `MarketHandler.Item` | 是 | — |
| `GET` | `/v1/market/sources` | market_handler.go:23 | `MarketHandler.sources.List` | 是 | — |
| `POST` | `/v1/market/sources` | market_handler.go:24 | `MarketHandler.sources.Create` | 是 | — |
| `DELETE` | `/v1/market/sources/{id}` | market_handler.go:25 | `MarketHandler.sources.Delete` | 是 | — |
| `POST` | `/v1/market/install` | market_install.go:147 | `MarketInstallHandler.Install` | 是 | — |
| `DELETE` | `/v1/market/install/{source}/{kind}/{id}` | market_install.go:148 | `MarketInstallHandler.Uninstall` | 是 | — |
| `GET` | `/v1/market/install` | market_install.go:149 | `MarketInstallHandler.List` | 是 | — |
| `POST` | `/v1/market/install/{source}/{kind}/{id}/enable` | market_install.go:150 | `MarketInstallHandler.Enable` | 是 | — |
| `POST` | `/v1/market/install/{source}/{kind}/{id}/disable` | market_install.go:151 | `MarketInstallHandler.Disable` | 是 | — |
| `GET` | `/v1/notifications` | notifications.go:294 | `NotificationHandler.List` | 是 | — |
| `GET` | `/v1/notifications/unread` | notifications.go:295 | `NotificationHandler.UnreadCount` | 是 | — |
| `POST` | `/v1/notifications/read` | notifications.go:296 | `NotificationHandler.MarkRead` | 是 | — |
| `DELETE` | `/v1/notifications/{id}` | notifications.go:297 | `NotificationHandler.Delete` | 是 | — |
| `DELETE` | `/v1/notifications` | notifications.go:298 | `NotificationHandler.Clear` | 是 | — |
| `GET` | `/v1/onboarding` | onboarding_handler.go:46 | `OnboardingHandler.GetStatus` | 是 | — |
| `POST` | `/v1/onboarding/step` | onboarding_handler.go:47 | `OnboardingHandler.CompleteStep` | 是 | — |
| `POST` | `/v1/chat/completions` | openai_compat.go:347 | `OpenAICompletionsHandler` | 是 | **SSE**（body stream=true） |
| `GET` | `/v1/session-map/projects/{id}/git/remotes` | project_git_push.go:52 | `ProjectGitDeliveryHandler.ListRemotes` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/git/push` | project_git_push.go:54 | `ProjectGitDeliveryHandler.Push` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/git/pr` | project_pr.go:43 | `ProjectGitDeliveryHandler.GetPullRequest` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/git/pr` | project_pr.go:45 | `ProjectGitDeliveryHandler.CreatePullRequest` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/git/pr/status` | project_pr.go:47 | `ProjectGitDeliveryHandler.RefreshPullRequest` | 是 | — |
| `GET` | `/v1/admin/metrics` | routes_admin.go:29 | `AdminHandler.Metrics｜admin.go:46` | 是 | — |
| `GET` | `/v1/admin/users` | routes_admin.go:30 | `AdminHandler.ListUsers｜admin.go:49` | 是 | — |
| `GET` | `/v1/admin/users/{id}` | routes_admin.go:31 | `AdminHandler.GetUser｜admin.go:51` | 是 | — |
| `POST` | `/v1/admin/users` | routes_admin.go:32 | `AdminHandler.CreateUser｜admin.go:50` | 是 | — |
| `PUT` | `/v1/admin/users/{id}` | routes_admin.go:33 | `AdminHandler.UpdateUser｜admin.go:52` | 是 | — |
| `DELETE` | `/v1/admin/users/{id}` | routes_admin.go:34 | `AdminHandler.DeleteUser｜admin.go:53` | 是 | — |
| `POST` | `/v1/admin/users/{id}/password/reset` | routes_admin.go:35 | `AdminHandler.ResetUserPassword｜admin.go:54` | 是 | — |
| `POST` | `/v1/admin/users/{id}/invite` | routes_admin.go:36 | `AdminHandler.CreateUserInvite｜admin.go:55` | 是 | — |
| `POST` | `/v1/admin/users/{id}/disable` | routes_admin.go:37 | `inline func｜admin.go:56` | 是 | — |
| `POST` | `/v1/admin/users/{id}/enable` | routes_admin.go:38 | `inline func｜admin.go:59` | 是 | — |
| `POST` | `/v1/admin/users/{id}/force-logout` | routes_admin.go:39 | `AdminHandler.ForceLogout｜admin.go:62` | 是 | — |
| `GET` | `/v1/admin/system` | routes_admin.go:40 | `AdminHandler.SystemInfo｜admin.go:63` | 是 | — |
| `GET` | `/v1/admin/diagnostics` | routes_admin.go:41 | `AdminHandler.GetDiagnostics｜admin.go:70` | 是 | — |
| `GET` | `/v1/admin/engines` | routes_admin.go:42 | `AdminHandler.ListEngines｜admin.go:90` | 是 | — |
| `GET` | `/v1/admin/mail` | routes_admin.go:43 | `AdminHandler.GetMailConfig｜admin.go:91` | 是 | — |
| `PUT` | `/v1/admin/mail` | routes_admin.go:44 | `AdminHandler.SaveMailConfig｜admin.go:92` | 是 | — |
| `POST` | `/v1/admin/mail/test` | routes_admin.go:45 | `AdminHandler.TestMail｜admin.go:93` | 是 | — |
| `GET` | `/v1/admin/export` | routes_admin.go:46 | `AdminHandler.ExportTenantData｜admin.go:94` | 是 | chunked CSV |
| `GET` | `/v1/admin/audit-logs` | routes_admin.go:47 | `AdminHandler.ListAuditLogs｜admin.go:47` | 是 | — |
| `GET` | `/v1/admin/audit-logs/export.csv` | routes_admin.go:48 | `AdminHandler.ExportAuditLogs｜admin.go:48` | 是 | chunked CSV |
| `GET` | `/v1/admin/diagnostics/summary` | routes_admin.go:49 | `AdminHandler.GetDiagnosticsSummary｜admin.go:71` | 是 | — |
| `GET` | `/v1/admin/diagnostics/extensions` | routes_admin.go:50 | `AdminHandler.GetExtensionsDiagnostic｜admin.go:72` | 是 | — |
| `GET` | `/v1/admin/usage/catalog` | routes_admin.go:52 | `adminStrip（adminMux 无对应子路由 → 404）` | 是 | — |
| `GET` | `/v1/admin/billing/price-coverage` | routes_admin.go:53 | `GetPriceCoverage` | 是 | — |
| `GET` | `/v1/admin/billing/price-sources` | routes_admin.go:54 | `GetPriceSources` | 是 | — |
| `PUT` | `/v1/admin/model-prices/{model}` | routes_admin.go:55 | `UpsertModelPrice` | 是 | — |
| `POST` | `/v1/admin/billing/model-prices/import` | routes_admin.go:56 | `ImportModelPrices` | 是 | — |
| `POST` | `/v1/admin/billing/backfill-provider` | routes_admin.go:57 | `BackfillModelPriceProviders` | 是 | — |
| `GET` | `/v1/admin/onboarding/funnel` | routes_admin.go:58 | `AdminHandler.GetOnboardingFunnel｜admin.go:73` | 是 | — |
| `POST` | `/v1/admin/maintenance` | routes_admin.go:59 | `AdminHandler.TriggerMaintenance｜admin.go:74` | 是 | — |
| `POST` | `/v1/admin/checkpoints/gc` | routes_admin.go:60 | `CheckpointGcHandler` | 是 | — |
| `GET` | `/v1/admin/kb` | routes_admin.go:61 | `inline func` | 是 | chunked 透传（ForwardRequest） |
| `GET` | `/v1/admin/personas` | routes_admin.go:71 | `PersonaHandler.ListAdmin｜admin.go:65` | 是 | — |
| `POST` | `/v1/admin/personas` | routes_admin.go:72 | `PersonaHandler.Create｜admin.go:66` | 是 | — |
| `PUT` | `/v1/admin/personas/{id}` | routes_admin.go:73 | `PersonaHandler.Update｜admin.go:67` | 是 | — |
| `DELETE` | `/v1/admin/personas/{id}` | routes_admin.go:74 | `PersonaHandler.Delete｜admin.go:68` | 是 | — |
| `POST` | `/v1/admin/personas/{id}/default` | routes_admin.go:75 | `PersonaHandler.SetDefault｜admin.go:69` | 是 | — |
| `GET` | `/v1/admin/storage` | routes_admin.go:77 | `AdminHandler.GetStorage｜admin.go:75` | 是 | — |
| `PUT` | `/v1/admin/storage` | routes_admin.go:78 | `AdminHandler.UpdateStorage｜admin.go:76` | 是 | — |
| `POST` | `/v1/admin/storage/test` | routes_admin.go:79 | `AdminHandler.TestStorage｜admin.go:77` | 是 | — |
| `GET` | `/v1/admin/redis` | routes_admin.go:81 | `AdminHandler.GetRedis｜admin.go:78` | 是 | — |
| `PUT` | `/v1/admin/redis` | routes_admin.go:82 | `AdminHandler.UpdateRedis｜admin.go:79` | 是 | — |
| `POST` | `/v1/admin/redis/test` | routes_admin.go:83 | `AdminHandler.TestRedis｜admin.go:80` | 是 | — |
| `GET` | `/v1/admin/redis/slow-log` | routes_admin.go:84 | `AdminHandler.RedisSlowLog｜admin.go:23` | 是 | — |
| `POST` | `/v1/admin/redis/flush-all` | routes_admin.go:85 | `AdminHandler.RedisFlushAll｜admin.go:24` | 是 | — |
| `GET` | `/v1/admin/database/status` | routes_admin.go:87 | `AdminHandler.DatabaseStatus｜admin.go:19` | 是 | — |
| `GET` | `/v1/admin/database/configs` | routes_admin.go:88 | `AdminHandler.DatabaseConfigs｜admin.go:18` | 是 | — |
| `POST` | `/v1/admin/database/query` | routes_admin.go:89 | `AdminHandler.DatabaseQuery｜admin.go:20` | 是 | — |
| `POST` | `/v1/admin/database/optimize/{action}` | routes_admin.go:90 | `AdminHandler.DatabaseOptimize｜admin.go:21` | 是 | — |
| `GET` | `/v1/admin/queue` | routes_admin.go:92 | `AdminHandler.GetQueueStats｜admin.go:82` | 是 | — |
| `POST` | `/v1/admin/queue/flush` | routes_admin.go:93 | `AdminHandler.FlushQueue｜admin.go:83` | 是 | — |
| `POST` | `/v1/admin/queue/pause` | routes_admin.go:94 | `AdminHandler.PauseQueue｜admin.go:84` | 是 | — |
| `GET` | `/v1/admin/shares` | routes_admin.go:96 | `AdminHandler.ListShares` | 是 | — |
| `DELETE` | `/v1/admin/shares/{id}` | routes_admin.go:97 | `AdminHandler.RevokeShare` | 是 | — |
| `DELETE` | `/v1/admin/shares` | routes_admin.go:98 | `AdminHandler.RevokeShares` | 是 | — |
| `GET` | `/v1/admin/cache/stats` | routes_admin.go:100 | `AdminHandler.GetCacheStats｜admin.go:86` | 是 | — |
| `GET` | `/v1/admin/performance` | routes_admin.go:102 | `AdminHandler.GetPerformance｜admin.go:88` | 是 | — |
| `GET` | `/v1/admin/monitor/overview` | routes_admin.go:104 | `AdminHandler.GetMonitorOverview｜admin.go:89` | 是 | — |
| `GET` | `/v1/admin/monitor/history` | routes_admin.go:105 | `AdminHandler.GetMonitorHistory｜admin.go:95` | 是 | — |
| `GET` | `/v1/admin/retention` | routes_admin.go:107 | `AdminHandler.GetRetentionInfo｜admin.go:97` | 是 | — |
| `POST` | `/v1/admin/retention/run` | routes_admin.go:108 | `AdminHandler.RunRetentionNow｜admin.go:98` | 是 | — |
| `POST` | `/v1/admin/retention/preview` | routes_admin.go:110 | `AdminHandler.RetentionPreviewHandler` | 是 | — |
| `GET` | `/v1/admin/gateway/breakers` | routes_admin.go:113 | `AdminHandler.GetGatewayBreakers｜admin.go:100` | 是 | — |
| `POST` | `/v1/admin/gateway/reset-breaker` | routes_admin.go:114 | `AdminHandler.ResetGatewayBreaker｜admin.go:101` | 是 | — |
| `GET` | `/v1/admin/api-keys` | routes_admin.go:116 | `AdminHandler.ListLLMKeys` | 是 | chunked 透传（ForwardRequest） |
| `POST` | `/v1/admin/api-keys` | routes_admin.go:117 | `AdminHandler.AddLLMKey` | 是 | chunked 透传（ForwardRequest） |
| `PUT` | `/v1/admin/api-keys/{id}` | routes_admin.go:118 | `AdminHandler.UpdateLLMKeyStatus` | 是 | chunked 透传（ForwardRequest） |
| `PUT` | `/v1/admin/api-keys/{id}/weight` | routes_admin.go:119 | `AdminHandler.UpdateLLMKeyWeight` | 是 | chunked 透传（ForwardRequest） |
| `DELETE` | `/v1/admin/api-keys/{id}` | routes_admin.go:120 | `AdminHandler.DeleteLLMKey` | 是 | chunked 透传（ForwardRequest） |
| `GET` | `/v1/admin/kms/status` | routes_admin.go:122 | `AdminHandler.KMSStatus` | 是 | — |
| `POST` | `/v1/admin/kms/rotate` | routes_admin.go:123 | `AdminHandler.RotateKMS` | 是 | — |
| `GET` | `/v1/admin/llm-providers` | routes_admin.go:125 | `AdminHandler.ListLLMProviders` | 是 | — |
| `PUT` | `/v1/admin/llm-providers/{id}` | routes_admin.go:126 | `AdminHandler.SetLLMProviderConfig` | 是 | — |
| `GET` | `/v1/admin/models` | routes_admin.go:128 | `AdminHandler.ListModels｜admin.go:26` | 是 | — |
| `POST` | `/v1/admin/models` | routes_admin.go:129 | `AdminHandler.CreateModel｜admin.go:27` | 是 | — |
| `PUT` | `/v1/admin/models/batch` | routes_admin.go:130 | `AdminHandler.BatchUpdateModels｜admin.go:28` | 是 | — |
| `PUT` | `/v1/admin/models/{id}` | routes_admin.go:131 | `AdminHandler.UpdateModel｜admin.go:29` | 是 | — |
| `DELETE` | `/v1/admin/models/{id}` | routes_admin.go:132 | `AdminHandler.DeleteModel｜admin.go:30` | 是 | — |
| `GET` | `/v1/admin/settings` | routes_admin.go:134 | `AdminHandler.GetSettings｜admin.go:110` | 是 | — |
| `PUT` | `/v1/admin/settings` | routes_admin.go:135 | `AdminHandler.SaveSettings｜admin.go:109` | 是 | — |
| `GET` | `/v1/admin/service` | routes_admin.go:137 | `AdminHandler.GetServiceInfo｜admin.go:112` | 是 | — |
| `PUT` | `/v1/admin/service` | routes_admin.go:138 | `AdminHandler.SaveServiceInfo｜admin.go:113` | 是 | — |
| `GET` | `/v1/admin/knowledge` | routes_admin.go:140 | `AdminHandler.GetKnowledgeInfo｜admin.go:115` | 是 | — |
| `PUT` | `/v1/admin/knowledge` | routes_admin.go:141 | `AdminHandler.SaveKnowledgeInfo｜admin.go:116` | 是 | — |
| `POST` | `/v1/admin/knowledge/test` | routes_admin.go:142 | `AdminHandler.TestKnowledgeService｜admin.go:117` | 是 | — |
| `GET` | `/v1/admin/plugin-allowlist` | routes_admin.go:144 | `AdminHandler.GetPluginAllowlist` | 是 | — |
| `PUT` | `/v1/admin/plugin-allowlist` | routes_admin.go:145 | `AdminHandler.UpdatePluginAllowlist` | 是 | — |
| `POST` | `/v1/agent/approval` | routes_agent.go:37 | `SubmitHandler.SubmitApproval` | 是 | — |
| `POST` | `/v1/agent/answer` | routes_agent.go:38 | `SubmitHandler.SubmitAnswer` | 是 | — |
| `POST` | `/v1/agent/interrupt` | routes_agent.go:39 | `SubmitHandler.SubmitInterrupt` | 是 | — |
| `POST` | `/v1/agent/steer` | routes_agent.go:40 | `SubmitHandler.SubmitSteer` | 是 | — |
| `POST` | `/v1/agent/sessions/{session_id}/recover` | routes_agent.go:42 | `SubmitHandler.RecoverSession` | 是 | — |
| `GET` | `/v1/agent/output-controls` | routes_agent.go:46 | `inline func` | 是 | chunked 透传（ForwardRequest） |
| `POST` | `/v1/agent/refine` | routes_agent.go:50 | `inline func` | 是 | chunked 透传（ForwardRequest） |
| `GET` | `/v1/agent/sessions/{session_id}/interactions` | routes_agent.go:56 | `InteractionHandler.List` | 是 | — |
| `POST` | `/v1/agent/interactions/{interaction_id}/resolve` | routes_agent.go:58 | `InteractionHandler.Resolve` | 是 | — |
| `GET` | `/v1/agent/interactions` | routes_agent.go:60 | `InteractionHandler.ListForUser` | 是 | — |
| `GET` | `/v1/agent/interactions/stream` | routes_agent.go:62 | `UserSSEHandler` | 是 | **SSE** |
| `GET` | `/v1/jobs` | routes_agent.go:66 | `JobsHandler.List` | 是 | — |
| `GET` | `/v1/jobs/{job_id}` | routes_agent.go:67 | `JobsHandler.Get` | 是 | — |
| `POST` | `/v1/jobs/{job_id}/kill` | routes_agent.go:68 | `JobsHandler.Kill` | 是 | — |
| `POST` | `/submit` | routes_agent.go:190 | `inline submitHandlerFunc（routes_agent.go:71）` | 是 | — |
| `POST` | `/v1/agent/submit` | routes_agent.go:191 | `inline submitHandlerFunc（routes_agent.go:71）` | 是 | — |
| `POST` | `/cancel` | routes_agent.go:197 | `handleCancel（routes_agent.go:193）` | 是 | — |
| `POST` | `/v1/agent/cancel` | routes_agent.go:198 | `handleCancel（routes_agent.go:193）` | 是 | — |
| `GET` | `/events` | routes_agent.go:201 | `SSEHandler(hub, sessionMgr)` | 是 | **SSE** |
| `GET` | `/v1/events` | routes_agent.go:202 | `SSEHandler(hub, sessionMgr)` | 是 | **SSE** |
| `GET` | `/ws/device-fs` | routes_agent.go:203 | `DeviceFSHandler` | 否 | **WebSocket** |
| `POST` | `/v1/device-fs/ticket` | routes_agent.go:204 | `DeviceFSTicketHandler` | 是 | — |
| `POST` | `/v1/auth/login` | routes_auth.go:10 | `authHandler.Login` | 否 | — |
| `POST` | `/v1/auth/register` | routes_auth.go:11 | `authHandler.Register` | 否 | — |
| `POST` | `/v1/auth/refresh` | routes_auth.go:12 | `authHandler.Refresh` | 否 | — |
| `POST` | `/v1/auth/invite/accept` | routes_auth.go:13 | `AcceptInvite` | 否 | — |
| `POST` | `/v1/auth/logout` | routes_auth.go:14 | `authHandler.Logout` | 是 | — |
| `GET` | `/v1/auth/session` | routes_auth.go:15 | `authHandler.Session` | 否 | — |
| `POST` | `/v1/auth/session` | routes_auth.go:17 | `authHandler.LocalBootstrapSession` | 否 | — |
| `GET` | `/v1/auth/profile` | routes_auth.go:19 | `authHandler.Profile` | 是 | — |
| `PUT` | `/v1/auth/profile` | routes_auth.go:20 | `authHandler.UpdateProfile` | 是 | — |
| `POST` | `/v1/auth/password` | routes_auth.go:21 | `authHandler.ChangePassword` | 是 | — |
| `GET` | `/v1/conversations` | routes_conversation.go:16 | `ConversationHandler.List` | 是 | — |
| `POST` | `/v1/conversations` | routes_conversation.go:17 | `ConversationHandler.Create` | 是 | — |
| `GET` | `/v1/conversations/{id}` | routes_conversation.go:18 | `ConversationHandler.Get` | 是 | — |
| `GET` | `/v1/conversations/{id}/fork-points` | routes_conversation.go:19 | `ConversationHandler.ForkPoints` | 是 | — |
| `POST` | `/v1/conversations/{id}/rewind` | routes_conversation.go:20 | `ConversationHandler.Rewind` | 是 | — |
| `PUT` | `/v1/conversations/{id}` | routes_conversation.go:21 | `ConversationHandler.Update` | 是 | — |
| `DELETE` | `/v1/conversations/{id}` | routes_conversation.go:22 | `ConversationHandler.Delete` | 是 | — |
| `GET` | `/v1/personas` | routes_conversation.go:25 | `PersonaHandler.ListForUser` | 是 | — |
| `GET` | `/v1/chat/sessions/{id}/tool-calls/{tcID}/output` | routes_conversation.go:27 | `ConversationHandler.ToolOutput` | 是 | — |
| `GET` | `/v1/conversations/{id}/plan` | routes_conversation.go:31 | `PlanHandler.GetPlan` | 是 | — |
| `POST` | `/v1/conversations/{id}/plan` | routes_conversation.go:32 | `PlanHandler.RevisePlan` | 是 | — |
| `POST` | `/v1/conversations/{id}/plan/{plan_id}/decide` | routes_conversation.go:33 | `PlanHandler.DecidePlan` | 是 | — |
| `GET` | `/v1/conversations/{id}/plan/epoch` | routes_conversation.go:34 | `PlanHandler.PlanApprovalEpoch` | 是 | — |
| `POST` | `/v1/conversations/{id}/share` | routes_conversation.go:37 | `ShareHandler.Create` | 是 | — |
| `GET` | `/v1/conversations/{id}/share` | routes_conversation.go:38 | `ShareHandler.GetActive` | 是 | — |
| `DELETE` | `/v1/conversations/{id}/share` | routes_conversation.go:39 | `ShareHandler.Revoke` | 是 | — |
| `GET` | `/v1/session-map/workspaces` | routes_conversation.go:42 | `SessionMapHandler.ListWorkspaces` | 是 | — |
| `POST` | `/v1/session-map/workspaces` | routes_conversation.go:43 | `SessionMapHandler.CreateWorkspace` | 是 | — |
| `GET` | `/v1/session-map/workspaces/{id}` | routes_conversation.go:44 | `SessionMapHandler.GetWorkspace` | 是 | — |
| `PUT` | `/v1/session-map/workspaces/{id}` | routes_conversation.go:45 | `SessionMapHandler.SaveWorkspace` | 是 | — |
| `DELETE` | `/v1/session-map/workspaces/{id}` | routes_conversation.go:46 | `SessionMapHandler.DeleteWorkspace` | 是 | — |
| `POST` | `/v1/session-map/workspaces/{id}/fork-node` | routes_conversation.go:47 | `SessionMapHandler.ForkNode` | 是 | — |
| `GET` | `/v1/session-map/projects` | routes_conversation.go:48 | `SessionMapHandler.ListProjects` | 是 | — |
| `POST` | `/v1/session-map/projects` | routes_conversation.go:49 | `SessionMapHandler.CreateProject` | 是 | — |
| `PATCH` | `/v1/session-map/projects/{id}` | routes_conversation.go:50 | `SessionMapHandler.PatchProject` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/device-write` | routes_conversation.go:51 | `SessionMapHandler.GetDeviceWriteLease` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/device-write` | routes_conversation.go:52 | `SessionMapHandler.SetDeviceWriteLease` | 是 | — |
| `DELETE` | `/v1/session-map/projects/{id}` | routes_conversation.go:53 | `SessionMapHandler.DeleteWorkspace` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/sessions` | routes_conversation.go:54 | `SessionMapHandler.ListProjectSessions` | 是 | — |
| `PUT` | `/v1/session-map/projects/{id}/sessions/{sid}` | routes_conversation.go:55 | `SessionMapHandler.BindProjectSession` | 是 | — |
| `DELETE` | `/v1/session-map/projects/{id}/sessions/{sid}` | routes_conversation.go:56 | `SessionMapHandler.UnbindProjectSession` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/files` | routes_conversation.go:57 | `SessionMapHandler.ListProjectFiles` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/files/search` | routes_conversation.go:58 | `SessionMapHandler.SearchProjectFiles` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/file` | routes_conversation.go:59 | `SessionMapHandler.ReadProjectFile` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/files/search-content` | routes_conversation.go:60 | `SessionMapHandler.SearchProjectContent` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/file/raw` | routes_conversation.go:61 | `SessionMapHandler.RawProjectFile` | 是 | chunked 二进制 |
| `GET` | `/v1/session-map/projects/{id}/changes` | routes_conversation.go:62 | `SessionMapHandler.ListProjectChanges` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/git/stage` | routes_conversation.go:63 | `SessionMapHandler.StageProjectGit` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/git/unstage` | routes_conversation.go:64 | `SessionMapHandler.UnstageProjectGit` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/git/commit` | routes_conversation.go:65 | `SessionMapHandler.CommitProjectGit` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/git/commit-message` | routes_conversation.go:66 | `SessionMapHandler.GenerateCommitMessage` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/git/discard` | routes_conversation.go:67 | `SessionMapHandler.DiscardProjectGit` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/git/branches` | routes_conversation.go:68 | `SessionMapHandler.ListProjectGitBranches` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/git/branch` | routes_conversation.go:69 | `SessionMapHandler.BranchProjectGit` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/diff` | routes_conversation.go:70 | `SessionMapHandler.ListProjectDiff` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/git-log` | routes_conversation.go:71 | `SessionMapHandler.ListProjectLog` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/commit` | routes_conversation.go:72 | `SessionMapHandler.ShowProjectCommit` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/checkpoints` | routes_conversation.go:73 | `SessionMapHandler.ListProjectCheckpoints` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/timeline` | routes_conversation.go:74 | `SessionMapHandler.ProjectTimelineHandler` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/checkpoint-health` | routes_conversation.go:75 | `SessionMapHandler.CheckpointHealthHandler` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/checkpoint-settings` | routes_conversation.go:76 | `SessionMapHandler.CheckpointSettingsHandler` | 是 | — |
| `PUT` | `/v1/session-map/projects/{id}/checkpoint-settings` | routes_conversation.go:77 | `SessionMapHandler.CheckpointSettingsPutHandler` | 是 | — |
| `GET` | `/v1/session-map/projects/{id}/vcs` | routes_conversation.go:78 | `SessionMapHandler.GetProjectVCS` | 是 | — |
| `POST` | `/v1/session-map/projects/{id}/vcs/init` | routes_conversation.go:79 | `SessionMapHandler.InitProjectVCS` | 是 | — |
| `GET` | `/v1/session-map/unassigned-sessions` | routes_conversation.go:80 | `SessionMapHandler.ListUnassignedSessions` | 是 | — |
| `GET` | `/v1/session-map/sessions/{sid}/project` | routes_conversation.go:81 | `SessionMapHandler.SessionProject` | 是 | — |
| `GET` | `/v1/shares` | routes_conversation.go:82 | `ShareHandler.List` | 是 | — |
| `POST` | `/v1/desktop/infer` | routes_desktop.go:15 | `DesktopInferHandler` | 是 | chunked 透传（ForwardRequest） |
| `GET` | `/v1/media` | routes_media.go:15 | `MediaHandler.List` | 是 | — |
| `POST` | `/v1/media` | routes_media.go:16 | `MediaHandler.Create` | 是 | — |
| `POST` | `/v1/media/folders` | routes_media.go:17 | `MediaHandler.CreateFolder` | 是 | — |
| `GET` | `/v1/media/folders` | routes_media.go:18 | `MediaHandler.ListFolders` | 是 | — |
| `POST` | `/v1/media/upload` | routes_media.go:19 | `MediaHandler.Upload` | 是 | 请求体流式上传 |
| `POST` | `/v1/media/presign` | routes_media.go:20 | `MediaHandler.PresignUpload` | 是 | — |
| `POST` | `/v1/media/complete` | routes_media.go:21 | `MediaHandler.CompleteUpload` | 是 | — |
| `POST` | `/v1/media/batch-delete` | routes_media.go:22 | `MediaHandler.BatchDelete` | 是 | — |
| `POST` | `/v1/media/copy` | routes_media.go:23 | `MediaHandler.Copy` | 是 | — |
| `PUT` | `/v1/media/{id}` | routes_media.go:24 | `MediaHandler.Update` | 是 | — |
| `GET` | `/v1/media/{id}/download` | routes_media.go:25 | `MediaHandler.Download` | 是 | chunked 二进制 |
| `POST` | `/v1/media/{id}/share` | routes_media.go:26 | `MediaHandler.Share` | 是 | — |
| `DELETE` | `/v1/media/{id}` | routes_media.go:27 | `MediaHandler.Delete` | 是 | — |
| `POST` | `/v1/media/{id}/sign` | routes_media.go:30 | `MediaHandler.SignMedia` | 是 | — |
| `GET` | `/media/s/{assetID}` | routes_media.go:31 | `MediaHandler.ServeSignedMedia` | 否 | chunked 二进制 |
| `GET` | `/v1/plugins` | routes_plugin.go:10 | `PluginHandler.List` | 是 | — |
| `GET` | `/v1/plugins/builtin` | routes_plugin.go:11 | `PluginHandler.Builtin` | 是 | — |
| `GET` | `/v1/plugins/authorization` | routes_plugin.go:12 | `PluginHandler.GetAuthorization` | 是 | — |
| `PUT` | `/v1/plugins/authorization` | routes_plugin.go:13 | `PluginHandler.SetAuthorization` | 是 | — |
| `POST` | `/v1/plugins/{name}/approve` | routes_plugin.go:14 | `PluginHandler.Approve` | 是 | — |
| `POST` | `/v1/plugins/{name}/install` | routes_plugin.go:15 | `PluginHandler.Install` | 是 | — |
| `PUT` | `/v1/plugins/{name}` | routes_plugin.go:16 | `PluginHandler.Update` | 是 | — |
| `POST` | `/v1/plugins/{name}/test` | routes_plugin.go:17 | `PluginHandler.Test` | 是 | — |
| `DELETE` | `/v1/plugins/{name}` | routes_plugin.go:18 | `PluginHandler.Uninstall` | 是 | — |
| `POST` | `/v1/plugins/{name}/oauth/begin` | routes_plugin.go:20 | `PluginHandler.BeginOAuth` | 是 | — |
| `GET` | `/v1/plugins/{name}/oauth/status` | routes_plugin.go:21 | `PluginHandler.OAuthStatus` | 是 | — |
| `DELETE` | `/v1/plugins/{name}/oauth` | routes_plugin.go:22 | `PluginHandler.RevokeOAuth` | 是 | — |
| `GET` | `/v1/plugins/oauth/callback` | routes_plugin.go:23 | `PluginHandler.OAuthCallback` | 否 | — |
| `GET` | `/v1/kb` | routes_proxy.go:183 | `newProxy/kbP` | 是 | — |
| `POST` | `/v1/kb` | routes_proxy.go:184 | `newProxy/kbP` | 是 | — |
| `GET` | `/v1/kb/settings` | routes_proxy.go:185 | `newProxy/kbP` | 是 | — |
| `PUT` | `/v1/kb/settings` | routes_proxy.go:186 | `newProxy/kbP` | 是 | — |
| `POST` | `/v1/kb/settings/verify` | routes_proxy.go:187 | `newProxy/kbP` | 是 | — |
| `GET` | `/v1/kb/admin/list` | routes_proxy.go:188 | `newProxy/kbP` | 是 | — |
| `GET` | `/v1/kb/{id}` | routes_proxy.go:189 | `newProxy/kbP` | 是 | — |
| `PUT` | `/v1/kb/{id}` | routes_proxy.go:190 | `newProxy/kbP` | 是 | — |
| `DELETE` | `/v1/kb/{id}` | routes_proxy.go:191 | `newProxy/kbP` | 是 | — |
| `POST` | `/v1/kb/{id}/documents` | routes_proxy.go:192 | `inline func` | 是 | chunked 透传（ForwardRequest） |
| `GET` | `/v1/kb/{id}/documents` | routes_proxy.go:200 | `newProxy/kbP` | 是 | — |
| `POST` | `/v1/kb/{id}/build` | routes_proxy.go:201 | `newProxy/kbP` | 是 | — |
| `POST` | `/v1/kb/{id}/query` | routes_proxy.go:202 | `newProxy/kbP` | 是 | — |
| `GET` | `/v1/kb/{id}/documents/{doc_id}/preview` | routes_proxy.go:207 | `newProxy/previewP` | 是 | — |
| `PUT` | `/v1/kb/{id}/visibility` | routes_proxy.go:210 | `handleKBVisibility` | 是 | — |
| `PUT` | `/v1/kb/{id}/status` | routes_proxy.go:211 | `newProxy/kbP` | 是 | — |
| `GET` | `/v1/kb/{id}/status` | routes_proxy.go:212 | `newProxy/kbP` | 是 | — |
| `GET` | `/v1/kb/{id}/stats` | routes_proxy.go:213 | `newProxy/kbP` | 是 | — |
| `GET` | `/v1/knowledge/{id}/stats` | routes_proxy.go:214 | `newProxy/kbP` | 是 | — |
| `POST` | `/v1/kb/{id}/reindex` | routes_proxy.go:217 | `newProxy/kbP` | 是 | — |
| `DELETE` | `/v1/kb/{id}/documents` | routes_proxy.go:218 | `inline func` | 是 | — |
| `POST` | `/v1/chat/submit` | routes_proxy.go:248 | `newProxy/chatP` | 是 | — |
| `GET` | `/v1/chat/sessions/{id}/messages` | routes_proxy.go:249 | `newProxy/chatP` | 是 | — |
| `POST` | `/v1/quick-execute` | routes_proxy.go:250 | `newProxy/chatP` | 是 | — |
| `GET` | `/v1/capabilities` | routes_proxy.go:253 | `newProxy/capP` | 是 | — |
| `POST` | `/v1/capabilities/search` | routes_proxy.go:254 | `newProxy/capP` | 是 | — |
| `GET` | `/v1/memory/profile` | routes_proxy.go:258 | `newProxy/memP` | 是 | — |
| `POST` | `/v1/memory/profile` | routes_proxy.go:259 | `newProxy/memP` | 是 | — |
| `PUT` | `/v1/memory/profile` | routes_proxy.go:260 | `newProxy/memP` | 是 | — |
| `DELETE` | `/v1/memory/profile/{id}` | routes_proxy.go:261 | `newProxy/memP` | 是 | — |
| `POST` | `/v1/memory/profile/{id}/scope` | routes_proxy.go:262 | `newProxy/memP` | 是 | — |
| `POST` | `/v1/memory/profile/clear` | routes_proxy.go:263 | `newProxy/memP` | 是 | — |
| `POST` | `/v1/memory/search` | routes_proxy.go:264 | `newProxy/memP` | 是 | — |
| `POST` | `/v1/memory/organize` | routes_proxy.go:265 | `newProxy/memP` | 是 | — |
| `GET` | `/v1/memory/organize/status` | routes_proxy.go:266 | `newProxy/memP` | 是 | — |
| `GET` | `/v1/memory/summaries` | routes_proxy.go:267 | `newProxy/memP` | 是 | — |
| `GET` | `/v1/memory/conflicts` | routes_proxy.go:268 | `newProxy/memP` | 是 | — |
| `POST` | `/v1/memory/conflicts/{conflict_id}/resolve` | routes_proxy.go:269 | `newProxy/memP` | 是 | — |
| `DELETE` | `/v1/memory/conflicts/{conflict_id}` | routes_proxy.go:270 | `newProxy/memP` | 是 | — |
| `POST` | `/v1/checkpoints/{cid}/restore` | routes_proxy.go:272 | `CheckpointRestoreHandler` | 是 | — |
| `POST` | `/v1/checkpoints/{cid}/preflight` | routes_proxy.go:273 | `CheckpointPreflightHandler` | 是 | — |
| `POST` | `/v1/checkpoints/{cid}/diff` | routes_proxy.go:275 | `CheckpointDiffHandler` | 是 | — |
| `POST` | `/v1/checkpoints/{cid}/index` | routes_proxy.go:277 | `CheckpointIndexHandler` | 是 | — |
| `GET` | `/v1/checkpoints/{cid}/index-patch/{sha}` | routes_proxy.go:278 | `CheckpointIndexPatchHandler` | 是 | — |
| `GET` | `/search` | routes_public.go:23 | `SearchHandler.Search` | 是 | — |
| `GET` | `/v1/search` | routes_public.go:24 | `SearchHandler.Search` | 是 | — |
| `GET` | `/v1/share/{id}` | routes_public.go:26 | `ShareHandler.PublicGet` | 否 | — |
| `GET` | `/health` | routes_public.go:28 | `handleHealth` | 否（公开） | — |
| `GET` | `/metrics` | routes_public.go:29 | `SystemHandler.PrometheusMetrics（metricsAuthMW 包裹）` | 是（或 MetricsToken Bearer） | — |
| `GET` | `/docs/` | routes_public.go:30 | `http.FileServer(http.Dir("docs"))` | 是·PermAdminRead | — |
| `GET` | `/ready` | routes_public.go:32 | `handleReadiness` | 否（公开） | — |
| `GET` | `/v1/internal/engine-config` | routes_public.go:33 | `EngineConfig` | 内部 token | — |
| `(ANY)` | `/v1/device-webdav/` | routes_public.go:34 | `DeviceWebDAVHandler` | 内部 token | chunked 双向 |
| `POST` | `/v1/device-browser/` | routes_public.go:35 | `DeviceBrowserHandler` | 内部 token | chunked 透传 |
| `GET` | `/v1/internal/knowledge-model` | routes_public.go:37 | `KnowledgeModel` | 内部 token | — |
| `GET` | `/v1/internal/knowledge-config` | routes_public.go:39 | `KnowledgeConfig` | 内部 token | — |
| `GET` | `/v1/internal/agent-config` | routes_public.go:41 | `AgentConfig` | 内部 token | — |
| `GET` | `/v1/internal/model-routes` | routes_public.go:43 | `handleModelRoutesSync` | 内部 token | — |
| `POST` | `/v1/internal/tool-authorize` | routes_public.go:45 | `ToolAuthorizeHandler` | 内部 token | — |
| `POST` | `/v1/internal/audit/exec` | routes_public.go:47 | `ExecAuditIngestHandler` | 内部 token | — |
| `POST` | `/v1/internal/checkpoints` | routes_public.go:49 | `IngestProjectCheckpoint` | 内部 token | — |
| `POST` | `/v1/internal/usage-events` | routes_public.go:51 | `IngestUsageEvents` | 内部 token | — |
| `POST` | `/v1/internal/db/query` | routes_public.go:53 | `SystemHandler.DBQuery` | 内部 token | — |
| `POST` | `/v1/internal/db/execute` | routes_public.go:54 | `SystemHandler.DBExecute` | 内部 token | — |
| `POST` | `/v1/internal/db/batch-execute` | routes_public.go:55 | `SystemHandler.DBBatchExecute` | 内部 token | — |
| `GET` | `/v1/internal/db/health` | routes_public.go:56 | `SystemHandler.DatabaseHealth` | 内部 token | — |
| `GET` | `/v1/internal/python/health` | routes_public.go:58 | `SystemHandler.PythonEngineHealth` | 内部 token | — |
| `POST` | `/v1/internal/redis/get` | routes_public.go:60 | `SystemHandler.RedisGet` | 内部 token | — |
| `POST` | `/v1/internal/redis/set` | routes_public.go:61 | `SystemHandler.RedisSet` | 内部 token | — |
| `POST` | `/v1/internal/redis/del` | routes_public.go:62 | `SystemHandler.RedisDel` | 内部 token | — |
| `GET` | `/v1/internal/redis/health` | routes_public.go:63 | `SystemHandler.RedisHealth` | 内部 token | — |
| `POST` | `/v1/internal/media/assets` | routes_public.go:65 | `MediaHandler.InternalCreateAsset` | 内部 token | — |
| `GET` | `/v1/internal/storage/read` | routes_public.go:68 | `InternalStorageHandler.StorageRead` | 内部 token | — |
| `POST` | `/v1/internal/storage/write` | routes_public.go:69 | `InternalStorageHandler.StorageWrite` | 内部 token | — |
| `GET` | `/v1/internal/storage/list` | routes_public.go:70 | `InternalStorageHandler.StorageList` | 内部 token | — |
| `POST` | `/v1/internal/storage/delete` | routes_public.go:71 | `InternalStorageHandler.StorageDelete` | 内部 token | — |
| `GET` | `/v1/superagent/takeovers` | routes_superagent.go:454 | `SuperagentHandler.List` | 是 | — |
| `POST` | `/v1/superagent/takeovers` | routes_superagent.go:455 | `SuperagentHandler.Create` | 是 | — |
| `PUT` | `/v1/superagent/takeovers/{id}` | routes_superagent.go:456 | `SuperagentHandler.Update` | 是 | — |
| `DELETE` | `/v1/superagent/takeovers/{id}` | routes_superagent.go:457 | `SuperagentHandler.Delete` | 是 | — |
| `GET` | `/v1/superagent/settings` | routes_superagent.go:458 | `SuperagentHandler.GetSettings` | 是 | — |
| `PUT` | `/v1/superagent/settings` | routes_superagent.go:459 | `SuperagentHandler.PutSettings` | 是 | — |
| `GET` | `/v1/superagent/status` | routes_superagent.go:461 | `inline func` | 是 | chunked 透传（ForwardRequest） |
| `POST` | `/v1/superagent/presence` | routes_superagent.go:464 | `inline func` | 是 | chunked 透传（ForwardRequest） |
| `GET` | `/v1/superagent/segment/{session_id}` | routes_superagent.go:467 | `inline func` | 是 | chunked 透传（ForwardRequest） |
| `POST` | `/v1/superagent/interrupt` | routes_superagent.go:470 | `inline func` | 是 | chunked 透传（ForwardRequest） |
| `GET` | `/v1/tools` | routes_system.go:21 | `ToolHandler.ListTools` | 是 | — |
| `GET` | `/v1/system/health` | routes_system.go:23 | `SystemHandler.HealthScores` | 是·PermAdminRead | — |
| `GET` | `/v1/system/components` | routes_system.go:24 | `SystemHandler.ComponentsHealth` | 是 | — |
| `GET` | `/v1/system/browser-status` | routes_system.go:25 | `SystemHandler.BrowserStatus` | 是 | — |
| `GET` | `/v1/usage/budget` | routes_system.go:26 | `GetUsageBudget` | 是 | — |
| `GET` | `/v1/system/spans` | routes_system.go:27 | `SystemHandler.Spans` | 是·PermAdminRead | — |
| `GET` | `/v1/system/traces` | routes_system.go:28 | `SystemHandler.Traces` | 是·PermAdminRead | — |
| `GET` | `/v1/metrics` | routes_system.go:29 | `SystemHandler.Metrics` | 是·PermAdminRead | — |
| `POST` | `/v1/admin/log-level` | routes_system.go:30 | `SystemHandler.SetLogLevel` | 是·PermAdminWrite | — |
| `POST` | `/v1/billing/prices/sync` | routes_system.go:31 | `SystemHandler.PriceSync` | 是·PermAdminWrite | — |
| `GET` | `/v1/traces` | routes_system.go:34 | `TraceHandler.ListTraces` | 是 | — |
| `GET` | `/v1/traces/{trace_id}` | routes_system.go:35 | `TraceHandler.GetTrace` | 是 | — |
| `GET` | `/v1/traces/{trace_id}/graph` | routes_system.go:36 | `TraceHandler.GetTraceGraph` | 是 | — |
| `GET` | `/v1/subagent/runs` | routes_system.go:47 | `SubagentHandler.ListRuns` | 是 | — |
| `GET` | `/v1/subagent/runs/{run_id}` | routes_system.go:48 | `SubagentHandler.GetRun` | 是 | — |
| `GET` | `/v1/subagent/runs/{run_id}/events` | routes_system.go:49 | `SubagentHandler.GetRunEvents` | 是 | — |
| `POST` | `/v1/subagent/runs/{run_id}/cancel` | routes_system.go:50 | `SubagentHandler.CancelRun` | 是 | — |
| `POST` | `/v1/subagent/sessions/{session_id}/cancel` | routes_system.go:51 | `SubagentHandler.CancelSessionRuns` | 是 | — |
| `POST` | `/v1/subagent/runs/{run_id}/rerun` | routes_system.go:52 | `SubagentHandler.RerunRun` | 是 | — |
| `POST` | `/v1/subagent/runs/{run_id}/steer` | routes_system.go:53 | `SubagentHandler.SteerRun` | 是 | — |
| `POST` | `/v1/sessions/{session_id}/subagents` | routes_system.go:54 | `SubagentHandler.DispatchSubagent` | 是 | — |
| `GET` | `/v1/skills` | skill_handler.go:25 | `SkillHandler.proxy` | 是 | — |
| `GET` | `/v1/skills/` | skill_handler.go:26 | `SkillHandler.proxy` | 是 | — |
| `POST` | `/v1/skills/install` | skill_handler.go:27 | `SkillHandler.proxy` | 是 | — |
| `POST` | `/v1/skills/generate` | skill_handler.go:28 | `SkillHandler.proxy` | 是 | — |
| `DELETE` | `/v1/skills/{name}` | skill_handler.go:29 | `SkillHandler.proxyDelete` | 是 | — |
| `GET` | `/v1/skills/discover` | skill_handler.go:30 | `SkillHandler.proxy` | 是 | — |
| `PUT` | `/v1/skills/{name}` | skill_handler.go:31 | `SkillHandler.proxy` | 是 | — |
| `POST` | `/v1/skills/{name}/run` | skill_handler.go:32 | `SkillHandler.proxy` | 是 | — |
| `POST` | `/v1/skills/{name}/register` | skill_handler.go:33 | `SkillHandler.register` | 是 | — |
| `POST` | `/v1/skills/{name}/upgrade` | skill_handler.go:34 | `SkillHandler.upgrade` | 是 | — |
| `PATCH` | `/v1/skills/{name}/meta` | skill_handler.go:35 | `SkillHandler.patchMeta` | 是 | — |
| `POST` | `/v1/uploads` | uploads.go:577 | `UploadHandler.Init` | 是 | 请求体流式上传 |
| `PUT` | `/v1/uploads/{id}/chunks/{index}` | uploads.go:578 | `UploadHandler.PutChunk` | 是 | 请求体流式上传 |
| `GET` | `/v1/uploads/{id}` | uploads.go:579 | `UploadHandler.GetProgress` | 是 | — |
| `POST` | `/v1/uploads/{id}/complete` | uploads.go:580 | `UploadHandler.Complete` | 是 | — |
| `(ANY)` | `/` | web_static.go:127 | `spaHandler` | 否（SPA 静态兜底） | — |
| `GET` | `/v1/zcode-plugins` | zcode_plugins_handler.go:21 | `ZcodePluginsHandler.List` | 是 | — |
| `GET` | `/v1/commands` | zcode_plugins_handler.go:22 | `ZcodePluginsHandler.ListCommands` | 是 | — |

### 1.2 adminMux 子路由（68 条，只在 §1.1 那些 `/v1/admin/*` 外挂命中后可寻址）

机制：`registerAdminRoutes` 先 `adminMux := http.NewServeMux()`，再 `adminHandler.RegisterRoutes(adminMux)`（`routes_admin.go:26-27`），然后用 `adminStrip := http.StripPrefix("/v1/admin", adminMux)` 把**每一个**子路径单独挂到根 mux（`routes_admin.go:29-145`）。所以：子路由本身不是独立入口，外挂缺失即不可寻址（见 §5 死路由）。

| method | 子路径（adminMux 内） | 证据 | handler 函数 | 鉴权（子 mux 无 authMW，由外挂层负责） | 流式 |
| --- | --- | --- | --- | --- | --- |
| `GET` | `/metrics` | admin.go:46 | `AdminHandler.Metrics` | 否 | — |
| `GET` | `/audit-logs` | admin.go:47 | `AdminHandler.ListAuditLogs` | 否 | — |
| `GET` | `/audit-logs/export.csv` | admin.go:48 | `AdminHandler.ExportAuditLogs` | 否 | chunked CSV |
| `GET` | `/users` | admin.go:49 | `AdminHandler.ListUsers` | 否 | — |
| `POST` | `/users` | admin.go:50 | `AdminHandler.CreateUser` | 否 | — |
| `GET` | `/users/{id}` | admin.go:51 | `AdminHandler.GetUser` | 否 | — |
| `PUT` | `/users/{id}` | admin.go:52 | `AdminHandler.UpdateUser` | 否 | — |
| `DELETE` | `/users/{id}` | admin.go:53 | `AdminHandler.DeleteUser` | 否 | — |
| `POST` | `/users/{id}/password/reset` | admin.go:54 | `AdminHandler.ResetUserPassword` | 否 | — |
| `POST` | `/users/{id}/invite` | admin.go:55 | `AdminHandler.CreateUserInvite` | 否 | — |
| `POST` | `/users/{id}/disable` | admin.go:56 | `inline func` | 否 | — |
| `POST` | `/users/{id}/enable` | admin.go:59 | `inline func` | 否 | — |
| `POST` | `/users/{id}/force-logout` | admin.go:62 | `AdminHandler.ForceLogout` | 否 | — |
| `GET` | `/system` | admin.go:63 | `AdminHandler.SystemInfo` | 否 | — |
| `GET` | `/personas` | admin.go:65 | `PersonaHandler.ListAdmin` | 否 | — |
| `POST` | `/personas` | admin.go:66 | `PersonaHandler.Create` | 否 | — |
| `PUT` | `/personas/{id}` | admin.go:67 | `PersonaHandler.Update` | 否 | — |
| `DELETE` | `/personas/{id}` | admin.go:68 | `PersonaHandler.Delete` | 否 | — |
| `POST` | `/personas/{id}/default` | admin.go:69 | `PersonaHandler.SetDefault` | 否 | — |
| `GET` | `/diagnostics` | admin.go:70 | `AdminHandler.GetDiagnostics` | 否 | — |
| `GET` | `/diagnostics/summary` | admin.go:71 | `AdminHandler.GetDiagnosticsSummary` | 否 | — |
| `GET` | `/diagnostics/extensions` | admin.go:72 | `AdminHandler.GetExtensionsDiagnostic` | 否 | — |
| `GET` | `/onboarding/funnel` | admin.go:73 | `AdminHandler.GetOnboardingFunnel` | 否 | — |
| `POST` | `/maintenance` | admin.go:74 | `AdminHandler.TriggerMaintenance` | 否 | — |
| `GET` | `/storage` | admin.go:75 | `AdminHandler.GetStorage` | 否 | — |
| `PUT` | `/storage` | admin.go:76 | `AdminHandler.UpdateStorage` | 否 | — |
| `POST` | `/storage/test` | admin.go:77 | `AdminHandler.TestStorage` | 否 | — |
| `GET` | `/redis` | admin.go:78 | `AdminHandler.GetRedis` | 否 | — |
| `PUT` | `/redis` | admin.go:79 | `AdminHandler.UpdateRedis` | 否 | — |
| `POST` | `/redis/test` | admin.go:80 | `AdminHandler.TestRedis` | 否 | — |
| `GET` | `/queue` | admin.go:82 | `AdminHandler.GetQueueStats` | 否 | — |
| `POST` | `/queue/flush` | admin.go:83 | `AdminHandler.FlushQueue` | 否 | — |
| `POST` | `/queue/pause` | admin.go:84 | `AdminHandler.PauseQueue` | 否 | — |
| `GET` | `/cache/stats` | admin.go:86 | `AdminHandler.GetCacheStats` | 否 | — |
| `GET` | `/performance` | admin.go:88 | `AdminHandler.GetPerformance` | 否 | — |
| `GET` | `/monitor/overview` | admin.go:89 | `AdminHandler.GetMonitorOverview` | 否 | — |
| `GET` | `/engines` | admin.go:90 | `AdminHandler.ListEngines` | 否 | — |
| `GET` | `/mail` | admin.go:91 | `AdminHandler.GetMailConfig` | 否 | — |
| `PUT` | `/mail` | admin.go:92 | `AdminHandler.SaveMailConfig` | 否 | — |
| `POST` | `/mail/test` | admin.go:93 | `AdminHandler.TestMail` | 否 | — |
| `GET` | `/export` | admin.go:94 | `AdminHandler.ExportTenantData` | 否 | chunked CSV |
| `GET` | `/monitor/history` | admin.go:95 | `AdminHandler.GetMonitorHistory` | 否 | — |
| `GET` | `/retention` | admin.go:97 | `AdminHandler.GetRetentionInfo` | 否 | — |
| `POST` | `/retention/run` | admin.go:98 | `AdminHandler.RunRetentionNow` | 否 | — |
| `GET` | `/gateway/breakers` | admin.go:100 | `AdminHandler.GetGatewayBreakers` | 否 | — |
| `POST` | `/gateway/reset-breaker` | admin.go:101 | `AdminHandler.ResetGatewayBreaker` | 否 | — |
| `GET` | `/api-keys` | admin.go:103 | `AdminHandler.ListApiKeys` | 否 | — |
| `POST` | `/api-keys` | admin.go:105 | `AdminHandler.AddApiKey` | 否 | — |
| `PUT` | `/api-keys/{id}` | admin.go:106 | `AdminHandler.UpdateApiKey` | 否 | — |
| `DELETE` | `/api-keys/{id}` | admin.go:107 | `AdminHandler.DeleteApiKey` | 否 | — |
| `PUT` | `/settings` | admin.go:109 | `AdminHandler.SaveSettings` | 否 | — |
| `GET` | `/settings` | admin.go:110 | `AdminHandler.GetSettings` | 否 | — |
| `GET` | `/service` | admin.go:112 | `AdminHandler.GetServiceInfo` | 否 | — |
| `PUT` | `/service` | admin.go:113 | `AdminHandler.SaveServiceInfo` | 否 | — |
| `GET` | `/knowledge` | admin.go:115 | `AdminHandler.GetKnowledgeInfo` | 否 | — |
| `PUT` | `/knowledge` | admin.go:116 | `AdminHandler.SaveKnowledgeInfo` | 否 | — |
| `POST` | `/knowledge/test` | admin.go:117 | `AdminHandler.TestKnowledgeService` | 否 | — |
| `GET` | `/database/configs` | admin_ops.go:18 | `AdminHandler.DatabaseConfigs` | 否 | — |
| `GET` | `/database/status` | admin_ops.go:19 | `AdminHandler.DatabaseStatus` | 否 | — |
| `POST` | `/database/query` | admin_ops.go:20 | `AdminHandler.DatabaseQuery` | 否 | — |
| `POST` | `/database/optimize/{action}` | admin_ops.go:21 | `AdminHandler.DatabaseOptimize` | 否 | — |
| `GET` | `/redis/slow-log` | admin_ops.go:23 | `AdminHandler.RedisSlowLog` | 否 | — |
| `POST` | `/redis/flush-all` | admin_ops.go:24 | `AdminHandler.RedisFlushAll` | 否 | — |
| `GET` | `/models` | admin_ops.go:26 | `AdminHandler.ListModels` | 否 | — |
| `POST` | `/models` | admin_ops.go:27 | `AdminHandler.CreateModel` | 否 | — |
| `PUT` | `/models/batch` | admin_ops.go:28 | `AdminHandler.BatchUpdateModels` | 否 | — |
| `PUT` | `/models/{id}` | admin_ops.go:29 | `AdminHandler.UpdateModel` | 否 | — |
| `DELETE` | `/models/{id}` | admin_ops.go:30 | `AdminHandler.DeleteModel` | 否 | — |

---

## 2. 中间件链（按 `gateway_router.go` 实际装配顺序）

### 2.1 全局链（`publicMW`，`gateway_router.go:209-221`）

`middlewareChain`（`gateway_router.go:51-56`）从数组尾部向前包，所以数组首项是最外层。**执行顺序**（外层 → 内层）：

| # | 中间件 | 证据 | 作用 | 对进程内桥的影响 |
| --- | --- | --- | --- | --- |
| 1 | `RecoverMiddleware` | `middleware.go:321` | panic → 500 JSON；`http.ErrAbortHandler` 透传 | handler panic 变成普通 500 响应，不会炸穿 Wails 调用方 |
| 2 | `TracingMiddleware` | `middleware.go:297` | 开 `monitor` span，`traceID` 写入 ctx | 无网络依赖，纯内存；`monitor.Init()` 必须先调用 |
| 3 | `LoggingMiddleware` | `middleware.go:254` | 请求日志 + 非 GET 且 <500 写审计；用 `responseWriter` 包装并保留 `Flusher`/`Hijack`/`Unwrap` | 审计走 `auditLogCh`（满则丢弃），需要 `StartAuditLogWorker` 才落库 |
| 4 | `SecurityHeadersMiddleware` | `middleware.go:362` | CSP / X-Frame-Options / HSTS 等响应头 | 安全头会出现在 `Resp.Headers`，前端通常不消费；CSP 若含 `connect-src` 与 Wails 语义无关 |
| 5 | `CORSMiddleware()` | `middleware.go:336` | 按 `SetCORSAllowOrigin(cfg.CORSOrigins)` 放行来源；`OPTIONS` 直接 204 | 桥内请求不带 `Origin` → 直接放行 |
| 6 | `MonitoringMiddleware` | `middleware.go:603` | 请求计数 / 时延直方图 / 分档命中；包装 `monitorStatusWriter` 保留 `Flush`/`Hijack` | 会把桥内调用计入监控（本地模式指标会“看起来有流量”，符合预期） |
| 7 | `requestIDHeader` | `gateway_router.go:58` | 生成 `X-Request-ID` 并回写响应头 | 桥可把该 id 透给前端便于关联日志 |
| 8 | `realIPHeader(cfg.TrustedProxyCIDRs)` | `gateway_router.go:94` | 仅当对端 IP 落在受信 CIDR 才采信 `X-Forwarded-For` / `X-Real-IP` | `httptest` 默认 `RemoteAddr=192.0.2.1:1234`，不在受信段 → 不采信，日志 IP 固定 |
| 9 | `SanitizeResponseMiddleware` | `sanitize_response.go:49` | 仅对 `/v1/admin/`、`/admin/`、`/v1/auth/register`、`/v1/auth/login` 生效：整包缓冲后把敏感字段（`password`/`secret`/`key`/`dsn`/`api_key`…）打码为 `********`；`Accept: text/event-stream` 时跳过 | 这些路径响应被整包缓冲；桥侧同路径再缓冲一次，语义不变、内存翻倍 |

> `mux` 本身是第 10 层（最内层），430 条路由全部挂在它上面。

### 2.2 路由级链（每条注册处自带的包装，外层 → 内层）

| 层 | 中间件 | 证据 | 作用 | 对进程内桥的影响 |
| --- | --- | --- | --- | --- |
| a | `authMW = AuthMiddleware(authenticator)` | `middleware.go:382` | cookie `chiron_token` → `Authorization: Bearer` → 前缀 `apiKeyPrefix` 走 API Key → `X-API-Key`；API Key 查 `db.GlobalDBManager` + `sessionEpoch` 撤销判定；JWT 走 `ValidateToken` + `evaluateSessionRevocation`；成功写 claims + tenant ctx | **桥必须注入真实 JWT 或 API Key**，代码里没有「可信 loopback 头直通」分支；`X-User-Id`/`X-Tenant-Id` 只由 `PythonClient.ForwardRequest` 出站时加，入站不认 |
| b | `rlMW` | `gateway_router.go:163-204` | 三态：Redis 分布式令牌桶（`NewDistributedRateLimiter`）／`RateLimitFailClose` 时仅放行 GET/HEAD／无 Redis 时本地按 IP 计数 | 桥内所有请求 `RemoteAddr` 相同 → 本地限流会按同一“IP”累计；批量 RPC 可能撞 429，P4 需评估是否在本地模式放宽 `RateLimitRPM` |
| c | `sanitizeMW = SanitizeMiddleware` | `security.go:119` | 只处理 `POST` + `application/json`：`MaxBytesReader` 1MB、prompt-injection 正则命中即 400、`content` 字段 htmlEscape 后包 `<user_input>` | 装于 `/submit`、`/v1/agent/submit`、`/v1/agents/dispatch`、部分 `/v1/skills/*`；桥传 body 时注意会被改写/可能被 400 |
| d | 权限层 `RequirePermission(Perm*)` / `RequirePlatformOwner(Perm*)` | `middleware.go:495` / `:508` | 检查 claims 权限位；platform owner 额外判定 | 无（纯 claims 检查） |
| e | `kbRateMW` | `gateway_router.go:301-302`（`NewTenantRateLimiter(kbRateRedis, 50, 100)`） | 知识库租户级限流（50/100） | 仅 `/v1/kb*`；桥内调用同样计入 |
| f | `userConcurrencyMW(userSem, …)` | `routes_proxy.go:248` / `:250` | 用户并发信号量（`NewUserSemaphorePool`） | 仅 `/v1/chat/submit`、`/v1/quick-execute`；桥同步调用会占用并发额度 |
| g | `metricsAuthMW` | `gateway_router.go:29-40` | `cfg.MetricsToken` 命中 `Authorization: Bearer <token>` 直接放行，否则退化为 `authMW` + `PermAdminRead` | 仅 `/metrics` |
| h | `internalTokenMW` | `routes_public.go:33-71` 等 | 校验 `X-Internal-Token`（引擎/设备侧调用） | 25 条 `/v1/internal/*`、`/v1/device-webdav/`、`/v1/device-browser/`；本地桥**不能**替代引擎出站调用 |

---

## 3. 流式端点（32 条）

### 3.1 必须走 Wails `Events.Emit`，不能走进程内桥（4 SSE + 1 WebSocket）

| method | path | 证据 | 实现 | 为什么桥会坏 |
| --- | --- | --- | --- | --- |
| `GET` | `/events` | `routes_agent.go:201` → `SSEHandler` | `events.go:143` → `handleSSE`（`events.go:19-141`） | `handleSSE` 要求 `http.Flusher`，再 `http.NewResponseController(w).SetWriteDeadline/Flush`，并在 `for { select { ... <-r.Context().Done() } }` 里常驻。`httptest.ResponseRecorder` 实现了 `Flush`（只是置位 `Flushed`），请求 context 永不到期 → 桥调用会**死循环并无限撑大 body** |
| `GET` | `/v1/events` | `routes_agent.go:202` | 同上（同一 `sseHandler` 实例） | 同上 |
| `GET` | `/v1/agent/interactions/stream` | `routes_agent.go:62` | `UserSSEHandler`（`events.go:186-199`）→ 同一个 `handleSSE` | 同上 |
| `POST` | `/v1/chat/completions` | `openai_compat.go:347` | 仅 `body.stream=true` 时 `proxyOpenAIStream`（`openai_compat.go:198-266`），`Content-Type: text/event-stream` + `rc.Flush()` | 流式分支逐步 flush，桥里整段缓冲，前端永远等不到增量；非 stream 分支可走桥 |
| `GET` | `/ws/device-fs` | `routes_agent.go:203` | `DeviceFSHandler`（`device_fs.go:538-572`，`websocket.Upgrader.Upgrade`） | 需要 `http.Hijacker`；`httptest.ResponseRecorder` 不支持 → upgrade 失败 |

`04-gateway.md` §4c 的结论与此一致：SSE 走 `Events.Emit`，事件名沿用现有 SSE 事件名（`broadcast.FormatSSE` 的 `event:` 字段，见 `events.go:72`）。

### 3.2 不能走「整包缓冲」路径的 27 条 chunked 端点

这些不返回 SSE，但响应体大小不定或必须边读边写。`httptest.ResponseRecorder` 会把整包收进 `bytes.Buffer`，桥必须为它们提供 stream 模式（返回 `io.Reader` / 分片事件），否则 50MB 上传下载会多一次全量拷贝，CSV 导出会失去流式收益。

| 类别 | 条数 | 端点 |
| --- | --- | --- |
| `ForwardRequest` 无缓冲透传（`python_client.go:574-625`：`io.Copy(w, resp.Body)`） | 16 | `GET /v1/admin/kb`、`GET /v1/admin/api-keys`、`POST /v1/admin/api-keys`、`PUT /v1/admin/api-keys/{id}`、`PUT /v1/admin/api-keys/{id}/weight`、`DELETE /v1/admin/api-keys/{id}`、`GET /v1/agent/output-controls`、`POST /v1/agent/refine`、`POST /v1/audio/transcribe`、`GET /v1/audio/availability`、`POST /v1/kb/{id}/documents`、`POST /v1/desktop/infer`、`GET /v1/superagent/status`、`POST /v1/superagent/presence`、`GET /v1/superagent/segment/{session_id}`、`POST /v1/superagent/interrupt` |
| 二进制文件直出 | 3 | `GET /v1/media/{id}/download`、`GET /media/s/{assetID}`、`GET /v1/session-map/projects/{id}/file/raw` |
| 请求体流式上传（multipart / 分片） | 3 | `POST /v1/media/upload`（`media_upload.go:31`，50MB 上限）、`POST /v1/uploads`、`PUT /v1/uploads/{id}/chunks/{index}` |
| CSV 导出（边写边 flush） | 3 | `GET /v1/billing/usage/export.csv`（`billing_usage_export.go:122`）、`GET /v1/admin/export`（`admin_export.go:305`）、`GET /v1/admin/audit-logs/export.csv`（`admin_audit.go:242`） |
| WebDAV 双向 | 1 | `(ANY) /v1/device-webdav/`（`device_webdav.go`，自带 `Flush` 包装） |
| 设备浏览器透传 | 1 | `POST /v1/device-browser/`（`device_browser.go`） |

> 注：`GET /v1/subagent/runs/{run_id}/events` 名字像流，实际是一次性 JSON（`subagent_handler.go` 里 `OK(w, {"events":…,"source":"redis|db"})`），可正常走桥。

---

## 4. handler 树构建入口

### 4.1 签名与调用方式

```go
// internal/api/gateway_router.go:138
func NewGatewayRouter(
	lifecycleCtx context.Context,      // 生命周期：订阅者/后台 goroutine 都挂在它上面
	cfg          *config.Config,
	pythonClient *engine.PythonClient, // 允许 nil（少注册 9 条路由，见 §4.5）
	eventHub     *broadcast.Hub,       // 允许 nil（只影响监控统计与 IM 块）
	sessionMgr   *session.Manager,
	fileStore    *storage.AtomicStore,
	atomicRedis  *db.AtomicRedis,      // 允许 nil（限流降级、无 traceHandler、无 deviceFS 路由）
) http.Handler
```

返回值是 `publicMW(mux)`（`gateway_router.go:422`），**已经包好 §2.1 的 9 层全局中间件**。P4 桥应当直接把它当 `http.Handler` 用，不要再套中间件：

```go
// internal/shell/bridge/http.go（P4 计划中的形态）
h := api.NewGatewayRouter(lifecycleCtx, cfg, pythonClient, eventHub, sessionMgr, atomicStore, atomicRedis)
b := &HTTPBridge{h: h}

// Do 内部
rec := httptest.NewRecorder()
req := httptest.NewRequest(method, "http://local"+path, bytes.NewReader(body)) // URL 必须是完整形式，否则 NewRequest panic
b.h.ServeHTTP(rec, req)
```

硬约束：

1. **只构建一次**。`http.ServeMux.Handle` 对重复 pattern 会 panic（Go ≥1.22），local / remote 两态必须共享同一个实例，不能各自建树。
2. 构建即启动后台循环（§4.4），每次 RPC 重建会叠加 goroutine。
3. 现有调用点只有一个：`cmd/chiron/main.go:232`（`router = api.NewGatewayRouter(...)`），P4 把它替换成「交给桥 + 按模式决定是否 `ListenAndServe`」。

### 4.2 显式参数依赖

| 参数 | 用途 | 传 nil 的后果 |
| --- | --- | --- |
| `lifecycleCtx` | 订阅者、IM runtime、deviceFS 路由、settings 订阅的取消源 | 后台循环泄漏 |
| `cfg *config.Config` | `CORSOrigins`、`MetricsToken`、`TrustedProxyCIDRs`、`ProjectsRoot`、`StorageRoot`、`JWTSecret/JWTExpiration`、`AppSecret`、`AgentMaxConcurrency(PerUser)`、`RateLimitRPM/Global/FailClose`、`EmailBloom*`、`LocalBootstrap`、`WebRoot`、`DataDir` | `cfg == nil` 会在 `cfg.CORSOrigins`（:149）直接 panic |
| `pythonClient *engine.PythonClient` | 代理 44 条 `/v1/kb|chat|memory|...` 路由、checkpoint、skill、market、audio、desktop、superagent、jobs | nil：代理类路由仍注册但返 500；`routes_agent.go:45` 的 9 条（output-controls/refine/interactions×3/stream/jobs×3）**不注册** |
| `eventHub *broadcast.Hub` | SSE 两个入口、IM runtime、多路 relay | nil：`monitor.RegisterExtraStats` 被跳过；SSE handler 仍注册，订阅 nil hub 会 panic |
| `sessionMgr *session.Manager` | submit/SSE/会话归属校验/conversation/share | nil：多处 `sessionMgr != nil` 判空降级，会话归属校验被跳过 |
| `fileStore *storage.AtomicStore` | media 下载/上传、`/v1/internal/storage/*`、admin 存储 | nil：媒体与内部存储路由 500/panic |
| `atomicRedis *db.AtomicRedis` | 分布式限流、traceHandler、deviceFS 路由、settings 订阅、共享信号量 | nil：走本地限流或 fail-close；`/v1/traces*` 3 条不注册；`StartDeviceFSRouting` 不启动 |

### 4.3 进程级单例依赖（构建前必须先就绪，`NewGatewayRouter` 只读不建）

| 依赖 | 谁在用 | 证据 |
| --- | --- | --- |
| `db.Pool` / `db.GlobalDBManager` | `AuthMiddleware` 的 API Key 查询、admin 全部 handler、settings.Store、im.Store | `middleware.go:414`、`gateway_router.go:278-280`、`:402` |
| `db.Redis` | JWT 黑名单、审计 sink、subagent events、plan store、settings 广播 | `middleware.go:133-141`、`gateway_router.go:259` |
| `monitor` 初始化 | `MonitoringMiddleware`、`RegisterExtraStats` | `gateway_router.go:152`、`middleware.go:605-613` |
| `auth.InitJWTAuth()` | `auth.NewAuthenticator(cfg.JWTSecret, cfg.JWTExpiration)` | `gateway_router.go:233` |
| `api.StartAuditLogWorker(lifecycleCtx)` | `LoggingMiddleware` 的审计通道 | `middleware.go:40`，`cmd/chiron/main.go:144` |
| 多个 relay/subscriber | `StartSubagentEventsRelay` / `StartJobEventsRelay` / `StartInteractionEventsRelay` / `StartSessionMapFlusher` / `StartCheckpointGcScheduler` 等 | `cmd/chiron/main.go:211-224` |
| `api.HydrateProviderKeysets` | LLM provider keyset（引擎侧读取） | `cmd/chiron/main.go:132` |

`settings.Store` 由 `NewGatewayRouter` 自己造（`settings.New(db.Pool, cfg.AppSecret)`，`gateway_router.go:277-280`），外部不用传；但 `db.Pool == nil` 时它保持 nil，进而影响 `applyStorageFromSettings`、`StartSettingsSubscriber`、market service、admin 设置页。

### 4.4 构建期副作用（构建 = 顺带启动一堆东西）

| 副作用 | 证据 |
| --- | --- |
| `SetCORSAllowOrigin(cfg.CORSOrigins)` | `gateway_router.go:149` |
| `monitor.RegisterExtraStats(...)`（读 `eventHub.Stats()`） | `:151-161` |
| `SetProjectIsolationRoot(projectsRoot)` | `:223-230` |
| `serviceModeEnabled.Store(cfg.IsTeamMode())` | `:232` |
| `go emailBloom.Warmup` + `StartUserEmailBloomSubscriber` | `:237-242` |
| `StartDeviceFSRouting(lifecycleCtx, atomicRedis)`（Redis 非 nil 时） | `:246-248` |
| `StartSettingsSubscriber(...)` | `:283` |
| `SetShadowPythonClient(pythonClient)` | `:287` |
| `im.NewStore` + `im.NewRuntime(...).Start(lifecycleCtx)` + 退出 `StopAll` | `:401-420` |

### 4.5 条件注册矩阵（依赖不同 → 路由集合不同）

| 条件 | 证据 | 受影响路由 | 条数 |
| --- | --- | --- | --- |
| `pythonClient != nil` | `routes_agent.go:45-69` | `/v1/agent/output-controls`、`/v1/agent/refine`、`/v1/agent/sessions/{session_id}/interactions`、`/v1/agent/interactions/{interaction_id}/resolve`、`/v1/agent/interactions`、`/v1/agent/interactions/stream`、`/v1/jobs`、`/v1/jobs/{job_id}`、`/v1/jobs/{job_id}/kill` | 9 |
| `atomicRedis != nil` → `traceHandler != nil` | `gateway_router.go:292-295` + `routes_system.go:33-37` | `/v1/traces`、`/v1/traces/{trace_id}`、`/v1/traces/{trace_id}/graph` | 3 |
| `db.Pool != nil && eventHub != nil` | `gateway_router.go:401-420` | IM 全部：`/v1/im/*`（13）+ `/v1/im/connections/{id}/profile`（2） | 15 |
| `authHandler.cfg.LocalBootstrap` | `routes_auth.go:16-18` | `POST /v1/auth/session`（本地引导会话） | 1 |
| `planHandler != nil` | `routes_conversation.go:30-35` | `/v1/conversations/{id}/plan`（GET/POST）、`…/plan/{plan_id}/decide`、`…/plan/epoch` | 4 |
| `cfg != nil` → `mountSPA` | `gateway_router.go:393-399` | `(ANY) /` 兜底 | 1 |
| 循环/动态拼装 | `routes_proxy.go:82-163` 的 `newProxy(...)` 工厂 + `pathFn/pathParam/pathParamSuffix/pathParamNamed`；`routes_admin.go:27` 的 `adminStrip` 子 mux；`routes_system.go:39` 内部再调 `registerSubagentRoutes` | `newProxy` 工厂生成 36 条（`routes_proxy.go` 共 44 条，其余 8 条是内联闭包/专用 handler）；`adminStrip` 外挂 65 条（`routes_admin.go` 共 87 条 = 65 条 adminStrip + 22 条直连 handler，另含 1 条死外挂）；subagent 8 条 | — |

> 没有真正的运行期循环注册（无 `for _, r := range routes`），但 `newProxy` 工厂 + 路径构造器是「参数化动态拼装」：路径前缀与 query 转发由闭包参数决定，改一条要改工厂调用点。

### 4.6 P4 落地要点（踩坑清单）

1. **SSE 不能走桥**：recorder 的 `Flush` 不阻塞，`handleSSE` 的 `for/select` 没有退出条件 → 死循环 + 内存暴涨。走 `Events.Emit`。
2. **WebSocket 不能走桥**：`websocket.Upgrader` 需要 `Hijacker`，recorder 不支持。
3. `http.NewResponseController(w).SetWriteDeadline` 在 recorder 上返回 `ErrNotSupported`，`handleSSE`/`proxyOpenAIStream` 只是 `slog.Warn` 降级，不会报错 —— 容易误判“能跑”。
4. **路由 404 语义**：根 mux 有 `(ANY) /` 兜底（`web_static.go:127`），未命中路径返回 SPA `index.html`（200），不是 404；而 `GET /v1/models` 上发 POST 也会落到 `/` 兜底而不是 405。桥若要区分「API 不存在」，需在桥侧按前缀白名单判定。
5. **鉴权**：`AuthMiddleware` 认 `chiron_token` cookie / `Authorization: Bearer` / `X-API-Key`，**不认** `X-User-Id`、`X-Tenant-Id`（这两个只在 `ForwardRequest` 出站时加）。`04-gateway.md` §4d 说「注入 loopback 身份头」与现状不符：P4 要么注入真实 JWT/API Key，要么在本地模式用 `POST /v1/auth/session`（需 `LocalBootstrap`）换真 token，否则 392 条鉴权路由全 401。
6. **限流**：桥内所有请求 `RemoteAddr` 相同，本地限流器（`NewRateLimiter`）会按同一个 IP 累计 → 批量 RPC 易 429。本地模式建议 `RateLimitRPM` 调高或直接注入 `atomicRedis`。
7. **构建一次**：见 §4.1。

---

## 5. 附注：死路由与陷阱（穷举过程中的实证）

| 现象 | 证据 | 说明 |
| --- | --- | --- |
| 恒 404 的外挂 | `routes_admin.go:52` `GET /v1/admin/usage/catalog` | 挂到 `adminStrip`，但 `adminMux` 内没有 `GET /usage/catalog`（`admin.go` 无此注册）→ 永远 404。真实用量端点是 `GET /v1/billing/usage` 与 `GET /v1/usage/budget` |
| 不可寻址的子路由 | `admin.go:103,105,106,107`（`/api-keys` 4 条） | 从没有对应的 `/v1/admin/api-keys*` 外挂；该前缀被 `routes_admin.go:116-120` 直连 `adminHandler.*LLMKey*` 取代（后者走 `ForwardRequest`） |
| 子树兜底 | `skill_handler.go:26` `GET /v1/skills/` | 尾斜杠模式会吃掉所有未命中的 `/v1/skills/...`，转发给 `SkillHandler.proxy` |
| 前缀挂载（不限方法） | `routes_public.go:34` `/v1/device-webdav/`、`web_static.go:127` `/` | 表里记为 `(ANY)` |
| 双写法重复入口 | `routes_agent.go:190-191`、`:197-198`、`:201-202`；`routes_public.go:23-24` | `/submit`≡`/v1/agent/submit`、`/cancel`≡`/v1/agent/cancel`、`/events`≡`/v1/events`、`/search`≡`/v1/search` —— 桥侧同一份逻辑要走同一路径，避免两套缓存 |
| 未使用形参 | `routes_public.go:15` `publicMW` | 传入但函数体内未使用（残留），别以为 public 路由有独立中间件链 |
| `POST /v1/kb/{id}/documents` 不是 `newProxy` | `routes_proxy.go:192-199` | 内联闭包直接 `ForwardRequest`（因为要流式上传） |
| `/metrics` 双入口 | `routes_public.go:29`（`metricsAuthMW`）与 `routes_system.go:29` `GET /v1/metrics`（`PermAdminRead`） | 前者 Prometheus 抓取、后者前端面板 |

---

### 附：本清单的自检口径

- 430 条 = 所有 `mux.Handle` / `mux.HandleFunc` / `r.HandleFunc` 注册点（`internal/api/*.go`，含 `web_static.go` 的 SPA 兜底）减去 68 条 adminMux 子路由。
- 每条都带 `文件:行`；行号由注册点模式串在文件内的偏移换算得出（`mux.Handle(` 与路径分行书写时取 `mux.Handle(` 所在行，如 `deps_admin.go:499`）。
- 想复核：`grep -n 'mux.Handle' internal/api/*.go`（430 条）+ `grep -n 'r.HandleFunc' internal/api/admin.go internal/api/admin_ops.go`（68 条）。
