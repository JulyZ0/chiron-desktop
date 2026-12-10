BEGIN;

-- Running upgrade 0018_memory_tombstones -> 0019_im_bots

CREATE TABLE IF NOT EXISTS im_bot_connections (
            id varchar(36) PRIMARY KEY,
            tenant_id smallint NOT NULL,
            user_id varchar(36) NOT NULL,
            provider varchar(16) NOT NULL,
            domain varchar(16) NOT NULL DEFAULT '',
            label varchar(120) NOT NULL DEFAULT '',
            enabled boolean NOT NULL DEFAULT true,
            status varchar(24) NOT NULL DEFAULT 'disabled',
            secret_cipher text NOT NULL DEFAULT '',
            config jsonb NOT NULL DEFAULT '{}'::jsonb,
            owner_remote_id varchar(255) NOT NULL DEFAULT '',
            owner_display_name varchar(255) NOT NULL DEFAULT '',
            bound_at timestamp with time zone,
            last_error text NOT NULL DEFAULT '',
            last_connected_at timestamp with time zone,
            created_at timestamp with time zone NOT NULL DEFAULT now(),
            updated_at timestamp with time zone NOT NULL DEFAULT now()
        );

CREATE UNIQUE INDEX IF NOT EXISTS ux_im_bot_connections_label ON im_bot_connections (tenant_id, user_id, provider, domain, label);

CREATE INDEX IF NOT EXISTS ix_im_bot_connections_user ON im_bot_connections (tenant_id, user_id);

CREATE TABLE IF NOT EXISTS im_bot_chats (
            connection_id varchar(36) NOT NULL
                REFERENCES im_bot_connections(id) ON DELETE CASCADE,
            tenant_id smallint NOT NULL,
            user_id varchar(36) NOT NULL,
            remote_chat_id varchar(255) NOT NULL,
            remote_thread_id varchar(255) NOT NULL DEFAULT '',
            chat_type varchar(16) NOT NULL DEFAULT 'dm',
            remote_user_id varchar(255) NOT NULL DEFAULT '',
            session_id varchar(128) NOT NULL,
            project_id varchar(64) NOT NULL DEFAULT '',
            model varchar(128) NOT NULL DEFAULT '',
            created_at timestamp with time zone NOT NULL DEFAULT now(),
            updated_at timestamp with time zone NOT NULL DEFAULT now(),
            last_active_at timestamp with time zone NOT NULL DEFAULT now(),
            PRIMARY KEY (connection_id, remote_chat_id, remote_thread_id)
        );

CREATE INDEX IF NOT EXISTS ix_im_bot_chats_session ON im_bot_chats (tenant_id, user_id, session_id);

UPDATE alembic_version SET version_num='0019_im_bots' WHERE alembic_version.version_num = '0018_memory_tombstones';

COMMIT;

