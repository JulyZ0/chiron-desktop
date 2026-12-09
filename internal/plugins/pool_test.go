package plugins

import (
	"errors"
	"strings"
	"testing"
)

func TestPoolConstants(t *testing.T) {
	if MCPPoolPollIntervalSeconds != 25 {
		t.Fatalf("巡检周期不对：%d", MCPPoolPollIntervalSeconds)
	}
	if MCPPoolFingerprintDigestChars != 8 {
		t.Fatalf("摘要长度不对：%d", MCPPoolFingerprintDigestChars)
	}
	if MCPPoolUnlimited != 0 {
		t.Fatalf("不限应为 0：%d", MCPPoolUnlimited)
	}
	if MCPPoolDefaultTransport != "stdio" {
		t.Fatalf("默认传输不对：%q", MCPPoolDefaultTransport)
	}
	if MCPPoolToolTimeoutSeconds != 30.0 {
		t.Fatalf("工具超时不对：%v", MCPPoolToolTimeoutSeconds)
	}
	if MCPPoolProxySigPrefix != "proxy:" {
		t.Fatalf("签名前缀不对：%q", MCPPoolProxySigPrefix)
	}
}

// ---------- 指纹 ----------

// **空 transport 归成 stdio**（否则同一服务器被连两次）。
func TestNormalizeServerFingerprint(t *testing.T) {
	normalized := NormalizeServerFingerprint(ServerFingerprintInput{Command: "x"})

	if normalized.Transport != MCPPoolDefaultTransport {
		t.Fatalf("应归成 stdio：%q", normalized.Transport)
	}
	if normalized.Args == nil {
		t.Fatal("Args 应是空切片而不是 nil")
	}
	if normalized.Env == nil {
		t.Fatal("Env 应是空映射而不是 nil")
	}

	// 显式值保留
	explicit := NormalizeServerFingerprint(ServerFingerprintInput{
		Transport: "http", Command: "x",
	})
	if explicit.Transport != "http" {
		t.Fatalf("应保留：%q", explicit.Transport)
	}
}

// **省略 transport 与显式 stdio 必须同指纹**。
func TestFingerprintTransportDefault(t *testing.T) {
	omitted := MCPPoolFingerprint(ServerFingerprintInput{Command: "npx", Args: []string{"a"}})
	explicit := MCPPoolFingerprint(ServerFingerprintInput{
		Transport: "stdio", Command: "npx", Args: []string{"a"},
	})

	if omitted != explicit {
		t.Fatalf("应同指纹：\n%s\n%s", omitted, explicit)
	}
}

// **任一字段不同就不同指纹**。
func TestFingerprintDistinguishesFields(t *testing.T) {
	base := ServerFingerprintInput{
		Command: "npx",
		Args:    []string{"server-a"},
		Env:     map[string]string{"TOKEN": "t1"},
		URL:     "http://x",
	}
	basePrint := MCPPoolFingerprint(base)

	cases := map[string]ServerFingerprintInput{
		"传输不同": {Transport: "http", Command: "npx",
			Args: []string{"server-a"}, Env: map[string]string{"TOKEN": "t1"},
			URL: "http://x"},
		"命令不同": {Command: "node", Args: []string{"server-a"},
			Env: map[string]string{"TOKEN": "t1"}, URL: "http://x"},
		"参数不同": {Command: "npx", Args: []string{"server-b"},
			Env: map[string]string{"TOKEN": "t1"}, URL: "http://x"},
		"环境不同": {Command: "npx", Args: []string{"server-a"},
			Env: map[string]string{"TOKEN": "t2"}, URL: "http://x"},
		"URL 不同": {Command: "npx", Args: []string{"server-a"},
			Env: map[string]string{"TOKEN": "t1"}, URL: "http://y"},
	}

	for name, input := range cases {
		if MCPPoolFingerprint(input) == basePrint {
			t.Errorf("%s 时指纹应不同", name)
		}
	}
}

