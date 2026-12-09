from __future__ import annotations

import logging
import os
import re
import tempfile
from collections.abc import Iterable
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

logger = logging.getLogger(__name__)

_UNSAFE_NAME_RE = re.compile(r"[^A-Za-z0-9._-]+")
_UNSAFE_FOLDER_RE = re.compile(r"[^A-Za-z0-9._-]+")

_LOCAL_SUFFIXES = {".pdf"}
_CLOUD_SUFFIXES = {".pdf", ".pptx", ".ppt", ".docx", ".doc"}

_LITELLM_HEADERS_INSTALLED = False


def _install_litellm_headers(models: Any, backend: dict[str, object]) -> None:
    global _LITELLM_HEADERS_INSTALLED
    if _LITELLM_HEADERS_INSTALLED:
        return
    try:
        from app import models as models_mod
    except Exception:  # noqa: BLE001 — 导入失败不该让"建客户端"这一步失败
        return
    provider = ""
    if models is not None and getattr(models, "ready", lambda: False)():
        provider = str(getattr(models, "provider", "") or "")
    headers = models_mod.opencode_headers(
        provider, str(backend.get("base_url") or "")
    )
    if not headers:
        return
    try:
        import httpx
        import litellm
    except Exception as exc:  # noqa: BLE001 — 依赖缺失时保持原行为（SDK 会报更具体的原因）
        logger.warning("litellm headers install skipped: %s", exc)
        return
    if getattr(litellm, "client_session", None) is None:
        litellm.client_session = httpx.Client(headers=headers)
    if getattr(litellm, "aclient_session", None) is None:
        litellm.aclient_session = httpx.AsyncClient(headers=headers)
    _LITELLM_HEADERS_INSTALLED = True
    logger.info("litellm global session headers installed for OpenCode")


class _ModelErrorCapture(logging.Handler):

    def __init__(self) -> None:
        super().__init__(level=logging.ERROR)
        self.last = ""

    def emit(self, record: logging.LogRecord) -> None:  # pragma: no cover - 纯旁路
        try:
            msg = record.getMessage()
        except Exception:  # noqa: BLE001
            return
        if "LLM completion failed" in msg or msg.startswith("Error:"):
            self.last = re.sub(r"(sk-[A-Za-z0-9_-]{4})[A-Za-z0-9_-]+", r"***", msg)[-500:]


class PageIndexError(RuntimeError):
    pass


class OutOfScopeCitationsError(PageIndexError):
    pass


class UnsupportedDocumentError(PageIndexError):
    pass


def sdk_version() -> str:
    try:
        import importlib.metadata as md

        return f"pageindex=={md.version('pageindex')}"
    except Exception:  # noqa: BLE001
        return "pageindex==unknown"




def doc_prefix(doc_id: str) -> str:
    return (doc_id or "").replace("-", "")


def citation_doc_id(doc_name: str) -> str:
    head, sep, _ = (doc_name or "").strip().partition("-")
    return head if sep else ""


def citation_in_scope(doc_name: str, doc_ids: Iterable[str]) -> bool:
    parsed = citation_doc_id(doc_name)
    if not parsed:
        logger.warning("knowledge: citation without a recognizable doc prefix: %r", doc_name)
        return False
    return parsed in {doc_prefix(d) for d in doc_ids if d}
def guard_citations(citations: list[dict[str, Any]], doc_ids: Iterable[str]) -> None:
    allowed = {d for d in doc_ids if d}
    strays = [
        c.get("doc_name")
        for c in citations
        if c.get("doc_name") and not citation_in_scope(str(c["doc_name"]), allowed)
    ]
    if strays:
        logger.warning("knowledge: out-of-scope citations: %s", strays[:3])
        raise OutOfScopeCitationsError("检索结果包含知识库范围外的文档，已拒绝返回")


def _folder_name(value: str, fallback: str) -> str:
    cleaned = _UNSAFE_FOLDER_RE.sub("-", value or "").strip("-")
    return cleaned[:60] or fallback


@dataclass(frozen=True)
class RequestContext:

    kb_id: str
    tenant_id: str = ""
    user_id: str = ""
    doc_ids: tuple[str, ...] = ()
    index_ref: str = ""
    user_folder_id: str = ""
    api_key: str = ""
    llm: dict[str, Any] = field(default_factory=dict)

    def redacted(self) -> dict[str, Any]:
        return {
            "kb_id": self.kb_id,
            "tenant_id": self.tenant_id,
            "user_id": self.user_id,
            "doc_count": len(self.doc_ids),
            "has_api_key": bool(self.api_key),
            "has_llm": bool(self.llm),
        }


@dataclass(frozen=True)
class SubmitResult:
    doc_id: str
    page_count: int = 0


@dataclass(frozen=True)
class AnswerResult:
    answer: str
    citations: list[dict[str, Any]] = field(default_factory=list)


