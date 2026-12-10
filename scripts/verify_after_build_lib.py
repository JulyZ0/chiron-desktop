#!/usr/bin/env python3

from __future__ import annotations

import argparse
import json
import os
import platform
import re
import sys
import urllib.error
import urllib.request
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import UTC, datetime
from pathlib import Path
from typing import Any


# Windows CI 的 Python 默认 stdout 是 cp1252，中文 print 会直接
# UnicodeEncodeError 把脚本打成失败（本地 UTF-8 终端下看不出来）。
# 这里显式切到 UTF-8；workflow 里的 PYTHONUTF8=1 是第二道保险。
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
STATE_SCHEMA = 1

APP_DIR_NAME = (
    os.environ.get("CHIRON_DESKTOP_USER_DATA_DIR_NAME", "").strip()
    or "gh_JulyZ0_chiron"
)

LOCAL_DIR_NAME = "local"
STATE_FILENAME = "runtime-state.json"

PASS, FAIL, SKIP, INFO = "PASS", "FAIL", "SKIP", "INFO"
_STATUS_ORDER = (PASS, FAIL, SKIP, INFO)

DEFAULT_TIMEOUT = 30.0
DEPS_TIMEOUT = 90.0

SPA_MARKERS = ('<div id="app"', 'id="app"')

BODY_PREVIEW = 400

_JWT_RE = re.compile(r"[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}")


class StateError(RuntimeError):
    pass




def default_runtime_state_path(env: dict[str, str] | None = None) -> str:
    env = dict(os.environ if env is None else env)
    override = str(env.get("CHIRON_DESKTOP_USER_DATA") or "").strip()
    if override:
        return os.path.join(override, LOCAL_DIR_NAME, STATE_FILENAME)
    appdata = str(env.get("APPDATA") or "").strip()
    if appdata:
        return os.path.join(appdata, APP_DIR_NAME, LOCAL_DIR_NAME, STATE_FILENAME)
    return ""


def resolve_runtime_state_path(
    cli_path: str | None = None,
    env: dict[str, str] | None = None,
) -> str:
    env = dict(os.environ if env is None else env)
    for candidate in (cli_path, env.get("CHIRON_VERIFY_RUNTIME_STATE")):
        if candidate and str(candidate).strip():
            return str(candidate).strip()
    return default_runtime_state_path(env)


def parse_runtime_state(text: str) -> dict[str, Any]:
    try:
        parsed = json.loads(text)
    except json.JSONDecodeError as exc:
        raise StateError(f"runtime-state.json 不是合法 JSON：{exc}") from exc
    if not isinstance(parsed, dict):
        raise StateError("runtime-state.json 顶层必须是对象")

    schema = parsed.get("schema")
    if schema != STATE_SCHEMA:
        raise StateError(
            f"runtime-state schema={schema!r}，本脚本只认识 {STATE_SCHEMA}；"
            "应用升级后请同步更新 scripts/verify_after_build_lib.py"
        )

    gateway_port = _as_port(parsed.get("gatewayPort"))
    if gateway_port is None:
        raise StateError(
            "runtime-state.json 缺 gatewayPort（或不是 1..65535 的整数）；"
            "状态文件可能写了一半，重启桌面应用会重写它"
        )
    engine_port = _as_port(parsed.get("enginePort"))
    return {
        "schema": schema,
        "pid": parsed.get("pid"),
        "startedAt": parsed.get("startedAt"),
        "gatewayPort": gateway_port,
        "enginePort": engine_port,
        "raw": parsed,
    }


def load_runtime_state(path: str) -> dict[str, Any]:
    if not path:
        raise StateError(
            "找不到 %APPDATA%：请用 --runtime-state 指定状态文件，"
            "或在桌面端设置「安装设置」里设置 CHIRON_DESKTOP_USER_DATA"
        )
    try:
        with open(path, "rb") as fh:
            raw = fh.read()
    except FileNotFoundError as exc:
        raise StateError(
            f"状态文件不存在：{path} —— 桌面应用当前没在运行"
            "（正常退出会删掉该文件），或从未在本账户下启动过"
        ) from exc
    except OSError as exc:
        raise StateError(f"读不了状态文件 {path}：{exc}") from exc
    try:
        text = raw.decode("utf-8-sig")
    except UnicodeDecodeError as exc:
        raise StateError(f"状态文件不是 UTF-8：{path}（{exc}）") from exc
    parsed = parse_runtime_state(text)
    parsed["path"] = path
    return parsed


def _as_port(value: Any) -> int | None:
    if isinstance(value, bool):
        return None
    try:
        port = int(value)
    except (TypeError, ValueError):
        return None
    return port if 1 <= port <= 65535 else None




@dataclass
class HttpResult:

    status: int | None
    payload: Any = None
    text: str = ""
    error: str = ""

    @property
    def ok(self) -> bool:
        return self.status is not None and 200 <= int(self.status) < 300


@dataclass
class Request:

    method: str
    url: str
    headers: dict[str, str] = field(default_factory=dict)
    body: bytes | None = None


def build_base_url(gateway_port: int) -> str:
    return f"http://127.0.0.1:{int(gateway_port)}"


def build_request(
    base_url: str,
    path: str,
    method: str = "GET",
    token: str | None = None,
    body: Any = None,
    anonymous: bool = False,
) -> Request:
    headers = {"Accept": "application/json"}
    data = None
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["Content-Type"] = "application/json"
    if token and not anonymous:
        headers["Authorization"] = "Bearer " + token
    return Request(method=method, url=base_url.rstrip("/") + path, headers=headers, body=data)


