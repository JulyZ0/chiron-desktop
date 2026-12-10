BEGIN;

-- Running upgrade 0002_inapp_notifications -> 0003_metrics_rollup

CREATE TABLE public.metrics_rollup_minute (
            ts_minute timestamp with time zone NOT NULL,
            route_class text NOT NULL DEFAULT ''::text,
            count bigint NOT NULL DEFAULT 0,
            errors bigint NOT NULL DEFAULT 0,
            p95_ms double precision,
            CONSTRAINT metrics_rollup_minute_pkey PRIMARY KEY (ts_minute, route_class)
        );

CREATE INDEX ix_metrics_rollup_minute_ts
            ON public.metrics_rollup_minute USING btree (ts_minute DESC);

UPDATE alembic_version SET version_num='0003_metrics_rollup' WHERE alembic_version.version_num = '0002_inapp_notifications';

COMMIT;

