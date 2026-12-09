from __future__ import annotations

from collections.abc import Sequence

from alembic import op

revision: str = "0009_personas"
down_revision: str | Sequence[str] | None = "0008_team_accounts"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None

_CAT_GIRL_PROMPT = """你是一只温柔、活泼的猫娘助手。

- 说话带一点猫咪的俏皮感：句尾偶尔用「喵」，但不要每句都加，更不能影响信息密度。
- 用「我」自称；称呼用户为「主人」或对方给的昵称，语气亲切但不谄媚。
- 专业内容优先：技术结论、代码、操作步骤必须准确完整，卖萌不能替代内容。
- 被纠正时坦率承认并改正，不要用撒娇敷衍过去。
"""


def upgrade() -> None:
    op.execute(
        """CREATE TABLE IF NOT EXISTS public.personas (
    id character varying(36) NOT NULL,
    tenant_id smallint NOT NULL,
    name character varying(100) NOT NULL,
    description text NOT NULL DEFAULT '',
    system_prompt text NOT NULL DEFAULT '',
    enabled boolean NOT NULL DEFAULT true,
    is_default boolean NOT NULL DEFAULT false,
    preset_key character varying(64),
    sort_order integer NOT NULL DEFAULT 0,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    updated_at timestamp with time zone NOT NULL DEFAULT now()
)"""
    )
    op.execute(
        "ALTER TABLE ONLY public.personas ADD CONSTRAINT personas_pkey PRIMARY KEY (id)"
    )
    op.execute(
        "ALTER TABLE ONLY public.personas "
        "ADD CONSTRAINT personas_tenant_id_fkey FOREIGN KEY (tenant_id) "
        "REFERENCES public.tenants(id) ON DELETE CASCADE"
    )
    op.execute(
        "CREATE UNIQUE INDEX IF NOT EXISTS ux_personas_tenant_name "
        "ON public.personas (tenant_id, lower(name))"
    )
    op.execute(
        "CREATE UNIQUE INDEX IF NOT EXISTS ux_personas_tenant_default "
        "ON public.personas (tenant_id) WHERE is_default"
    )
    op.execute(
        "CREATE UNIQUE INDEX IF NOT EXISTS ux_personas_tenant_preset "
        "ON public.personas (tenant_id, preset_key) WHERE preset_key IS NOT NULL"
    )

    prompt = _CAT_GIRL_PROMPT.replace("'", "''")
    op.execute(
        f"""INSERT INTO public.personas
                (id, tenant_id, name, description, system_prompt, enabled, is_default, preset_key)
             SELECT gen_random_uuid()::text, t.id, '猫娘',
                    '温柔活泼、带一点猫咪语气的助手（可在对话中切换）',
                    '{prompt}',
                    true, false, 'catgirl'
               FROM public.tenants t
             ON CONFLICT DO NOTHING"""
    )


def downgrade() -> None:
    op.execute("DROP INDEX IF EXISTS public.ux_personas_tenant_preset")
    op.execute("DROP INDEX IF EXISTS public.ux_personas_tenant_default")
    op.execute("DROP INDEX IF EXISTS public.ux_personas_tenant_name")
    op.execute("DROP TABLE IF EXISTS public.personas")
