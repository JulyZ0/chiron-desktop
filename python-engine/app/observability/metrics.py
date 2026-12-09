from __future__ import annotations

import os

import psutil
from prometheus_client import Counter, Gauge, Histogram, Info

HTTP_REQUESTS = Counter(
    "http_requests_total",
    "Total HTTP requests",
    ["method", "path", "status"],
)
HTTP_REQUEST_DURATION = Histogram(
    "http_request_duration_seconds",
    "HTTP request duration",
    ["method", "path"],
    buckets=[0.01, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0],
)

SUBAGENT_EVENTS_DROPPED = Counter(
    "subagent_events_dropped_total",
    "Sub-agent preview events dropped before reaching the client",
    ["kind"],
)

LLM_REQUESTS = Counter(
    "llm_requests_total",
    "Total LLM requests",
    ["provider", "model", "status"],
)
LLM_REQUEST_DURATION = Histogram(
    "llm_request_duration_seconds",
    "LLM request duration",
    ["provider", "model"],
    buckets=[0.1, 0.5, 1.0, 2.0, 5.0, 10.0, 30.0],
)
LLM_TOKENS = Counter(
    "llm_tokens_total",
    "Total LLM tokens consumed",
    ["provider", "model", "direction"],
)
LLM_CACHE_HITS = Counter(
    "llm_cache_hits_total",
    "LLM cache hits",
    ["level"],
)
LLM_CACHE_MISSES = Counter("llm_cache_misses_total", "LLM cache misses")
LLM_KEY_RETRY = Counter(
    "llm_key_retry_total",
    "LLM key rotation retries (outcome: retried/ok/skipped)",
    ["provider", "outcome"],
)
LLM_CIRCUIT_STATE = Gauge(
    "llm_circuit_breaker_state",
    "Circuit breaker state (0=closed, 1=half_open, 2=open)",
    ["provider", "kind"],
)

TOKEN_BUDGET_USED = Gauge(
    "token_budget_used",
    "Token budget used this month",
    ["tenant_id"],
)
TOKEN_BUDGET_LIMIT = Gauge(
    "token_budget_limit",
    "Token budget monthly limit",
    ["tenant_id"],
)

MCP_POOL_CONNECTIONS = Gauge(
    "mcp_pool_connections", "MCP shared connections held by this engine instance"
)
MCP_POOL_USERS = Gauge(
    "mcp_pool_users", "Active users with MCP connections on this instance"
)
MCP_POOL_REJECTED = Counter(
    "mcp_pool_rejected_total",
    "MCP users/servers skipped because the instance connection budget was reached",
)

RATE_LIMIT_DEGRADED = Counter(
    "rate_limit_degraded_total",
    "Times tenant rate limiting fell back to the in-process limiter (Redis unavailable)",
)

WORKFLOW_ENQUEUE_PENDING = Counter(
    "workflow_enqueue_pending_total",
    "Workflow instances that could not be enqueued and were marked queued_pending",
)

QUEUE_DEPTH = Gauge(
    "queue_depth",
    "Task queue depth",
    ["stream"],
)
QUEUE_PROCESSING_DURATION = Histogram(
    "queue_processing_duration_seconds",
    "Task processing duration",
    ["task_type"],
    buckets=[0.1, 0.5, 1.0, 5.0, 10.0, 30.0, 60.0],
)
QUEUE_DLQ_TOTAL = Counter(
    "queue_dlq_total",
    "Total tasks moved to dead letter queue",
    ["task_type"],
)
QUEUE_RETRY_TOTAL = Counter(
    "queue_retry_total",
    "Total tasks re-queued for retry",
    ["task_type"],
)

QUEUE_RETENTION_DEGRADED = Counter(
    "queue_retention_degraded_total",
    "Queue appends that skipped trimming to protect un-ACKed (PEL) entries",
    ["stream"],
)

QUEUE_JOB_EVENT_FAILED = Counter(
    "queue_job_event_failed_total",
    "Session-level job lifecycle events that could not be delivered "
    "(bypass: the task itself is unaffected) —— 持续增长说明 Redis pub/sub 或 relay 这一段坏了",
    ["event"],
)

QUEUE_JOB_STALE = Counter(
    "queue_job_stale_total",
    "Queue jobs observed with a heartbeat older than N× the heartbeat interval "
    "(counted once per sweep observation)",
    ["task_type"],
)

