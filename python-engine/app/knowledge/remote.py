from __future__ import annotations

import logging
from typing import Any

from app.config import settings
from app.knowledge.errors import ProviderFailedError, ProviderUnavailableError
from app.knowledge.providers.base import (
    STATUS_DISABLED,
    STATUS_ERROR,
    STATUS_READY,
    AnswerResult,
    Citation,
    HealthResult,
    ProviderContext,
    SubmitResult,
    citation_doc_key,
    citation_in_scope,
)

logger = logging.getLogger(__name__)


def _token_fingerprint(token: str) -> str:
    import hashlib

    return hashlib.sha256(token.encode("utf-8")).hexdigest()[:12]


_LOCAL_SUFFIXES = {".pdf"}
_CLOUD_SUFFIXES = {".pdf", ".pptx", ".ppt", ".docx", ".doc"}


def _display_endpoint(url: str) -> str:
    from urllib.parse import urlsplit

    try:
        parts = urlsplit(str(url or ""))
        if not parts.scheme or not parts.hostname:
            return "(invalid endpoint)"
        host = parts.hostname
        if ":" in host and not host.startswith("["):
            host = f"[{host}]"
        port = f":{parts.port}" if parts.port else ""
        return f"{parts.scheme}://{host}{port}"
    except Exception:  # noqa: BLE001 — 诊断文案不能反过来抛错
        return "(invalid endpoint)"


