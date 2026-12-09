from __future__ import annotations

import os
import sys
from pathlib import Path

from pydantic import AliasChoices, Field, field_validator
from pydantic_settings import BaseSettings, SettingsConfigDict

ENV_PREFIX = "CHIRON_LOCAL_"

REPO_ROOT = Path(__file__).resolve().parents[2]


def default_data_dir() -> Path:
    if sys.platform == "win32":
        base = os.environ.get("LOCALAPPDATA") or str(Path.home() / "AppData" / "Local")
        return Path(base) / "Chiron" / "local"
    if sys.platform == "darwin":
        return Path.home() / "Library" / "Application Support" / "Chiron" / "local"
    base = os.environ.get("XDG_DATA_HOME") or str(Path.home() / ".local" / "share")
    return Path(base) / "chiron" / "local"


class Settings(BaseSettings):

    model_config = SettingsConfigDict(
        env_prefix=ENV_PREFIX,
        env_file=".env",
        env_file_encoding="utf-8",
        extra="ignore",
        case_sensitive=False,
        populate_by_name=True,
    )

    host: str = "127.0.0.1"
    port: int = 0
    log_level: str = "info"
    data_dir: Path = Field(default_factory=default_data_dir)

    inference_proxy: str = ""

    pg_enabled: bool = True
    redis_enabled: bool = True
    run_migrations: bool = True
    python: str = ""
    postgres_dsn: str | None = Field(
        default=None,
        validation_alias=AliasChoices("POSTGRES_DSN", f"{ENV_PREFIX}POSTGRES_DSN"),
    )
    redis_url: str = ""

    redis_bin_dir: str = ""
    redis_port: int = 0
    redis_start_timeout: float = 30.0

    pg_database: str = "chiron"
    pg_user: str = "chiron"
    pg_password: str = "chiron"
    pg_port: int = 0
    pg_bin_dir: str = ""
    pg_start_timeout: float = 60.0

    sse_heartbeat_seconds: float = 15.0
    sse_max_heartbeats: int = 0

    auth_enabled: bool = False

    @field_validator("port", "pg_port")
    @classmethod
    def _check_port(cls, value: int) -> int:
        if value < 0 or value > 65535:
            raise ValueError("端口必须在 0..65535 之间（0 = 随机端口）")
        return value

    @field_validator("data_dir")
    @classmethod
    def _expand_data_dir(cls, value: Path) -> Path:
        return Path(os.path.expandvars(os.path.expanduser(str(value)))).resolve()

    @property
    def pg_data_dir(self) -> Path:
        return self.data_dir / "pg"

    @property
    def pg_log_file(self) -> Path:
        return self.data_dir / "logs" / "postgres.log"

    @property
    def redis_data_dir(self) -> Path:
        return self.data_dir / "redis"

    @property
    def redis_log_file(self) -> Path:
        return self.data_dir / "logs" / "redis.log"

    @property
    def auth_dir(self) -> Path:
        return self.data_dir / "auth"

    @property
    def device_token_path(self) -> Path:
        return self.auth_dir / "device-token"

    @property
    def migrations_dir(self) -> Path:
        return REPO_ROOT / "migrations"

    @property
    def alembic_ini(self) -> Path:
        return REPO_ROOT / "alembic.ini"

    @property
    def python_executable(self) -> str:
        explicit = (self.python or "").strip()
        if explicit:
            return explicit
        shared = (os.environ.get("CHIRON_PYTHON") or "").strip()
        if shared:
            return shared
        return sys.executable or "python"

    def ensure_dirs(self) -> None:
        for path in (
            self.data_dir,
            self.pg_data_dir.parent,
            self.pg_log_file.parent,
            self.redis_data_dir,
            self.auth_dir,
        ):
            path.mkdir(parents=True, exist_ok=True)

    def auth_mode(self) -> str:
        return "device_token" if self.auth_enabled else "disabled"

    def describe(self) -> dict[str, object]:
        return {
            "data_dir": str(self.data_dir),
            "host": self.host,
            "port": self.port,
            "inference_proxy": self.inference_proxy,
            "pg_enabled": self.pg_enabled,
            "redis_enabled": self.redis_enabled,
            "redis_url": self.redis_url,
            "run_migrations": self.run_migrations,
            "auth": self.auth_mode(),
        }