SUBAGENT_RUN_STARTED = Counter(
    "subagent_run_started_total",
    "Subagent runs that entered 'running' (counted only when the DB row was written)",
)
SUBAGENT_RUN_TERMINAL = Counter(
    "subagent_run_terminal_total",
    "Subagent runs that reached a terminal state",
    ["status"],
)
SUBAGENT_RUN_UNFINALIZED = Gauge(
    "subagent_runs_unfinalized",
    "Runs this instance started but has not finalized (persistent growth means a "
    "finalize path is missing; 本项即 P1-3「状态转移的观测面」，定义见本文件上方同名小节)",
)
SUBAGENT_LINE_GATE = Counter(
    "subagent_line_gate_total",
    "Run-line budget gate trips (M15b): line_tokens = 累计到上限, line_paused = 被人按了暂停",
    ["axis"],
)
SESSION_LINE_GATE = Counter(
    "session_line_gate_total",
    "M26 会话线闸门（主 run 的回合累计）：outcome = off/shadow/ok/tripped/unknown，"
    "axis = line_tokens/line_paused（未越界时记 '-'）",
    ["outcome", "axis"],
)
SESSION_LINE_PAUSE = Counter(
    "session_line_pause_total",
    "M26 会话线到限的暂停与提额：与 subagent_line_pause_total 同四态，"
    "分开是为了两条线的 enforce 能分别切",
    ["outcome"],
)
MODEL_PRICE_SYNC = Counter(
    "model_price_sync_total",
    "M28 按模型价格的同步：outcome = agreed/single_source/disagreement/written/skipped_currency/"
    "fetch_failed/parse_failed/bad_payload/no_source/db_unavailable/write_failed/cycle_failed，"
    "source = 源名（无源的 outcome 记 '-'）",
    ["outcome", "source"],
)
SUBAGENT_LINE_PAUSE = Counter(
    "subagent_line_pause_total",
    "M15c 线暂停与提额：paused = 暂停并挂出待办, paused_no_ticket = 暂停了但待办没建成（用户看不见）, "
    "raised = 人提了额并解除暂停, raise_failed = 提额写库失败",
    ["outcome"],
)
SUBAGENT_LINE_SWEEP = Counter(
    "subagent_line_sweep_total",
    "M17 死实例预留清扫：scanned = 核对了持有者但没有人死, removed = 摘掉的预留条数, "
    "drained = 优雅退出时主动释放的条数, failed = 清扫本身失败（不阻断判定，预留仍会自然到期）",
    ["outcome"],
)
SUBAGENT_LINE_PROJECTION = Counter(
    "subagent_line_projection_total",
    "M18 在途预留的重述（shadow 默认只算不写）：off = 开关关掉, shadow = 算了没写, "
    "seeded = 这条 run 本来没有预留、这次写上, raised / lowered / flat = 相对上一条的方向, "
    "skipped = 没有样本（还没花钱）⇒ 一个字都不写, failed = 写 Redis 失败（沿用旧预留）",
    ["outcome"],
)
SUBAGENT_LINE_PROJECTION_TOKENS = Histogram(
    "subagent_line_projection_tokens",
    "M18 重述后那条预留的值（切换 SUBAGENT_LINE_PROJECTION=enforce 前要先看这一条的分布： "
    "它决定同一条线允许的并发在途量会不会被放大）",
    buckets=[1_000, 5_000, 20_000, 50_000, 100_000, 200_000, 500_000, 1_000_000, 2_000_000],
)
INTERACTION_CREATE_FAILED = Counter(
    "interaction_create_failed_total",
    "Pending-interaction tickets that could not be written —— 一次"
    "「本该等人、但人永远不会看到」的人工介入",
    ["reason"],
)
SUBAGENT_PERSIST_FAILED = Counter(
    "subagent_persist_failed_total",
    "Subagent state persistence failures (run state may be lost permanently)",
    ["component", "op"],
)

RUN_RECONCILE_TOTAL = Counter(
    "run_reconcile_total",
    "Zombie run reconciliation outcomes (per run handled)",
    ["outcome"],
)
RUN_RESUMED_TOTAL = Counter(
    "run_resumed_total",
    "Turns resumed from a run checkpoint (user retry)",
    ["window"],
)
RUN_RESUME_TURNS_SAVED = Counter(
    "run_resume_turns_saved_total",
    "Turns skipped because the run resumed from a checkpoint instead of re-running",
)

INSTANCE_ACTIVE_REQUESTS = Gauge(
    "instance_active_requests",
    "Active requests on this instance",
)
INSTANCE_UPTIME = Gauge(
    "instance_uptime_seconds",
    "Instance uptime in seconds",
)
ENGINE_INFO = Info("engine", "Python AI Engine info")

PROCESS_CPU_PERCENT = Gauge(
    "process_cpu_percent",
    "Current CPU usage percentage",
)
PROCESS_MEMORY_RSS = Gauge(
    "process_memory_rss_bytes",
    "Resident set size in bytes",
)
PROCESS_MEMORY_VMS = Gauge(
    "process_memory_vms_bytes",
    "Virtual memory size in bytes",
)
PROCESS_THREADS = Gauge(
    "process_threads",
    "Number of threads",
)


def record_process_metrics() -> None:
    try:
        process = psutil.Process(os.getpid())
        PROCESS_CPU_PERCENT.set(process.cpu_percent(interval=None))
        mem_info = process.memory_info()
        PROCESS_MEMORY_RSS.set(mem_info.rss)
        PROCESS_MEMORY_VMS.set(mem_info.vms)
        PROCESS_THREADS.set(process.num_threads())
    except Exception:
        pass


def get_active_requests() -> int:
    try:
        return int(INSTANCE_ACTIVE_REQUESTS._value.get())
    except Exception:
        return 0


def get_process_resources() -> tuple[float, float]:
    try:
        process = psutil.Process(os.getpid())
        cpu = float(process.cpu_percent(interval=None))
        rss_mb = process.memory_info().rss / (1024 * 1024)
        return cpu, rss_mb
    except Exception:
        return 0.0, 0.0
