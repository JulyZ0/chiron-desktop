BEGIN;

-- Running upgrade 0030_runtime_install_state -> 0031_scoop_backend

-- Scoop 后端（见 docs/scoop-depsManager.md）。
--
-- 设计要点：
--   · runtime_installs 仍是唯一权威：scoop 装的 app 也是 runtime 安装的一行，
--     只是 backend='scoop'，root_path 指向 <dataDir>\scoop\apps\<app>\<version>；
--   · bin_dirs 记录该安装实际提供命令的目录（按 manifest 的 bin 解析）；
--   · manifest_ref 记录 <bucket>@<commit>:<app>，用于审计与复现；
--   · runtime_venvs 是 venv 索引：卸载 python 前用它判断"还有谁依赖"。
--
-- 迁移只加列/加表，旧数据 backend 默认 'managed'，任何阶段都能回退。

ALTER TABLE runtime_installs
    ADD COLUMN IF NOT EXISTS backend      text NOT NULL DEFAULT 'managed',
    ADD COLUMN IF NOT EXISTS bucket       text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS manifest_ref text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS bin_dirs     jsonb NOT NULL DEFAULT '[]'::jsonb;

CREATE INDEX IF NOT EXISTS ix_runtime_installs_backend ON runtime_installs (backend);

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'runtime_installs_backend_check'
    ) THEN
        ALTER TABLE runtime_installs
            ADD CONSTRAINT runtime_installs_backend_check
            CHECK (backend IN ('managed', 'scoop'));
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS scoop_buckets (
    id          uuid PRIMARY KEY,
    name        text NOT NULL UNIQUE,
    url         text NOT NULL,
    commit_sha  text NOT NULL DEFAULT '',
    pinned      boolean NOT NULL DEFAULT true,
    enabled     boolean NOT NULL DEFAULT true,
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- venv 索引：卸载 base 解释器前用它判断"还有谁依赖"。
CREATE TABLE IF NOT EXISTS runtime_venvs (
    id            uuid PRIMARY KEY,
    scope_kind    text NOT NULL,
    scope_id      text NOT NULL,
    base_kind     text NOT NULL,
    base_version  text NOT NULL,
    venv_path     text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (scope_kind, scope_id)
);

CREATE INDEX IF NOT EXISTS ix_runtime_venvs_base ON runtime_venvs (base_kind, base_version);

UPDATE alembic_version SET version_num='0031_scoop_backend'
 WHERE alembic_version.version_num = '0030_runtime_install_state';

COMMIT;