def build_session_request(base_url: str) -> Request:
    return build_request(base_url, "/v1/auth/session", method="POST", body={}, anonymous=True)


def build_page_request(base_url: str, share_token: str) -> Request:
    token = str(share_token or "").strip()
    return build_request(base_url, "/s/" + token, anonymous=True)


def redact(text: Any, secrets: Any = ()) -> str:
    out = str(text if text is not None else "")
    for secret in secrets or ():
        secret = str(secret or "")
        if secret:
            out = out.replace(secret, "***")
    return _redact_jwt(out)


def _redact_jwt(text: str) -> str:
    return _JWT_RE.sub("***", text)


def preview(text: str, limit: int = BODY_PREVIEW) -> str:
    body = " ".join(str(text or "").split())
    return body if len(body) <= limit else body[:limit] + "…"


def envelope_data(payload: Any) -> Any:
    if isinstance(payload, dict) and "data" in payload:
        return payload.get("data")
    return payload


def pick_token(payload: Any) -> str:
    data = envelope_data(payload)
    if isinstance(data, dict):
        token = data.get("token")
        if isinstance(token, str):
            token = token.strip()
            if token and set(token) != {"*"}:
                return token
    return ""


def pick_default_model(settings_payload: Any) -> str:
    data = envelope_data(settings_payload)
    config = data.get("config") if isinstance(data, dict) else None
    if isinstance(config, dict):
        value = config.get("default_model")
        if isinstance(value, str):
            return value.strip()
    return ""




@dataclass
class Check:

    id: str
    title: str
    status: str
    detail: str = ""
    hint: str = ""
    evidence: dict[str, Any] = field(default_factory=dict)
    notes: list[str] = field(default_factory=list)

    def as_dict(self) -> dict[str, Any]:
        return {
            "id": self.id,
            "title": self.title,
            "status": self.status,
            "detail": self.detail,
            "hint": self.hint,
            "evidence": self.evidence,
            "notes": self.notes,
        }


def _http_failure(result: HttpResult, base_hint: str) -> str:
    if result.error:
        return f"请求失败：{preview(result.error)}"
    status = result.status
    body = preview(result.text)
    return f"HTTP {status}：{body}" if body else f"HTTP {status}（空响应）；{base_hint}"


def judge_state(state: dict[str, Any]) -> Check:
    engine_port = state.get("enginePort")
    detail = f"gatewayPort={state['gatewayPort']}"
    if engine_port:
        detail += f"，enginePort={engine_port}"
    else:
        detail += "，enginePort 缺失（只影响直连引擎的排查，不影响本脚本）"
    return Check(
        id="0a",
        title="runtime-state 可读",
        status=PASS,
        detail=detail,
        evidence={
            "path": state.get("path", ""),
            "pid": state.get("pid"),
            "startedAt": state.get("startedAt"),
            "gateway_port": state.get("gatewayPort"),
            "engine_port": engine_port,
        },
    )


def judge_ready(result: HttpResult) -> Check:
    if not result.ok:
        return Check(
            id="0b",
            title="本地栈就绪（/ready）",
            status=FAIL,
            detail=_http_failure(result, "网关端口可能已过期"),
            hint=(
                "① 桌面应用是否在运行；② runtime-state.json 是否过期（重启应用会重写）；"
                "③ 看 %APPDATA%\\gh_JulyZ0_chiron\\logs\\main.log 与 local\\logs\\ 里的启动错误"
            ),
        )
    data = envelope_data(result.payload)
    data = data if isinstance(data, dict) else {}
    pg, redis = str(data.get("postgres") or ""), str(data.get("redis") or "")
    status = PASS if pg == "up" and redis == "up" else FAIL
    hint = ""
    if status == FAIL:
        hint = (
            "数据栈没起来：看 local\\logs\\ 下的 pg / redis 日志与 main.log 的 launcher 退出码；"
            "端口在 runtime-state.json 的 pgPort / redisPort"
        )
    return Check(
        id="0b",
        title="本地栈就绪（/ready）",
        status=status,
        detail=f"postgres={pg or '未知'}，redis={redis or '未知'}",
        hint=hint,
        evidence={"postgres": pg, "redis": redis},
    )


def judge_session(result: HttpResult, secrets: Any = ()) -> Check:
    title = "owner 会话（POST /v1/auth/session）"
    if not result.ok:
        hint = _session_hint(result.status)
        return Check(
            id="0b2",
            title=title,
            status=FAIL,
            detail=redact(_http_failure(result, hint), secrets),
            hint=hint,
        )
    token = pick_token(result.payload)
    user = envelope_data(result.payload)
    user = user.get("user") if isinstance(user, dict) else None
    role = user.get("role") if isinstance(user, dict) else None
    if not token:
        return Check(
            id="0b2",
            title=title,
            status=FAIL,
            detail="响应里没有 token（或已被脱敏中间件改写成 ********）",
            hint=(
                "会话端点须返回 {token, user}；若 body 里 token 变成 ********，"
                "检查 internal/api/sanitize_response.go 的 SensitiveFields 是否把 token 列入"
            ),
        )
    return Check(
        id="0b2",
        title=title,
        status=PASS,
        detail=f"已拿到 Bearer（长度 {len(token)}，值不打印）；role={role or '未知'}",
        evidence={"role": role, "email": (user or {}).get("email") if isinstance(user, dict) else ""},
    )


