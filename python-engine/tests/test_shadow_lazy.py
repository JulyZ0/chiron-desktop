"""用户态懒拷贝：创建成本、读穿透、shell 拒绝、物化出口。

四条契约：
1. 懒模式创建**不复制** tracked 文件：worktree 里没有它们，清单照样完整；
2. `status()` 不把未物化当成删除（`scan(fallback_root=...)`）；
3. 未物化的路径**读得到**（后端穿透到真实仓库），写入落影子；
4. shell 在懒模式下被拒绝并给出可执行出口；`materialize_all` 之后 shell 恢复。
"""

from __future__ import annotations

import asyncio
import subprocess
from pathlib import Path

import pytest

from app.isolation_policy import CredentialPolicy
from app.shadow import lazy, manager


def _git(cwd: Path, *args: str) -> None:
    subprocess.run(["git", "-C", str(cwd), *args], check=True, capture_output=True)


@pytest.fixture()
def project(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    root = tmp_path / "proj"
    (root / "src").mkdir(parents=True)
    _git(root, "init", "-q")
    _git(root, "config", "user.name", "T")
    _git(root, "config", "user.email", "t@example.com")
    (root / "src" / "app.py").write_text("print('base')\n", encoding="utf-8")
    (root / "README.md").write_text("# proj\n", encoding="utf-8")
    _git(root, "add", ".")
    _git(root, "commit", "-q", "-m", "init")
    monkeypatch.setenv("CHIRON_SHADOW_ROOT", str(tmp_path / "shadows"))
    monkeypatch.setenv("CHIRON_SHADOW_LAZY", "1")
    yield root
    manager._turn_owner.clear()


def _create(project: Path) -> Path:
    return asyncio.run(
        manager.ensure_shadow(project, "lz", credential_policy=CredentialPolicy.STANDARD)
    )


def test_lazy_creation_does_not_copy_tracked(project: Path) -> None:
    worktree = _create(project)
    meta = manager.load_meta("lz")
    assert meta and meta["mode"] == lazy.MODE_LAZY
    # tracked 文件不在影子目录里 —— 这就是省下来的复制
    assert not (worktree / "src" / "app.py").exists()
    assert (project / "src" / "app.py").exists()
    # 但清单是完整的（否则 diff 会把整树报成删除）
    status = asyncio.run(manager.status(project, "lz"))
    assert status["mode"] == lazy.MODE_LAZY
    assert status["changes"]["deleted"] == 0
    assert status["changes"]["modified"] == 0


def test_status_sees_shadow_edit_without_copying_others(project: Path) -> None:
    worktree = _create(project)
    (worktree / "src").mkdir(parents=True, exist_ok=True)
    (worktree / "src" / "app.py").write_text("print('changed')\n", encoding="utf-8")
    status = asyncio.run(manager.status(project, "lz"))
    assert status["changes"]["modified"] == 1
    assert status["change_list"][0]["path"] == "src/app.py"


def test_apply_writes_only_the_changed_file(project: Path) -> None:
    """懒模式下 apply 只搬改动文件：未物化的那些在真实仓库里本来就对。"""
    worktree = _create(project)
    (worktree / "src").mkdir(parents=True, exist_ok=True)
    (worktree / "src" / "app.py").write_text("print('changed')\n", encoding="utf-8")
    result = asyncio.run(manager.apply_shadow(project, "lz", skip_checkpoint=True))
    assert result["ok"] is True, result
    assert (project / "src" / "app.py").read_text(encoding="utf-8") == "print('changed')\n"
    # README 从未复制，也不该被"写回"成空
    assert (project / "README.md").read_text(encoding="utf-8") == "# proj\n"


def test_materialize_all_flips_mode_and_copies(project: Path) -> None:
    worktree = _create(project)
    result = manager.materialize_all(project, "lz")
    assert result["ok"] is True
    assert result["mode"] == lazy.MODE_FULL
    assert (worktree / "src" / "app.py").exists()
    assert (worktree / "README.md").exists()
    assert manager.load_meta("lz")["mode"] == lazy.MODE_FULL


def test_shell_denied_while_lazy(project: Path) -> None:
    """外部命令看不到未物化文件：明确拒绝，而不是让构建假失败。"""
    from app.tools import context as tool_context

    _create(project)
    token = tool_context._current_context.set(
        {"shadow_root": str(manager.shadow_worktree("lz")), "project_id": "lz"}
    )
    try:
        reason = lazy.shell_denial()
        assert reason and "shadow_lazy_shell" in reason
        # 物化之后放行
        manager.materialize_all(project, "lz")
        assert lazy.shell_denial() is None
    finally:
        tool_context._current_context.reset(token)


def test_shell_allowed_when_full_mode(project: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("CHIRON_SHADOW_LAZY", "0")
    from app.tools import context as tool_context

    _create(project)
    token = tool_context._current_context.set(
        {"shadow_root": str(manager.shadow_worktree("lz")), "project_id": "lz"}
    )
    try:
        assert lazy.shell_denial() is None
    finally:
        tool_context._current_context.reset(token)
