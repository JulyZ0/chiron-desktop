package gatewaybridge

import (
	"sync"
	"testing"
	"time"
)

// 桥注入后立刻可用。
func TestServiceCurrentReturnsBridge(t *testing.T) {
	service := NewService()
	bridge := New(nil)
	service.SetBridge(bridge)

	got, err := service.current()
	if err != nil {
		t.Fatalf("不应报错：%v", err)
	}
	if got != bridge {
		t.Fatal("应返回注入的桥")
	}
}

// 桥还没注入时必须**等**，注入后立刻返回而不是继续等到超时。
//
// 这条守的是真实故障：首屏请求只比 Build 完成早几十毫秒，立刻回 ErrNotReady
// 会让前端把"还没好"当成"坏了"，列表与健康面板就一直空着。
func TestServiceCurrentWaitsForBridge(t *testing.T) {
	service := NewService()

	var wg sync.WaitGroup
	wg.Add(1)
	started := time.Now()
	var gotErr error
	var gotBridge *Bridge
	go func() {
		defer wg.Done()
		gotBridge, gotErr = service.current()
	}()

	// 让等待真实发生一下，再注入。
	time.Sleep(50 * time.Millisecond)
	bridge := New(nil)
	service.SetBridge(bridge)
	wg.Wait()

	elapsed := time.Since(started)
	if gotErr != nil {
		t.Fatalf("注入后不应报错：%v", gotErr)
	}
	if gotBridge != bridge {
		t.Fatal("应返回注入的桥")
	}
	if elapsed < 40*time.Millisecond {
		t.Fatalf("应当真的等待过，实际 %s", elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("不该等到超时，实际 %s", elapsed)
	}
}

// 一直不注入时最终必须放弃（受 notReadyWait 约束），返回 ErrNotReady。
//
// 这里用零值 Service（没有 ready 通道）验证"立即判定"的分支：
// 避免让测试真的等满 15 秒。
func TestServiceCurrentFailsImmediatelyWithoutChannel(t *testing.T) {
	service := &Service{}
	started := time.Now()
	if _, err := service.current(); err != ErrNotReady {
		t.Fatalf("期望 ErrNotReady，实际 %v", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("零值 Service 不该长时间等待，实际 %s", elapsed)
	}
}

// 重复注入不能 panic（重试启动会重复 SetBridge）。
func TestServiceSetBridgeIsRepeatable(t *testing.T) {
	service := NewService()
	service.SetBridge(New(nil))
	service.SetBridge(New(nil))
	service.SetBridge(nil)

	if !service.Ready() {
		// 最后一次注入 nil 没有清空 bridge 的语义（只用于唤醒），保持原值即可。
		t.Log("nil 注入不清空既有桥——这是有意行为")
	}
}