def _session_hint(status: int | None) -> str:
    if status == 404:
        return (
            "端点未注册：网关须以 LOCAL_BOOTSTRAP=1 启动（internal/api/routes_auth.go），"
            "且连的是本地模式网关而不是云端地址"
        )
    if status == 403:
        return "来源不是 loopback：必须用 127.0.0.1 访问，别用机器名/局域网 IP（internal/api/auth_local_session.go）"
    if status == 405:
        return (
            "该网关没有注册 POST /v1/auth/session（LOCAL_BOOTSTRAP 未开）——"
            "常见于连到了源码态 `make run`（go run ./cmd/chiron）的开发栈，而不是桌面本地栈"
        )
    if status == 500:
        return "服务端 500：看引擎/网关日志与数据库是否可迁移（owner 账号由 ensureLocalOwner 幂等建）"
    return "检查网关日志 logs/main.log 与 /v1/auth/session 的注册开关（LOCAL_BOOTSTRAP）"


def judge_deps(result: HttpResult) -> Check:
    title = "依赖通道（/v1/admin/deps/list）"
    hint_base = (
        "看 internal/api/deps_admin.go::List → python-engine/app/api/deps.py::list_packages；"
        "网关日志里的 `python GET /internal/deps/list` 一行有引擎原文"
    )
    if not result.ok:
        return Check(
            id="a",
            title=title,
            status=FAIL,
            detail=_http_failure(result, "取决于引擎是否启动"),
            hint=hint_base + "；端点 404 ⇒ 网关版本不含该路由",
        )
    data = envelope_data(result.payload)
    data = data if isinstance(data, dict) else {}
    tool = str(data.get("tool") or "")
    packages = data.get("packages")
    count = len(packages) if isinstance(packages, list) else int(data.get("count") or 0)
    degraded = bool(data.get("degraded"))
    python = str(data.get("python") or "")
    evidence = {"tool": tool, "packages": count, "degraded": degraded, "python": python}
    if degraded or tool not in ("uv", "pip"):
        return Check(
            id="a",
            title=title,
            status=FAIL,
            detail=f"tool={tool or '缺失'}，degraded={degraded}，packages={count}"
            + (f"，tool_reason={preview(str(data.get('tool_reason') or ''), 160)}" if data.get("tool_reason") else ""),
            hint=(
                "运行时装包工具不可用：重建产物应随带 resources/uv/<platform>/uv（或用 CHIRON_UV_BIN 指定）；"
                "引擎侧会先试 uv 再试 pip，两者都没有才退到 metadata（只读）"
            ),
            evidence=evidence,
        )
    if count <= 0:
        return Check(
            id="a",
            title=title,
            status=FAIL,
            detail=f"tool={tool} 但 packages 为空（python={python or '未知'}）",
            hint="引擎列出的包清单为空：确认引擎跑的是自带 venv（看 python 字段），而不是裸系统解释器",
            evidence=evidence,
        )
    return Check(
        id="a",
        title=title,
        status=PASS,
        detail=f"tool={tool}，packages={count}" + (f"，python={python}" if python else ""),
        evidence=evidence,
    )


def judge_isolation(result: HttpResult, require_restricted: bool = True) -> Check:
    title = "隔离档位（/v1/system/isolation）"
    hint_base = (
        "看 python-engine/app/isolation/__init__.py::status 与 internal/api/routes_proxy.go 的 "
        "isoP 路由；restricted 档依赖提权助手（GET/POST /v1/system/isolation/helper，"
        "启用会弹一次 UAC）"
    )
    if not result.ok:
        return Check(
            id="b",
            title=title,
            status=FAIL,
            detail=_http_failure(result, "取决于引擎是否启动"),
            hint=hint_base,
        )
    data = envelope_data(result.payload)
    if not isinstance(data, dict) or not data.get("effective") or not data.get("requested"):
        return Check(
            id="b",
            title=title,
            status=FAIL,
            detail=f"响应缺 effective/requested：{preview(json.dumps(data, ensure_ascii=False) if data is not None else 'null', 200)}",
            hint="网关透传的引擎响应形状变了（契约见 docs/desktop-local/contracts.md）；先确认引擎版本与网关一致",
        )

    requested = str(data.get("requested"))
    effective = str(data.get("effective"))
    floor = str(data.get("floor") or "")
    degraded = bool(data.get("degraded"))
    below_floor = bool(data.get("below_floor"))
    reasons = data.get("reasons")
    unavailable = data.get("unavailable_reasons")
    unavailable = unavailable if isinstance(unavailable, dict) else {}
    restricted_reason = str(unavailable.get("restricted") or "").strip()
    selectable = data.get("selectable") if isinstance(data.get("selectable"), list) else []

    problems: list[str] = []
    if effective != requested:
        problems.append(f"被降级：requested={requested} → effective={effective}")
    if below_floor:
        problems.append(f"effective={effective} 低于安全底线 floor={floor or '未知'}")
    if restricted_reason and require_restricted:
        problems.append(f"restricted 不可用：{restricted_reason}")

    detail = (
        f"requested={requested}，effective={effective}"
        + (f"，floor={floor}" if floor else "")
        + f"，degraded={degraded}，selectable={selectable}"
    )
    if reasons:
        detail += f"，reasons={preview(json.dumps(reasons, ensure_ascii=False), 160)}"
    if unavailable:
        detail += f"，unavailable_reasons={preview(json.dumps(unavailable, ensure_ascii=False), 200)}"

    evidence = {
        "requested": requested,
        "effective": effective,
        "floor": floor,
        "degraded": degraded,
        "below_floor": below_floor,
        "selectable": selectable,
        "unavailable_reasons": unavailable,
    }

    if problems:
        return Check(
            id="b",
            title=title,
            status=FAIL,
            detail="；".join(problems) + " | " + detail,
            hint=hint_base,
            evidence=evidence,
            notes=["restricted 不可用时其余档位仍可正常工作；补上提权助手即可消除本项 FAIL"],
        )
    notes = []
    if restricted_reason:
        notes.append(
            f"restricted 不可用：{restricted_reason}（当前 requested={requested} 不受影响；"
            "按 --ignore-restricted 降为提示，启用提权助手可恢复该档位）"
        )
    return Check(id="b", title=title, status=PASS, detail=detail, evidence=evidence, notes=notes)


