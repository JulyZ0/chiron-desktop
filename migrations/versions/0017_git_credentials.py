from __future__ import annotations

from alembic import op

revision: str = "0017_git_credentials"
down_revision: str = "0016_kb_content_hash"
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.execute(
        """
        CREATE TABLE IF NOT EXISTS public.user_git_credentials (
            id character varying(36) NOT NULL,
            tenant_id smallint NOT NULL,
            user_id character varying(36) NOT NULL,
            label character varying(120) NOT NULL,
            kind character varying(16) NOT NULL,
            host character varying(255) NOT NULL,
            username character varying(255) DEFAULT ''::character varying NOT NULL,
            secret_cipher text NOT NULL,
            ssh_fingerprint character varying(128) DEFAULT ''::character varying NOT NULL,
            ssh_host_key text DEFAULT ''::text NOT NULL,
            status character varying(16) DEFAULT 'active'::character varying NOT NULL,
            created_at timestamp with time zone DEFAULT now() NOT NULL,
            updated_at timestamp with time zone DEFAULT now() NOT NULL,
            rotated_at timestamp with time zone,
            last_used_at timestamp with time zone,
            CONSTRAINT user_git_credentials_pkey PRIMARY KEY (id),
            CONSTRAINT user_git_credentials_kind_check
                CHECK (kind IN ('https_token', 'https_basic', 'ssh_key')),
            CONSTRAINT user_git_credentials_status_check
                CHECK (status IN ('active', 'disabled'))
        )
        """
    )
    op.execute(
        "CREATE INDEX IF NOT EXISTS ix_user_git_credentials_owner "
        "ON public.user_git_credentials (tenant_id, user_id)"
    )
    op.execute(
        "CREATE INDEX IF NOT EXISTS ix_user_git_credentials_host "
        "ON public.user_git_credentials (tenant_id, user_id, host)"
    )

    op.execute(
        """
        CREATE TABLE IF NOT EXISTS public.user_git_credential_projects (
            credential_id character varying(36) NOT NULL,
            tenant_id smallint NOT NULL,
            project_id character varying(64) NOT NULL,
            CONSTRAINT user_git_credential_projects_pkey
                PRIMARY KEY (credential_id, project_id),
            CONSTRAINT user_git_credential_projects_credential_fk
                FOREIGN KEY (credential_id)
                REFERENCES public.user_git_credentials (id)
                ON DELETE CASCADE
        )
        """
    )
    op.execute(
        "CREATE INDEX IF NOT EXISTS ix_user_git_credential_projects_project "
        "ON public.user_git_credential_projects (tenant_id, project_id)"
    )

    op.execute(
        """
        CREATE TABLE IF NOT EXISTS public.project_pull_requests (
            id character varying(36) NOT NULL,
            tenant_id smallint NOT NULL,
            project_id character varying(64) NOT NULL,
            provider character varying(32) NOT NULL,
            number integer DEFAULT 0 NOT NULL,
            url text DEFAULT ''::text NOT NULL,
            branch character varying(255) NOT NULL,
            base character varying(255) DEFAULT ''::character varying NOT NULL,
            title text DEFAULT ''::text NOT NULL,
            state character varying(32) DEFAULT 'open'::character varying NOT NULL,
            created_at timestamp with time zone DEFAULT now() NOT NULL,
            updated_at timestamp with time zone DEFAULT now() NOT NULL,
            CONSTRAINT project_pull_requests_pkey PRIMARY KEY (id),
            CONSTRAINT project_pull_requests_unique_branch
                UNIQUE (tenant_id, project_id, branch)
        )
        """
    )
    op.execute(
        "CREATE INDEX IF NOT EXISTS ix_project_pull_requests_project "
        "ON public.project_pull_requests (tenant_id, project_id)"
    )


def downgrade() -> None:
    op.execute("DROP INDEX IF EXISTS public.ix_project_pull_requests_project")
    op.execute("DROP TABLE IF EXISTS public.project_pull_requests")
    op.execute("DROP INDEX IF EXISTS public.ix_user_git_credential_projects_project")
    op.execute("DROP TABLE IF EXISTS public.user_git_credential_projects")
    op.execute("DROP INDEX IF EXISTS public.ix_user_git_credentials_host")
    op.execute("DROP INDEX IF EXISTS public.ix_user_git_credentials_owner")
    op.execute("DROP TABLE IF EXISTS public.user_git_credentials")
