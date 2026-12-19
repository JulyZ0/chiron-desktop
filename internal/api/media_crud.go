package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

type MediaHandler struct {
	store         storage.FileStore
	authenticator *auth.Authenticator
	root          string
}

func NewMediaHandler(store storage.FileStore, authenticator *auth.Authenticator) *MediaHandler {
	return &MediaHandler{store: store, authenticator: authenticator}
}

func (h *MediaHandler) SetMediaRoot(root string) {
	h.root = root
}

type MediaAsset struct {
	ID        string                 `json:"id"`
	Type      string                 `json:"type"`
	Name      string                 `json:"name"`
	FileURL   string                 `json:"file_url"`
	MimeType  string                 `json:"mime_type,omitempty"`
	Thumbnail string                 `json:"thumbnail,omitempty"`
	Metadata  map[string]interface{} `json:"metadata,omitempty"`
	Tags      []string               `json:"tags,omitempty"`
	Category  string                 `json:"category,omitempty"`
	Size      int64                  `json:"size"`
	CreatedAt time.Time              `json:"created_at"`
	UpdatedAt time.Time              `json:"updated_at"`
}

func (h *MediaHandler) List(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	parentID := r.URL.Query().Get("parent_id")
	category := r.URL.Query().Get("category")
	mediaType := r.URL.Query().Get("type")
	search := r.URL.Query().Get("search")
	tagsParam := r.URL.Query().Get("tags")
	page, pageSize := parsePagination(r.URL.Query())

	where := " WHERE tenant_id = $1 AND user_id = $2 AND COALESCE(parent_id, '') = $3"
	args := []interface{}{claims.TenantID, claims.UserID, parentID}
	argIdx := 4

	if category != "" {
		where += fmt.Sprintf(" AND category = $%d", argIdx)
		args = append(args, category)
		argIdx++
	}
	if mediaType != "" {
		where += fmt.Sprintf(" AND type = $%d", argIdx)
		args = append(args, mediaType)
		argIdx++
	}
	if search != "" {
		where += fmt.Sprintf(" AND name ILIKE $%d", argIdx)
		args = append(args, "%"+search+"%")
		argIdx++
	}
	if tagsParam != "" {
		tagList := strings.Split(tagsParam, ",")
		clean := make([]string, 0, len(tagList))
		for _, t := range tagList {
			if t = strings.TrimSpace(t); t != "" {
				clean = append(clean, t)
			}
		}
		for _, tag := range clean {
			// tags 列是逗号分隔的 varchar，单个标签必须能被精确匹配到：
			// 只有 `LIKE 'tag,%'` / `'%,tag,%'` / `'%,tag'` 三种边界时，
			// 只有一个标签的行（列值就是 `tag`）永远匹配不上。
			where += fmt.Sprintf(
				" AND (tags = $%d OR tags LIKE $%d OR tags LIKE $%d OR tags LIKE $%d)",
				argIdx, argIdx+1, argIdx+2, argIdx+3)
			args = append(args, tag, tag+",%", "%,"+tag, "%,"+tag+",%")
			argIdx += 4
		}
	}

	var total int64
	if err := db.GlobalDBManager.QueryRow(r.Context(), "SELECT COUNT(*) FROM media_assets"+where, args...).Scan(&total); err != nil {
		InternalError(w, "count media assets")
		return
	}

	query := `SELECT id, type, name, COALESCE(file_url, ''), COALESCE(mime_type, ''),
		COALESCE(thumbnail, ''), COALESCE(metadata, '{}'), COALESCE(tags, ''), COALESCE(category, ''), COALESCE(size, 0), created_at, updated_at
		FROM media_assets` + where +
		" ORDER BY (type = 'folder') DESC, name ASC LIMIT $%d OFFSET $%d"
	args = append(args, pageSize, (page-1)*pageSize)
	query = fmt.Sprintf(query, argIdx, argIdx+1)

	rows, err := db.GlobalDBManager.Query(r.Context(), query, args...)
	if err != nil {
		InternalError(w, "query media assets")
		return
	}
	defer rows.Close()

	items := make([]MediaAsset, 0, pageSize)
	for rows.Next() {
		var a MediaAsset
		var metadataJSON []byte
		var tagsStr string
		if err := rows.Scan(&a.ID, &a.Type, &a.Name, &a.FileURL, &a.MimeType,
			&a.Thumbnail, &metadataJSON, &tagsStr, &a.Category, &a.Size, &a.CreatedAt, &a.UpdatedAt); err != nil {
			slog.Error("scan media asset row failed", "error", err, "id", a.ID, "type", a.Type)
			continue
		}
		if len(metadataJSON) > 0 && string(metadataJSON) != "{}" && string(metadataJSON) != "null" {
			if err := json.Unmarshal(metadataJSON, &a.Metadata); err != nil {
				slog.Warn("media: unmarshal metadata failed", "error", err)
			}
		}
		if tagsStr != "" {
			a.Tags = strings.Split(tagsStr, ",")
		}
		items = append(items, a)
	}
	if err := rows.Err(); err != nil {
		slog.Error("iterate media assets failed", "error", err)
		InternalError(w, "iterate media assets")
		return
	}

	OK(w, map[string]interface{}{"items": items, "total": total, "page": page, "page_size": pageSize})
}

