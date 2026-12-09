package subagent

import (
	"fmt"
	"strings"
)

// 子代理步骤存储的上限。对应 subagent/store.py:24-26。
const (
	// SubagentStepMaxChars 是单条步骤的字符上限（32KB）。
	//
	// 一个步骤可能包含一次完整工具调用的输出。超过 32KB
	// 的步骤会撑爆数据库行，也会让回放时无从阅读。
	SubagentStepMaxChars = 32 * 1024
	// SubagentStepFlushSize 是攒够多少条步骤就批量写库。
	//
	// 20：逐条写库会让一次运行产生几十次往返；攒太多
	// 会在进程崩溃时丢掉更多进度。
	SubagentStepFlushSize = 20
	// SubagentSummaryMaxChars 是运行摘要的字符上限。
	SubagentSummaryMaxChars = 4000
)

// TerminalRunStatuses 是终态集合。
//
// 对应 _TERMINAL_STATUSES。**`partial` 也在里面**：
// 部分完成是一个终态——不会再进展，但也不是干净的成功。
var TerminalRunStatuses = map[string]struct{}{
	"completed": {},
	"failed":    {},
	"cancelled": {},
	"lost":      {},
	"partial":   {},
}

// SubagentStatusLabel 归一状态标签用于指标分组。
//
// 对应 _status_label。**非终态一律归为 `other`**：
//
// 指标基数必须受控。如果 `running` / `queued` / 各种中间态
// 都各占一个标签，指标系统会被笛卡尔积淹没。
//
// 而「谁还在跑」这件事该看实时查询，不是看指标。
func SubagentStatusLabel(status string) string {
	value := strings.ToLower(strings.TrimSpace(status))
	if _, ok := TerminalRunStatuses[value]; ok {
		return value
	}
	return "other"
}

// ---------- SQL 常量 ----------

// SubagentStepInsertSQL 插入一条步骤。
//
// **`ON CONFLICT (run_id, seq) DO NOTHING`**：重放同一步骤时
// 不报错也不覆盖。这让「重试一次工具调用」不会产生重复步骤。
const SubagentStepInsertSQL = `
INSERT INTO subagent_run_steps
    (run_id, seq, kind, role, tool_name, tool_call_id, content, truncated, input_tokens, output_tokens)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (run_id, seq) DO NOTHING
`

// SubagentRunInsertSQL 插入一次运行。
//
// **同样 `DO NOTHING`**：重复创建同一 run id 是幂等操作，
// 不是错误。上层可能因为超时重发。
const SubagentRunInsertSQL = `
INSERT INTO subagent_runs
    (id, root_session_id, turn_id, parent_run_id, depth, tenant_id, user_id, agent_id, profile_name,
     task, status, read_only, write_paths, started_at, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::jsonb, now(), now())
ON CONFLICT (id) DO NOTHING
`

// SubagentRerunOfSQL 记录这次运行是哪个运行的重跑。
const SubagentRerunOfSQL = "UPDATE subagent_runs SET rerun_of = $2 WHERE id = $1"

// SubagentInheritedMessagesSQL 记录继承的消息。
const SubagentInheritedMessagesSQL = "UPDATE subagent_runs SET inherited_messages = $2 WHERE id = $1"

// SubagentResumedFromSQL 记录续跑来源与步骤位点。
const SubagentResumedFromSQL = "UPDATE subagent_runs SET resumed_from = $2, resume_at_step = $3 WHERE id = $1"

// SubagentLineageSQL 认领血缘根。
//
// **`AND root_run_id IS NULL` 是关键**：只认领一次。
// 没有这个条件的话，后到的请求会覆盖前面认定的根，
// 同一棵血缘树会在不同时刻算出不同的根。
const SubagentLineageSQL = "UPDATE subagent_runs SET root_run_id = $2 WHERE id = $1 AND root_run_id IS NULL"

// SubagentRootResolveSQL 解析一次运行的根。
//
// **四级 COALESCE**（优先级从高到低）：
//
//	resumed_root  → 续跑目标的根（最强的血缘依据）
//	resumed_row   → 续跑目标自身（它自己是根）
//	parent_root   → 父运行的根
//	parent_row    → 父运行自身
//	$1            → 新根（自己）
//
// `claim_source` 只在「续跑目标存在但它还没有根」时返回 $2，
// 表示这次调用应当去认领它。
const SubagentRootResolveSQL = `
WITH src AS (
    SELECT (SELECT root_run_id FROM subagent_runs WHERE id = $2) AS resumed_root,
           (SELECT id         FROM subagent_runs WHERE id = $2) AS resumed_row,
           (SELECT root_run_id FROM subagent_runs WHERE id = $3) AS parent_root,
           (SELECT id          FROM subagent_runs WHERE id = $3) AS parent_row
)
SELECT COALESCE(resumed_root, resumed_row, parent_root, parent_row, $1) AS root,
       CASE WHEN resumed_row IS NOT NULL AND resumed_root IS NULL
            THEN $2 ELSE NULL END AS claim_source
  FROM src
`

// SubagentLineageUsageSQL 统计一棵血缘树的用量。
//
// **必须带 tenant_id**：血缘树是跨会话的，只按根过滤会
// 把别的租户的用量算进来。
const SubagentLineageUsageSQL = `
SELECT COALESCE(sum(input_tokens + output_tokens), 0)::bigint AS tokens,
       count(*)::int                                           AS runs
  FROM subagent_runs
 WHERE root_run_id = $1 AND tenant_id = $2
`

// SubagentSessionUsageSQL 统计一个会话的用量。
//
// 走 `turns` 表而不是 `subagent_runs`：会话用量包含主代理的
// 消耗，不只是子代理的。
const SubagentSessionUsageSQL = `
SELECT COALESCE(sum(t.input_tokens + t.output_tokens), 0)::bigint AS tokens,
       count(*)::int                                              AS runs
  FROM turns t
  JOIN users u ON u.id = t.user_id
 WHERE t.session_id = $1 AND u.tenant_id = $2
`

