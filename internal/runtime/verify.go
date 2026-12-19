package runtime

import (
	"context"
	"fmt"
	"github.com/JulyZ0/chiron-desktop/internal/filehash"
	"os"
	"path/filepath"
	"strings"
)

// 校验结论的状态值。
//
// 语义只有两种：ready 表示"磁盘上的安装产物按记录齐全"，broken 表示真的
// 缺东西或校验不通过。安装成功后 admin API 落库的状态是 installed（刚装完）
// 或 verified（校验通过），一律**不**写成 broken。
const (
	VerdictReady  = "ready"
	VerdictBroken = "broken"
)

// 缺件原因分类：API 层按它挑错误码，避免用字符串匹配猜原因。
const (
	CodeEntryMissing     = "entry_missing"
	CodeChecksumMismatch = "checksum_mismatch"
)

// Verdict 是一次安装校验的结果。
//
// 它是"可读结论"而不是错误：broken 时 Reason 一定指名缺哪个文件或哪条校验
// 失败，UI 直接展示，不用再猜。
type Verdict struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	Version  string   `json:"version"`
	Platform string   `json:"platform"`
	Status   string   `json:"status"`
	Code     string   `json:"code,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Missing  []string `json:"missing,omitempty"`
	Checked  []string `json:"checked,omitempty"`
	// Repaired 表示这次校验顺带把 DB 里的陈旧路径（root_path/entry_path）
	// 按清单或磁盘重新对齐了。
	Repaired bool `json:"repaired"`
	// Install 是校验后的安装记录（已包含最新状态）。
	Install Install `json:"install"`
}

// checkResult 是单次产物检查的内部结果。
type checkResult struct {
	ok      bool
	code    string
	reason  string
	missing []string
	checked []string
}

// Inspect 只做判定，不写库：给测试、诊断和 Recheck 复用。
func (s *Service) Inspect(install Install) Verdict {
	result := s.checkInstall(install)
	verdict := Verdict{
		ID:       install.ID,
		Kind:     install.Kind,
		Version:  install.Version,
		Platform: install.Platform,
		Status:   VerdictReady,
		Missing:  result.missing,
		Checked:  result.checked,
		Install:  install,
	}
	if !result.ok {
		verdict.Status = VerdictBroken
		verdict.Code = result.code
		verdict.Reason = result.reason
	}
	return verdict
}

func (s *Service) checkInstall(install Install) checkResult {
	var result checkResult
	root := strings.TrimSpace(install.RootPath)
	entry := strings.TrimSpace(install.EntryPath)

	// 1) 安装根目录必须存在。它对 scoop 安装是 apps\<app>\<version>，
	// 对受管运行时是 runtimes\<kind>\<version>\<platform>\<root>。
	if root != "" {
		info, err := os.Stat(root)
		switch {
		case err != nil:
			result.missing = append(result.missing, root)
			result.code = CodeEntryMissing
			result.reason = "缺少安装目录：" + root
			return result
		case !info.IsDir():
			result.missing = append(result.missing, root)
			result.code = CodeEntryMissing
			result.reason = "安装目录不是目录：" + root
			return result
		}
		result.checked = append(result.checked, root)
	}

	// 2) 入口文件。
	//
	// scoop 应用的 manifest 经常只有 bin（靠 shims 转发），没有 entry；
	// 这时 entry_path 为空是**正常**的，判定以安装后的 manifest.json 为准。
	// 旧实现无条件 os.Stat("")，把这类应用永久钉成 broken——这正是
	// "装好了却一直 broken" 的来源。
	if entry != "" {
		info, err := os.Stat(entry)
		switch {
		case err != nil:
			result.missing = append(result.missing, entry)
			result.code = CodeEntryMissing
			result.reason = "缺少入口文件：" + entry
			return result
		case info.IsDir():
			result.missing = append(result.missing, entry)
			result.code = CodeEntryMissing
			result.reason = "入口路径是目录：" + entry
			return result
		}
		result.checked = append(result.checked, entry)
	} else if install.IsScoop() {
		marker := filepath.Join(root, "manifest.json")
		if info, err := os.Stat(marker); err != nil || info.IsDir() {
			result.missing = append(result.missing, marker)
			result.code = CodeEntryMissing
			result.reason = "缺少 scoop manifest：" + marker
			return result
		}
		result.checked = append(result.checked, marker)
	} else {
		result.code = CodeEntryMissing
		result.reason = fmt.Sprintf("安装记录缺少入口文件（entry_path 为空）：%s@%s", install.Kind, install.Version)
		return result
	}

	// 3) 下载缓存校验：只有缓存压缩包还在时才比，缓存已被 prune 不算坏。
	if record, found := s.Index.Find(install.Kind, install.Version); found && !install.IsScoop() {
		cached := filepath.Join(s.downloadDir(), record.ArchiveName())
		if _, err := os.Stat(cached); err == nil {
			digest, hashErr := filehash.SHA256File(cached)
			if hashErr != nil {
				result.code = CodeChecksumMismatch
				result.reason = fmt.Sprintf("读取校验缓存失败：%s（%v）", cached, hashErr)
				return result
			}
			want := install.SHA256
			if strings.TrimSpace(want) == "" {
				want = record.SHA256
			}
			if !strings.EqualFold(digest, want) {
				result.code = CodeChecksumMismatch
				result.reason = fmt.Sprintf("压缩包校验失败：%s（sha256 期望 %s，实际 %s）", cached, want, digest)
				return result
			}
			result.checked = append(result.checked, cached)
		}
	}

	result.ok = true
	return result
}

// syncPaths 用清单与磁盘事实对齐 DB 里的绝对路径。
//
// 记录里的 root_path/entry_path 是安装当时的快照：清单升级（root/entry 变了）
// 或数据目录搬迁之后它们会指向不存在的位置，再校验就永远 broken。修复动作
// 必须先把路径对齐，再判定产物。
func (s *Service) syncPaths(install Install) (Install, bool) {
	updated := install
	changed := false

	if record, found := s.Index.Find(install.Kind, install.Version); found && !install.IsScoop() {
		target := s.targetDir(record)
		if root := record.RootDir(target); root != "" && root != updated.RootPath {
			updated.RootPath = root
			changed = true
		}
		if entry := record.EntryPath(target); entry != updated.EntryPath {
			updated.EntryPath = entry
			changed = true
		}
		if strings.TrimSpace(updated.SHA256) == "" && record.SHA256 != "" {
			updated.SHA256 = record.SHA256
			changed = true
		}
		return updated, changed
	}

	// 清单里已删掉的历史版本 / scoop 应用：只在路径确实不可用时，
	// 才回落到本实现的目录布局，避免把正常记录改坏。
	if rootExists(updated.RootPath) {
		return updated, changed
	}
	platform := updated.Platform
	if platform == "" {
		platform = s.Platform
	}
	fallback := filepath.Join(s.runtimesDir(), updated.Kind, updated.Version, platform)
	if !rootExists(fallback) || updated.IsScoop() {
		return updated, changed
	}
	oldRoot := updated.RootPath
	updated.RootPath = fallback
	if entry := strings.TrimSpace(updated.EntryPath); entry != "" && oldRoot != "" {
		if relative, err := filepath.Rel(oldRoot, entry); err == nil &&
			relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			updated.EntryPath = filepath.Join(fallback, relative)
		}
	}
	return updated, true
}

func rootExists(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// Recheck 是幂等的"重新校验/修复"动作：
//
//	对齐路径 → 检查产物 → 写回状态与可读原因。
//
// 已经从 broken 恢复的安装会被写回 verified 并清空 error，所以 broken 不是
// 单向状态。只有基础设施错误（找不到记录、存储写失败）才返回 error；缺文件
// 属于结论，放在 Verdict 里。
func (s *Service) Recheck(ctx context.Context, installID string) (Verdict, error) {
	if s.Store == nil {
		return Verdict{}, ErrNoStore
	}
	installs, err := s.Store.Installs(ctx)
	if err != nil {
		return Verdict{}, err
	}
	install, ok := findInstall(installs, installID)
	if !ok {
		return Verdict{}, fmt.Errorf("%w: %s", ErrInstallNotFound, installID)
	}

	install, repaired := s.syncPaths(install)
	result := s.checkInstall(install)
	now := s.now()
	if result.ok {
		install.Status = "verified"
		install.Error = ""
		install.VerifiedAt = &now
	} else {
		install.Status = "broken"
		install.Error = result.reason
	}
	if install.SizeOnDiskBytes == 0 && rootExists(install.RootPath) {
		install.SizeOnDiskBytes = dirSize(install.RootPath)
	}

	switch {
	case repaired:
		// 路径变了：整行 upsert，顺便把状态/原因写回去。
		if err := s.Store.InsertInstall(ctx, install); err != nil {
			return Verdict{}, err
		}
	case result.ok:
		if err := s.Store.MarkVerified(ctx, installID, now); err != nil {
			return Verdict{}, err
		}
	default:
		if err := s.Store.UpdateInstallStatus(ctx, installID, "broken", result.reason); err != nil {
			return Verdict{}, err
		}
	}

	return Verdict{
		ID:       install.ID,
		Kind:     install.Kind,
		Version:  install.Version,
		Platform: install.Platform,
		Status:   statusOf(result),
		Code:     result.code,
		Reason:   result.reason,
		Missing:  result.missing,
		Checked:  result.checked,
		Repaired: repaired,
		Install:  install,
	}, nil
}

func statusOf(result checkResult) string {
	if result.ok {
		return VerdictReady
	}
	return VerdictBroken
}

// RecheckAll 逐个重新校验；单条失败不影响其它条，结论里带上原因。
func (s *Service) RecheckAll(ctx context.Context) ([]Verdict, error) {
	if s.Store == nil {
		return nil, ErrNoStore
	}
	installs, err := s.Store.Installs(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Verdict, 0, len(installs))
	for _, install := range installs {
		verdict, recheckErr := s.Recheck(ctx, install.ID)
		if recheckErr != nil {
			out = append(out, Verdict{
				ID: install.ID, Kind: install.Kind, Version: install.Version,
				Platform: install.Platform, Status: VerdictBroken,
				Reason: "校验失败：" + recheckErr.Error(), Install: install,
			})
			continue
		}
		out = append(out, verdict)
	}
	return out, nil
}

// Verify 保留给旧的调用方：成功返回安装记录，失败返回带原因的错误。
//
// 失败原因写进 error 文本（"缺少入口文件：<绝对路径>"），API 与 UI 都不用
// 再自己拼。
func (s *Service) Verify(ctx context.Context, installID string) (Install, error) {
	verdict, err := s.Recheck(ctx, installID)
	if err != nil {
		return Install{}, err
	}
	if verdict.Status != VerdictReady {
		if verdict.Code == CodeChecksumMismatch {
			return Install{}, fmt.Errorf("%w: %s", ErrChecksumMismatch, verdict.Reason)
		}
		return Install{}, fmt.Errorf("%w: %s", ErrEntryMissing, verdict.Reason)
	}
	return verdict.Install, nil
}
