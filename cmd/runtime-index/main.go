// Command runtime-index 按 scripts/runtimes/manifest.yaml 准备运行时附件，
// 并生成客户端使用的 runtimes/index.json。
//
// 设计要点：
//  1. 仓库里不放二进制：清单只写"从哪来、要哪个版本"，附件随 Release 发布。
//  2. sha256 不手抄：下载后由本工具计算，避免手抄错一位导致全线校验失败。
//  3. 可离线：`-vendor-dir` 指向已下载目录时完全不联网（CI 缓存 / 内网镜像）。
//  4. fail-closed：缺文件、URL 非 200、压缩包缺 root/entry 都直接失败，
//     不生成一份"看起来完整但装不上"的 index.json。
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type manifest struct {
	Schema     int             `yaml:"schema"`
	Runtimes   []manifestEntry `yaml:"runtimes"`
	Components []manifestEntry `yaml:"components"`
}

type manifestEntry struct {
	Kind     string            `yaml:"kind"`
	Name     string            `yaml:"name"`
	Version  string            `yaml:"version"`
	Platform string            `yaml:"platform"`
	Source   string            `yaml:"source"`
	File     string            `yaml:"file"`
	Root     string            `yaml:"root"`
	Entry    string            `yaml:"entry"`
	PathDirs []string          `yaml:"path_dirs"`
	Env      map[string]string `yaml:"env"`
	LTS      bool              `yaml:"lts"`
}

type index struct {
	Schema   int           `json:"schema"`
	BaseURL  string        `json:"base_url"`
	Runtimes []indexRecord `json:"runtimes"`
}

type indexRecord struct {
	Kind      string            `json:"kind"`
	Name      string            `json:"name,omitempty"`
	Version   string            `json:"version"`
	Platform  string            `json:"platform"`
	File      string            `json:"file"`
	SHA256    string            `json:"sha256"`
	SizeBytes int64             `json:"size_bytes"`
	Root      string            `json:"root"`
	Entry     string            `json:"entry"`
	PathDirs  []string          `json:"path_dirs"`
	Source    string            `json:"source"`
	Env       map[string]string `json:"env,omitempty"`
	LTS       bool              `json:"lts,omitempty"`
}

type options struct {
	manifest  string
	vendorDir string
	out       string
	baseURL   string
	fetch     bool
	only      string
}

func main() {
	var opt options
	flag.StringVar(&opt.manifest, "manifest", filepath.Join("scripts", "runtimes", "manifest.yaml"), "运行时清单路径")
	flag.StringVar(&opt.vendorDir, "vendor-dir", filepath.Join("dist", "runtime-assets"), "运行时压缩包目录")
	flag.StringVar(&opt.out, "out", filepath.Join("dist", "runtimes", "index.json"), "index.json 输出路径")
	flag.StringVar(&opt.baseURL, "base-url", "", "写进 index 的 base_url（通常是 Release 下载地址）")
	flag.BoolVar(&opt.fetch, "fetch", false, "缺少文件时下载（CI 用）")
	flag.StringVar(&opt.only, "only", "", "只处理指定 kind/name（本地验证用）")
	flag.Parse()

	if err := run(opt); err != nil {
		log.Fatalf("runtime-index: %v", err)
	}
}

func run(opt options) error {
	m, err := loadManifest(opt.manifest)
	if err != nil {
		return err
	}
	if m.Schema != 1 {
		return fmt.Errorf("清单 schema=%d，本工具只支持 1", m.Schema)
	}

	entries := append(append([]manifestEntry{}, m.Runtimes...), m.Components...)
	if len(entries) == 0 {
		return errors.New("清单里没有任何运行时条目")
	}

	records := make([]indexRecord, 0, len(entries))
	for _, item := range entries {
		if opt.only != "" && item.Kind != opt.only && item.Name != opt.only {
			continue
		}
		rec, err := materialize(item, opt.vendorDir, opt.fetch)
		if err != nil {
			return fmt.Errorf("%s %s: %w", displayName(item), item.Version, err)
		}
		records = append(records, rec)
	}
	if len(records) == 0 {
		return fmt.Errorf("-only=%q 没有匹配任何条目", opt.only)
	}

	if err := writeIndex(opt.out, index{Schema: 1, BaseURL: opt.baseURL, Runtimes: records}); err != nil {
		return err
	}
	fmt.Printf("已生成 %s（%d 条）\n", opt.out, len(records))
	return nil
}

