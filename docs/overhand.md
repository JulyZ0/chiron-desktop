# 交接文档：Reasonix 差距追赶

> 分支：`faster` · 最后更新：2026-12-07
> 参照物：`tmp/deepseek-reasonix`（已停维护，最终版 v2.61.0，**仅供设计借鉴**）

## 一、背景

本轮目标是盘点 Chiron 与 Reasonix 的差距并追赶。7 个维度的对比已由并行子
agent 完成（Agent 运行时、工具与沙箱、状态检查点、模型与预算、扩展生态、
前端桌面、工程质量）。

已确认的硬约束：

- Reasonix **已停止维护**，不要以「追赶上游」的心态做，只借设计。
- 「快 100 倍 / 删一半代码」两个原始目标都不成立（已在本分支早期验证）。
- 用户要求：子 agent 先不跑测试，全部合并到 `faster` 后统一回归。

## 二、已完成（6 个提交）

| 提交 | 内容 |
|---|---|
| `5177cf9` | #2 内联代码判定、#3 门禁自检接线、#10 MCP 协议面、#6 cost 下发（**部分**） |
| `59a2ed8` | #6 旁路计量、#7 类型变化分离、#4 代码签名、#11 桌面壳运行时 |
| `fb1cc36` | fix：补 `_discover_prompts_and_resources`，并接入 stdio 路径 |
| `fa5fdf9` | #7 回滚意图持久化 + 逐路径冲突预检，接入回滚接口 |
| `3d8f567` | fix：`sign-windows.ps1` 改回 CRLF，使 PowerShell 5.1 能解析 |

### 回归结果（提交后已跑通）

- `go test ./internal/...` → 23 包全 ok，0 FAIL
- Python 稳定子集 → `5539 passed, 1 skipped, 0 failed`（约 310s）
- 前端 `npx vitest run src` → 236 files / 2296 passed
- `ruff` / `go vet` / `node --check` / `check_source_encoding.py` 全部通过

## 三、未完成项（按优先级）

### P0：代码已写但**未接线**，功能不生效

这三项是「有产出、无调用方」的状态，接手后要先确认再动手，别重复实现。

**1. `#6` cost 下发未接线**

- 现状：`internal/api/submit_cost.go:49` 有 `func applyCostDefaults(...)`，逻辑完整。
- 问题：`grep` 全 `internal/` **没有任何调用点**。所以 `llm_config.cost_per_1k_*`
  仍然不会下发，Python 侧 cost 预算轴依旧恒为 0。
- 要做的：在 `submit_handler.go` 构造 `llmConfig` 的地方调用
  `applyCostDefaults(ctx, llmConfig, model)`。注意它需要 `ctx`（会查
  `model_prices`，进程内 5 分钟缓存）。

**2. `#4` 代码签名未接 CI**

- 现状：`frontend-vue/electron-builder.yml` 有 `signtoolOptions` 块；
  `scripts/sign-windows.ps1` 可用；`docs/release-signing.md` 已写。
- 问题：CI 里 `grep sign-windows|WIN_CSC_LINK` 得 **0 命中**，未接。
- 要做的：按 `docs/release-signing.md` 里的「CI step 文本」段落加到 build job：
  build 级 `env` 声明 `WIN_CSC_LINK`/`WIN_CSC_KEY_PASSWORD`，打包前转 pfx，
  打包后 `Verify`（两者都要 `if: env.WIN_CSC_LINK != ''`）。
- **坑**：绝不能在 yml 里写 `${env.WIN_CSC_LINK}`——未定义环境变量会让
  electron-builder 的 `macroExpander` **抛异常**，把「跳过签名」变成「构建硬失败」。

**3. `#2` shellsafe 未接入审批**

- 现状：`python-engine/app/shellsafe/` 实现了 `argv_carries_inline_code`；
  `app/tools/terminal.py` 有 `InlineCodeAnalysis` / `InlineCodeFinding` 与
  `reason()` 方法（可直接塞进 `[blocked: …]`）。
- 问题：`analyze` 的产物在 `terminal.py` 之外**没有任何消费者**，也没有真正
  参与审批判定。所以 `shell_exec("python -c ...")` 这条绕过路径仍然通。
- 要做的：在工具审批/策略判定处消费 `InlineCodeAnalysis`，命中时拒绝或升级为
  需用户确认。改动点在 `app/tool_policy.py` 或 `app/agent/tool_execution.py`
  （本轮为免冲突未碰）。

### P1：明确未开工

**4. `#1` 出网传输层约束（工作量大，高风险）**

- 现状：`network=offline` 只是**工具级**拦截（`NETWORK_TOOL_NAMES`），沙箱内
  子进程没有任何出网边界。白名单允许 `python`/`node`/`git`，所以
  `python -c "urllib.request.urlopen(...)"` 是现成的绕过路径。
- Reasonix 的做法：`internal/safety/egress/`，把出网做成**传输层**约束
  （带随机 token 的本地代理 + 策略 + 拒绝回执）。
