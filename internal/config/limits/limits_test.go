package limits

import "testing"

func TestDefaultsMatchPreviousValues(t *testing.T) {
	value := Default()
	cases := map[string]struct{ got, want int }{
		"MaxContextTokens":           {value.MaxContextTokens, 8192},
		"OutputReserveMinTokens":     {value.OutputReserveMinTokens, 1024},
		"MaxMessages":                {value.MaxMessages, 200},
		"ToolResultMaxChars":         {value.ToolResultMaxChars, 16000},
		"ResultDefaultBudgetChars":   {value.ResultDefaultBudgetChars, 3000},
		"JudgeMaxTokens":             {value.JudgeMaxTokens, 1200},
		"BoundedMaxTokens":           {value.BoundedMaxTokens, 800},
		"CheckpointMaxRetentionDays": {value.CheckpointMaxRetentionDays, 3650},
		"CheckpointGcPlannedMax":     {value.CheckpointGcPlannedMax, 200},
		"IngestUntrackedMax":         {value.IngestUntrackedMax, 5000},
	}
	for name, item := range cases {
		if item.got != item.want {
			t.Fatalf("%s = %d，期望 %d（默认值必须与治理前一致）", name, item.got, item.want)
		}
	}
	if value.CheckpointMinUnreferencedAgeSeconds != 3600 {
		t.Fatalf("CheckpointMinUnreferencedAgeSeconds = %v", value.CheckpointMinUnreferencedAgeSeconds)
	}
}

func TestEnvOverrides(t *testing.T) {
	env := func(key string) string {
		switch key {
		case EnvMaxContextTokens:
			return "16384"
		case EnvMaxMessages:
			return "50"
		}
		return ""
	}
	value := Load(env)
	if value.MaxContextTokens != 16384 {
		t.Fatalf("MaxContextTokens = %d", value.MaxContextTokens)
	}
	if value.MaxMessages != 50 {
		t.Fatalf("MaxMessages = %d", value.MaxMessages)
	}
	// 未设置的项保持默认。
	if value.ToolResultMaxChars != Default().ToolResultMaxChars {
		t.Fatalf("未设置的项被改动了：%d", value.ToolResultMaxChars)
	}
}

// 非法环境值必须被忽略，而不是把限额改成 0 让所有请求失败。
func TestInvalidEnvIgnored(t *testing.T) {
	env := func(string) string { return "0" }
	if got := Load(env).MaxContextTokens; got != Default().MaxContextTokens {
		t.Fatalf("非法值应当被忽略，实际 %d", got)
	}
}

func TestApplyFromTomlTables(t *testing.T) {
	value := Default()
	value.Apply(
		map[string]any{"max_context_tokens": int64(4096), "judge_max_tokens": int64(0)},
		map[string]any{"max_retention_days": int64(30), "min_unreferenced_age_seconds": 1800.0},
	)
	if value.MaxContextTokens != 4096 {
		t.Fatalf("MaxContextTokens = %d", value.MaxContextTokens)
	}
	// 0 视为非法，保留默认。
	if value.JudgeMaxTokens != Default().JudgeMaxTokens {
		t.Fatalf("JudgeMaxTokens = %d", value.JudgeMaxTokens)
	}
	if value.CheckpointMaxRetentionDays != 30 {
		t.Fatalf("CheckpointMaxRetentionDays = %d", value.CheckpointMaxRetentionDays)
	}
	if value.CheckpointMinUnreferencedAgeSeconds != 1800 {
		t.Fatalf("CheckpointMinUnreferencedAgeSeconds = %v", value.CheckpointMinUnreferencedAgeSeconds)
	}
}
