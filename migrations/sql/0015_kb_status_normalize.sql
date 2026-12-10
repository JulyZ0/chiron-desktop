BEGIN;

-- Running upgrade 0014_kb_index_engine -> 0015_kb_status_normalize

UPDATE public.knowledge_bases SET status = 'error' WHERE status IS NOT NULL AND status NOT IN ('disabled', 'indexing', 'ready', 'error');

UPDATE public.knowledge_documents SET status = 'pending' WHERE status IS NOT NULL AND status NOT IN ('pending', 'indexing', 'ready', 'error');

UPDATE alembic_version SET version_num='0015_kb_status_normalize' WHERE alembic_version.version_num = '0014_kb_index_engine';

COMMIT;