def judge_usage(result: HttpResult) -> Check:
    title = "计费用量（/v1/billing/usage）"
    hint_base = (
        "直查库：SELECT count(*), sum(input_tokens), sum(output_tokens) FROM usage_events "
        "WHERE created_at >= now() - interval '90 days'；再看 "
        "internal/api/billing_usage.go::usageDaily 的 COALESCE(SUM(...))::bigint 与 intOf 的 numeric 分支"
    )
    if not result.ok:
        return Check(
            id="c",
            title=title,
            status=FAIL,
            detail=_http_failure(result, "端点 404 ⇒ 网关版本不含 billing_usage.go"),
            hint=hint_base,
        )
    data = envelope_data(result.payload)
    data = data if isinstance(data, dict) else {}
    total_input = _as_int(data.get("total_input"))
    total_calls = _as_int(data.get("total_calls"))
    zero_token = _as_int(data.get("zero_token_events"))
    unpriced = _as_int(data.get("total_unpriced_calls"))
    period = data.get("period_days")
    evidence = {
        "total_input": total_input,
        "total_output": _as_int(data.get("total_output")),
        "total_calls": total_calls,
        "zero_token_events": zero_token,
        "total_unpriced_calls": unpriced,
        "period_days": period,
    }
    detail = (
        f"total_input={total_input}，total_calls={total_calls}，"
        f"zero_token_events={zero_token}，period_days={period}"
    )
    if total_input > 0:
        return Check(id="c", title=title, status=PASS, detail=detail, evidence=evidence)
    return Check(
        id="c",
        title=title,
        status=FAIL,
        detail=detail + " ⇒ total_input 恒为 0",
        hint="检查 SUM 聚合/重建版本：" + hint_base,
        evidence=evidence,
    )


def judge_price_coverage(result: HttpResult) -> Check:
    title = "价格覆盖率（/v1/admin/billing/price-coverage，仅提示）"
    if not result.ok:
        return Check(
            id="c2",
            title=title,
            status=INFO,
            detail="读不到：" + _http_failure(result, "不计 FAIL"),
            hint="internal/api/billing_price_coverage.go::GetPriceCoverage；503 表示价格查询失败而不是缺价",
        )
    data = envelope_data(result.payload)
    data = data if isinstance(data, dict) else {}
    unpriced = data.get("unpriced") if isinstance(data.get("unpriced"), list) else []
    listed = [
        f"{str(item.get('model') or '?')}({_as_int(item.get('calls'))} 次)"
        for item in unpriced[:8]
        if isinstance(item, dict)
    ]
    coverage = data.get("coverage")
    detail = (
        f"coverage={coverage}，total_models={data.get('total_models')}，"
        f"unpriced_models={data.get('unpriced_models')}"
    )
    if listed:
        detail += "，未定价：" + "、".join(listed)
        if len(unpriced) > len(listed):
            detail += f"（另有 {len(unpriced) - len(listed)} 个）"
    return Check(
        id="c2",
        title=title,
        status=INFO,
        detail=detail,
        hint="补价格入口：" + str(data.get("prices_entry_url") or "/billing/prices"),
        evidence={
            "coverage": coverage,
            "total_models": data.get("total_models"),
            "unpriced_models": data.get("unpriced_models"),
            "unpriced": [item.get("model") for item in unpriced if isinstance(item, dict)][:20],
        },
    )


def judge_shares(result: HttpResult) -> tuple[Check, str]:
    title = "分享链接（/v1/shares）"
    hint = (
        "分享行由 internal/api/share.go 写入 conversation_shares（user_id + 未撤销 + 未过期）；"
        "列表为空时先在界面里分享一次会话"
    )
    if not result.ok:
        return (
            Check(id="d", title=title, status=FAIL, detail=_http_failure(result, "端点 404 ⇒ 路由未注册"), hint=hint),
            "",
        )
    data = envelope_data(result.payload)
    items = data.get("items") if isinstance(data, dict) else None
    items = items if isinstance(items, list) else []
    if not items:
        return (
            Check(
                id="d",
                title=title,
                status=SKIP,
                detail="没有有效分享，跳过匿名访问页断言",
                hint="要覆盖这一项：在界面里分享一条会话后重跑",
            ),
            "",
        )
    first = items[0] if isinstance(items[0], dict) else {}
    token = str(first.get("share_id") or "").strip()
    detail = f"共 {len(items)} 条，取样 share_id={token[:8]}…" if token else f"共 {len(items)} 条但首条缺 share_id"
    return (
        Check(
            id="d",
            title=title,
            status=PASS if token else FAIL,
            detail=detail,
            hint="" if token else "列表项缺 share_id，前端取不到可打开的链接（internal/api/share.go::List）",
            evidence={"count": len(items), "sample_share_id_prefix": token[:8]},
        ),
        token,
    )


