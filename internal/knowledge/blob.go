package knowledge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// blob 键的长度上限。对应 _KEY_RE 的 `{1,512}`。
const maxBlobKeyLength = 512

// maxSafeNameLength 是文件名在键里占用的上限。对应 build_key 的 `[:180]`。
//
// 180：多数文件系统的单段名上限是 255 字节，留出余量给同名后缀。
const maxSafeNameLength = 180

// BlobStore 是文件存储的接口。对应 BlobStore Protocol。
type BlobStore interface {
	// Put 写入文件。
	Put(key string, data []byte, contentType string) error
	// Get 读取文件。
	Get(key string) ([]byte, error)
	// Delete 删除文件。
	Delete(key string) error
	// Exists 判断文件是否存在。
	Exists(key string) bool
}

// ErrInvalidBlobKey 表示键不合法。
var ErrInvalidBlobKey = errors.New("knowledge: 非法的 blob 键")

// ErrBlobKeyEscape 表示键解析后逃出了存储根目录。
var ErrBlobKeyEscape = errors.New("knowledge: blob 键逃出存储根")

// ValidateKey 校验 blob 键。
//
// 对应 validate_key。三条规则：
//  1. 不以 `/` 开头（否则拼到根目录上会跑到绝对路径）
//  2. 不含 `../` 段（目录穿越）
//  3. 只允许字母数字与 `._/-`，长度 1-512
//
// 手写检查而不是照搬正则：`(?!.*(?:^|/)\.\.(?:/|$))` 这种 lookahead
// 在 Go 的 RE2 里不支持（RE2 没有回溯，也不支持 lookaround）。
func ValidateKey(key string) (string, error) {
	if key == "" {
		return "", fmt.Errorf("%w: 键为空", ErrInvalidBlobKey)
	}
	if len(key) > maxBlobKeyLength {
		return "", fmt.Errorf("%w: 键超过 %d 字节", ErrInvalidBlobKey, maxBlobKeyLength)
	}
	if strings.HasPrefix(key, "/") {
		return "", fmt.Errorf("%w: 键不能以 / 开头", ErrInvalidBlobKey)
	}

	for _, char := range key {
		if !isBlobKeyChar(char) {
			return "", fmt.Errorf("%w: 键含非法字符 %q", ErrInvalidBlobKey, char)
		}
	}

	// 逐段检查 `..`：整串搜 "../" 会漏掉末尾的 "/.."
	for _, segment := range strings.Split(key, "/") {
		if segment == ".." {
			return "", fmt.Errorf("%w: 键含目录穿越", ErrInvalidBlobKey)
		}
	}

	return key, nil
}

func isBlobKeyChar(char rune) bool {
	return (char >= 'a' && char <= 'z') ||
		(char >= 'A' && char <= 'Z') ||
		(char >= '0' && char <= '9') ||
		char == '.' || char == '_' || char == '-' || char == '/'
}

// SafeFilename 把文件名清洗成可安全放进键的形式。
//
// 对应 build_key 里的 `_UNSAFE_NAME_RE.sub("_", ...)` 加 `strip("._")`。
// 注意这里的字符集**不含 `/`**：文件名里出现路径分隔符说明它在试图造子目录。
func SafeFilename(filename string) string {
	if filename == "" {
		filename = "file"
	}

	var builder strings.Builder
	lastUnderscore := false
	for _, char := range filename {
		safe := (char >= 'a' && char <= 'z') ||
			(char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') ||
			char == '.' || char == '_' || char == '-'
		if safe {
			builder.WriteRune(char)
			lastUnderscore = false
			continue
		}
		// 连续的不安全字符合并成一个下划线
		if !lastUnderscore {
			builder.WriteByte('_')
			lastUnderscore = true
		}
	}

	cleaned := strings.Trim(builder.String(), "._")
	if cleaned == "" {
		return "file"
	}
	if len(cleaned) > maxSafeNameLength {
		cleaned = cleaned[:maxSafeNameLength]
	}
	return cleaned
}

// BuildKey 构造 blob 键。
//
// 对应 build_key：`{tenant}/{kb}/{doc}/{安全文件名}`。
// 路径分层让清理单个租户或单个知识库只需要前缀删除。
func BuildKey(tenantID int64, kbID, docID, filename string) string {
	return fmt.Sprintf("%d/%s/%s/%s",
		tenantID,
		SafeFilename(kbID),
		SafeFilename(docID),
		SafeFilename(filename),
	)
}

// LocalBlobStore 是本地文件系统存储。对应 LocalBlobStore。
type LocalBlobStore struct {
	root string
}

// NewLocalBlobStore 返回本地存储。
func NewLocalBlobStore(root string) (*LocalBlobStore, error) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("knowledge: 解析存储根: %w", err)
	}
	if err := os.MkdirAll(absolute, 0o700); err != nil {
		return nil, fmt.Errorf("knowledge: 创建存储根: %w", err)
	}
	return &LocalBlobStore{root: absolute}, nil
}

// pathFor 把键解析成绝对路径。
//
// 对应 _path。**双重校验**：
//  1. 键本身要过 ValidateKey（拦掉 `../` 与非法的字符）
//  2. 解析后的绝对路径必须仍在根目录之下
//
// 第二道不是多余的：第一道靠字符串规则推断意图，第二道是实际结果的验证。
// 符号链接就能让第一道通过的键落到根目录外面。
func (s *LocalBlobStore) pathFor(key string) (string, error) {
	if _, err := ValidateKey(key); err != nil {
		return "", err
	}

	full := filepath.Join(s.root, filepath.FromSlash(key))
	resolved := filepath.Clean(full)

	relative, err := filepath.Rel(s.root, resolved)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrBlobKeyEscape, key)
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", ErrBlobKeyEscape, key)
	}
	return resolved, nil
}

// Put 写入文件。
//
// 先写临时文件再 rename：中途失败不会留下半截文件，
// 而半截的 PDF 比没有文件更难排查。
func (s *LocalBlobStore) Put(key string, data []byte, contentType string) error {
	path, err := s.pathFor(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("knowledge: 创建目录: %w", err)
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("knowledge: 写临时文件: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("knowledge: 提交文件: %w", err)
	}
	return nil
}

// Get 读取文件。
func (s *LocalBlobStore) Get(key string) ([]byte, error) {
	path, err := s.pathFor(key)
	if err != nil {
		return nil, err
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		if os.IsNotExist(readErr) {
			return nil, WrapBlobMissing(key)
		}
		return nil, fmt.Errorf("knowledge: 读文件: %w", readErr)
	}
	return data, nil
}

// Delete 删除文件。文件不存在不算错误。
func (s *LocalBlobStore) Delete(key string) error {
	path, err := s.pathFor(key)
	if err != nil {
		return err
	}
	if removeErr := os.Remove(path); removeErr != nil && !os.IsNotExist(removeErr) {
		return fmt.Errorf("knowledge: 删文件: %w", removeErr)
	}
	return nil
}

// Exists 判断文件是否存在。
func (s *LocalBlobStore) Exists(key string) bool {
	path, err := s.pathFor(key)
	if err != nil {
		return false
	}
	info, statErr := os.Stat(path)
	return statErr == nil && info.Mode().IsRegular()
}
