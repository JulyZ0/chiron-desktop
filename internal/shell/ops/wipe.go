package ops

// wipe.go 迁移 wipe-data.cjs（118 行）：`desktop:wipe-local-data` 的销毁式擦除。
//
// ── 闸门（不可绕过） ────────────────────────────────────────────────────────
//
// 源实现（main.cjs:2816）先 `confirmSensitiveAction({message, password})`，
// 不通过就直接返回，一个文件都不删。这里用 2c 提供的包级缝
// `secure.ConfirmSensitiveAction`（它不是绑定方法，只能包内调用），顺序照抄：
//
//	模式判定 → 身份确认 → 停后端 → 清 webview 存储 → 清 token → 删路径表 → 重启
//
// ── 覆盖范围 ────────────────────────────────────────────────────────────────
//
// 只许扩不许缩。路径表逐条对照 wipe-data.cjs:65-93，**额外**补三类：
//
//   - Go 侧新增的凭据文件名：`two-factor.bin`（2c 换成 .bin）、`device-key.pem`（2c 的
//     设备私钥）。源表里只有 two-factor.json / device-id，如果只照抄源表，
//     新壳写出来的这两份凭据会在「擦除」之后留下来 —— 那是覆盖范围缩小，不允许。
//   - 旧目录名遗留：legacy userData 目录（gh_Athenavi_chiron）本来由首启迁移搬走，
//     但迁移失败时它会留在原地，这里一并清掉。
//   - webview 存储：源实现用 session partition 的 clearStorageData（G8 无等价物），
//     改为删 WebView2 用户数据目录；本进程删不掉的文件写进 wipe-pending.json，
//     由重启后的 ServiceStartup 再删一次（见 applyPendingWipe）。
//
// 每条路径的成功/失败都进 cleaned/warnings，与源实现的 result 形状一致。

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	// wipeConfirmMessage 对应 main.cjs:2817 的确认文案（一字不改：用户看到的是它）。
	wipeConfirmMessage = "确认清空 Chiron 的全部本机数据"

	// wipePendingFileName 是「下次启动再删一轮」的清单。
	wipePendingFileName = "wipe-pending.json"

	// webviewDataName 是 WebView2 默认目录的后缀（见 shellpath_windows.go）。
	webviewDataSuffix = ".WebView2"

	// 擦除涉及的固定文件名（与 2c secure/datadir.go 的同名常量保持一致）。
	tokenFileName     = "token.bin"
	secretsFileName   = "secrets.bin"
	twoFactorJSONName = "two-factor.json"
	twoFactorBinName  = "two-factor.bin"
	deviceIDName      = "device-id"
	deviceKeyName     = "device-key.pem"
	approvedRootsName = "approved-roots.json"
	runtimeStateName  = "runtime-state.json"
	localDataName     = "local"
	updatesDirName    = "updates"
	logsDirName       = "logs"
	partitionsDirName = "Partitions"

	// legacyUserDataDirName 对应 shared.cjs:5（旧版本目录名）。
	legacyUserDataDirName = "gh_Athenavi_chiron"
)

// wipePathTarget 是路径表的一行。Dir=true 表示整目录递归删除。
type wipePathTarget struct {
	Label string
	Name  string
	Dir   bool
}

// wipePathTable 逐条对照 wipe-data.cjs:65-93（源表顺序不变，新增项在末尾并标注）。
//
//	源 #1 data            → local（目录）
//	源 #2 settings        → config.json
//	源 #3 token           → token.bin
//	源 #4 secrets         → secrets.bin
//	源 #5 device-id       → device-id
//	源 #6 approved-roots  → approved-roots.json
//	源 #7 two-factor      → two-factor.json
//	源 #8 runtime-state   → runtime-state.json
//	源 #9 updates         → updates（目录）
//	源 #10 logs           → logs（目录，keepLogs 时跳过）
//	新增 #11 two-factor-bin → two-factor.bin（2c 的实际落盘名）
//	新增 #12 device-key     → device-key.pem（2c 的设备私钥）
var wipePathTable = []wipePathTarget{
	{Label: "data", Name: localDataName, Dir: true},
	{Label: "settings", Name: configFileName},
	{Label: "token", Name: tokenFileName},
	{Label: "secrets", Name: secretsFileName},
	{Label: "device-id", Name: deviceIDName},
	{Label: "approved-roots", Name: approvedRootsName},
	{Label: "two-factor", Name: twoFactorJSONName},
	{Label: "runtime-state", Name: runtimeStateName},
	{Label: "updates", Name: updatesDirName, Dir: true},
	// logs 单列在下面（keepLogs 开关）。
	{Label: "two-factor-bin", Name: twoFactorBinName},
	{Label: "device-key", Name: deviceKeyName},
}

