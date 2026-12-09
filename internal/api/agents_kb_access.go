package api


import (
	"context"
	"fmt"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

type kbAccessStore interface {
	FetchOne(ctx context.Context, sql string, args ...interface{}) (map[string]interface{}, error)
}

func kbStore() kbAccessStore {
	if db.GlobalDBManager == nil {
		return nil
	}
	return db.GlobalDBManager
}

func validateAgentKBID(
	ctx context.Context, store kbAccessStore, kbID, userID string, tenantID int16,
) error {
	kbID = trimSpace(kbID)
	if kbID == "" {
		return nil
	}
	if store == nil {
		return fmt.Errorf("knowledge base validation unavailable")
	}
	row, err := store.FetchOne(ctx, `
		SELECT COALESCE(user_id::text, '') AS owner_id,
		       COALESCE(visibility, '') AS visibility,
		       COALESCE(tenant_id, 0) AS kb_tenant
		  FROM knowledge_bases
		 WHERE id = $1`, kbID)
	if err != nil {
		return fmt.Errorf("knowledge base lookup failed: %w", err)
	}
	if row == nil {
		return fmt.Errorf("knowledge base not found or not accessible")
	}
	if kbRowAccessible(row, userID, tenantID) {
		return nil
	}
	return fmt.Errorf("knowledge base not found or not accessible")
}

func kbRowAccessible(row map[string]interface{}, userID string, tenantID int16) bool {
	owner := stringOf(row["owner_id"])
	if owner != "" && owner == trimSpace(userID) {
		return true
	}
	switch stringOf(row["visibility"]) {
	case "public":
		return true
	case "tenant":
		kbTenant := int(intOf(row["kb_tenant"]))
		return kbTenant != 0 && kbTenant == int(tenantID)
	}
	return false
}
