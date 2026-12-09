// Package bridge 是 P3 的前端桥接层：把 Electron 时代的 69 条 IPC 通道映射到
// Wails 绑定方法，并按这张表生成 window.chironDesktop 的注入脚本。
//
// 三条约束：
//   - 表只有一份（entries.go），注入脚本由表生成，不手写；
//   - 通道 → 方法优先从各组自己的 ChannelMap() 取（window / device / webview 有），
//     没有 ChannelMap 的组（stack / secure / ops）在 entries.go 里显式声明；
//   - New 在启动时校验每个目标方法真的在 Wails 绑定表里，悬空即失败（防回归）。
package bridge

import (
	"context"
	"fmt"
	"path"
	"reflect"
	"sort"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/JulyZ0/chiron-desktop/internal/shell/api"
	"github.com/JulyZ0/chiron-desktop/internal/shell/device"
	"github.com/JulyZ0/chiron-desktop/internal/shell/ops"
	"github.com/JulyZ0/chiron-desktop/internal/shell/secure"
	"github.com/JulyZ0/chiron-desktop/internal/shell/stack"
	"github.com/JulyZ0/chiron-desktop/internal/shell/webview"
	"github.com/JulyZ0/chiron-desktop/internal/shell/window"
)

// Direction 是通道方向，取值与 inventory-ipc.md 的缩写一致。
type Direction string

const (
	// Invoke 是前端调 Go（原 ipcRenderer.invoke / ipcRenderer.send）。
	Invoke Direction = "invoke"
	// Event 是 Go 推前端（原 webContents.send）。
	Event Direction = "event"
)

// Args 描述注入脚本怎么把调用方的实参变成 Wails 的位置参数。
//
// 只有 ArgsForward 是「按顺序透传」；其余几种是 preload.cjs 真做过归一化的通道，
// 脚本里各有一行等价实现（见 inject.go 的 argsBody）。参数个数始终按 Go 方法的形参
// 个数给足、缺参填 null —— Wails 的 BoundMethod.Call 要求 argCount 严格相等。
type Args int

const (
	// ArgsNoArg 是无参通道：调用时传 0 个参数。
	ArgsNoArg Args = iota
	// ArgsForward 把实参按顺序透传（个数 = Go 形参个数）。
	ArgsForward
	// ArgsShortcut 对应 setGlobalShortcut(binding?)：包成 {binding: string|null}。
	ArgsShortcut
	// ArgsLockVerify 对应 verifyLockPassword(payload)：payload 可以是字符串或对象。
	ArgsLockVerify
	// ArgsUnread 对应 setTrayUnread(count)：包成 {count: 非负数}。
	ArgsUnread
	// ArgsQuickAsk 对应 quickAsk.submit(text)：包成 {text: string}。
	ArgsQuickAsk
)

// EventData 描述事件回调怎么取载荷。事件只做「Go → 前端」的载荷整形，
// 订阅本身交给 runtime 的 Events.On。
type EventData int

const (
	// EventIgnore 回调不带参数（quick-ask / quick-ask-reset）。
	EventIgnore EventData = iota
	// EventPayload 把 ev.data 原样给回调（window-state / runtime-stage / engine-crash）。
	EventPayload
	// EventObject 忽略空载荷，给 (ev.data || {})（auto-lock）。
	EventObject
	// EventText 取 ev.data.text，空串不回调（quick-ask-text，与 preload.cjs:73-81 一致）。
	EventText
)

// Entry 是 69 条通道里的一条。
type Entry struct {
	// Channel 是 Electron 通道名，也是全表的唯一键；事件通道同时是事件名。
	Channel string
	// Path 是 window.chironDesktop 上的方法路径，如 "getToken"、"titleBar.minimize"。
	Path string
	// Dir 是方向。
	Dir Direction
	// Service 是目标服务的短名 "包简名.类型名"，Dir=Invoke 时必填。
	Service string
	// Method 是 Go 方法名。留空表示「从该组 ChannelMap() 取」，
	// 只有 window / device / webview 三组的 invoke 条目允许留空。
	Method string
	// Args 是入参整形方式，Dir=Invoke 时有效。
	Args Args
	// Data 是事件载荷整形方式，Dir=Event 时有效。
	Data EventData
}

