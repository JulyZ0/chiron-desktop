package runtime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// 需求探测（见 docs/plans.md §5.5）。
//
// 原则：**以项目证据为准，不以用户偏好为准**。人类开发者用 nvm 是因为"我喜欢 22"，
// agent 用 3.12 是因为项目声明要 3.12。所以这里的每个结果都必须带 `Source`
// （来自哪个文件哪一行），否则 `runtime_required` 事件无法回答"为什么要装这个版本"。

// Detected 是一条探测到的运行时需求。
type Detected struct {
	Kind Kind
	// Constraint 是版本约束原文（`3.12` / `>=20` / `^22.11.0`）。
	Constraint string
	// Source 是证据来源（相对路径 + 字段名），会显示给用户。
	Source string
	// Explicit 表示来自 `.chiron/runtimes.json`（显式声明，优先级最高）。
	Explicit bool
}

// 探测用到的文件名与字段名（集中在这里，便于文档与测试对齐）。
const (
	filePythonVersion  = ".python-version"
	fileNodeVersion    = ".nvmrc"
	fileNodeVersionAlt = ".node-version"
	filePackageJSON    = "package.json"
	filePyProject      = "pyproject.toml"
	fileJavaVersion    = ".java-version"
	filePomXML         = "pom.xml"
	fileGradle         = "build.gradle"
	fileGradleKTS      = "build.gradle.kts"
	fileChironRuntimes = "runtimes.json"
	chironDirName      = ".chiron"
)

// DetectRequirements 在项目根目录里探测运行时需求。
//
// 返回顺序：显式声明优先，其次按 kind 固定次序（Python → Node → JDK）。
// 同一 kind 出现多条时**保留优先级最高的第一条**（显式 > 语言专属文件 > 包清单）。
func DetectRequirements(root string) []Detected {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		return nil
	}
	var detected []Detected

	explicit := detectExplicitRequirements(trimmed)
	if len(explicit) > 0 {
		detected = append(detected, explicit...)
	}

	python := detectPythonRequirement(trimmed)
	node := detectNodeRequirement(trimmed)
	jdk := detectJDKRequirement(trimmed)

	for _, item := range []*Detected{python, node, jdk} {
		if item == nil {
			continue
		}
		if hasKind(explicit, item.Kind) {
			continue
		}
		detected = append(detected, *item)
	}
	return detected
}

// detectPythonRequirement 依次看 .python-version、pyproject.toml。
func detectPythonRequirement(root string) *Detected {
	if value, ok := readTrimmedFile(filepath.Join(root, filePythonVersion)); ok && value != "" {
		return &Detected{
			Kind: KindPython, Constraint: normalizeConstraintText(value),
			Source: filePythonVersion,
		}
	}
	if raw, ok := readTrimmedFile(filepath.Join(root, filePyProject)); ok {
		if value := matchRegexp(pyProjectPythonPattern, raw); value != "" {
			return &Detected{
				Kind: KindPython, Constraint: normalizeConstraintText(value),
				Source: filePyProject + "#requires-python",
			}
		}
	}
	return nil
}

// detectNodeRequirement 依次看 .nvmrc、.node-version、package.json#engines.node。
func detectNodeRequirement(root string) *Detected {
	for _, name := range []string{fileNodeVersion, fileNodeVersionAlt} {
		if value, ok := readTrimmedFile(filepath.Join(root, name)); ok && value != "" {
			// `.nvmrc` 可能写成 `v22.11.0` 或 `lts/*`。
			cleaned := strings.TrimPrefix(strings.TrimSpace(value), "v")
			if strings.HasPrefix(cleaned, "lts") {
				cleaned = "lts"
			}
			return &Detected{Kind: KindNode, Constraint: cleaned, Source: name}
		}
	}
	if raw, ok := readTrimmedFile(filepath.Join(root, filePackageJSON)); ok {
		var pkg struct {
			Engines struct {
				Node string `json:"node"`
			} `json:"engines"`
		}
		if err := json.Unmarshal([]byte(raw), &pkg); err == nil {
			if value := strings.TrimSpace(pkg.Engines.Node); value != "" {
				return &Detected{
					Kind: KindNode, Constraint: firstConstraintToken(value),
					Source: filePackageJSON + "#engines.node",
				}
			}
		}
	}
	return nil
}

