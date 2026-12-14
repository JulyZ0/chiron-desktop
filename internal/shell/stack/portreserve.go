package stack

import (
	"fmt"
	"net"

	"github.com/JulyZ0/chiron-desktop/internal/config/netcfg"
)

// DefaultPreferredBasePort 是本地栈的首选基端口。
//
// 固定端口的目的是让「远程服务地址」长期有效：早先每次都从系统临时端口取号
// （PickFreePort 甚至先绑后关再交号），于是每次启动端口都变，远程连接必须
// 反复改地址（实测反馈 #2）。
const DefaultPreferredBasePort = netcfg.DefaultPreferredPort

// ReserveListener 在首选端口上**真正绑定并持有**监听器。
//
// 与 PickFreePort 的关键差别：它不先绑后关——返回的 listener 就是最终监听者，
// 因此运行时状态里记录的端口一定真的在听（这正是分享链接「浏览器拒绝连接」的
// 根因之一：state 里的端口没人监听）。
//
// 首选端口被占用时按 span 顺延；整段都被占用则退回系统临时端口，保证应用仍能
// 启动而不是直接失败。
func ReserveListener(preferred, span int) (net.Listener, int, error) {
	if preferred <= 0 {
		preferred = DefaultPreferredBasePort
	}
	if span <= 0 {
		span = 20
	}

	var lastErr error
	for offset := 0; offset < span; offset++ {
		port := preferred + offset
		if !IsValidPort(port) {
			break
		}
		listener, err := net.Listen("tcp", fmt.Sprintf("%s:%d", DefaultHost, port))
		if err == nil {
			return listener, port, nil
		}
		lastErr = err
	}

	listener, err := net.Listen("tcp", DefaultHost+":0")
	if err != nil {
		if lastErr != nil {
			return nil, 0, fmt.Errorf(
				"stack: 首选端口 %d..%d 与临时端口均不可用：%w",
				preferred, preferred+span-1, lastErr)
		}
		return nil, 0, err
	}
	return listener, listener.Addr().(*net.TCPAddr).Port, nil
}
