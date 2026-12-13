BEGIN;

-- Running upgrade 0028_search_fts -> 0029_rls_tenant_policies
--
-- RLS 兜底：所有带 tenant_id 的表都按 app.current_tenant_id 隔离。
--
-- **连接角色决定策略是否生效**：超级用户与 BYPASSRLS 角色永远绕过
-- RLS；迁移末尾会检测并告警。要真正生效，应用必须使用非超级用户
-- 角色，且每个请求都要设置 app.current_tenant_id（见 internal/db/tenant.go
-- 的 BeforeAcquire 钩子）。
--
-- 策略是 fail-closed：GUC 为空或不是数字时 app_current_tenant() 返回
-- NULL，tenant_id = NULL 不成立，查询得到 0 行而不是全表。

CREATE OR REPLACE FUNCTION app_current_tenant() RETURNS smallint
LANGUAGE sql STABLE AS $$
    SELECT CASE
        WHEN current_setting('app.current_tenant_id', true) ~ '^[0-9]+$'
        THEN current_setting('app.current_tenant_id', true)::smallint
        ELSE NULL
    END
$$;

DO $$
DECLARE
    schema_name text;
    table_name text;
    data_type text;
BEGIN
    FOR schema_name, table_name, data_type IN
        SELECT c.table_schema, c.table_name, c.data_type
        FROM information_schema.columns c
        JOIN information_schema.tables t
          ON t.table_schema = c.table_schema
         AND t.table_name = c.table_name
        WHERE c.column_name = 'tenant_id'
          AND c.table_schema = 'public'
          AND t.table_type = 'BASE TABLE'
        ORDER BY c.table_name
    LOOP
        EXECUTE format('ALTER TABLE %I.%I ENABLE ROW LEVEL SECURITY', schema_name, table_name);
        EXECUTE format('ALTER TABLE %I.%I FORCE ROW LEVEL SECURITY', schema_name, table_name);
        EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I.%I', schema_name, table_name);
        IF data_type = 'uuid' THEN
            EXECUTE format(
                'CREATE POLICY tenant_isolation ON %I.%I USING (tenant_id::text = app_current_tenant()::text) WITH CHECK (tenant_id::text = app_current_tenant()::text)',
                schema_name, table_name);
        ELSIF data_type IN ('text', 'character varying') THEN
            -- runtime_policy.tenant_id 是 text 且允许空串表示全局策略；
            -- 与 app_current_tenant() 的 smallint 比较必须显式转 text。
            EXECUTE format(
                'CREATE POLICY tenant_isolation ON %I.%I USING (tenant_id = %L OR tenant_id::text = app_current_tenant()::text) WITH CHECK (tenant_id = %L OR tenant_id::text = app_current_tenant()::text)',
                schema_name, table_name, '', '');
        ELSE
            EXECUTE format(
                'CREATE POLICY tenant_isolation ON %I.%I USING (tenant_id = app_current_tenant()) WITH CHECK (tenant_id = app_current_tenant())',
                schema_name, table_name);
        END IF;
    END LOOP;
END $$;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = current_user AND rolsuper) THEN
        RAISE WARNING 'RLS: 当前连接角色 % 是超级用户，tenant 策略不会生效；请改用非超级用户应用角色', current_user;
    END IF;
END $$;

UPDATE alembic_version SET version_num='0029_rls_tenant_policies' WHERE alembic_version.version_num = '0028_search_fts';

COMMIT;
