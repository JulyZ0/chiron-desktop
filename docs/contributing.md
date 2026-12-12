> 面向提交代码的人（包括未来的自己）。
> 修改后请跑 `python scripts/check_doc_links.py`。

# 贡献指南

## 1. 动手前

- 读 [architecture.md](architecture.md) 的**包依赖方向**——违反它会直接 `go build` 失败，
  不要靠"先写再调 import"试出来。
- 依赖政策：**标准库优先**。新增第三方 Go 库需要单独说明理由，并写进
  [roadmap.md](roadmap.md) 的优化路线。
- 这个项目只交付 Windows 壳。非 Windows 走降级分支，不要为了"跨平台好看"加抽象。

## 2. 分支与提交

| 分支 | 用途 |
|---|---|
| `main` | 发布线 |
| `faster` | 开发线 |

提交信息用 conventional commits，正文中文，说明**为什么**而不只是**做了什么**：

```
fix(api): 代理失败不再报 500

依赖连不上（连接被拒/超时）属于"运行时未配置"，不是服务器故障。
原来统一 500，前端只能显示"服务器错误"，运维会去查网关本身。
改成 503 + engine_unreachable / engine_not_configured。
```

破坏性变更写 `!` 并在正文加 `BREAKING CHANGE:` 段。

## 3. 提交前必跑

```powershell
go build ./...
go vet ./...
go test ./internal/... ./cmd/... -count=1
python scripts/check_gofmt.py
python scripts/check_text_encoding.py
python scripts/check_doc_links.py
python scripts/check_doc_line_refs.py
```

这些脚本与 CI 用的是同一套（见 [ci.md](ci.md)），本地绿了 CI 才会绿。

## 4. 代码约定

| 约定 | 要求 |
|---|---|
| 注释 | 写"为什么"，不写"是什么"。踩过的坑要留证据（错误文本、实测数字） |
| 错误处理 | 返回可判断的错误，不要吞掉；用户可见的错误要**点名缺什么**（例如"缺 pg_isready.exe"而不是"启动失败"） |
| 静默降级 | 禁止。降级必须打日志并对外暴露（例如 `localStackPath=launcher`） |
| 虚假数据 | 禁止。没有的值就不填（`BudgetAxis` 留空、`saved_tokens` 不发），不要编 0 |
| 测试 | 有分支就有用例。**非 Go 代码的契约也要测**（例如打包脚本的行为由文本断言钉住） |
| 依赖 | 新增 Go 库需批准；不要为了一个函数引一整个框架 |

## 5. 文档约定

| 文件 | 内容边界 |
|---|---|
| [roadmap.md](roadmap.md) | 产品方向与代码库优化路线（不写施工日志） |
| [architecture.md](architecture.md) | 当前实现的机制。不写"将来会…" |
| [development.md](development.md) | 本地怎么跑、怎么查 |
| [configuration.md](configuration.md) | 环境变量。默认值以代码为准 |
| [troubleshooting.md](troubleshooting.md) | 现象 → 原因 → 处理 |
| [release.md](release.md) | 发布步骤与产物 |
| [ci.md](ci.md) | 流水线与本地等价命令 |

文档里的相对链接与 `path:line` 引用会被 `check_doc_links.py` /
`check_doc_line_refs.py` 校验：**链接指向的文件必须存在**，行号引用不能越界。
加了新文档记得在 [README.md](https://github.com/JulyZ0/chiron-desktop/blob/main/README.md) 的索引里登记。

## 6. 已知坑（别再踩一遍）

1. **别用 PowerShell 内联中文写文件**——控制台代码页会产出"合法 UTF-8 的乱码"，
   提交钩子会拦。用 Python（`encoding='utf-8'`）或编辑器。
2. **BOM 规则**：`.ps1` / `.nsi` 需要 BOM；其它类型不允许。
   Python 读写带 BOM 的文件要成对用 `utf-8-sig`，混用会产生双 BOM
   （PowerShell 会报"赋值表达式无效"，指向 `param()` 那一行）。
3. **`gofmt -l internal cmd` 在 Windows 上是假红灯**（CRLF）。用
   `check_gofmt.py`。
4. **别拿恒红的检查当"不许改"的理由**。曾经因为
   `check_tool_policy_parity.py` 一直红，就以为策略表不能删东西——
   实际上那个脚本读的符号早已不存在。**永久红的检查比没有检查更糟**，
   它会掩盖真正的漂移。发现检查本身坏了，先修检查。
5. **同一件事可能有两套启动路径**：`gatewayboot.Build`（桌面端）与
   `cmd/chiron/main.go`（独立网关）。改"启动期行为"时两处都要看，
   否则只覆盖一半（实测踩过两次）。

## 7. 提交 PR

- 说明动机、影响面、验证方式（贴关键命令输出）
- 涉及行为变更的，附"怎么回滚"
- 涉及 UI/接口契约的，说明前端是否需要同步
