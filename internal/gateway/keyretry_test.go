package gateway

import (
	"errors"
	"fmt"
	"testing"
)

func TestRetryConstants(t *testing.T) {
	if DefaultKeyRetryMax != 1 {
		t.Fatalf("DefaultKeyRetryMax 应为 1，实际 %d", DefaultKeyRetryMax)
	}
	// 401/403/429 必须是 key 级
	for _, status := range []int{401, 403, 429} {
		if _, ok := KeyScopedStatus[status]; !ok {
			t.Errorf("%d 应属于 key 级失败", status)
		}
	}
	// 408/409 可重试但不是 key 级——换 key 重发同一个请求不会变好
	for _, status := range []int{408, 409} {
		if _, ok := KeyScopedStatus[status]; ok {
			t.Errorf("%d 不该属于 key 级失败", status)
		}
		if _, ok := RetryableStatus[status]; !ok {
			t.Errorf("%d 应属于可重试", status)
		}
	}
}

func TestIsRetryableKeyError(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{wrapErr(401, "", ""), true},
		{wrapErr(403, "", ""), true},
		{wrapErr(408, "", ""), true},
		{wrapErr(409, "", ""), true},
		{wrapErr(429, "", ""), true},
		{wrapErr(500, "", ""), true},
		{wrapErr(503, "", ""), true},
		{wrapErr(502, "", ""), true},
		{wrapErr(400, "", ""), false},
		{wrapErr(404, "", ""), false},
		// 配额耗尽不重试：账户级问题
		{wrapErr(402, "", ""), false},
		{errors.New("insufficient_quota"), false},
		// 传输层错误靠类型名/消息识别
		{errors.New("connection timeout"), true},
		{fmt.Errorf("dial: %w", errors.New("connection refused")), true},
		{errors.New("something unrelated"), false},
	}
	for _, c := range cases {
		if got := IsRetryableKeyError(c.err); got != c.want {
			t.Errorf("IsRetryableKeyError(%v) = %v，期望 %v", c.err, got, c.want)
		}
	}
	if IsRetryableKeyError(nil) {
		t.Fatal("nil 不该可重试")
	}
}

func TestIsKeyScopedFailure(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{wrapErr(401, "", ""), true},
		{wrapErr(403, "", ""), true},
		{wrapErr(429, "", ""), true},
		// 请求级问题：换 key 没用，还会把新 key 打进冷却
		{wrapErr(408, "", ""), false},
		{wrapErr(409, "", ""), false},
		{wrapErr(500, "", ""), false},
		// 配额耗尽：同账户里换 key 也一样
		{wrapErr(402, "", ""), false},
		{errors.New("insufficient_quota"), false},
	}
	for _, c := range cases {
		if got := IsKeyScopedFailure(c.err); got != c.want {
			t.Errorf("IsKeyScopedFailure(%v) = %v，期望 %v", c.err, got, c.want)
		}
	}
	if IsKeyScopedFailure(nil) {
		t.Fatal("nil 不该算 key 级失败")
	}
}

// ---------- 重试循环 ----------

// fakeClient 模拟一个带 key 的客户端。
type fakeClient struct{ key string }

func TestCallWithKeyRetrySucceedsFirstTry(t *testing.T) {
	opts := KeyRetryOptions[string]{
		Provider:   "openai",
		MaxRetries: 1,
		Resolve: func() (any, any, error) {
			return &fakeClient{key: "k1"}, "k1", nil
		},
		Call: func(client any) (string, error) {
			return "ok", nil
		},
	}
	result, err := CallWithKeyRetry(opts)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if result != "ok" {
		t.Fatalf("结果不对：%q", result)
	}
}

