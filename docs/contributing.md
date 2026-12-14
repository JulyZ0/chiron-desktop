> 面向提交代码的人。改后跑 `go run ./cmd/chiron-check doclinks`。

# 贡献指南

## 1. 动手前

- 读 [architecture.md](architecture.md) 的**包依赖方向**——违反它会直接 `go build` 失败，不要先写再调 import。
- 依赖政策：**标准库优先**。新增第三方 Go 库要单独说明理由，并写进 [roadmap.md](roadmap.md)。
- 只交付 Windows 壳；非 Windows 走降级分支，不要为"跨平台好看"加抽象。

## 2. 分支与提交

| 分支 | 用途 |
|---|---|
| `main` | 发布线，始终可构建 |
| `feat/*` / `fix/*` | 从 `main` 切出，一个分支只做一件事 |

提交信息用 conventional commits、正文中文，说明**为什么**而不只是**做了什么**；破坏性变更写 `!` 并在正文加 `BREAKING CHANGE:` 段：

```
fix(api): 代理失败不再报 500

依赖连不上（连接被拒/超时）属于"运行时未配置"，不是服务器故障。
原来统一 500，前端只能显示"服务器错误"，运维会去查网关本身。
改成 503 + engine_unreachable / engine_not_configured。
```

## 3. 提交前必跑

命令清单见 [development.md](development.md) §4（与 CI 同一套，见 [ci.md](ci.md)）；本地绿了 CI 才会绿。

## 4. 代码约定

| 约定 | 要求 |
|---|---|
| 注释 | 写"为什么"不写"是什么"；踩过的坑留证据（错误文本、实测数字） |
| 错误处理 | 返回可判断的错误，不要吞；用户可见错误要**点名缺什么**（"缺 pg_isready.exe"而不是"启动失败"） |
| 静默降级 | 禁止；降级必须打日志并对外暴露（例如 `localStackPath=launcher`） |
| 虚假数据 | 禁止；没有的值就不填（`BudgetAxis` 留空、`saved_tokens` 不发），不要编 0 |
| 测试 | 有分支就有用例；**非 Go 代码的契约也要测**（如打包脚本行为由文本断言钉住） |
| 依赖 | 新增 Go 库需批准；不要为一个函数引整个框架 |

## 5. 文档约定

边界：roadmap 不写施工日志、architecture 不写"将来会…"、development 写本地怎么跑、configuration 默认值以代码为准、troubleshooting 写现象 → 原因 → 处理、release 写发布步骤与产物、ci 写流水线与本地命令。索引见根目录 [README.md](../README.md)。

相对链接与 `path:line` 引用由 `go run ./cmd/chiron-check doclinks` 校验：链接目标必须存在，行号不能越界。

## 6. 已知坑（别再踩一遍）

1. **写文件别用 PowerShell 内联中文**（代码页会产出"合法 UTF-8 的乱码"），BOM 只允许 `.ps1` / `.nsi`，`gofmt -l internal cmd` 在 Windows 上是 CRLF 假红灯——三者都见 [troubleshooting.md](troubleshooting.md) §6，`utf-8-sig` 双 BOM 陷阱也记在那里。
2. **别拿恒红的检查当"不许改"的理由**：曾有检查长期报红，于是有人以为对应策略表不能删——那检查读的符号早就不存在。**永久红的检查比没有检查更糟**，它会掩盖真正的漂移；检查本身坏了先修检查。
3. **启动期行为有两套路径**：`gatewayboot.Build`（桌面端）与 `cmd/chiron/main.go`（独立网关），改的时候两处都要看（实测踩过两次）。

## 7. 提交 PR

- 说明动机、影响面、验证方式（贴关键命令输出）
- 行为变更附"怎么回滚"
- 动到 UI/接口契约的，说明前端是否需要同步