// **环境变量的键顺序不影响指纹**。
func TestFingerprintEnvOrderIndependent(t *testing.T) {
	first := MCPPoolFingerprint(ServerFingerprintInput{
		Command: "x",
		Env:     map[string]string{"A": "1", "B": "2", "C": "3"},
	})
	second := MCPPoolFingerprint(ServerFingerprintInput{
		Command: "x",
		Env:     map[string]string{"C": "3", "A": "1", "B": "2"},
	})

	if first != second {
		t.Fatalf("键序不该影响：\n%s\n%s", first, second)
	}
}

// 参数顺序**是**有意义的。
func TestFingerprintArgsOrderMatters(t *testing.T) {
	first := MCPPoolFingerprint(ServerFingerprintInput{
		Command: "x", Args: []string{"a", "b"},
	})
	second := MCPPoolFingerprint(ServerFingerprintInput{
		Command: "x", Args: []string{"b", "a"},
	})

	if first == second {
		t.Fatal("参数顺序应影响指纹")
	}
}

// 中文不转义。
func TestFingerprintKeepsUTF8(t *testing.T) {
	printed := MCPPoolFingerprint(ServerFingerprintInput{
		Command: "npx", Args: []string{"服务器"},
	})

	if !strings.Contains(printed, "服务器") {
		t.Fatalf("应保留中文：%q", printed)
	}
}

// 摘要长度。
func TestFingerprintDigest(t *testing.T) {
	digest := MCPPoolFingerprintDigest("some fingerprint")

	if len(digest) != MCPPoolFingerprintDigestChars {
		t.Fatalf("应是 8 位：%q", digest)
	}
	// 稳定
	if digest != MCPPoolFingerprintDigest("some fingerprint") {
		t.Fatal("应确定")
	}
	// 不同输入不同摘要
	if digest == MCPPoolFingerprintDigest("other") {
		t.Fatal("应不同")
	}
}

// **标签带摘要以便区分同名配置**。
func TestLogLabel(t *testing.T) {
	label := MCPPoolLogLabel("my-server", ServerFingerprintInput{Command: "a"})

	if !strings.HasPrefix(label, "my-server#") {
		t.Fatalf("格式不对：%q", label)
	}
	// **同名不同配置的标签不同**
	other := MCPPoolLogLabel("my-server", ServerFingerprintInput{Command: "b"})
	if label == other {
		t.Fatalf("不同配置应不同标签：%q", label)
	}

	// 空名字给占位
	if got := MCPPoolLogLabel("  ", ServerFingerprintInput{Command: "a"}); !strings.HasPrefix(got, "mcp#") {
		t.Fatalf("空名应占位：%q", got)
	}
}

// ---------- 实例名 ----------

func TestResolveInstanceID(t *testing.T) {
	// 显式优先
	if got := ResolveInstanceID("inst-1", "pod-1", "abcd1234"); got != "inst-1" {
		t.Fatalf("应用显式：%q", got)
	}
	// pod 名次之
	if got := ResolveInstanceID("  ", "pod-1", "abcd1234"); got != "pod-1" {
		t.Fatalf("应用 pod：%q", got)
	}
	// **自造**
	if got := ResolveInstanceID("", "", "abcd1234efgh"); got != "mcp-abcd1234" {
		t.Fatalf("应自造并截断：%q", got)
	}
	// 空后缀给兜底
	if got := ResolveInstanceID("", "", ""); got != "mcp-unknown0" {
		t.Fatalf("应兜底：%q", got)
	}
}

// ---------- 预算 ----------

// **0 表示不限**。
func TestPoolConnectionBudgetReached(t *testing.T) {
	// 不限
	if PoolConnectionBudgetReached(100, 0) {
		t.Fatal("0 应表示不限")
	}
	if PoolConnectionBudgetReached(100, -1) {
		t.Fatal("负数应表示不限")
	}
	// 未满
	if PoolConnectionBudgetReached(2, 5) {
		t.Fatal("未满不该拒绝")
	}
	// **已满（含恰好相等）**
	if !PoolConnectionBudgetReached(5, 5) {
		t.Fatal("恰好相等应拒绝")
	}
	if !PoolConnectionBudgetReached(6, 5) {
		t.Fatal("超出应拒绝")
	}
}

