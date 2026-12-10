package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"syscall"
	"testing"
)

// 依赖不可用不该报成"服务器故障"。这组测试钉住映射关系。

func TestProxyFailureStatusMapsUnreachable(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"连接被拒（url.Error 包裹）", &url.Error{
			Op: "Get", URL: "http://localhost:8000/v1/capabilities",
			Err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED},
		}},
		{"直接连接被拒", syscall.ECONNREFUSED},
		{"超时", context.DeadlineExceeded},
		{"意外 EOF", io.ErrUnexpectedEOF},
		{"net.Error 超时", timeoutErr{}},
	}
	for _, tc := range cases {
		status, code := proxyFailureStatus(tc.err)
		if status != 503 || code != "engine_unreachable" {
			t.Fatalf("%s：应当 503 engine_unreachable，实际 %d %s", tc.name, status, code)
		}
	}
}

func TestProxyFailureStatusKeepsInternalForOthers(t *testing.T) {
	status, code := proxyFailureStatus(fmt.Errorf("json: cannot unmarshal"))
	if status != 500 || code != "internal_error" {
		t.Fatalf("协议层错误应当仍是 500 internal_error：%d %s", status, code)
	}
	status, code = proxyFailureStatus(nil)
	if status != 500 || code != "internal_error" {
		t.Fatalf("nil 不该被当成依赖不可用：%d %s", status, code)
	}
}

// timeoutErr 是一个只实现 Timeout() 的 net.Error。
type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

var _ net.Error = timeoutErr{}
var _ = errors.Is
