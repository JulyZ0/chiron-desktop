package gatewaybridge

// stream_service_test.go：钉住订阅停止信号的幂等性。
//
// 历史故障：前端导航（如点「去配置」进 /models）会 Unsubscribe，同时 Hub 关闭
// 通道会让推送 goroutine 退出；两边各自 close(done) 撞在一起 → panic
// "close of closed channel"，整个桌面进程闪退。

import (
	"sync"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
)

func TestStreamSubStopIsIdempotent(t *testing.T) {
	sub := &streamSub{done: make(chan struct{})}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sub.stop()
		}()
	}
	wg.Wait()

	select {
	case <-sub.done:
	default:
		t.Fatal("stop 返回后 done 应已关闭")
	}
	// 关闭后的重复调用同样不能 panic。
	sub.stop()
}

func TestStreamServiceUnsubscribeAfterHubClose(t *testing.T) {
	hub := broadcast.NewHub(nil)
	defer hub.Close()

	svc := NewStreamService()
	svc.SetHub(hub)

	subID, err := svc.Subscribe("")
	if err != nil {
		t.Fatalf("Subscribe 失败：%v", err)
	}

	// Hub 侧先关通道：推送 goroutine 会自行退出并关闭 done。
	hub.Unsubscribe(subID)
	svc.Unsubscribe(subID)
	// 重复调用必须安全（前端可能重试取消）。
	svc.Unsubscribe(subID)
}

func TestStreamServiceUnsubscribeRacesWithHubClose(t *testing.T) {
	hub := broadcast.NewHub(nil)
	defer hub.Close()

	svc := NewStreamService()
	svc.SetHub(hub)

	for i := 0; i < 200; i++ {
		subID, err := svc.Subscribe("")
		if err != nil {
			t.Fatalf("第 %d 次 Subscribe 失败：%v", i, err)
		}

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			svc.Unsubscribe(subID)
		}()
		go func() {
			defer wg.Done()
			hub.Unsubscribe(subID)
		}()
		wg.Wait()
	}
}