// detectJDKRequirement 依次看 .java-version、pom.xml、build.gradle(.kts)。
func detectJDKRequirement(root string) *Detected {
	if value, ok := readTrimmedFile(filepath.Join(root, fileJavaVersion)); ok && value != "" {
		return &Detected{Kind: KindJDK, Constraint: normalizeConstraintText(value), Source: fileJavaVersion}
	}
	if raw, ok := readTrimmedFile(filepath.Join(root, filePomXML)); ok {
		for _, pattern := range []*regexp.Regexp{pomReleasePattern, pomSourcePattern} {
			if value := matchRegexp(pattern, raw); value != "" {
				return &Detected{
					Kind: KindJDK, Constraint: normalizeConstraintText(value),
					Source: filePomXML,
				}
			}
		}
	}
	for _, name := range []string{fileGradleKTS, fileGradle} {
		if raw, ok := readTrimmedFile(filepath.Join(root, name)); ok {
			for _, pattern := range []*regexp.Regexp{gradleLanguageVersionPattern, gradleCompatibilityPattern} {
				if value := matchRegexp(pattern, raw); value != "" {
					// `1.8` 是 Java 8 的旧写法（Gradle 的 sourceCompatibility）。
					if value == "1.8" {
						value = "8"
					}
					return &Detected{
						Kind: KindJDK, Constraint: normalizeConstraintText(value), Source: name,
					}
				}
			}
		}
	}
	return nil
}

// detectExplicitRequirements 读 `.chiron/runtimes.json`（最高优先级）。
//
// 格式：
//
//	{"runtimes": {"python": "3.12.9", "node": ">=20", "jdk": "21"}}
func detectExplicitRequirements(root string) []Detected {
	path := filepath.Join(root, chironDirName, fileChironRuntimes)
	raw, ok := readTrimmedFile(path)
	if !ok || raw == "" {
		return nil
	}
	var file struct {
		Runtimes map[string]string `json:"runtimes"`
	}
	if err := json.Unmarshal([]byte(raw), &file); err != nil {
		// 显式配置写坏了要报给用户看，但不能因此让整个探测失败——
		// 由调用方通过 ValidateExplicitConfig 单独报告。
		return nil
	}
	// 按固定的 kind 次序排（Python → Node → JDK → uv），
	// 而不是按字母序：字母序会让 node 排到 python 前面，
	// 同一个项目在不同机器上的 PATH 顺序就不可预测了（S5 要求确定性）。
	kinds := make([]string, 0, len(file.Runtimes))
	for key := range file.Runtimes {
		kinds = append(kinds, key)
	}
	sort.Slice(kinds, func(a, b int) bool {
		return kindOrder(kinds[a]) < kindOrder(kinds[b])
	})

	var out []Detected
	for _, key := range kinds {
		kind, err := ParseKind(key)
		if err != nil {
			continue
		}
		value := strings.TrimSpace(file.Runtimes[key])
		if value == "" {
			continue
		}
		out = append(out, Detected{
			Kind: kind, Constraint: value,
			Source:   filepath.ToSlash(filepath.Join(chironDirName, fileChironRuntimes)) + "#" + key,
			Explicit: true,
		})
	}
	return out
}

