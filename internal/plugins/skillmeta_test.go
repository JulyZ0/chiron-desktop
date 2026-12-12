package plugins

import "testing"

func TestParseSkillMetadata(t *testing.T) {
	raw := []byte(`---
name: ponytail
description: >
  Lazy senior dev mode: the smallest change.
  Use on any coding task.
argument-hint: "[lite|full|ultra]"
license: MIT
---

# Ponytail
`)
	meta := ParseSkillMetadata(raw)
	if meta.Name != "ponytail" {
		t.Fatalf("name = %q", meta.Name)
	}
	want := "Lazy senior dev mode: the smallest change. Use on any coding task."
	if meta.Description != want {
		t.Fatalf("description = %q，期望 %q", meta.Description, want)
	}
}

func TestParseSkillMetadataSingleLineAndQuotes(t *testing.T) {
	raw := []byte("---\nname: \"review\"\ndescription: review code changes\n---\n")
	meta := ParseSkillMetadata(raw)
	if meta.Name != "review" {
		t.Fatalf("引号未剥：%q", meta.Name)
	}
	if meta.Description != "review code changes" {
		t.Fatalf("description = %q", meta.Description)
	}
}

func TestParseSkillMetadataWithoutFrontmatter(t *testing.T) {
	if meta := ParseSkillMetadata([]byte("# just a doc\n")); meta.Name != "" || meta.Description != "" {
		t.Fatalf("无 frontmatter 应返回零值：%+v", meta)
	}
}
