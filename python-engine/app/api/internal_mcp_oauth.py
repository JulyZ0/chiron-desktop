from __future__ import annotations

import logging
from typing import Any

from fastapi import APIRouter, Depends, HTTPException
from pydantic import BaseModel, Field

from app.api.internal_auth import verify_gateway_key
from app.mcp import oauth_flow

logger = logging.getLogger(__name__)

router = APIRouter(
    prefix="/v1/internal/mcp-oauth",
    tags=["internal"],
    dependencies=[Depends(verify_gateway_key)],
)


class BeginRequest(BaseModel):
    user_id: str = Field(..., min_length=1, max_length=128)
    server_name: str = Field(..., min_length=1, max_length=128)
    server_url: str = Field(..., min_length=1, max_length=4096)
    client_id: str = Field(..., min_length=1, max_length=512)
    redirect_uri: str = Field(..., min_length=1, max_length=4096)
    scopes: str = Field("", max_length=1024)


class CompleteRequest(BaseModel):
    user_id: str = Field(..., min_length=1, max_length=128)
    state: str = Field(..., min_length=1, max_length=512)
    code: str = Field(..., min_length=1, max_length=4096)


@router.post("/begin")
def begin(body: BeginRequest) -> dict[str, Any]:
    try:
        return oauth_flow.begin(
            body.user_id,
            server_name=body.server_name,
            server_url=body.server_url,
            client_id=body.client_id,
            redirect_uri=body.redirect_uri,
            scopes=body.scopes,
        )
    except oauth_flow.OAuthFlowError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc


@router.post("/complete")
def complete(body: CompleteRequest) -> dict[str, Any]:
    try:
        return oauth_flow.complete(body.user_id, state=body.state, code=body.code)
    except oauth_flow.OAuthFlowError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc


@router.get("/status")
def status(user_id: str, server_name: str) -> dict[str, Any]:
    return oauth_flow.status(user_id, server_name)


@router.delete("/{server_name}")
def revoke(server_name: str, user_id: str) -> dict[str, Any]:
    return oauth_flow.revoke(user_id, server_name)
