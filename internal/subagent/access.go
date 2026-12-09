package subagent

// RunAccessClause 是子代理运行的访问控制子句。
//
// 对应 access.py 的 RUN_ACCESS_CLAUSE。**三个条件缺一不可**：
//
//  1. 租户隔离
//  2. **本人或公开**（`user_id IS NULL` 让共享运行可见）
//  3. 根会话范围（只看本会话派发的）
//
// 参数编号从 $2 开始：所有引用它的查询都把 run_id 放在 $1。
// 改动这个子句时要同步检查各条 SQL 的参数顺序。
const RunAccessClause = `
   AND tenant_id = $2
   AND (user_id = $3 OR user_id IS NULL)
   AND root_session_id = $4
`

// RunAccessParamCount 是访问子句占用的参数个数（$2..$4）。
//
// 引用它的查询需要在 $1 之后额外提供三个参数。
const RunAccessParamCount = 3
