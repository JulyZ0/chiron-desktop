package stack

import (
	"errors"
	"strings"
	"testing"
)

func TestStackErrorCodeOf(t *testing.T) {
	base := errors.New("connection refused")
	err := stackError(CodePGConnectFailed, "ensure-database", base)

	if got := CodeOf(err); got != CodePGConnectFailed {
		t.Fatalf("CodeOf = %q，期望 %q", got, CodePGConnectFailed)
	}
	if !errors.Is(err, base) {
		t.Fatal("错误链应当保留底层错误")
	}
	if !strings.Contains(err.Error(), string(CodePGConnectFailed)) {
		t.Fatalf("错误文案应包含错误码：%q", err.Error())
	}
}

func TestStackErrorKeepsInnermostCode(t *testing.T) {
	inner := stackError(CodePGStartTimeout, "wait-tcp", errors.New("timeout"))
	outer := stackError(CodePGSpawnFailed, "start", inner)

	if got := CodeOf(outer); got != CodePGStartTimeout {
		t.Fatalf("应保留最内层 Code，实际 %q", got)
	}
}

func TestStackErrorNil(t *testing.T) {
	if err := stackError(CodePGSpawnFailed, "start", nil); err != nil {
		t.Fatalf("nil 错误不应被包装：%v", err)
	}
	if got := CodeOf(errors.New("plain")); got != "" {
		t.Fatalf("普通错误不应有 Code，实际 %q", got)
	}
}
