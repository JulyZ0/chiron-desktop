#!/usr/bin/env python3

import argparse
import base64
import hashlib
import hmac
import json
import os
import platform
import shutil
import signal
import socket
import subprocess
import sys
import time
import urllib.request
from pathlib import Path


BASE_DIR = Path(__file__).parent.resolve()
PID_DIR = BASE_DIR / ".pids"
LOG_DIR = BASE_DIR / "logs"
WORKSPACE_DIR = BASE_DIR / "workspace"

SERVICES = {
    "gateway": {
        "name": "Go Gateway",
        "port": 8080,
        "cmd": [str(BASE_DIR / ("chiron.exe" if platform.system() == "Windows" else "chiron"))],
        "env": {
            "PORT": "8080",
            "BIND_HOST": os.environ.get("BIND_HOST", "127.0.0.1"),
            "STORAGE_BACKEND": "local",
            "STORAGE_ROOT": str(WORKSPACE_DIR),
        },
    },
    "xerj": {
        "name": "XERJ 索引节点",
        "port": 9200,
        "cmd": [
            "xerj",
            "--insecure",
            "--bind", "127.0.0.1",
            "--config", str(BASE_DIR / "xerj.toml"),
            "--data-dir", str(BASE_DIR / "data" / "xerj"),
        ],
        "env": {},
        "optional": True,
    },
    "pageindex-service": {
        "name": "PageIndex 检索服务",
        "port": 8100,
        "cmd": [""],
        "cwd": str(BASE_DIR / "pageindex-service"),
        "env": {},
        "dynamic_port": True,
        "optional": True,
    },
    "pageindex-worker": {
        "name": "PageIndex 索引执行器",
        "port": 0,
        "cmd": [""],
        "cwd": str(BASE_DIR / "pageindex-service"),
        "env": {},
        "optional": True,
        "no_port": True,
    },
    "python-engine": {
        "name": "Python AI 引擎",
        "port": 8000,
        "cmd": [sys.executable, "-u", "-m", "app.main"],
        "cwd": str(BASE_DIR / "python-engine"),
        "env": {
            "HTTP_PORT": "8000",
        },
    },
    "mcp-broker": {
        "name": "MCP Broker",
        "port": 8001,
        "cmd": [sys.executable, "-u", "mcp_broker.py"],
        "cwd": str(BASE_DIR / "python-engine"),
        "env": {
            "MCP_BROKER_PORT": "8001",
        },
    },
}

DEFAULT_ENV = {}

_RUNTIME_PORTS: dict = {}


def load_env_file():
    env_file = BASE_DIR / ".env"
    if not env_file.exists():
        return
    for line in env_file.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        if "=" in line:
            key, _, value = line.partition("=")
            key = key.strip()
            value = value.strip()
            if key:
                DEFAULT_ENV[key] = value


load_env_file()



def _apply_env_profile(profile: str | None) -> None:
    try:
        if str(BASE_DIR) not in sys.path:
            sys.path.insert(0, str(BASE_DIR))
        from local_env_profile import apply_profile

        for note in apply_profile(BASE_DIR, DEFAULT_ENV, profile=profile):
            print(f"  [env] {note}")
    except Exception as exc:  # noqa: BLE001
        if profile:
            print(f"  [env] 档位 {profile!r} 无法加载：{exc}")
            raise SystemExit(2) from exc
        print(f"  [env] 档位/自适应跳过: {exc}")



def is_windows() -> bool:
    return platform.system() == "Windows"


def is_port_open(port: int, host: str = "localhost", timeout: float = 1.0) -> bool:
    try:
        with socket.create_connection((host, port), timeout=timeout):
            return True
    except (ConnectionRefusedError, TimeoutError, OSError):
        return False


def listener_pid(port: int) -> int | None:
    from scripts.service_identity import listener_pid as _listener_pid

    return _listener_pid(port)


def port_owned_by(port: int, pid: int) -> bool | None:
    owner = listener_pid(port)
    if owner is None:
        return None
    return owner == pid


