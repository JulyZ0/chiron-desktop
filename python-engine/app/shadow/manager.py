"""影子工作区生命周期：创建、状态、应用、丢弃、重建。

一个项目一份影子（``shadows/{project_id}``），跨会话复用。并发由项目级
``asyncio.Lock`` 串行化：同一时刻只允许一个 Agent 回合/一次 apply 操作。
"""

from __future__ import annotations

import asyncio
import json
import logging
import os
import time
from pathlib import Path
from typing import Any

from app.isolation_policy import CredentialPolicy, is_secret_path
from app.shadow import manifest as mf
from app.shadow import worktree as wt
from app.shadow.apply import apply_changes
from app.shadow.paths import (
    project_shadow_dir,
    shadow_manifest_path,
    shadow_meta_path,
    shadow_worktree,
)

logger = logging.getLogger(__name__)

_locks: dict[str, asyncio.Lock] = {}
#: 正在使用影子的回合计数。apply/discard/rebuild 必须等所有回合退出，
#: 否则会删掉 Agent 正在写的目录。进程内即可：桌面端单引擎进程。
_active_turns: dict[str, int] = {}
#: 项目 → 占用它的会话 id。**回合级互斥**，不是文件级。
#:
#: 为什么需要：`write_claim` 只裁决"单个文件写"，管不住"两个会话同时在同一目录里
#: 跑 shell / 装依赖 / 跑测试"。此前 busy 只挡 apply/discard/rebuild，于是两个顶层
#: 回合可以同时往同一个影子里写 —— 一个在 apply、另一个还在写，或者两边各跑一次
#: `npm install` 把缓存搅坏。这里把"一个项目同一时刻只有一个会话在写"变成硬约束。
_turn_owner: dict[str, str] = {}


def claim_turn(project_id: str, session_id: str) -> str | None:
    """占用项目影子；成功返回 ``None``，被别的会话占着返回错误文本（fail-closed）。

    同一会话重复占用是幂等的（同一会话连发两轮不该互相阻塞）。
    """
    if not project_id:
        return None
    owner = _turn_owner.get(project_id)
    if owner and session_id and owner != session_id:
        return (
            "shadow_busy: this project's shadow workspace is in use by another session "
            f"({owner}). 影子同一时刻只允许一个会话写入 —— 请等那一轮结束，"
            "或在该会话里 apply/discard 之后再试"
        )
    _turn_owner[project_id] = session_id or owner or ""
    mark_turn_active(project_id)
    return None


def release_turn(project_id: str, session_id: str) -> None:
    """释放占用：只清理属于自己的那把锁。

    * 没占过（例如 claim 被别的会话挡下、或本回合不是影子模式）⇒ **不动计数**，
      否则会把别人的回合计数减掉，`busy` 就提前消失了；
    * 占着的是别的会话 ⇒ 同样不动 —— 释放不是"抢锁"。
    """
    if not project_id:
        return
    owner = _turn_owner.get(project_id)
    if owner is None:
        return
    if session_id and owner and owner != session_id:
        return
    _turn_owner.pop(project_id, None)
    mark_turn_inactive(project_id)


def shadow_unsupported_reason() -> str:
    """影子只在**本地单引擎进程**里有语义；不满足时返回原因（fail-closed）。

    为什么引擎侧也要判一遍：`workspace_mode` 是**全局设置**，Go 那边只对设备项目
    （`smProviderClient`）禁用了影子。团队/远程模式的服务端项目仍会走影子，而
    `SANDBOX_ROOT` 在多副本下"可能共享、也可能不共享"——影子目录不在共享卷上时，
    同一项目的不同回合落到不同副本就互相看不见，表现是"改动时有时无"。

    判据刻意保守（宁可拒绝）：

    * `ENGINE_REPLICA=true`（引擎池的额外副本）⇒ 直接拒绝；
    * 影子目录必须落在 `SANDBOX_ROOT` 之内（构造上成立，这里作为不变量校验）。

    Go 侧"团队模式整体禁用"仍是最终开关，这里挡住的是"配置漏了也不至于错得没边"。
    """
    try:
        from app.config import settings

        replica = bool(getattr(settings, "engine_replica", False))
    except Exception:  # noqa: BLE001 — 配置读不到时不额外拦
        replica = False
    if replica:
        return (
            "shadow mode is not available on a pooled engine replica "
            "(ENGINE_REPLICA=true): replicas may not share SANDBOX_ROOT, so the same "
            "project's shadow can be invisible to another replica. "
            "请把工作区模式切回 none"
        )
    return ""


