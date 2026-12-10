BEGIN;

-- Running upgrade 0013_tenant_identity -> 0014_kb_index_engine

ALTER TABLE public.knowledge_bases ADD COLUMN IF NOT EXISTS index_engine varchar(64);

UPDATE alembic_version SET version_num='0014_kb_index_engine' WHERE alembic_version.version_num = '0013_tenant_identity';

COMMIT;