// wipePartitions 对应源表里的 partition:<name>（persist: 前缀会被剥掉）。
var defaultWipePartitions = []string{"persist:chiron-local", "persist:chiron-cloud"}

// clearStorages 对应 CLEAR_STORAGES；Wails 下没有分区会话，保留常量只为对齐文档与测试。
var clearStorages = []string{"cookies", "localstorage", "indexdb", "cachestorage", "serviceworkers"}

// WipeLocalDataResult 对应 WipeLocalDataResult（前端 device.ts:186）。
type WipeLocalDataResult struct {
	OK         bool     `json:"ok"`
	Relaunched bool     `json:"relaunched,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Message    string   `json:"message,omitempty"`
	Cleaned    []string `json:"cleaned,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
	DataDir    string   `json:"dataDir,omitempty"`
}

// wipePending 是「下次启动再删」的清单（本进程删不掉的文件/目录）。
type wipePending struct {
	Paths []string `json:"paths"`
}

// MaintenanceService 迁移通道 #66。
type MaintenanceService struct {
	env *opsEnv
}

// NewMaintenanceService 构造维护服务。
func NewMaintenanceService(env *opsEnv) *MaintenanceService { return &MaintenanceService{env: env} }

// ServiceName 覆盖 Wails 服务名。
func (s *MaintenanceService) ServiceName() string { return "OpsMaintenance" }

// ServiceStartup 把上一轮擦除没删掉的路径再删一遍。
//
// Wails 在创建窗口之前启动服务（application.go:693-704 的 startup 顺序），
// 所以这里删 WebView2 目录时文件句柄已经释放、webview 还没起。
func (s *MaintenanceService) ServiceStartup(_ context.Context, _ application.ServiceOptions) error {
	return s.applyPendingWipe()
}

// applyPendingWipe 处理上一轮残留清单。
//
// 返回值恒为 nil：ServiceStartup 返回 error 会让 Wails 直接放弃启动（application.go:698-701），
// 残留清理失败绝不能变成「应用起不来」。
func (s *MaintenanceService) applyPendingWipe() error {
	dir, err := s.env.userData()
	if err != nil {
		return nil
	}
	marker := filepath.Join(dir, wipePendingFileName)
	raw, err := os.ReadFile(marker)
	if err != nil {
		return nil
	}
	var pending wipePending
	if err := json.Unmarshal(raw, &pending); err != nil {
		_ = os.Remove(marker)
		return nil
	}
	remaining := make([]string, 0, len(pending.Paths))
	for _, target := range pending.Paths {
		if err := removePath(target); err != nil {
			remaining = append(remaining, target)
			continue
		}
		s.env.log.Info("wipe 残留已补删", "path", target)
	}
	if len(remaining) == 0 {
		_ = os.Remove(marker)
		return nil
	}
	encoded, err := json.Marshal(wipePending{Paths: remaining})
	if err != nil {
		s.env.log.Warn("wipe 残留清单重写失败", "err", err.Error())
		return nil
	}
	if err := atomicWriteFile(marker, encoded, 0o600); err != nil {
		s.env.log.Warn("wipe 残留清单重写失败", "err", err.Error())
	}
	return nil
}

