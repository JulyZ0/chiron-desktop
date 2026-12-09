package commands

import (
	"errors"
	"sync"
	"testing"
)

func TestParseCommand(t *testing.T) {
	cases := []struct {
		raw, name, args string
	}{
		{"/help", "help", ""},
		{"/help ", "help", ""},
		{"  /help  ", "help", ""},
		{"/model gpt-4", "model", "gpt-4"},
		{"/model  gpt-4  ", "model", "gpt-4"},
		// 只按第一个空白切分：参数里的连续空白必须保留
		{"/echo   a   b", "echo", "a   b"},
		// 没有斜杠也能解析（源实现只去前缀）
		{"help", "help", ""},
		{"", "", ""},
		{"   ", "", ""},
		{"/", "", ""},
		// tab 也是空白
		{"/model\tgpt-4", "model", "gpt-4"},
	}
	for _, c := range cases {
		name, args := ParseCommand(c.raw)
		if name != c.name || args != c.args {
			t.Errorf("ParseCommand(%q) = (%q, %q)，期望 (%q, %q)", c.raw, name, args, c.name, c.args)
		}
	}
}

func TestRegisterAndGet(t *testing.T) {
	reg := NewRegistry()
	reg.Register("ping", "reply pong", func(args string, _ *CommandContext) (string, error) {
		return "pong", nil
	})

	cmd, ok := reg.Get("ping")
	if !ok {
		t.Fatal("注册后应能取到")
	}
	if cmd.Description != "reply pong" || cmd.Name != "ping" {
		t.Fatalf("定义不对：%+v", cmd)
	}

	if _, ok := reg.Get("nope"); ok {
		t.Fatal("未注册的命令不该取到")
	}
}

// 同名重复注册应覆盖而不是报错：热重载插件时会重复注册。
func TestRegisterOverwrites(t *testing.T) {
	reg := NewRegistry()
	reg.Register("dup", "first", func(string, *CommandContext) (string, error) { return "1", nil })
	reg.Register("dup", "second", func(string, *CommandContext) (string, error) { return "2", nil })

	if reg.Len() != 1 {
		t.Fatalf("同名应覆盖，实际有 %d 条", reg.Len())
	}
	cmd, _ := reg.Get("dup")
	if cmd.Description != "second" {
		t.Fatalf("应保留后注册的，实际 %q", cmd.Description)
	}
}

func TestRegisterIgnoresBadInput(t *testing.T) {
	reg := NewRegistry()
	reg.Register("", "no name", func(string, *CommandContext) (string, error) { return "", nil })
	reg.Register("nil-handler", "no handler", nil)
	if reg.Len() != 0 {
		t.Fatalf("空名字与 nil handler 应被忽略，实际 %d 条", reg.Len())
	}
}

// 列表必须按名字排序：`/help` 的输出顺序不能随 map 迭代顺序变。
func TestListIsSorted(t *testing.T) {
	reg := NewRegistry()
	for _, name := range []string{"zeta", "alpha", "mike", "bravo"} {
		reg.Register(name, "", func(string, *CommandContext) (string, error) { return "", nil })
	}
	list := reg.List()
	if len(list) != 4 {
		t.Fatalf("应有 4 条，实际 %d", len(list))
	}
	for i := 1; i < len(list); i++ {
		if list[i-1].Name > list[i].Name {
			t.Fatalf("列表未排序：%v", list)
		}
	}
}

func TestExecuteKnownCommand(t *testing.T) {
	reg := NewRegistry()
	reg.Register("echo", "echo args", func(args string, _ *CommandContext) (string, error) {
		return args, nil
	})
	if got := reg.Execute("/echo hello world", nil); got != "hello world" {
		t.Fatalf("执行结果错误：%q", got)
	}
}

// 未知命令返回可执行提示，不走错误路径——打错字是常态。
func TestExecuteUnknownCommand(t *testing.T) {
	reg := NewRegistry()
	got := reg.Execute("/nope", nil)
	if got != "Unknown command: /nope. Type /help for available commands." {
		t.Fatalf("未知命令提示不对：%q", got)
	}
}

func TestExecutePassesContext(t *testing.T) {
	reg := NewRegistry()
	var seen *CommandContext
	reg.Register("ctx", "", func(_ string, ctx *CommandContext) (string, error) {
		seen = ctx
		return "", nil
	})

	ctx := NewCommandContext()
	ctx.Model = "gpt-4"
	reg.Execute("/ctx", ctx)
	if seen == nil || seen.Model != "gpt-4" {
		t.Fatalf("上下文未传递：%+v", seen)
	}
}

// handler 出错时把原因原样返回：命令的返回值就是给用户看的文本。
func TestExecuteReturnsHandlerError(t *testing.T) {
	reg := NewRegistry()
	reg.Register("boom", "", func(string, *CommandContext) (string, error) {
		return "", errors.New("出错了")
	})
	if got := reg.Execute("/boom", nil); got != "出错了" {
		t.Fatalf("错误应原样返回，实际 %q", got)
	}
}

func TestNewCommandContextDefaultTemperature(t *testing.T) {
	// 源实现的 dataclass 默认值是 0.7。
	if got := NewCommandContext().Temperature; got != 0.7 {
		t.Fatalf("默认温度应为 0.7，实际 %v", got)
	}
}

// 并发注册与读取不能 race（-race 下会暴露）。
func TestConcurrentAccess(t *testing.T) {
	reg := NewRegistry()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			reg.Register("cmd", "", func(string, *CommandContext) (string, error) { return "", nil })
			_, _ = reg.Get("cmd")
			_ = reg.List()
			_ = reg.Len()
		}(i)
	}
	wg.Wait()
}

func TestDefaultRegistryIsUsable(t *testing.T) {
	if DefaultRegistry == nil {
		t.Fatal("DefaultRegistry 不应为 nil")
	}
	// 不往全局注册表里塞东西（会污染其他测试），只确认能读
	_ = DefaultRegistry.List()
	_ = DefaultRegistry.Len()
}
