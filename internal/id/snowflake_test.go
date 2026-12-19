package id

import "testing"

// worker ID 必须落在合法区间，否则 New 会拒绝，NextID 会拿到 nil generator。
func TestRandomWorkerIDInRange(t *testing.T) {
	seen := map[int64]bool{}
	for i := 0; i < 200; i++ {
		n := randomWorkerID()
		if n < 0 || n > workerMax {
			t.Fatalf("worker id %d 越界（上限 %d）", n, workerMax)
		}
		seen[n] = true
	}
	// 10 位随机取 200 次几乎必然会分散；恒定值说明随机源没接上。
	if len(seen) < 2 {
		t.Fatalf("200 次取样只得到 %d 个不同值，随机源可疑", len(seen))
	}
}

// 同一毫秒内序号耗尽后必须等到下一毫秒再发号：
// 既要保证不重复，也要保证不空转（这里只验证前者与递增性）。
func TestNextAfterSequenceExhaustion(t *testing.T) {
	generator, err := New(7)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// 多生成 5 个，必定跨过一次 seq 回绕。
	total := int(seqMax) + 5
	ids := make([]int64, 0, total)
	seen := make(map[int64]struct{}, total)
	for i := 0; i < total; i++ {
		v := generator.nextInt64()
		if _, dup := seen[v]; dup {
			t.Fatalf("第 %d 个 ID 重复：%d", i, v)
		}
		seen[v] = struct{}{}
		ids = append(ids, v)
	}

	for i := 1; i < len(ids); i++ {
		if ids[i] <= ids[i-1] {
			t.Fatalf("ID 未严格递增：ids[%d]=%d <= ids[%d]=%d", i, ids[i], i-1, ids[i-1])
		}
	}

	// worker ID 必须真的编进 ID 里，否则多进程会互相撞车。
	for _, v := range []int64{ids[0], ids[len(ids)-1]} {
		if got := (v >> workerShift) & workerMax; got != 7 {
			t.Fatalf("ID %d 中的 worker 位是 %d，期望 7", v, got)
		}
	}
}