def find_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])



PAGEINDEX_VENV = BASE_DIR / ".venv-pageindex"


def pageindex_python() -> str:
    explicit = (os.environ.get("CHIRON_PAGEINDEX_PYTHON") or "").strip()
    if explicit:
        return explicit
    candidate = PAGEINDEX_VENV / ("Scripts/python.exe" if is_windows() else "bin/python")
    return str(candidate) if candidate.exists() else ""


def pageindex_cmd() -> list[str]:
    python = pageindex_python() or sys.executable
    return [python, "-u", "-m", "uvicorn", "app.search_api:app", "--host", "127.0.0.1"]


def _service_available(key: str, svc: dict) -> bool:
    if key in ("pageindex-service", "pageindex-worker"):
        return bool(pageindex_python())
    return shutil.which(svc["cmd"][0]) is not None


def derive_subsecret(app_secret: str, domain: str) -> str:
    digest = hmac.new(app_secret.encode("utf-8"), domain.encode("utf-8"), hashlib.sha256).digest()
    return base64.urlsafe_b64encode(digest).decode("ascii").rstrip("=")


def _gateway_base_url() -> str:
    port = read_port("gateway") or SERVICES["gateway"]["port"]
    return f"http://127.0.0.1:{port}"


def fetch_gateway_knowledge_model(base_url: str, token: str, *, attempts: int = 8, delay: float = 0.5) -> dict:
    url = f"{base_url.rstrip('/')}/v1/internal/knowledge-model"
    headers = {"X-Internal-Token": token, "Accept": "application/json"}
    for i in range(max(1, attempts)):
        try:
            req = urllib.request.Request(url, headers=headers, method="GET")
            with urllib.request.urlopen(req, timeout=3) as resp:
                body = json.loads(resp.read().decode("utf-8") or "{}")
            payload = body.get("data") if isinstance(body, dict) and isinstance(body.get("data"), dict) else body
            if isinstance(payload, dict) and payload.get("available") and payload.get("chat_model"):
                return payload
            if isinstance(payload, dict):
                return {"available": False, "reason": str(payload.get("reason") or "")}
        except Exception:  # noqa: BLE001 — 未就绪/连接被拒：等下一轮
            pass
        if i + 1 < attempts:
            time.sleep(delay)
    return {"available": False, "reason": "网关未就绪，无法读取 /models 的模型配置"}


def _resolve_pageindex_env() -> dict:
    env: dict = {}

    app_secret = (os.environ.get("APP_SECRET") or DEFAULT_ENV.get("APP_SECRET") or "").strip()
    internal_token = (os.environ.get("INTERNAL_TOKEN") or DEFAULT_ENV.get("INTERNAL_TOKEN") or "").strip()
    if not internal_token and app_secret:
        internal_token = derive_subsecret(app_secret, "chiron-internal")
    if internal_token:
        env["INTERNAL_TOKEN"] = internal_token

    gateway_base = _gateway_base_url()
    env["GATEWAY_INTERNAL_URL"] = gateway_base

    explicit_chat = (
        os.environ.get("KNOWLEDGE_SELFHOSTED_CHAT_MODEL")
        or DEFAULT_ENV.get("KNOWLEDGE_SELFHOSTED_CHAT_MODEL")
        or ""
    ).strip()
    explicit_index = (
        os.environ.get("KNOWLEDGE_SELFHOSTED_INDEX_MODEL")
        or DEFAULT_ENV.get("KNOWLEDGE_SELFHOSTED_INDEX_MODEL")
        or ""
    ).strip()

    chat_model = explicit_chat
    index_model = explicit_index
    base_url = ""
    api_key = ""

    if not (chat_model and index_model) and internal_token:
        from_gateway = fetch_gateway_knowledge_model(gateway_base, internal_token)
        if from_gateway.get("available"):
            chat_model = chat_model or str(from_gateway.get("chat_model") or "")
            index_model = index_model or str(from_gateway.get("index_model") or chat_model)
            base_url = str(from_gateway.get("base_url") or "")
            api_key = str(from_gateway.get("api_key") or "")
        elif from_gateway.get("reason"):
            print(yellow(f"  检索服务模型未解析：{from_gateway['reason']}"))
            print(gray("    （检索服务会在网关就绪后自动重试；也可在「知识库」页显式覆盖）"))

    chat_model = chat_model or (
        os.environ.get("OPENAI_MODEL") or os.environ.get("LLM_MODEL") or DEFAULT_ENV.get("LLM_MODEL") or ""
    )
    if chat_model:
        env["KNOWLEDGE_SELFHOSTED_CHAT_MODEL"] = chat_model
        env["KNOWLEDGE_SELFHOSTED_INDEX_MODEL"] = index_model or chat_model
    base_url = base_url or os.environ.get("LLM_BASE_URL") or os.environ.get("OPENAI_BASE_URL") or ""
    if base_url:
        env["KNOWLEDGE_SELFHOSTED_LLM_BASE_URL"] = base_url
    api_key = api_key or os.environ.get("LLM_API_KEY") or os.environ.get("OPENAI_API_KEY") or ""
    if api_key:
        env["KNOWLEDGE_SELFHOSTED_LLM_API_KEY"] = api_key

    env["KNOWLEDGE_LOCAL_PATH"] = str(BASE_DIR / "python-engine" / "data" / "knowledge")
    env["KNOWLEDGE_SELFHOSTED_ROOT"] = str(BASE_DIR / "data" / "knowledge_index")
    return env