def judge_share_page(result: HttpResult) -> Check:
    title = "分享页（匿名 GET /s/<token>）"
    if not result.ok:
        return Check(
            id="d2",
            title=title,
            status=FAIL,
            detail=_http_failure(result, "404 常见于未托管前端静态物"),
            hint=(
                "看 internal/api/web_static.go（WEB_ROOT/静态目录）与打包产物是否含 index.html；"
                "网关日志里 `SPA hosting enabled` 一行是判据"
            ),
        )
    body = result.text or ""
    marker = next((m for m in SPA_MARKERS if m in body), "")
    if not marker:
        return Check(
            id="d2",
            title=title,
            status=FAIL,
            detail=f"HTTP {result.status} 但响应里没有 SPA 挂载点（前 120 字符：{preview(body, 120)}）",
            hint="静态目录指错了（可能回了目录列表或别的页面）；对照 frontend-vue/index.html 的 <div id=\"app\">",
        )
    return Check(
        id="d2",
        title=title,
        status=PASS,
        detail=f"HTTP {result.status}，含 {marker}；响应长度 {len(body)}",
        evidence={"marker": marker, "bytes": len(body)},
    )


def judge_subagent_runs(result: HttpResult) -> Check:
    title = "子 Agent 路由（/v1/subagent/runs）"
    if result.status == 404:
        return Check(
            id="e",
            title=title,
            status=FAIL,
            detail="HTTP 404：路由未注册",
            hint="internal/api/routes_system.go 里的 subagent runs 组；网关版本可能不含该功能",
        )
    if result.error:
        return Check(
            id="e",
            title=title,
            status=FAIL,
            detail="请求失败：" + preview(result.error),
            hint="看网关日志与 /ready",
        )
    data = envelope_data(result.payload)
    runs = data.get("runs") if isinstance(data, dict) else None
    runs = runs if isinstance(runs, list) else []
    return Check(
        id="e",
        title=title,
        status=SKIP if not runs else PASS,
        detail=(
            "路由在册，无历史 run（实际派发需用户在界面触发一次子 Agent）"
            if not runs
            else f"路由在册，历史 run {len(runs)} 条（source={data.get('source') if isinstance(data, dict) else '未知'}）"
        ),
        hint="" if runs else "要覆盖派发链路：在界面里让主 Agent 派一个子 Agent，再重跑本脚本",
        evidence={"runs": len(runs)},
    )


def judge_models(result: HttpResult, default_model: str = "") -> Check:
    title = "模型列表（/v1/models）"
    if not result.ok:
        return Check(
            id="e2",
            title=title,
            status=FAIL,
            detail=_http_failure(result, "取决于库与 provider 配置"),
            hint="internal/api/model_discovery.go::ListModelsForUser；库里 llm_models 需有 enabled 行",
        )
    data = envelope_data(result.payload)
    models = data.get("models") if isinstance(data, dict) else None
    models = models if isinstance(models, list) else []
    names = [str(m.get("name") or "") for m in models if isinstance(m, dict)]
    detail = f"models={len(models)}，default_model={default_model or '未设置（引擎兜底 deepseek-chat）'}"
    if names[:3]:
        detail += "，示例：" + "、".join(names[:3])
    evidence = {"count": len(models), "default_model": default_model, "sample": names[:10]}
    if not models:
        return Check(
            id="e2",
            title=title,
            status=FAIL,
            detail=detail,
            hint=(
                "一个模型都没有 ⇒ 对话必然起不来：看「模型」页与 GET /v1/admin/models，"
                "确认 provider key 可用、llm_models 有 enabled 行"
            ),
            evidence=evidence,
        )
    return Check(id="e2", title=title, status=PASS, detail=detail, evidence=evidence)


def judge_diagnostics(result: HttpResult) -> Check:
    title = "诊断摘要（/v1/admin/diagnostics/summary）"
    if not result.ok:
        return Check(
            id="f",
            title=title,
            status=INFO,
            detail="读不到：" + _http_failure(result, "端点 404 ⇒ 网关版本不含 diagnostics_summary.go"),
            hint="internal/api/diagnostics_summary.go；引擎不可达时各项应为 unknown 而不是 500",
        )
    data = envelope_data(result.payload)
    data = data if isinstance(data, dict) else {}
    checks = data.get("checks") if isinstance(data.get("checks"), list) else []
    rows, masked = [], []
    for item in checks:
        if not isinstance(item, dict):
            continue
        key = str(item.get("key") or "")
        label = str(item.get("title") or key or "?")
        rows.append(f"{label}={item.get('status')}")
        if key and set(key) == {"*"}:
            masked.append(label)
    summary = "，".join(rows) if rows else "（无检查项）"
    detail = f"整体 status={data.get('status')}，counts={data.get('counts')}；{summary}"
    notes = []
    if masked:
        notes.append(
            "响应脱敏中间件把 checks[].key 改成了 ********（internal/api/sanitize_response.go 的 "
            "SensitiveFields 含 'key' 子串匹配，/v1/admin/ 在脱敏白名单内）⇒ 前端无法按 key 映射图标/跳转"
        )
    worst = str(data.get("status") or "")
    if worst in ("warn", "error"):
        notes.append(
            f"诊断整体为 {worst}：逐项结论见上（warn/unknown 多为「没配」或「看不见」，不等于重建坏了）"
        )
    return Check(
        id="f",
        title=title,
        status=INFO,
        detail=detail,
        evidence={
            "status": worst,
            "counts": data.get("counts"),
            "checks": [
                {"title": c.get("title"), "key": c.get("key"), "status": c.get("status")}
                for c in checks
                if isinstance(c, dict)
            ],
        },
        notes=notes,
    )


