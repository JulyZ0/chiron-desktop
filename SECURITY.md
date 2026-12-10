# 安全策略

## 上报漏洞

**请通过 GitHub Security Advisories 私下上报**（仓库 → Security → Advisories →
"Report a vulnerability"）。不要开公开 issue。

上报时请包含：影响版本、复现步骤、影响面（数据泄漏 / 权限绕过 / 代码执行）、
以及你希望的处理方式。收到后会先确认可复现性，再讨论修复与披露时间。

## 适用范围

本仓库是桌面应用（Windows 单机为主），重点关注：

| 面 | 关注点 |
|---|---|
| HTTP 网关 | 鉴权绕过、越权访问、SSRF（`internal/api` 的市场抓取与预览代理） |
| 工具执行 | 命令注入、路径逃逸（工作区之外的读写）、审批绕过 |
| 检查点 | 受保护路径（`.env` 等）被写入或删回、还原意图被伪造 |
| 沙箱 | 隔离降级、`SANDBOX_BACKEND` 被外部改写 |
| 本地栈 | 内置 PG 以 `-A trust` 启动 → **只允许 loopback**（`listen_addresses=127.0.0.1`）。两者必须成对出现，改动其一即是漏洞 |
| 密钥 | `APP_SECRET` / `INTERNAL_TOKEN` / `KMS_*` 的存储与日志泄漏 |

## 已知的设计取舍（不是漏洞）

- 本地栈的 PostgreSQL 用 `trust` 认证，**前提是只监听 127.0.0.1**。单机桌面场景没有口令
  可守；把它暴露到局域网就不是取舍问题了，是漏洞。
- `CHIRON_ALLOW_SCHEMA_DRIFT` 允许在 schema 不匹配时继续运行——诊断用，会打 WARN。
- 引擎相关的代理路径在未配置时返回 503（`engine_not_configured`），这是**功能缺失的
  明确表达**，不是错误处理退让。