func (h *MediaHandler) Create(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	var body struct {
		Type     string                 `json:"type"`
		Name     string                 `json:"name"`
		Content  string                 `json:"content"`
		Category string                 `json:"category"`
		Tags     []string               `json:"tags"`
		Metadata map[string]interface{} `json:"metadata"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if body.Name == "" {
		BadRequest(w, "name is required")
		return
	}
	if sanitizeUploadName(body.Name) == "" {
		BadRequest(w, "invalid name")
		return
	}
	detectedText := truncateMIME(http.DetectContentType([]byte(body.Content)))
	if body.Content != "" && (isActiveContentMIME(detectedText) || isExecutableMIME(detectedText, body.Name)) {
		BadRequest(w, "file type not allowed: "+detectedText)
		return
	}
	if isExecutableMIME("", body.Name) {
		BadRequest(w, "file type not allowed: "+body.Name)
		return
	}
	if body.Type == "" {
		body.Type = "text"
	}

	var assetID string
	fileURL := ""

	if body.Content != "" {
		metadataJSON, _ := json.Marshal(body.Metadata)
		tagsStr := ""
		if len(body.Tags) > 0 {
			tagsStr = strings.Join(body.Tags, ",")
		}

		err := db.GlobalDBManager.QueryRow(r.Context(),
			`INSERT INTO media_assets (id, tenant_id, user_id, type, name, file_url, category, tags, metadata, size, parent_id, created_at, updated_at)
			 VALUES (gen_random_uuid(), $1, $2, $3, $4, '', $5, $6, $7, $8, '', NOW(), NOW())
			 RETURNING id`,
			claims.TenantID, claims.UserID, body.Type, body.Name, nullableStr(body.Category), tagsStr, string(metadataJSON), len(body.Content),
		).Scan(&assetID)
		if err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "create asset failed")
			return
		}

		objectKey := mediaObjectKey(claims.TenantID, assetID, sanitizeUploadName(body.Name))
		if err := h.store.Write(r.Context(), objectKey, []byte(body.Content)); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "save file failed")
			return
		}
		fileURL = h.objectURL(objectKey)

		_, err = db.GlobalDBManager.Exec(r.Context(),
			`UPDATE media_assets SET file_url = $1, file_path = $2, mime_type = $3
			 WHERE id = $4 AND tenant_id = $5`,
			fileURL, objectKey, truncateMIME(detectedText), assetID, claims.TenantID)
		if err != nil {
			slog.Warn("update file_url", "error", err)
		}
	} else {
		metadataJSON, _ := json.Marshal(body.Metadata)
		tagsStr := ""
		if len(body.Tags) > 0 {
			tagsStr = strings.Join(body.Tags, ",")
		}

		err := db.GlobalDBManager.QueryRow(r.Context(),
			`INSERT INTO media_assets (id, tenant_id, user_id, type, name, file_url, category, tags, metadata, size, parent_id, created_at, updated_at)
			 VALUES (gen_random_uuid(), $1, $2, $3, $4, '', $5, $6, $7, $8, '', NOW(), NOW())
			 RETURNING id`,
			claims.TenantID, claims.UserID, body.Type, body.Name, nullableStr(body.Category), tagsStr, string(metadataJSON), 0,
		).Scan(&assetID)
		if err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "create asset failed")
			return
		}
	}

	OK(w, map[string]string{"id": assetID, "name": body.Name, "type": body.Type, "file_url": fileURL})
}

func (h *MediaHandler) ListFolders(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	rows, err := db.GlobalDBManager.Query(r.Context(),
		`SELECT id, name, COALESCE(parent_id::text, '') FROM media_assets
		 WHERE tenant_id = $1 AND user_id = $2 AND type = 'folder'
		 ORDER BY name`, claims.TenantID, claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "list folders failed")
		return
	}
	defer rows.Close()

	type folderNode struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		ParentID string `json:"parent_id"`
	}
	folders := make([]folderNode, 0, 16)
	for rows.Next() {
		var f folderNode
		if err := rows.Scan(&f.ID, &f.Name, &f.ParentID); err != nil {
			continue
		}
		folders = append(folders, f)
	}
	OK(w, folders)
}

func (h *MediaHandler) CreateFolder(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	var body struct {
		Name     string `json:"name"`
		ParentID string `json:"parent_id"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	segments, pathErr := splitFolderPath(body.Name)
	if pathErr != nil {
		BadRequest(w, pathErr.Error())
		return
	}

	tenantID := claims.TenantID
	tx, err := db.GlobalDBManager.Begin(r.Context())
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "begin transaction failed")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	parentID, err := ensureFolderChain(
		r.Context(), tx, tenantID, claims.UserID, body.ParentID, segments[:len(segments)-1])
	if err != nil {
		if errors.Is(err, errInvalidAssetPath) {
			BadRequest(w, err.Error())
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "create folder chain failed")
		return
	}

	leaf := segments[len(segments)-1]
	var exists bool
	if err := tx.QueryRow(r.Context(),
		`SELECT EXISTS(SELECT 1 FROM media_assets WHERE tenant_id=$1 AND user_id=$2 AND COALESCE(parent_id, '')=$3 AND name=$4)`,
		tenantID, claims.UserID, parentID, leaf).Scan(&exists); err != nil {
		InternalError(w, "check folder name")
		return
	}
	if exists {
		BadRequest(w, "a folder or file with this name already exists")
		return
	}

	var folderID string
	if err := tx.QueryRow(r.Context(),
		`INSERT INTO media_assets (id, tenant_id, user_id, type, name, parent_id, created_at, updated_at)
		 VALUES (gen_random_uuid(), $1, $2, 'folder', $3, $4, NOW(), NOW()) RETURNING id`,
		tenantID, claims.UserID, leaf, parentID).Scan(&folderID); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "create folder failed")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "commit failed")
		return
	}

	OK(w, map[string]string{
		"id":        folderID,
		"name":      leaf,
		"type":      "folder",
		"parent_id": parentID,
		"path":      strings.Join(segments, "/"),
	})
}