def _as_int(value: Any) -> int:
    if isinstance(value, bool):
        return int(value)
    try:
        return int(value)
    except (TypeError, ValueError):
        return 0




@dataclass
class ArtifactProbe:

    resources_dir: str = ""
    xerj_path: str = ""
    xerj_size: int = 0
    xerj_executable: bool = False
    browsers_root: str = ""
    browsers_variants: list[str] = field(default_factory=list)
    other_platform_keys: list[str] = field(default_factory=list)


def _platform_key() -> str:
    system = platform.system().lower()
    machine = platform.machine().lower()
    arch = "arm64" if machine in ("arm64", "aarch64") else "x64"
    if system == "windows":
        return f"win32-{arch}"
    if system == "darwin":
        return f"darwin-{arch}"
    if system == "linux":
        return f"linux-{arch}"
    return ""


def _is_executable(path: Path) -> bool:
    if not path.is_file():
        return False
    if os.name == "nt":
        return path.suffix.lower() in (".exe", ".com", ".bat", ".cmd")
    try:
        return bool(path.stat().st_mode & 0o111)
    except OSError:
        return False


def probe_artifacts(resources_dir: str, platform_key: str = "") -> ArtifactProbe:
    key = (platform_key or "").strip() or _platform_key()
    root = Path(resources_dir).expanduser() if resources_dir else None
    probe = ArtifactProbe(resources_dir=str(root or ""))
    if root is None:
        return probe

    exe_name = "xerj.exe" if os.name == "nt" else "xerj"
    xerj = root / "xerj" / key / exe_name if key else root / "xerj" / exe_name
    probe.xerj_path = str(xerj)
    try:
        if xerj.is_file():
            probe.xerj_size = xerj.stat().st_size
            probe.xerj_executable = _is_executable(xerj)
    except OSError:
        pass

    browsers = root / "playwright-browsers"
    probe.browsers_root = str(browsers)
    try:
        if browsers.is_dir():
            scoped = browsers / key if key else browsers
            probe.browsers_variants = sorted(
                p.name for p in scoped.iterdir() if p.is_dir() and p.name.startswith("chromium")
            )
            if key:
                probe.other_platform_keys = sorted(
                    p.name for p in browsers.iterdir() if p.is_dir() and p.name != key
                )
    except OSError:
        pass
    return probe


def judge_artifacts(probe: ArtifactProbe, platform_key: str = "") -> Check:
    title = "打包产物（resources/）"
    key = (platform_key or "").strip() or _platform_key()
    if not probe.resources_dir:
        return Check(
            id="g",
            title=title,
            status=SKIP,
            detail="未指定 --resources，跳过产物断言",
            hint=(
                "指向安装包的 resources/ 目录，例如 "
                "--resources \"<安装目录>/resources\"（便携版取 win-unpacked/resources）"
            ),
            evidence={"platform_key": key},
        )

    if not Path(probe.resources_dir).is_dir():
        return Check(
            id="g",
            title=title,
            status=FAIL,
            detail=f"resources 目录不存在：{probe.resources_dir}",
            hint="路径拼错，或这次根本没有产出安装目录（--dir 未执行）",
            evidence={"resources_dir": probe.resources_dir, "platform_key": key},
        )

    problems: list[str] = []
    notes: list[str] = []

    if not probe.xerj_size:
        problems.append(f"缺 xerj 二进制（{probe.xerj_path}）")
    elif not probe.xerj_executable:
        problems.append(f"xerj 存在但不可执行（{probe.xerj_path}）")
    elif probe.xerj_size < 1024:
        problems.append(f"xerj 体积异常（{probe.xerj_size} 字节，疑似下载中断的残留）")

    if not probe.browsers_variants:
        problems.append(f"平台键 {key or '(未知)'} 下没有 chromium-* 目录（{probe.browsers_root}）")
    if probe.other_platform_keys:
        notes.append(
            f"存在其他平台的产物目录：{', '.join(probe.other_platform_keys)}"
            "（交叉打包时正常；本机构建则说明平台键判错）"
        )

    evidence = {
        "resources_dir": probe.resources_dir,
        "platform_key": key,
        "xerj": {"path": probe.xerj_path, "size": probe.xerj_size, "executable": probe.xerj_executable},
        "browsers": {"root": probe.browsers_root, "variants": probe.browsers_variants},
    }
    if problems:
        return Check(
            id="g",
            title=title,
            status=FAIL,
            detail="；".join(problems),
            hint=(
                "先跑 `npm run prepare:xerj` 与 `npm run prepare:browsers`，再重新打包；"
                "都不缺的话看 frontend-vue/electron-builder.yml 的 extraResources 条目是否被删"
            ),
            evidence=evidence,
            notes=notes,
        )
    return Check(
        id="g",
        title=title,
        status=PASS,
        detail=f"xerj {probe.xerj_size} 字节；chromium {', '.join(probe.browsers_variants)}",
        evidence=evidence,
        notes=notes,
    )




