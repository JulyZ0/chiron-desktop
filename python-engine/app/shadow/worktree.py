"""用 git worktree 把真实项目投影成影子目录。

为什么不是全量复制：本机实测 1.6GB ``node_modules`` 用 robocopy 要 56s，而
88MB tracked 源码逐字节复制不到 1s。worktree 只复制源码/配置，``.git`` 历史仍
留在真实仓库里；影子里的 ``.git`` 是一个指向 ``<real>/.git/worktrees/...`` 的
小文件。

创建步骤（顺序有意为之）：

1. ``git worktree add --no-checkout``；
2. ``git read-tree HEAD`` 填索引（不填的话 status 全是 untracked）；
3. 按真实工作区**逐字节**复制 tracked 文件（避免 autocrlf 把 LF 变 CRLF）；
4. 复制 untracked 非 ignore 文件；
5. 选择性复制小型 ignored 配置（``.env`` 等）；
6. 用 tracked 的当前状态做一个 base commit，让 Agent 看到一个“干净的起点”。

``credential=isolated`` 时，密钥文件只写脱敏占位，真实值不进入影子。
"""

from __future__ import annotations

import logging
import os
import shutil
import subprocess
from collections.abc import Iterable
from pathlib import Path

from app.isolation_policy import CredentialPolicy, is_secret_path
from app.shadow import manifest as mf
from app.shadow.paths import shadow_manifest_path

logger = logging.getLogger(__name__)

UNTRACKED_MAX_BYTES = 64 * 1024 * 1024

#: 不允许进入 base commit 的 secret pathspec（避免把明文写进用户 .git 对象库）。
_SECRET_EXCLUDES: tuple[str, ...] = (
    ":(exclude,glob)**/.env",
    ":(exclude,glob)**/.env.*",
    ":(exclude,glob)**/.npmrc",
    ":(exclude,glob)**/.netrc",
    ":(exclude,glob)**/.ssh/**",
    ":(exclude,glob)**/.aws/**",
    ":(exclude,glob)**/.gnupg/**",
    ":(exclude,glob)**/id_rsa*",
    ":(exclude,glob)**/id_ed25519*",
    ":(exclude,glob)**/id_ecdsa*",
    ":(exclude,glob)**/id_dsa*",
    ":(exclude,glob)**/*.pem",
    ":(exclude,glob)**/*.key",
    ":(exclude,glob)**/*.p12",
    ":(exclude,glob)**/*.pfx",
)


class ShadowError(RuntimeError):
    """影子创建/操作失败；调用方按 fail-closed 处理。"""


def _git_env() -> dict[str, str]:
    allow = {"PATH", "SYSTEMROOT", "WINDIR", "COMSPEC", "TEMP", "TMP"}
    env = {key: value for key, value in os.environ.items() if key in allow}
    env.update(
        {
            "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_CONFIG_GLOBAL": os.devnull,
            "GIT_TERMINAL_PROMPT": "0",
            "GIT_OPTIONAL_LOCKS": "0",
            "GIT_LFS_SKIP_SMUDGE": "1",
            "GIT_ALLOW_PROTOCOL": "",
        }
    )
    return env


def _git(
    cwd: Path,
    *args: str,
    timeout: int = 120,
    check: bool = True,
    extra_config: tuple[tuple[str, str], ...] = (),
) -> subprocess.CompletedProcess[bytes]:
    cmd = ["git", "-C", str(cwd)]
    for key, value in extra_config:
        cmd.extend(("-c", f"{key}={value}"))
    cmd.extend(args)
    proc = subprocess.run(
        cmd,
        cwd=str(cwd),
        env=_git_env(),
        capture_output=True,
        timeout=timeout,
    )
    if check and proc.returncode != 0:
        detail = proc.stderr.decode("utf-8", errors="replace").strip()
        raise ShadowError(f"git {' '.join(args)} failed: {detail or proc.returncode}")
    return proc


def repo_root(real_root: Path) -> Path:
    proc = _git(real_root, "rev-parse", "--show-toplevel", check=False)
    if proc.returncode != 0:
        raise ShadowError("project is not a git repository")
    raw = proc.stdout.decode("utf-8", errors="replace").strip()
    if not raw:
        raise ShadowError("git did not report a repository root")
    return Path(raw).resolve()


