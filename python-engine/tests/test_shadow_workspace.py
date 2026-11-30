"""影子工作区：创建、diff、apply、密钥脱敏。"""

from __future__ import annotations

import shutil
import subprocess
from pathlib import Path

import pytest

from app.isolation_policy import CredentialPolicy
from app.shadow import manager
from app.shadow.paths import shadow_worktree


def _git(repo: Path, *args: str) -> None:
    subprocess.run(["git", *args], cwd=repo, check=True, capture_output=True)


@pytest.fixture()
def repo(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    if shutil.which("git") is None:
        pytest.skip("git not available")
    repo = tmp_path / "repo"
    repo.mkdir()
    _git(repo, "init", "-q")
    _git(repo, "config", "user.email", "test@example.invalid")
    _git(repo, "config", "user.name", "test")
    (repo / "a.txt").write_text("a1\n", encoding="utf-8")
    (repo / "sub").mkdir()
    (repo / "sub" / "b.txt").write_text("b1\n", encoding="utf-8")
    (repo / ".gitignore").write_text("node_modules/\n.env\n", encoding="utf-8")
    (repo / "node_modules").mkdir()
    (repo / "node_modules" / "x.js").write_text("x\n", encoding="utf-8")
    (repo / ".env").write_text("SECRET=real-value\nOTHER=keep\n", encoding="utf-8")
    _git(repo, "add", ".gitignore", "a.txt", "sub/b.txt")
    _git(repo, "commit", "-qm", "init")
    # 用户未提交改动与未跟踪文件：影子必须原样带上
    (repo / "a.txt").write_text("a2-dirty\n", encoding="utf-8")
    (repo / "c.txt").write_text("c-new\n", encoding="utf-8")
    monkeypatch.setenv("CHIRON_SHADOW_ROOT", str(tmp_path / "shadows"))
    return repo


@pytest.fixture(autouse=True)
def _no_runtime_handles(monkeypatch: pytest.MonkeyPatch) -> None:
    async def _noop() -> None:
        return None

    monkeypatch.setattr(manager, "_reset_runtime_handles", _noop)
    manager._active_turns.clear()
    yield
    manager._active_turns.clear()


async def test_shadow_create_status_and_apply(repo: Path) -> None:
    shadow = await manager.ensure_shadow(
        repo, "p1", credential_policy=CredentialPolicy.STANDARD
    )
    assert (shadow / "a.txt").read_text(encoding="utf-8") == "a2-dirty\n"
    assert (shadow / "c.txt").read_text(encoding="utf-8") == "c-new\n"
    assert (shadow / ".env").read_text(encoding="utf-8") == "SECRET=real-value\nOTHER=keep\n"
    assert not (shadow / "node_modules" / "x.js").exists()
    status = await manager.status(repo, "p1")
    assert status["state"] == "ready"
    assert status["changes"] == {"modified": 0, "added": 0, "deleted": 0, "sensitive": 0}

    (shadow / "a.txt").write_text("agent\n", encoding="utf-8")
    (shadow / "agent.txt").write_text("new\n", encoding="utf-8")
    (shadow / "sub" / "b.txt").unlink()
    status = await manager.status(repo, "p1")
    assert status["state"] == "dirty"
    assert status["changes"] == {"modified": 1, "added": 1, "deleted": 1, "sensitive": 0}

    result = await manager.apply_shadow(
        repo, "p1", credential_policy=CredentialPolicy.STANDARD, allow_delete=True
    )
    assert result["ok"], result
    assert (repo / "a.txt").read_text(encoding="utf-8") == "agent\n"
    assert (repo / "agent.txt").read_text(encoding="utf-8") == "new\n"
    assert not (repo / "sub" / "b.txt").exists()
    assert (await manager.status(repo, "p1"))["state"] == "ready"


async def test_isolated_credentials_mask_shadow_secrets(repo: Path) -> None:
    await manager.rebuild_shadow(
        repo, "p2", credential_policy=CredentialPolicy.ISOLATED
    )
    shadow = shadow_worktree("p2")
    env_text = (shadow / ".env").read_text(encoding="utf-8")
    assert "real-value" not in env_text
    assert "SECRET=[redacted]" in env_text
    assert "OTHER=[redacted]" in env_text


async def test_drift_conflict_aborts_without_writing(repo: Path) -> None:
    shadow = await manager.ensure_shadow(
        repo, "p3", credential_policy=CredentialPolicy.STANDARD
    )
    (shadow / "a.txt").write_text("agent\n", encoding="utf-8")
    # 用户在真实项目里同时改了同一文件 → apply 必须中止，且不写入
    (repo / "a.txt").write_text("user\n", encoding="utf-8")
    result = await manager.apply_shadow(
        repo, "p3", credential_policy=CredentialPolicy.STANDARD
    )
    assert result["ok"] is False
    assert "a.txt" in result["conflicts"]
    assert (repo / "a.txt").read_text(encoding="utf-8") == "user\n"


async def test_apply_refuses_while_turn_active(repo: Path) -> None:
    shadow = await manager.ensure_shadow(
        repo, "p4", credential_policy=CredentialPolicy.STANDARD
    )
    (shadow / "a.txt").write_text("agent\n", encoding="utf-8")
    manager.mark_turn_active("p4")
    try:
        result = await manager.apply_shadow(
            repo, "p4", credential_policy=CredentialPolicy.STANDARD
        )
        assert result["ok"] is False
        assert result["error"] == "shadow_busy"
        discarded = await manager.discard_shadow(repo, "p4")
        assert discarded["ok"] is False
    finally:
        manager.mark_turn_inactive("p4")
    result = await manager.apply_shadow(
        repo, "p4", credential_policy=CredentialPolicy.STANDARD
    )
    assert result["ok"], result
