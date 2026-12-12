package api

import "testing"

func TestComputerToolLevels(t *testing.T) {
	cases := []struct {
		name string
		want ToolLevel
	}{
		{"computer_read", ToolLevelExternal},
		{"computer_act", ToolLevelWrite},
		{"write_file", ToolLevelWrite},
		{"delete_file", ToolLevelDelete},
	}
	for _, tc := range cases {
		if got := ToolLevelOf(tc.name, nil); got != tc.want {
			t.Fatalf("%s level = %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestComputerActRequiresSecondCheck(t *testing.T) {
	if !RequiresSecondCheckFor("computer_act", ToolLevelWrite) {
		t.Fatal("computer_act 必须二次确认")
	}
	if RequiresSecondCheckFor("write_file", ToolLevelWrite) {
		t.Fatal("普通写工具不应二次确认")
	}
	if !RequiresSecondCheckFor("computer_read", ToolLevelExternal) {
		t.Fatal("computer_read 是外部能力，必须二次确认")
	}
}