def require_repo_root(real_root: Path) -> None:
    root = repo_root(real_root)
    if os.path.normcase(str(root)) != os.path.normcase(str(Path(real_root).resolve())):
        raise ShadowError(
            "shadow mode requires the project root to be the git repository root; "
            "monorepo subdirectories are not supported in v1"
        )
    if not has_head(real_root):
        raise ShadowError("git repository has no commit yet; create an initial commit first")


def has_head(real_root: Path) -> bool:
    proc = _git(real_root, "rev-parse", "--verify", "--quiet", "HEAD", check=False)
    return proc.returncode == 0


def repo_state(real_root: Path) -> tuple[str, str]:
    """真实仓库此刻的 ``(head_sha, branch)``；``branch`` 空串表示 detached HEAD。

    apply 前用它对照 ``meta.base_head/base_branch``：文件内容可能碰巧没变，而用户在
    真实项目里已经切了分支/提交过 —— 那时"逐文件 hash 漂移检测"完全看不出来，
    改动会被应用到错误的上下文里。读不到时返回 ``("", "")``，由调用方按"无法校验"处理。
    """
    head = _git(real_root, "rev-parse", "HEAD", check=False)
    branch = _git(real_root, "rev-parse", "--abbrev-ref", "HEAD", check=False)
    head_sha = head.stdout.decode("ascii", errors="replace").strip() if head.returncode == 0 else ""
    branch_name = (
        branch.stdout.decode("utf-8", errors="replace").strip() if branch.returncode == 0 else ""
    )
    if branch_name == "HEAD":
        branch_name = ""
    return head_sha, branch_name


def _split_z(raw: bytes) -> list[str]:
    return [os.fsdecode(item) for item in raw.split(b"\0") if item]


def tracked_paths(real_root: Path) -> list[str]:
    return _split_z(_git(real_root, "ls-files", "-z").stdout)


def untracked_paths(real_root: Path) -> list[str]:
    return _split_z(
        _git(real_root, "ls-files", "--others", "--exclude-standard", "-z").stdout
    )


def _safe_source(real_root: Path, rel: str) -> Path | None:
    normalized = rel.replace("\\", "/").strip("/")
    if not normalized or normalized.startswith("../") or normalized == "..":
        return None
    candidate = real_root / normalized
    try:
        if not candidate.is_absolute():
            return None
        resolved = candidate.resolve()
    except OSError:
        return None
    try:
        resolved.relative_to(real_root.resolve())
    except ValueError:
        return None
    return resolved


def _copy_tracked(
    real_root: Path,
    worktree: Path,
    *,
    credential_policy: CredentialPolicy,
) -> tuple[int, int]:
    copied = skipped = 0
    for rel in tracked_paths(real_root):
        src = _safe_source(real_root, rel)
        dst = worktree / rel
        if src is None:
            continue
        try:
            if src.is_dir():
                # submodule / gitlink：v1 不展开（没有 git submodule update 的网络动作）
                skipped += 1
                continue
            if not src.exists():
                try:
                    dst.unlink()
                except FileNotFoundError:
                    pass
                continue
            if mf.copy_or_redact(src, dst, rel, credential_policy=credential_policy):
                copied += 1
            else:
                skipped += 1
        except OSError as exc:
            logger.warning("shadow copy tracked failed %s: %s", rel, exc)
            skipped += 1
    return copied, skipped


def _copy_untracked(
    real_root: Path,
    worktree: Path,
    *,
    credential_policy: CredentialPolicy,
) -> tuple[int, int]:
    copied = skipped = 0
    for rel in untracked_paths(real_root):
        if mf.is_noise(rel) or mf.is_ignored_config_name(rel):
            continue
        src = _safe_source(real_root, rel)
        if src is None or not src.is_file():
            continue
        try:
            if src.stat().st_size > UNTRACKED_MAX_BYTES:
                skipped += 1
                continue
            dst = worktree / rel
            if mf.copy_or_redact(src, dst, rel, credential_policy=credential_policy):
                copied += 1
            else:
                skipped += 1
        except OSError as exc:
            logger.warning("shadow copy untracked failed %s: %s", rel, exc)
            skipped += 1
    return copied, skipped


