from __future__ import annotations

import asyncio
import contextlib
import importlib
import os
import shutil
import subprocess
import time
import uuid
from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from app.config import Settings
from app.storage.pg import (
    PORT_ATTEMPTS,
    find_free_port,
    is_port_conflict,
    wait_for_port,
)

BUNDLED_REDIS_DIR = Path(__file__).resolve().parents[2] / "bin" / "redis"

PROBE_OPS: tuple[str, ...] = (
    "XADD",
    "XREADGROUP",
    "XACK",
    "XCLAIM",
    "XAUTOCLAIM",
    "PUBLISH",
    "SUBSCRIBE",
    "EVAL",
)

VALKEY_HINT = (
    "备选方案（不引入二进制，只连外部服务）："
    "(1) docker run --rm -p 6379:6379 valkey/valkey:8 并设置 "
    "CHIRON_LOCAL_REDIS_URL=redis://127.0.0.1:6379/0；"
    "(2) 或缩小 core 范围：不依赖 Streams 消费组，改用 PG 表队列 / 轮询"
)


@dataclass
class ProbeResult:

    op: str
    ok: bool
    detail: str
    elapsed_ms: float = 0.0

    def as_dict(self) -> dict[str, Any]:
        return {
            "op": self.op,
            "status": "PASS" if self.ok else "FAIL",
            "detail": self.detail,
            "elapsed_ms": self.elapsed_ms,
        }

    def line(self) -> str:
        mark = "PASS" if self.ok else "FAIL"
        return f"  {self.op:<11} {mark}  {self.detail}"


class RedisUnavailable(RuntimeError):  # noqa: N818 —— 名字表达“不可用”而非“错误”
    pass


def find_redis_binary(settings: Settings) -> Path | None:
    name = "redis-server.exe" if os.name == "nt" else "redis-server"
    if settings.redis_bin_dir:
        candidate = Path(settings.redis_bin_dir) / name
        if candidate.is_file():
            return candidate
    bundled = BUNDLED_REDIS_DIR / name
    if bundled.is_file():
        return bundled
    found = shutil.which(name)
    return Path(found) if found else None