def gateway_needs_rebuild(exe_path: Path) -> bool:
    if not exe_path.exists():
        return True
    exe_mtime = exe_path.stat().st_mtime
    for root in (BASE_DIR / "cmd" / "chiron", BASE_DIR / "internal"):
        if not root.exists():
            continue
        try:
            for p in root.rglob("*.go"):
                if p.stat().st_mtime > exe_mtime:
                    return True
        except OSError:
            continue
    return False


def get_pid_file(service: str) -> Path:
    return PID_DIR / f"{service}.pid"


def read_pid(service: str) -> int | None:
    pf = get_pid_file(service)
    if pf.exists():
        try:
            return int(pf.read_text().strip())
        except ValueError:
            return None
    return None


def write_pid(service: str, pid: int):
    PID_DIR.mkdir(parents=True, exist_ok=True)
    get_pid_file(service).write_text(str(pid))


def remove_pid(service: str):
    pf = get_pid_file(service)
    if pf.exists():
        pf.unlink()


def get_port_file(service: str) -> Path:
    return PID_DIR / f"{service}.port"


def read_port(service: str) -> int | None:
    pf = get_port_file(service)
    if pf.exists():
        try:
            return int(pf.read_text().strip())
        except ValueError:
            return None
    return None


def write_port(service: str, port: int):
    PID_DIR.mkdir(parents=True, exist_ok=True)
    get_port_file(service).write_text(str(port))


def remove_port(service: str):
    pf = get_port_file(service)
    if pf.exists():
        pf.unlink()


def is_process_running(pid: int) -> bool:
    if pid <= 0:
        return False
    try:
        if is_windows():
            from scripts.service_identity import parse_tasklist_pid

            result = subprocess.run(
                ["tasklist", "/FI", f"PID eq {pid}", "/FO", "CSV", "/NH"],
                capture_output=True,
                text=True,
            )
            return parse_tasklist_pid(result.stdout or "", pid) is not None
        os.kill(pid, 0)
        return True
    except (ProcessLookupError, PermissionError, OSError):
        return False


def kill_process(pid: int):
    try:
        if is_windows():
            subprocess.run(["taskkill", "/F", "/PID", str(pid)],
                           capture_output=True, timeout=5)
        else:
            os.kill(pid, signal.SIGTERM)
            time.sleep(1)
            if is_process_running(pid):
                os.kill(pid, signal.SIGKILL)
    except (ProcessLookupError, PermissionError, OSError, subprocess.TimeoutExpired):
        pass


