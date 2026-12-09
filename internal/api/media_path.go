package api

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	maxAssetFolderDepth  = 16
	maxAssetSegmentChars = 200
)

var errInvalidAssetPath = errors.New("invalid media asset path")

func splitAssetPath(raw string) (folders []string, name string, err error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return nil, "", fmt.Errorf("%w: empty name", errInvalidAssetPath)
	}
	if strings.Contains(cleaned, `\`) {
		return nil, "", fmt.Errorf(
			"%w: use '/' as the only separator, got %q", errInvalidAssetPath, raw)
	}
	if strings.HasPrefix(cleaned, "/") {
		return nil, "", fmt.Errorf(
			"%w: paths are relative to the media library root, got %q", errInvalidAssetPath, raw)
	}
	if strings.HasSuffix(cleaned, "/") {
		return nil, "", fmt.Errorf(
			"%w: %q ends with '/' (that is a folder path, not a file); "+
				"pass a full file path like 'dir/name.ext', or create the folder via POST /v1/media/folders",
			errInvalidAssetPath, raw)
	}

	parts := strings.Split(cleaned, "/")
	if err := checkPathSegments(parts, raw); err != nil {
		return nil, "", err
	}

	name = parts[len(parts)-1]
	folders = parts[:len(parts)-1]
	if len(folders) > maxAssetFolderDepth {
		return nil, "", fmt.Errorf(
			"%w: path nests %d levels deep (max %d)",
			errInvalidAssetPath, len(folders), maxAssetFolderDepth)
	}
	return folders, name, nil
}

func checkPathSegments(parts []string, raw string) error {
	for _, part := range parts {
		if part == "" {
			return fmt.Errorf("%w: empty path segment in %q", errInvalidAssetPath, raw)
		}
		if part == "." || part == ".." {
			return fmt.Errorf(
				"%w: '.' and '..' are not allowed in %q", errInvalidAssetPath, raw)
		}
		if len([]rune(part)) > maxAssetSegmentChars {
			return fmt.Errorf(
				"%w: segment %q exceeds %d characters",
				errInvalidAssetPath, truncateForError(part), maxAssetSegmentChars)
		}
		for _, r := range part {
			if r < 0x20 || r == 0x7f {
				return fmt.Errorf(
					"%w: control characters are not allowed in %q",
					errInvalidAssetPath, truncateForError(part))
			}
		}
	}
	return nil
}

func splitFolderPath(raw string) ([]string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return nil, fmt.Errorf("%w: empty folder name", errInvalidAssetPath)
	}
	if strings.Contains(cleaned, `\`) {
		return nil, fmt.Errorf(
			"%w: use '/' as the only separator, got %q", errInvalidAssetPath, raw)
	}
	if strings.HasPrefix(cleaned, "/") {
		return nil, fmt.Errorf(
			"%w: paths are relative to the media library root, got %q", errInvalidAssetPath, raw)
	}
	cleaned = strings.TrimSuffix(cleaned, "/")
	if cleaned == "" {
		return nil, fmt.Errorf("%w: empty folder name", errInvalidAssetPath)
	}
	parts := strings.Split(cleaned, "/")
	if err := checkPathSegments(parts, raw); err != nil {
		return nil, err
	}
	if len(parts) > maxAssetFolderDepth {
		return nil, fmt.Errorf(
			"%w: path nests %d levels deep (max %d)",
			errInvalidAssetPath, len(parts), maxAssetFolderDepth)
	}
	return parts, nil
}

func truncateForError(s string) string {
	const limit = 40
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "…"
}

func ensureFolderChain(
	ctx context.Context,
	tx pgx.Tx,
	tenantID int16,
	userID string,
	baseParent string,
	folders []string,
) (string, error) {
	if baseParent != "" {
		var ok bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM media_assets
			   WHERE id = $1 AND tenant_id = $2 AND user_id = $3 AND type = 'folder')`,
			baseParent, tenantID, userID).Scan(&ok); err != nil {
			return "", fmt.Errorf("check parent folder: %w", err)
		}
		if !ok {
			return "", fmt.Errorf(
				"%w: parent folder %q not found (it may have been deleted, or is not a folder)",
				errInvalidAssetPath, baseParent)
		}
	}

	parentID := baseParent
	pathSoFar := baseParent
	for _, segment := range folders {
		pathSoFar += "/" + segment
		lockKey := fmt.Sprintf("media_folder:%d:%s:%s", tenantID, userID, pathSoFar)
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, lockKey); err != nil {
			return "", fmt.Errorf("lock folder %q: %w", segment, err)
		}

		var folderID string
		err := tx.QueryRow(ctx,
			`SELECT id FROM media_assets
			  WHERE tenant_id = $1 AND user_id = $2 AND type = 'folder'
			    AND COALESCE(parent_id, '') = $3 AND name = $4
			  ORDER BY created_at
			  LIMIT 1`,
			tenantID, userID, parentID, segment).Scan(&folderID)

		switch {
		case err == nil:
			parentID = folderID
		case errors.Is(err, pgx.ErrNoRows):
			if err := tx.QueryRow(ctx,
				`INSERT INTO media_assets (id, tenant_id, user_id, type, name, parent_id, created_at, updated_at)
				 VALUES (gen_random_uuid(), $1, $2, 'folder', $3, $4, NOW(), NOW())
				 RETURNING id`,
				tenantID, userID, segment, parentID).Scan(&folderID); err != nil {
				return "", fmt.Errorf("create folder %q: %w", segment, err)
			}
			parentID = folderID
		default:
			return "", fmt.Errorf("lookup folder %q: %w", segment, err)
		}
	}
	return parentID, nil
}
