package agent

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// 任务板的常量。对应 taskboard.py:11-16。
const (
	// BoardKeyPrefix 是任务板的键前缀。
	BoardKeyPrefix = "taskboard"
	// BoardTTLSeconds 是任务板的存活时间（1 天）。
	BoardTTLSeconds = 24 * 3600
	// FallbackContextKey 是工具上下文里的兜底键。
	FallbackContextKey = "todos"
	// MaxLocalBoards 是进程内缓存的板子数量上限。
	MaxLocalBoards = 256
	// maxSessionDepth 是会话血缘的解析深度上限。
	//
	// 8 层：子代理套子代理的深度实际不会超过 2-3 层，
	// 设上限是为了防止异常的会话 ID（比如手工构造的）导致死循环。
	maxSessionDepth = 8
)

// RootSessionID 解析出根会话 ID。
//
// 对应 _root_session_id。`sub:parent:run` 形式的会话会逐层
// 剥到最外层的根——任务板挂在根会话上，所有子代理共享同一块板。
func RootSessionID(sessionID string) string {
	current := sessionID

	for i := 0; i < maxSessionDepth; i++ {
		if !strings.HasPrefix(current, SubagentSessionPrefix) {
			break
		}
		rest := current[len(SubagentSessionPrefix):]
		index := strings.LastIndex(rest, ":")
		if index <= 0 {
			break
		}
		parent := rest[:index]
		if parent == "" {
			break
		}
		current = parent
	}
	return current
}

// BoardKey 返回任务板的键。
//
// 对应 board_key。**挂在根会话上**：多个子代理看到的是同一块板。
func BoardKey(prefix, tenantID, sessionID string) string {
	root := RootSessionID(sessionID)
	if tenantID == "" {
		tenantID = "default"
	}
	return prefix + BoardKeyPrefix + ":" + tenantID + ":" + root
}

// TodoIDNumber 提取 tN 形式的 ID 编号。
//
// 对应 _id_number。不合法返回 0。
//
// **负值也归 0**：源实现用 Python 的 int()，`t-1` 会得到 -1。
// 但负数编号无意义——它会让 NextFreeID 算出 t0。
func TodoIDNumber(value any) int {
	text := strings.TrimSpace(fmt.Sprint(value))
	if len(text) < 2 || text[0] != 't' {
		return 0
	}
	parsed, err := strconv.Atoi(text[1:])
	if err != nil || parsed < 0 {
		return 0
	}
	return parsed
}

// NextFreeID 找一个未占用的 tN ID。
//
// 对应 _next_free_id。从当前最大编号 +1 开始找。
func NextFreeID(taken map[string]struct{}) string {
	highest := 0
	for id := range taken {
		if number := TodoIDNumber(id); number > highest {
			highest = number
		}
	}

	candidate := highest + 1
	for {
		id := fmt.Sprintf("t%d", candidate)
		if _, exists := taken[id]; !exists {
			return id
		}
		candidate++
	}
}

// MergeTodos 把待办合并到已有板子上。
//
// 对应 _merge。**子代理专用**：子代理只加自己的待办，
// 不该重排别人的编号（那会让并发的其他子代理的依赖失效）。
//
// 三条规则：
//  1. 已存在的 ID → 合并字段（新值覆盖旧值，ID 不变）
//  2. 新 ID → 追加到末尾
//  3. **ID 冲突时重新分配**（两个子代理可能都用了 t3）
func MergeTodos(existing, incoming []map[string]any) []map[string]any {
	byID := make(map[string]map[string]any, len(existing))
	order := make([]string, 0, len(existing)+len(incoming))

	for _, item := range existing {
		id := strings.TrimSpace(fmt.Sprint(item["id"]))
		copied := copyDict(item)
		byID[id] = copied
		order = append(order, id)
	}

	// 第一遍：合并已存在的、记录新出现的
	for _, entry := range incoming {
		id := strings.TrimSpace(fmt.Sprint(entry["id"]))
		if id == "" || id == "<nil>" {
			continue
		}
		if merged, exists := byID[id]; exists {
			for key, value := range entry {
				if key == "id" {
					continue
				}
				merged[key] = value
			}
			continue
		}
		order = append(order, id)
	}

	result := make([]map[string]any, 0, len(order))
	seen := make(map[string]struct{}, len(order))

	for _, id := range order {
		item, exists := byID[id]
		if !exists {
			// 这个 ID 只在 incoming 里（第二遍处理）
			continue
		}
		// ID 冲突时重新分配
		if _, conflict := seen[id]; conflict {
			id = NextFreeID(seen)
			item = copyDict(item)
		}
		item["id"] = id
		seen[id] = struct{}{}
		result = append(result, item)
	}

	// 第二遍：追加 incoming 里没被合并的
	for _, entry := range incoming {
		id := strings.TrimSpace(fmt.Sprint(entry["id"]))
		if id == "<nil>" {
			id = ""
		}
		if id != "" {
			if _, exists := seen[id]; exists {
				continue
			}
		}
		if id == "" {
			id = NextFreeID(seen)
		}
		item := copyDict(entry)
		item["id"] = id
		seen[id] = struct{}{}
		result = append(result, item)
	}

	return result
}