def _copy_ignored_configs(
    real_root: Path,
    worktree: Path,
    *,
    credential_policy: CredentialPolicy,
) -> tuple[int, int]:
    """复制小型 ignored 配置（.env 等），跳过所有噪声目录。

    不调用 ``git ls-files --ignored``：node_modules 可能有几十万条，列一遍就把
    创建时间吃掉了。直接 walk，噪声目录整棵剪掉。
    """
    copied = skipped = 0
    tracked = {rel.replace("\\", "/") for rel in tracked_paths(real_root)}
    for dirpath, dirnames, filenames in os.walk(real_root):
        current = Path(dirpath)
        try:
            rel_dir = current.relative_to(real_root).as_posix()
        except ValueError:
            continue
        rel_dir = "" if rel_dir == "." else rel_dir
        dirnames[:] = [name for name in dirnames if name not in mf.NOISE_DIRS]
        for name in filenames:
            rel = f"{rel_dir}/{name}" if rel_dir else name
            rel = rel.replace("\\", "/")
            if rel in tracked:
                continue
            if not mf.is_ignored_config_name(rel):
                continue
            src = current / name
            try:
                if not src.is_file() or src.stat().st_size > mf.IGNORED_CONFIG_MAX_BYTES:
                    skipped += 1
                    continue
                dst = worktree / rel
                if mf.copy_or_redact(src, dst, rel, credential_policy=credential_policy):
                    copied += 1
                else:
                    skipped += 1
            except OSError as exc:
                logger.warning("shadow copy ignored config failed %s: %s", rel, exc)
                skipped += 1
    return copied, skipped


def _base_commit(
    real_root: Path, worktree: Path, *, paths: Iterable[str] | None = None
) -> str:
    """把 tracked 的当前状态提交成影子 base commit。

    只 ``add -u`` 已跟踪文件：untracked / ignored 配置由 manifest 管理，不写进
    用户的 git 对象库；同时也排除了 secret pathspec，避免明文进 ``.git``。

    ``paths`` 非空时**只提交这些路径**（apply 之后用）：此前一次性提交全部 tracked
    变化，会把被 ``allow_delete=false`` 拦下的删除也吃进 HEAD —— 于是下一次 diff 的
    基准（manifest）与影子 HEAD 不一致，影子永远显示"有删除待应用"。
    """
    limited = [rel for rel in (paths or ()) if rel]
    pathspec = ["--", *(limited or ["."]), *_SECRET_EXCLUDES]
    add = _git(
        worktree,
        "add",
        "-u",
        *pathspec,
        check=False,
        extra_config=(("core.autocrlf", "false"), ("core.eol", "lf")),
    )
    if add.returncode != 0:
        detail = add.stderr.decode("utf-8", errors="replace").strip()
        # 空仓库 / 无可添加路径时 git 可能报 unmatched；不是创建失败。
        if "did not match any file" not in detail and "pathspec" not in detail.lower():
            raise ShadowError(f"git add for shadow base failed: {detail}")
    commit = _git(
        worktree,
        "commit",
        "--allow-empty",
        "--no-verify",
        "-q",
        "-m",
        "chiron shadow base",
        check=False,
        extra_config=(
            ("user.name", "Chiron"),
            ("user.email", "chiron@localhost"),
            ("core.hooksPath", os.devnull),
            ("commit.gpgSign", "false"),
            ("core.autocrlf", "false"),
            ("core.eol", "lf"),
        ),
    )
    if commit.returncode != 0:
        detail = commit.stderr.decode("utf-8", errors="replace").strip()
        raise ShadowError(f"git commit for shadow base failed: {detail}")
    proc = _git(worktree, "rev-parse", "HEAD")
    return proc.stdout.decode("ascii", errors="replace").strip()


