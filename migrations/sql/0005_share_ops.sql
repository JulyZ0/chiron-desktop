BEGIN;

-- Running upgrade 0004_deps_snapshots -> 0005_share_ops

CREATE TABLE public.share_access_log (
    id bigserial NOT NULL,
    share_id text NOT NULL,
    at timestamp with time zone DEFAULT now() NOT NULL,
    ip_hash text,
    ua_class text,
    referer_host text
);

ALTER TABLE ONLY public.share_access_log
    ADD CONSTRAINT share_access_log_pkey PRIMARY KEY (id);

CREATE INDEX ix_share_access_log_share_at
    ON public.share_access_log USING btree (share_id, at DESC);

ALTER TABLE public.conversation_shares ADD COLUMN password_hash text;

ALTER TABLE public.conversation_shares ADD COLUMN max_views integer;

UPDATE alembic_version SET version_num='0005_share_ops' WHERE alembic_version.version_num = '0004_deps_snapshots';

COMMIT;