// ValidateExplicitConfig 单独校验 `.chiron/runtimes.json`，便于把写坏的情况报出来。
//
// 与 `detectExplicitRequirements` 分开：探测要"尽量给出结果"，
// 而配置校验要"明确报告错误"——两件事混在一起会让错误静默。
func ValidateExplicitConfig(root string) error {
	path := filepath.Join(root, chironDirName, fileChironRuntimes)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var file struct {
		Runtimes map[string]string `json:"runtimes"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return err
	}
	for key, value := range file.Runtimes {
		if _, kindErr := ParseKind(key); kindErr != nil {
			return kindErr
		}
		if strings.TrimSpace(value) == "" {
			continue
		}
		if _, constraintErr := ParseConstraint(value); constraintErr != nil {
			return constraintErr
		}
	}
	return nil
}

// hasKind 判断某 kind 是否已在列表里。
func hasKind(items []Detected, kind Kind) bool {
	for _, item := range items {
		if item.Kind == kind {
			return true
		}
	}
	return false
}

// normalizeConstraintText 把常见写法归一化。
//
// 处理三种真实世界里会遇到的表达：
//
//	`v22.11.0` / `=3.12`        去掉前缀
//	`3.12.9b1` / `3.12-rc1`     去掉预发布尾巴（我们只装正式版）
//	`>=3.11,<4` / `>=20 <21`    取第一个条件（我们只支持单约束）
func normalizeConstraintText(value string) string {
	trimmed := strings.TrimSpace(value)
	trimmed = strings.TrimPrefix(trimmed, "=")
	trimmed = strings.TrimPrefix(trimmed, "v")
	if index := strings.IndexAny(trimmed, " \t,"); index > 0 {
		trimmed = trimmed[:index]
	}
	// 去掉预发布后缀：`3.12.9b1` → `3.12.9`
	if match := preReleasePattern.FindStringSubmatch(trimmed); match != nil {
		trimmed = match[1]
	}
	return strings.TrimSpace(trimmed)
}

// firstConstraintToken 取复合约束里的第一个条件（`>=18 <21` → `>=18`）。
func firstConstraintToken(value string) string {
	fields := strings.Fields(strings.TrimSpace(value))
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// readTrimmedFile 读文件并去空白；不存在返回 false。
func readTrimmedFile(path string) (string, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(raw)), true
}

// matchRegexp 返回第一个捕获组。
func matchRegexp(pattern *regexp.Regexp, text string) string {
	match := pattern.FindStringSubmatch(text)
	if match == nil || len(match) < 2 {
		return ""
	}
	return strings.TrimSpace(match[1])
}

// 各文件格式的匹配模式。刻意宽松：宁可匹配到并且解析失败（报错可见），
// 也不要因为格式微调就静默探测不到。
var (
	pyProjectPythonPattern       = regexp.MustCompile(`(?m)^\s*requires-python\s*=\s*["']([^"']+)["']`)
	pomReleasePattern            = regexp.MustCompile(`<release>\s*([0-9][0-9._]*)</release>`)
	pomSourcePattern             = regexp.MustCompile(`<maven\.compiler\.(?:source|release)>\s*([0-9][0-9._]*)</maven\.compiler\.(?:source|release)>`)
	gradleLanguageVersionPattern = regexp.MustCompile(`JavaLanguageVersion\.of\(\s*([0-9]+)\s*\)`)
	gradleCompatibilityPattern   = regexp.MustCompile(`sourceCompatibility\s*=\s*(?:JavaVersion\.VERSION_)?["']?([0-9._]+)["']?`)
	preReleasePattern            = regexp.MustCompile(`^([0-9][0-9.]*)[a-zA-Z].*$`)
)

// kindOrder 是 PATH 拼装与探测结果的固定次序。
//
// Python 在最前：它是最常见的脚本/测试入口；JDK 在最后（构建最重、最少被逐条执行）。
func kindOrder(raw string) int {
	kind, err := ParseKind(raw)
	if err != nil {
		return 99
	}
	switch kind {
	case KindPython:
		return 0
	case KindNode:
		return 1
	case KindJDK:
		return 2
	case KindUV:
		return 3
	}
	return 99
}
