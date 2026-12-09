package tools

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
)

// LSP 会话的常量。对应 session.py:18-22。
const (
	// LSPInitializeTimeout 是握手超时（秒）。
	//
	// 30 秒：语言服务器启动后要做索引，比普通请求慢得多。
	// 但也不能无限等——启动失败时要能及时报错。
	LSPInitializeTimeout = 30.0
	// LSPDefaultDiagnosticsWait 是等待诊断的默认时长（秒）。
	//
	// 5 秒：发布诊断是异步的，打开文件后要等一会儿才有结果。
	LSPDefaultDiagnosticsWait = 5.0
	// LSPStderrTailLines 是保留的 stderr 行数。
	//
	// 20 行：启动失败时 stderr 是唯一的线索，
	// 但保留全部会吃掉内存。
	LSPStderrTailLines = 20
)

// 会话层的三个错误类型。
type (
	// LspStartError 表示启动或初始化失败。
	LspStartError struct{ Message string }
	// LspSessionClosedError 表示会话已关闭。
	LspSessionClosedError struct{ Message string }
	// LspDocumentError 表示文档操作失败。
	LspDocumentError struct{ Message string }
)

func (e LspStartError) Error() string         { return e.Message }
func (e LspSessionClosedError) Error() string { return e.Message }
func (e LspDocumentError) Error() string      { return e.Message }

