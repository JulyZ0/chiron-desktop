BEGIN;

-- Running upgrade 0026_sessions_list_indexes -> 0027_runtime_installs

-- 影子模式配套运行时的存储（见 docs/plans.md §10）。
--
-- 四张表的分工：
--   runtime_installs      已安装的运行时（权威）；index.json 是可移植副本
--   runtime_bindings      某个作用域绑定哪些 runtime（多 kind = 多行）
--   runtime_components    某个 runtime 下可独立升级的子组件（pnpm/npm/pip…）
--   environment_manifests 环境快照（runtime + components + 项目锁摘要），可复现单位
--
-- 设计要点（与 §5.12 隔离模型一致）：
--   · 作用域键是 workspace / project-root / global，**没有"用户"这一维**
--     （团队模式下多个应用用户共用一个 OS 账户，隔离靠作用域而不是账户）
--   · bindings.position 记录声明顺序，决定 PATH 拼装次序（确定性可复现）
--   · components 用 jsonb：不同 kind 的子组件集合不同，宽表会一直加列

CREATE TABLE IF NOT EXISTS runtime_installs (
    id                 uuid PRIMARY KEY,
    kind               text NOT NULL,
    version            text NOT NULL,
    platform           text NOT NULL DEFAULT '',
    root_path          text NOT NULL,
    entry_path         text NOT NULL,
    sha256             text NOT NULL,
    source_url         text NOT NULL DEFAULT '',
    size_bytes         bigint NOT NULL DEFAULT 0,
    size_on_disk_bytes bigint NOT NULL DEFAULT 0,
    installed_at       timestamptz NOT NULL DEFAULT now(),
    last_used_at       timestamptz,
    UNIQUE (kind, version, platform)
);

CREATE INDEX IF NOT EXISTS ix_runtime_installs_kind ON runtime_installs (kind, version);
CREATE INDEX IF NOT EXISTS ix_runtime_installs_last_used ON runtime_installs (last_used_at DESC NULLS LAST);

CREATE TABLE IF NOT EXISTS runtime_bindings (
    id            uuid PRIMARY KEY,
    scope_kind    text NOT NULL,
    scope_id      text NOT NULL,
    kind          text NOT NULL,
    version       text NOT NULL,
    components    jsonb NOT NULL DEFAULT '{}'::jsonb,
    position      integer NOT NULL DEFAULT 0,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (scope_kind, scope_id, kind)
);

CREATE INDEX IF NOT EXISTS ix_runtime_bindings_scope ON runtime_bindings (scope_kind, scope_id);
CREATE INDEX IF NOT EXISTS ix_runtime_bindings_ref ON runtime_bindings (kind, version);

-- 策略层：哪些运行时允许用由服务端下发（管理员可禁用某版本）。
-- 与 runtime_installs 分开的原因：**物理可用 ≠ 策略允许**。
CREATE TABLE IF NOT EXISTS runtime_policy (
    id          uuid PRIMARY KEY,
    tenant_id   text NOT NULL DEFAULT '',
    kind        text NOT NULL,
    version     text NOT NULL,
    state       text NOT NULL,
    note        text,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, kind, version, state)
);

CREATE INDEX IF NOT EXISTS ix_runtime_policy_tenant ON runtime_policy (tenant_id, kind);

CREATE TABLE IF NOT EXISTS runtime_components (
    id           uuid PRIMARY KEY,
    kind         text NOT NULL,
    name         text NOT NULL,
    version      text NOT NULL,
    root_path    text NOT NULL,
    entry_path   text NOT NULL DEFAULT '',
    sha256       text NOT NULL DEFAULT '',
    size_bytes   bigint NOT NULL DEFAULT 0,
    installed_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (kind, name, version)
);

CREATE TABLE IF NOT EXISTS environment_manifests (
    id            uuid PRIMARY KEY,
    scope_kind    text NOT NULL,
    scope_id      text NOT NULL,
    manifest      jsonb NOT NULL,
    manifest_hash text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (scope_kind, scope_id)
);

CREATE INDEX IF NOT EXISTS ix_environment_manifests_hash ON environment_manifests (manifest_hash);

UPDATE alembic_version SET version_num='0027_runtime_installs' WHERE alembic_version.version_num = '0026_sessions_list_indexes';

COMMIT;
