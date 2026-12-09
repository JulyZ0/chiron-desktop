// datadir.go 负责「凭据落盘在哪里」这一件事。
//
// 对照源实现：
//   - frontend-vue/electron/shared.cjs      resolveUserDataDir / normalizeUserDataDirName / isPathInside
//   - frontend-vue/electron/config.cjs      userDataDir / configPath
//
// 凭据路径一旦换地方就等于所有用户丢 token，因此这里逐条照抄 Electron 的解析顺序：
// 环境变量 CHIRON_DESKTOP_USER_DATA 优先（但必须落在 appData 之内），
// 否则 appData + CHIRON_DESKTOP_USER_DATA_DIR_NAME || USER_DATA_DIR_NAME。
package secure

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// USER_DATA_DIR_NAME 对应 shared.cjs:3。
	userDataDirName = "gh_JulyZ0_chiron"
	// LEGACY_USER_DATA_DIR_NAME 对应 shared.cjs:5（只用于首启动迁移判定，2a/2d 负责实际搬迁）。
	legacyUserDataDirName = "gh_Athenavi_chiron"

	envUserData       = "CHIRON_DESKTOP_USER_DATA"
	envUserDataDirNam = "CHIRON_DESKTOP_USER_DATA_DIR_NAME"
	envDesktopMode    = "CHIRON_DESKTOP_MODE"
	envAPIURL         = "CHIRON_API_URL"
)

// 与 Electron 版本一致的文件名：换名字等于丢凭据。
const (
	configFileName    = "config.json"
	tokenFileName     = "token.bin"
	secretsFileName   = "secrets.bin"
	twoFactorFileName = "two-factor.bin"
	deviceKeyFileName = "device-key.pem"
	localDataDirName  = "local"
)

// errNoUserDataDir 表示既没有 CHIRON_DESKTOP_USER_DATA，也拿不到 appData。
var errNoUserDataDir = errors.New("secure: 无法确定 userData 目录")

// appDataDir 等价 Electron 的 app.getPath('appData')：Windows 是 %APPDATA%。
func appDataDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(dir) == "" {
		return "", errNoUserDataDir
	}
	return strings.TrimSpace(dir), nil
}

// normalizeUserDataDirName 对应 shared.cjs normalizeUserDataDirName。
func normalizeUserDataDirName(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" || value == "." || value == ".." {
		return ""
	}
	if strings.ContainsAny(value, `/\`) {
		return ""
	}
	return value
}

// isPathInside 对应 shared.cjs isPathInside：只认绝对路径，且 child 必须在 parent 内。
func isPathInside(parent, child string) bool {
	p := strings.TrimSpace(parent)
	c := strings.TrimSpace(child)
	if p == "" || c == "" {
		return false
	}
	if !filepath.IsAbs(p) || !filepath.IsAbs(c) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(p), filepath.Clean(c))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

// resolveUserDataDir 对应 shared.cjs resolveUserDataDir。
//
// enforceIsolation 在 Electron 里是写死的 true（main.cjs:2237），这里保留参数只为逐行对齐：
// 一旦有人放宽 override 的隔离约束，凭据就会落到 appData 之外。
func resolveUserDataDir(appData, override, dirName string, enforceIsolation bool) string {
	if trimmed := strings.TrimSpace(override); trimmed != "" {
		if !enforceIsolation || (appData != "" && isPathInside(appData, trimmed)) {
			return trimmed
		}
	}
	if appData == "" {
		return ""
	}
	name := normalizeUserDataDirName(dirName)
	if name == "" {
		name = userDataDirName
	}
	return filepath.Join(appData, name)
}

// userDataDir 返回凭据与配置所在的目录。
func userDataDir() (string, error) {
	appData, err := appDataDir()
	if err != nil {
		return "", err
	}
	dir := resolveUserDataDir(
		appData,
		os.Getenv(envUserData),
		os.Getenv(envUserDataDirNam),
		true,
	)
	if dir == "" {
		return "", errNoUserDataDir
	}
	return dir, nil
}

// userData 返回本进程使用的凭据目录；测试可以整体替换（见 secureEnv.dir）。
func (e *secureEnv) userData() (string, error) {
	if e.dir != nil {
		return e.dir()
	}
	return userDataDir()
}

// credentialPath 拼出凭据文件的绝对路径，并把任何路径穿越挡掉。
func (e *secureEnv) credentialPath(name string) (string, error) {
	dir, err := e.userData()
	if err != nil {
		return "", err
	}
	if name == "" || name != filepath.Base(name) {
		return "", fmt.Errorf("secure: 非法凭据文件名 %q", name)
	}
	return filepath.Join(dir, name), nil
}

// atomicWriteFile 对应源实现的「写 .tmp、再 rename」：内容要么是旧的要么是新的，
// 不会留下半截文件让下一次读解密失败。
//
// perm 在 Windows 上只能体现只读位（Windows 用 DACL 表达访问控制，Node 的 mode
// 参数同样如此），真正的保护来自「用户作用域 DPAPI + userData 目录 ACL 收口」。
func atomicWriteFile(file string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, file); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// removeFile 对应源实现的 fs.promises.rm(path, {force:true})：不存在也算成功。
func removeFile(file string) bool {
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false
	}
	return true
}