func TestPoolSkippedUsers(t *testing.T) {
	if got := PoolSkippedUsers(10, 8); got != 2 {
		t.Fatalf("应是 2：%d", got)
	}
	// **不减出负数**
	if got := PoolSkippedUsers(5, 10); got != 0 {
		t.Fatalf("应是 0：%d", got)
	}
	if got := PoolSkippedUsers(0, 0); got != 0 {
		t.Fatalf("应是 0：%d", got)
	}
}

// **非只读走 broker**。
func TestPoolShouldUseBroker(t *testing.T) {
	if !PoolShouldUseBroker(false) {
		t.Fatal("非只读应走 broker")
	}
	if PoolShouldUseBroker(true) {
		t.Fatal("只读不该走 broker")
	}
}

// ---------- 内置遮蔽 ----------

// **以内置为准**。
func TestFilterShadowedServers(t *testing.T) {
	servers := []PoolServerRef{
		{Name: "user-a"},
		{Name: "builtin-x"},
		{Name: "user-b"},
		{Name: "builtin-y"},
	}

	kept, removed := FilterShadowedServers(servers, []string{"builtin-x", "builtin-y"})

	if removed != 2 {
		t.Fatalf("应移除 2 个：%d", removed)
	}
	if len(kept) != 2 {
		t.Fatalf("应保留 2 个：%v", kept)
	}
	if kept[0].Name != "user-a" || kept[1].Name != "user-b" {
		t.Fatalf("保留的应是非内置：%v", kept)
	}

	// 无内置名 → 原样
	kept, removed = FilterShadowedServers(servers, nil)
	if removed != 0 || len(kept) != 4 {
		t.Fatalf("应原样：%v/%d", kept, removed)
	}

	// 无同名 → 全保留
	kept, removed = FilterShadowedServers(servers, []string{"other"})
	if removed != 0 || len(kept) != 4 {
		t.Fatalf("应全保留：%v/%d", kept, removed)
	}
}

// ---------- 租约巡检 ----------

// **只有明确的 false 才算失去所有权**。
func TestReconcileOwnerLeases(t *testing.T) {
	yes := true
	no := false

	activeUsers := []string{"u1", "u2", "u3"}
	previousOwned := []string{"u2", "u4"}

	acquire := func(userID string) bool {
		// 只成功接管 u1
		return userID == "u1"
	}
	renew := func(userID string) *bool {
		switch userID {
		case "u2":
			return &no // **明确失败 → 失去**
		case "u4":
			return nil // **出错 → 保留**
		}
		return &yes
	}
	var released []string
	release := func(userID string) { released = append(released, userID) }

	outcome := ReconcileOwnerLeases(activeUsers, previousOwned, acquire, renew, release)

	// 应有 u1（接管）与 u4（出错保留）
	if len(outcome.Owned) != 2 {
		t.Fatalf("应拥有 2 个：%v", outcome.Owned)
	}
	if outcome.Owned[0] != "u1" || outcome.Owned[1] != "u4" {
		t.Fatalf("拥有的不对：%v", outcome.Owned)
	}
	// **u2 明确失败 → 进 dropped 并 release**
	//
	// 注意 u3 不在 dropped 里：它从未被拥有过。
	// `Dropped` 的定义是「有过但现在没有」，不是
	// 「这次没拿到」——后者包含所有抢失败的人，
	// 那不是一回事。
	if len(outcome.Dropped) != 1 {
		t.Fatalf("应失去 1 个：%v", outcome.Dropped)
	}
	if outcome.Dropped[0] != "u2" {
		t.Fatalf("失去的不对：%v", outcome.Dropped)
	}
	if len(released) != 1 || released[0] != "u2" {
		t.Fatalf("应只 release u2：%v", released)
	}
}