func (h *MediaHandler) Update(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}

	var body struct {
		Name     *string   `json:"name"`
		ParentID *string   `json:"parent_id"`
		Tags     *[]string `json:"tags"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if body.Name == nil && body.ParentID == nil && body.Tags == nil {
		BadRequest(w, "nothing to update")
		return
	}

	var curName, curParent string
	if err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT COALESCE(name,''), COALESCE(parent_id,'') FROM media_assets WHERE id=$1 AND tenant_id=$2 AND user_id=$3`,
		id, claims.TenantID, claims.UserID).Scan(&curName, &curParent); err != nil {
		NotFound(w, "media asset not found")
		return
	}

	newName := curName
	if body.Name != nil {
		newName = strings.TrimSpace(*body.Name)
		if newName == "" {
			BadRequest(w, "name cannot be empty")
			return
		}
		if strings.ContainsAny(newName, "/\\") {
			BadRequest(w, "name must not contain path separators; use parent_id to move the item")
			return
		}
	}
	newParent := curParent
	if body.ParentID != nil {
		newParent = *body.ParentID
	}

	if body.ParentID != nil {
		cycle, err := wouldCreateCycle(func(pid string) (string, error) {
			var p string
			err := db.GlobalDBManager.QueryRow(r.Context(),
				`SELECT COALESCE(parent_id,'') FROM media_assets WHERE id=$1 AND tenant_id=$2 AND user_id=$3`,
				pid, claims.TenantID, claims.UserID).Scan(&p)
			if err != nil {
				return "", err
			}
			return p, nil
		}, id, newParent)
		if err != nil {
			InternalError(w, "check move target")
			return
		}
		if cycle {
			BadRequest(w, "cannot move a folder into itself or its own descendant")
			return
		}
	}

	if newName != curName || newParent != curParent {
		var exists bool
		if err := db.GlobalDBManager.QueryRow(r.Context(),
			`SELECT EXISTS(SELECT 1 FROM media_assets WHERE tenant_id=$1 AND user_id=$2 AND COALESCE(parent_id, '')=$3 AND name=$4 AND id<>$5)`,
			claims.TenantID, claims.UserID, newParent, newName, id).Scan(&exists); err != nil {
			InternalError(w, "check name conflict")
			return
		}
		if exists {
			BadRequest(w, "a folder or file with this name already exists")
			return
		}
	}

	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE media_assets SET name=$1, parent_id=$2, updated_at=NOW() WHERE id=$3 AND tenant_id=$4 AND user_id=$5`,
		newName, newParent, id, claims.TenantID, claims.UserID); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "update media asset failed")
		return
	}
	if body.Tags != nil {
		// tags 列是逗号分隔的 varchar(255)，不是 text[]。直接传 []string 会让
		// pgx 找不到 encoding plan（cannot find encode plan for varchar），
		// 于是「改标签」整条链路 500。这里按写入时的格式拼回去。
		if _, err := db.GlobalDBManager.Exec(r.Context(),
			`UPDATE media_assets SET tags=$1, updated_at=NOW() WHERE id=$2 AND tenant_id=$3 AND user_id=$4`,
			joinMediaTags(*body.Tags), id, claims.TenantID, claims.UserID); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "update media tags failed")
			return
		}
	}
	OK(w, map[string]string{"id": id, "name": newName, "parent_id": newParent})
}

// assetObjectKey 计算一个媒体资产的存储对象键。
//
// 先查 `media_assets` 表拿 `file_path`，有就直接用；没有就按
// `用户目录/文件名` 拼。
//
// **当前状态：实现完整、未接线。** 调用方是媒体下载/删除
// 处理器，属于组装层。
//
//nolint:unused // 保留：媒体对象键推导，见上方说明（待上传/删除接线）
func (h *MediaHandler) assetObjectKey(r *http.Request, id string) (string, error) {
	var fileName, filePath, userID string
	err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT COALESCE(name,''), COALESCE(file_path,''), COALESCE(user_id,'') FROM media_assets WHERE id=$1`,
		id).Scan(&fileName, &filePath, &userID)
	if err != nil {
		return "", err
	}
	if filePath != "" {
		return filePath, nil
	}
	dir := "anonymous"
	if userID != "" {
		dir = "u_" + userID
	}
	return fmt.Sprintf("media/%s/%s_%s", dir, legacyShortAssetID(id), fileName), nil
}

