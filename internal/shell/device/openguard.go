// openguard.go 迁移 open-path-guard.cjs：desktop:open-path 的判定链。
//
// 判定顺序逐条照抄源实现（位置换一下都会改变可被利用的面）：
//
//	空 → UNC → 非绝对 → 规范化 → stat（不存在即拒）→ 批准根命中
//	→ 否则用声明的根 + 用户确认 → 分类（dir / document / executable / unknown）
//	→ reveal 直通；dir 与 document 直通；executable 与 unknown 必须二次确认
//
// 与源实现的唯一实质差别是「谁来执行打开动作」：Electron 用 shell.openPath /
// shell.showItemInFolder，Wails 没有等价 API（见 plans/gaps.md 新增条目），
// 因此打开动作由注入的 opener 完成，判定本身与源实现一致。
package device

import (
	"os"
	"path/filepath"
	"strings"
)

// executableExts 对应 open-path-guard.cjs EXECUTABLE_EXTS（逐项照抄，不删不改）。
var executableExts = map[string]struct{}{
	"exe": {}, "com": {}, "bat": {}, "cmd": {}, "ps1": {}, "psm1": {}, "psd1": {}, "vbs": {},
	"vbe": {}, "js": {}, "jse": {}, "mjs": {}, "cjs": {}, "wsf": {}, "wsh": {}, "msi": {},
	"msp": {}, "mst": {}, "scr": {}, "pif": {}, "cpl": {}, "lnk": {}, "url": {}, "reg": {},
	"hta": {}, "jar": {}, "py": {}, "pyw": {}, "sh": {}, "bash": {}, "zsh": {}, "pl": {},
	"rb": {}, "app": {}, "command": {}, "desktop": {}, "appimage": {}, "dll": {}, "ocx": {},
	"sys": {}, "drv": {}, "scf": {}, "gadget": {}, "chm": {}, "hh": {}, "apk": {}, "deb": {},
	"rpm": {}, "pkg": {}, "dmg": {}, "html": {}, "htm": {}, "svg": {}, "xhtml": {}, "shtml": {},
}

// safeDocumentExts 对应 open-path-guard.cjs SAFE_DOCUMENT_EXTS。
var safeDocumentExts = map[string]struct{}{
	"txt": {}, "md": {}, "markdown": {}, "rst": {}, "log": {}, "adoc": {}, "csv": {}, "tsv": {},
	"json": {}, "jsonl": {}, "ndjson": {}, "yaml": {}, "yml": {}, "toml": {}, "ini": {},
	"conf": {}, "cfg": {}, "xml": {}, "sql": {}, "ipynb": {}, "pdf": {}, "doc": {}, "docx": {},
	"xls": {}, "xlsx": {}, "ppt": {}, "pptx": {}, "odt": {}, "ods": {}, "odp": {}, "rtf": {},
	"epub": {}, "png": {}, "jpg": {}, "jpeg": {}, "gif": {}, "webp": {}, "bmp": {}, "ico": {},
	"tif": {}, "tiff": {}, "psd": {}, "heic": {}, "mp3": {}, "wav": {}, "flac": {}, "ogg": {},
	"m4a": {}, "mp4": {}, "mkv": {}, "avi": {}, "mov": {}, "webm": {}, "zip": {}, "7z": {},
	"rar": {}, "gz": {}, "tgz": {}, "bz2": {}, "xz": {}, "tar": {}, "woff": {}, "woff2": {},
	"ttf": {}, "otf": {},
}

// extensionOf 对应 open-path-guard.cjs extensionOf：取 basename 最后一个点之后的小写串。
//
// 点开头（.env）与点结尾（foo.）都返回空串 —— 于是它们落到 unknown，需要用户确认。
func extensionOf(target string) string {
	base := filepath.Base(target)
	dot := strings.LastIndex(base, ".")
	if dot <= 0 || dot == len(base)-1 {
		return ""
	}
	return strings.ToLower(base[dot+1:])
}

// classifyTarget 对应 open-path-guard.cjs classifyTarget。
//
// 目录优先（isDir 来自 stat，跟随符号链接）；可执行扩展名优先于文档白名单，
// 因此 `a.txt.exe` 是可执行；非 Windows 上还要看 o+rx 位。
func classifyTarget(target string, isDir bool, mode os.FileMode) string {
	if isDir {
		return "dir"
	}
	ext := extensionOf(target)
	if _, ok := executableExts[ext]; ok {
		return "executable"
	}
	if _, ok := safeDocumentExts[ext]; ok {
		return "document"
	}
	if !hostWindows && mode != 0 && mode.Perm()&0o111 != 0 {
		return "executable"
	}
	return "unknown"
}

// OpenPathRequest 是 desktop:open-path 的入参（preload `openPath(payload)`）。
//
// 注意这里没有批准根列表：白名单只能来自进程内的 rootStore。若让入参带 roots，
// 渲染端就能自己声明「C:\ 是批准根」从而绕过整个判定链。
type OpenPathRequest struct {
	Target string `json:"path"`
	Reveal bool   `json:"reveal"`
	// Root 是「我声明这个路径属于这个根」的提示，仍要通过 screenRootCandidate 与用户确认。
	Root string `json:"root"`
}

// ConfirmRootRequest 是「用户是否批准这个项目根」的询问内容（2a 的原生对话框）。
type ConfirmRootRequest struct {
	Root   string `json:"root"`
	Target string `json:"target"`
}

// ExecutablePrompt 是「这个可执行文件要不要打开」的询问内容。
type ExecutablePrompt struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Ext  string `json:"ext"`
}

