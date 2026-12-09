from __future__ import annotations

import importlib.util
import json
import logging
import os
import re
import shlex
import string
import time
from dataclasses import dataclass, field
from enum import StrEnum
from typing import Any

from app.trace import record_span

logger = logging.getLogger(__name__)

_SHELL_META_CHARS = re.compile(r"[|&;`$()<>#\n]")


_PROMPT_VAR_RE = re.compile(r"\{([A-Za-z_][A-Za-z0-9_]*)\}")


def _render_prompt_template(prompt: str, params: dict[str, Any]) -> str:
    text = string.Template(prompt).safe_substitute(params)
    return _PROMPT_VAR_RE.sub(
        lambda m: str(params[m.group(1)]) if m.group(1) in params else m.group(0),
        text,
    )


class SkillType(StrEnum):

    PROMPT = "prompt"
    PYTHON_SCRIPT = "python"
    SHELL_COMMAND = "shell"
    HTTP_REQUEST = "http"
    MCP_TOOL = "mcp"


class SkillStatus(StrEnum):

    ACTIVE = "active"
    INACTIVE = "inactive"
    ERROR = "error"


@dataclass
class SkillMetadata:

    skill_id: str
    name: str
    description: str
    type: SkillType
    version: str = "1.0.0"
    author: str = ""
    tags: list[str] = field(default_factory=list)
    input_schema: dict[str, Any] = field(default_factory=dict)
    output_schema: dict[str, Any] = field(default_factory=dict)
    config: dict[str, Any] = field(default_factory=dict)
    status: SkillStatus = SkillStatus.ACTIVE
    created_at: float = field(default_factory=time.time)
    updated_at: float = 0
    tenant_id: int = 0


@dataclass
class SkillExecutionResult:

    skill_id: str
    skill_name: str
    success: bool
    output: str = ""
    error: str = ""
    duration_ms: int = 0
    metadata: dict[str, Any] = field(default_factory=dict)
    trace_id: str = ""
    tenant_id: int = 0