class RemoteProvider:

    def __init__(
        self,
        *,
        mode: str,
        api_key: str = "",
        folder_id: str = "",
        user_folder_id: str = "",
    ) -> None:
        self.name = mode
        self._mode = mode
        self._api_key = api_key
        self._folder_id = folder_id
        self._user_folder_id = user_folder_id


    def _base_url(self) -> str:
        from app.knowledge import runtime

        return runtime.current_url()

    async def _post(self, path: str, payload: dict[str, Any]) -> dict[str, Any]:
        import httpx

        base = self._base_url()
        if not base:
            raise ProviderUnavailableError(
                "内置检索服务未启动（KNOWLEDGE_SERVICE_URL 未配置）：重启应用会自动拉起，"
                "或手动运行 pageindex-service"
            )
        token = str(getattr(settings, "internal_token", "") or "")
        if not token:
            raise ProviderUnavailableError("INTERNAL_TOKEN 未配置，无法调用知识库服务")
        display = _display_endpoint(base)
        try:
            async with httpx.AsyncClient(
                base_url=base,
                timeout=float(getattr(settings, "knowledge_service_timeout", 120.0)),
                headers={"X-Internal-Token": token},
            ) as client:
                resp = await client.post(path, json=payload)
        except Exception as exc:  # noqa: BLE001 — 服务不可达 = provider 不可用，不是 500
            raise ProviderUnavailableError(f"检索服务不可达（{display}）：{exc}") from exc
        if resp.status_code == 401:
            raise ProviderUnavailableError(
                "检索服务拒绝内部令牌（HTTP 401，"
                f"endpoint={display}，engine_token_sha256={_token_fingerprint(token)}）："
                "引擎与 pageindex-service 的 INTERNAL_TOKEN 不一致；"
                "请确认两者使用同一 APP_SECRET 派生（chiron-internal），"
                "或显式配置相同的 INTERNAL_TOKEN"
            )
        if resp.status_code >= 400:
            detail = ""
            try:
                detail = str((resp.json() or {}).get("detail") or "")
            except Exception:  # noqa: BLE001
                detail = resp.text[:200]
            raise ProviderFailedError(detail or f"知识库服务返回 {resp.status_code}")
        try:
            return dict(resp.json() or {})
        except Exception as exc:  # noqa: BLE001
            raise ProviderFailedError(f"知识库服务返回非 JSON: {exc}") from exc

    def _ctx_payload(self, ctx: ProviderContext) -> dict[str, Any]:
        from app.knowledge.settings_store import kb_model_overrides

        return {
            "mode": self._mode,
            "kb_id": ctx.kb_id,
            "tenant_id": "" if not ctx.tenant_id else str(ctx.tenant_id),
            "user_id": ctx.user_id,
            "doc_ids": list(ctx.doc_ids),
            "index_ref": ctx.index_ref or self._folder_id,
            "user_folder_id": self._user_folder_id,
            "api_key": self._api_key,
            "llm": {},
            "models": kb_model_overrides(ctx.config),
        }


    def health(self) -> HealthResult:
        base = self._base_url()
        if not base:
            return HealthResult(
                False,
                STATUS_DISABLED,
                "内置检索服务未启动（KNOWLEDGE_SERVICE_URL 未配置）：重启应用会自动拉起，"
                "或手动运行 pageindex-service",
            )
        if not str(getattr(settings, "internal_token", "") or ""):
            return HealthResult(
                False,
                STATUS_DISABLED,
                "内部凭据未就绪（INTERNAL_TOKEN 未配置），引擎与检索服务无法互信；请重启应用",
            )
        if self._mode == "cloud" and not self._api_key:
            return HealthResult(False, STATUS_DISABLED, "未配置 PageIndex Cloud API key")
        return HealthResult(True, STATUS_READY, "")

    async def probe(self) -> HealthResult:
        import httpx

        base = self._base_url()
        if not base:
            return HealthResult(
                False,
                STATUS_DISABLED,
                "内置检索服务未启动（KNOWLEDGE_SERVICE_URL 未配置）：重启应用会自动拉起，"
                "或手动运行 pageindex-service",
            )
        try:
            async with httpx.AsyncClient(base_url=base, timeout=10.0) as client:
                resp = await client.get("/healthz")
            body = dict(resp.json() or {})
            if resp.status_code >= 400:
                return HealthResult(
                    False, STATUS_ERROR, f"检索服务健康检查失败（HTTP {resp.status_code}，{_display_endpoint(base)}）"
                )
            if not body.get("ok"):
                status = str(body.get("status") or STATUS_ERROR)
                detail = str(body.get("detail") or "").strip()
                return HealthResult(
                    False,
                    status if status in (STATUS_DISABLED, STATUS_ERROR) else STATUS_ERROR,
                    f"{detail or '检索服务自报不可用'}（{_display_endpoint(base)}）",
                )
            if self._mode != "cloud" and body.get("worker_alive") is False:
                return HealthResult(
                    False,
                    STATUS_ERROR,
                    "索引执行器未运行（pageindex-worker 没有心跳）：请重启知识库服务，"
                    "或查看后台「服务/诊断」中的组件状态",
                )
            return HealthResult(True, STATUS_READY, "")
        except Exception as exc:  # noqa: BLE001
            return HealthResult(False, STATUS_ERROR, f"检索服务不可达（{_display_endpoint(base)}）：{exc}")

    def supports(self, filename: str) -> bool:
        suffix = filename[filename.rfind("."):].lower() if "." in filename else ""
        return suffix in (_CLOUD_SUFFIXES if self._mode == "cloud" else _LOCAL_SUFFIXES)

    async def prepare_index(self, ctx: ProviderContext) -> str:
        body = await self._post("/v1/prepare", self._ctx_payload(ctx))
        return str(body.get("index_ref") or "")

    async def submit_document(
        self, ctx: ProviderContext, *, doc_id: str, filename: str, data: bytes, file_type: str
    ) -> SubmitResult:
        raise ProviderUnavailableError(
            "索引由 pageindex-worker 执行（引擎不装 PageIndex SDK）；请通过 /build 投递任务"
        )

    async def delete_document(self, ctx: ProviderContext, *, pageindex_doc_id: str) -> None:
        if not pageindex_doc_id:
            return
        try:
            await self._post(
                "/v1/delete",
                {**self._ctx_payload(ctx), "pageindex_doc_id": pageindex_doc_id},
            )
        except Exception as exc:  # noqa: BLE001 — 与既有语义一致：删除失败不阻断本地删除
            logger.warning("remote delete failed id=%s: %s", pageindex_doc_id, exc)

    async def answer(self, ctx: ProviderContext, *, question: str) -> AnswerResult:
        body = await self._post("/v1/answer", {**self._ctx_payload(ctx), "question": question})
        citations = [
            Citation(
                doc_name=str(item.get("doc_name") or ""),
                page=item.get("page") if isinstance(item.get("page"), int) else None,
                block_id=str(item.get("block_id") or ""),
                snippet=str(item.get("snippet") or ""),
                doc_id=citation_doc_key(
                    str(item.get("doc_name") or ""), ctx.doc_ids
                ),
                kb_id=ctx.kb_id,
            )
            for item in (body.get("citations") or [])
            if isinstance(item, dict)
        ]
        strays = [
            c.doc_name
            for c in citations
            if c.doc_name and not citation_in_scope(c.doc_name, ctx.doc_ids)
        ]
        if strays:
            logger.warning("remote answer out-of-scope citations: %s", strays[:3])
            raise ProviderFailedError("检索结果包含知识库范围外的文档，已拒绝返回")
        return AnswerResult(answer=str(body.get("answer") or ""), citations=citations)

    def agent_tools(self, ctx: ProviderContext) -> list[Any]:
        return []

    def agent_instructions(self, ctx: ProviderContext) -> str:
        return ""