// OpenPathVerdict 对应 authorizeOpenPath 的返回对象。
//
// 字段名与 main.cjs:3029-3042 转给前端的形状一致：ok / reason / message / kind，
// 另外带上 action / path / approvedRoot 供日志与 P4 复用。
type OpenPathVerdict struct {
	OK           bool   `json:"ok"`
	Action       string `json:"action,omitempty"`
	Path         string `json:"path,omitempty"`
	Kind         string `json:"kind,omitempty"`
	ApprovedRoot string `json:"approvedRoot,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Message      string `json:"message,omitempty"`
}

func openPathFail(reason, message string) OpenPathVerdict {
	return OpenPathVerdict{Reason: reason, Message: message}
}

// authorizeOpenPath 对应 open-path-guard.cjs authorizeOpenPath。
//
// approved 是进程内 rootStore.list() 的结果（**只能**由调用方从 rootStore 取，
// 不接受渲染端传入）；stat / confirmRoot / confirmExecutable 由调用方注入：
// 生产走 os.Stat + 原生对话框，测试直接给替身。任何确认钩子为 nil 都按
// 「用户没批准」处理 —— 失败即拒绝。
func authorizeOpenPath(
	req OpenPathRequest,
	approved []string,
	stat func(string) (os.FileInfo, error),
	confirmRoot func(ConfirmRootRequest) bool,
	confirmExec func(ExecutablePrompt) bool,
) OpenPathVerdict {
	rawTarget := strings.TrimSpace(req.Target)
	roots := make([]string, 0, len(approved))
	for _, root := range approved {
		if trimmed := strings.TrimSpace(root); trimmed != "" {
			roots = append(roots, trimmed)
		}
	}

	if rawTarget == "" {
		return openPathFail("empty-path", "路径为空")
	}
	if isUncPath(rawTarget) {
		return openPathFail("unc-path", "不接受 UNC / 网络路径（可能泄露凭据或挂起）")
	}
	if !filepath.IsAbs(rawTarget) {
		return openPathFail("not-absolute", "只能打开绝对路径")
	}
	// 盘符相对路径（`C:`）在 Windows 上 isAbsolute 为 true，但语义是「C: 盘的当前目录」，
	// 源实现在这里单独拦一次。
	if hostWindows && isDriveRelative(rawTarget) {
		return openPathFail("not-absolute", "只能打开绝对路径")
	}

	target := canonicalizeDir(rawTarget)
	if target == "" {
		return openPathFail("missing", "路径不存在")
	}
	if stat == nil {
		stat = os.Stat
	}
	info, err := stat(target)
	if err != nil {
		return openPathFail("missing", "路径不存在")
	}

	approvedRoot := ""
	for _, root := range roots {
		// 白名单可能来自手工编辑的 approved-roots.json 或旧版本落盘，
		// 未必是 canonical 形式（8.3 短名 / 符号链接）。target 已经
		// canonicalize，这里也解析一次根，避免合法路径被误拒。
		if isWithin(canonicalizeDir(root), target) {
			approvedRoot = root
			break
		}
	}
	if approvedRoot == "" {
		declared := strings.TrimSpace(req.Root)
		screened := RootScreen{
			Reason:  "no-declared-root",
			Message: "路径不在已授权的项目根内",
		}
		if declared != "" {
			screened = screenRootCandidate(declared)
		}
		if !screened.OK {
			verdict := openPathFail("outside-approved-root",
				"路径不在已授权的项目根内（"+screened.Message+"）")
			verdict.Kind = "blocked"
			return verdict
		}
		if !isWithin(screened.Root, target) {
			verdict := openPathFail("outside-approved-root", "路径不在声明的项目根内")
			verdict.Kind = "blocked"
			return verdict
		}
		if confirmRoot == nil || !confirmRoot(ConfirmRootRequest{Root: screened.Root, Target: target}) {
			verdict := openPathFail("root-not-approved", "用户未批准该项目根")
			verdict.Kind = "blocked"
			return verdict
		}
		approvedRoot = screened.Root
	}

	kind := classifyTarget(target, info.IsDir(), info.Mode())

	if req.Reveal {
		return OpenPathVerdict{OK: true, Action: "reveal", Path: target, Kind: kind, ApprovedRoot: approvedRoot}
	}
	if kind == "dir" || kind == "document" {
		return OpenPathVerdict{OK: true, Action: "open", Path: target, Kind: kind, ApprovedRoot: approvedRoot}
	}

	ext := extensionOf(target)
	if confirmExec == nil || !confirmExec(ExecutablePrompt{Path: target, Kind: kind, Ext: ext}) {
		verdict := OpenPathVerdict{
			Kind:         kind,
			Path:         target,
			ApprovedRoot: approvedRoot,
		}
		if kind == "executable" {
			verdict.Reason = "executable-needs-confirmation"
			verdict.Message = "该文件类型可执行，需要你在系统对话框中单独确认"
		} else {
			verdict.Reason = "unknown-needs-confirmation"
			verdict.Message = "该文件类型不在安全文档白名单内，需要你单独确认"
		}
		return verdict
	}
	return OpenPathVerdict{OK: true, Action: "open", Path: target, Kind: kind, ApprovedRoot: approvedRoot}
}

// isDriveRelative 判断 `C:` 这种「盘符 + 无分隔符」的写法（对应 /^[a-zA-Z]:$/）。
func isDriveRelative(raw string) bool {
	if len(raw) != 2 || raw[1] != ':' {
		return false
	}
	c := raw[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