class MCPClient:

    def __init__(self, server_url: str, transport: str = "http") -> None:
        self.server_url = server_url
        self.transport = transport
        self._tools_cache: list[dict[str, Any]] = []
        self._cache_time = 0.0

    async def discover_tools(self) -> list[dict[str, Any]]:
        if time.time() - self._cache_time < 300 and self._tools_cache:
            return self._tools_cache

        if self.transport == "stdio":
            response = await self._stdio_rpc("tools/list", {}, timeout=10.0)
            tools: list[dict[str, Any]] = response.get("result", {}).get("tools", [])
            self._tools_cache = tools
            self._cache_time = time.time()
            logger.info(
                f"Discovered {len(tools)} MCP tools via STDIO from {self.server_url}"
            )
            return tools

        if self.transport != "http":
            raise ValueError(f"Unsupported transport: {self.transport}")

        try:
            from app.http_client import shared_client

            async with shared_client() as client:
                http_resp = await client.post(
                    f"{self.server_url}/rpc",
                    json={
                        "jsonrpc": "2.0",
                        "id": 1,
                        "method": "tools/list",
                        "params": {},
                    },
                    timeout=10.0,
                )
                http_resp.raise_for_status()
                result = http_resp.json()

            tools = result.get("result", {}).get("tools", [])
            self._tools_cache = tools
            self._cache_time = time.time()

            logger.info(f"Discovered {len(tools)} MCP tools from {self.server_url}")
            return tools

        except Exception as e:
            logger.error(f"MCP tool discovery failed: {e}")
            return []

    async def call_tool(
        self,
        tool_name: str,
        arguments: dict[str, Any],
        trace_id: str = "",
        tenant_id: int = 0,
    ) -> SkillExecutionResult:
        start_time = time.time()

        if self.transport == "stdio":
            response = await self._stdio_rpc(
                "tools/call",
                {"name": tool_name, "arguments": arguments},
                timeout=30.0,
            )
            output = response.get("result", {}).get("content", "")
            is_error = response.get("error") is not None

            duration_ms = int((time.time() - start_time) * 1000)

            if trace_id:
                await record_span(
                    trace_id=trace_id,
                    span_name=f"mcp:{tool_name}",
                    duration_ms=duration_ms,
                    metadata={
                        "tool_name": tool_name,
                        "success": not is_error,
                        "tenant_id": tenant_id,
                    },
                    tenant_id=tenant_id,
                )

            return SkillExecutionResult(
                skill_id=f"mcp:{tool_name}",
                skill_name=tool_name,
                success=not is_error,
                output=json.dumps(output, ensure_ascii=False) if not is_error else "",
                error=(
                    json.dumps(response.get("error", {}), ensure_ascii=False)
                    if is_error
                    else ""
                ),
                duration_ms=duration_ms,
                trace_id=trace_id,
                tenant_id=tenant_id,
            )

        if self.transport != "http":
            raise ValueError(f"Unsupported transport: {self.transport}")

        try:
            from app.http_client import shared_client

            async with shared_client() as client:
                http_resp = await client.post(
                    f"{self.server_url}/rpc",
                    json={
                        "jsonrpc": "2.0",
                        "id": int(time.time() * 1000),
                        "method": "tools/call",
                        "params": {
                            "name": tool_name,
                            "arguments": arguments,
                        },
                    },
                    timeout=30.0,
                )
                http_resp.raise_for_status()
                result = http_resp.json()

            output = result.get("result", {}).get("content", "")
            is_error = result.get("error") is not None

            duration_ms = int((time.time() - start_time) * 1000)

            if trace_id:
                await record_span(
                    trace_id=trace_id,
                    span_name=f"mcp:{tool_name}",
                    duration_ms=duration_ms,
                    metadata={
                        "tool_name": tool_name,
                        "success": not is_error,
                        "tenant_id": tenant_id,
                    },
                    tenant_id=tenant_id,
                )

            return SkillExecutionResult(
                skill_id=f"mcp:{tool_name}",
                skill_name=tool_name,
                success=not is_error,
                output=json.dumps(output, ensure_ascii=False) if not is_error else "",
                error=(
                    json.dumps(result.get("error", {}), ensure_ascii=False)
                    if is_error
                    else ""
                ),
                duration_ms=duration_ms,
                trace_id=trace_id,
                tenant_id=tenant_id,
            )

        except Exception as e:
            duration_ms = int((time.time() - start_time) * 1000)

            logger.error(f"MCP tool call failed: {e}")
            return SkillExecutionResult(
                skill_id=f"mcp:{tool_name}",
                skill_name=tool_name,
                success=False,
                error=str(e),
                duration_ms=duration_ms,
                trace_id=trace_id,
                tenant_id=tenant_id,
            )


    async def _stdio_rpc(
        self,
        method: str,
        params: dict[str, Any],
        timeout: float = 30.0,
    ) -> dict[str, Any]:
        import asyncio

        cmd = shlex.split(self.server_url, posix=os.name != "nt")
        if not cmd:
            raise ValueError(
                "STDIO transport: server_url must be a command to execute "
                "(e.g. 'node /path/to/mcp-server.js')"
            )

        from app.tools.ssrf import command_allowed

        if not command_allowed(cmd[0]):
            raise ValueError(
                f"STDIO transport: command not allowed: {cmd[0]} "
                "(add its basename to the plugin command allowlist in admin settings)"
            )

        init_req = {
            "jsonrpc": "2.0",
            "id": 0,
            "method": "initialize",
            "params": {
                "protocolVersion": "2024-11-05",
                "capabilities": {},
                "clientInfo": {"name": "chiron-mcp-client", "version": "1.0.0"},
            },
        }
        actual_req = {
            "jsonrpc": "2.0",
            "id": 1,
            "method": method,
            "params": params,
        }
        payload = (json.dumps(init_req) + "\n" + json.dumps(actual_req) + "\n").encode()

        from app.plugins.audit import record_plugin

        try:
            proc = await asyncio.create_subprocess_exec(
                *cmd,
                stdin=asyncio.subprocess.PIPE,
                stdout=asyncio.subprocess.PIPE,
                stderr=asyncio.subprocess.PIPE,
            )
        except FileNotFoundError:
            record_plugin(
                plugin=cmd[0], action="skill_mcp_spawn", success=False, error="command not found"
            )
            raise RuntimeError(f"STDIO transport: command not found: {cmd[0]}") from None
        except Exception as e:
            record_plugin(plugin=cmd[0], action="skill_mcp_spawn", success=False, error=str(e))
            raise RuntimeError(f"STDIO transport: failed to spawn process: {e}") from e
        from app.isolation import attach_job

        _job = attach_job(proc, label=f"skill:{cmd[0]}")
        record_plugin(plugin=cmd[0], action="skill_mcp_spawn", success=True)

        try:
            stdout, stderr = await asyncio.wait_for(
                proc.communicate(payload),
                timeout=timeout,
            )
        except TimeoutError:
            proc.kill()
            await proc.wait()
            raise TimeoutError(f"MCP STDIO '{method}' timed out after {timeout}s") from None

        lines = stdout.decode(errors="replace").strip().splitlines()
        response: dict[str, Any] | None = None
        for line in reversed(lines):
            line = line.strip()
            if not line:
                continue
            try:
                parsed = json.loads(line)
            except json.JSONDecodeError:
                continue
            if isinstance(parsed, dict) and parsed.get("id") == 1:
                response = parsed
                break

        if response is None:
            err_snippet = stderr.decode(errors="replace")[:500]
            raise RuntimeError(
                f"MCP STDIO '{method}': no JSON-RPC response with id=1. "
                f"stdout_lines={len(lines)}, stderr={err_snippet}"
            )

        return response


