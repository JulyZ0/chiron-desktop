from __future__ import annotations

import typer

app = typer.Typer(help="数据库迁移（只读；写入请用 alembic）")


@app.command("history")
def migration_history() -> None:
    typer.echo("迁移历史:")
    try:
        from alembic import command
        from alembic.config import Config
    except ImportError:
        typer.echo(
            "❌ 未安装 alembic：python -m pip install -r requirements-migrate.txt",
            err=True,
        )
        raise typer.Exit(code=1) from None
    try:
        command.history(Config("alembic.ini"))
    except Exception as e:  # noqa: BLE001 - 只读命令：失败必须非 0 退出，不静默
        typer.echo(f"❌ 获取失败: {e}", err=True)
        raise typer.Exit(code=1) from e
