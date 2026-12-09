package bridge

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
)

// inject.go 按 registry 生成 window.chironDesktop 的注入脚本。
//
// 落点复用 P1 的 assets.go：那一层已经在 index.html 的 </head> 前插了一段
// `<script>window.chironDesktop = {...};</script>`（apiUrl / mode / isDesktop / version）。
// 本文件生成的片段必须拼在它**之后**（同一处注入点），因为片段会读 window.chironDesktop.mode
// 做兜底；片段自身幂等，重复注入无副作用。
//
// 为什么是动态 import 而不是 <script src>：Wails v3.1.0 的 /wails/runtime.js 是 ES module
// （文件末尾有 export{}），只能用 import() 或 type="module" 加载；实测（见 docs/plans/03-bridge.md
// 「实测」小节）它是 Wails 自己的 asset 中间件在 handler 之前拦下的，因此我们的
// configInjector 不会看到这个请求。

// Config 是注入脚本里的「启动常量」。零值表示按运行环境取默认值。
type Config struct {
	// Platform 是 process.platform 的等价物（win32 / darwin / linux），默认由 runtime.GOOS 映射。
	Platform string
	// AllowInsecure 对应 Electron 的 --chiron-allow-insecure=1，默认读同名环境变量。
	AllowInsecure bool
	// DeviceToken 对应 Electron 的 --chiron-device-token=，默认读 CHIRON_DEVICE_TOKEN（仅 local 模式）。
	// 留空是合法状态：api/index.ts 的 loadDesktopToken() 会走 getToken() 绑定方法取。
	DeviceToken string
	// TitleBar 是 titleBar.mode（custom / inset / native），默认按 --chiron-titlebar= 与
	// CHIRON_TITLEBAR 解析，兜底 custom（与 window.MainWindowOptions 的 Frameless 同源）。
	TitleBar string
}

// nodePlatform 把 GOOS 映射成 process.platform 的取值。
func nodePlatform(goos string) string {
	switch goos {
	case "windows":
		return "win32"
	case "darwin":
		return "darwin"
	default:
		return goos
	}
}

// Script 生成注入脚本本体（不含 <script> 标签）。
func (r *Registry) Script(cfg Config) (string, error) {
	if r == nil {
		return "", fmt.Errorf("bridge: registry 为 nil")
	}
	platform := cfg.Platform
	if platform == "" {
		platform = nodePlatform(runtime.GOOS)
	}
	titleBar := cfg.TitleBar
	if titleBar == "" {
		titleBar = titleBarMode()
	}
	deviceToken := cfg.DeviceToken
	if deviceToken == "" {
		deviceToken = env(envDeviceToken)
	}
	allowInsecure := cfg.AllowInsecure || envFlag(envAllowInsecure)

	var b strings.Builder
	b.WriteString("(function () {\n")
	b.WriteString("  'use strict';\n")
	b.WriteString("  var d = window.chironDesktop = window.chironDesktop || {};\n")
	b.WriteString("  if (d.__bridge) { return; }\n")
	b.WriteString("  d.__bridge = true;\n")
	fmt.Fprintf(&b, "  d.platform = %s;\n", jsString(platform))
	b.WriteString("  d.versions = d.versions || { electron: '', chrome: '' };\n")
	fmt.Fprintf(&b, "  d.allowInsecure = %t;\n", allowInsecure)
	b.WriteString("  d.isDesktop = true;\n")
	b.WriteString("  if (typeof d.mode !== 'string') { d.mode = 'local'; }\n")
	fmt.Fprintf(&b, "  if (!d.deviceToken) { d.deviceToken = d.mode === 'local' ? %s : ''; }\n", jsString(deviceToken))

	// 嵌套容器必须先于方法赋值出现（titleBar / browserView / quickAsk）。
	b.WriteString("\n")
	for _, prefix := range prefixes(r.entries) {
		fmt.Fprintf(&b, "  d.%s = d.%s || {};\n", prefix, prefix)
	}
	fmt.Fprintf(&b, "  d.titleBar.mode = %s;\n", jsString(titleBar))

	b.WriteString("\n")
	b.WriteString(jsPrelude)

	for _, entry := range r.entries {
		if entry.Dir == Event {
			fmt.Fprintf(&b, "  d.%s = function (cb) { return subscribe(%s, %d, cb); };\n",
				entry.Path, jsString(entry.Channel), int(entry.Data))
			continue
		}
		body, err := r.argsBody(entry)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "  d.%s = %s;\n", entry.Path, body)
	}

	b.WriteString("\n")
	// quick-ask-preload.cjs 暴露的是 window.quickAsk（迷你输入窗专用），不是
	// chironDesktop 的子对象；两个名字指向同一个对象，窗里窗外的调用点都不用改。
	// 该页当前还不在 dist 里（gaps D3），所以这条只在将来补资源后才被用到。
	b.WriteString("  window.quickAsk = window.quickAsk || d.quickAsk;\n")
	b.WriteString("})();\n")
	return b.String(), nil
}

