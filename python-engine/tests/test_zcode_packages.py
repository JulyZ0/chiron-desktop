"""ZCode 插件包加载器：许可证门禁、哈希校验与技能接线。"""

from __future__ import annotations

import json
from pathlib import Path

from app.plugins import zcode_packages as zp
from app.skill.skillmd import iter_skill_dirs, load_skill_dir
from app.skill.store import SCOPE_BUILTIN, SkillStore


def test_manifest_has_expected_packages() -> None:
    packages = {pkg.name: pkg for pkg in zp.load_packages()}

    assert {"visualize", "design", "skill-creator"} <= set(packages)
    for name in ("visualize", "design", "skill-creator"):
        assert packages[name].loadable, f"{name} 应可加载：{packages[name].load_error}"
        assert packages[name].license_status == "ok"

    # office 四件套被许可证门禁挡住：保留描述，但不进入运行面。
    for name in ("pdf", "documents", "presentations", "spreadsheets"):
        assert name in packages
        assert not packages[name].loadable
        assert packages[name].license_status == "blocked"
        assert packages[name].blocked_reason


def test_bundled_skill_roots_parse() -> None:
    names: set[str] = set()
    for root in zp.enabled_skill_roots():
        for skill_dir in iter_skill_dirs(root):
            names.add(load_skill_dir(skill_dir).name)

    assert {"visualize", "design", "skill-creator"} <= names
    assert not ({"pdf", "docx", "pptx", "xlsx"} & names)


def test_skill_store_lists_bundled_skills(tmp_path, monkeypatch) -> None:
    monkeypatch.setenv("SKILL_STORE_PATH", str(tmp_path / "store"))
    monkeypatch.delenv("CHIRON_BUILTIN_SKILLS_PATH", raising=False)

    names = {
        skill.name
        for skill in SkillStore(tenant_id=0, user_id="").list()
        if skill.scope == SCOPE_BUILTIN
    }
    assert {"visualize", "design", "skill-creator"} <= names


def _write_package(
    root: Path, name: str, version: str, *, hash_ok: bool
) -> None:
    package = root / name / version
    (package / ".zcode-plugin").mkdir(parents=True)
    (package / ".zcode-plugin" / "plugin.json").write_text(
        json.dumps({"name": name, "version": version}), encoding="utf-8"
    )
    (package / "skills" / name).mkdir(parents=True)
    (package / "skills" / name / "SKILL.md").write_text(
        f"---\nname: {name}\ndescription: demo\n---\n\nbody\n",
        encoding="utf-8",
    )
    digest = zp.tree_hash(package)
    manifest = {
        "schema_version": 1,
        "plugins": [
            {
                "name": name,
                "version": version,
                "license": "MIT",
                "license_status": "ok",
                "tier": "skill",
                "path": f"{name}/{version}",
                "skills": "skills",
                "commands": None,
                "mcp": None,
                "ui": None,
                "sha256": digest if hash_ok else "deadbeef",
            }
        ],
    }
    (root / "manifest.json").write_text(json.dumps(manifest), encoding="utf-8")


def test_bad_hash_fails_closed(tmp_path, monkeypatch) -> None:
    root = tmp_path / "bundled"
    root.mkdir()
    _write_package(root, "demo", "0.1.0", hash_ok=False)
    monkeypatch.setenv(zp.BUNDLED_PLUGINS_ENV, str(root))

    packages = zp.load_packages(root)
    assert len(packages) == 1
    assert not packages[0].loadable
    assert "sha256 mismatch" in packages[0].load_error
    assert zp.enabled_skill_roots(root) == []


def test_env_override_loads_temp_package(tmp_path, monkeypatch) -> None:
    root = tmp_path / "bundled"
    root.mkdir()
    _write_package(root, "demo", "0.1.0", hash_ok=True)
    monkeypatch.setenv(zp.BUNDLED_PLUGINS_ENV, str(root))

    roots = zp.enabled_skill_roots(root)
    assert roots
    names = {
        load_skill_dir(skill_dir).name
        for skill_root in roots
        for skill_dir in iter_skill_dirs(skill_root)
    }
    assert names == {"demo"}
