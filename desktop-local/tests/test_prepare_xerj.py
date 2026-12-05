"""``desktop-local/scripts/prepare_xerj.py`` 的单元测试。

**为什么这些用例值得写**：这个脚本决定安装包里那个 Xerj 二进制**是不是真的**，
以及**是不是给对了平台**。它出错的方式都很安静：

* 平台键拼错 → 打进包的是别的架构的二进制，运行时表现为"读只读检索节点时启动失败"；
* 下载中断留下 0 字节文件 → "存在"被当成"就位"，插件页写着内置、实际跑不起来；
* 每次都重下几十 MB → 不是错，但把每次打包都拖慢几十秒。

这些问题在构建期不红，就只能在用户机器上红，所以逻辑必须在这里钉住。

所有用例**不联网**：下载路径一律 monkeypatch 掉，只验证"该不该走到下载"。
"""

from __future__ import annotations

import importlib.util
import sys
import zipfile
from pathlib import Path

import pytest

SCRIPTS_DIR = Path(__file__).resolve().parents[1] / "scripts"


def _load_prepare_xerj():
    """``scripts/`` 不是包，按文件路径加载（与 ``test_prepare_uv.py`` 同法）。"""
    spec = importlib.util.spec_from_file_location("prepare_xerj", SCRIPTS_DIR / "prepare_xerj.py")
    assert spec and spec.loader
    module = importlib.util.module_from_spec(spec)
    sys.modules["prepare_xerj"] = module
    spec.loader.exec_module(module)
    return module


prepare_xerj = _load_prepare_xerj()


def _pin_windows(monkeypatch, *, cpu: str = "AMD64") -> None:
    """把平台钉成 Windows，让产物名可预测（默认平台键 win32-x64）。"""
    monkeypatch.setattr(prepare_xerj.platform, "system", lambda: "Windows")
    monkeypatch.setattr(prepare_xerj.platform, "machine", lambda: cpu)


def _forbid_download(monkeypatch) -> None:
    def _boom(*_args, **_kwargs):
        raise AssertionError("不该走到网络下载（本地源或跳过路径应已命中）")

    monkeypatch.setattr(prepare_xerj, "download_release", _boom)


# ---------------------------------------------------------------- 平台键


def test_platform_key_covers_every_release_target(monkeypatch):
    """六个平台键必须与 ``electron-builder`` 的 extraResources 目录同拼法。

    少一个平台 = 那个平台永远打不出包，而报错要到构建末期才出现。
    """
    cases = [
        ("Windows", "AMD64", "win32-x64"),
        ("Windows", "ARM64", "win32-arm64"),
        ("Darwin", "arm64", "darwin-arm64"),
        ("Darwin", "x86_64", "darwin-x64"),
        ("Linux", "x86_64", "linux-x64"),
        ("Linux", "aarch64", "linux-arm64"),
    ]
    for system, machine, expected in cases:
        monkeypatch.setattr(prepare_xerj.platform, "system", lambda s=system: s)
        monkeypatch.setattr(prepare_xerj.platform, "machine", lambda m=machine: m)
        assert prepare_xerj.platform_key() == expected, f"{system}/{machine}"


def test_platform_key_rejects_unsupported_cpu(monkeypatch):
    """不支持的 CPU 必须硬失败，而不是猜一个 x86_64 把错架构打进包。"""
    monkeypatch.setattr(prepare_xerj.platform, "system", lambda: "Windows")
    monkeypatch.setattr(prepare_xerj.platform, "machine", lambda: "sparc")
    with pytest.raises(SystemExit) as exc:
        prepare_xerj.platform_key()
    assert "unsupported CPU" in str(exc.value)


def test_platform_key_rejects_unsupported_os(monkeypatch):
    monkeypatch.setattr(prepare_xerj.platform, "system", lambda: "Plan9")
    monkeypatch.setattr(prepare_xerj.platform, "machine", lambda: "x86_64")
    with pytest.raises(SystemExit) as exc:
        prepare_xerj.platform_key()
    assert "unsupported OS" in str(exc.value)


# ---------------------------------------------------------------- 资产命名


def test_target_triple_matches_official_release_naming(monkeypatch):
    """资产名必须与 GitHub Release 的实际清单一致，否则下载必然 404。"""
    _pin_windows(monkeypatch)
    target, ext, exe = prepare_xerj.target_triple()
    assert (target, ext, exe) == ("x86_64-pc-windows-msvc", "zip", "xerj.exe")

    monkeypatch.setattr(prepare_xerj.platform, "system", lambda: "Linux")
    monkeypatch.setattr(prepare_xerj.platform, "machine", lambda: "x86_64")
    assert prepare_xerj.target_triple(libc="musl") == (
        "x86_64-unknown-linux-musl",
        "tar.gz",
        "xerj",
    )


def test_target_triple_rejects_bad_libc(monkeypatch):
    monkeypatch.setattr(prepare_xerj.platform, "system", lambda: "Linux")
    monkeypatch.setattr(prepare_xerj.platform, "machine", lambda: "x86_64")
    with pytest.raises(SystemExit) as exc:
        prepare_xerj.target_triple(libc="glibc")
    assert "musl" in str(exc.value)


# ---------------------------------------------------------------- 幂等跳过


