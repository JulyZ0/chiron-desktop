from __future__ import annotations

import enum
import json
import logging
import os
import sys
from dataclasses import dataclass, field
from typing import Any

from app.isolation import win

logger = logging.getLogger(__name__)

LEVEL_ENV = "SANDBOX_ISOLATION_LEVEL"
ALLOW_DOWNGRADE_ENV = "SANDBOX_ISOLATION_ALLOW_DOWNGRADE"


class Level(enum.StrEnum):

    NONE = "none"
    JOB = "job"
    LOW_IL = "low_il"
    CONTAINER = "container"

    @property
    def rank(self) -> int:
        return _ORDER.index(self)


_ORDER = [
    Level.NONE,
    Level.JOB,
    Level.LOW_IL,
    Level.CONTAINER,
]

DEFAULT_LEVEL = Level.LOW_IL

FLOOR_LEVEL = Level.LOW_IL


def parse_level(value: str | None, *, default: Level = DEFAULT_LEVEL) -> Level:
    if not value or not value.strip():
        return default
    raw = value.strip().lower()
    removed = {"restricted": Level.LOW_IL, "appcontainer": Level.LOW_IL}
    if raw in removed:
        logger.warning(
            "isolation level %r has been removed; falling back to %s",
            raw,
            removed[raw].value,
        )
        return removed[raw]
    try:
        return Level(raw)
    except ValueError:
        allowed = ", ".join(lv.value for lv in _ORDER)
        raise ValueError(f"invalid isolation level {value!r}; allowed: {allowed}") from None


def configured_level() -> Level:
    if _runtime_override is not None:
        return _runtime_override
    raw = os.getenv(LEVEL_ENV)
    if raw:
        try:
            return parse_level(raw)
        except ValueError as exc:
            raise RuntimeError(str(exc)) from exc
    try:
        from app.config import settings

        raw = getattr(settings, "sandbox_isolation_level", "") or ""
        return parse_level(raw)
    except Exception:  # noqa: BLE001 — 配置不可读时用默认
        return DEFAULT_LEVEL


_runtime_override: Level | None = None

_runtime_acknowledged: bool = False


def runtime_override() -> Level | None:
    return _runtime_override


def runtime_acknowledged() -> bool:
    return _runtime_acknowledged


def set_runtime_level(level: Level, *, acknowledge_below_floor: bool = False) -> Level | None:
    global _runtime_override, _runtime_acknowledged
    previous = _runtime_override
    _runtime_override = level
    _runtime_acknowledged = bool(acknowledge_below_floor)
    logger.info(
        "isolation level overridden at runtime: %s -> %s%s",
        previous,
        level,
        "（已确认低于安全底线）" if _runtime_acknowledged else "",
    )
    return previous


def clear_runtime_level() -> Level | None:
    global _runtime_override, _runtime_acknowledged
    previous = _runtime_override
    _runtime_override = None
    _runtime_acknowledged = False
    if previous is not None:
        logger.info("isolation level runtime override cleared (was %s)", previous)
    return previous


def downgrade_allowed() -> bool:
    v = (os.getenv(ALLOW_DOWNGRADE_ENV) or "").strip().lower()
    if v in ("1", "true", "yes", "on"):
        return True
    if v in ("0", "false", "no", "off"):
        return False
    try:
        from app.config import settings

        return bool(getattr(settings, "sandbox_isolation_allow_downgrade", False))
    except Exception:  # noqa: BLE001
        return False


@dataclass
class IsolationDecision:

    requested: Level
    effective: Level
    reasons: list[str] = field(default_factory=list)
    below_floor: bool = False
    user_selected: bool = False

    @property
    def degraded(self) -> bool:
        return self.effective.rank < self.requested.rank

    def describe(self) -> str:
        if not self.degraded:
            return f"isolation={self.effective.value}"
        detail = "; ".join(self.reasons) or "原因未知"
        return f"isolation={self.effective.value}（请求 {self.requested.value}，降级: {detail}）"


def _probe_safely(probe: Any, label: str) -> bool:
    try:
        return bool(probe())
    except Exception as exc:  # noqa: BLE001 — 见 docstring：探测失败 = 该档不可用
        logger.warning("isolation probe %s failed: %s", label, exc)
        return False