- 这是本轮最有价值但最难的一项，建议单独立项设计，不要顺手改。

**5. `#10` MCP OAuth（未做）**

- `grep -c 'oauth|OAuth|pkce|PKCE' app/mcp/client.py` → **0**。
- resources/prompts/版本协商已做，OAuth 需要 PKCE + 新存储，当时判断为
  「不做半成品」，需先出设计方案再动。

**6. `#9` 进程外扩展运行时（工作量大）**

- 现状：Chiron 有三种互不相通的清单（部署级 `extensions.json`、内置
  `manifest.json`、市场 catalog item），部署扩展是进程内 `import`，插件无法
  贡献 tool/provider/interceptor/theme。
- 前置依赖：先统一清单契约，否则会设计成又一套私有协议。建议单独立项。

**7. `#5` Host 侧判定权（P1）**

计划审批与修订 diff、plan-mode 只读门、回合 verify 冻结、验收证据报告、
goal 独立评估。这是「Agent 可信度」问题的根本，本轮未动。

**8. `#8` 对话级 rewind（P1）**

现在只有 fork/branch（复制），没有 rewind（截断+重来）。存储层条件已具备
（`messages` 有 `(session_id, seq)` 唯一索引），难点在语义与 UI 契约。

## 四、四项既有认知更正（建议顺手修）

调研中发现的**代码注释/文档错误**，与本轮改动无关：

1. **`best_of_n` 的「对照实现」不存在**。`python-engine/app/agent/best_of_n.py`
   文档头写「对照实现：Reasonix `internal/runtime/bestof`」，但该包在 Reasonix
   中根本不存在（`runtime/` 下 25 个子包无 `bestof`）。这一项 Chiron 是净领先。
2. **Go 侧 `llmProviderPreset.Cost/Quality` 在 Go 内无读者**。加权路由只在
   `python-engine/app/gateway/router.py`；改 Go 侧这两个值只影响 Python 行为。
3. **证据层在 Go 侧不在 Python 侧**：`python-engine/app/evidence/` 不存在，
   实际是 `internal/evidence/` + `internal/agentgoal/`。
4. **`app/agent/collaboration.py` 未接线**：在 python-engine 内零调用方。

## 五、踩过的坑（避免重复）

**PowerShell + 中文的两个陷阱**

- 项目 `scripts/check_source_encoding.py` **禁止 BOM**，所以不能靠加 BOM 修
  PS 5.1 的乱码问题。
- 无 BOM 的 UTF-8 `.ps1` 在 PowerShell 5.1 下按 **CP936** 解码：
  - **字符串字面量里的中文致命**——字节收缩会吞掉结尾引号。
  - **裸 LF 行尾让注释里的中文也致命**——中文连 LF 一起吞掉，下一行代码被并进
    注释，大括号失衡。
  - 修法：字符串字面量用 ASCII，行尾用 **CRLF**（`core.autocrlf=true`），
    中文注释可以保留。
- `scripts/projfs_enable.ps1` 有同样的字符串字面量问题，在本机 5.1 下也
  解析失败，**尚未修**。

**Windows MAX_PATH**

- 不加 `--basetemp` 时，pytest 的 tmp 路径会顶到 `MAX_PATH`，git 报
  `Filename too long`，表现为随机失败。跑测试务必加短路径：
  `--basetemp=C:/pt/x`。

**并行子 agent 的产出需要复核**

- 本轮出现两次「调用了不存在的方法」（`PathVerdict`、`_discover_prompts_and_
  resources`），都是子 agent 达到轮次上限后留下的半成品。
- 教训：子 agent 报「完成」不等于可运行，合并前必须跑 `ruff` / `go build` /
  实际用例。留半成品比不做更糟。

## 六、常用命令

```bash
# Go
go build -mod=mod ./... && go vet -mod=mod ./... && go test -mod=mod ./internal/... -count=1

# Python（四个环境变量是必需的，缺了会在收集阶段整片报错）
cd python-engine
JWT_SECRET=dev-only-please-change-0123456789abcdef \
APP_SECRET=dev-only-please-change-0123456789abcdef \
INTERNAL_TOKEN=dev-only-please-change-0123456789abcdef \
python -m pytest tests -q -p no:cacheprovider \
  -m "not live and not integration and not network" \
  -n 4 --dist loadfile --basetemp=C:/pt/x

# 前端
cd frontend-vue && npx vitest run src --reporter=dot && npx vue-tsc --noEmit

# 门禁自检 / 编码
make check-ci-gates && python scripts/check_source_encoding.py
```

## 七、建议的下一步

1. 先做 **P0 的三项接线**（都是小改动，但能把已写的代码真正变成能力）。
2. 再修 `projfs_enable.ps1` 的中文字符串问题（与 `sign-windows.ps1` 同一套修法）。
3. 然后 P1 的 #5（Host 判定权）——它是「Agent 可信度」的根本，值得单独立项。
4. #1 和 #9 工作量大、风险高，建议单独立项设计，不要顺手改。