// **续期出错时全部保留**。
func TestReconcileOwnerLeasesRenewError(t *testing.T) {
	previousOwned := []string{"u1", "u2"}

	outcome := ReconcileOwnerLeases(nil, previousOwned,
		func(string) bool { return false },
		func(string) *bool { return nil }, // 全部出错
		nil)

	// **全部保留**
	if len(outcome.Owned) != 2 {
		t.Fatalf("出错应全保留：%v", outcome.Owned)
	}
	if len(outcome.Dropped) != 0 {
		t.Fatalf("不该失去：%v", outcome.Dropped)
	}
}

// 已拥有的不重复续期。
func TestReconcileOwnerLeasesNoDoubleRenew(t *testing.T) {
	renewCalls := 0

	outcome := ReconcileOwnerLeases(
		[]string{"u1"}, []string{"u1"},
		func(string) bool { return true },
		func(string) *bool {
			renewCalls++
			return nil
		}, nil)

	if renewCalls != 0 {
		t.Fatalf("已拥有的不该续期：%d", renewCalls)
	}
	if len(outcome.Owned) != 1 {
		t.Fatalf("应拥有 1 个：%v", outcome.Owned)
	}
}

// 空输入。
func TestReconcileOwnerLeasesEmpty(t *testing.T) {
	outcome := ReconcileOwnerLeases(nil, nil, nil, nil, nil)

	if len(outcome.Owned) != 0 || len(outcome.Dropped) != 0 {
		t.Fatalf("应是空：%+v", outcome)
	}
}

// 输出排序。
func TestReconcileOwnerLeasesSorted(t *testing.T) {
	outcome := ReconcileOwnerLeases(
		[]string{"z", "a", "m"}, nil,
		func(string) bool { return true }, nil, nil)

	if len(outcome.Owned) != 3 {
		t.Fatalf("应有 3 个：%v", outcome.Owned)
	}
	if outcome.Owned[0] != "a" || outcome.Owned[1] != "m" || outcome.Owned[2] != "z" {
		t.Fatalf("应排序：%v", outcome.Owned)
	}
}

// ---------- 签名 ----------

func TestPoolProxySignature(t *testing.T) {
	if got := PoolProxySignature("i9"); got != "proxy:i9" {
		t.Fatalf("签名不对：%q", got)
	}
	if got := PoolProxySignature(""); got != "proxy:" {
		t.Fatalf("空 owner 也应成形：%q", got)
	}
}

func TestPoolSignatureUnchanged(t *testing.T) {
	sigs := map[string]string{"u1": "proxy:i9"}

	if !PoolSignatureUnchanged(sigs, "u1", "proxy:i9") {
		t.Fatal("应判未变")
	}
	if PoolSignatureUnchanged(sigs, "u1", "proxy:i8") {
		t.Fatal("应判已变")
	}
	// 用户不在表里
	if PoolSignatureUnchanged(sigs, "u2", "proxy:i9") {
		t.Fatal("新用户应判已变")
	}
}

// ---------- 工具引用计数 ----------

// **最后一个持有者释放才注销**。
func TestDecideToolRelease(t *testing.T) {
	// 还有别的持有者
	outcome := DecideToolRelease([]string{"u1", "u2"}, "u1")
	if outcome.RemainingOwners != 1 {
		t.Fatalf("应剩 1 个：%d", outcome.RemainingOwners)
	}
	if outcome.Unregister {
		t.Fatal("不该注销")
	}

	// 最后一个
	outcome = DecideToolRelease([]string{"u1"}, "u1")
	if outcome.RemainingOwners != 0 {
		t.Fatalf("应剩 0 个：%d", outcome.RemainingOwners)
	}
	if !outcome.Unregister {
		t.Fatal("应注销")
	}

	// 不在列表里
	outcome = DecideToolRelease([]string{"u2"}, "u1")
	if outcome.RemainingOwners != 1 || outcome.Unregister {
		t.Fatalf("不该影响：%+v", outcome)
	}

	// 空列表
	outcome = DecideToolRelease(nil, "u1")
	if !outcome.Unregister {
		t.Fatal("空列表应注销")
	}
}