def get_log_file(service: str, stream: str = "stdout") -> Path:
    return LOG_DIR / f"{service}.{stream}.log"


LOG_MAX_BYTES = 10 * 1024 * 1024
LOG_BACKUPS = 5


def open_log_append(path: Path):
    try:
        if path.exists() and path.stat().st_size >= LOG_MAX_BYTES:
            oldest = path.with_suffix(path.suffix + f".{LOG_BACKUPS}")
            if oldest.exists():
                oldest.unlink()
            for i in range(LOG_BACKUPS - 1, 0, -1):
                src = path.with_suffix(path.suffix + f".{i}")
                if src.exists():
                    src.replace(path.with_suffix(path.suffix + f".{i + 1}"))
            path.replace(path.with_suffix(path.suffix + ".1"))
    except OSError:
        pass
    return open(path, "a", encoding="utf-8", buffering=1)


def color(text: str, code: str) -> str:
    if is_windows():
        try:
            import ctypes
            kernel32 = ctypes.windll.kernel32
            kernel32.SetConsoleMode(kernel32.GetStdHandle(-11), 7)
        except Exception:
            return text
    return f"\033[{code}m{text}\033[0m"


def green(text: str) -> str:
    return color(text, "32")


def red(text: str) -> str:
    return color(text, "31")


def yellow(text: str) -> str:
    return color(text, "33")


def blue(text: str) -> str:
    return color(text, "34")


def bold(text: str) -> str:
    return color(text, "1")


def gray(text: str) -> str:
    return color(text, "90")