// Resolved 是解析后的绑定目标。
type Resolved struct {
	// FQN 是 Wails 绑定表里的方法全名 <pkgPath>.<TypeName>.<MethodName>，
	// 与 `wails3 generate bindings -names` 生成的字符串逐字一致。
	FQN string
	// Arity 是调用时要传的位置参数个数（不含 context.Context）。
	Arity int
}

// 服务短名。与 `wails3 generate bindings` 里的类型名同源，只在这里写一次。
const (
	svcWindow     = "window.Service"
	svcStack      = "stack.Service"
	svcSecureTok  = "secure.TokenService"
	svcSecureCfg  = "secure.ModelConfigService"
	svcSecure2FA  = "secure.TwoFactorService"
	svcSecureHi   = "secure.HelloService"
	svcSecureMode = "secure.ModeService"
	svcDevice     = "device.Service"
	svcWebview    = "webview.Service"
	svcOpsUpdate  = "ops.UpdateService"
	svcOpsDiag    = "ops.DiagService"
	svcOpsConfig  = "ops.ConfigService"
	svcOpsWipe    = "ops.MaintenanceService"
)

// boundTypes 是 Wails 绑定表里的全部服务类型，与 cmd/chiron-desktop/main.go 注册的
// 14 个服务一一对应。用零值：构造器带副作用，这里只要类型。
func boundTypes() []any {
	return []any{
		&api.Probe{},
		&window.Service{},
		&stack.Service{},
		&secure.TokenService{},
		&secure.ModelConfigService{},
		&secure.TwoFactorService{},
		&secure.HelloService{},
		&secure.ModeService{},
		&device.Service{},
		&webview.Service{},
		&ops.UpdateService{},
		&ops.DiagService{},
		&ops.ConfigService{},
		&ops.MaintenanceService{},
	}
}

// internalServiceMethods 抄自 wails v3.1.0 pkg/application/bindings.go：这几个名字
// 由框架内部处理，不进绑定表。
var internalServiceMethods = map[string]bool{
	"ServiceName":     true,
	"ServiceStartup":  true,
	"ServiceShutdown": true,
	"ServeHTTP":       true,
}

var contextType = reflect.TypeFor[context.Context]()

// Resolve 把 "包简名.类型名.方法名" 解析成 Wails 绑定表里的全名与参数个数。
//
// 这里用反射镜像 application.(*Bindings).Add 走的 getMethods：同样的「指针到命名
// 结构体」前提、同样的四名排除表、同样的 FQN 拼法。不直接调 NewBindings().Add()，
// 是因为 Add 内部会走 globalApplication.debug，在没有 App 的单元测试里会空指针。
func Resolve(target string) (Resolved, error) {
	instance, method, ok := splitTarget(target)
	if !ok {
		return Resolved{}, fmt.Errorf("目标 %q 不是 包简名.类型名.方法名", target)
	}
	typ := reflect.TypeOf(instance)
	if internalServiceMethods[method] {
		return Resolved{}, fmt.Errorf("%s 由 Wails 内部处理，不进绑定表", target)
	}
	value, found := typ.MethodByName(method)
	if !found {
		return Resolved{}, fmt.Errorf("悬空：%s 上不存在方法 %s", svcShortName(typ), method)
	}
	named := typ.Elem()
	fqn := named.PkgPath() + "." + named.Name() + "." + method

	// MethodByName 返回的 func 类型把 receiver 算作第 0 个入参（bindings.go 用的是
	// 绑定后的值，所以那边不用减）。
	arity := value.Type.NumIn() - 1
	if arity > 0 && value.Type.In(1).Implements(contextType) {
		arity--
	}
	return Resolved{FQN: fqn, Arity: arity}, nil
}

// splitTarget 把 "window.Service.Minimize" 拆成 (该类型的零值实例, "Minimize")。
func splitTarget(target string) (any, string, bool) {
	for _, instance := range boundTypes() {
		prefix := svcShortName(reflect.TypeOf(instance)) + "."
		if strings.HasPrefix(target, prefix) {
			return instance, strings.TrimPrefix(target, prefix), true
		}
	}
	return nil, "", false
}

// svcShortName 返回 "window.Service" 形式的短名（FQN 去掉模块前缀后的样子）。
func svcShortName(typ reflect.Type) string {
	named := typ
	if named.Kind() == reflect.Ptr {
		named = named.Elem()
	}
	return path.Base(named.PkgPath()) + "." + named.Name()
}

// Registry 是校验过的映射表。
type Registry struct {
	entries []Entry
	targets map[string]Resolved // channel → 解析结果（只有 invoke 通道有）
}

