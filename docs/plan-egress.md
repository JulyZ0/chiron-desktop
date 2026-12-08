# #1 出网传输层约束：设计与现状盘点

> 状态：**P0 已实施**（`9e02098`），P1/P2 仍是设计。下文「现状」一节记录的是实施前的事实，
> 保留原样以便对照；P0 的落地形态以「四、分阶段」内的实施注记为准。
> 参照物：`tmp/deepseek-reasonix/internal/safety/egress/`（已停维护，仅供设计借鉴）。

## 一、现状（代码事实）

**`network=offline` 目前只拦工具，不拦进程。**

| 层 | 位置 | 实际作用 |
|---|---|---|
| 工具闸门 | `app/isolation_policy.py:295 network_tool_denial` | 按**工具名**拒绝（`NETWORK_TOOL_NAMES`，:70）。管的是「Agent 调不调 `web_fetch`」 |
| 浏览器 URL 闸门 | 同上 `:461 browser_url_denial` / `:526 request_url_denial` | 只放行本机/内网地址，含子资源请求 |
| dev 子命令闸门 | `app/tools/sandbox.py:485 offline_dev_reason` | 拦 `pip install` / `npm i` 等**已知联网子命令** |
| 子进程执行 | `sandbox.py:1576 asyncio.create_subprocess_exec` | **无任何网络边界** |

两个直接证据：

1. `sandboxed_env()`（`sandbox.py:218`）的 allow 集合只保留 `PATH`/`SYSTEMROOT`/`HOME` 等基础变量，
   **不含** `HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY`，也**不含** `isolation_network_policy`
   （`NETWORK_ENV_KEY`，`isolation_policy.py:30`）。后果：子进程里 `env_is_offline()`
   恒为 `False`，`fail_closed_network_denial` 的兜底理由永远走 "undetermined" 分支。
2. 隔离档位（`app/isolation/__init__.py:51`）为 `none` / `job` / `low_il` / `container`。
   - `job`：Job Object，只管进程树回收与内存上限。
   - `low_il`（Windows 默认，:79）：完整性级别，只管**写**，不管网络。
   - `container`（:60）：`--network none`（`kiri.py:7`），**这是目前唯一的硬边界**，
     但它同时意味着**完全无出网**，没有白名单通路。
   - 历史上的 `appcontainer` 档已移除（:117 映射到 `low_il`），因此 AppContainer 的
     网络能力（`internetClient` 能力 SID）在本项目中**没有执行路径**。

**结论**：`python -c "urllib.request.urlopen('https://example.com')"` 在 `network=offline`
下当前**成功**。这不是配置问题，是架构缺口。

## 二、参考实现的做法与它的前提

`egress` 包的结构：loopback HTTP 代理 + 域名 allow/deny 列表 + 每条命令一个随机 token
（走 `Proxy-Authorization` 归属）+ 拒绝原因（`X-Proxy-Error`）+ 拒绝记录回传给调用方。

**它的强制力来自一个本项目没有的前提**：OS 沙箱把子进程的**直接出网关掉**，只留 loopback
一个出口（`doc.go:2-4`）。代理负责「放行谁」，沙箱负责「必须走代理」。

同时它自己承认两个局限（`doc.go:9-11`），照抄时要保留同样的诚实：

- 只看请求的主机名，**不看 TLS 内容**。把被禁主机藏在允许主机后面不会被发现。
- 放行一个宽泛主机（如 `github.com`）等于放行它提供的一切。

## 三、设计原则

1. **不假装**。协作式代理（只设环境变量）挡不住 `socket.connect()` 直连。若某档位做不到
   强制，界面与文档必须说「这是协作式约束」，不能和 `container` 档共用「已隔离」措辞。
2. **不倒退**。`network=default` 的行为一个字节都不改；`offline` 下已有的放行项
   （浏览器本机/内网、git 本地子命令、本地文件工具）继续放行。
3. **拒绝必须可归因**。被挡的连接要能回答「谁挡的、为什么」，否则模型只会反复重试。
4. **失败方向**：策略判定崩溃 → fail-closed（沿用 `isolation_policy.py:563` 起的既有约定）。

## 四、分阶段方案

### P0：消除「已禁网」的错误承诺（无新依赖）

- 把 `isolation_network_policy` **注入子进程环境**，并在 `sandboxed_env()` 里显式保留；
  让子进程内的 `env_is_offline()` 能读到真实值，兜底判定不再是 "undetermined"。