def turn_owner(project_id: str) -> str:
    return _turn_owner.get(project_id, "")


def mark_turn_active(project_id: str) -> None:
    if not project_id:
        return
    _active_turns[project_id] = _active_turns.get(project_id, 0) + 1


def mark_turn_inactive(project_id: str) -> None:
    if not project_id:
        return
    remaining = _active_turns.get(project_id, 0) - 1
    if remaining > 0:
        _active_turns[project_id] = remaining
    else:
        _active_turns.pop(project_id, None)


def turn_active(project_id: str) -> bool:
    return _active_turns.get(project_id, 0) > 0


def _lock(project_id: str) -> asyncio.Lock:
    key = project_id or "default"
    lock = _locks.get(key)
    if lock is None:
        lock = asyncio.Lock()
        _locks[key] = lock
    return lock


def _norm_root(value: str | Path) -> str:
    try:
        return os.path.normcase(str(Path(value).resolve()))
    except OSError:
        return os.path.normcase(str(value))


def load_meta(project_id: str) -> dict[str, Any] | None:
    path = shadow_meta_path(project_id)
    try:
        raw = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    return raw if isinstance(raw, dict) else None


def _save_meta(project_id: str, meta: dict[str, Any]) -> None:
    path = shadow_meta_path(project_id)
    path.parent.mkdir(parents=True, exist_ok=True)
    raw = dict(meta)
    raw["updated_at"] = time.time()
    tmp = path.with_suffix(".json.tmp")
    tmp.write_text(json.dumps(raw, ensure_ascii=False, indent=2), encoding="utf-8")
    os.replace(tmp, path)


def _worktree_of(project_id: str, meta: dict[str, Any] | None = None) -> Path:
    raw = (meta or {}).get("worktree") if isinstance(meta, dict) else ""
    if raw:
        return Path(str(raw))
    return shadow_worktree(project_id)


def _tracked(real_root: Path) -> list[str]:
    try:
        return wt.tracked_paths(real_root)
    except Exception:  # noqa: BLE001 — 仓库暂不可读时清单按空 tracked 扫描
        return []


async def _reset_runtime_handles() -> None:
    """apply/discard/rebuild 前停掉持有旧影子 cwd 的 shell 与 LSP。"""
    try:
        from app.tools.terminal import _terminal

        await _terminal.close_all()
    except Exception as exc:  # noqa: BLE001
        logger.warning("shadow reset: persistent shell close failed: %s", exc)
    try:
        from app.tools.lsp.tools import manager as lsp_manager

        await lsp_manager().unload_all()
    except Exception as exc:  # noqa: BLE001
        logger.warning("shadow reset: LSP unload failed: %s", exc)


def repo_drift(real_root: Path, meta: dict[str, Any]) -> dict[str, str]:
    """真实仓库相对影子基线（``meta.base_head/base_branch``）漂移了没有。

    为什么不能只靠逐文件 hash：文件内容可能**碰巧没变**（用户只提交、只切分支、
    只 amend），drift 检测就完全看不出来，而 apply 会落到错误的上下文里 ——
    例如用户切到 release 分支后，影子里的改动被写进 release 的 worktree。

    返回 ``{字段: 说明}``；空 dict = 未漂移。读不到真实仓库状态时按"无法校验"
    处理（同样返回一项），因为"校验不了"和"校验通过"不是一回事。
    """
    head, branch = wt.repo_state(real_root)
    base_head = str(meta.get("base_head") or "")
    base_branch = str(meta.get("base_branch") or "")
    drift: dict[str, str] = {}
    if not head:
        drift["head"] = "cannot read the real repository HEAD (repo moved or not readable)"
        return drift
    if base_branch and branch and base_branch != branch:
        drift["branch"] = f"{base_branch} -> {branch}"
    if base_head and base_head != head:
        drift["head"] = f"{base_head[:12]} -> {head[:12]}"
    return drift


def _dirty_secret_paths(project_id: str, real_root: Path, worktree: Path) -> list[str]:
    """影子里有 Agent 改动（相对 base manifest）的密钥路径。"""
    base = mf.load_manifest(shadow_manifest_path(project_id))
    current = mf.scan(worktree, _tracked(real_root))
    return [change.path for change in mf.diff(base, current) if change.sensitive]


