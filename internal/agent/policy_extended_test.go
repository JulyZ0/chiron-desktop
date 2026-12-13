package agent

import "testing"

func TestExtendedToolLevels(t *testing.T) {
	cases := map[string]string{
		"ask_user":             LevelRead,
		"best_of_n":            LevelRead,
		"tool_search":          LevelRead,
		"outline_file":         LevelRead,
		"video_analyze":        LevelRead,
		"speech_to_text":       LevelRead,
		"requirement_validate": LevelRead,
		"text_to_speech":       LevelWrite,
		"prd_generate":         LevelWrite,
		"tech_design":          LevelWrite,
		"task_decompose":       LevelWrite,
		"use_capability":       LevelExternal,
		"execute_python":       LevelDelete,
		"run_code":             LevelDelete,
		"persistent_shell":     LevelDelete,
	}
	for name, want := range cases {
		if got := ToolLevel(name, map[string]any{}); got != want {
			t.Errorf("%s = %s，期望 %s", name, got, want)
		}
	}
}