// WipeLocalData 对应 `desktop:wipe-local-data`（main.cjs:2809）。
//
// password 是「Hello 不可用时退回 Windows 账户口令」那条降级路径的输入；
// 空串表示只能靠 Hello。闸门不通过一律返回 ok=false，不执行任何删除。
func (s *MaintenanceService) WipeLocalData(password string) WipeLocalDataResult {
	dir, dirErr := s.env.userData()
	settings := newSettingsStore(s.env)
	mode := settings.resolveMode(settings.readDeviceSettings())

	// 1) 模式判定：源实现只允许本地模式擦除。
	if mode != ModeLocal {
		return WipeLocalDataResult{OK: false, Reason: "not-local", Message: "当前不是本地模式"}
	}

	// 2) 身份确认（2c 的闸门，失败即拒绝）。
	confirm := s.env.confirm
	if confirm == nil {
		// 闸门缺失等于没有闸门：宁可拒绝，也不做「确认不了就照删」。
		return WipeLocalDataResult{
			OK:      false,
			Reason:  "verification-unavailable",
			Message: "身份确认不可用，已拒绝执行擦除",
		}
	}
	auth := confirm(wipeConfirmMessage, password)
	if !auth.OK {
		dataDir := ""
		if dirErr == nil {
			dataDir = filepath.Join(dir, localDataName)
		}
		return WipeLocalDataResult{
			OK:      false,
			Reason:  auth.Reason,
			Message: auth.Message,
			DataDir: dataDir,
		}
	}

	if dirErr != nil {
		return WipeLocalDataResult{OK: false, Reason: "wipe-failed", Message: "拿不到 userData 目录，无法清空本地数据"}
	}

	result := WipeLocalDataResult{OK: true, Cleaned: []string{}, Warnings: []string{}}

	// 3) 停后端：没有注入钩子就跳过（源实现同样只在传了 stopBackend 时调用）。
	if stopBackend := s.env.stopBackendHook(); stopBackend != nil {
		if err := stopBackend(); err != nil {
			return WipeLocalDataResult{
				OK:      false,
				Reason:  "wipe-failed",
				Message: "停止本地后端失败，未执行清空：" + err.Error(),
			}
		}
		result.Cleaned = append(result.Cleaned, "backend")
	}

	// 4) 渲染进程存储（源：session partition 的 5 类 storage + 两个缓存）。
	pending := make([]string, 0, 4)
	result = s.clearWebviewStorage(result, &pending)

	// 5) 设备 token：源实现额外调 tokenStore.clearToken()，它本身就是删 token.bin，
	//    下面路径表里的 token 一行等价覆盖，这里只补齐 cleaned 里的语义条目。
	//    （顺序先删，再走路径表，最终删两次都是 force 语义。）
	if removeFileIfExists(filepath.Join(dir, tokenFileName)) {
		result.Cleaned = append(result.Cleaned, "device-token")
	} else {
		result.Warnings = append(result.Warnings, "设备 token 清除失败（文件被占用或权限不足）")
	}

	// 6) 路径表：逐条删，失败进 warnings 而不是中断（与源实现一致）。
	for _, target := range wipePathTable {
		result = s.removeTarget(result, &pending, target.Label, filepath.Join(dir, target.Name), target.Dir)
	}

	// 7) 旧模式分区目录（源表 partition:persist:*）。
	for _, name := range defaultWipePartitions {
		label := "partition:" + name
		path := filepath.Join(dir, partitionsDirName, strings.TrimPrefix(name, "persist:"))
		result = s.removeTarget(result, &pending, label, path, true)
	}

	// 8) 日志（keepLogs 时保留）。
	if !s.keepLogs() {
		result = s.removeTarget(result, &pending, "logs", filepath.Join(dir, logsDirName), true)
	}

	// 9) 旧目录名遗留（新增：迁移失败时旧 userData 仍在 appData 下）。
	if legacy := legacyUserDataPath(dir); legacy != "" {
		result = s.removeTarget(result, &pending, "legacy-user-data", legacy, true)
	}

	// 10) 残留清单 + 日志。
	if len(pending) > 0 {
		if encoded, err := json.Marshal(wipePending{Paths: pending}); err == nil {
			if err := atomicWriteFile(filepath.Join(dir, wipePendingFileName), encoded, 0o600); err != nil {
				result.Warnings = append(result.Warnings, "写入残留清理清单失败："+err.Error())
			}
		}
	}
	s.env.log.Warn("wiped user data under: " + dir)

	// 11) 重启（源实现 relaunchAfterWipe）。
	result.Relaunched = false
	if s.env.relaunch != nil {
		s.env.relaunch()
		result.Relaunched = true
	} else {
		s.env.log.Warn("拿不到重启入口，数据已清空但需要手动重启")
	}
	return result
}