// New 校验并固化映射表。
//
// services 传 application.Options.Services 的同一份切片时（cmd/chiron-desktop/main.go
// 已经算好的那个），额外校验「条目指向的服务真的被注册」；传 nil 表示只校验绑定表本身
// —— assets.go 在 Services 之前就要拼 index.html，走的是这条。
func New(services []application.Service) (*Registry, error) {
	if len(services) == 0 {
		return build(nil)
	}
	registered := make(map[reflect.Type]bool, len(services))
	for _, service := range services {
		if instance := service.Instance(); instance != nil {
			registered[reflect.TypeOf(instance)] = true
		}
	}
	return build(registered)
}

func build(registered map[reflect.Type]bool) (*Registry, error) {
	return buildWith(entries(), registered)
}

// buildWith 是 build 的可注入版本：测试用它故意弄坏一条条目，验证悬空检测。
func buildWith(list []Entry, registered map[reflect.Type]bool) (*Registry, error) {
	groups := groupChannels()
	r := &Registry{
		entries: make([]Entry, 0, len(list)),
		targets: make(map[string]Resolved, len(list)),
	}
	seenChannel := make(map[string]bool, len(list))
	seenPath := make(map[string]bool, len(list))
	var problems []string

	for _, entry := range list {
		switch {
		case entry.Channel == "":
			problems = append(problems, "有条目没写 Channel")
			continue
		case entry.Path == "":
			problems = append(problems, entry.Channel+" 没写 JS 方法路径")
			continue
		case seenChannel[entry.Channel]:
			problems = append(problems, "通道重复："+entry.Channel)
		case seenPath[entry.Path]:
			problems = append(problems, "JS 方法路径重复："+entry.Path)
		}
		seenChannel[entry.Channel] = true
		seenPath[entry.Path] = true

		if entry.Dir == Event {
			problems = append(problems, checkEvent(entry, groups)...)
			r.entries = append(r.entries, entry)
			continue
		}

		// invoke：方法名留空时从组台账取；两边都写了就必须一致。
		if group, ok := groups[entry.Channel]; ok {
			target, ok := splitGoMethod(group.goMethod)
			if !ok {
				problems = append(problems, fmt.Sprintf("%s 的组台账写的不是普通方法：%s", entry.Channel, group.goMethod))
				continue
			}
			switch {
			case entry.Service == "" && entry.Method == "":
				entry.Service, entry.Method = target.service, target.method
			case entry.Service == "":
				entry.Service = target.service
			case entry.Method == "":
				entry.Method = target.method
			}
			if entry.Service != target.service || entry.Method != target.method {
				problems = append(problems, fmt.Sprintf("%s 与组台账不一致：bridge=%s.%s 组=%s.%s",
					entry.Channel, entry.Service, entry.Method, target.service, target.method))
				continue
			}
		}

		resolved, err := Resolve(entry.Service + "." + entry.Method)
		if err != nil {
			problems = append(problems, entry.Channel+": "+err.Error())
			continue
		}
		if registered != nil && !registeredType(registered, entry.Service) {
			problems = append(problems, fmt.Sprintf("%s → %s 没有被注册进 application.Options.Services", entry.Channel, entry.Service))
			continue
		}
		if entry.Args == ArgsNoArg && resolved.Arity != 0 {
			problems = append(problems, fmt.Sprintf("%s 标了无参，但 %s 要 %d 个参数", entry.Channel, resolved.FQN, resolved.Arity))
			continue
		}
		if entry.Args != ArgsNoArg && entry.Args != ArgsForward && resolved.Arity != 1 {
			problems = append(problems, fmt.Sprintf("%s 的入参整形只支持单参数方法，%s 要 %d 个", entry.Channel, resolved.FQN, resolved.Arity))
			continue
		}

		r.entries = append(r.entries, entry)
		r.targets[entry.Channel] = resolved
	}

	// 反向检查：组台账里有、bridge 没接的通道 = 新加的通道静默失联。
	for channel := range groups {
		if !seenChannel[channel] {
			problems = append(problems, "组台账里有、bridge 没接的通道："+channel)
		}
	}
	problems = append(problems, eventProblems()...)

	if len(problems) > 0 {
		sort.Strings(problems)
		return nil, fmt.Errorf("bridge: registry 校验失败（%d 项）：%s", len(problems), strings.Join(problems, "；"))
	}
	return r, nil
}