def summarize(checks: list[Check]) -> dict[str, int]:
    counts = {status: 0 for status in _STATUS_ORDER}
    for check in checks:
        counts[check.status if check.status in counts else INFO] += 1
    return counts


def exit_code(checks: list[Check]) -> int:
    return 1 if any(c.status == FAIL for c in checks) else 0


def build_report(checks: list[Check], meta: dict[str, Any]) -> dict[str, Any]:
    counts = summarize(checks)
    return {
        "generated_at": datetime.now(UTC).isoformat(timespec="seconds"),
        "ok": exit_code(checks) == 0,
        "counts": counts,
        "meta": meta,
        "checks": [c.as_dict() for c in checks],
    }


def render_text(report: dict[str, Any]) -> str:
    lines: list[str] = []
    meta = report.get("meta") or {}
    lines.append("重建后自动验收（本地模式）")
    lines.append(
        f"  base_url={meta.get('base_url', '')}  runtime-state={meta.get('runtime_state_path', '')}"
    )
    if meta.get("fatal"):
        lines.append(f"  致命：{meta['fatal']}")
    lines.append("")
    width = max([len(c["id"]) for c in report["checks"]] + [2])
    for check in report["checks"]:
        lines.append(f"[{check['status']:<4}] {check['id']:<{width}} {check['title']}")
        if check.get("detail"):
            lines.append(f"         {check['detail']}")
        if check.get("hint") and check["status"] in (FAIL, SKIP):
            lines.append(f"         next: {check['hint']}")
        for note in check.get("notes") or []:
            lines.append(f"         note: {note}")
    counts = report["counts"]
    lines.append("")
    lines.append(
        f"汇总：PASS={counts.get(PASS, 0)}  FAIL={counts.get(FAIL, 0)}  "
        f"SKIP={counts.get(SKIP, 0)}  INFO={counts.get(INFO, 0)}"
    )
    failed = [f"{c['id']} {c['title']}" for c in report["checks"] if c["status"] == FAIL]
    if failed:
        lines.append("FAIL 项：" + "、".join(failed))
    lines.append("结论：" + _verdict(report))
    return "\n".join(lines)


def _verdict(report: dict[str, Any]) -> str:
    counts = report.get("counts") or {}
    if counts.get(FAIL, 0) == 0:
        return "通过（无 FAIL）"
    kind = str((report.get("meta") or {}).get("fatal_kind") or "")
    if kind in ("unreachable", "session", "state"):
        return "环境不具备：先让桌面应用正常起来（不是重建缺陷，退出码 2）"
    return "存在 FAIL，重建不可验收"



Transport = Callable[[Request, float], HttpResult]