class RedisServer:

    def __init__(self, settings: Settings) -> None:
        self.settings = settings
        self.client: Any = None
        self.backend = "none"
        self.error = ""
        self.warning = ""
        self.notes: list[str] = []
        self.lua_supported: bool | None = None
        self._pubsubs: list[Any] = []
        self._proc: Any = None
        self._port = 0

    @property
    def port(self) -> int:
        return self._port

    async def start(self) -> None:
        if not self.settings.redis_enabled:
            self.backend = "disabled"
            self.error = "CHIRON_LOCAL_REDIS_ENABLED=false"
            return

        if self.settings.redis_url:
            try:
                import redis.asyncio as redis_asyncio

                self.client = redis_asyncio.from_url(self.settings.redis_url, decode_responses=True)
                await self.client.ping()
                self.backend = "server"
                self.error = ""
                return
            except Exception as exc:  # noqa: BLE001 —— 外部服务连不上就继续往下退
                self.warning = f"外部 Redis 不可用（{type(exc).__name__}: {exc}）；{VALKEY_HINT}"
                self.client = None

        try:
            await self._start_bundled()
        except Exception as exc:  # noqa: BLE001
            self.client = None
            self._proc = None
            self.backend = "unavailable"
            detail = "；".join(self.notes)
            self.error = (
                f"Redis 不可用（{type(exc).__name__}: {exc}）"
                + (f"；{detail}" if detail else "")
                + f"；{VALKEY_HINT}"
            )
            raise RedisUnavailable(self.error) from exc

    async def _start_bundled(self) -> None:
        binary = find_redis_binary(self.settings)
        if binary is None:
            raise RedisUnavailable(
                "找不到 redis-server（可用 CHIRON_LOCAL_REDIS_BIN_DIR 指定目录，"
                "或把它放进 desktop-local/bin/redis/）"
            )

        failed: set[int] = set()
        last: Exception | None = None
        for attempt in range(1, PORT_ATTEMPTS + 1):
            if attempt == 1 and self.settings.redis_port:
                port = int(self.settings.redis_port)
            else:
                port = find_free_port(exclude=failed)
            log_from = self._log_size()
            try:
                await self._spawn_bundled_once(binary, port)
                return
            except Exception as exc:  # noqa: BLE001 —— 统一在下面判定是否值得重试
                last = exc
                await self._stop_proc()
                failed.add(port)
                conflict = is_port_conflict(self._log_since(log_from))
                self.notes.append(
                    f"内置 redis 第 {attempt} 次启动失败（端口 {port}，"
                    f"{'端口冲突' if conflict else '非端口冲突'}）：{type(exc).__name__}: {exc}"
                )
                if not conflict:
                    raise
        raise RedisUnavailable(
            f"内置 redis-server 连续 {PORT_ATTEMPTS} 次因端口冲突起不来"
            f"（试过 {sorted(failed)}）：{last}；{VALKEY_HINT}"
        ) from last

    def _log_size(self) -> int:
        try:
            return self.settings.redis_log_file.stat().st_size
        except OSError:
            return 0

    def _log_since(self, offset: int, limit: int = 4096) -> str:
        log = self.settings.redis_log_file
        try:
            size = log.stat().st_size
            if size <= offset:
                return ""
            with open(log, "rb") as handle:
                handle.seek(offset)
                return handle.read(limit).decode("utf-8", errors="replace")
        except OSError:
            return ""

    async def _spawn_bundled_once(self, binary: Path, port: int) -> None:
        data_dir = self.settings.redis_data_dir
        data_dir.mkdir(parents=True, exist_ok=True)
        self.settings.redis_log_file.parent.mkdir(parents=True, exist_ok=True)

        cmd = [
            str(binary),
            "--port",
            str(port),
            "--bind",
            "127.0.0.1",
            "--dir",
            str(data_dir),
            "--dbfilename",
            "dump.rdb",
            "--appendonly",
            "no",
            "--save",
            "",
        ]
        log = open(self.settings.redis_log_file, "ab")  # noqa: SIM115 —— 子进程持有，随进程退出关闭
        try:
            proc = subprocess.Popen(  # noqa: S603 —— 参数全由本进程拼，无用户输入
                cmd,
                stdout=log,
                stderr=subprocess.STDOUT,
                cwd=str(data_dir),
            )
        except FileNotFoundError as exc:
            log.close()
            raise RedisUnavailable(f"redis-server 无法执行（{binary}）：{exc}") from exc

        self._proc = proc
        self._port = port
        listening = await asyncio.to_thread(
            wait_for_port, "127.0.0.1", port, self.settings.redis_start_timeout
        )
        if not listening:
            await self._stop_proc()
            raise RedisUnavailable(
                f"redis-server 在 {self.settings.redis_start_timeout:.0f}s 内没有监听 "
                f"127.0.0.1:{port}（见 {self.settings.redis_log_file}）"
            )

        import redis.asyncio as redis_asyncio

        self.client = redis_asyncio.from_url(
            f"redis://127.0.0.1:{port}/0", decode_responses=True
        )
        await self.client.ping()
        self.backend = "bundled"
        self.error = ""
        self.notes.append(f"内置 redis-server: {binary} @ 127.0.0.1:{port}")

    async def _stop_proc(self) -> None:
        proc = self._proc
        self._proc = None
        if proc is None:
            return
        with contextlib.suppress(Exception):
            proc.terminate()
        with contextlib.suppress(Exception):
            proc.wait(timeout=5)
        with contextlib.suppress(Exception):
            proc.kill()

    def _build_fakeredis(self) -> Any:
        candidates = (
            ("fakeredis.aioredis", "FakeRedis"),
            ("fakeredis", "FakeAsyncRedis"),
            ("fakeredis.aioredis", "FakeAsyncRedis"),
        )
        errors: list[str] = []
        for module_path, attr in candidates:
            try:
                module = importlib.import_module(module_path)
            except ImportError as exc:
                errors.append(f"{module_path}: ImportError: {exc}")
                continue
            factory = getattr(module, attr, None)
            if factory is None:
                errors.append(f"{module_path}.{attr}: 不存在")
                continue
            try:
                return factory(decode_responses=True)
            except TypeError:
                return factory()
            except Exception as exc:  # noqa: BLE001
                errors.append(f"{module_path}.{attr}: {type(exc).__name__}: {exc}")
        raise RedisUnavailable(
            "fakeredis 未安装或不兼容：" + "; ".join(errors) + f"；{VALKEY_HINT}"
        )

    async def stop(self) -> None:
        for pubsub in self._pubsubs:
            try:
                await pubsub.aclose()
            except Exception:  # noqa: BLE001
                try:
                    await pubsub.close()
                except Exception:  # noqa: BLE001
                    pass
        self._pubsubs.clear()
        client = self.client
        self.client = None

        if client is not None and self._proc is not None:
            with contextlib.suppress(Exception):
                await client.shutdown(nosave=True)

        if client is not None:
            try:
                await client.aclose()
            except Exception:  # noqa: BLE001
                with contextlib.suppress(Exception):
                    await client.close()
        await self._stop_proc()

    async def health(self) -> dict[str, Any]:
        result: dict[str, Any] = {
            "ok": False,
            "backend": self.backend,
            "url": self.settings.redis_url,
            "error": self.error,
            "warning": self.warning,
            "lua": self.lua_supported,
        }
        if self.client is None:
            return result
        try:
            pong = await self.client.ping()
            result["ok"] = bool(pong)
        except Exception as exc:  # noqa: BLE001
            result["error"] = f"{type(exc).__name__}: {exc}"
        return result

    async def check_lua(self) -> ProbeResult:
        self.lua_supported = None
        if self.client is None:
            return ProbeResult("EVAL", False, f"客户端未就绪：{self.error or '未启动'}")

        async def run() -> str:
            key = f"chiron:lua:{uuid.uuid4().hex[:8]}"
            script = (
                "redis.call('HSET', KEYS[1], 'n', 1) "
                "local n = redis.call('HINCRBY', KEYS[1], 'n', 2) "
                "redis.call('DEL', KEYS[1]) "
                "return n"
            )
            value = await self.client.eval(script, 1, key)
            return f"Lua 解释器可用（HINCRBY 1+2 → {value}）"

        result = await self._measure("EVAL", run)
        self.lua_supported = result.ok
        return result

    async def probe(self, prefix: str = "chiron:p0") -> list[ProbeResult]:
        if self.client is None:
            return [ProbeResult(op, False, f"客户端未就绪：{self.error or '未启动'}") for op in PROBE_OPS]

        return [
            await self._probe_xadd(prefix),
            await self._probe_xreadgroup(prefix),
            await self._probe_xack(prefix),
            await self._probe_xclaim(prefix),
            await self._probe_xautoclaim(prefix),
            await self._probe_publish(prefix),
            await self._probe_subscribe(prefix),
            await self.check_lua(),
        ]

    async def _measure(self, op: str, fn: Callable[[], Awaitable[str]]) -> ProbeResult:
        started = time.perf_counter()
        try:
            detail = await fn()
            ok = True
        except Exception as exc:  # noqa: BLE001 —— 失败原因必须原样上报
            detail = f"{type(exc).__name__}: {exc}"
            ok = False
        return ProbeResult(op=op, ok=ok, detail=detail, elapsed_ms=round((time.perf_counter() - started) * 1000, 1))

    def _keys(self, prefix: str, op: str) -> tuple[str, str, str]:
        token = uuid.uuid4().hex[:8]
        return (f"{prefix}:{op}:{token}", f"{prefix}:{op}:{token}:g", f"c-{token}")

    async def _seed_group(self, stream: str, group: str, consumer: str) -> str:
        message_id = await self.client.xadd(stream, {"seed": "1"})
        try:
            await self.client.xgroup_create(stream, group, id="0")
        except Exception as exc:  # noqa: BLE001
            if "BUSYGROUP" not in str(exc):
                raise
        await self.client.xreadgroup(group, consumer, {stream: ">"}, count=1)
        return str(message_id)

    async def _probe_xadd(self, prefix: str) -> ProbeResult:
        stream, _group, _consumer = self._keys(prefix, "xadd")

        async def run() -> str:
            message_id = await self.client.xadd(stream, {"step": "xadd"})
            return f"stream={stream} id={message_id}"

        return await self._measure("XADD", run)

    async def _probe_xreadgroup(self, prefix: str) -> ProbeResult:
        stream, group, consumer = self._keys(prefix, "xreadgroup")

        async def run() -> str:
            message_id = await self._seed_group(stream, group, consumer)
            entries = await self.client.xreadgroup(group, consumer, {stream: ">"}, count=1)
            count = sum(len(items) for _name, items in entries) if entries else 0
            return f"group={group} seed_id={message_id} 读到 {count} 条"

        return await self._measure("XREADGROUP", run)

    async def _probe_xack(self, prefix: str) -> ProbeResult:
        stream, group, consumer = self._keys(prefix, "xack")

        async def run() -> str:
            message_id = await self._seed_group(stream, group, consumer)
            acked = await self.client.xack(stream, group, message_id)
            return f"ack({message_id}) → {acked}"

        return await self._measure("XACK", run)

    async def _probe_xclaim(self, prefix: str) -> ProbeResult:
        stream, group, consumer = self._keys(prefix, "xclaim")

        async def run() -> str:
            message_id = await self._seed_group(stream, group, consumer)
            claimed = await self.client.xclaim(stream, group, "c-claimer", 0, [message_id])
            return f"xclaim({message_id}) → {len(claimed or [])} 条"

        return await self._measure("XCLAIM", run)

    async def _probe_xautoclaim(self, prefix: str) -> ProbeResult:
        stream, group, consumer = self._keys(prefix, "xautoclaim")

        async def run() -> str:
            message_id = await self._seed_group(stream, group, consumer)
            outcome = await self.client.xautoclaim(stream, group, "c-auto", 0, start_id="0-0", count=10)
            claimed = outcome[1] if isinstance(outcome, (list, tuple)) and len(outcome) > 1 else []
            return f"seed_id={message_id} xautoclaim → {len(claimed or [])} 条"

        return await self._measure("XAUTOCLAIM", run)

    async def _probe_publish(self, prefix: str) -> ProbeResult:
        channel = f"{prefix}:publish:{uuid.uuid4().hex[:8]}"

        async def run() -> str:
            subscribers = await self.client.publish(channel, "hello")
            return f"channel={channel} subscribers={subscribers}"

        return await self._measure("PUBLISH", run)

    async def _probe_subscribe(self, prefix: str) -> ProbeResult:
        channel = f"{prefix}:subscribe:{uuid.uuid4().hex[:8]}"

        async def run() -> str:
            pubsub = self.client.pubsub()
            self._pubsubs.append(pubsub)
            await pubsub.subscribe(channel)
            await asyncio.sleep(0.05)
            await self.client.publish(channel, "hello")
            deadline = time.monotonic() + 2.0
            while time.monotonic() < deadline:
                message = await pubsub.get_message(ignore_subscribe_messages=True, timeout=0.2)
                if message and message.get("type") == "message":
                    return f"channel={channel} 收到 {message.get('data')!r}"
            raise TimeoutError("订阅后 2s 内未收到消息")

        return await self._measure("SUBSCRIBE", run)
