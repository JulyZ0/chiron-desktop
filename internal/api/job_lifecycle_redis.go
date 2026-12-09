package api

import (
	"context"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// loadJobOutput 查一条作业的输出。
//
// 对应 Python `tools/jobs.py` 的 `job_output` 里 Redis 那个分支：
//
//	rv = await redis.get(result_key(job_id))
//	if rv: return {"job_id":…, "status":…, "output":…, "exit_code":…}
//	mv = await redis.hget(meta_key(job_id), "status")
//	if mv in (b"running", "running"): return {"job_id":…, "status": "running"}
//
// **判定不在这里做**——`tools.ResolveJobOutput` 已经实现了完整的优先级
// （Redis 结果 → Redis running → 本地任务 → 未知），这里只负责把 Redis 读
// 到的原始事实组装成它的输入。
//
// `redis.hget(meta_key, "status")` 在 Go 侧用 `HGetAll` 代替：接口只有
// `HGetAll`，多读几个字段不影响语义（作业元信息就几个键）。
func loadJobOutput(
	ctx context.Context, redis db.RedisClient, jobID string,
) tools.JobOutputView {
	if redis == nil {
		return tools.JobOutputView{JobID: jobID, Error: "redis unavailable"}
	}

	snapshot := tools.JobStateSnapshot{JobID: jobID}

	// **1. 结果记录**
	if raw, err := redis.Get(ctx, tools.JobResultKey(jobID)).Result(); err == nil && raw != "" {
		snapshot.FromRedisResult = true
		snapshot.RedisResult = tools.ParseJobResultBlob(raw)
	}

	// **2. 元信息里的状态**（只在没有结果记录时才起作用，但读了一并给出）
	if meta, err := redis.HGetAll(ctx, tools.JobMetaKey(jobID)).Result(); err == nil {
		snapshot.RedisMetaStatus = meta["status"]
	}

	return tools.ResolveJobOutput(snapshot)
}

// requestJobKill 请求取消一条作业。
//
// 对应 Python `job_kill` 的 Redis 分支：
//
//	if not await redis.exists(meta_key(job_id)): return {"error": "unknown job: …"}
//	if await redis.exists(result_key(job_id)):  return {"error": "job already finished: …"}
//	meta_status = _decode(await redis.hget(meta_key(job_id), "status"))
//	if meta_status in ("completed", "failed", "cancelled", "blocked", "discarded"):
//	    return {"error": "job already finished: …"}
//	await redis.set(kill_key(job_id), "1", ex=JOB_KILL_TTL)
//
// **存在性查询失败不等于「未知作业」**：`ProbeFailed` 单独一条路径，
// 报 `kill failed`。这一点由 `tools.ResolveJobKill` 实现，注释里写了理由
// ——把不确定性伪装成确定性是最坏的选择。
//
// **写 kill 标志失败不假装成功**：`KillFlagWritten` 保持 false，
// 让 `ResolveJobKill` 报错而不是返回 cancelled。
func requestJobKill(
	ctx context.Context, redis db.RedisClient, jobID string,
) tools.JobKillOutcome {
	if redis == nil {
		return tools.JobKillOutcome{JobID: jobID, Error: "kill failed: redis unavailable"}
	}

	snapshot := tools.JobKillSnapshot{JobID: jobID}

	// **1. 元数据存在性**
	metaCount, err := redis.Exists(ctx, tools.JobMetaKey(jobID)).Result()
	if err != nil {
		snapshot.ProbeFailed = true
		snapshot.ProbeError = err.Error()
		return tools.ResolveJobKill(snapshot)
	}
	snapshot.RedisMetaExists = metaCount > 0

	// **2. 结果存在性**
	resultCount, err := redis.Exists(ctx, tools.JobResultKey(jobID)).Result()
	if err != nil {
		snapshot.ProbeFailed = true
		snapshot.ProbeError = err.Error()
		return tools.ResolveJobKill(snapshot)
	}
	snapshot.RedisResultExists = resultCount > 0

	// **3. 元信息里的状态**
	if meta, metaErr := redis.HGetAll(ctx, tools.JobMetaKey(jobID)).Result(); metaErr == nil {
		snapshot.RedisMetaStatus = meta["status"]
	}

	// **4. 先问前四道，再写标志**
	//
	// `ResolveJobKill` 是纯判定函数，第 5 道检查 `KillFlagWritten`——它期望
	// 调用方**已经写好标志**。所以这里判两次：
	//
	//	投影判定（把 KillFlagWritten 假装成 true）→ 只问前四道
	//	写标志
	//	最终判定（真实快照）→ 得到结果
	//
	// **为什么不能只判一次**：先写标志再判定的话，前四道不过时也写了
	// 一个不该存在的 kill 标志；先判定再写的话，第 5 道会报
	// 「could not publish the kill flag」，因为那时标志确实还没写。
	projected := snapshot
	projected.KillFlagWritten = true
	if outcome := tools.ResolveJobKill(projected); outcome.Error != "" {
		// **前四道没过：未知作业 / 已完成 / 查询失败**
		return outcome
	}

	// **`JobKillTTL` 是秒数常量**（int），要转成 Duration
	if err := redis.Set(ctx, tools.JobKillKey(jobID), "1",
		time.Duration(tools.JobKillTTL)*time.Second).Err(); err != nil {
		return tools.JobKillOutcome{
			JobID: jobID,
			Error: "kill failed: " + err.Error(),
		}
	}
	snapshot.KillFlagWritten = true

	return tools.ResolveJobKill(snapshot)
}

// loadJobSessionID 查一条作业属于哪个会话。
//
// 对应 Python `job_session_id` 的 Redis 分支：
//
//	return _decode(await redis.hget(meta_key(job_id), "session_id"))
//
// 空串表示「不知道」，不是「默认会话」——这个区别由
// `tools.ResolveJobSessionID` 保留。
func loadJobSessionID(ctx context.Context, redis db.RedisClient, jobID string) string {
	if redis == nil {
		return ""
	}
	meta, err := redis.HGetAll(ctx, tools.JobMetaKey(jobID)).Result()
	if err != nil {
		return ""
	}
	return tools.ResolveJobSessionID("", meta["session_id"], true)
}
