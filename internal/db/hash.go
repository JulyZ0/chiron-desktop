package db

import (
	"context"
	"fmt"
)

func ParseHashReply(reply interface{}) map[string]string {
	out := make(map[string]string)
	switch v := reply.(type) {
	case map[interface{}]interface{}:
		for key, val := range v {
			out[fmt.Sprint(key)] = fmt.Sprint(val)
		}
	case map[string]interface{}:
		for key, val := range v {
			out[key] = fmt.Sprint(val)
		}
	case map[string]string:
		for key, val := range v {
			out[key] = val
		}
	case []interface{}:
		for i := 0; i+1 < len(v); i += 2 {
			out[fmt.Sprint(v[i])] = fmt.Sprint(v[i+1])
		}
	case []string:
		for i := 0; i+1 < len(v); i += 2 {
			out[v[i]] = v[i+1]
		}
	}
	return out
}

func HashAll(ctx context.Context, rdb RedisClient, key string) (map[string]string, error) {
	if rdb == nil {
		return map[string]string{}, nil
	}
	res := rdb.Do(ctx, "HGETALL", key)
	if err := res.Err(); err != nil {
		return nil, err
	}
	return ParseHashReply(res.Val()), nil
}
