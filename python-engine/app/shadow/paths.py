"""影子工作区路径解析。

影子放在**用户沙箱根**的 ``shadows/`` 下，而不是 ``workspace/`` 内：

```
SANDBOX_ROOT/{tenant}/{user}/
  ├─ workspace/            # 画布/无项目会话、.tmp（语义不变）
  └─ shadows/{project_id}/ # 项目影子
       ├─ worktree/        # git worktree，Agent 的活动根
       ├─ meta.json
       ├─ manifest.json
       └─ journal/
```

不塞进 ``workspace/`` 的理由：画布会话的 ``safe_join`` 以 ``workspace`` 为边界，
影子若在里面，画布会话就能读到别的项目。``CHIRON_SHADOW_ROOT`` 可覆盖根目录。
"""

from __future__ import annotations

import hashlib
import os
import re
from pathlib import Path

_SAFE_COMPONENT = re.compile(r"[^A-Za-z0-9_.-]+")


def shadow_root() -> Path:
    env = (os.environ.get("CHIRON_SHADOW_ROOT") or "").strip()
    if env:
        return Path(env).expanduser().resolve()
    from app.tools.sandbox import get_sandbox_dir

    return (get_sandbox_dir() / "shadows").resolve()


def safe_component(value: str) -> str:
    raw = (value or "").strip() or "default"
    cleaned = _SAFE_COMPONENT.sub("_", raw)[:80].strip("._-") or "default"
    if cleaned != raw:
        digest = hashlib.sha256(raw.encode("utf-8")).hexdigest()[:12]
        cleaned = f"{cleaned}-{digest}"
    return cleaned


def project_shadow_dir(project_id: str) -> Path:
    return shadow_root() / safe_component(project_id)


def shadow_worktree(project_id: str) -> Path:
    return project_shadow_dir(project_id) / "worktree"


def shadow_meta_path(project_id: str) -> Path:
    return project_shadow_dir(project_id) / "meta.json"


def shadow_manifest_path(project_id: str) -> Path:
    return project_shadow_dir(project_id) / "manifest.json"


def shadow_journal_dir(project_id: str) -> Path:
    return project_shadow_dir(project_id) / "journal"