def _conflicts(real_root: Path, base: mf.Manifest, changes: list[mf.Change]) -> list[str]:
    conflicts: list[str] = []
    for change in changes:
        if change.sensitive:
            continue
        target = real_root / change.path
        try:
            real_hash = mf._sha256(target) if target.is_file() else None
        except OSError:
            real_hash = None
        old = base.files.get(change.path)
        if change.kind == "added":
            if target.exists():
                conflicts.append(change.path)
        elif change.kind == "modified" and old is not None:
            if real_hash != old.sha256:
                conflicts.append(change.path)
        elif change.kind == "deleted" and old is not None:
            if target.exists() and real_hash != old.sha256:
                conflicts.append(change.path)
    return conflicts


async def status(real_root: Path, project_id: str) -> dict[str, Any]:
    real_root = Path(real_root)
    meta = load_meta(project_id)
    if not meta:
        return {
            "state": "missing",
            "project_id": project_id,
            "real_root": str(real_root),
            "shadow_root": str(shadow_worktree(project_id)),
            "changes": {"modified": 0, "added": 0, "deleted": 0, "sensitive": 0},
            "change_list": [],
            "conflicts": [],
        }
    worktree = _worktree_of(project_id, meta)
    if not worktree.is_dir():
        return {
            "state": "missing",
            "project_id": project_id,
            "real_root": str(real_root),
            "shadow_root": str(worktree),
            "changes": {"modified": 0, "added": 0, "deleted": 0, "sensitive": 0},
            "change_list": [],
            "conflicts": [],
        }
    base = mf.load_manifest(shadow_manifest_path(project_id))
    tracked = _tracked(real_root)
    current = mf.scan(worktree, tracked)
    changes = mf.diff(base, current)
    conflicts = _conflicts(real_root, base, changes)
    counts = {
        "modified": sum(1 for item in changes if item.kind == "modified"),
        "added": sum(1 for item in changes if item.kind == "added"),
        "deleted": sum(1 for item in changes if item.kind == "deleted"),
        "sensitive": sum(1 for item in changes if item.sensitive),
    }
    return {
        "state": "dirty" if changes else "ready",
        "project_id": project_id,
        "real_root": str(real_root),
        "shadow_root": str(worktree),
        "strategy": meta.get("strategy", "git-worktree"),
        "base_commit": meta.get("base_commit", ""),
        "base_head": meta.get("base_head", ""),
        "base_branch": meta.get("base_branch", ""),
        "credential_policy": meta.get("credential_policy", "standard"),
        "created_at": meta.get("created_at", 0),
        "changes": counts,
        "change_list": [
            {
                "path": item.path,
                "kind": item.kind,
                "tracked": item.tracked,
                "sensitive": item.sensitive,
                "size": item.size,
            }
            for item in changes
        ],
        "conflicts": conflicts,
        # 真实仓库漂移：apply 会因此中止（除非 force）。放在 status 里让前端能在
        # 用户点"应用"之前就提示，而不是点完才发现。
        "repo_drift": repo_drift(real_root, meta),
        "turn_owner": turn_owner(project_id),
        "busy": _lock(project_id).locked() or turn_active(project_id),
    }


def _reconcile_credentials_locked(
    project_id: str,
    real_root: Path,
    worktree: Path,
    meta: dict[str, Any],
    credential_policy: CredentialPolicy,
) -> None:
    current = str(meta.get("credential_policy") or "standard")
    if current == credential_policy.value:
        return
    # 切换策略会**重写影子里的密钥文件**（standard→占位，isolated→真实值）。
    # 如果 Agent 已经改过这些文件，重写就是一次静默覆盖：用户看不到、也找不回。
    # 因此 dirty 时拒绝切换，让调用方先 apply/discard（显式二选一）。
    dirty_secrets = _dirty_secret_paths(project_id, real_root, worktree)
    if dirty_secrets:
        listed = ", ".join(dirty_secrets[:5])
        more = "" if len(dirty_secrets) <= 5 else f" 等 {len(dirty_secrets)} 个"
        raise wt.ShadowError(
            "shadow has pending edits to secret files ("
            f"{listed}{more}); switching credential policy would overwrite them — "
            "apply or discard the shadow first"
        )
    wt.refresh_secret_files(
        real_root,
        worktree,
        credential_policy=credential_policy,
        tracked=_tracked(real_root),
    )
    base = mf.load_manifest(shadow_manifest_path(project_id))
    scanned = mf.scan(worktree, _tracked(real_root))
    # 密钥文件的“基线”跟着当前策略走：切换策略本身不应被当成 Agent 改动。
    for rel in list(base.files) + list(scanned.files):
        if is_secret_path(rel):
            entry = scanned.files.get(rel)
            if entry is None:
                base.files.pop(rel, None)
            else:
                base.files[rel] = entry
    mf.save_manifest(shadow_manifest_path(project_id), base)
    meta["credential_policy"] = credential_policy.value
    _save_meta(project_id, meta)


