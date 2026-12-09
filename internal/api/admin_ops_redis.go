package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)



func (h *AdminHandler) redisDo(ctx context.Context, args ...interface{}) (interface{}, error) {
	if db.Redis == nil {
		return nil, fmt.Errorf("redis unavailable")
	}
	cmd := db.Redis.Do(ctx, args...)
	if cmd.Err() != nil {
		return nil, cmd.Err()
	}
	return cmd.Result()
}

func (h *AdminHandler) RedisSlowLog(w http.ResponseWriter, r *http.Request) {
	res, err := h.redisDo(r.Context(), "SLOWLOG", "GET", 20)
	if err != nil {
		OK(w, map[string]interface{}{"slow_log": []interface{}{}, "error": "redis error"})
		return
	}
	OK(w, map[string]interface{}{"slow_log": normalizeSlowLog(res)})
}

func normalizeSlowLog(raw interface{}) []map[string]interface{} {
	items, ok := raw.([]interface{})
	if !ok {
		return []map[string]interface{}{}
	}
	out := make([]map[string]interface{}, 0, len(items))
	for _, it := range items {
		var entry map[string]interface{}
		switch v := it.(type) {
		case []interface{}:
			if len(v) < 4 {
				continue
			}
			cmd, args := splitSlowLogCommand(v[3])
			entry = map[string]interface{}{
				"id":          asInt64(v[0]),
				"timestamp":   asInt64(v[1]),
				"duration_us": asInt64(v[2]),
				"command":     cmd,
				"args":        args,
			}
			if len(v) >= 5 {
				entry["client"] = asString(v[4])
			}
			if len(v) >= 6 {
				entry["name"] = asString(v[5])
			}
		default:
			m := slowLogStringMap(v)
			if len(m) == 0 {
				continue
			}
			cmd, args := splitSlowLogCommand(m["command"])
			entry = map[string]interface{}{
				"id":          asInt64(m["id"]),
				"timestamp":   asInt64(m["timestamp"]),
				"duration_us": asInt64(m["duration"]),
				"command":     cmd,
				"args":        args,
			}
			if c, ok := m["client-addr"]; ok {
				entry["client"] = asString(c)
			}
			if n, ok := m["client-name"]; ok {
				entry["name"] = asString(n)
			}
		}
		if entry != nil {
			out = append(out, entry)
		}
	}
	return out
}

func splitSlowLogCommand(v interface{}) (string, string) {
	switch t := v.(type) {
	case []interface{}:
		parts := make([]string, 0, len(t))
		for _, p := range t {
			parts = append(parts, asString(p))
		}
		if len(parts) == 0 {
			return "", ""
		}
		return parts[0], strings.Join(parts[1:], " ")
	default:
		fields := strings.Fields(asString(v))
		if len(fields) == 0 {
			return "", ""
		}
		return fields[0], strings.Join(fields[1:], " ")
	}
}

func slowLogStringMap(v interface{}) map[string]interface{} {
	switch t := v.(type) {
	case map[string]interface{}:
		return t
	case map[interface{}]interface{}:
		out := make(map[string]interface{}, len(t))
		for k, val := range t {
			out[fmt.Sprint(k)] = val
		}
		return out
	default:
		return nil
	}
}

func asString(v interface{}) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case []byte:
		return string(t)
	default:
		return fmt.Sprint(t)
	}
}

func asInt64(v interface{}) int64 {
	switch t := v.(type) {
	case nil:
		return 0
	case int64:
		return t
	case int:
		return int64(t)
	case uint64:
		return int64(t)
	case float64:
		return int64(t)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		return n
	case []byte:
		n, _ := strconv.ParseInt(strings.TrimSpace(string(t)), 10, 64)
		return n
	default:
		return 0
	}
}

func (h *AdminHandler) RedisFlushAll(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Confirm bool `json:"confirm"`
	}
	_ = DecodeJSON(w, r, &body)
	if !body.Confirm {
		BadRequest(w, "confirm=true is required to flush redis")
		return
	}
	if db.Redis == nil {
		logAndRespond(w, fmt.Errorf("redis unavailable"), http.StatusInternalServerError, "flush failed")
		return
	}
	masters := 0
	if err := db.Redis.ForEachMaster(r.Context(), func(ctx context.Context, node db.RedisClient) error {
		if _, err := node.Do(ctx, "FLUSHDB").Result(); err != nil {
			return err
		}
		masters++
		return nil
	}); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "flush failed")
		return
	}
	slog.Info("redis flushed", "masters", masters)
	OK(w, map[string]interface{}{"status": "flushed", "masters": masters})
}
