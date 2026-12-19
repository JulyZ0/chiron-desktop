package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/jackc/pgx/v5"
)

type copyNode struct {
	Name     string
	Type     string
	MimeType string
	Category string
	Size     int64
}

type pendingObject struct {
	AssetID string
	SrcKey  string
	DstKey  string
	Size    int64
}

func (h *MediaHandler) Copy(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	var body struct {
		IDs      []string `json:"ids"`
		ParentID string   `json:"parent_id"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if len(body.IDs) == 0 {
		BadRequest(w, "ids is required")
		return
	}

	ctx := r.Context()
	tenantID, userID := claims.TenantID, claims.UserID

	srcKeys, err := h.assetObjectKeys(ctx, body.IDs, tenantID, userID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "resolve source keys failed")
		return
	}

	tx, err := db.GlobalDBManager.Begin(ctx)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "begin copy tx failed")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var created []string
	var pending []pendingObject
	for _, srcID := range body.IDs {
		if err := h.copyTree(ctx, tx, tenantID, userID, srcID, body.ParentID, srcKeys, &created, &pending); err != nil {
			if err == errAssetNotFound {
				NotFound(w, "media asset not found")
				return
			}
			logAndRespond(w, err, http.StatusInternalServerError, "copy asset failed")
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "commit copy failed")
		return
	}

	failed := 0
	for _, p := range pending {
		if err := h.streamCopy(ctx, p); err != nil {
			failed++
			// 字节没拷过去的话这条新行是「幽灵资产」：列表里看得见、打开永远
			// 404。宁可回滚这一行，也不要把假结果留在库库和 UI 里。
			slog.Warn("copy object failed", "asset_id", p.AssetID, "src", p.SrcKey, "dst", p.DstKey, "error", err)
			if _, delErr := db.GlobalDBManager.Exec(ctx,
				`DELETE FROM media_assets WHERE id=$1 AND tenant_id=$2 AND user_id=$3`,
				p.AssetID, tenantID, userID); delErr != nil {
				slog.Warn("cleanup copied asset failed", "asset_id", p.AssetID, "error", delErr)
			}
			created = removeString(created, p.AssetID)
			continue
		}
		if _, err := db.GlobalDBManager.Exec(ctx,
			`UPDATE media_assets SET file_url=$1, file_path=$2 WHERE id=$3 AND tenant_id=$4 AND user_id=$5`,
			h.objectURL(p.DstKey), p.DstKey, p.AssetID, tenantID, userID); err != nil {
			slog.Warn("update copied file_url failed", "asset_id", p.AssetID, "error", err)
		}
	}

	OK(w, map[string]interface{}{
		"status": "copied", "ids": created, "count": len(created), "failed": failed,
	})
}

func removeString(values []string, target string) []string {
	out := values[:0]
	for _, v := range values {
		if v != target {
			out = append(out, v)
		}
	}
	return out
}

var errAssetNotFound = fmt.Errorf("media asset not found")

func (h *MediaHandler) copyTree(
	ctx context.Context,
	tx pgx.Tx,
	tenantID int16,
	userID, srcID, dstParent string,
	srcKeys map[string]string,
	created *[]string,
	pending *[]pendingObject,
) error {
	node, err := loadCopyNodeInTx(ctx, tx, tenantID, userID, srcID)
	if err != nil {
		return err
	}

	name, err := uniqueSiblingNameInTx(ctx, tx, tenantID, userID, dstParent, node.Name, node.Type)
	if err != nil {
		return err
	}

	var newID string
	if err := tx.QueryRow(ctx,
		`INSERT INTO media_assets (id, tenant_id, user_id, type, name, file_url, mime_type, category, size, parent_id, created_at, updated_at)
		 VALUES (gen_random_uuid(), $1, $2, $3, $4, '', $5, $6, $7, $8, NOW(), NOW())
		 RETURNING id`,
		tenantID, userID, node.Type, name, nullableStr(node.MimeType), nullableStr(node.Category), node.Size, dstParent,
	).Scan(&newID); err != nil {
		return fmt.Errorf("insert copied asset: %w", err)
	}
	*created = append(*created, newID)

	if node.Type == "folder" {
		children, err := childIDsInTx(ctx, tx, tenantID, userID, srcID)
		if err != nil {
			return err
		}
		for _, cid := range children {
			if err := h.copyTree(ctx, tx, tenantID, userID, cid, newID, srcKeys, created, pending); err != nil {
				return err
			}
		}
		return nil
	}

	if srcKey := srcKeys[srcID]; srcKey != "" {
		*pending = append(*pending, pendingObject{
			AssetID: newID,
			SrcKey:  srcKey,
			DstKey:  mediaObjectKey(tenantID, newID, sanitizeUploadName(name)),
			Size:    node.Size,
		})
	}
	return nil
}

func (h *MediaHandler) streamCopy(ctx context.Context, p pendingObject) error {
	rc, err := h.store.OpenStream(ctx, p.SrcKey)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	return h.store.WriteStream(ctx, p.DstKey, rc, p.Size, 0o644)
}

func loadCopyNodeInTx(ctx context.Context, tx pgx.Tx, tenantID int16, userID, id string) (copyNode, error) {
	var n copyNode
	var mime, category *string
	err := tx.QueryRow(ctx,
		`SELECT name, COALESCE(type,''), mime_type, category, COALESCE(size, 0)
		   FROM media_assets WHERE id=$1 AND tenant_id=$2 AND user_id=$3`,
		id, tenantID, userID).Scan(&n.Name, &n.Type, &mime, &category, &n.Size)
	if err != nil {
		return n, errAssetNotFound
	}
	if mime != nil {
		n.MimeType = *mime
	}
	if category != nil {
		n.Category = *category
	}
	return n, nil
}

func childIDsInTx(ctx context.Context, tx pgx.Tx, tenantID int16, userID, parent string) ([]string, error) {
	rows, err := tx.Query(ctx,
		`SELECT id FROM media_assets WHERE tenant_id=$1 AND user_id=$2 AND COALESCE(parent_id,'')=$3`,
		tenantID, userID, parent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func uniqueSiblingNameInTx(
	ctx context.Context,
	tx pgx.Tx,
	tenantID int16,
	userID, parent, name, typ string,
) (string, error) {
	stem, ext := name, ""
	if typ != "folder" {
		if i := strings.LastIndex(name, "."); i > 0 {
			stem, ext = name[:i], name[i:]
		}
	}
	candidate := name
	for n := 2; n < 1000; n++ {
		var exists bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM media_assets
			   WHERE tenant_id=$1 AND user_id=$2 AND COALESCE(parent_id,'')=$3 AND name=$4)`,
			tenantID, userID, parent, candidate).Scan(&exists); err != nil {
			return "", fmt.Errorf("check name conflict: %w", err)
		}
		if !exists {
			return candidate, nil
		}
		candidate = fmt.Sprintf("%s (%d)%s", stem, n, ext)
	}
	return "", fmt.Errorf("too many name collisions for %q", name)
}