// Snippet 返回可直接拼进 index.html 的 <script> 片段。
func (r *Registry) Snippet(cfg Config) (string, error) {
	script, err := r.Script(cfg)
	if err != nil {
		return "", err
	}
	return "<script>\n" + script + "</script>\n", nil
}

// jsPrelude 是运行时胶水：懒加载 /wails/runtime.js、位置参数、事件订阅。
//
// 三点实测依据（docs/plans/03-bridge.md「实测」）：
//   - 调用形式是 Call.ByName(<pkgPath>.<Type>.<Method>, ...args)，与
//     `wails3 generate bindings -names` 生成的代码逐字一致；
//   - 事件订阅是 Events.On(name, cb) → 返回取消函数，回调收到 { name, data, sender }；
//   - Wails 的 BoundMethod.Call 要求实参个数与 Go 形参严格相等，所以每个方法都按
//     registry 里解析出的 Arity 显式传满，undefined 统一折成 null。
const jsPrelude = `  var loaded = null;
  function runtime() {
    if (!loaded) {
      loaded = (window.wails && window.wails.Call)
        ? Promise.resolve(window.wails)
        : import('/wails/runtime.js');
    }
    return loaded;
  }
  function invoke(name, args) {
    return runtime().then(function (w) {
      var a = [name];
      for (var i = 0; i < args.length; i++) { a.push(args[i] === undefined ? null : args[i]); }
      return w.Call.ByName.apply(w.Call, a);
    });
  }
  function subscribe(name, shape, cb) {
    if (typeof cb !== 'function') { return function () {}; }
    var off = null;
    var dead = false;
    runtime().then(function (w) {
      if (dead) { return; }
      off = w.Events.On(name, function (ev) {
        var data = ev ? ev.data : null;
        if (shape === 0) { cb(); return; }
        if (shape === 1) { cb(data); return; }
        if (shape === 2) { cb(data || {}); return; }
        var text = data && typeof data.text === 'string' ? data.text : '';
        if (text) { cb(text); }
      });
    });
    return function () { dead = true; if (off) { off(); off = null; } };
  }
`

// argsBody 按入参整形方式生成一个方法体。
func (r *Registry) argsBody(entry Entry) (string, error) {
	resolved := r.targets[entry.Channel]
	name := jsString(resolved.FQN)

	switch entry.Args {
	case ArgsNoArg:
		return fmt.Sprintf("function () { return invoke(%s, []); }", name), nil
	case ArgsForward:
		params := positional(resolved.Arity)
		return fmt.Sprintf("function (%s) { return invoke(%s, [%s]); }", params, name, params), nil
	case ArgsShortcut:
		return fmt.Sprintf("function (binding) { return invoke(%s, [{ binding: typeof binding === 'string' ? binding : null }]); }", name), nil
	case ArgsUnread:
		return fmt.Sprintf("function (count) {\n"+
			"    var n = Number(count);\n"+
			"    return invoke(%s, [{ count: Number.isFinite(n) && n > 0 ? n : 0 }]);\n"+
			"  }", name), nil
	case ArgsLockVerify:
		return fmt.Sprintf("function (payload) {\n"+
			"    var body = payload && typeof payload === 'object'\n"+
			"      ? { password: String(payload.password || ''), token: String(payload.token || '') }\n"+
			"      : { password: String(payload || ''), token: '' };\n"+
			"    return invoke(%s, [body]);\n"+
			"  }", name), nil
	case ArgsQuickAsk:
		return fmt.Sprintf("function (text) { return invoke(%s, [{ text: typeof text === 'string' ? text : '' }]); }", name), nil
	default:
		return "", fmt.Errorf("bridge: %s 的入参整形 %d 没有对应的生成规则", entry.Channel, entry.Args)
	}
}

// positional 生成 arity 个形参名（a0, a1）；形参名同时用作实参列表。
func positional(arity int) string {
	names := make([]string, arity)
	for i := range names {
		names[i] = fmt.Sprintf("a%d", i)
	}
	return strings.Join(names, ", ")
}

// prefixes 返回 Path 里的嵌套前缀（去重、保持首次出现顺序）。
func prefixes(list []Entry) []string {
	seen := map[string]bool{}
	var out []string
	for _, entry := range list {
		idx := strings.IndexByte(entry.Path, '.')
		if idx <= 0 {
			continue
		}
		prefix := entry.Path[:idx]
		if seen[prefix] {
			continue
		}
		seen[prefix] = true
		out = append(out, prefix)
	}
	return out
}

// jsString 生成 JS 字符串字面量。JSON 转义后额外处理 "</"，避免提前闭合 <script>。
func jsString(value string) string {
	data, err := json.Marshal(value)
	if err != nil {
		return `""`
	}
	return strings.ReplaceAll(string(data), "</", `<\/`)
}
