package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"

	"github.com/JulyZ0/chiron-desktop/internal/engine"
)


const gcPlanDigestVersion = 1

func canonicalStr(v interface{}) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case bool:
		if t {
			return "true"
		}
		return "false"
	case string:
		return strconv.Quote(t)
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'g', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case []interface{}:
		out := "["
		for i, item := range t {
			if i > 0 {
				out += ","
			}
			out += canonicalStr(item)
		}
		return out + "]"
	case []string:
		out := "["
		for i, item := range t {
			if i > 0 {
				out += ","
			}
			out += strconv.Quote(item)
		}
		return out + "]"
	case map[string]interface{}:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := "{"
		for i, k := range keys {
			if i > 0 {
				out += ","
			}
			out += strconv.Quote(k) + ":" + canonicalStr(t[k])
		}
		return out + "}"
	default:
		return strconv.Quote(fmt.Sprint(t))
	}
}

func gcPlanDigestSource(workspaceID string, retentionDays int, plan map[string]interface{}) map[string]interface{} {
	planned := []string{}
	if raw, ok := plan["planned"].([]interface{}); ok {
		for _, item := range raw {
			planned = append(planned, fmt.Sprint(item))
		}
	}
	if raw, ok := plan["planned"].([]string); ok {
		planned = append(planned, raw...)
	}
	sort.Strings(planned)

	dangling := []string{}
	if raw, ok := plan["dangling_refs"].([]interface{}); ok {
		for _, item := range raw {
			dangling = append(dangling, fmt.Sprint(item))
		}
	}
	sort.Strings(dangling)

	return map[string]interface{}{
		"v":              gcPlanDigestVersion,
		"workspace":      workspaceID,
		"retention_days": retentionDays,
		"scanned":        plan["scanned"],
		"referenced":     plan["referenced"],
		"expired":        plan["expired"],
		"tree_paths":     plan["tree_paths"],
		"deleted":        plan["deleted"],
		"freed_bytes":    plan["freed_bytes"],
		"planned":        planned,
		"dangling_refs":  dangling,
	}
}

func gcPlanDigest(workspaceID string, retentionDays int, plan map[string]interface{}) string {
	canonical := canonicalStr(gcPlanDigestSource(workspaceID, retentionDays, plan))
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:16])
}

func verifyGcPlanAgainstSnapshot(
	ctx context.Context,
	python *engine.PythonClient,
	workspaceID string,
	roots []string,
	retentionDays int,
	provided string,
) (string, bool, error) {
	latest, err := gcPlanSnapshot(ctx, python, workspaceID, roots, retentionDays)
	if err != nil {
		return "", false, err
	}
	return latest, latest == provided, nil
}