def _create_locked(
    real_root: Path,
    project_id: str,
    credential_policy: CredentialPolicy,
) -> Path:
    shadow_dir = project_shadow_dir(project_id)
    worktree = shadow_worktree(project_id)
    if shadow_dir.exists():
        # 残留目录（meta 缺失/损坏）可以安全删除；它不是用户数据。
        wt.remove_worktree(real_root, worktree)
        try:
            import shutil

            shutil.rmtree(shadow_dir, ignore_errors=True)
        except OSError:
            pass
    info = wt.create_worktree(
        real_root,
        worktree,
        project_id,
        credential_policy=credential_policy,
    )
    meta = {
        "version": 1,
        "project_id": project_id,
        "state": "ready",
        "created_at": time.time(),
        **info,
    }
    _save_meta(project_id, meta)
    return worktree


async def ensure_shadow(
    real_root: Path,
    project_id: str,
    *,
    credential_policy: CredentialPolicy = CredentialPolicy.STANDARD,
) -> Path:
    """确保影子存在并返回 worktree；失败抛 ShadowError（调用方 fail-closed）。"""
    if not project_id:
        raise wt.ShadowError("shadow mode requires a project id")
    unsupported = shadow_unsupported_reason()
    if unsupported:
        raise wt.ShadowError(unsupported)
    real_root = Path(real_root).resolve()
    async with _lock(project_id):
        meta = load_meta(project_id)
        worktree = _worktree_of(project_id, meta)
        if meta and worktree.is_dir():
            if _norm_root(str(meta.get("real_root") or "")) != _norm_root(real_root):
                raise wt.ShadowError(
                    "shadow belongs to a different project root; discard or rebuild it first"
                )
            _reconcile_credentials_locked(
                project_id, real_root, worktree, meta, credential_policy
            )
            return worktree
        return await asyncio.to_thread(
            _create_locked, real_root, project_id, credential_policy
        )


async def apply_shadow(
    real_root: Path,
    project_id: str,
    *,
    credential_policy: CredentialPolicy = CredentialPolicy.STANDARD,
    allow_delete: bool = False,
    only_paths: list[str] | None = None,
    force: bool = False,
) -> dict[str, Any]:
    real_root = Path(real_root).resolve()
    async with _lock(project_id):
        meta = load_meta(project_id)
        worktree = _worktree_of(project_id, meta)
        if not meta or not worktree.is_dir():
            return {"ok": False, "error": "shadow_not_ready", "state": "missing"}
        if turn_active(project_id):
            return {"ok": False, "error": "shadow_busy"}
        if _norm_root(str(meta.get("real_root") or "")) != _norm_root(real_root):
            return {"ok": False, "error": "shadow_root_mismatch"}
        # 真实仓库在这期间切了分支/提交过？逐文件 hash 检查看不出来（内容可能没变），
        # 但"应用到哪个上下文"已经变了 ⇒ 默认中止，`force` 才是用户明确的"我知道"。
        drift = repo_drift(real_root, meta)
        if drift and not force:
            return {
                "ok": False,
                "error": "shadow_repo_drift",
                "drift": drift,
                "hint": (
                    "真实仓库的分支/HEAD 与影子基线不一致。请在真实项目里确认当前分支，"
                    "然后 discard 重建影子；或带 force=true 显式接受这个上下文"
                ),
            }
        # 安全不变量：影子创建时若是 isolated，apply 必须继续按 isolated 跳过密钥路径。
        # 否则调用方传 standard 就会把 `[redacted]` 占位写回真实 `.env`。
        meta_policy = str(meta.get("credential_policy") or "standard")
        if meta_policy == CredentialPolicy.ISOLATED.value:
            credential_policy = CredentialPolicy.ISOLATED
        await _reset_runtime_handles()
        base = mf.load_manifest(shadow_manifest_path(project_id))
        result = await asyncio.to_thread(
            apply_changes,
            real_root=real_root,
            worktree=worktree,
            project_id=project_id,
            base=base,
            credential_policy=credential_policy,
            allow_delete=allow_delete,
            only_paths=only_paths,
        )
        # **必须重新读盘**：`apply_changes` 自己会更新 meta 里的 base_commit，
        # 若拿手上这份旧 dict 回写（下方 `_save_meta`），新 base_commit 会被旧值覆盖，
        # 之后 `diff_file` 一直对着上一个提交做比较。
        fresh = load_meta(project_id) or meta
        fresh["state"] = "ready" if not result.conflicts and not result.errors else "dirty"
        head, branch = wt.repo_state(real_root)
        if head:
            # 漂移基线跟着本次 apply 走：用户之后在真实仓库里的提交不会再误报 drift。
            fresh["base_head"] = head
            fresh["base_branch"] = branch
        _save_meta(project_id, fresh)
        payload = result.as_dict()
        payload["ok"] = not result.errors and not result.conflicts
        if drift:
            payload["forced_drift"] = drift
        return payload


