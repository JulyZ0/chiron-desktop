package api

import (
	"context"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// loadJobListFromRedis 从 Redis 读一个会话的作业列表。
//
// 对应 Python `tools/jobs.py` 的 `_list_jobs` 里 Redis 那个分支：
//
//	ids = await redis.zrevrange(index_key(sid), 0, limit - 1)
//	for raw in ids:
//	    meta = await redis.hgetall(meta_key(job_id))
//	    raw_result = await redis.get(result_key(job_id))
//	    ...
//
// **只做 Redis 那一段**。Python 在 Redis 不可用或返回空时会回退到进程内字典
// （`_jobs` / `_job_sessions`），Go 侧没有对应的进程内作业表——作业由引擎进程
// 执行，Go 只读它们的持久记录。所以这里 Redis 失败就是失败，没有回退。
//
// 三段查询的键与 Python 一一对应：
//
//	JobIndexKey(sid)  ←→  index_key(sid)   = rkey("job:index:{sid}")
//	JobMetaKey(jobID) ←→  meta_key(jobID)  = rkey("job:meta:{job_id}")
//	JobResultKey(...) ←→  result_key(...)  = rkey("job:result:{job_id}")
//
// **单条的坏数据不中断整个列表**，与 Python 一致（那边每条都有 try/except，
// 外层还有一个大的 catch；这里把「读不到这一条」处理成跳过）。
func loadJobListFromRedis(
	ctx context.Context, redis db.RedisClient, sessionID string, limit int,
) ([]tools.JobListEntry, error) {
	if redis == nil {
		return nil, errRedisUnavailable
	}

	clamped := tools.ClampJobListLimit(limit)

	// **倒序取索引**：最新的在前，与 Python 的 zrevrange 一致
	ids, err := redis.ZRevRange(ctx, tools.JobIndexKey(sessionID), 0, int64(clamped-1)).Result()
	if err != nil {
		return nil, err
	}

	entries := make([]tools.JobListEntry, 0, len(ids))
	for _, jobID := range ids {
		if jobID == "" {
			continue
		}

		// **元信息读不到就跳过这一条**，不让一条坏记录拖垮整页
		rawMeta, metaErr := redis.HGetAll(ctx, tools.JobMetaKey(jobID)).Result()
		if metaErr != nil {
			continue
		}
		// **HGetAll 返回 map[string]string，而 DecodeJobMeta 要 map[string]any**
		//
		// 转一层是必要的：Redis 的 hash 值本来就是字符串，但 Python 的
		// `hgetall` 返回的是 bytes，`_decode` 之后才成为 str。Go 的
		// go-redis 已经把 redis 哈希转成 map[string]string 了，所以这里
		// 只需要把它变成 `map[string]any` 供解码函数使用。
		metaInput := make(map[string]any, len(rawMeta))
		for key, value := range rawMeta {
			metaInput[key] = value
		}
		meta := tools.DecodeJobMeta(metaInput)

		// **结果读不到不跳过**：作业可能还在跑，没有结果记录是正常的
		rawResult, _ := redis.Get(ctx, tools.JobResultKey(jobID)).Result()
		result := tools.ParseJobResultBlob(rawResult)

		entries = append(entries, tools.BuildJobListEntry(jobID, meta, result))
	}
	return entries, nil
}