// copyDict 浅拷贝一个 map。
func copyDict(source map[string]any) map[string]any {
	out := make(map[string]any, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

// RenumberTodos 把待办重新编号为 t1、t2、……
//
// 对应 _renumber。**主代理专用**：主代理重排全书，
// 子代理的 merge 不会打乱编号。
//
// **必须同步重映射 depends_on**：否则重新编号后所有依赖
// 都指向失效的 ID，计划的有序性彻底失效。
func RenumberTodos(todos []map[string]any) []map[string]any {
	mapping := make(map[string]string, len(todos))
	out := make([]map[string]any, 0, len(todos))

	for index, item := range todos {
		copied := copyDict(item)

		oldID := strings.TrimSpace(fmt.Sprint(copied["id"]))
		if oldID == "<nil>" {
			oldID = ""
		}
		newID := fmt.Sprintf("t%d", index+1)
		if oldID != "" {
			mapping[oldID] = newID
		}
		copied["id"] = newID
		out = append(out, copied)
	}

	return RemapDependsOn(out, mapping)
}

// RemapDependsOn 按映射重写依赖列表。
//
// 对应 _remap_depends_on。**映射不到的目标被丢弃**：
// 保留一个指向不存在步骤的依赖，会让这个步骤永远无法开始。
func RemapDependsOn(todos []map[string]any, mapping map[string]string) []map[string]any {
	if len(mapping) == 0 {
		return todos
	}

	out := make([]map[string]any, 0, len(todos))
	for _, item := range todos {
		copied := copyDict(item)

		rawDeps, exists := copied["depends_on"]
		if !exists {
			out = append(out, copied)
			continue
		}

		deps, ok := rawDeps.([]any)
		if !ok {
			if list, ok := rawDeps.([]string); ok {
				deps = make([]any, len(list))
				for i, value := range list {
					deps[i] = value
				}
			} else {
				out = append(out, copied)
				continue
			}
		}

		rewritten := make([]string, 0, len(deps))
		seen := make(map[string]struct{}, len(deps))
		for _, dep := range deps {
			key := strings.TrimSpace(fmt.Sprint(dep))
			if key == "<nil>" {
				continue
			}
			target, ok := mapping[key]
			if !ok {
				continue
			}
			if _, exists := seen[target]; exists {
				continue
			}
			seen[target] = struct{}{}
			rewritten = append(rewritten, target)
		}
		copied["depends_on"] = rewritten
		out = append(out, copied)
	}
	return out
}

// SummarizeTodos 统计三种状态的待办数。
//
// 对应 summarize。未知状态不计入任何一类——
// 那种数据本身就是错的，算进去只会让数字更混乱。
func SummarizeTodos(todos []map[string]any) map[string]int {
	counts := map[string]int{
		StepPending:    0,
		StepInProgress: 0,
		StepCompleted:  0,
	}

	for _, item := range todos {
		status := fmt.Sprint(item["status"])
		if status == "<nil>" || status == "" {
			status = StepPending
		}
		if _, known := counts[status]; known {
			counts[status]++
		}
	}
	return counts
}

// TodoBoard 是一块任务板。
type TodoBoard struct {
	Todos    []map[string]any
	Revision int
	Owner    string
	Conflict bool
}

// Dict 转成对外字典。
func (b TodoBoard) Dict() map[string]any {
	todos := b.Todos
	if todos == nil {
		todos = []map[string]any{}
	}
	return map[string]any{
		"todos":    todos,
		"revision": b.Revision,
		"owner":    b.Owner,
		"conflict": b.Conflict,
	}
}

// ConflictBoard 构造一个版本冲突的结果。
//
// 对应 write 里 `expected_revision != current_revision` 的分支。
// **返回当前的板子而不是拒绝**：调用方拿到最新内容才能决定
// 要不要重试，空手而归只能干瞪眼。
func ConflictBoard(current TodoBoard, expectedRevision int) TodoBoard {
	return TodoBoard{
		Todos:    current.Todos,
		Revision: current.Revision,
		Owner:    current.Owner,
		Conflict: true,
	}
}

// LocalBoardCache 是进程内的板子缓存。
//
// 对应 _LOCAL_BOARDS。Redis 不可用时任务板仍然能用，
// 只是不跨副本共享。
type LocalBoardCache struct {
	mu     sync.Mutex
	boards map[string]map[string]any
	order  []string
	max    int
}

// NewLocalBoardCache 返回一个缓存。
func NewLocalBoardCache(max int) *LocalBoardCache {
	if max <= 0 {
		max = MaxLocalBoards
	}
	return &LocalBoardCache{
		boards: map[string]map[string]any{},
		max:    max,
	}
}

// Remember 写入一条缓存（LRU）。
func (c *LocalBoardCache) Remember(key string, payload map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.boards[key]; exists {
		c.removeFromOrder(key)
	}
	c.boards[key] = payload
	c.order = append(c.order, key)

	for len(c.order) > c.max {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.boards, oldest)
	}
}

// Get 读一条缓存。
func (c *LocalBoardCache) Get(key string) (map[string]any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	value, exists := c.boards[key]
	return value, exists
}

// Clear 清空缓存。
func (c *LocalBoardCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.boards = map[string]map[string]any{}
	c.order = nil
}

// Size 返回当前缓存条数。
func (c *LocalBoardCache) Size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.boards)
}