def resolve_level(requested: Level | None = None) -> IsolationDecision:
    want = requested or configured_level()
    reasons: list[str] = []
    user_selected = False

    if want is Level.CONTAINER:
        from app.isolation import kiri

        if win.IS_WINDOWS:
            return IsolationDecision(
                want,
                Level.NONE,
                ["Windows 的 Kiri 通过命名管道提供 Docker API，本版未实现该驱动"],
                below_floor=True,
            )
        if kiri.available():
            return IsolationDecision(want, Level.CONTAINER, [])
        return IsolationDecision(
            want, Level.NONE, [kiri.unavailable_reason()], below_floor=True
        )

    if not win.IS_WINDOWS:
        return IsolationDecision(want, Level.NONE, ["非 Windows 平台；POSIX 走 setrlimit"])

    if want.rank < FLOOR_LEVEL.rank:
        if _runtime_override is want and (
            want.rank >= Level.JOB.rank or _runtime_acknowledged
        ):
            reasons.append(
                f"低于安全底线 {FLOOR_LEVEL.value} 的档位 {want.value} 已由用户显式选择"
                + ("（并已确认）" if _runtime_acknowledged else "")
            )
            user_selected = True
        elif _runtime_override is want:
            reasons.append(
                f"请求档位 {want.value} 低于安全底线 {FLOOR_LEVEL.value}，"
                "但未做显式确认，按底线执行"
            )
            want = FLOOR_LEVEL
        else:
            reasons.append(f"请求档位 {want.value} 低于安全底线 {FLOOR_LEVEL.value}，按底线执行")
            want = FLOOR_LEVEL

    if want.rank >= Level.JOB.rank and not _probe_safely(_probe_job, "job"):
        reasons.append("Job Object 不可用")
        return IsolationDecision(want, Level.NONE, reasons, below_floor=True)

    if want.rank >= Level.LOW_IL.rank and not _probe_safely(_probe_low_il, "low_il"):
        reasons.append("Low 完整性级别不可设置")
        return IsolationDecision(want, Level.JOB, reasons, below_floor=True)

    if want is Level.LOW_IL:
        labeled, lerr = _ensure_workspace_low_label(appcontainer_workspace())
        if not labeled:
            reasons.append(f"工作区无法打 Low 完整性标签: {lerr}")
            return IsolationDecision(want, Level.JOB, reasons, below_floor=True)

    return IsolationDecision(
        want,
        want,
        reasons,
        below_floor=want.rank < FLOOR_LEVEL.rank,
        user_selected=user_selected,
    )


_job_ok: bool | None = None
_low_il_ok: bool | None = None
_labeled_workspaces: set[str] = set()


def reset_probes() -> None:
    global _job_ok, _low_il_ok
    _job_ok = None
    _low_il_ok = None
    try:
        from app.isolation import kiri

        kiri.reset_probe()
    except Exception as exc:  # noqa: BLE001 — 运行时探测复位失败不影响其它档位
        logger.warning("kiri probe reset failed: %s", exc)


def _ensure_workspace_low_label(path: str) -> tuple[bool, str]:
    if not win.IS_WINDOWS:
        return True, ""
    if path in _labeled_workspaces:
        return True, ""
    import os as _os

    if not _os.path.isdir(path):
        try:
            _os.makedirs(path, exist_ok=True)
        except OSError as exc:
            return False, f"无法创建工作区 {path}: {exc}"
    cleaned, sids, cerr = win.remove_appcontainer_aces(path)
    if not cleaned:
        return False, f"无法清理残留的 AppContainer 授权: {cerr}"
    ok, err = win.set_path_integrity(path)
    if not ok:
        granted, gerr = win.grant_current_user_full_control(path)
        if granted:
            ok, err = win.set_path_integrity(path)
        else:
            err = f"{err}；授权重试也失败: {gerr}"
    if ok:
        _labeled_workspaces.add(path)
    return ok, err


def _probe_job() -> bool:
    global _job_ok
    if _job_ok is None:
        job = win.JobObject()
        _job_ok = job.open()
        job.close()
    return _job_ok


def _probe_low_il() -> bool:
    global _low_il_ok
    if _low_il_ok is None:
        report = win.capability_report()
        _low_il_ok = bool(report.get("low_integrity"))
    return _low_il_ok


def appcontainer_workspace() -> str:
    try:
        from app.tools.sandbox import workspace_dir

        return str(workspace_dir())
    except Exception:  # noqa: BLE001
        return os.path.join(os.getcwd(), "workspace")



def child_applicable_level(level: Level) -> Level:
    return level


def apply_in_child(level: Level) -> None:
    applied = child_applicable_level(level)
    if applied.rank < Level.LOW_IL.rank or not win.IS_WINDOWS:
        return
    if not win.set_integrity_level(win.INTEGRITY_LOW):
        sys.stderr.write(
            "[isolation] FATAL: 无法把子进程降到 Low 完整性级别；"
            f"拒绝在未隔离状态下执行代码（level={level.value}）\n"
        )
        sys.stderr.flush()
        os._exit(9)