class Adapter:

    def __init__(self, *, mode: str, cfg: Any, models: Any = None) -> None:
        self._mode = mode
        self._cfg = cfg
        self._models = models


    def _selfhosted_models(self, *, session_id: str = "") -> tuple[str, str, dict[str, object]]:
        models = self._models
        if models is not None and getattr(models, "ready", lambda: False)():
            return (
                models.index_model or models.chat_model,
                models.chat_model,
                models.llm_backend(session_id=session_id),
            )
        return (
            self._cfg.selfhosted_index_model,
            self._cfg.selfhosted_chat_model,
            self._cfg.llm_backend(session_id=session_id),
        )

    def _client(self, ctx: RequestContext, *, summary_concurrency: int | None = None) -> Any:
        if self._mode == "cloud":
            from pageindex import PageIndexClient

            if not ctx.api_key:
                raise PageIndexError("Cloud 模式缺少用户 API key")
            return PageIndexClient(
                api_key=ctx.api_key,
                index="cloud",
                chat_model=self._cfg.cloud_chat_model,
                chat_backend=ctx.llm or None,
            )

        from pageindex import PageIndexLocalClient

        index_model, chat_model, cfg_backend = self._selfhosted_models(
            session_id=f"chiron-kb-{ctx.kb_id or 'default'}"
        )
        _install_litellm_headers(self._models, cfg_backend)
        if not index_model or not chat_model:
            from app.models import unavailable_detail

            if self._models is not None:
                raise PageIndexError(unavailable_detail(self._models))
            raise PageIndexError("自托管索引/问答模型未配置（KNOWLEDGE_SELFHOSTED_*）")
        storage = self.storage_path(ctx)
        if not Path(storage).is_dir():
            try:
                Path(storage).mkdir(parents=True, exist_ok=True)
            except OSError as exc:
                raise PageIndexError(
                    f"索引目录不可用: {storage}"
                    "（search 侧应为只读挂载，目录需由 pageindex-worker 先创建）"
                ) from exc
        return PageIndexLocalClient(
            index_model=index_model,
            index_backend=ctx.llm or cfg_backend or None,
            chat_model=chat_model,
            chat_backend=ctx.llm or cfg_backend or None,
            storage_path=storage,
            optimize=self._cfg.selfhosted_optimize,
            summary_concurrency=summary_concurrency or getattr(
                self._cfg, "selfhosted_summary_concurrency", 4
            ) or 4,
        )

    def storage_path(self, ctx: RequestContext) -> str:
        return os.path.join(self._cfg.selfhosted_root, ctx.tenant_id or "_", ctx.kb_id or "_")

    def supports(self, filename: str) -> bool:
        suffix = Path(filename).suffix.lower()
        return suffix in (_CLOUD_SUFFIXES if self._mode == "cloud" else _LOCAL_SUFFIXES)


    def _find_folder(self, client: Any, name: str, parent_id: str | None) -> str:
        data = client.list_folders(parent_folder_id=parent_id) or {}
        for item in data.get("folders") or []:
            if not isinstance(item, dict) or str(item.get("name") or "") != name:
                continue
            if (item.get("parent_folder_id") or None) == parent_id:
                return str(item.get("id") or "")
        return ""

    def _ensure_folder(self, client: Any, name: str, parent_id: str | None) -> str:
        found = self._find_folder(client, name, parent_id)
        if found:
            return found
        try:
            created = client.create_folder(name, parent_folder_id=parent_id)
        except Exception as exc:  # noqa: BLE001 — 并发下可能已被另一任务建好
            again = self._find_folder(client, name, parent_id)
            if again:
                return again
            raise PageIndexError(f"创建 PageIndex folder 失败: {exc}") from exc
        folder_id = str(((created or {}).get("folder") or {}).get("id") or "")
        if not folder_id:
            raise PageIndexError("创建 PageIndex folder 未返回 id")
        return folder_id

    def ensure_kb_folder(self, ctx: RequestContext) -> tuple[str, str]:
        if self._mode != "cloud":
            return "", ""
        if ctx.index_ref:
            return ctx.index_ref, ctx.user_folder_id
        client = self._client(ctx)
        user_folder = ctx.user_folder_id or self._ensure_folder(
            client, _folder_name(ctx.user_id, "chiron-user"), None
        )
        kb_folder = self._ensure_folder(
            client, _folder_name(ctx.kb_id, "kb"), user_folder
        )
        return kb_folder, user_folder


    def submit_bytes(
        self, ctx: RequestContext, *, doc_id: str, filename: str, data: bytes
    ) -> SubmitResult:
        if not self.supports(filename or f"{doc_id}.pdf"):
            raise UnsupportedDocumentError(
                f"{self._mode} 模式不支持该类型: {Path(filename).suffix or '未知'}"
            )
        client = self._client(ctx)
        folder_id = ""
        if self._mode == "cloud":
            folder_id, _ = self.ensure_kb_folder(ctx)

        stem = _UNSAFE_NAME_RE.sub("_", Path(filename).stem)[:60] or "doc"
        suffix = Path(filename).suffix.lower() or ".pdf"
        fd, path = tempfile.mkstemp(prefix=f"{doc_prefix(doc_id)}-", suffix=f"_{stem}{suffix}")
        capture = _ModelErrorCapture()
        root_logger = logging.getLogger()
        root_logger.addHandler(capture)
        try:
            with os.fdopen(fd, "wb") as handle:
                handle.write(data)
            try:
                result = client.submit_document(path, folder_id=folder_id or None, wait=True)
            except Exception as first_exc:  # noqa: BLE001
                if (
                    self._mode == "selfhosted"
                    and "Summary generation failed for all nodes" in str(first_exc)
                    and (getattr(self._cfg, "selfhosted_summary_concurrency", 4) or 4) > 1
                ):
                    logger.warning(
                        "pageindex summary failed with concurrency=%s; retrying serially",
                        getattr(self._cfg, "selfhosted_summary_concurrency", 4),
                    )
                    client = self._client(ctx, summary_concurrency=1)
                    result = client.submit_document(path, folder_id=folder_id or None, wait=True)
                else:
                    raise
            provider_doc_id = str((result or {}).get("doc_id") or "")
            page_count = 0
            try:
                meta = client.get_document(provider_doc_id) or {}
                page_count = int(meta.get("pageNum") or 0)
            except Exception:  # noqa: BLE001 — 页数拿不到不影响索引成功
                page_count = 0
            return SubmitResult(doc_id=provider_doc_id, page_count=page_count)
        except PageIndexError:
            raise
        except Exception as exc:  # noqa: BLE001
            message = str(exc) or f"{type(exc).__name__}"
            if "Summary generation failed for all nodes" in message:
                model = self._selfhosted_models()[0] if self._mode != "cloud" else "cloud"
                concurrency = getattr(self._cfg, "selfhosted_summary_concurrency", 4) or 4
                message += (
                    f"（索引模型 {model}，摘要并发 {concurrency}；"
                    "请检查该模型端点/key 与上下文窗口，"
                    "或调低 KNOWLEDGE_SUMMARY_CONCURRENCY 后重建索引）"
                )
            if capture.last and capture.last not in message:
                message += f"；最近一次模型调用错误：{capture.last}"
            raise PageIndexError(f"索引文档失败: {message}") from exc
        finally:
            root_logger.removeHandler(capture)
            try:
                os.unlink(path)
            except OSError:
                pass

    def delete_document(self, ctx: RequestContext, pageindex_doc_id: str) -> None:
        if not pageindex_doc_id:
            return
        try:
            self._client(ctx).delete_document(pageindex_doc_id)
        except Exception as exc:  # noqa: BLE001 — 删除失败不该让上层事务回滚
            logger.warning("delete_document failed id=%s: %s", pageindex_doc_id, exc)


    def answer(self, ctx: RequestContext, question: str) -> AnswerResult:
        doc_ids = [d for d in ctx.doc_ids if d]
        if not doc_ids:
            raise PageIndexError("该知识库还没有已索引的文档")
        client = self._client(ctx)
        try:
            raw = client.chat(question, doc_id=doc_ids, citations=True)
        except Exception as exc:  # noqa: BLE001
            raise PageIndexError(f"检索失败: {exc}") from exc
        result = _normalize(raw)
        guard_citations(result.citations, doc_ids)
        return result


    def health(self, models: Any = None) -> dict[str, Any]:
        try:
            import pageindex  # noqa: F401
        except Exception as exc:  # noqa: BLE001
            return {"ok": False, "status": "disabled", "detail": f"pageindex 未安装: {exc}"}
        models = self._models if models is None else models
        selfhosted_ready = (
            models.ready() if models is not None else self._cfg.selfhosted_ready()
        )
        if not selfhosted_ready and not self._cfg.cloud_ready():
            if models is not None:
                from app.models import unavailable_detail

                detail = unavailable_detail(models)
            else:
                detail = "未配置自托管模型，也未配置 Cloud 问答模型"
            return {"ok": False, "status": "disabled", "detail": detail}
        payload: dict[str, Any] = {"ok": True, "status": "ready", "engine": sdk_version()}
        if selfhosted_ready:
            payload["model_source"] = str(getattr(models, "source", "env") or "env")
            payload["chat_model"] = str(getattr(models, "chat_model", "") or "")
        return payload


def _normalize(raw: Any) -> AnswerResult:
    if isinstance(raw, str):
        return AnswerResult(answer=raw)
    if isinstance(raw, dict):
        answer = str(raw.get("answer") or raw.get("content") or raw.get("text") or "")
        citations: list[dict[str, Any]] = []
        for item in raw.get("citations") or []:
            if not isinstance(item, dict):
                continue
            citations.append(
                {
                    "doc_name": str(item.get("doc_name") or item.get("name") or ""),
                    "page": _as_int(item.get("page") or item.get("page_num")),
                    "block_id": str(item.get("block_id") or ""),
                    "snippet": str(item.get("snippet") or item.get("text") or "")[:500],
                }
            )
        return AnswerResult(answer=answer, citations=citations)
    return AnswerResult(answer=str(raw))


def _as_int(value: Any) -> int | None:
    try:
        return int(value) if value is not None else None
    except (TypeError, ValueError):
        return None