// ---------- 错误消息 ----------

func TestPoolToolMessages(t *testing.T) {
	timeout := PoolToolTimeoutMessage("read_file")
	if !strings.Contains(timeout, "read_file") {
		t.Fatalf("应含工具名：%q", timeout)
	}
	if !strings.Contains(timeout, "30s") {
		t.Fatalf("应含超时：%q", timeout)
	}

	failure := PoolToolFailureMessage("read_file", errors.New("boom"))
	if !strings.Contains(failure, "boom") {
		t.Fatalf("应含原因：%q", failure)
	}

	// nil 原因
	plain := PoolToolFailureMessage("x", nil)
	if !strings.Contains(plain, "failed") {
		t.Fatalf("应说明失败：%q", plain)
	}
}

// **归属失效要提示稍后重试**。
func TestPoolOwnerUnavailableMessage(t *testing.T) {
	msg := PoolOwnerUnavailableMessage("user-1")

	if !strings.Contains(msg, "user-1") {
		t.Fatalf("应含用户：%q", msg)
	}
	if !strings.Contains(msg, "retry shortly") {
		t.Fatalf("应提示重试：%q", msg)
	}
	if !strings.Contains(msg, "lease expired") {
		t.Fatalf("应说明原因：%q", msg)
	}
}

// ---------- 状态 ----------

func TestDescribePoolStatus(t *testing.T) {
	status := PoolStatus{
		ActiveUsers:               5,
		ActiveMarksShared:         true,
		SharedConnections:         3,
		UserLoaded:                4,
		MaxUsersPerInstance:       100,
		MaxConnectionsPerInstance: 50,
		OwnerLeaseEnabled:         true,
		OwnedUsers:                4,
	}

	desc := DescribePoolStatus(status)

	for _, expected := range []string{
		"5 active user", "shared", "3/50 connection", "4 user loaded",
		"max 100", "on(4 owned)",
	} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}

	// 私有 + 租约关闭
	plain := DescribePoolStatus(PoolStatus{ActiveMarksShared: false})
	if !strings.Contains(plain, "private") {
		t.Fatalf("应是 private：%q", plain)
	}
	if !strings.Contains(plain, "lease off") {
		t.Fatalf("应说明租约关闭：%q", plain)
	}
}

func TestPoolBudgetWarning(t *testing.T) {
	// 无跳过 → 空
	if got := PoolBudgetWarning(100, 100, 0); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	got := PoolBudgetWarning(100, 98, 2)
	if !strings.Contains(got, "budget reached (100)") {
		t.Fatalf("应含预算：%q", got)
	}
	if !strings.Contains(got, "serving 98") {
		t.Fatalf("应含服务数：%q", got)
	}
	if !strings.Contains(got, "skipped 2") {
		t.Fatalf("应含跳过数：%q", got)
	}
}

func TestPoolConnectionWarning(t *testing.T) {
	got := PoolConnectionWarning(50, "my-server", "user-1")

	for _, expected := range []string{"50", "my-server", "user-1"} {
		if !strings.Contains(got, expected) {
			t.Errorf("应含 %q：%q", expected, got)
		}
	}
}

// ---------- 端到端 ----------