// SubagentLifecycleSQL 更新生命周期字段。
//
// **`COALESCE($n, column)` 让每个字段可选**：传 NULL 表示
// 「不改这一项」。这比生成动态 SQL 简单得多，也避免了
// 拼接注入面。
const SubagentLifecycleSQL = `
UPDATE subagent_runs
   SET retryable = COALESCE($2, retryable),
       output_bytes = COALESCE($3, output_bytes),
       validator_mode = COALESCE($4, validator_mode),
       validator_outcome = COALESCE($5, validator_outcome),
       validator_attempt = COALESCE($6, validator_attempt),
       error_code = COALESCE($7, error_code)
 WHERE id = $1
`

// SubagentReapStaleSQL 回收僵死的运行。
//
// **`last_seen` 的三级回退**：
//
//	max(步骤.created_at) → started_at → created_at
//
// 只看 `started_at` 会把「跑了很久但一直在产出步骤」的正常
// 运行误判为僵死。用最后一条步骤的时间才是真正的「最后活动」。
//
// `steps` 用 `CASE WHEN ... > COALESCE(r.steps,0)`：**只增不减**。
// 回收时看到的步骤数是下界，不能因为读到的比记录少就改小。
const SubagentReapStaleSQL = `
WITH last_seen AS (
    SELECT r.id,
           COALESCE(
               (SELECT max(s.created_at) FROM subagent_run_steps s WHERE s.run_id = r.id),
               r.started_at,
               r.created_at
           ) AS seen_at
      FROM subagent_runs r
     WHERE r.status = 'running'
),
doomed AS (
    SELECT ls.id,
           (SELECT COALESCE(SUM(s.input_tokens), 0)
              FROM subagent_run_steps s WHERE s.run_id = ls.id)::bigint  AS in_tokens,
           (SELECT COALESCE(SUM(s.output_tokens), 0)
              FROM subagent_run_steps s WHERE s.run_id = ls.id)::bigint  AS out_tokens,
           (SELECT COUNT(*) FROM subagent_run_steps s WHERE s.run_id = ls.id)::int AS step_rows
      FROM last_seen ls
     WHERE ls.seen_at < now() - make_interval(hours => $1::int)
)
UPDATE subagent_runs r
   SET status = 'lost', finished_at = now(),
       error = 'unreaped: 进程未收尾，已按超时标记',
       input_tokens = d.in_tokens,
       output_tokens = d.out_tokens,
       steps = CASE WHEN d.step_rows > COALESCE(r.steps, 0) THEN d.step_rows ELSE r.steps END
  FROM doomed d
 WHERE r.id = d.id
`

// SubagentBackfillLostUsageSQL 回填丢失运行的用量。
//
// **只补全零的**：`in + out = 0` 才处理，且要求补出来的
// 总量大于 0。已经在跑的过程中记过用量的运行不会被覆盖。
const SubagentBackfillLostUsageSQL = `
WITH zeroed AS (
    SELECT r.id
      FROM subagent_runs r
     WHERE r.status = 'lost'
       AND COALESCE(r.input_tokens, 0) + COALESCE(r.output_tokens, 0) = 0
),
filled AS (
    SELECT z.id,
           (SELECT COALESCE(SUM(s.input_tokens), 0)
              FROM subagent_run_steps s WHERE s.run_id = z.id)::bigint  AS in_tokens,
           (SELECT COALESCE(SUM(s.output_tokens), 0)
              FROM subagent_run_steps s WHERE s.run_id = z.id)::bigint  AS out_tokens,
           (SELECT COUNT(*) FROM subagent_run_steps s WHERE s.run_id = z.id)::int AS step_rows
      FROM zeroed z
)
UPDATE subagent_runs r
   SET input_tokens = f.in_tokens,
       output_tokens = f.out_tokens,
       steps = CASE WHEN f.step_rows > COALESCE(r.steps, 0) THEN f.step_rows ELSE r.steps END
  FROM filled f
 WHERE r.id = f.id
   AND f.in_tokens + f.out_tokens > 0
`

// SubagentRunFinishSQL 结束一次运行。
const SubagentRunFinishSQL = `
UPDATE subagent_runs
   SET status = $2, summary = $3, summary_format = $4, artifacts = $5::jsonb,
       input_tokens = $6, output_tokens = $7, steps = $8, cost_cents = $9,
       redacted_count = $10, error = $11, finished_at = now()
 WHERE id = $1
`

// ParseUpdateCount 从数据库返回的更新计数里取数字。
//
// 对应 _update_count。**取最后一个空白分隔 token**：
// 驱动可能返回 `"UPDATE 5"` 或 `"UPDATE 0"` 等形态。
//
// 解析失败返回 0 而不是报错：这个数字用于日志与断言，
// 拿不到不该让业务失败。
func ParseUpdateCount(result any) int {
	if result == nil {
		return 0
	}
	text := strings.TrimSpace(fmt.Sprint(result))
	if text == "" {
		return 0
	}
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return 0
	}
	last := fields[len(fields)-1]
	value := 0
	for _, char := range last {
		if char < '0' || char > '9' {
			return 0
		}
		value = value*10 + int(char-'0')
	}
	return value
}

// DescribeSubagentStoreLimits 返回存储限制的一行描述。
func DescribeSubagentStoreLimits() string {
	return fmt.Sprintf("subagent store: step<=%d chars, flush every %d, summary<=%d chars",
		SubagentStepMaxChars, SubagentStepFlushSize, SubagentSummaryMaxChars)
}