func loadManifest(file string) (*manifest, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("读取清单: %w", err)
	}
	var m manifest
	if err := yaml.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("解析清单 %s: %w", file, err)
	}
	return &m, nil
}

// materialize 确保最终附件存在，返回写入 index 的记录。
func materialize(item manifestEntry, vendorDir string, fetch bool) (indexRecord, error) {
	if item.File == "" {
		return indexRecord{}, errors.New("缺少 file 字段")
	}
	if item.Entry == "" {
		return indexRecord{}, errors.New("缺少 entry 字段")
	}
	if item.Source == "" {
		return indexRecord{}, errors.New("缺少 source 字段")
	}

	target := filepath.Join(vendorDir, filepath.FromSlash(item.File))
	if _, err := os.Stat(target); errors.Is(err, fs.ErrNotExist) {
		if !fetch {
			return indexRecord{}, fmt.Errorf("缺少文件（加 -fetch 下载，或把文件放到 %s）", target)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return indexRecord{}, fmt.Errorf("创建目录: %w", err)
		}
		download := target + ".download"
		if err := fetchFile(item.Source, download); err != nil {
			return indexRecord{}, fmt.Errorf("下载 %s: %w", item.Source, err)
		}
		if err := convert(item, download, target); err != nil {
			_ = os.Remove(download)
			return indexRecord{}, err
		}
		if err := os.Remove(download); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return indexRecord{}, fmt.Errorf("清理临时文件: %w", err)
		}
	}

	if err := validateArchive(target, item.Root, item.Entry); err != nil {
		return indexRecord{}, err
	}
	sum, size, err := hashFile(target)
	if err != nil {
		return indexRecord{}, err
	}

	dirs := item.PathDirs
	if len(dirs) == 0 {
		dirs = []string{"."}
	}
	platform := item.Platform
	if platform == "" {
		platform = "windows-x86_64"
	}
	return indexRecord{
		Kind:      item.Kind,
		Name:      item.Name,
		Version:   item.Version,
		Platform:  platform,
		File:      item.File,
		SHA256:    sum,
		SizeBytes: size,
		Root:      item.Root,
		Entry:     item.Entry,
		PathDirs:  dirs,
		Source:    item.Source,
		Env:       item.Env,
		LTS:       item.LTS,
	}, nil
}

// convert 把上游文件变成清单声明的附件格式（目前只支持 zip）。
//
// 注意：source 是下载后的临时文件（统一叫 *.download），不能拿它判断来源格式；
// 必须看清单里的 item.Source（URL），否则 tar.gz/exe 会被原样复制成 zip。
func convert(item manifestEntry, source, target string) error {
	toZip := strings.EqualFold(filepath.Ext(target), ".zip")
	name := archiveName(item.Source)
	switch {
	case toZip && isTarGz(name):
		return tarGzToZip(source, target, item.Root, item.Entry)
	case toZip && strings.EqualFold(filepath.Ext(name), ".exe"):
		return singleFileToZip(source, target, item.Entry)
	case toZip && strings.EqualFold(filepath.Ext(name), ".zip"):
		return copyFile(source, target)
	default:
		return copyFile(source, target)
	}
}

// archiveName 取下载源 URL 的路径部分（去掉 query/fragment），
// 便于按扩展名判断来源格式；非 URL 的本地路径原样返回。
func archiveName(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Path != "" {
		return u.Path
	}
	return raw
}

func isTarGz(file string) bool {
	lower := strings.ToLower(file)
	return strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz")
}

