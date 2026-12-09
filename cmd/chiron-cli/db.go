package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/spf13/cobra"
)

var dbCmd = &cobra.Command{
	Use:   "db",
	Short: "Database diagnostics (read-only)",
	Long: `Read-only database diagnostics.

Chiron never runs migrations from this CLI: Alembic is the single migration
entry point. Run it from the repository root (see requirements-migrate.txt):

    alembic upgrade head     # fresh database
    alembic stamp head       # existing database
`,
}

var dbStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show database status and the applied Alembic revision",
	Long: `Connect with POSTGRES_DSN and report reachability plus the applied migration
revision, read from the alembic_version table (the single source of truth for
schema state). This command never writes schema.`,
	RunE: runDBStatus,
}

func init() {
	dbCmd.AddCommand(dbStatusCmd)
}

func getDSN() string {
	if dsn := os.Getenv("POSTGRES_DSN"); dsn != "" {
		return dsn
	}
	cfg := config.LoadAllowUnconfigured()
	if cfg != nil && cfg.PostgresDSN != "" {
		return cfg.PostgresDSN
	}
	return ""
}

func sanitizeDSN(dsn string) string {
	const marker = "://"
	i := 0
	if idx := strings.Index(dsn, marker); idx >= 0 {
		i = idx + len(marker)
	}
	rest := dsn[i:]
	at := strings.LastIndex(rest, "@")
	if at < 0 {
		return dsn
	}
	userinfo := rest[:at]
	if colon := strings.Index(userinfo, ":"); colon >= 0 {
		userinfo = userinfo[:colon] + ":*****"
	}
	return dsn[:i] + userinfo + rest[at:]
}

func runDBStatus(cmd *cobra.Command, args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	dsn := getDSN()
	if err := db.ConnectPostgres(ctx, dsn, 2, 1); err != nil {
		return fmt.Errorf("连接数据库失败: %w", err)
	}
	defer db.ClosePostgres()

	if err := db.Pool.Ping(ctx); err != nil {
		return fmt.Errorf("数据库不可达: %w", err)
	}

	fmt.Println("Database Status")
	fmt.Println("===============")
	fmt.Printf("DSN:       %s\n", sanitizeDSN(dsn))
	fmt.Printf("Connected: yes\n")

	var revision string
	if err := db.Pool.QueryRow(ctx, `SELECT version_num FROM alembic_version`).Scan(&revision); err != nil {
		fmt.Println("Migrations: (alembic_version 不存在或为空 —— 数据库尚未迁移)")
		fmt.Println("            执行: alembic upgrade head（全新库）/ alembic stamp head（已有库）")
		return nil
	}
	fmt.Printf("\nApplied migration: %s\n", revision)
	return nil
}