// assetObjectKeys 批量解析一批资产的**store 对象键**（可直接喂 FileStore）。
//
// 注意与 mediaOwnedObjectKey 的区别：那个返回的是相对**媒体根**的键，给
// http.ServeFile 用；这里的键相对**存储根**，给 store.Read/OpenStream/Delete 用。
func (h *MediaHandler) assetObjectKeys(ctx context.Context, ids []string, tenantID int16, userID string) (map[string]string, error) {
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	rows, err := db.GlobalDBManager.Query(ctx,
		`SELECT id::text, COALESCE(name,''), COALESCE(file_path,''), COALESCE(user_id,'')
		 FROM media_assets WHERE id = ANY($1) AND tenant_id = $2 AND user_id = $3`,
		ids, tenantID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := make(map[string]string, len(ids))
	for rows.Next() {
		var id, fileName, filePath, userID string
		if err := rows.Scan(&id, &fileName, &filePath, &userID); err != nil {
			continue
		}
		if filePath != "" {
			key, keyErr := mediaStoreKey(filePath, "", h.store)
			if keyErr != nil {
				// 键不可用时跳过：调用方会当作「没有可删对象」，
				// 总比拿一个野路径去 os.Remove 好。
				slog.Warn("media: object key rejected", "asset_id", id, "file_path", filePath, "error", keyErr)
				continue
			}
			keys[id] = key
			continue
		}
		dir := "anonymous"
		if userID != "" {
			dir = "u_" + userID
		}
		keys[id] = fmt.Sprintf("media/%s/%s_%s", dir, legacyShortAssetID(id), fileName)
	}
	return keys, rows.Err()
}

func (h *MediaHandler) Delete(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}

	ctx := r.Context()

	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}

	if err := db.GlobalDBManager.QueryRow(ctx,
		`SELECT 1 FROM media_assets WHERE id = $1 AND tenant_id = $2 AND user_id = $3`,
		id, claims.TenantID, claims.UserID,
	).Scan(new(int)); err != nil {
		NotFound(w, "media asset not found")
		return
	}

	ids, err := collectFolderIDs(func(parent string) ([]string, error) {
		return h.getChildren(ctx, claims.TenantID, claims.UserID, parent)
	}, id)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "collect folder tree failed")
		return
	}

	keys, err := h.assetObjectKeys(ctx, ids, claims.TenantID, claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "resolve media keys failed")
		return
	}
	for _, aid := range ids {
		if key, ok := keys[aid]; ok && key != "" {
			if err := h.store.Delete(ctx, key); err != nil {
				slog.Warn("failed to delete media object", "key", key, "error", err)
			}
		}
	}

	if _, err := db.GlobalDBManager.Exec(ctx,
		`DELETE FROM media_assets WHERE id = ANY($1) AND tenant_id=$2 AND user_id=$3`,
		ids, claims.TenantID, claims.UserID); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "delete media asset failed")
		return
	}

	OK(w, map[string]interface{}{"status": "deleted", "deleted": len(ids)})
}

