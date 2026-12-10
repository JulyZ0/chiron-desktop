BEGIN;

-- Running upgrade 0019_im_bots -> 0020_im_bot_profiles

ALTER TABLE im_bot_connections ADD COLUMN IF NOT EXISTS agent_id varchar(36);

DO $$
        BEGIN
            IF NOT EXISTS (
                SELECT 1 FROM pg_constraint
                 WHERE conname = 'im_bot_connections_agent_id_fkey'
            ) THEN
                ALTER TABLE im_bot_connections
                    ADD CONSTRAINT im_bot_connections_agent_id_fkey
                    FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL;
            END IF;
        END
        $$;

CREATE UNIQUE INDEX IF NOT EXISTS ux_im_bot_connections_agent ON im_bot_connections(agent_id) WHERE agent_id IS NOT NULL;

UPDATE alembic_version SET version_num='0020_im_bot_profiles' WHERE alembic_version.version_num = '0019_im_bots';

COMMIT;