// key 级失败要换 key 重试并成功。
func TestCallWithKeyRetrySwapsKeyOn401(t *testing.T) {
	var resolveCalls int
	var reported []any

	opts := KeyRetryOptions[string]{
		Provider:   "openai",
		MaxRetries: 1,
		Resolve: func() (any, any, error) {
			resolveCalls++
			key := fmt.Sprintf("k%d", resolveCalls)
			return &fakeClient{key: key}, key, nil
		},
		Call: func(client any) (string, error) {
			if client.(*fakeClient).key == "k1" {
				return "", wrapErr(401, "", "invalid api key")
			}
			return "second-key-ok", nil
		},
		ReportFailure: func(item any) error {
			reported = append(reported, item)
			return nil
		},
	}

	result, err := CallWithKeyRetry(opts)
	if err != nil {
		t.Fatalf("第二次应成功：%v", err)
	}
	if result != "second-key-ok" {
		t.Fatalf("结果不对：%q", result)
	}
	if len(reported) != 1 || reported[0] != "k1" {
		t.Fatalf("应报告 k1 失败，实际 %v", reported)
	}
	if resolveCalls != 2 {
		t.Fatalf("应取两次 key，实际 %d", resolveCalls)
	}
}

// 非 key 级错误立即抛出，不浪费一次请求。
func TestCallWithKeyRetryStopsOnNonKeyError(t *testing.T) {
	var callCalls int
	opts := KeyRetryOptions[string]{
		Provider:   "openai",
		MaxRetries: 3,
		Resolve: func() (any, any, error) {
			return &fakeClient{key: "k1"}, "k1", nil
		},
		Call: func(any) (string, error) {
			callCalls++
			return "", wrapErr(400, "", "bad request")
		},
	}
	if _, err := CallWithKeyRetry(opts); err == nil {
		t.Fatal("应失败")
	}
	if callCalls != 1 {
		t.Fatalf("400 不该重试，实际调用 %d 次", callCalls)
	}
}

// 重试次数用尽后抛出的是最后一次的错误。
func TestCallWithKeyRetryExhausts(t *testing.T) {
	var callCalls int
	opts := KeyRetryOptions[string]{
		Provider:   "openai",
		MaxRetries: 2,
		Resolve: func() (any, any, error) {
			return &fakeClient{key: "k1"}, "k1", nil
		},
		Call: func(any) (string, error) {
			callCalls++
			return "", wrapErr(429, "", "rate limited")
		},
	}
	_, err := CallWithKeyRetry(opts)
	if err == nil {
		t.Fatal("应失败")
	}
	if callCalls != 3 {
		t.Fatalf("MaxRetries=2 应调用 3 次，实际 %d", callCalls)
	}
	if StatusOf(err) != 429 {
		t.Fatalf("应抛出 429，实际 %d", StatusOf(err))
	}
}

// 第一把 key 失败后池子空了：该抛第一把的错误，而不是「没有可用 key」。
func TestCallWithKeyRetryPreservesFirstError(t *testing.T) {
	var resolveCalls int
	opts := KeyRetryOptions[string]{
		Provider:   "openai",
		MaxRetries: 2,
		Resolve: func() (any, any, error) {
			resolveCalls++
			if resolveCalls > 1 {
				return nil, nil, &NoUsableKeyError{Provider: "openai", Configured: 1, Cooling: 1}
			}
			return &fakeClient{key: "k1"}, "k1", nil
		},
		Call: func(any) (string, error) {
			return "", wrapErr(401, "", "invalid api key")
		},
	}
	_, err := CallWithKeyRetry(opts)
	if err == nil {
		t.Fatal("应失败")
	}
	if IsNoUsableKey(err) {
		t.Fatalf("应抛第一把 key 的错误而不是 NoUsableKeyError：%v", err)
	}
	if StatusOf(err) != 401 {
		t.Fatalf("应为 401，实际 %d", StatusOf(err))
	}
}

// 首次 resolve 就失败且没有前置错误时，原样抛出。
func TestCallWithKeyRetryResolveFailsFirst(t *testing.T) {
	opts := KeyRetryOptions[string]{
		Provider:   "openai",
		MaxRetries: 1,
		Resolve: func() (any, any, error) {
			return nil, nil, &NoUsableKeyError{Provider: "openai"}
		},
		Call: func(any) (string, error) { return "", nil },
	}
	_, err := CallWithKeyRetry(opts)
	if err == nil || !IsNoUsableKey(err) {
		t.Fatalf("应抛 NoUsableKeyError，实际 %v", err)
	}
}