- 在子进程环境的 allow 集合里补上代理类变量（为 P1 铺路；当前无代理时为空，行为不变）。
- 能力探测：启动时确定「本机能否真正断网」（`container` 档可用？Docker/Kiri 在？），
  结果通过隔离状态接口暴露，前端据此显示「强制 / 协作式」而非笼统的「离线」。

**验收**：`network=offline` 且仅有协作式能力时，状态接口返回的能力等级不是「强制」。

**实施注记（P0 已落地）**：原稿写的 `GET /v1/system/isolation` 在实施时**已不存在**，
端点按实际存在的两条挂：

| 落点 | 位置 | 读者 |
|---|---|---|
| `GET /v1/system/egress-capability` | `python-engine/app/api/system.py` → `app/isolation/__init__.py::egress_capability()` | 引擎自己（本机能力快照，无租户维度） |
| `egress` 字段 | `internal/api/isolation_settings.go` 的 `GET /v1/system/workspace-isolation`（admin） | 管理端设置页 |
| `egress` 字段 | 同上，`GET /v1/system/pulse`（任意用户） | 首页 |

等级判定只有三档：`container` ⇒ `enforced`；`none`/`job`/`low_il` ⇒ `cooperative`；
引擎读不到 ⇒ `unknown`。**`unknown` 绝不兜底成 `enforced`** —— 那正是本项要消除的承诺。
`network=default` 时等级照实回吐，但前端不应把它当告警（`egressPolicyActive`）：
"配置没开"和"能力不足"是两件事。

### P1：协作式出口代理（跨平台，本项目的现实选择）

新增 `app/tools/egress/proxy.py`，形态对齐参考实现但**用 Python 实现**、适配本进程模型：

- `asyncio` 起的 loopback HTTP 代理（`CONNECT` + 绝对 URL 两种），监听 `127.0.0.1:0`。
- 策略：`allow` / `deny` 两个模式列表，支持 `*.example.com`；deny 优先于 allow。
- 归属：每次 `shell_exec` 生成随机 token，代理只接受带该 token 的请求；无 token 一律拒。
- 拒绝回执：`X-Proxy-Error: blocked-by-allowlist` 等（与参考实现同名，便于对照）。
- 地址校验：复用 `app/tools/ssrf.py` 的 `_is_blocked`，拒绝 loopback/链路本地/元数据地址
  —— 否则代理自己成了 SSRF 跳板。
- 注入方式：`sandboxed_env()` 设置 `HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY` 为带 token 的 URL，
  `NO_PROXY=localhost,127.0.0.1`。

**必须同时写进文档的局限**：这是**协作式**约束。直接 `socket` 不读环境变量，绕得过去。
它的价值是让「守规矩的客户端」（pip / npm / curl / git / httpx）行为正确，不是安全边界。

### P2：强制式边界（仅 `container` 档，需外部依赖）

在 `--network none` 的基础上加一条出路：容器只挂到一个内部网络，出口是本机代理。
参考实现的 `ListenUnix`（`proxy.go:130`）就是为「沙箱命名空间到不了宿主 loopback」准备的。

前置条件：本机可用 Docker/Kiri。**不可用时该档位保持现状（完全断网），不降级成 P1 冒充强制。**

### 非目标

- 不做 TLS 中间人（要装根证书，代价与收益不匹配）。
- 不做域名以外的维度（端口、方法、请求体）—— 参考实现也没做。
- 不在本轮处理 #9 的插件出网：那是独立项目的清单契约问题。

## 五、待决策

1. **默认方向**：`offline` 下是「默认拒绝、白名单放行」还是「默认放行、已知外呼拦截」？
   前者安全语义正确但需要用户维护列表；后者是现状的超集，改造成本最低。
2. **是否接受「Windows 上只有协作式」这一结论**，还是要求把容器档提升为默认（引入 Docker 依赖）。
3. P1 是否需要「逐条询问」交互（参考实现的 `Ask`，`proxy.go:204`），还是只做静态列表。

## 六、不做本项的直接理由（记录，避免下次重新讨论）

`#5`（计划审批）与 `#10`（OAuth）是**功能缺失**，补齐即可验证；`#1` 是**安全边界**，
做一半反而危险 —— 一个「看起来很严但绕得过去」的代理比明说「只有协作式约束」更糟。
所以它必须先出设计、经确认，再动代码。
