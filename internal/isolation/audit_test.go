package isolation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 时间戳格式必须与 Python 的 utc_timestamp 逐字一致：审计流水会被别的工具按这个格式解析。
func TestUTCTimestampMillisFormat(t *testing.T) {
	ts := UTCTimestampMillis()
	pattern := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)
	if !pattern.MatchString(ts) {
		t.Fatalf("时间戳格式不符：%q", ts)
	}
	if !strings.HasSuffix(ts, "Z") {
		t.Fatal("时间戳必须以 Z（UTC）结尾")
	}
}

func TestRecordLevelChangeWritesJSONL(t *testing.T) {
	dir := t.TempDir()
	previous := "low_il"
	record := LevelChangeRecord{
		Action:    "set",
		Requested: "low_il",
		Effective: "job",
		Previous:  &previous,
		Actor:     "settings-page",
		Reason:    "低完整性不可设",
	}
	if err := RecordLevelChange(dir, record); err != nil {
		t.Fatalf("写审计失败：%v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, AuditFileName))
	if err != nil {
		t.Fatalf("读审计文件失败：%v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("应写入一行，实际 %d 行", len(lines))
	}

	var parsed LevelChangeRecord
	if err := json.Unmarshal([]byte(lines[0]), &parsed); err != nil {
		t.Fatalf("审计记录不是合法 JSON：%v", err)
	}
	if parsed.Action != "set" || parsed.Effective != "job" {
		t.Fatalf("字段丢失：%+v", parsed)
	}
	if parsed.Previous == nil || *parsed.Previous != "low_il" {
		t.Fatalf("previous 应保留：%+v", parsed.Previous)
	}
	if parsed.TS == "" {
		t.Fatal("未给 TS 时应自动填时间戳")
	}
}

// 追加而不是覆盖：审计流水不能因为第二次写入就丢掉第一次。
func TestRecordLevelChangeAppends(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 3; i++ {
		if err := RecordLevelChange(dir, LevelChangeRecord{Action: "set", Requested: "job", Effective: "job"}); err != nil {
			t.Fatalf("第 %d 次写入失败：%v", i+1, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, AuditFileName))
	if err != nil {
		t.Fatalf("读审计文件失败：%v", err)
	}
	if got := len(strings.Split(strings.TrimSpace(string(raw)), "\n")); got != 3 {
		t.Fatalf("应累积 3 行，实际 %d", got)
	}
}

// previous 为 nil 时应序列化成 null 而不是省略——调用方靠这个键区分「首次设置」。
func TestRecordLevelChangeNilPrevious(t *testing.T) {
	dir := t.TempDir()
	if err := RecordLevelChange(dir, LevelChangeRecord{Action: "set", Requested: "job", Effective: "job"}); err != nil {
		t.Fatalf("写审计失败：%v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, AuditFileName))
	if !strings.Contains(string(raw), `"previous":null`) {
		t.Fatalf("previous 应序列化为 null，实际 %s", raw)
	}
}

func TestRecordLevelChangeCreatesDir(t *testing.T) {
	base := t.TempDir()
	nested := filepath.Join(base, "a", "b", "logs")
	if err := RecordLevelChange(nested, LevelChangeRecord{Action: "set"}); err != nil {
		t.Fatalf("应自动创建目录：%v", err)
	}
	if _, err := os.Stat(filepath.Join(nested, AuditFileName)); err != nil {
		t.Fatalf("审计文件不存在：%v", err)
	}
}

func TestRecordLevelChangeRejectsEmptyDir(t *testing.T) {
	if err := RecordLevelChange("", LevelChangeRecord{Action: "set"}); err == nil {
		t.Fatal("空目录必须报错")
	}
}