func (c *LocalBoardCache) removeFromOrder(key string) {
	for i, existing := range c.order {
		if existing == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			return
		}
	}
}

// LuaCasWrite 是带版本检查的原子写入脚本。
//
// 对应 _CAS_WRITE_LUA。**版本检查必须在服务端做**：
// 客户端读版本、判断、再写，中间有窗口，两个写入方都会成功。
//
// 参数：KEYS[1]=板子键
//
//	ARGV[1]=期望版本，ARGV[2]=新内容，ARGV[3]=TTL
//
// 返回 {是否写入, 实际版本}。
const LuaCasWrite = `
local current = redis.call('GET', KEYS[1])
local current_revision = 0
if current then
    local ok, parsed = pcall(cjson.decode, current)
    if ok and type(parsed) == 'table' then
        current_revision = tonumber(parsed['revision']) or 0
    end
end
if tonumber(ARGV[1]) ~= current_revision then
    return {0, current_revision}
end
redis.call('SET', KEYS[1], ARGV[2], 'EX', ARGV[3])
return {1, current_revision + 1}
`

// CallerIdentity 返回调用方的身份与深度。
type CallerIdentity struct {
	Owner string
	Depth int
}

// ResolveCallerIdentity 从工具上下文推出调用方身份。
//
// 对应 _caller_identity。**主代理与子代理的写入语义不同**：
// 深度 0 是主代理（重排全书），深度 >0 是子代理（只合并自己的）。
func ResolveCallerIdentity(runID string, depth int) CallerIdentity {
	owner := runID
	if owner == "" {
		if depth == 0 {
			owner = "main"
		} else {
			owner = "subagent"
		}
	}
	return CallerIdentity{Owner: owner, Depth: depth}
}

// IsSubagent 判断是否是子代理。
func (c CallerIdentity) IsSubagent() bool {
	return c.Depth > 0
}

// SortedTodoIDs 返回排序后的待办 ID。
//
// 便于测试与日志输出的确定性。
func SortedTodoIDs(todos []map[string]any) []string {
	ids := make([]string, 0, len(todos))
	for _, item := range todos {
		id := strings.TrimSpace(fmt.Sprint(item["id"]))
		if id != "" && id != "<nil>" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}
