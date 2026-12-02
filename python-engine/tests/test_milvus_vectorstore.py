"""PY-1 回归：``MilvusVectorStore`` 必须基于 MilvusClient。

pymilvus 3.0 已把 ``connections.connect`` / ``Collection`` / ``utility`` 标记为
deprecated（3.1 移除），且调用时会发 DeprecationWarning。这组用例用一个最小替身
把"到底调了什么"钉住：集合管理、写入、检索、删除都必须落在 MilvusClient 的方法上。
"""

from __future__ import annotations

from pathlib import Path
from typing import Any

import pytest

from app.providers.vectorstore.milvus import MilvusVectorStore


class _FakeSchema:
    def __init__(self) -> None:
        self.fields: list[tuple[str, Any, dict[str, Any]]] = []

    def add_field(self, name: str, dtype: Any, **kwargs: Any) -> None:
        self.fields.append((name, dtype, kwargs))


class _FakeIndexParams:
    def __init__(self) -> None:
        self.indexes: list[dict[str, Any]] = []

    def add_index(self, **kwargs: Any) -> None:
        self.indexes.append(kwargs)


class _FakeMilvusClient:
    def __init__(self, uri: str = "") -> None:
        self.uri = uri
        self.collections: set[str] = set()
        self.created: list[tuple[str, Any, Any]] = []
        self.loaded: list[str] = []
        self.inserted: list[tuple[str, list[dict[str, Any]]]] = []
        self.flushed: list[str] = []
        self.searches: list[dict[str, Any]] = []
        self.deletes: list[tuple[str, list[str]]] = []
        self.closed = False
        self.search_response: list[list[dict[str, Any]]] = []

    def has_collection(self, name: str) -> bool:
        return name in self.collections

    def create_schema(self, **kwargs: Any) -> _FakeSchema:
        return _FakeSchema()

    def prepare_index_params(self) -> _FakeIndexParams:
        return _FakeIndexParams()

    def create_collection(self, name, schema=None, index_params=None) -> None:
        self.collections.add(name)
        self.created.append((name, schema, index_params))

    def load_collection(self, name: str) -> None:
        self.loaded.append(name)

    def insert(self, collection_name: str, data: list[dict[str, Any]]) -> None:
        self.inserted.append((collection_name, data))

    def flush(self, collection_name: str) -> None:
        self.flushed.append(collection_name)

    def search(self, **kwargs: Any) -> list[list[dict[str, Any]]]:
        self.searches.append(kwargs)
        return self.search_response

    def delete(self, collection_name: str, ids: list[str]) -> dict[str, int]:
        self.deletes.append((collection_name, ids))
        return {}

    def close(self) -> None:
        self.closed = True


class _FakeDataType:
    VARCHAR = "VARCHAR"
    FLOAT_VECTOR = "FLOAT_VECTOR"


@pytest.fixture
def fake_client(monkeypatch) -> dict[str, _FakeMilvusClient]:
    import pymilvus

    holder: dict[str, _FakeMilvusClient] = {}

    def _factory(*args: Any, **kwargs: Any) -> _FakeMilvusClient:
        client = _FakeMilvusClient(uri=kwargs.get("uri", ""))
        holder["client"] = client
        return client

    monkeypatch.setattr(pymilvus, "MilvusClient", _factory)
    monkeypatch.setattr(pymilvus, "DataType", _FakeDataType)
    return holder


@pytest.mark.asyncio
async def test_insert_uses_client_and_projects_schema_fields(fake_client):
    store = MilvusVectorStore(address="localhost:19530", collection_prefix="p")

    inserted = await store.insert(
        "mem",
        ids=["a"],
        vectors=[[0.1, 0.2]],
        payloads=[{"content": "hi", "tenant_id": 7, "user_id": "u1"}],
    )

    client = fake_client["client"]
    assert client.uri == "http://localhost:19530"
    assert inserted == 1
    # dynamic field 关着，多出来的 user_id 必须被投影掉；tenant_id 统一转字符串。
    assert client.inserted == [
        (
            "p_mem",
            [{"id": "a", "embedding": [0.1, 0.2], "content": "hi", "tenant_id": "7"}],
        )
    ]
    # 写后立刻可查：保留原来 Collection.flush() 的可见性语义
    assert client.flushed == ["p_mem"]


