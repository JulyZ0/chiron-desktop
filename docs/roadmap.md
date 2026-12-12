# 路线图

> 面向使用者与贡献者。施工记录在 git 历史与 Issue 中，不写进本文件。
> 修改后请跑 `go run ./cmd/chiron-check doclinks`。

## 1. 产品方向：影子运行时

让隔离工作区里能跑真实代码（Python / Node / JDK），而不把运行时塞进安装包。

### 目标

1. 安装包保持纯 Go：载荷只有 `migrations / pg / redis / zcode-plugins`，不含 Python 运行时。
2. 运行时**按需下载**，作为 GitHub Release 附件分发；来源可替换为内网镜像。
3. 同一台机器多版本并存（Python 3.11/3.12/3.13、Node 20/22、JDK 17/21）。
4. Python 由 **uv** 管理：下载 CPython、创建 venv、装依赖，每个工作区独立。
5. 下载可校验、可复现、可离线导入；失败给出可执行的下一步。

### 非目标

| 不做 | 原因 |
|---|---|
| 内置 Python/Node/JDK | 体积与更新频率 |
| 依赖用户系统运行时 | 版本与路径不可控 |
| 外部版本管理器 | 只需要「目录 + 受控注入」 |
| Windows 以外的运行时分发 | 当前只交付 Windows 壳 |
| 静默后台下载大文件 | 必须知情、可暂停 |

### 关键约束

- 沙箱环境是**白名单**（`tools.SandboxedEnv`），运行时要生效必须显式注入，不能放宽白名单。
- 运行时共享、**不计入**影子配额；venv 与 `node_modules` **计入**。
- 影子配额：单项目 5 GiB / 全局 20 GiB / TTL 14 天。

### 里程碑

1. 通用 `runtime-*` 清单与下载器（Python 先行）。
2. uv 管理的 Python 环境。
3. Node / JDK 清单与解压。
4. 离线导入与镜像源。

## 2. 代码库优化：面向开源

### 2.1 基线（2026-12）

- 手写源码约 344k 行；9 个内部包已接入生产：pricing / commands / media /
  observability / subagent / hooks / mcp / memory / core。
- `go test ./...`：38 个包通过；前端 13 项 UI 守卫通过。
- 本轮已清理：死文件、死导出、未使用 locale 键、施工规划文档、版本口径冲突。

### 2.2 六个维度

| 维度 | 现状 | 目标 | 验收 |
|---|---|---|---|
| 架构与代码质量 | 9 包已接线；`golangci-lint unused` = 0 | 包边界清晰、无重复实现 | lint 全绿；import 环 = 0；重复率不上升 |
| 性能 | 无基线 | 先建基线，再加回归门禁 | 冷启动 / SSE 延迟 / 内存峰值有基线与阈值 |
| 安全 | gosec 50 条已逐条审阅（多为误报） | 高危 0；依赖审计入 CI | gosec 高危 0；SCA 无已知高危；SECURITY 流程可走通 |
| 测试 | Go 38 包；前端 UI 守卫 13 项；vitest 无用例 | 关键路径集成测试 + 前端真实用例 | 覆盖率不下降；核心链路有端到端用例 |
| 开发者体验 | README/roadmap 就绪；构建强依赖 Windows | 30 分钟从零跑通 | 新贡献者按 README 成功构建并跑测试 |
| 社区与发布 | MIT；无 Issue/PR 模板与文档站 | 模板齐全、发布自动化 | Release 自动生成说明与校验和；模板可用 |

### 2.3 P0：开源前必须

| 项 | 验收 |
|---|---|
| 版本口径统一 | Node 26 / pnpm 12 / `.nvmrc` / CI 三处一致 |
| README 门面 | 定位、特性、快速开始、许可证、贡献入口 |
| 文档瘦身 | 只留可验证的当前事实；施工细节留在 git 历史 |
| 安全基线 | gosec 高危项清零或逐条说明；依赖审计入 CI |
| 测试门禁 | 前端 vitest 真实用例；Go 关键路径集成测试 |

### 2.4 P1：发布后 30 天

- **性能**：冷启动路径、SSE 背压、价格缓存命中率、图片处理内存峰值。
- **可观测性**：tracing service 改名（需同步看板）；补齐 `compaction` 的
  `saved_tokens` 与 `LoopResult` 的 token 记账。
- **缺失功能**：检查点 GC `prune_refs`、`/internal/diagnostics/extensions` 移植、
  子代理后台委派。
- **接线收尾**：memory 向量回填 apply（需要 Go 侧 embedding 客户端）；
  core 能力搜索本地化（需要能力数据源）。
- **开发者体验**：`good first issue` 标签、架构图、30 分钟上手路径。

### 2.5 P2：90 天

- 跨平台可行性：见 [platform-support.md](platform-support.md)。当前 Windows-only；
  Linux 预览需要先解决 Wails purego 构建与 `acl_other` 的 `dataDirPerm`，再补本地栈与打包。
- 插件生态：zcode 命令 / 技能市场。
- 文档站（VitePress），从 `docs/` 生成。

### 2.6 高星项目的门面

| 项 | 做法 |
|---|---|
| 一眼看懂 | README 首屏：一句话定位 + 截图或 GIF + 三个核心卖点 |
| 三分钟跑通 | 预编译安装包优先；源码构建给出单条命令 |
| About / Topics | 仓库简介与关键词（AI agent、desktop、Go、local-first） |
| 社区模板 | Issue（bug/feature）、PR 模板、CODE_OF_CONDUCT |
| 发布体验 | Release 自动说明、SHA256 校验和、版本徽章 |
| 增长 | `good first issue`、示例工程、每版一篇更新说明 |

## 3. 如何参与

见 [contributing.md](contributing.md)。安全漏洞请按 [SECURITY.md](https://github.com/JulyZ0/chiron-desktop/blob/main/SECURITY.md) 私下上报。