def create_worktree(
    real_root: Path,
    worktree: Path,
    project_id: str,
    *,
    credential_policy: CredentialPolicy,
) -> dict[str, object]:
    """创建影子 worktree，返回可写入 meta 的字段。"""
    real_root = Path(real_root).resolve()
    require_repo_root(real_root)
    if worktree.exists():
        raise ShadowError(f"shadow worktree already exists: {worktree}")
    worktree.parent.mkdir(parents=True, exist_ok=True)

    original_head = _git(real_root, "rev-parse", "HEAD").stdout.decode("ascii").strip()
    branch = _git(real_root, "rev-parse", "--abbrev-ref", "HEAD", check=False).stdout.decode(
        "utf-8", errors="replace"
    ).strip()
    if branch == "HEAD":
        branch = ""

    add = _git(
        real_root,
        "worktree",
        "add",
        "--no-checkout",
        "--detach",
        str(worktree),
        "HEAD",
        check=False,
    )
    if add.returncode != 0:
        detail = add.stderr.decode("utf-8", errors="replace").strip()
        raise ShadowError(f"git worktree add failed: {detail}")

    read_tree = _git(worktree, "read-tree", "HEAD", check=False)
    if read_tree.returncode != 0:
        detail = read_tree.stderr.decode("utf-8", errors="replace").strip()
        raise ShadowError(f"git read-tree failed: {detail}")

    tracked_copied, tracked_skipped = _copy_tracked(
        real_root, worktree, credential_policy=credential_policy
    )
    untracked_copied, untracked_skipped = _copy_untracked(
        real_root, worktree, credential_policy=credential_policy
    )
    ignored_copied, ignored_skipped = _copy_ignored_configs(
        real_root, worktree, credential_policy=credential_policy
    )

    base_commit = _base_commit(real_root, worktree)

    tracked = tracked_paths(real_root)
    manifest = mf.scan(worktree, tracked)
    mf.save_manifest(shadow_manifest_path(project_id), manifest)

    return {
        "real_root": str(real_root),
        "worktree": str(worktree),
        "base_commit": base_commit,
        "base_head": original_head,
        "base_branch": branch,
        "strategy": "git-worktree",
        "credential_policy": credential_policy.value,
        "file_count": len(manifest.files),
        "copied": {
            "tracked": tracked_copied,
            "untracked": untracked_copied,
            "ignored": ignored_copied,
            "skipped": tracked_skipped + untracked_skipped + ignored_skipped,
        },
    }


def _rmtree(path: Path) -> None:
    def _onerror(func: object, target: str, _exc: object) -> None:
        try:
            os.chmod(target, 0o700)
            func(target)  # type: ignore[operator]
        except OSError:
            pass

    shutil.rmtree(path, onerror=_onerror)


def remove_worktree(real_root: Path | None, worktree: Path) -> None:
    """删除 worktree；真实仓库不可达时退回直接删目录，之后由 prune 清理。"""
    if real_root is not None:
        root = Path(real_root)
        if root.is_dir():
            _git(root, "worktree", "remove", "--force", str(worktree), check=False)
            _git(root, "worktree", "prune", check=False)
    if worktree.exists():
        _rmtree(worktree)
    # journal 不是用户数据，可安全删除
    journal = worktree.parent / "journal"
    if journal.exists():
        _rmtree(journal)


def refresh_secret_files(
    real_root: Path,
    worktree: Path,
    *,
    credential_policy: CredentialPolicy,
    tracked: Iterable[str] | None = None,
) -> int:
    """切换凭证策略后重新同步密钥文件（isolated→占位，standard→真实副本）。"""
    tracked_set = set(tracked if tracked is not None else tracked_paths(real_root))
    count = 0
    for dirpath, dirnames, filenames in os.walk(real_root):
        current = Path(dirpath)
        try:
            rel_dir = current.relative_to(real_root).as_posix()
        except ValueError:
            continue
        rel_dir = "" if rel_dir == "." else rel_dir
        dirnames[:] = [name for name in dirnames if name not in mf.NOISE_DIRS]
        for name in filenames:
            rel = f"{rel_dir}/{name}" if rel_dir else name
            rel = rel.replace("\\", "/")
            if not is_secret_path(rel):
                continue
            if rel not in tracked_set and not mf.is_ignored_config_name(rel):
                continue
            src = current / name
            try:
                if not src.is_file():
                    continue
                if mf.copy_or_redact(
                    src, worktree / rel, rel, credential_policy=credential_policy
                ):
                    count += 1
            except OSError as exc:
                logger.warning("shadow refresh secret failed %s: %s", rel, exc)
    return count
