package stack

import "errors"

// Code 是本地栈失败的可编程原因。
//
// 调用方（壳、前端、启动日志）按 Code 分支，不要解析 message 文案：
// 同一个 Code 的文案会随排查经验变化，但语义必须稳定。
type Code string

const (
	// CodeMissingBinaries 表示随包 PG/Redis 可执行文件缺失。
	CodeMissingBinaries Code = "missing_binaries"
	// CodeDataDirUnavailable 表示数据目录无法创建。
	CodeDataDirUnavailable Code = "data_dir_unavailable"
	// CodeInitDBFailed 表示首次初始化 PostgreSQL 数据目录失败。
	CodeInitDBFailed Code = "initdb_failed"
	// CodePortUnavailable 表示分配本地端口失败。
	CodePortUnavailable Code = "port_unavailable"
	// CodePGSpawnFailed 表示 postgres 进程拉不起来。
	CodePGSpawnFailed Code = "postgres_spawn_failed"
	// CodePGStartTimeout 表示端口已开但 PostgreSQL 未在时限内就绪。
	CodePGStartTimeout Code = "postgres_start_timeout"
	// CodePGConnectFailed 表示维护库连接/建库失败。
	CodePGConnectFailed Code = "postgres_connect_failed"
	// CodeMigrationFailed 表示建库后的迁移执行失败。
	CodeMigrationFailed Code = "migration_failed"
	// CodeRedisConfigFailed 表示写 redis.conf 失败。
	CodeRedisConfigFailed Code = "redis_config_failed"
	// CodeRedisSpawnFailed 表示 redis-server 进程拉不起来。
	CodeRedisSpawnFailed Code = "redis_spawn_failed"
	// CodeRedisStartTimeout 表示 Redis 未在时限内应答 PING。
	CodeRedisStartTimeout Code = "redis_start_timeout"
	// CodeBinaryContractMismatch 表示随包二进制与 lock 记录不符（被替换或版本错）。
	CodeBinaryContractMismatch Code = "binary_contract_mismatch"
)

// Error 携带可编程原因，并保留底层错误链。
type Error struct {
	Code Code
	Op   string
	Err  error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return string(e.Code)
	}
	if e.Op == "" {
		return string(e.Code) + ": " + e.Err.Error()
	}
	return string(e.Code) + ": " + e.Op + ": " + e.Err.Error()
}

// Unwrap 让 errors.Is/As 能穿透到原始错误。
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// stackError 给错误打上 Code。
//
// 已经带 Code 的不重复包装：最贴近失败点的分类最具体，
// 外层的「启动失败」不应该覆盖它。
func stackError(code Code, op string, err error) error {
	if err == nil {
		return nil
	}
	var coded *Error
	if errors.As(err, &coded) {
		return err
	}
	return &Error{Code: code, Op: op, Err: err}
}

// CodeOf 提取错误码；非本地栈错误返回空串。
func CodeOf(err error) Code {
	var coded *Error
	if errors.As(err, &coded) {
		return coded.Code
	}
	return ""
}
