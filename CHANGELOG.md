# 变更日志

格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)；
版本号规则见 [docs/release.md](docs/release.md)。更早的历史见 `git log`。

## [Unreleased]

### 计划

- 真实 provider 下的端到端验证（多轮对话 / 审批 / 中断 / steer）
- `/internal/diagnostics/extensions` 移植（`internal/plugins` 已有扫描逻辑）
- 子代理后台委派（需要运行存储 + 进度查询）
- 检查点 GC 的 `prune_refs`（当前返回「not implemented in Go yet」）

## [2026.12.10]

本次变更的主题是**删除 python-engine，运行时全部由 Go 接管**。

### 新增

- Go 代理循环（`internal/agent`）成为默认路径：运行注册表、循环、审批、
  压缩、检查点钩子、目标续跑、子代理委派
- 本地栈由 Go 直接拉起内置 PostgreSQL / Redis（native 路径），
  端口动态分配并写回 `runtime-state.json`
- Go 侧建库：`migrations/sql/*.sql` + `head.txt`，按 `alembic_version` 增量执行
  （`internal/db/applyschema.go`）；schema 期望版本在缺 `.py` 时回落到 `head.txt`
- 安装包 `-GoOnly` 模式：载荷只剩 `migrations / pg / redis / zcode-plugins`，
  并带装配后自检（Python 侧目录出现即失败）
- 检查点双后端（`plain` CAS / `git` 临时索引）与还原意图文件
- CI：`ci.yml`（Go / 前端 / 文档三条 job）、`wails-build.yml`（手动构建 exe）
- 脚本：`check_gofmt.py`（按 git blob 校验格式）、`check_text_encoding.py`
  （UTF-8 / BOM / U+FFFD）、`inventory_python_engine_refs.py`、
  `drill_remove_python_engine.py`

### 变更

- 代理失败的状态码：连接被拒/超时 → `503 engine_unreachable`；
  未配置 → `503 engine_not_configured`。**不再统一 500**
- 管理面区分运行形态：`/performance` 的 `python_engine.mode` 为
  `engine` / `go-only`；监控面板的 `engine.mode` 另有 `unreachable`
- `EngineState` 如实反映结果（此前硬编码 `OK: true`），并新增 `reason` / `message`
- 策略表对未知工具的分级收紧到 `write`；语音工具名移除

### 移除

- `python-engine`（432 个跟踪文件，历史保留在 git）
- Playwright 浏览器注入（`PLAYWRIGHT_BROWSERS_PATH`）与随包 Chromium
- 语音专业依赖（`av` / `ctranslate2` / `faster-whisper` / `onnxruntime`）
- 安装包内的 `python-runtime` / `uv` / Alembic 迁移文件

### 破坏性变更

- 安装包不再包含任何 Python 运行时。知识库检索需要按需下载 `runtime-python`
  （`pageindex-service` 依赖第三方纯 Python SDK，不重写）
- 依赖 Alembic 建库的部署需要改用 `CHIRON_SQL_BOOTSTRAP`（默认已开启）

### 修复

几处"看起来能用、实际会崩或会谎报"的问题：

| 问题 | 修法 |
  |---|---|
  | `TryLocalTurn` 在 `sessionMgr` 为 nil 时 panic | 加守卫，落库降级为可选 |
  | `eventHub` 为 nil 时 `Publish` 在 nil 上取锁 panic | `h.publish(...)` nil 安全包装（8 处） |
  | `started.Engine` 硬编码 `OK: true` | 如实反映实际结果 |
  | 打包脚本 `.ps1` 双 BOM 导致 PowerShell 解析失败 | 读写成对使用 `utf-8-sig` |
  | `check_tool_policy_parity.py` 恒红（读不存在的符号） | 移除已失效的 MODES 比对；对照物不存在时 SKIP |
