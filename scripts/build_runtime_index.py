#!/usr/bin/env python3
"""从 `scripts/runtimes/manifest.yaml` 生成 `runtimes/index.json`。

设计要点
--------
1. **仓库里不放二进制**：清单只写"从哪来、要哪个版本"，二进制在 Release 附件上。
2. **sha256 不手抄**：由本脚本在下载（或读本地已下载文件）后计算。
   手抄 64 位哈希抄错一个字符，会让全线校验失败且极难定位。
3. **可离线**：`--vendor-dir` 指向已下载的目录时完全不联网；
   这既是 CI 的快速路径，也是内网镜像的做法。

用法
----
    python scripts/build_runtime_index.py --vendor-dir tmp/runtime-assets --out dist/runtimes/index.json
    python scripts/build_runtime_index.py --fetch --out dist/runtimes/index.json

`--fetch` 会真的下载（CI 用）；默认只读本地文件，缺文件就报错退出（fail-closed）。
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import sys
import urllib.request


# Windows CI 的 Python 默认 stdout 是 cp1252，中文 print 会直接
# UnicodeEncodeError 把脚本打成失败（本地 UTF-8 终端下看不出来）。
# 这里显式切到 UTF-8；workflow 里的 PYTHONUTF8=1 是第二道保险。
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
MANIFEST = os.path.join(ROOT, "scripts", "runtimes", "manifest.yaml")

# 极简 YAML 读取：只支持我们要用的子集（块状 map + 列表 + 标量）。
# 不引入 PyYAML：CI 里多一个依赖就多一个失败点，而这里需要的语法非常窄。
def parse_manifest(path: str) -> dict:
    with open(path, encoding="utf-8") as handle:
        lines = [line.rstrip("\n") for line in handle]

    root: dict = {}
    current_list: str | None = None
    current_item: dict | None = None
    for raw in lines:
        if not raw.strip() or raw.lstrip().startswith("#"):
            continue
        indent = len(raw) - len(raw.lstrip())
        text = raw.strip()

        if indent == 0:
            key, _, value = text.partition(":")
            key = key.strip()
            value = value.strip()
            if value:
                root[key] = parse_scalar(value)
                current_list = None
            else:
                root[key] = []
                current_list = key
            current_item = None
            continue

        if current_list is None:
            raise SystemExit(f"缩进块出现但没有父级列表：{raw!r}")

        if text.startswith("- "):
            current_item = {}
            root[current_list].append(current_item)
            text = text[2:].strip()

        if current_item is None:
            raise SystemExit(f"列表项缺少 `- ` 前缀：{raw!r}")

        key, _, value = text.partition(":")
        key = key.strip()
        value = value.strip()
        if value:
            current_item[key] = parse_scalar(value)
        else:
            current_item[key] = {}

    return root


def parse_scalar(value: str):
    text = value.strip()
    # 去掉行内注释（只在明显的 ` #` 处切，避免切到 URL 里的 `#`）
    if " #" in text:
        text = text.split(" #", 1)[0].strip()
    if text.startswith("[") and text.endswith("]"):
        inner = text[1:-1].strip()
        if not inner:
            return []
        return [parse_scalar(part) for part in inner.split(",")]
    if text.startswith("{") and text.endswith("}"):
        inner = text[1:-1].strip()
        out = {}
        if not inner:
            return out
        for part in inner.split(","):
            key, _, val = part.partition(":")
            out[key.strip()] = parse_scalar(val)
        return out
    if len(text) >= 2 and text[0] == text[-1] and text[0] in "\"'":
        return text[1:-1]
    if text in ("true", "false"):
        return text == "true"
    # 纯整数（`schema: 1`）要变成 int，否则 schema 校验会拿字符串比整数而永远不相等
    if text.isdigit():
        return int(text)
    return text


def sha256_of(path: str) -> str:
    digest = hashlib.sha256()
    with open(path, "rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def vendor_path(vendor_dir: str, entry: dict) -> str:
    """本地已下载文件的位置：`<vendor>/<file>`。"""
    relative = entry.get("file") or ""
    if not relative:
        raise SystemExit(f"清单条目缺少 file 字段：{entry}")
    return os.path.join(vendor_dir, relative.replace("/", os.sep))


def fetch(url: str, target: str) -> None:
    os.makedirs(os.path.dirname(target), exist_ok=True)
    print(f"下载 {url}")
    with urllib.request.urlopen(url, timeout=120) as response, open(target, "wb") as out:
        while True:
            chunk = response.read(1 << 20)
            if not chunk:
                break
            out.write(chunk)


def build_entry(entry: dict, vendor_dir: str, do_fetch: bool) -> dict:
    target = vendor_path(vendor_dir, entry)
    if not os.path.exists(target):
        if not do_fetch:
            raise SystemExit(
                f"缺少文件（用 --fetch 下载，或把文件放到 {target}）：{entry.get('file')}"
            )
        fetch(entry["source"], target)

    size = os.path.getsize(target)
    record = {
        "kind": entry["kind"],
        "version": entry["version"],
        "platform": entry.get("platform", "windows-x86_64"),
        "file": entry["file"],
        "sha256": sha256_of(target),
        "size_bytes": size,
        "root": entry.get("root", ""),
        "entry": entry["entry"],
        "path_dirs": entry.get("path_dirs", ["."]),
        "source": entry.get("source", ""),
    }
    if entry.get("env"):
        record["env"] = entry["env"]
    if entry.get("name"):
        record["name"] = entry["name"]
    if entry.get("lts"):
        record["lts"] = True
    return record


def main() -> int:
    parser = argparse.ArgumentParser(description="生成运行时 index.json")
    parser.add_argument("--vendor-dir", default=os.path.join(ROOT, "dist", "runtime-assets"),
                        help="已下载文件的根目录（默认 dist/runtime-assets）")
    parser.add_argument("--out", default=os.path.join(ROOT, "dist", "runtimes", "index.json"))
    parser.add_argument("--fetch", action="store_true", help="缺少文件时下载")
    parser.add_argument("--base-url", default="", help="写进 index 的 base_url（可空）")
    args = parser.parse_args()

    manifest = parse_manifest(MANIFEST)
    schema = manifest.get("schema")
    if schema != 1:
        raise SystemExit(f"清单 schema={schema}，本脚本只支持 1")

    runtimes = []
    for entry in manifest.get("runtimes") or []:
        runtimes.append(build_entry(entry, args.vendor_dir, args.fetch))
    for entry in manifest.get("components") or []:
        runtimes.append(build_entry(entry, args.vendor_dir, args.fetch))

    index = {
        "schema": 1,
        "base_url": args.base_url,
        "runtimes": runtimes,
    }
    os.makedirs(os.path.dirname(args.out), exist_ok=True)
    with open(args.out, "w", encoding="utf-8", newline="\n") as handle:
        json.dump(index, handle, ensure_ascii=False, indent=2)
        handle.write("\n")
    print(f"已生成 {args.out}（{len(runtimes)} 条）")
    return 0


if __name__ == "__main__":
    sys.exit(main())