async def discard_shadow(real_root: Path, project_id: str) -> dict[str, Any]:
    real_root = Path(real_root).resolve()
    async with _lock(project_id):
        if turn_active(project_id):
            return {"ok": False, "error": "shadow_busy", "discarded": False}
        await _reset_runtime_handles()
        meta = load_meta(project_id)
        worktree = _worktree_of(project_id, meta)
        real = Path(str(meta.get("real_root") or real_root)) if meta else real_root
        await asyncio.to_thread(wt.remove_worktree, real, worktree)
        shadow_dir = project_shadow_dir(project_id)
        try:
            import shutil

            shutil.rmtree(shadow_dir, ignore_errors=True)
        except OSError:
            pass
        return {"ok": True, "discarded": True, "project_id": project_id}


async def rebuild_shadow(
    real_root: Path,
    project_id: str,
    *,
    credential_policy: CredentialPolicy = CredentialPolicy.STANDARD,
) -> Path:
    real_root = Path(real_root).resolve()
    async with _lock(project_id):
        unsupported = shadow_unsupported_reason()
        if unsupported:
            raise wt.ShadowError(unsupported)
        if turn_active(project_id):
            raise wt.ShadowError("shadow is busy: a turn is still running")
        await _reset_runtime_handles()
        meta = load_meta(project_id)
        worktree = _worktree_of(project_id, meta)
        await asyncio.to_thread(wt.remove_worktree, real_root, worktree)
        shadow_dir = project_shadow_dir(project_id)
        try:
            import shutil

            shutil.rmtree(shadow_dir, ignore_errors=True)
        except OSError:
            pass
        return await asyncio.to_thread(
            _create_locked, real_root, project_id, credential_policy
        )


async def active_root(real_root: Path, project_id: str, *, workspace_mode: str) -> str:
    """返回工具实际应该使用的根：shadow 就绪时是 worktree，否则真实项目根。"""
    if (workspace_mode or "").strip().lower() != "shadow":
        return str(real_root)
    meta = load_meta(project_id)
    worktree = _worktree_of(project_id, meta)
    if meta and worktree.is_dir():
        return str(worktree)
    return str(real_root)


def diff_file(real_root: Path, project_id: str, rel: str) -> dict[str, Any]:
    """返回单个文件的 unified diff（基于 base commit / 空文件）。"""
    import difflib

    meta = load_meta(project_id)
    worktree = _worktree_of(project_id, meta)
    if not meta or not worktree.is_dir():
        return {"error": "shadow_not_ready"}
    normalized = rel.replace("\\", "/").strip("/")
    if not normalized or normalized.startswith("../"):
        return {"error": "unsafe path"}
    current_path = worktree / normalized
    base_text = ""
    base_commit = str(meta.get("base_commit") or "")
    if base_commit:
        try:
            proc = wt._git(  # noqa: SLF001 — 同包内部复用受控 git 调用
                worktree,
                "show",
                f"{base_commit}:{normalized}",
                check=False,
            )
            if proc.returncode == 0:
                base_text = proc.stdout.decode("utf-8", errors="replace")
        except Exception:  # noqa: BLE001
            base_text = ""
    try:
        current_bytes = current_path.read_bytes() if current_path.is_file() else b""
    except OSError as exc:
        return {"error": str(exc)}
    if b"\0" in current_bytes or b"\0" in base_text.encode("utf-8", errors="replace"):
        return {"path": normalized, "binary": True, "diff": ""}
    current_text = current_bytes.decode("utf-8", errors="replace")
    diff = "".join(
        difflib.unified_diff(
            base_text.splitlines(keepends=True),
            current_text.splitlines(keepends=True),
            fromfile=f"a/{normalized}",
            tofile=f"b/{normalized}",
        )
    )
    return {
        "path": normalized,
        "binary": False,
        "diff": diff,
        "sensitive": is_secret_path(normalized),
    }