// item 为 nil 时无法报告失败，也就无法重试。
func TestCallWithKeyRetryNilItemNotRetried(t *testing.T) {
	var callCalls int
	opts := KeyRetryOptions[string]{
		Provider:   "openai",
		MaxRetries: 3,
		Resolve: func() (any, any, error) {
			return &fakeClient{key: "k1"}, nil, nil
		},
		Call: func(any) (string, error) {
			callCalls++
			return "", wrapErr(401, "", "")
		},
	}
	if _, err := CallWithKeyRetry(opts); err == nil {
		t.Fatal("应失败")
	}
	if callCalls != 1 {
		t.Fatalf("item 为 nil 时不该重试，实际调用 %d 次", callCalls)
	}
}

// 观测钩子要能报告四种结果。
func TestCallWithKeyRetryCounts(t *testing.T) {
	outcomes := map[string]int{}

	// retried + ok
	opts := KeyRetryOptions[string]{
		Provider:   "p",
		MaxRetries: 1,
		Resolve: func() (any, any, error) {
			return &fakeClient{key: "k"}, "k", nil
		},
		Call: func() func(any) (string, error) {
			var n int
			return func(any) (string, error) {
				n++
				if n == 1 {
					return "", wrapErr(401, "", "")
				}
				return "ok", nil
			}
		}(),
		Count: func(_, outcome string) { outcomes[outcome]++ },
	}
	_, _ = CallWithKeyRetry(opts)

	if outcomes["retried"] != 1 {
		t.Errorf("应记一次 retried，实际 %d", outcomes["retried"])
	}
	if outcomes["ok"] != 1 {
		t.Errorf("应记一次 ok，实际 %d", outcomes["ok"])
	}
}

func TestCallWithKeyRetryNonKeyErrorCount(t *testing.T) {
	outcomes := map[string]int{}
	opts := KeyRetryOptions[string]{
		Provider:   "p",
		MaxRetries: 1,
		Resolve: func() (any, any, error) {
			return &fakeClient{key: "k"}, "k", nil
		},
		Call:  func(any) (string, error) { return "", wrapErr(400, "", "") },
		Count: func(_, outcome string) { outcomes[outcome]++ },
	}
	_, _ = CallWithKeyRetry(opts)
	if outcomes["non_key_error"] != 1 {
		t.Fatalf("应记一次 non_key_error，实际 %d", outcomes["non_key_error"])
	}
}

// report_failure 出错不该打断重试。
func TestCallWithKeyRetryIgnoresReportError(t *testing.T) {
	var resolveCalls int
	opts := KeyRetryOptions[string]{
		Provider:   "openai",
		MaxRetries: 1,
		Resolve: func() (any, any, error) {
			resolveCalls++
			key := fmt.Sprintf("k%d", resolveCalls)
			return &fakeClient{key: key}, key, nil
		},
		Call: func(client any) (string, error) {
			if client.(*fakeClient).key == "k1" {
				return "", wrapErr(401, "", "")
			}
			return "ok", nil
		},
		ReportFailure: func(any) error {
			return errors.New("redis down")
		},
	}
	result, err := CallWithKeyRetry(opts)
	if err != nil {
		t.Fatalf("报告失败不该阻断重试：%v", err)
	}
	if result != "ok" {
		t.Fatalf("结果不对：%q", result)
	}
}

func TestTypeName(t *testing.T) {
	if got := typeName(wrapErr(400, "", "")); got != "Error" {
		t.Fatalf("typeName 应返回短名，实际 %q", got)
	}
	if got := typeName(&NoUsableKeyError{}); got != "NoUsableKeyError" {
		t.Fatalf("typeName 不对：%q", got)
	}
}
