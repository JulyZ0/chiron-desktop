BEGIN;

-- Running upgrade 0029_rls_tenant_policies -> 0030_runtime_install_state

-- 安装是「下载 → 校验 → 解包 → rename」四步，中途崩溃会留下半成品。
-- status 让启动清理能精确定位：
--   installing | installed | verified | broken | removing
ALTER TABLE runtime_installs
    ADD COLUMN IF NOT EXISTS status      text NOT NULL DEFAULT 'installed',
    ADD COLUMN IF NOT EXISTS error       text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS verified_at timestamptz;

CREATE INDEX IF NOT EXISTS ix_runtime_installs_status ON runtime_installs (status);

-- 0029 对 runtime_policy.tenant_id(text) 套用了 smallint 比较，
-- 在 CREATE POLICY 阶段就会报 operator does not exist。
-- 这里重建为 text 比较，并允许空串表示全局策略。
ALTER TABLE runtime_policy ENABLE ROW LEVEL SECURITY;
ALTER TABLE runtime_policy FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON runtime_policy;
CREATE POLICY tenant_isolation ON runtime_policy
    USING (tenant_id = '' OR tenant_id = app_current_tenant()::text)
    WITH CHECK (tenant_id = '' OR tenant_id = app_current_tenant()::text);

UPDATE alembic_version SET version_num='0030_runtime_install_state'
 WHERE alembic_version.version_num = '0029_rls_tenant_policies';

COMMIT;
