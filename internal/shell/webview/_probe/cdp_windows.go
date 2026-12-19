//go:build windows

package main

// CDP 探测：Wails 只能通过 application.Options.Windows.AdditionalBrowserArgs 传
// --remote-debugging-port（WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS 被 wails 的
// preventEnvAndRegistryOverrides 显式清零）。这里验证端点文件是否真的产生、/json/list
// 是否列出窗口。

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

type cdpTarget struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

func probeCDP(userDataDir string) {
	deadline := time.Now().Add(6 * time.Second)
	var activeFile string
	for time.Now().Before(deadline) && activeFile == "" {
		_ = filepath.Walk(userDataDir, func(path string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() {
				return nil
			}
			if info.Name() == "DevToolsActivePort" {
				activeFile = path
			}
			return nil
		})
		if activeFile == "" {
			time.Sleep(200 * time.Millisecond)
		}
	}
	if activeFile == "" {
		step("CDP1", "UDF 下没有 DevToolsActivePort（--remote-debugging-port=0 没生效）")
		return
	}
	raw, err := os.ReadFile(activeFile)
	if err != nil {
		step("CDP1", "读 DevToolsActivePort 失败: "+err.Error())
		return
	}
	step("CDP1", "DevToolsActivePort = "+activeFile+" 内容="+string(raw))

	var port int
	fmt.Sscanf(string(raw), "%d", &port)
	if port <= 0 {
		step("CDP1", "端口解析失败")
		return
	}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	// 显式客户端：http.Get 用 DefaultClient，没有超时，端点不响应时会一直挂着。
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(endpoint + "/json/list")
	if err != nil {
		step("CDP2", "GET /json/list 失败: "+err.Error())
		return
	}
	defer resp.Body.Close()
	// 限长读取：探测只关心 targets 列表，不该因为异常响应体吃满内存。
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var targets []cdpTarget
	if err := json.Unmarshal(body, &targets); err != nil {
		step("CDP2", "解析 /json/list 失败: "+err.Error())
		return
	}
	step("CDP2", fmt.Sprintf("端点=%s targets=%d", endpoint, len(targets)))
	for _, t := range targets {
		step("CDP2", fmt.Sprintf("  type=%s title=%q url=%s id=%.8s", t.Type, t.Title, t.URL, t.ID))
	}
}