def test_existing_binary_is_skipped_without_downloading(tmp_path, monkeypatch, capsys):
    """已有产物必须直接返回 0，不再联网重下几十 MB。"""
    _pin_windows(monkeypatch)
    _forbid_download(monkeypatch)

    target = tmp_path / "win32-x64" / "xerj.exe"
    target.parent.mkdir(parents=True)
    target.write_bytes(b"MZ existing")

    monkeypatch.setattr(sys, "argv", ["prepare_xerj.py", "--dest", str(tmp_path)])
    assert prepare_xerj.main() == 0
    assert "already present" in capsys.readouterr().out
    assert target.read_bytes() == b"MZ existing"


def test_zero_byte_binary_is_not_trusted(tmp_path, monkeypatch):
    """0 字节文件是"上次下载中断"的残留，必须重新就位。

    只判 ``exists()`` 会把这种残留打进包 —— 表现为"插件页写着内置、实际跑不起来"，
    而构建期一切正常。
    """
    _pin_windows(monkeypatch)
    _forbid_download(monkeypatch)

    target = tmp_path / "win32-x64" / "xerj.exe"
    target.parent.mkdir(parents=True)
    target.write_bytes(b"")

    source = tmp_path / "local-xerj.exe"
    source.write_bytes(b"MZ real")

    monkeypatch.setattr(
        sys, "argv", ["prepare_xerj.py", "--dest", str(tmp_path), "--source", str(source)]
    )
    assert prepare_xerj.main() == 0
    assert target.read_bytes() == b"MZ real"


def test_force_replaces_existing_binary(tmp_path, monkeypatch):
    """``--force`` 是版本升级的唯一显式开关：本地源必须覆盖旧产物。"""
    _pin_windows(monkeypatch)
    _forbid_download(monkeypatch)

    target = tmp_path / "win32-x64" / "xerj.exe"
    target.parent.mkdir(parents=True)
    target.write_bytes(b"MZ old-version")

    source = tmp_path / "local-xerj.exe"
    source.write_bytes(b"MZ new-version")

    monkeypatch.setattr(
        sys,
        "argv",
        ["prepare_xerj.py", "--dest", str(tmp_path), "--source", str(source), "--force"],
    )
    assert prepare_xerj.main() == 0
    assert target.read_bytes() == b"MZ new-version"


# ---------------------------------------------------------------- 失败路径


def test_missing_source_and_download_failure_returns_nonzero(tmp_path, monkeypatch):
    """既没有本地源、下载又失败时必须返回非零，让打包停下来。"""
    _pin_windows(monkeypatch)

    def _fail(*_args, **_kwargs):
        raise SystemExit("xerj checksum mismatch: expected aa, got bb")

    monkeypatch.setattr(prepare_xerj, "download_release", _fail)
    monkeypatch.setattr(
        prepare_xerj, "find_local_source", lambda _raw: None
    )

    monkeypatch.setattr(sys, "argv", ["prepare_xerj.py", "--dest", str(tmp_path)])
    assert prepare_xerj.main() == 1


def test_optional_mode_swallows_failure(tmp_path, monkeypatch):
    """``--optional`` 是给"本机不打算用 Xerj"的场景留的，失败不阻断打包。"""
    _pin_windows(monkeypatch)

    def _fail(*_args, **_kwargs):
        raise SystemExit("network down")

    monkeypatch.setattr(prepare_xerj, "download_release", _fail)
    monkeypatch.setattr(prepare_xerj, "find_local_source", lambda _raw: None)

    monkeypatch.setattr(
        sys, "argv", ["prepare_xerj.py", "--dest", str(tmp_path), "--optional"]
    )
    assert prepare_xerj.main() == 0


# ---------------------------------------------------------------- 解压安全


def test_extract_rejects_path_traversal(tmp_path):
    """压缩包里的 ``..`` 条目必须拒绝：它是构建机上的任意文件写入。"""
    archive = tmp_path / "evil.zip"
    with zipfile.ZipFile(archive, "w") as zf:
        zf.writestr("../../escape.exe", b"MZ evil")

    with pytest.raises(SystemExit) as exc:
        prepare_xerj._extract(archive, "zip", "xerj.exe", tmp_path / "out")
    assert "unsafe path" in str(exc.value)


def test_extract_reports_missing_binary(tmp_path):
    """压缩包里没有目标二进制时必须明确报错，不能空目录假装成功。"""
    archive = tmp_path / "xerj-1.0.0-x86_64-pc-windows-msvc.zip"
    with zipfile.ZipFile(archive, "w") as zf:
        zf.writestr("readme.txt", b"no binary here")

    with pytest.raises(SystemExit) as exc:
        prepare_xerj._extract(archive, "zip", "xerj.exe", tmp_path / "out")
    assert "not found inside" in str(exc.value)


def test_extract_lands_binary_at_flat_platform_path(tmp_path):
    """产物必须落在 ``<dest>/<platform>/xerj[.exe]`` —— extraResources 就是从这里取。"""
    archive = tmp_path / "xerj-1.0.0-x86_64-pc-windows-msvc.zip"
    with zipfile.ZipFile(archive, "w") as zf:
        zf.writestr("xerj-1.0.0-x86_64-pc-windows-msvc/xerj.exe", b"MZ nested")

    dest_dir = tmp_path / "win32-x64"
    result = prepare_xerj._extract(archive, "zip", "xerj.exe", dest_dir)

    assert result == dest_dir / "xerj.exe"
    assert result.read_bytes() == b"MZ nested"
