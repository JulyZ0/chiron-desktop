#!/usr/bin/env python3

from __future__ import annotations

import json
import os
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PROMPT_TOKENS = 42
COMPLETION_TOKENS = 7

ANSWER_TEXT = "pong from the integration fake LLM; the fixture codeword is ORANGE-COMPASS."


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"


    def log_message(self, fmt: str, *args: object) -> None:  # noqa: D102
        sys.stderr.write("[fake-llm] " + (fmt % args) + "\n")

    def _send_json(self, status: int, payload: dict) -> None:
        body = json.dumps(payload).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _send_sse(self, frames: list[str]) -> None:
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream; charset=utf-8")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Connection", "close")
        self.end_headers()
        for frame in frames:
            self.wfile.write(frame.encode("utf-8"))
            self.wfile.flush()
        self.close_connection = True


    def do_GET(self) -> None:  # noqa: N802
        if self.path.rstrip("/") in ("/healthz", "/health"):
            self._send_json(200, {"status": "ok"})
            return
        if self.path.rstrip("/").endswith("/models"):
            self._send_json(
                200,
                {
                    "object": "list",
                    "data": [
                        {"id": "deepseek-chat", "object": "model", "owned_by": "integration"},
                        {"id": "mock-model", "object": "model", "owned_by": "integration"},
                    ],
                },
            )
            return
        self._send_json(404, {"error": {"message": "not found"}})

    def do_POST(self) -> None:  # noqa: N802
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length) if length else b"{}"
        try:
            body = json.loads(raw.decode("utf-8") or "{}")
        except json.JSONDecodeError:
            self._send_json(400, {"error": {"message": "invalid json"}})
            return

        path = self.path.split("?", 1)[0].rstrip("/")
        if path.endswith("/chat/completions"):
            if bool(body.get("stream")):
                self._stream_completion(body)
            else:
                self._json_completion(body)
            return
        self._send_json(404, {"error": {"message": f"unsupported path: {self.path}"}})

    def _json_completion(self, body: dict) -> None:
        model = str(body.get("model") or "deepseek-chat")
        self._send_json(
            200,
            {
                "id": "chatcmpl-integration",
                "object": "chat.completion",
                "created": int(time.time()),
                "model": model,
                "choices": [
                    {
                        "index": 0,
                        "message": {"role": "assistant", "content": ANSWER_TEXT},
                        "finish_reason": "stop",
                    }
                ],
                "usage": {
                    "prompt_tokens": PROMPT_TOKENS,
                    "completion_tokens": COMPLETION_TOKENS,
                    "total_tokens": PROMPT_TOKENS + COMPLETION_TOKENS,
                },
            },
        )

    def _stream_completion(self, body: dict) -> None:
        model = str(body.get("model") or "deepseek-chat")
        chunk_id = "chatcmpl-integration"
        created = int(time.time())

        def frame(payload: dict) -> str:
            return "data: " + json.dumps(payload, separators=(",", ":")) + "\n\n"

        base = {"id": chunk_id, "object": "chat.completion.chunk", "created": created, "model": model}
        frames = [
            frame({**base, "choices": [{"index": 0, "delta": {"role": "assistant", "content": ANSWER_TEXT}, "finish_reason": None}]}),
            frame({**base, "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]}),
            frame(
                {
                    **base,
                    "choices": [],
                    "usage": {
                        "prompt_tokens": PROMPT_TOKENS,
                        "completion_tokens": COMPLETION_TOKENS,
                        "total_tokens": PROMPT_TOKENS + COMPLETION_TOKENS,
                    },
                }
            ),
            "data: [DONE]\n\n",
        ]
        self._send_sse(frames)


def resolve_port() -> int:
    raw = os.environ.get("FAKE_LLM_PORT", "").strip()
    if raw:
        try:
            port = int(raw)
        except ValueError:
            raise SystemExit(f"[fake-llm] FAKE_LLM_PORT 不是整数: {raw!r}") from None
        if not 0 < port < 65536:
            raise SystemExit(f"[fake-llm] FAKE_LLM_PORT 超出范围: {port}")
        return port
    return 8081


def main() -> None:
    port = resolve_port()
    server = ThreadingHTTPServer(("0.0.0.0", port), Handler)
    print(f"[fake-llm] listening on :{port}", flush=True)
    server.serve_forever()


if __name__ == "__main__":
    main()