// clearWebviewStorage 清渲染进程存储。
//
// 源实现（wipe-data.cjs:22-37）：拿到 persist:chiron-local 会话就清 5 类 storage +
// clearCache + clearAuthCache，拿不到就记一条 warning 继续。Wails 没有分区会话（G8），
// 这里改成删 WebView2 用户数据目录（覆盖范围更大：整个 profile 一起清）。
func (s *MaintenanceService) clearWebviewStorage(result WipeLocalDataResult, pending *[]string) WipeLocalDataResult {
	path := ""
	if webviewDataPath := s.env.webviewDataPathHook(); webviewDataPath != nil {
		path = webviewDataPath()
	}
	if path == "" {
		result.Warnings = append(result.Warnings, "拿不到渲染进程存储位置，界面缓存未清理")
		return result
	}
	if err := removePath(path); err != nil {
		*pending = append(*pending, path)
		result.Warnings = append(result.Warnings, "界面缓存目录本次未能删除（"+path+"）："+err.Error()+"；已排入下次启动清理")
		return result
	}
	result.Cleaned = append(result.Cleaned, "storage:"+path)
	return result
}

// removeTarget 删一条路径并记录结果。
func (s *MaintenanceService) removeTarget(result WipeLocalDataResult, pending *[]string, label, path string, dir bool) WipeLocalDataResult {
	var err error
	if dir {
		err = os.RemoveAll(path)
	} else if removeFileIfExists(path) {
		err = nil
	} else {
		err = errors.New("文件被占用或权限不足")
	}
	if err != nil {
		result.Warnings = append(result.Warnings, label+" 未能删除（"+path+"）："+err.Error())
		*pending = append(*pending, path)
		return result
	}
	result.Cleaned = append(result.Cleaned, label+":"+path)
	return result
}

func (s *MaintenanceService) keepLogs() bool {
	return strings.TrimSpace(os.Getenv("CHIRON_WIPE_KEEP_LOGS")) == "1"
}

// legacyUserDataPath 返回旧 userData 目录（与当前目录同级）。
func legacyUserDataPath(current string) string {
	parent := filepath.Dir(current)
	if parent == "" || parent == "." {
		return ""
	}
	legacy := filepath.Join(parent, legacyUserDataDirName)
	if filepath.Clean(legacy) == filepath.Clean(current) {
		return ""
	}
	if !isDir(legacy) {
		return ""
	}
	return legacy
}

// removePath 删除文件或目录；不存在也算成功。
func removePath(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("空路径")
	}
	if err := os.RemoveAll(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// wipePathTableSummary 供诊断与测试输出「擦哪些路径」的表（交付说明里贴的就是它）。
func wipePathTableSummary(userData string) []string {
	out := make([]string, 0, len(wipePathTable)+4)
	out = append(out, "storage:<webview profile>")
	for _, target := range wipePathTable {
		out = append(out, target.Label+":"+filepath.Join(userData, target.Name))
	}
	for _, name := range defaultWipePartitions {
		out = append(out, "partition:"+name+":"+filepath.Join(userData, partitionsDirName, strings.TrimPrefix(name, "persist:")))
	}
	out = append(out, "logs:"+filepath.Join(userData, logsDirName))
	out = append(out, "legacy-user-data:"+filepath.Join(filepath.Dir(userData), legacyUserDataDirName))
	return out
}