func fetchFile(url, target string) error {
	client := &http.Client{Timeout: 15 * time.Minute}
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		resp, err := client.Get(url)
		if err != nil {
			lastErr = err
		} else if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("HTTP %s", resp.Status)
			_ = resp.Body.Close()
		} else {
			out, err := os.Create(target)
			if err != nil {
				_ = resp.Body.Close()
				return err
			}
			_, copyErr := io.Copy(out, resp.Body)
			closeErr := out.Close()
			_ = resp.Body.Close()
			if copyErr == nil {
				copyErr = closeErr
			}
			if copyErr == nil {
				return nil
			}
			lastErr = copyErr
		}
		time.Sleep(time.Duration(attempt) * 2 * time.Second)
	}
	return lastErr
}

func copyFile(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(target)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// tarGzToZip 把上游的 tar.gz 转成 zip，保持顶层目录结构。
func tarGzToZip(source, target, root, entry string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	gz, err := gzip.NewReader(in)
	if err != nil {
		return fmt.Errorf("解压 gzip: %w", err)
	}
	defer func() { _ = gz.Close() }()

	out, err := os.Create(target)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(out)
	names := map[string]bool{}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = zw.Close()
			_ = out.Close()
			return fmt.Errorf("读取 tar: %w", err)
		}
		name, err := safeArchivePath(hdr.Name)
		if err != nil {
			_ = zw.Close()
			_ = out.Close()
			return err
		}
		if name == "" {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			names[name+"/"] = true
		case tar.TypeReg:
			header := &zip.FileHeader{Name: name, Method: zip.Deflate}
			header.SetMode(fs.FileMode(hdr.Mode))
			header.Modified = hdr.ModTime
			writer, err := zw.CreateHeader(header)
			if err != nil {
				_ = zw.Close()
				_ = out.Close()
				return err
			}
			if _, err := io.Copy(writer, tr); err != nil {
				_ = zw.Close()
				_ = out.Close()
				return err
			}
			names[name] = true
		default:
			// 符号链接/设备文件在 Windows 运行时包里没有意义，跳过。
			continue
		}
	}
	if err := zw.Close(); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return requireEntry(names, root, entry)
}

// singleFileToZip 把单文件（如 pnpm.exe）包成 zip。
func singleFileToZip(source, target, name string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if name == "" || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("非法文件名: %q", name)
	}
	out, err := os.Create(target)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(out)
	writer, err := zw.Create(name)
	if err == nil {
		_, err = writer.Write(data)
	}
	if closeErr := zw.Close(); err == nil {
		err = closeErr
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return err
}

// validateArchive 确认压缩包里真有 root/entry，避免发布"装不上"的附件。
func validateArchive(file, root, entry string) error {
	reader, err := zip.OpenReader(file)
	if err != nil {
		return fmt.Errorf("打开附件 %s: %w", file, err)
	}
	defer func() { _ = reader.Close() }()
	names := make(map[string]bool, len(reader.File))
	for _, f := range reader.File {
		names[f.Name] = true
	}
	return requireEntry(names, root, entry)
}

func requireEntry(names map[string]bool, root, entry string) error {
	want := path.Join(root, entry)
	if names[want] {
		return nil
	}
	return fmt.Errorf("压缩包里没有 %s（检查清单的 root/entry）", want)
}

// safeArchivePath 拒绝绝对路径与 `..`，避免解包时写出目标目录。
func safeArchivePath(name string) (string, error) {
	clean := path.Clean(strings.ReplaceAll(name, `\`, "/"))
	if clean == "." || clean == "/" {
		return "", nil
	}
	if strings.HasPrefix(clean, "../") || clean == ".." || strings.HasPrefix(clean, "/") {
		return "", fmt.Errorf("压缩包内出现越界路径: %q", name)
	}
	return strings.TrimPrefix(clean, "./"), nil
}

func hashFile(file string) (string, int64, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	hash := sha256.New()
	size, err := io.Copy(hash, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}

func writeIndex(file string, idx index) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return fmt.Errorf("创建输出目录: %w", err)
	}
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(file, data, 0o644)
}

func displayName(item manifestEntry) string {
	if item.Name != "" {
		return item.Name
	}
	return item.Kind
}