class SkillManager:

    def __init__(self) -> None:
        self._skills: dict[str, SkillMetadata] = {}
        self._mcp_clients: dict[str, MCPClient] = {}

    async def register_skill(
        self,
        tenant_id: int,
        skill_id: str,
        name: str,
        description: str,
        type: SkillType,
        config: dict[str, Any],
        input_schema: dict[str, Any] | None = None,
        output_schema: dict[str, Any] | None = None,
    ) -> SkillMetadata:
        if output_schema is None:
            output_schema = {}
        if input_schema is None:
            input_schema = {}
        full_skill_id = f"{tenant_id}:{skill_id}"

        skill = SkillMetadata(
            skill_id=full_skill_id,
            name=name,
            description=description,
            type=type,
            tenant_id=tenant_id,
            config=config,
            input_schema=input_schema,
            output_schema=output_schema,
            updated_at=time.time(),
        )

        self._skills[full_skill_id] = skill

        if type == SkillType.MCP_TOOL:
            server_url = config.get("server_url", "")
            transport = config.get("transport", "http")
            if server_url:
                self._mcp_clients[full_skill_id] = MCPClient(server_url, transport)

        logger.info(
            f"Skill registered (id={full_skill_id}, name={name}, tenant={tenant_id})"
        )

        return skill

    async def unregister_skill(self, tenant_id: int, skill_id: str) -> bool:
        full_skill_id = f"{tenant_id}:{skill_id}"
        if full_skill_id in self._skills:
            del self._skills[full_skill_id]
            logger.info(f"Skill unregistered (id={full_skill_id})")
            return True
        return False

    async def list_skills(
        self,
        tenant_id: int,
        skill_type: SkillType | None = None,
        status: SkillStatus | None = None,
    ) -> list[SkillMetadata]:
        results = []
        for skill in self._skills.values():
            if skill.tenant_id != tenant_id:
                continue
            if skill_type and skill.type != skill_type:
                continue
            if status and skill.status != status:
                continue
            results.append(skill)

        return results

    async def execute_skill(
        self,
        tenant_id: int,
        skill_id: str,
        params: dict[str, Any],
        trace_id: str = "",
    ) -> SkillExecutionResult:
        start_time = time.time()

        full_skill_id = f"{tenant_id}:{skill_id}"
        skill_meta = self._skills.get(full_skill_id)

        if not skill_meta:
            return SkillExecutionResult(
                skill_id=full_skill_id,
                skill_name=skill_id,
                success=False,
                error=f"Skill not found: {full_skill_id}",
                tenant_id=tenant_id,
            )

        try:
            if skill_meta.type == SkillType.MCP_TOOL:
                mcp_client = self._mcp_clients.get(full_skill_id)
                if not mcp_client:
                    raise ValueError(f"MCP client not initialized for {full_skill_id}")

                result = await mcp_client.call_tool(
                    tool_name=skill_meta.name,
                    arguments=params,
                    trace_id=trace_id,
                    tenant_id=tenant_id,
                )

                return result

            elif skill_meta.type == SkillType.PROMPT:
                rendered = _render_prompt_template(skill_meta.config.get("template", ""), params)

                duration_ms = int((time.time() - start_time) * 1000)

                return SkillExecutionResult(
                    skill_id=full_skill_id,
                    skill_name=skill_meta.name,
                    success=True,
                    output=rendered,
                    duration_ms=duration_ms,
                    tenant_id=tenant_id,
                )

            elif skill_meta.type == SkillType.PYTHON_SCRIPT:
                return await self._execute_python_script(
                    skill_meta,
                    params,
                    full_skill_id,
                    tenant_id,
                    trace_id,
                    start_time,
                )

            elif skill_meta.type == SkillType.SHELL_COMMAND:
                return await self._execute_shell_command(
                    skill_meta,
                    params,
                    full_skill_id,
                    tenant_id,
                    trace_id,
                    start_time,
                )

            elif skill_meta.type == SkillType.HTTP_REQUEST:
                return await self._execute_http_request(
                    skill_meta,
                    params,
                    full_skill_id,
                    tenant_id,
                    trace_id,
                    start_time,
                )

            else:
                raise ValueError(f"Unsupported skill type: {skill_meta.type}")

        except Exception as e:
            duration_ms = int((time.time() - start_time) * 1000)

            logger.error(f"Skill execution failed (skill={full_skill_id}): {e}")
            return SkillExecutionResult(
                skill_id=full_skill_id,
                skill_name=skill_meta.name,
                success=False,
                error=str(e),
                duration_ms=duration_ms,
                tenant_id=tenant_id,
            )


    async def _execute_python_script(
        self,
        skill_meta: SkillMetadata,
        params: dict[str, Any],
        full_skill_id: str,
        tenant_id: int,
        trace_id: str,
        start_time: float,
    ) -> SkillExecutionResult:
        from app.tools.run_code import _check_static, _render_result, _safe_builtins

        code = skill_meta.config.get("code", "")
        timeout = int(skill_meta.config.get("timeout", 60))

        if not code.strip():
            raise ValueError("skill config missing 'code' field")

        denied = _check_static(code)
        if denied:
            raise ValueError(f"python script blocked by static guard: {denied}")

        import asyncio
        import contextlib
        import io

        ns: dict[str, Any] = {
            "params": params,
            "__builtins__": _safe_builtins(),
        }

        body = "\n".join(
            "    " + line if line.strip() else line for line in code.splitlines()
        )
        src = f"async def _skill_main():\n{body}\n"

        log_buf = io.StringIO()
        try:
            exec(compile(src, f"<skill:{skill_meta.name}>", "exec"), ns)
            main_fn = ns["_skill_main"]

            async def _run() -> Any:
                with contextlib.redirect_stdout(log_buf):
                    result = await main_fn()
                return result

            result = await asyncio.wait_for(_run(), timeout=timeout)
            output = json.dumps(
                {"result": _render_result(result), "logs": log_buf.getvalue()[-5000:]},
                ensure_ascii=False,
                default=str,
            )
            success = True
        except TimeoutError:
            output = ""
            raise ValueError(f"python script timed out after {timeout}s") from None
        except RuntimeError as e:
            if "blocked by runtime guard" in str(e):
                raise ValueError(f"python script blocked by runtime guard: {e}") from e
            raise
        finally:
            log_buf.close()

        duration_ms = int((time.time() - start_time) * 1000)

        if trace_id:
            await record_span(
                trace_id=trace_id,
                span_name=f"skill:python:{skill_meta.name}",
                duration_ms=duration_ms,
                metadata={"tenant_id": tenant_id, "success": True},
                tenant_id=tenant_id,
            )

        return SkillExecutionResult(
            skill_id=full_skill_id,
            skill_name=skill_meta.name,
            success=success,
            output=output,
            duration_ms=duration_ms,
            trace_id=trace_id,
            tenant_id=tenant_id,
        )


    async def _execute_shell_command(
        self,
        skill_meta: SkillMetadata,
        params: dict[str, Any],
        full_skill_id: str,
        tenant_id: int,
        trace_id: str,
        start_time: float,
    ) -> SkillExecutionResult:
        from app.tools.sandbox import run_in_sandbox

        command_template = skill_meta.config.get("command", "")
        timeout = int(skill_meta.config.get("timeout", 120))

        if not command_template.strip():
            raise ValueError("skill config missing 'command' field")

        safe_params = {}
        for k, v in params.items():
            if isinstance(v, str):
                safe_params[k] = v
            else:
                safe_params[k] = str(v)
            if _SHELL_META_CHARS.search(safe_params[k]):
                raise ValueError(f"shell meta characters not allowed in parameter '{k}'")
        try:
            command = command_template.format(**safe_params)
        except KeyError as e:
            raise ValueError(f"missing parameter in command template: {e}") from e
        except Exception as e:
            raise ValueError(f"command template render failed: {e}") from e

        result = await run_in_sandbox(command, timeout=timeout)

        duration_ms = int((time.time() - start_time) * 1000)

        if "error" in result:
            output = json.dumps(result, ensure_ascii=False)
            success = False
        else:
            output = json.dumps(result, ensure_ascii=False)
            success = result.get("exit_code", -1) == 0

        if trace_id:
            await record_span(
                trace_id=trace_id,
                span_name=f"skill:shell:{skill_meta.name}",
                duration_ms=duration_ms,
                metadata={"tenant_id": tenant_id, "exit_code": result.get("exit_code")},
                tenant_id=tenant_id,
            )

        return SkillExecutionResult(
            skill_id=full_skill_id,
            skill_name=skill_meta.name,
            success=success,
            output=output,
            error=result.get("error", ""),
            duration_ms=duration_ms,
            trace_id=trace_id,
            tenant_id=tenant_id,
        )


    async def _execute_http_request(
        self,
        skill_meta: SkillMetadata,
        params: dict[str, Any],
        full_skill_id: str,
        tenant_id: int,
        trace_id: str,
        start_time: float,
    ) -> SkillExecutionResult:
        from app.tools.ssrf import assert_safe_url

        if importlib.util.find_spec("httpx") is None:
            raise ValueError("httpx not installed — cannot execute HTTP request skill")

        url_template = skill_meta.config.get("url", "")
        method = skill_meta.config.get("method", "GET").upper()
        headers = skill_meta.config.get("headers", {})
        body_template = skill_meta.config.get("body_template", "")
        timeout = int(skill_meta.config.get("timeout", 30))
        expected_status = skill_meta.config.get("expected_status")

        if not url_template.strip():
            raise ValueError("skill config missing 'url' field")

        try:
            url = url_template.format(**params)
        except KeyError as e:
            raise ValueError(f"missing parameter in url template: {e}") from e
        except Exception as e:
            raise ValueError(f"url template render failed: {e}") from e

        body = ""
        if body_template:
            try:
                body = body_template.format(**params)
            except KeyError as e:
                raise ValueError(f"missing parameter in body template: {e}") from e
            except Exception as e:
                raise ValueError(f"body template render failed: {e}") from e

        assert_safe_url(url)

        from app.http_client import shared_client

        async with shared_client(timeout=timeout) as client:
            response = await client.request(
                method,
                url,
                headers=headers,
                content=body if body else None,
            )

        duration_ms = int((time.time() - start_time) * 1000)

        success = response.is_success
        if expected_status is not None:
            success = response.status_code == expected_status

        output = json.dumps(
            {
                "status_code": response.status_code,
                "headers": dict(response.headers),
                "body": response.text[:10000],
            },
            ensure_ascii=False,
        )

        if trace_id:
            await record_span(
                trace_id=trace_id,
                span_name=f"skill:http:{skill_meta.name}",
                duration_ms=duration_ms,
                metadata={
                    "tenant_id": tenant_id,
                    "url": url,
                    "method": method,
                    "status_code": response.status_code,
                },
                tenant_id=tenant_id,
            )

        return SkillExecutionResult(
            skill_id=full_skill_id,
            skill_name=skill_meta.name,
            success=success,
            output=output,
            duration_ms=duration_ms,
            trace_id=trace_id,
            tenant_id=tenant_id,
        )


_global_skill_manager: SkillManager | None = None


def get_skill_manager() -> SkillManager:
    global _global_skill_manager
    if _global_skill_manager is None:
        _global_skill_manager = SkillManager()
    return _global_skill_manager


