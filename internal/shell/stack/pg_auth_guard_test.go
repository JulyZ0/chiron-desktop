package stack

import (
	"errors"
	"net"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// 这条判定决定了错误提示会不会把人引向"删掉本地数据目录"。
//
// 只有服务端明确拒绝认证（SQLSTATE 28xxx）才算口令不对；连接层面的失败
// 一律不算——否则 PG 启动慢一点就会提示用户删库。
func TestIsPGAuthFailure(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"invalid_password 28P01", &pgconn.PgError{Code: "28P01", Message: "password authentication failed"}, true},
		{"invalid_authorization 28000", &pgconn.PgError{Code: "28000"}, true},
		{"包装后仍是认证失败", error(&pgconn.PgError{Code: "28P01"}), true},
		{"对象不存在 42P01", &pgconn.PgError{Code: "42P01"}, false},
		{"连接被拒绝", &net.OpError{Op: "dial", Err: errors.New("connectex: No connection could be made")}, false},
		{"普通错误", errors.New("context deadline exceeded"), false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isPGAuthFailure(tc.err); got != tc.want {
				t.Fatalf("isPGAuthFailure(%v) = %v，期望 %v", tc.err, got, tc.want)
			}
		})
	}
}

// 认证失败的提示不能把"删数据目录"放在首选位置。
func TestPasswordLostMessageDoesNotLeadWithDataLoss(t *testing.T) {
	message := errPGPasswordLost.Error()
	if message == "" {
		t.Fatal("错误必须有可读内容")
	}
	// 必须先给无损的恢复路径。
	restoreIdx := indexOf(message, "恢复")
	deleteIdx := indexOf(message, "删除")
	if restoreIdx < 0 || deleteIdx < 0 {
		t.Fatalf("提示应同时给出恢复与重建两条路径：%q", message)
	}
	if restoreIdx > deleteIdx {
		t.Fatalf("恢复应排在删除之前，避免把用户引向丢数据：%q", message)
	}
	// 必须写明删除的后果。
	if indexOf(message, "会话") < 0 {
		t.Fatalf("删除的代价必须写出来：%q", message)
	}
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
