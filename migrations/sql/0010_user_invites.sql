BEGIN;

-- Running upgrade 0009_personas -> 0010_user_invites

CREATE TABLE user_invite_tokens (
    token_hash VARCHAR(64) NOT NULL, 
    user_id VARCHAR(36) NOT NULL, 
    tenant_id SMALLINT NOT NULL, 
    expires_at TIMESTAMP WITHOUT TIME ZONE NOT NULL, 
    used_at TIMESTAMP WITHOUT TIME ZONE, 
    created_at TIMESTAMP WITHOUT TIME ZONE DEFAULT now() NOT NULL, 
    PRIMARY KEY (token_hash)
);

CREATE INDEX ix_user_invite_tokens_user ON user_invite_tokens (user_id);

UPDATE alembic_version SET version_num='0010_user_invites' WHERE alembic_version.version_num = '0009_personas';

COMMIT;