func (h *MediaHandler) BatchDelete(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	var body struct {
		IDs []string `json:"ids"`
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

	owned := make([]string, 0, len(body.IDs))
	ownedSet := make(map[string]struct{}, len(body.IDs))
	{
		rows, err := db.GlobalDBManager.Query(ctx,
			`SELECT id FROM media_assets WHERE id = ANY($1) AND tenant_id = $2 AND user_id = $3`,
			body.IDs, claims.TenantID, claims.UserID)
		if err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "resolve media ownership failed")
			return
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				logAndRespond(w, err, http.StatusInternalServerError, "resolve media ownership failed")
				return
			}
			ownedSet[id] = struct{}{}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "resolve media ownership failed")
			return
		}
	}
	for _, id := range body.IDs {
		if _, ok := ownedSet[id]; !ok {
			continue
		}
		delete(ownedSet, id)
		owned = append(owned, id)
	}
	if len(owned) == 0 {
		NotFound(w, "media asset not found")
		return
	}

	allIDs := make([]string, 0, len(owned))
	for _, id := range owned {
		sub, err := collectFolderIDs(func(parent string) ([]string, error) {
			return h.getChildren(ctx, claims.TenantID, claims.UserID, parent)
		}, id)
		if err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "collect folder tree failed")
			return
		}
		allIDs = append(allIDs, sub...)
	}

	keys, err := h.assetObjectKeys(ctx, allIDs, claims.TenantID, claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "resolve media keys failed")
		return
	}
	for _, id := range allIDs {
		if key, ok := keys[id]; ok && key != "" {
			if err := h.store.Delete(r.Context(), key); err != nil {
				slog.Warn("failed to delete media object", "key", key, "error", err)
			}
		}
	}

	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`DELETE FROM media_assets WHERE id = ANY($1) AND tenant_id=$2 AND user_id=$3`,
		allIDs, claims.TenantID, claims.UserID); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "batch delete media assets failed")
		return
	}
	OK(w, map[string]interface{}{"deleted": len(allIDs)})
}

func (h *MediaHandler) getChildren(ctx context.Context, tenantID int16, userID, parentID string) ([]string, error) {
	rows, err := db.GlobalDBManager.Query(ctx,
		`SELECT id FROM media_assets WHERE tenant_id=$1 AND user_id=$2 AND COALESCE(parent_id, '')=$3`,
		tenantID, userID, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var cid string
		if err := rows.Scan(&cid); err != nil {
			return nil, err
		}
		ids = append(ids, cid)
	}
	return ids, rows.Err()
}

func (h *MediaHandler) objectURL(objectKey string) string {
	inner := h.store
	if atomic, ok := h.store.(*storage.AtomicStore); ok {
		inner = atomic.LoadRaw()
	}
	if s3store, ok := inner.(*storage.S3Store); ok {
		return s3store.ObjectURL(objectKey)
	}
	return "/" + objectKey
}

func mediaObjectKey(tenantID int16, assetID, name string) string {
	if name == "" {
		name = "file"
	}
	return "media/" + tenantStr(tenantID) + "/" + assetID + "/" + name
}

func legacyShortAssetID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
