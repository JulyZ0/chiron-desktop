package window

// 原生菜单与对话框：main.cjs:2365-2407（应用菜单）、2542-2554（剪贴板）、
// 2849-2870（文件/目录选择）、2590-2603（原生通知）。
//
// components.cjs(789 行) 在**当前磁盘**上并不是原生菜单/对话框实现，而是 desktop-local
// 引导器（prepareCoreLaunch / ensureEngineRuntime / buildCoreEnv …），属于 2b 本地栈编排的
// 范围；02-shell.md 对它的描述是旧版文件的。原生菜单与对话框实际都在 main.cjs，已在此迁移。

import (
	"log/slog"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	// maxCopyLength 抄自 main.cjs:2545 的 MAX_COPY_LENGTH。
	maxCopyLength = 4 * 1024 * 1024
	// 通知的截断长度抄自 main.cjs:2593-2594。
	maxNotifyTitle = 120
	maxNotifyBody  = 500
)

// installApplicationMenu 复刻 main.cjs:2365-2407 的三段菜单。
//
// Electron 那版里 app 菜单的 role 大多是 macOS 语义（hide/hideOthers/unhide），在 Windows
// 上是空挂；这里仍按原样给出，保持结构一致。
// autoHideMenuBar: true 对应最后一句 HideMenuBar（必须等原生窗口就绪才生效）。
func (s *Service) installApplicationMenu(win application.Window) {
	if s.app == nil {
		return
	}
	menu := s.app.NewMenu()

	appMenu := menu.AddSubmenu(s.appName())
	appMenu.AddRole(application.About)
	appMenu.AddSeparator()
	appMenu.AddRole(application.Hide)
	appMenu.AddRole(application.HideOthers)
	appMenu.AddRole(application.UnHide)
	appMenu.AddSeparator()
	appMenu.AddRole(application.Quit)

	editMenu := menu.AddSubmenu("编辑")
	editMenu.AddRole(application.Undo)
	editMenu.AddRole(application.Redo)
	editMenu.AddSeparator()
	editMenu.AddRole(application.Cut)
	editMenu.AddRole(application.Copy)
	editMenu.AddRole(application.Paste)
	editMenu.AddRole(application.SelectAll)

	viewMenu := menu.AddSubmenu("视图")
	viewMenu.AddRole(application.Reload)
	viewMenu.AddRole(application.ForceReload)
	// Electron 的 { role: 'toggleDevTools' } 在 Wails v3.1.0 没有对应 role，
	// 退化成「打开开发者工具」单项（不能切换关闭），按钮文案照 Electron 写。
	devTools := viewMenu.Add("开发者工具")
	devTools.OnClick(func(*application.Context) { win.OpenDevTools() })
	viewMenu.AddSeparator()
	viewMenu.AddRole(application.ResetZoom)
	viewMenu.AddRole(application.ZoomIn)
	viewMenu.AddRole(application.ZoomOut)
	viewMenu.AddSeparator()
	viewMenu.AddRole(application.ToggleFullscreen)

	s.app.Menu.Set(menu)
	win.SetMenu(menu)
	if s.autohideMenuBar() {
		win.HideMenuBar()
	}
}

// autohideMenuBar 对应 main.cjs:1645 的 autoHideMenuBar: true。
// 留一个开关是为了 wails3 dev 时不至于把菜单藏起来导致无法用菜单调试。
func (s *Service) autohideMenuBar() bool {
	return true
}

func (s *Service) appName() string {
	if s.app == nil {
		return "Chiron"
	}
	if name := s.app.Config().Name; name != "" {
		return name
	}
	return "Chiron"
}

// PickResult 是 shared.cjs:91-103 的 pickDocumentResult / pickDirectoryResult 形状。
type PickResult struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// PickDocument 对应 main.cjs:2849-2857：选文件，取消返回 null。
func (s *Service) PickDocument() *PickResult {
	if s.app == nil {
		return nil
	}
	dialog := s.app.Dialog.OpenFile()
	dialog.SetTitle("选择文档")
	path, err := dialog.PromptForSingleSelection()
	if err != nil || strings.TrimSpace(path) == "" {
		return nil
	}
	return &PickResult{Path: path, Name: filepath.Base(path)}
}

// PickDirectory 对应 main.cjs:2859-2870：选目录（可新建），取消返回 null。
func (s *Service) PickDirectory() *PickResult {
	if s.app == nil {
		return nil
	}
	dialog := s.app.Dialog.OpenFile()
	dialog.SetTitle("选择项目文件夹")
	dialog.CanChooseDirectories(true)
	dialog.CanChooseFiles(false)
	dialog.CanCreateDirectories(true)
	dir, err := dialog.PromptForSingleSelection()
	if err != nil || strings.TrimSpace(dir) == "" {
		return nil
	}
	name := filepath.Base(dir)
	if name == "." || name == string(filepath.Separator) || name == "" {
		name = dir
	}
	return &PickResult{Path: dir, Name: name}
}

// CopyTextResult 对应 main.cjs:2542-2554 的返回值。
type CopyTextResult struct {
	OK      bool   `json:"ok"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// copyText 对应 main.cjs:2542-2554：4MB 上限 + 剪贴板（绑定点在 service.go 的 CopyText）。
func (s *Service) copyText(text string) CopyTextResult {
	if len(text) > maxCopyLength {
		return CopyTextResult{OK: false, Reason: "too-large"}
	}
	if s.app == nil {
		return CopyTextResult{OK: false, Reason: "write-failed", Message: "application unavailable"}
	}
	if ok := s.app.Clipboard.SetText(text); !ok {
		slog.Warn("剪贴板写入失败")
		return CopyTextResult{OK: false, Reason: "write-failed"}
	}
	return CopyTextResult{OK: true}
}

// NotifyPayload 对应 main.cjs:2590-2594 的入参。
type NotifyPayload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// NotifyNative 对应 main.cjs:2590-2603：标题缺省 Chiron、正文为空不发、两者按长度截断。
func (s *Service) NotifyNative(payload NotifyPayload) {
	title := strings.TrimSpace(payload.Title)
	if title == "" {
		title = "Chiron"
	}
	body := payload.Body
	if strings.TrimSpace(body) == "" {
		return
	}
	notifyNative(truncateRunes(title, maxNotifyTitle), truncateRunes(body, maxNotifyBody))
}

// truncateRunes 按字符（不是字节）截断，避免把中文切成半个。
func truncateRunes(value string, limit int) string {
	runes := utf16.Encode([]rune(value))
	if len(runes) <= limit {
		return value
	}
	return string(utf16.Decode(runes[:limit]))
}
