package db

import (
	"context"
	"fmt"
)


var RequiredTables = []string{
	"users",
	"tenants",
	"sessions",
	"messages",
	"agents",
	"api_keys",
	"system_settings",
	"audit_logs",
	"usage_events",
}

func CheckMissingTables(ctx context.Context) ([]string, error) {
	if Pool == nil {
		return nil, fmt.Errorf("database pool not initialized")
	}

	rows, err := Pool.Query(ctx, `
		SELECT t.name
		  FROM unnest($1::text[]) AS t(name)
		 WHERE to_regclass('public.' || t.name) IS NULL`, RequiredTables)
	if err != nil {
		return nil, fmt.Errorf("check required tables: %w", err)
	}
	defer rows.Close()

	missing := make([]string, 0, len(RequiredTables))
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan missing table: %w", err)
		}
		missing = append(missing, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate missing tables: %w", err)
	}
	return missing, nil
}
