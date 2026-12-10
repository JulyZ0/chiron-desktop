BEGIN;

-- Running upgrade 0011_project_locator -> 0012_session_fold_lineage

ALTER TABLE session_folds ADD COLUMN lineage JSONB;

ALTER TABLE sessions ADD COLUMN message_revision BIGINT DEFAULT '0' NOT NULL;

CREATE TABLE session_projection_claims (
    id VARCHAR(36) NOT NULL, 
    session_id VARCHAR(36) NOT NULL, 
    source_digest CHAR(64) NOT NULL, 
    message_revision BIGINT NOT NULL, 
    status VARCHAR(16) DEFAULT 'claimed' NOT NULL, 
    projection_digest CHAR(64), 
    created_at TIMESTAMP WITH TIME ZONE DEFAULT now() NOT NULL, 
    installed_at TIMESTAMP WITH TIME ZONE, 
    CONSTRAINT session_projection_claims_pkey PRIMARY KEY (id), 
    CONSTRAINT ck_session_projection_source_digest CHECK (source_digest ~ '^[0-9a-f]{64}$'), 
    CONSTRAINT ck_session_projection_digest CHECK (projection_digest IS NULL OR projection_digest ~ '^[0-9a-f]{64}$'), 
    CONSTRAINT ck_session_projection_status CHECK (status IN ('claimed', 'installed')), 
    CONSTRAINT session_projection_claims_session_fkey FOREIGN KEY(session_id) REFERENCES sessions (id) ON DELETE CASCADE, 
    CONSTRAINT ux_session_projection_claims_source UNIQUE (session_id, source_digest)
);

CREATE OR REPLACE FUNCTION public.bump_session_message_revision()
        RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_OP = 'DELETE' THEN
                UPDATE public.sessions
                SET message_revision = message_revision + 1
                WHERE id = OLD.session_id;
                RETURN OLD;
            END IF;
            IF TG_OP = 'UPDATE' THEN
                UPDATE public.sessions
                SET message_revision = message_revision + 1
                WHERE id = OLD.session_id;
                IF NEW.session_id IS DISTINCT FROM OLD.session_id THEN
                    UPDATE public.sessions
                    SET message_revision = message_revision + 1
                    WHERE id = NEW.session_id;
                END IF;
            ELSE
                UPDATE public.sessions
                SET message_revision = message_revision + 1
                WHERE id = NEW.session_id;
            END IF;
            RETURN NEW;
        END;
        $$;;

DROP TRIGGER IF EXISTS trg_messages_session_revision ON public.messages; CREATE TRIGGER trg_messages_session_revision AFTER INSERT OR UPDATE OR DELETE ON public.messages FOR EACH ROW EXECUTE FUNCTION public.bump_session_message_revision();;

DROP TRIGGER IF EXISTS trg_tool_calls_session_revision ON public.tool_calls; CREATE TRIGGER trg_tool_calls_session_revision AFTER INSERT OR UPDATE OR DELETE ON public.tool_calls FOR EACH ROW EXECUTE FUNCTION public.bump_session_message_revision();;

UPDATE alembic_version SET version_num='0012_session_fold_lineage' WHERE alembic_version.version_num = '0011_project_locator';

COMMIT;