def child_launch_argv(
    decision: IsolationDecision,
    command: list[str],
) -> list[str]:
    if decision.effective.rank < Level.LOW_IL.rank:
        return list(command)
    if not command:
        return list(command)
    launcher = os.path.join(os.path.dirname(__file__), "_low_il_launcher.py")
    return [
        sys.executable,
        launcher,
        f"--level={decision.effective.value}",
        "--",
        *command,
    ]


def spawn_kwargs(decision: IsolationDecision) -> dict[str, Any]:
    _ = decision
    return {}


COMMAND_LIMITS = win.ResourceLimits(
    memory_bytes=2 * 1024**3,
    cpu_seconds=0,
    active_processes=64,
)

SHELL_LIMITS = win.ResourceLimits(
    memory_bytes=4 * 1024**3,
    cpu_seconds=0,
    active_processes=64,
)


def attach_job(
    proc: Any,
    limits: win.ResourceLimits | None = None,
    *,
    label: str = "",
) -> win.JobObject | None:
    try:
        return wrap_async_process(proc, resolve_level(), limits)
    except Exception as exc:  # noqa: BLE001 — 见 docstring：隔离失败不该阻断功能
        logger.warning("job object attach failed (%s): %s", label or "unknown", exc)
        return None


def wrap_async_process(
    proc: Any,
    decision: IsolationDecision,
    limits: win.ResourceLimits | None = None,
) -> win.JobObject | None:
    if decision.effective.rank < Level.JOB.rank or not win.IS_WINDOWS:
        return None
    job = win.JobObject(limits)
    if not job.open():
        return None
    pid = getattr(proc, "pid", None)
    if pid:
        job.assign(int(pid))
    return job


def require_or_raise(decision: IsolationDecision) -> None:
    if decision.below_floor and not decision.user_selected:
        raise RuntimeError(
            f"拒绝在没有隔离的档位下执行（安全底线 {FLOOR_LEVEL.value}）：{decision.describe()}。"
            "这一档不受 SANDBOX_ISOLATION_ALLOW_DOWNGRADE 影响 —— 该开关只放宽"
            "「稍弱的隔离」，不放宽「没有隔离」。修好机制后重启引擎；"
            "若确实要关闭隔离，请在设置页显式确认（该决定会写审计流水）。"
        )
    if decision.degraded and not downgrade_allowed():
        raise RuntimeError(
            f"拒绝在未达标的隔离下执行：{decision.describe()}。"
            f"修好机制，或显式设 {ALLOW_DOWNGRADE_ENV}=true 表示接受降级。"
        )


def record_level_change(
    *,
    action: str,
    requested: str,
    effective: str,
    previous: str | None,
    actor: str = "",
    reason: str = "",
) -> None:
    try:
        from app.audit_log import utc_timestamp
        from app.paths import log_dir as resolve_log_dir

        configured = ""
        data_root = ""
        try:
            from app.config import settings

            configured = getattr(settings, "log_dir", "")
            data_root = getattr(settings, "data_dir", "")
        except Exception:  # noqa: BLE001 — 配置不可读则用默认目录
            pass

        log_dir = resolve_log_dir(configured, data_root)

        log_dir.mkdir(parents=True, exist_ok=True)
        entry = {
            "ts": utc_timestamp(),
            "action": action,
            "requested": requested,
            "effective": effective,
            "previous": previous,
            "actor": actor,
            "reason": reason,
        }
        with (log_dir / "isolation_audit.jsonl").open("a", encoding="utf-8") as handle:
            handle.write(json.dumps(entry, ensure_ascii=False) + "\n")
    except Exception:  # noqa: BLE001 — 审计失败不影响档位变更
        logger.warning("isolation audit log write failed", exc_info=True)


def _level_executable(level: Level) -> bool:
    if level is Level.CONTAINER:
        from app.isolation import kiri

        return (not win.IS_WINDOWS) and kiri.available()
    if not win.IS_WINDOWS:
        return level is Level.NONE
    if level.rank < Level.JOB.rank:
        return True
    try:
        if level is Level.LOW_IL:
            return _probe_low_il()
        return _probe_job()
    except Exception as exc:  # noqa: BLE001 — 探测失败按"不可用"：宁可少列，也不要撒谎
        logger.warning("isolation probe failed for %s: %s", level.value, exc)
        return False