// Len 返回通道条数。
func (r *Registry) Len() int { return len(r.entries) }

// Entries 返回全部条目（方法名已从组台账补齐）。
func (r *Registry) Entries() []Entry { return append([]Entry(nil), r.entries...) }

// FQN 返回通道对应的 Wails 绑定方法全名；事件通道返回空串。
func (r *Registry) FQN(channel string) string { return r.targets[channel].FQN }

// checkEvent 校验事件通道：三组台账里有它的，方向必须是 event 且指向同名事件。
func checkEvent(entry Entry, groups map[string]groupBinding) []string {
	group, ok := groups[entry.Channel]
	if !ok {
		return nil
	}
	if Direction(group.direction) != Event {
		return []string{fmt.Sprintf("%s 标了 event，但组台账写的是 %s", entry.Channel, group.direction)}
	}
	if !strings.Contains(group.goMethod, entry.Channel) {
		return []string{fmt.Sprintf("%s 的组台账没有指向同名事件：%s", entry.Channel, group.goMethod)}
	}
	return nil
}

// eventProblems 核对「事件名 == 通道名」这件事在 Go 侧也成立。
//
// stack 的两个事件名是导出常量，能直接比；secure 的 autoLockEventName 没有导出，
// 只能靠 entries.go 的声明（P3 带回的输入：2c 可以把它导出，这里就能一起核）。
func eventProblems() []string {
	var problems []string
	if stack.RuntimeStageEvent != channelRuntimeStage {
		problems = append(problems, fmt.Sprintf("stack.RuntimeStageEvent=%q 与通道 %q 不一致", stack.RuntimeStageEvent, channelRuntimeStage))
	}
	if stack.EngineCrashEvent != channelEngineCrash {
		problems = append(problems, fmt.Sprintf("stack.EngineCrashEvent=%q 与通道 %q 不一致", stack.EngineCrashEvent, channelEngineCrash))
	}
	return problems
}

// groupBinding 是组台账的一行。三组各自定义了互不相同的 ChannelBinding 类型，
// 在这里归一成一份，不改它们的包。
type groupBinding struct {
	goMethod  string
	direction string
}

// groupChannels 汇总三组自己维护的 ChannelMap()。
//
// stack / secure / ops 没有导出 ChannelMap（ops 的 9 条对照表只写在 service_test.go
// 里），它们的条目在 entries.go 显式声明 —— 这是 P3 带回的输入：那三组要防回归，
// 应该补一个和这三组同形的 ChannelMap()。
func groupChannels() map[string]groupBinding {
	out := make(map[string]groupBinding, 35)
	for _, binding := range window.New().ChannelMap() {
		out[binding.Channel] = groupBinding{goMethod: binding.GoMethod, direction: binding.Direction}
	}
	for _, binding := range device.New(device.Options{}).ChannelMap() {
		out[binding.Channel] = groupBinding{goMethod: binding.GoMethod, direction: binding.Direction}
	}
	for _, binding := range webview.New().ChannelMap() {
		out[binding.Channel] = groupBinding{goMethod: binding.GoMethod, direction: binding.Direction}
	}
	return out
}

// goMethodTarget 是从组台账的 GoMethod 拆出的目标。
type goMethodTarget struct {
	service string
	method  string
}

// splitGoMethod 把组台账里的方法名翻成服务类型。
//
// 台账只写方法名（如 "Minimize"），服务靠 boundTypes 里唯一匹配反查；反查不到或
// 命中多个都算台账与 bridge 的说法不一致，直接报错而不是猜一个。
func splitGoMethod(goMethod string) (goMethodTarget, bool) {
	name := strings.TrimSpace(goMethod)
	if name == "" || strings.ContainsAny(name, "()") {
		return goMethodTarget{}, false
	}
	var hits []goMethodTarget
	for _, instance := range boundTypes() {
		typ := reflect.TypeOf(instance)
		if _, ok := typ.MethodByName(name); !ok {
			continue
		}
		hits = append(hits, goMethodTarget{service: svcShortName(typ), method: name})
	}
	if len(hits) != 1 {
		return goMethodTarget{}, false
	}
	return hits[0], true
}

// registeredType 判断某个短名服务是否出现在 services 里。
func registeredType(registered map[reflect.Type]bool, service string) bool {
	for _, instance := range boundTypes() {
		if svcShortName(reflect.TypeOf(instance)) == service {
			return registered[reflect.TypeOf(instance)]
		}
	}
	return false
}