class ServiceManager:
    def __init__(self):
        PID_DIR.mkdir(parents=True, exist_ok=True)
        LOG_DIR.mkdir(parents=True, exist_ok=True)
        WORKSPACE_DIR.mkdir(parents=True, exist_ok=True)
        (WORKSPACE_DIR / "skills").mkdir(exist_ok=True)

    def _build_env(self, service_key: str) -> dict:
        env = os.environ.copy()
        goflags = env.get("GOFLAGS", "")
        if "-mod=" not in goflags:
            env["GOFLAGS"] = (goflags + " -mod=mod").strip()
        env.update({k: v for k, v in DEFAULT_ENV.items() if v})

        if service_key in ("pageindex-service", "pageindex-worker"):
            for key, value in _resolve_pageindex_env().items():
                env.setdefault(key, value)
            port = _RUNTIME_PORTS.get("pageindex-service")
            if port:
                env["PAGEINDEX_PORT"] = str(port)

        if service_key == "python-engine":
            port = _RUNTIME_PORTS.get("pageindex-service") or read_port("pageindex-service")
            explicit = os.environ.get("KNOWLEDGE_SERVICE_URL") or DEFAULT_ENV.get("KNOWLEDGE_SERVICE_URL")
            if port and not explicit and is_port_open(port, "127.0.0.1"):
                env["KNOWLEDGE_SERVICE_URL"] = f"http://127.0.0.1:{port}"

        if service_key in SERVICES:
            env.update(SERVICES[service_key].get("env", {}))
        return env

    def build(self):
        print(bold("编译 Go Gateway..."))

        try:
            result = subprocess.run(
                ["go", "build", "-mod=mod", "-o",
                 "chiron.exe" if is_windows() else "chiron",
                 "./cmd/chiron/"],
                cwd=str(BASE_DIR),
                capture_output=True, text=True
            )
        except FileNotFoundError:
            print(red("未找到 go 命令，请先安装 Go (https://go.dev/dl/)"))
            return False

        if result.returncode != 0:
            print(red(f"编译失败:\n{result.stderr}"))
            return False

        print(green("编译成功"))
        return True

    def _find_service_pid(self, key: str, port: int) -> int | None:
        owner = listener_pid(port)
        if owner is not None:
            return owner
        pid = read_pid(key)
        if pid and is_process_running(pid):
            return pid
        return None

    def verify_service(self, key: str, *, port: int | None = None) -> tuple[bool, str]:
        svc = SERVICES[key]
        name = svc["name"]
        if svc.get("no_port"):
            pid = read_pid(key)
            if not pid or not is_process_running(pid):
                return False, f"{name}: 进程未运行（PID {pid or '-'}）"
            return True, f"{name}: PID {pid} 存活（无端口）"
        if port is None:
            port = read_port(key) or svc["port"]
        pid = read_pid(key)
        if not pid or not is_process_running(pid):
            return False, f"{name}: 进程未运行（PID {pid or '-'}）"
        owned = port_owned_by(port, pid)
        if owned is True:
            return True, f"{name}: PID {pid} 监听 {port}"
        if owned is False:
            owner = listener_pid(port)
            return False, (
                f"{name}: 端口 {port} 不属于本进程（监听者 PID {owner}，记录 PID {pid}）"
                " —— 旧进程可能没停干净"
            )
        return True, f"{name}: PID {pid} 存活，端口 {port} 归属未验证（缺 netstat/lsof）"

    def setup(self):
        print(bold("安装依赖..."))

        try:
            result = subprocess.run(["go", "version"], capture_output=True, text=True)
            print(f"  Go: {result.stdout.strip()}")
        except FileNotFoundError:
            print(red("  Go 未安装，请先安装 Go"))
            return False

        print(f"  Python: {platform.python_version()}")

        if not self.build():
            return False

        print("  检查 Python 依赖...")
        result = subprocess.run(
            [sys.executable, "-c", "import uvicorn; print('OK')"],
            capture_output=True, text=True
        )
        if "OK" not in result.stdout:
            print(yellow("  安装 Python 依赖..."))
            req_file = BASE_DIR / "python-engine" / "requirements.txt"
            if req_file.exists():
                subprocess.run(
                    [sys.executable, "-m", "pip", "install", "-r", str(req_file), "-q"],
                    capture_output=True
                )

        self._setup_pageindex()

        print(green("依赖安装完成"))
        return True

    def _setup_pageindex(self):
        print("  检查知识库检索服务（pageindex-service）...")
        if pageindex_python():
            print(green("    已就绪"))
            return
        req_file = BASE_DIR / "pageindex-service" / "requirements.txt"
        if not req_file.exists():
            print(gray("    未找到 pageindex-service，跳过"))
            return
        try:
            print(yellow("    创建独立环境 .venv-pageindex ..."))
            created = subprocess.run(
                [sys.executable, "-m", "venv", str(PAGEINDEX_VENV)],
                capture_output=True, text=True,
            )
            if created.returncode != 0:
                raise RuntimeError(created.stderr.strip()[:400] or "venv 创建失败")
            python = pageindex_python()
            installed = subprocess.run(
                [python, "-m", "pip", "install", "-r", str(req_file), "-q"],
                capture_output=True, text=True,
            )
            if installed.returncode != 0:
                raise RuntimeError(installed.stderr.strip()[-400:] or "pip install 失败")
            print(green("    已安装（python run.py start 会一并拉起它）"))
        except Exception as exc:  # noqa: BLE001 — 可选组件，装不上只提示
            print(yellow(f"    安装失败：{exc}"))
            print(gray("    知识库的建索引/检索将不可用（建库与上传不受影响）。"))
            print(gray("    可设置 CHIRON_PAGEINDEX_PYTHON 指向一个已装好依赖的解释器。"))

    def _start_service(self, key: str, background: bool = True):
        svc = SERVICES[key]
        name = svc["name"]
        cwd = svc.get("cwd", str(BASE_DIR))

        if key == "pageindex-service":
            if not pageindex_python():
                print(f"  {name}: {gray('已跳过（缺少独立 venv：先跑 python run.py setup）')}")
                return True
            cmd = pageindex_cmd()
        elif key == "pageindex-worker":
            if not pageindex_python():
                print(f"  {name}: {gray('已跳过（缺少独立 venv：先跑 python run.py setup）')}")
                return True
            cmd = [pageindex_python(), "-u", "-m", "app.index_worker"]
        else:
            cmd = svc["cmd"]

        no_port = bool(svc.get("no_port"))
        port = svc["port"]
        if not no_port:
            if svc.get("dynamic_port") and is_port_open(port):
                preferred = port
                port = find_free_port()
                print(f"  {name}: {yellow(f'端口 {preferred} 已被占用，改用 {port}')}")
            _RUNTIME_PORTS[key] = port
            write_port(key, port)

        if key == "pageindex-service":
            cmd = [*cmd, "--port", str(port)]

        env = self._build_env(key)
        if key == "pageindex-service":
            env["PAGEINDEX_PORT"] = str(port)

        if svc.get("optional") and not _service_available(key, svc):
            print(f"  {name}: {gray('已跳过（未安装，可选）')}")
            return True

        pid = read_pid(key)
        if pid and is_process_running(pid):
            print(f"  {name}: {yellow('已在运行')} (PID {pid})")
            return True

        if not no_port and is_port_open(port):
            print(f"  {name}: {yellow(f'端口 {port} 已被占用')}")
            return bool(svc.get("optional"))

        if not background:
            print(f"  {name}: {blue('启动中...')} (前台模式, Ctrl+C 停止)")
            try:
                proc = subprocess.Popen(cmd, cwd=cwd, env=env)
                write_pid(key, proc.pid)
                proc.wait()
            except KeyboardInterrupt:
                print(f"\n  {name}: 停止中...")
            finally:
                remove_pid(key)
            return True

        stdout_log = get_log_file(key, "stdout")
        stderr_log = get_log_file(key, "stderr")

        if is_windows():
            out = open_log_append(stdout_log)
            err = open_log_append(stderr_log)
            proc = subprocess.Popen(
                cmd, cwd=cwd, env=env,
                stdout=out, stderr=err,
                creationflags=subprocess.DETACHED_PROCESS | subprocess.CREATE_NO_WINDOW,
                close_fds=True
            )
        else:
            out = open_log_append(stdout_log)
            err = open_log_append(stderr_log)
            proc = subprocess.Popen(
                cmd, cwd=cwd, env=env,
                stdout=out, stderr=err,
                start_new_session=True
            )

        write_pid(key, proc.pid)

        if no_port:
            for _ in range(4):
                if proc.poll() is not None:
                    print(f"  {name}: {red('启动失败（进程已退出）')} (退出码 {proc.returncode})")
                    self._print_log_tail(key)
                    remove_pid(key)
                    return False
                time.sleep(1)
            print(f"  {name}: {green('已启动')} (PID {proc.pid}，无监听端口)")
            return True

        for _ in range(20):
            if is_port_open(port):
                actual_pid = self._find_service_pid(key, port)
                if actual_pid:
                    write_pid(key, actual_pid)
                print(f"  {name}: {green('已启动')} (PID {actual_pid or proc.pid}, 端口 {port})")
                return True
            if proc.poll() is not None:
                print(f"  {name}: {red('启动失败（进程已退出）')} (退出码 {proc.returncode})")
                self._print_log_tail(key)
                remove_pid(key)
                return False
            time.sleep(1)

        print(f"  {name}: {red('启动失败（端口未就绪）')} (PID {proc.pid}, 端口 {port} 在 20s 内未监听)")
        self._print_log_tail(key)
        print(gray(f"  {name}: 进程仍在（PID {proc.pid}），可用 python run.py stop 停止"))
        return False

    def _print_log_tail(self, key: str, lines: int = 12):
        for kind in ("stdout", "stderr"):
            path = get_log_file(key, kind)
            try:
                if not path.exists() or path.stat().st_size == 0:
                    continue
                text = path.read_text(encoding="utf-8", errors="replace").strip()
            except OSError:
                continue
            if not text:
                continue
            tail = text.splitlines()[-lines:]
            print(gray(f"  ── {path.name} 末尾 {len(tail)} 行 ──"))
            for line in tail:
                print(gray(f"  │ {line}"))

    def stop_service(self, key: str):
        svc = SERVICES[key]
        name = svc["name"]

        pid = read_pid(key)
        if not pid:
            print(f"  {name}: {yellow('未运行')}")
            return

        if not is_process_running(pid):
            print(f"  {name}: {yellow('已停止')}")
            remove_pid(key)
            return

        print(f"  {name}: 停止中 (PID {pid})...")
        kill_process(pid)
        time.sleep(1)

        if is_process_running(pid):
            print(f"  {name}: {red('停止失败')}")
        else:
            print(f"  {name}: {green('已停止')}")
        remove_pid(key)
        remove_port(key)

    def start(self, background: bool = True, services: list = None):
        print(bold("\n═══ chiron 服务启动 ═══\n"))


        targets = services or list(SERVICES.keys())

        if "gateway" in targets:
            exe_path = Path(SERVICES["gateway"]["cmd"][0])
            if gateway_needs_rebuild(exe_path):
                print(yellow("Go Gateway 需要编译（产物缺失或源码已更新）..."))
                if not self.build():
                    return False

        results = {}
        for key in targets:
            if key not in SERVICES:
                continue
            ok = self._start_service(key, background)
            if not ok and SERVICES[key].get("optional"):
                print(
                    f"  {SERVICES[key]['name']}: {yellow('未启动（可选组件，不影响其它功能）')}"
                )
                ok = True
            results[key] = ok

        print()

        if background:
            self._print_summary()

        return all(results.values())

    def stop(self, services: list = None):
        print(bold("\n═══ chiron 服务停止 ═══\n"))

        targets = services or list(SERVICES.keys())
        for key in targets:
            if key in SERVICES:
                self.stop_service(key)
        print()

    def restart(self, services: list = None, *, strict: bool = False) -> bool:
        self.stop(services)
        time.sleep(1)
        started = self.start(services=services)
        targets = services or list(SERVICES.keys())
        ok = bool(started)
        print(bold("\n重启后校验"))
        for key in targets:
            if key not in SERVICES:
                continue
            svc = SERVICES[key]
            if svc.get("optional") and not _service_available(key, svc):
                continue
            healthy, detail = self.verify_service(key)
            if healthy:
                print(f"  {green('OK')} {detail}")
                if "未验证" in detail:
                    print(gray("       （无法证明端口归属：装 netstat/lsof 或用 --strict 失败）"))
                    if strict:
                        ok = False
                continue
            print(f"  {red('FAIL')} {detail}")
            ok = False
        return ok

    def status(self):
        print(bold("\n═══ chiron 服务状态 ═══\n"))
        print(f"{'服务':<20} {'状态':<12} {'PID':<10} {'端口':<8} {'端口状态'}")
        print("─" * 70)

        for key, svc in SERVICES.items():
            name = svc["name"]
            no_port = bool(svc.get("no_port"))
            port = read_port(key) or svc["port"]
            pid = read_pid(key)

            if svc.get("optional") and not _service_available(key, svc):
                hint = "可选（先跑 setup）" if key in ("pageindex-service", "pageindex-worker") else "可选"
                port_text = "-" if no_port else str(port)
                print(f"{name:<20} {gray('未安装'):<12} {'-':<10} {port_text:<8} {gray(hint)}")
                continue

            if pid and is_process_running(pid):
                port_ok = (not no_port) and is_port_open(port)
                status_text = green("运行中")
                pid_text = str(pid)
                if no_port:
                    port_text = gray("-")
                else:
                    port_text = green("监听中") if port_ok else yellow("未就绪")
            else:
                status_text = red("已停止")
                pid_text = "-"
                if no_port:
                    port_text = gray("-")
                else:
                    port_text = gray("未监听") if not is_port_open(port) else yellow("被占用")

            port_display = "-" if no_port else port
            print(f"{name:<20} {status_text:<12} {pid_text:<10} {port_display:<8} {port_text}")

        print()

    def logs(self, service: str = None, follow: bool = False, tail: int = 50):
        if service:
            self._show_log(service, follow, tail)
        else:
            for key in SERVICES:
                self._show_log(key, follow=False, tail=10)

    def _show_log(self, key: str, follow: bool = False, tail: int = 50):
        svc = SERVICES[key]
        name = svc["name"]

        print(bold(f"\n═══ {name} 日志 ═══\n"))

        log_file = get_log_file(key, "stdout")
        if not log_file.exists():
            print(yellow("  暂无日志"))
            return

        if follow:
            print(f"  跟踪 {log_file} (Ctrl+C 退出)")
            try:
                proc = subprocess.Popen(
                    ["tail", "-f", str(log_file)] if not is_windows() else
                    ["powershell", "-Command", f"Get-Content '{log_file}' -Wait"],
                    stdout=subprocess.PIPE, text=True
                )
                for line in proc.stdout:
                    print(line, end="")
            except KeyboardInterrupt:
                proc.terminate()
        else:
            lines = log_file.read_text(encoding="utf-8", errors="replace").splitlines()
            for line in lines[-tail:]:
                print(f"  {line}")

    def _print_summary(self):
        print(bold("\n═══ 服务访问地址 ═══\n"))
        print(f"  Gateway:      http://localhost:{SERVICES['gateway']['port']}")
        print("  HTTP 引擎:    http://localhost:8000")
        if "xerj" in SERVICES and shutil.which(SERVICES["xerj"]["cmd"][0]):
            print(f"  XERJ 节点:    http://localhost:{SERVICES['xerj']['port']}  (只读检索)")
        kb_port = _RUNTIME_PORTS.get("pageindex-service")
        if kb_port and is_port_open(kb_port):
            print(f"  PageIndex:    http://localhost:{kb_port}  (知识库检索，内置)")
        print()
        print(f"  日志目录:     {LOG_DIR}")
        print(f"  PID 目录:     {PID_DIR}")
        print()
        print("  停止服务:     python run.py stop")
        print("  查看状态:     python run.py status")
        print("  查看日志:     python run.py logs")
        print()