// PathToURI 把文件路径转成 LSP 的 file URI。
//
// 对应 path_to_uri。**必须先绝对化**：LSP 的 rootUri 不能是
// 相对路径，否则服务器无法确定工作区。
//
// 平台差异：
//
//	POSIX:  /home/u/a.py    → file:///home/u/a.py
//	Windows: C:\u\a.py      → file:///C:/u/a.py
func PathToURI(path string) string {
	absolute := path
	if resolved, err := filepath.Abs(path); err == nil {
		absolute = resolved
	}

	// 统一成正斜杠
	slashed := strings.ReplaceAll(absolute, `\`, "/")

	// Windows 盘符前要有额外的斜杠：file:///C:/...
	if len(slashed) >= 2 && slashed[1] == ':' {
		return "file:///" + slashed
	}
	// POSIX 绝对路径已经以 / 开头
	if strings.HasPrefix(slashed, "/") {
		return "file://" + slashed
	}
	return "file:///" + slashed
}

// URIToPath 把 file URI 转回文件路径。
//
// 对应 uri_to_path。**非 file 协议的 URI 返回空**：
// `untitled:` 之类的虚拟文档没有对应的磁盘路径。
func URIToPath(uri string) (string, bool) {
	if !strings.HasPrefix(uri, "file:") {
		return "", false
	}

	parsed, err := url.Parse(uri)
	if err != nil {
		return "", false
	}
	if parsed.Scheme != "file" {
		return "", false
	}

	path := parsed.Path
	if path == "" {
		return "", false
	}

	// URL 解码（%20 → 空格等）
	if decoded, err := url.PathUnescape(path); err == nil {
		path = decoded
	}

	// POSIX 路径以 / 开头是正常的
	if len(path) > 2 && path[0] == '/' && path[2] == ':' {
		// Windows: /C:/a/b → C:/a/b
		path = path[1:]
	}

	// 转回平台分隔符
	path = filepath.FromSlash(path)
	return path, true
}

// SessionKey 返回会话的标识。
//
// 对应 session_key。用 (绝对路径, 语言) 二元组：
// 同一个项目可能同时开 Python 与 TypeScript 两个服务器。
func SessionKey(root, language string) (string, string) {
	absolute := root
	if resolved, err := filepath.Abs(root); err == nil {
		absolute = resolved
	}
	return filepath.Clean(absolute), language
}

// SessionKeyString 返回便于比较的字符串形式。
func SessionKeyString(root, language string) string {
	key, lang := SessionKey(root, language)
	return key + "\x00" + lang
}

// InitializeParams 构造 initialize 请求的参数。
//
// 对应 _initialize_params。六处：
//   - processId：服务器用它判断客户端是否还活着
//   - clientInfo：便于服务器日志区分客户端
//   - rootUri / rootPath：**两个都给**，老服务器只认 rootPath
//   - workspaceFolders：多根工作区的标准形态
//   - capabilities：声明客户端支持什么
func InitializeParams(root string, processID int) map[string]any {
	rootURI := PathToURI(root)
	name := filepath.Base(root)

	return map[string]any{
		"processId": processID,
		"clientInfo": map[string]any{
			"name": "chiron-lsp",
		},
		"rootUri":  rootURI,
		"rootPath": root,
		"workspaceFolders": []any{
			map[string]any{"uri": rootURI, "name": name},
		},
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				// linkSupport：让服务器返回 LocationLink 而不是 Location
				"definition": map[string]any{"linkSupport": true},
				// 关掉 relatedInformation 与 versionSupport：
				// 少要一点，响应更快
				"publishDiagnostics": map[string]any{
					"relatedInformation": false,
					"versionSupport":     false,
				},
				// 不关心保存事件
				"synchronization": map[string]any{
					"didSave":  false,
					"willSave": false,
				},
			},
			"workspace": map[string]any{
				"configuration":    true,
				"workspaceFolders": true,
			},
		},
	}
}

// LspLocation 是一条归一化后的位置。
//
// 对应 normalize_locations 输出的字典。**扁平结构**：
// LSP 原始的嵌套 range 结构对调用方太啰嗦。
type LspLocation struct {
	URI            string
	StartLine      int
	StartCharacter int
	EndLine        int
	EndCharacter   int
}

// Dict 转成对外字典。
func (l LspLocation) Dict() map[string]any {
	return map[string]any{
		"uri":             l.URI,
		"start_line":      l.StartLine,
		"start_character": l.StartCharacter,
		"end_line":        l.EndLine,
		"end_character":   l.EndCharacter,
	}
}

// NormalizeLocations 把 definition 的结果归一成位置列表。
//
// 对应 normalize_locations。要处理两种形态：
//
//  1. `Location`：`{uri, range}`
//  2. `LocationLink`：`{targetUri, targetSelectionRange, targetRange}`
//
// 第 2 种是声明了 `linkSupport` 之后服务器返回的形态。
// 两者都要认，否则要么拿不到结果、要么在新服务器上拿不到。
//
// end 缺失时用 start（零长度范围）。
func NormalizeLocations(result any) []LspLocation {
	if result == nil {
		return nil
	}

	// 单个结果包成列表
	var entries []any
	switch typed := result.(type) {
	case []any:
		entries = typed
	default:
		entries = []any{result}
	}

	locations := make([]LspLocation, 0, len(entries))
	for _, entry := range entries {
		object, ok := entry.(map[string]any)
		if !ok {
			continue
		}

		uri := stringValue(object["uri"])
		if uri == "" {
			uri = stringValue(object["targetUri"])
		}
		if uri == "" {
			continue
		}

		// 三个可能的 range 键，按优先级取
		rangeObject := firstDict(object, "range", "targetSelectionRange", "targetRange")
		if rangeObject == nil {
			continue
		}

		start := firstDict(rangeObject, "start")
		if start == nil {
			start = map[string]any{}
		}
		end := firstDict(rangeObject, "end")
		if end == nil {
			end = start
		}

		locations = append(locations, LspLocation{
			URI:            uri,
			StartLine:      IntOrZero(start["line"]),
			StartCharacter: IntOrZero(start["character"]),
			EndLine:        IntOrZero(end["line"]),
			EndCharacter:   IntOrZero(end["character"]),
		})
	}
	return locations
}

// firstDict 按顺序取第一个是对象的键。
func firstDict(source map[string]any, keys ...string) map[string]any {
	for _, key := range keys {
		if value, ok := source[key].(map[string]any); ok {
			return value
		}
	}
	return nil
}

// IntOrZero 取整数，非整数返回 0。
//
// 对应 _int_or_zero。**bool 不算整数**：Go 的类型系统里它们
// 不混，但 JSON 解码后 `true` 与 `1` 都是 `any`。
func IntOrZero(value any) int {
	switch typed := value.(type) {
	case bool:
		return 0
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	default:
		return 0
	}
}

// PullItems 从 `{items: [...]}` 里取条目。
//
// 对应 _pull_items。非对象的条目被跳过——
// 它们进不了后续处理，留着只会让调用方多一层判断。
func PullItems(raw any) []map[string]any {
	object, ok := raw.(map[string]any)
	if !ok {
		return nil
	}

	items, ok := object["items"].([]any)
	if !ok {
		return nil
	}

	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if entry, ok := item.(map[string]any); ok {
			out = append(out, entry)
		}
	}
	return out
}

// DiagnosticsResult 是一次诊断查询的结果。对应 DiagnosticsResult。
type DiagnosticsResult struct {
	Items  []map[string]any
	Source string
	// Stale 表示返回的是旧结果（等待超时了）。
	//
	// **标记 stale 而不是返回空**：旧诊断比没有诊断有用，
	// 但调用方要知道它不是最新的。
	Stale bool
}

// Dict 转成对外字典。
func (d DiagnosticsResult) Dict() map[string]any {
	items := d.Items
	if items == nil {
		items = []map[string]any{}
	}
	return map[string]any{
		"items":  items,
		"source": d.Source,
		"stale":  d.Stale,
	}
}

// 诊断的来源。对应 diagnostics 里的 source 值。
const (
	// DiagnosticsSourcePull 表示来自 pull 请求。
	DiagnosticsSourcePull = "pull"
	// DiagnosticsSourcePush 表示来自服务器推送。
	DiagnosticsSourcePush = "push"
	// DiagnosticsSourceEmpty 表示没有诊断。
	DiagnosticsSourceEmpty = "empty"
)

// StderrTail 维护一个有界的 stderr 行缓冲。
//
// 对应 `_stderr_tail` 列表。**保留最后 N 行**：启动失败时
// 最后几行才是关键，开头的版本信息没意义。
type StderrTail struct {
	lines []string
	max   int
}

// NewStderrTail 返回一个缓冲。
func NewStderrTail(max int) *StderrTail {
	if max <= 0 {
		max = LSPStderrTailLines
	}
	return &StderrTail{max: max}
}

// Append 追加一行。
func (s *StderrTail) Append(line string) {
	s.lines = append(s.lines, line)
	if len(s.lines) > s.max {
		s.lines = s.lines[len(s.lines)-s.max:]
	}
}

// String 返回拼接后的内容。
func (s *StderrTail) String() string {
	return strings.Join(s.lines, "\n")
}

// Len 返回当前行数。
func (s *StderrTail) Len() int {
	return len(s.lines)
}

// SpawnErrorMessage 构造启动失败的说明。
//
// 对应 `f"语言服务器启动失败（language=..., command=...）：{exc}"`。
// **带上语言与命令名**：启动失败时用户最需要知道的是
// 「哪个服务器的哪个命令挂了」。
func SpawnErrorMessage(language, command string, err error) string {
	detail := ""
	if err != nil {
		detail = err.Error()
	}
	return fmt.Sprintf("语言服务器启动失败（language=%s, command=%q）：%s",
		language, command, detail)
}

// InitErrorMessage 构造初始化失败的说明。
//
// 对应 start 里 except 分支的消息。**附带 stderr 尾部**：
// 初始化失败的原因几乎总是写在 stderr 里。
func InitErrorMessage(language, command, detail, stderrTail string) string {
	message := fmt.Sprintf("语言服务器初始化失败（language=%s, command=%q）：%s",
		language, command, detail)
	if stderrTail != "" {
		message += "；stderr: " + stderrTail
	}
	return message
}

// MyDocumentURI 返回文档的 URI（与 PathToURI 相同，语义命名）。
//
// 文档同步时用这个更易读。
func MyDocumentURI(path string) string {
	return PathToURI(path)
}

// SameDocument 判断两个 URI 是否指向同一个文档。
//
// **先转路径再比**：URI 的编码差异（`%20` 与空格、
// 大小写盘符）会让字符串比较误判。
func SameDocument(first, second string) bool {
	if first == second {
		return true
	}

	firstPath, okFirst := URIToPath(first)
	secondPath, okSecond := URIToPath(second)
	if !okFirst || !okSecond {
		return false
	}

	normalize := func(path string) string {
		if resolved, err := filepath.Abs(path); err == nil {
			path = resolved
		}
		return strings.ToLower(filepath.Clean(path))
	}
	return normalize(firstPath) == normalize(secondPath)
}