// 连接共享的完整链路：指纹 → 复用判定。
func TestPoolSharingEndToEnd(t *testing.T) {
	// 同一份配置的两个用户
	serverA := ServerFingerprintInput{
		Command: "npx", Args: []string{"server-a"}, URL: "http://x",
	}
	// 同名字但环境不同
	serverB := ServerFingerprintInput{
		Command: "npx", Args: []string{"server-a"}, URL: "http://x",
		Env: map[string]string{"TOKEN": "different"},
	}

	printA := MCPPoolFingerprint(serverA)
	printB := MCPPoolFingerprint(serverB)

	// **A 与另一个完全相同的配置可以共享**
	printASecond := MCPPoolFingerprint(ServerFingerprintInput{
		Command: "npx", Args: []string{"server-a"}, URL: "http://x",
		Env: map[string]string{},
	})
	if printA != printASecond {
		t.Fatalf("相同配置应共享：\n%s\n%s", printA, printASecond)
	}

	// **B 必须独立**
	if printA == printB {
		t.Fatal("不同环境不该共享连接")
	}

	// 日志标签能区分
	labelA := MCPPoolLogLabel("server", serverA)
	labelB := MCPPoolLogLabel("server", serverB)
	if labelA == labelB {
		t.Fatalf("标签应不同：%q", labelA)
	}
}

// 巡检 + 预算 + 遮蔽的完整链路。
func TestPoolReconcileEndToEnd(t *testing.T) {
	// 1. 预算判定
	totalActive := 120
	maxUsers := 100
	served := 100
	skipped := PoolSkippedUsers(totalActive, served)
	if skipped != 20 {
		t.Fatalf("应跳过 20：%d", skipped)
	}
	if got := PoolBudgetWarning(maxUsers, served, skipped); got == "" {
		t.Fatal("应产生告警")
	}

	// 2. 内置遮蔽
	servers := []PoolServerRef{
		{Name: "filesystem", ReadOnly: true},
		{Name: "shell", ReadOnly: false},
	}
	kept, removed := FilterShadowedServers(servers, []string{"filesystem"})
	if removed != 1 || len(kept) != 1 {
		t.Fatalf("遮蔽不对：%v/%d", kept, removed)
	}
	// **非只读走 broker**
	if !PoolShouldUseBroker(kept[0].ReadOnly) {
		t.Fatal("shell 应走 broker")
	}

	// 3. 连接预算
	if !PoolConnectionBudgetReached(50, 50) {
		t.Fatal("应判已满")
	}
	if PoolConnectionBudgetReached(49, 50) {
		t.Fatal("未满不该拒绝")
	}

	// 4. 租约巡检
	no := false
	outcome := ReconcileOwnerLeases(
		[]string{"u1", "u2"}, []string{"u2", "u3"},
		func(userID string) bool { return userID == "u1" },
		func(userID string) *bool {
			if userID == "u2" {
				return &no
			}
			return nil
		},
		func(string) {},
	)
	if len(outcome.Owned) != 2 {
		t.Fatalf("应拥有 2 个：%v", outcome.Owned)
	}
	// 只有 u2 是「有过但没了」；u1 从未拥有
	if len(outcome.Dropped) != 1 || outcome.Dropped[0] != "u2" {
		t.Fatalf("应只失去 u2：%v", outcome.Dropped)
	}

	// 5. 状态
	status := PoolStatus{
		ActiveUsers:               served,
		ActiveMarksShared:         true,
		SharedConnections:         len(kept),
		UserLoaded:                len(outcome.Owned),
		MaxUsersPerInstance:       maxUsers,
		MaxConnectionsPerInstance: 50,
		OwnerLeaseEnabled:         true,
		OwnedUsers:                len(outcome.Owned),
	}
	if !strings.Contains(DescribePoolStatus(status), "100 active") {
		t.Fatal("状态描述应含活跃数")
	}
}

// 用户释放工具的完整链路（引用计数）。
func TestToolReleaseEndToEnd(t *testing.T) {
	// 两个用户共享工具 read_file
	owners := []string{"u1", "u2"}

	// u1 释放
	first := DecideToolRelease(owners, "u1")
	if first.Unregister {
		t.Fatal("不该注销")
	}
	owners = []string{"u2"}

	// u2 释放
	second := DecideToolRelease(owners, "u2")
	if !second.Unregister {
		t.Fatal("最后一个释放应注销")
	}
}