def main():
    parser = argparse.ArgumentParser(
        description="chiron 一键运行脚本",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog="""
示例:
  python run.py setup           首次安装依赖
  python run.py build           编译 Go 服务
  python run.py start           后台启动所有服务
  python run.py start --fg      前台启动（调试用）
  python run.py stop            停止所有服务
  python run.py restart         重启所有服务
  python run.py status          查看服务状态
  python run.py logs            查看所有日志
  python run.py logs gateway    查看 Gateway 日志
        """
    )

    parser.add_argument("command", choices=[
        "setup", "build", "start", "stop", "restart", "status", "logs"
    ], help="命令")

    parser.add_argument("service", nargs="?", help="指定服务 (gateway/python-engine)")
    parser.add_argument("--fg", action="store_true", help="前台模式运行")
    parser.add_argument("--tail", type=int, default=50, help="日志行数")
    parser.add_argument(
        "--strict",
        action="store_true",
        help="重启后校验更严：端口归属查不到也算失败（默认只告警）",
    )
    parser.add_argument(
        "--env",
        default=os.environ.get("CHIRON_ENV") or None,
        metavar="NAME",
        help="配置档位：读取 .env.NAME（缺省时自动发现 .env.local，没有才退回环境自适应）",
    )

    args = parser.parse_args()

    if args.command in ("start", "restart", "build"):
        _apply_env_profile(args.env)

    mgr = ServiceManager()

    services = [args.service] if args.service else None

    if args.command == "setup":
        success = mgr.setup()
        sys.exit(0 if success else 1)

    elif args.command == "build":
        success = mgr.build()
        sys.exit(0 if success else 1)

    elif args.command == "start":
        success = mgr.start(background=not args.fg, services=services)
        sys.exit(0 if success else 1)

    elif args.command == "stop":
        mgr.stop(services)

    elif args.command == "restart":
        sys.exit(0 if mgr.restart(services, strict=args.strict) else 1)

    elif args.command == "status":
        mgr.status()

    elif args.command == "logs":
        mgr.logs(service=args.service, tail=args.tail)


if __name__ == "__main__":
    main()
