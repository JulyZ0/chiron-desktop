package db

import "os"


func RedisKey(name string) string {
	return os.Getenv("REDIS_KEY_PREFIX") + name
}
