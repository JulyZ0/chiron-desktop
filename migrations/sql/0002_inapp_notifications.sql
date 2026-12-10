BEGIN;

-- Running upgrade 0001_authoritative_baseline -> 0002_inapp_notifications

CREATE TABLE public.notifications (
    id character varying(36) NOT NULL,
    tenant_id smallint NOT NULL,
    user_id character varying(36) NOT NULL,
    kind character varying(32) NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    session_id character varying(128),
    dedupe_key character varying(128),
    read_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE UNIQUE INDEX ux_notifications_dedupe
    ON public.notifications USING btree (dedupe_key)
    WHERE (dedupe_key IS NOT NULL);

ALTER TABLE ONLY public.notifications
    ADD CONSTRAINT notifications_pkey PRIMARY KEY (id);

CREATE INDEX notifications_user_created_idx
    ON public.notifications USING btree (user_id, created_at DESC);

CREATE INDEX notifications_user_unread_idx
    ON public.notifications USING btree (user_id)
    WHERE (read_at IS NULL);

UPDATE alembic_version SET version_num='0002_inapp_notifications' WHERE alembic_version.version_num = '0001_authoritative_baseline';

COMMIT;