@pytest.mark.asyncio
async def test_search_uses_client_and_filters_by_threshold(fake_client):
    store = MilvusVectorStore()
    store._ensure_connected()
    client = fake_client["client"]

    client.search_response = [
        [
            {"id": "a", "distance": 0.9, "entity": {"content": "hi", "tenant_id": "7"}},
            {"id": "b", "distance": 0.2, "entity": {"content": "lo", "tenant_id": "7"}},
        ]
    ]

    results = await store.search(
        "mem",
        query_vector=[0.1, 0.2],
        top_k=3,
        threshold=0.5,
        filter_expr='tenant_id == "7"',
    )

    assert results == [{"id": "a", "content": "hi", "score": 0.9, "tenant_id": "7"}]
    assert client.loaded == ["mem"]
    call = client.searches[0]
    assert call["collection_name"] == "mem"
    assert call["data"] == [[0.1, 0.2]]
    assert call["anns_field"] == "embedding"
    assert call["limit"] == 3
    assert call["filter"] == 'tenant_id == "7"'
    assert call["output_fields"] == ["content", "tenant_id"]


@pytest.mark.asyncio
async def test_search_without_filter_passes_empty_string(fake_client):
    """MilvusClient 的默认 filter 是 ''，传 None 会在服务端解析失败。"""
    store = MilvusVectorStore()
    await store.search("mem", query_vector=[0.1])

    client = fake_client["client"]
    assert client.searches[0]["filter"] == ""


@pytest.mark.asyncio
async def test_delete_uses_client_ids(fake_client):
    store = MilvusVectorStore(collection_prefix="p")

    deleted = await store.delete("mem", ["a", "b"])

    client = fake_client["client"]
    assert deleted == 2
    assert client.deletes == [("p_mem", ["a", "b"])]


@pytest.mark.asyncio
async def test_delete_empty_does_not_connect(fake_client):
    store = MilvusVectorStore()

    assert await store.delete("mem", []) == 0
    assert "client" not in fake_client


@pytest.mark.asyncio
async def test_ensure_collection_builds_schema_and_index(fake_client):
    store = MilvusVectorStore(collection_prefix="p")

    await store.ensure_collection("mem", dim=8, index_type="IVF_FLAT")

    client = fake_client["client"]
    assert "p_mem" in client.collections
    name, schema, index_params = client.created[0]
    assert name == "p_mem"

    assert [f[0] for f in schema.fields] == ["id", "embedding", "content", "tenant_id"]
    id_field = schema.fields[0]
    assert id_field[1] == _FakeDataType.VARCHAR
    assert id_field[2] == {"is_primary": True, "max_length": 64}
    embedding_field = schema.fields[1]
    assert embedding_field[1] == _FakeDataType.FLOAT_VECTOR
    assert embedding_field[2] == {"dim": 8}

    assert index_params.indexes == [
        {
            "field_name": "embedding",
            "index_type": "IVF_FLAT",
            "metric_type": "COSINE",
            "params": {"nlist": 1024},
        }
    ]


@pytest.mark.asyncio
async def test_ensure_collection_is_idempotent(fake_client):
    store = MilvusVectorStore()

    await store.ensure_collection("mem", dim=8)
    await store.ensure_collection("mem", dim=8)

    client = fake_client["client"]
    assert len(client.created) == 1


@pytest.mark.asyncio
async def test_close_closes_client(fake_client):
    store = MilvusVectorStore()
    await store.ensure_collection("mem", dim=8)

    await store.close()

    client = fake_client["client"]
    assert client.closed is True
    assert store._client is None


def test_module_has_no_orm_entrypoints():
    root = Path(__file__).resolve().parents[1]
    source = (
        root / "app/providers/vectorstore/milvus.py"
    ).read_text(encoding="utf-8")
    assert "connections.connect(" not in source
    assert "pymilvus import connections" not in source
    # ORM 的类导入同样会触发 deprecated_class 警告
    assert "from pymilvus import Collection" not in source
    assert "import utility" not in source
