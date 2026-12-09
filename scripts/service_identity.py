from __future__ import annotations

import re
import subprocess

__all__ = [
    "parse_tasklist_pid",
    "parse_netstat_listener_pid",
    "parse_lsof_listener_pid",
    "is_windows",
]


def is_windows() -> bool:
    import platform

    return platform.system().lower() == "windows"



_TASKLIST_CSV = re.compile(r'^"(?P<image>[^"]*)","(?P<pid>\d+)"')


def parse_tasklist_pid(output: str, pid: int) -> str | None:
    for line in output.splitlines():
        m = _TASKLIST_CSV.match(line.strip())
        if not m:
            continue
        if int(m.group("pid")) == pid:
            return m.group("image")
    return None



_NETSTAT_LINE = re.compile(
    r"^\s*TCP\s+(?P<local>\S+)\s+(?P<remote>\S+)\s+(?P<state>[A-Z_]+)\s+(?P<pid>\d+)\s*$"
)


def _host_port(local: str) -> int | None:
    if ":" not in local:
        return None
    tail = local.rsplit(":", 1)[1]
    if not tail.isdigit():
        return None
    return int(tail)


def parse_netstat_listener_pid(output: str, port: int) -> int | None:
    for line in output.splitlines():
        m = _NETSTAT_LINE.match(line)
        if not m:
            continue
        if m.group("state") != "LISTENING":
            continue
        if _host_port(m.group("local")) != port:
            continue
        return int(m.group("pid"))
    return None


def parse_lsof_listener_pid(output: str, port: int) -> int | None:
    pids = [int(x) for x in output.split() if x.strip().isdigit()]
    unique = sorted(set(pids))
    if len(unique) == 1:
        return unique[0]
    if len(unique) > 1:
        return None
    return None


def listener_pid(port: int, *, runner=subprocess.run) -> int | None:
    try:
        if is_windows():
            res = runner(["netstat", "-ano", "-p", "TCP"], capture_output=True, text=True)
            return parse_netstat_listener_pid(res.stdout or "", port)
        res = runner(
            ["lsof", "-nP", f"-iTCP:{port}", "-sTCP:LISTEN", "-t"],
            capture_output=True,
            text=True,
        )
        return parse_lsof_listener_pid(res.stdout or "", port)
    except (OSError, subprocess.SubprocessError):
        return None
