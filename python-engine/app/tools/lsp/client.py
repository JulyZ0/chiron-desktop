from __future__ import annotations

import asyncio
import inspect
import json
import logging
from collections.abc import Awaitable, Callable, Mapping
from typing import Any, Protocol

logger = logging.getLogger(__name__)

MAX_CONTENT_LENGTH = 8 * 1024 * 1024

CONTENT_LENGTH = "content-length"


class LspProtocolError(RuntimeError):
    pass


class LspTransportError(RuntimeError):
    pass


class LspRpcError(RuntimeError):

    def __init__(
        self,
        code: int,
        message: str,
        *,
        data: Any = None,
        request_id: int | None = None,
    ) -> None:
        super().__init__(f"语言服务器返回错误 [{code}] {message}")
        self.code = code
        self.message = message
        self.data = data
        self.request_id = request_id


class LspTimeoutError(TimeoutError):
    pass


class Writer(Protocol):

    def write(self, data: bytes) -> None: ...

    async def drain(self) -> None: ...




def encode_message(message: Mapping[str, Any]) -> bytes:
    body = json.dumps(message, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    return b"Content-Length: %d\r\n\r\n" % len(body) + body


async def read_headers(reader: asyncio.StreamReader) -> dict[str, str] | None:
    headers: dict[str, str] = {}
    while True:
        try:
            line = await reader.readline()
        except ValueError as exc:
            raise LspProtocolError(f"消息头过长或不合法：{exc}") from None
        if line == b"":
            if not headers:
                return None
            raise LspProtocolError("消息头没有以空行结束就遇到 EOF")
        if line in (b"\r\n", b"\n"):
            return headers
        name, sep, value = line.decode("ascii", "replace").partition(":")
        if not sep:
            raise LspProtocolError(f"消息头行缺少冒号：{line[:40]!r}")
        headers[name.strip().lower()] = value.strip()


def parse_content_length(
    headers: Mapping[str, str], max_content_length: int = MAX_CONTENT_LENGTH
) -> int:
    raw = headers.get(CONTENT_LENGTH)
    if raw is None:
        raise LspProtocolError("消息头缺少 Content-Length")
    try:
        length = int(raw)
    except ValueError:
        raise LspProtocolError(f"Content-Length 不是整数：{raw!r}") from None
    if length < 0:
        raise LspProtocolError(f"Content-Length 为负数：{length}")
    if length > max_content_length:
        raise LspProtocolError(
            f"Content-Length {length} 超过上限 {max_content_length} 字节，拒绝读取"
            "（对端可能已损坏，读下去会打爆内存）"
        )
    return length


async def read_message(
    reader: asyncio.StreamReader,
    *,
    max_content_length: int = MAX_CONTENT_LENGTH,
) -> dict[str, Any] | None:
    headers = await read_headers(reader)
    if headers is None:
        return None
    length = parse_content_length(headers, max_content_length)
    try:
        body = await reader.readexactly(length)
    except asyncio.IncompleteReadError as exc:
        raise LspProtocolError(
            f"消息体不完整：声明 {length} 字节，实得 {len(exc.partial)} 字节"
        ) from None
    try:
        message = json.loads(body)
    except (json.JSONDecodeError, UnicodeDecodeError) as exc:
        raise LspProtocolError(f"消息体不是合法 JSON：{exc}") from None
    if not isinstance(message, dict):
        raise LspProtocolError("JSON-RPC 消息必须是对象")
    return message




def _normalize_error(error: Any, request_id: int) -> LspRpcError:
    if isinstance(error, dict):
        code = error.get("code")
        message = error.get("message")
        data = error.get("data")
        resolved_code = code if isinstance(code, int) else -32603
        resolved_message = (
            message if isinstance(message, str) and message else f"（错误消息缺失，data={data!r}）"
        )
        return LspRpcError(resolved_code, resolved_message, data=data, request_id=request_id)
    if isinstance(error, str):
        return LspRpcError(0, error, request_id=request_id)
    return LspRpcError(-32603, f"无法识别的错误形态：{error!r}", request_id=request_id)


ServerRequestHandler = Callable[[dict[str, Any]], Awaitable[dict[str, Any] | None] | dict[str, Any] | None]
NotificationHandler = Callable[[dict[str, Any]], Any]


class JsonRpcClient:

    def __init__(
        self,
        reader: asyncio.StreamReader,
        writer: Writer,
        *,
        request_timeout: float = 20.0,
        max_content_length: int = MAX_CONTENT_LENGTH,
        name: str = "lsp",
    ) -> None:
        self._reader = reader
        self._writer = writer
        self._request_timeout = request_timeout
        self._max_content_length = max_content_length
        self._name = name
        self._pending: dict[int, asyncio.Future[Any]] = {}
        self._write_lock = asyncio.Lock()
        self._next_id = 0
        self._background: set[asyncio.Task[None]] = set()
        self._reader_task: asyncio.Task[None] | None = None
        self._notification_handlers: dict[str, NotificationHandler] = {}
        self._server_request_handler: ServerRequestHandler | None = None
        self._closed = False
        self.last_protocol_error = ""
        self.request_count = 0


    def start(self) -> None:
        if self._reader_task is None:
            self._reader_task = asyncio.create_task(self._read_loop())

    def on_notification(self, method: str, handler: NotificationHandler) -> None:
        self._notification_handlers[method] = handler

    def on_server_request(self, handler: ServerRequestHandler) -> None:
        self._server_request_handler = handler

    async def aclose(self, *, reason: str = "客户端已关闭") -> None:
        if self._closed:
            return
        self._closed = True
        self._fail_pending(LspTransportError(reason))
        tasks = [*self._background]
        if self._reader_task is not None:
            tasks.append(self._reader_task)
            self._reader_task = None
        for task in tasks:
            task.cancel()
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)

    @property
    def closed(self) -> bool:
        return self._closed

    @property
    def pending(self) -> int:
        return len(self._pending)


    async def notify(self, method: str, params: Mapping[str, Any] | None = None) -> None:
        message: dict[str, Any] = {"jsonrpc": "2.0", "method": method}
        if params is not None:
            message["params"] = dict(params)
        await self._write(message)

    async def request(
        self,
        method: str,
        params: Mapping[str, Any] | None = None,
        *,
        timeout: float | None = None,
    ) -> Any:
        if not method:
            raise ValueError("method 不能为空")
        limit = self._request_timeout if timeout is None else timeout
        if limit <= 0:
            raise ValueError(f"timeout 必须为正数，实得 {limit}")
        self._ensure_open()
        self._next_id += 1
        request_id = self._next_id
        future: asyncio.Future[Any] = asyncio.get_running_loop().create_future()
        self._pending[request_id] = future
        self.request_count += 1
        message: dict[str, Any] = {"jsonrpc": "2.0", "id": request_id, "method": method}
        if params is not None:
            message["params"] = dict(params)
        try:
            await self._write(message)
            return await asyncio.wait_for(asyncio.shield(future), timeout=limit)
        except TimeoutError as exc:
            self._pending.pop(request_id, None)
            future.cancel()
            raise LspTimeoutError(
                f"语言服务器在 {limit:g}s 内没有响应方法 {method}（id={request_id}）"
            ) from exc
        except BaseException:
            self._pending.pop(request_id, None)
            future.cancel()
            raise

    async def _write(self, message: Mapping[str, Any]) -> None:
        self._ensure_open()
        data = encode_message(message)
        try:
            async with self._write_lock:
                self._writer.write(data)
                await self._writer.drain()
        except (ConnectionError, OSError) as exc:
            raise LspTransportError(f"写入语言服务器失败：{exc}") from exc

    def _ensure_open(self) -> None:
        if self._closed:
            raise ConnectionError(f"{self._name} 连接已关闭")


    async def _read_loop(self) -> None:
        try:
            while True:
                try:
                    message = await read_message(
                        self._reader, max_content_length=self._max_content_length
                    )
                except LspProtocolError as exc:
                    self.last_protocol_error = str(exc)
                    logger.warning("%s：丢弃一条不合法消息：%s", self._name, exc)
                    continue
                if message is None:
                    break
                self._dispatch(message)
        except asyncio.CancelledError:
            raise
        except (ConnectionError, OSError) as exc:
            self.last_protocol_error = str(exc)
            logger.warning("%s：读取失败：%s", self._name, exc)
        finally:
            self._fail_pending(LspTransportError(f"{self._name} 的 stdout 已结束，没有响应"))

    def _dispatch(self, message: dict[str, Any]) -> None:
        method = message.get("method")
        if isinstance(method, str):
            if "id" in message:
                self._spawn(self._handle_server_request(message))
            else:
                self._handle_notification(method, message)
            return

        request_id = message.get("id")
        if not isinstance(request_id, int) or isinstance(request_id, bool):
            logger.warning("%s：忽略 id 不合法的响应（id=%r）", self._name, request_id)
            return
        future = self._pending.pop(request_id, None)
        if future is None or future.done():
            logger.debug("%s：忽略迟到/未知的响应 id=%r", self._name, request_id)
            return
        has_result = "result" in message
        has_error = "error" in message
        if has_result and has_error:
            future.set_exception(
                LspProtocolError(f"响应 id={request_id} 同时带 result 与 error")
            )
        elif has_error:
            future.set_exception(_normalize_error(message.get("error"), request_id))
        elif has_result:
            future.set_result(message.get("result"))
        else:
            future.set_exception(LspProtocolError(f"响应 id={request_id} 既无 result 也无 error"))

    def _handle_notification(self, method: str, message: dict[str, Any]) -> None:
        handler = self._notification_handlers.get(method)
        if handler is None:
            logger.debug("%s：忽略通知 %s", self._name, method)
            return
        params = message.get("params")
        payload = params if isinstance(params, dict) else {}
        try:
            result = handler(payload)
        except Exception:  # noqa: BLE001 - 通知处理器坏了不该拖垮读循环
            logger.exception("%s：通知处理器 %s 抛异常", self._name, method)
            return
        if inspect.isawaitable(result):
            self._spawn(_await_silently(result, label=method))

    async def _handle_server_request(self, message: dict[str, Any]) -> None:
        request_id = message.get("id")
        response: dict[str, Any] = {"jsonrpc": "2.0", "id": request_id}
        try:
            if self._server_request_handler is not None:
                produced = self._server_request_handler(message)
                payload = await produced if inspect.isawaitable(produced) else produced
                if isinstance(payload, dict):
                    response.update(payload)
                else:
                    response["result"] = None
            else:
                response.update(self._default_server_response(message))
        except Exception:  # noqa: BLE001 - 对端请求处理失败也要回一条错误，不能静默
            logger.exception("%s：处理服务器请求失败", self._name)
            response.pop("result", None)
            response["error"] = {"code": -32603, "message": "客户端内部错误"}
        try:
            await self._write(response)
        except (ConnectionError, OSError, LspTransportError):
            logger.debug("%s：回写服务器请求的响应失败（连接可能已关）", self._name)

    @staticmethod
    def _default_server_response(message: dict[str, Any]) -> dict[str, Any]:
        method = message.get("method")
        if method == "workspace/configuration":
            params = message.get("params") or {}
            items = params.get("items") if isinstance(params, dict) else None
            count = len(items) if isinstance(items, list) else 0
            return {"result": [None] * count}
        if method in (
            "client/registerCapability",
            "client/unregisterCapability",
            "window/workDoneProgress/create",
            "window/showMessageRequest",
            "workspace/workspaceFolders",
        ):
            return {"result": None}
        return {"error": {"code": -32601, "message": f"客户端不支持服务器请求 {method}"}}

    def _spawn(self, coroutine: Awaitable[None]) -> None:
        task = asyncio.ensure_future(coroutine)
        self._background.add(task)
        task.add_done_callback(self._background.discard)

    def _fail_pending(self, error: BaseException) -> None:
        pending, self._pending = self._pending, {}
        for future in pending.values():
            if not future.done():
                future.set_exception(error)


async def _await_silently(awaitable: Awaitable[Any], *, label: str) -> None:
    try:
        await awaitable
    except asyncio.CancelledError:
        raise
    except Exception:  # noqa: BLE001
        logger.exception("通知处理失败：%s", label)