def urllib_transport(request: Request, timeout: float) -> HttpResult:
    req = urllib.request.Request(
        request.url, data=request.body, headers=request.headers, method=request.method
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read()
            status = resp.status
    except urllib.error.HTTPError as exc:
        raw = exc.read()
        status = exc.code
    except (urllib.error.URLError, TimeoutError, OSError) as exc:
        reason = getattr(exc, "reason", exc)
        return HttpResult(status=None, error=f"{type(exc).__name__}: {reason}")
    text = raw.decode("utf-8", errors="replace")
    try:
        payload = json.loads(text)
    except json.JSONDecodeError:
        payload = None
    return HttpResult(status=status, payload=payload, text=text)


def _call(transport: Transport, request: Request, timeout: float) -> HttpResult:
    try:
        return transport(request, timeout)
    except Exception as exc:  # noqa: BLE001 - 任何 transport 异常都要变成一条 FAIL，而不是栈回溯
        return HttpResult(status=None, error=f"{type(exc).__name__}: {exc}")


def run_checks(
    transport: Transport,
    state: dict[str, Any],
    base_url: str,
    timeout: float = DEFAULT_TIMEOUT,
    require_restricted: bool = True,
    resources_dir: str = "",
) -> tuple[list[Check], dict[str, Any]]:
    meta: dict[str, Any] = {
        "runtime_state_path": state.get("path", ""),
        "gateway_port": state.get("gatewayPort"),
        "engine_port": state.get("enginePort"),
        "base_url": base_url,
    }
    checks: list[Check] = [judge_state(state)]

    probe = probe_artifacts(resources_dir)
    checks.append(judge_artifacts(probe))
    meta["resources_dir"] = probe.resources_dir

    ready = _call(transport, build_request(base_url, "/ready"), min(timeout, 10.0))
    checks.append(judge_ready(ready))
    meta["ready"] = ready.status
    if not ready.ok:
        meta["fatal_kind"] = "unreachable" if ready.status is None else "unhealthy"
        meta["fatal"] = (
            "网关端口连不上：桌面应用没在运行，或 runtime-state.json 已过期"
            if ready.status is None
            else "本地栈起来了但 /ready 未通过：这是重建缺陷，不是环境问题"
        )
        return checks, meta

    session_result = _call(transport, build_session_request(base_url), timeout)
    checks.append(judge_session(session_result))
    token = pick_token(session_result.payload) if session_result.ok else ""
    if not token:
        meta["fatal_kind"] = "session"
        meta["fatal"] = "换不到 owner 会话：后续断言无意义（鉴权/loopback 闸门先修）"
        return checks, meta
    secrets = (token,)

    deps = _call(transport, build_request(base_url, "/v1/admin/deps/list", token=token), max(timeout, DEPS_TIMEOUT))
    checks.append(judge_deps(deps))

    isolation = _call(transport, build_request(base_url, "/v1/system/isolation", token=token), timeout)
    checks.append(judge_isolation(isolation, require_restricted=require_restricted))

    (usage_check, coverage_check) = _judge_billing(transport, base_url, token, timeout)
    checks.extend([usage_check, coverage_check])

    checks.extend(_judge_shares(transport, base_url, token, timeout))
    checks.extend(_judge_subagent(transport, base_url, token, timeout))
    checks.append(judge_diagnostics(
        _call(transport, build_request(base_url, "/v1/admin/diagnostics/summary", token=token), max(timeout, 60.0))
    ))

    for check in checks:
        _scrub(check, secrets)
    return checks, meta


def _judge_billing(
    transport: Transport, base_url: str, token: str, timeout: float
) -> tuple[Check, Check]:
    usage = _call(
        transport,
        build_request(base_url, "/v1/billing/usage?range=90d&days=90", token=token),
        timeout,
    )
    coverage = _call(
        transport, build_request(base_url, "/v1/admin/billing/price-coverage", token=token), timeout
    )
    return judge_usage(usage), judge_price_coverage(coverage)


def _judge_shares(
    transport: Transport, base_url: str, token: str, timeout: float
) -> list[Check]:
    listed = _call(transport, build_request(base_url, "/v1/shares", token=token), timeout)
    list_check, share_token = judge_shares(listed)
    out = [list_check]
    if not share_token:
        return out
    page = _call(transport, build_page_request(base_url, share_token), timeout)
    out.append(judge_share_page(page))
    return out


def _judge_subagent(
    transport: Transport, base_url: str, token: str, timeout: float
) -> list[Check]:
    probe_session = "verify-no-such-session"
    runs = _call(
        transport,
        build_request(base_url, f"/v1/subagent/runs?session_id={probe_session}", token=token),
        timeout,
    )
    out = [judge_subagent_runs(runs)]

    models = _call(transport, build_request(base_url, "/v1/models", token=token), timeout)
    default_model = ""
    settings = _call(
        transport, build_request(base_url, "/v1/admin/settings?category=python", token=token), timeout
    )
    if settings.ok:
        default_model = pick_default_model(settings.payload)
    out.append(judge_models(models, default_model))
    return out


def _scrub(check: Check, secrets: Any) -> None:
    check.detail = redact(check.detail, secrets)
    check.hint = redact(check.hint, secrets)
    check.notes = [redact(n, secrets) for n in check.notes]
    for key, value in list(check.evidence.items()):
        if isinstance(value, str):
            check.evidence[key] = redact(value, secrets)




def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="verify-after-build",
        description="重建后自动验收：对着已启动的桌面本地栈逐项断言（P0-1）",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog=(
            "退出码：0=无 FAIL，1=有 FAIL，2=环境不具备（状态文件/就绪/会话）。\n"
            "token 只活在内存里，任何输出都不会打印它。"
        ),
    )
    parser.add_argument("--runtime-state", metavar="PATH", help="runtime-state.json 路径（默认从 APPDATA 推）")
    parser.add_argument("--base-url", metavar="URL", help="直接指定网关基址，跳过状态文件的端口解析")
    parser.add_argument("--json", action="store_true", help="输出机器可读 JSON（stdout 只有 JSON）")
    parser.add_argument("--timeout", type=float, default=DEFAULT_TIMEOUT, help=f"单请求超时秒（默认 {DEFAULT_TIMEOUT:g}）")
    parser.add_argument(
        "--ignore-restricted",
        action="store_true",
        help="本机不打算启用 restricted 档时把该项降为 INFO（默认按任务要求给 FAIL）",
    )
    parser.add_argument(
        "--resources",
        metavar="DIR",
        default="",
        help="安装包的 resources/ 目录；给出后追加产物断言（g），缺省则该项 SKIP",
    )
    return parser


def _utf8_stdout() -> None:
    for stream in (sys.stdout, sys.stderr):
        try:
            stream.reconfigure(encoding="utf-8", errors="replace")
        except (AttributeError, ValueError):
            pass


def main(
    argv: list[str] | None = None,
    transport: Transport | None = None,
    env: dict[str, str] | None = None,
) -> int:
    args = build_parser().parse_args(argv)
    _utf8_stdout()
    transport = transport or urllib_transport

    def emit(report: dict[str, Any], code: int) -> int:
        if args.json:
            text = json.dumps(report, ensure_ascii=False, indent=2)
        else:
            text = render_text(report)
        print(text)
        return code

    state_path = resolve_runtime_state_path(args.runtime_state, env)
    try:
        state = load_runtime_state(state_path)
    except StateError as exc:
        report = build_report(
            [Check(id="0a", title="runtime-state 可读", status=FAIL, detail=str(exc), hint="启动桌面应用后重跑")],
            {"runtime_state_path": state_path, "fatal": str(exc), "fatal_kind": "state", "base_url": args.base_url or ""},
        )
        return emit(report, 2)

    base_url = str(args.base_url or "").strip() or build_base_url(state["gatewayPort"])
    checks, meta = run_checks(
        transport,
        state,
        base_url,
        timeout=args.timeout,
        require_restricted=not args.ignore_restricted,
        resources_dir=args.resources,
    )
    report = build_report(checks, meta)
    return emit(report, _exit_for(checks, meta))


def _exit_for(checks: list[Check], meta: dict[str, Any]) -> int:
    if meta.get("fatal_kind") in ("unreachable", "session"):
        return 2
    return exit_code(checks)


if __name__ == "__main__":
    raise SystemExit(main())
