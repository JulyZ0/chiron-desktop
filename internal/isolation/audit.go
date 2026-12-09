package isolation

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// LevelChangeRecord 是一条隔离档位变更的审计记录。
// 对应 __init__.py:394 的 record_level_change。
type LevelChangeRecord struct {
	TS        string  `json:"ts"`
	Action    string  `json:"action"`
	Requested string  `json:"requested"`
	Effective string  `json:"effective"`
	Previous  *string `json:"previous"`
	Actor     string  `json:"actor"`
	Reason    string  `json:"reason"`
}

// AuditFileName 是档位变更审计的文件名。对应源实现里的固定名字。
const AuditFileName = "isolation_audit.jsonl"

// RecordLevelChange 把一次档位变更追加到审计文件。
//
// 对应 __init__.py:394。时间格式与 app.audit_log.utc_timestamp 一致：
// `2006-01-02T15:04:05.000Z`（毫秒精度，UTC）。
//
// 写失败只返回错误、不 panic：审计不可用不该阻断档位变更本身（源实现也是
// catch 之后只记 warning）。但调用方应当把错误报上去——审计断了是安全事件。
func RecordLevelChange(logDir string, record LevelChangeRecord) error {
	if logDir == "" {
		return fmt.Errorf("isolation: 审计目录为空")
	}
	if record.TS == "" {
		record.TS = UTCTimestampMillis()
	}

	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return fmt.Errorf("isolation: 创建审计目录 %s: %w", logDir, err)
	}

	encoded, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("isolation: 序列化审计记录: %w", err)
	}

	path := filepath.Join(logDir, AuditFileName)
	handle, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("isolation: 打开审计文件 %s: %w", path, err)
	}
	defer func() { _ = handle.Close() }()

	if _, err := handle.Write(append(encoded, '\n')); err != nil {
		return fmt.Errorf("isolation: 写审计记录: %w", err)
	}
	return nil
}

// UTCTimestampMillis 是审计时间戳格式，与 Python 的 utc_timestamp 逐字一致。
//
// 源实现用 `strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + "Z"`——截断到毫秒。
// 用固定 3 位小数而不是 RFC3339Nano：审计流水会被别的工具按这个格式解析。
func UTCTimestampMillis() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
}