def _level_unavailable_reason(level: Level) -> str:
    if level is Level.CONTAINER:
        from app.isolation import kiri

        if win.IS_WINDOWS:
            return "Windows 的 Kiri 通过命名管道提供 Docker API，本版未实现该驱动"
        return kiri.unavailable_reason()
    if not win.IS_WINDOWS:
        return ""
    try:
        if level is Level.LOW_IL:
            return "Low 完整性级别不可设置"
        return "Job Object 不可用"
    except Exception:  # noqa: BLE001
        return ""


def _container_status() -> dict[str, Any]:
    try:
        from app.isolation import kiri

        return kiri.status()
    except Exception as exc:  # noqa: BLE001 — 状态查询失败不该让整页失败
        return {
            "version": "",
            "supported": False,
            "installed": False,
            "socket": "",
            "engine": None,
            "reason": f"运行时状态不可读：{exc}",
            "asset": None,
            "install_hint": "",
        }


def egress_capability(decision: IsolationDecision | None = None) -> dict[str, Any]:
    if decision is None:
        decision = resolve_level()
    enforced = decision.effective is Level.CONTAINER
    container_available = _probe_safely(
        lambda: _level_executable(Level.CONTAINER), "container"
    )
    if enforced:
        return {
            "level": "enforced",
            "effective_isolation": decision.effective.value,
            "container_available": container_available,
            "reason": "生效档位是 container：命令在 --network none 的一次性容器里执行",
        }
    if container_available:
        reason = (
            f"生效档位是 {decision.effective.value}，它不管网络；"
            "本机可用 container 档（切过去才有内核层边界）"
        )
    else:
        reason = (
            f"生效档位是 {decision.effective.value}，它不管网络；"
            "本机也没有可用的 container 档"
        )
    return {
        "level": "cooperative",
        "effective_isolation": decision.effective.value,
        "container_available": container_available,
        "reason": reason,
        "limitation": (
            "只约束通过工具闸门与子进程环境进行的联网"
            "（pip / npm / curl / git 等读环境变量的客户端）；直接 socket 连接不受限制"
        ),
    }


def status() -> dict[str, Any]:
    caps = win.capability_report()
    want = configured_level()
    decision = resolve_level(want)
    selectable = [lv for lv in _ORDER if _level_executable(lv)]
    selectable_values = [lv.value for lv in selectable]
    return {
        "requested": want.value,
        "effective": decision.effective.value,
        "degraded": decision.degraded,
        "floor": FLOOR_LEVEL.value,
        "below_floor": decision.below_floor,
        "user_selected": decision.user_selected,
        "reasons": decision.reasons,
        "downgrade_allowed": downgrade_allowed(),
        "selectable": selectable_values,
        "acknowledge_required": [
            lv.value for lv in selectable if lv.rank < Level.JOB.rank
        ],
        "unavailable_reasons": {
            lv.value: _level_unavailable_reason(lv)
            for lv in _ORDER
            if lv.value not in selectable_values
        },
        "capabilities": caps,
        "container": _container_status(),
        "egress": egress_capability(decision),
    }


def revoke_all() -> dict[str, Any]:
    out: dict[str, Any] = {"appcontainer_profile": "", "path_grants": [], "integrity_labels": []}

    ws = appcontainer_workspace()
    if win.IS_WINDOWS:
        ok, msg = win.set_path_integrity(ws, win.INTEGRITY_LABEL_MEDIUM)
        out["integrity_labels"].append(
            {"path": ws, "restored_to": "medium", "ok": ok, "message": msg}
        )
        _labeled_workspaces.discard(ws)

    name = win.appcontainer_name("default")
    ok, sid, _err = win.ensure_appcontainer(name)
    if ok and sid:
        rok, rmsg = win.remove_appcontainer_path(sid, ws)
        out["path_grants"].append({"path": ws, "removed": rok, "message": rmsg})
    dok, derr = win.delete_appcontainer(name)
    out["appcontainer_profile"] = "已删除" if dok else f"删除失败: {derr}"
    return out


__all__ = [
    "ALLOW_DOWNGRADE_ENV",
    "COMMAND_LIMITS",
    "DEFAULT_LEVEL",
    "FLOOR_LEVEL",
    "LEVEL_ENV",
    "SHELL_LIMITS",
    "IsolationDecision",
    "Level",
    "apply_in_child",
    "child_applicable_level",
    "child_launch_argv",
    "clear_runtime_level",
    "configured_level",
    "downgrade_allowed",
    "parse_level",
    "record_level_change",
    "require_or_raise",
    "reset_probes",
    "resolve_level",
    "revoke_all",
    "runtime_override",
    "set_runtime_level",
    "spawn_kwargs",
    "status",
    "wrap_async_process",
    "attach_job",
]
