BEGIN;

-- Running upgrade 0015_kb_status_normalize -> 0016_kb_content_hash

ALTER TABLE public.knowledge_documents ADD COLUMN IF NOT EXISTS content_sha256 character varying(64);

CREATE INDEX IF NOT EXISTS ix_knowledge_documents_content_sha256 ON public.knowledge_documents (tenant_id, knowledge_base_id, content_sha256);

UPDATE alembic_version SET version_num='0016_kb_content_hash' WHERE alembic_version.version_num = '0015_kb_status_normalize';

COMMIT;

