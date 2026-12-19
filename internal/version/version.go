// Package version 提供唯一的版本号来源。
//
// 背景：不打 ldflags 时 `debug.ReadBuildInfo().Main.Version` 是 Go 的 VCS 伪版本，
// 形如 `v0.0.0-20261214011911-b9cf6bf46c58+dirty`——既不可读，也无法用来比较
// 更新（"最新版本"永远等于自己）。所以构建时必须注入：
//
//	go build -ldflags "-X <pkg>.Version=$(git describe --tags --always --dirty)"
//
// 注入值缺失时才回落到构建信息，再落到 dev。
package version

import (
	"runtime/debug"
	"strings"
)

// 由构建脚本注入（-X）。留空表示未注入。
var (
	Version   = ""
	Commit    = ""
	BuildTime = ""
)

// devVersion 是完全没有信息时的取值。
const devVersion = "dev"

// dirtySuffix 标记"工作区有未提交改动"。
const dirtySuffix = "-dirty"

// Current 返回当前版本号。
//
// 优先级：注入值 > 构建信息主模块版本（且不是 (devel)/空）> dev。
func Current() string {
	if injected := strings.TrimSpace(Version); injected != "" {
		return injected
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if main := strings.TrimSpace(info.Main.Version); main != "" && main != "(devel)" {
			return main
		}
		for _, setting := range info.Settings {
			// 没有 tag 时用提交号兜底，比 "dev" 可追溯。
			if setting.Key == "vcs.revision" {
				if revision := strings.TrimSpace(setting.Value); revision != "" {
					return "0.0.0-" + shortRevision(revision)
				}
			}
		}
	}
	return devVersion
}

// IsDirty 报告构建是否来自"有未提交改动"的工作区。
//
// CI 应当据此拒绝发布——发布脏版本会让"已发布 = 某个未知中间状态"。
func IsDirty() bool {
	if injected := strings.TrimSpace(Version); injected != "" {
		return strings.HasSuffix(injected, dirtySuffix)
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.modified" {
				return setting.Value == "true"
			}
		}
	}
	return false
}

// IsDev 报告这是不是未注入的本地构建。
func IsDev() bool {
	return Current() == devVersion
}

func shortRevision(revision string) string {
	const length = 12
	if len(revision) <= length {
		return revision
	}
	return revision[:length]
}

// Normalize 把版本号归一化成"可解析的点分段"形式。
//
// 构建产物里的版本常常带 git describe 的痕迹，例如
// `V0.261214.01-2-g4acab446-dirty`。semver 解析器不认识这些后缀：
// 要么整段解析失败（于是"当前版本"和任何发布版比较都返回 0 → 永远判已是最新），
// 要么把 `2-g4acab446` 当成 prerelease（于是脏构建永远"比自己的 tag 旧"）。
// 所以比较之前必须先剥掉：去前缀 v/V → 去 `-dirty` → 去 `-<n>-g<hash>`。
//
// 刻意**不动** `+build` 段：semver 规定构建元数据不参与优先级比较，
// 剥掉它只会丢信息（现有 ParseSemver 的测试就依赖它被保留）。
func Normalize(raw string) string {
	version := strings.TrimSpace(raw)
	version = strings.TrimPrefix(strings.TrimPrefix(version, "v"), "V")
	version = strings.TrimSuffix(version, dirtySuffix)
	parts := strings.Split(version, "-")
	if len(parts) >= 3 {
		last := parts[len(parts)-1]
		secondLast := parts[len(parts)-2]
		if strings.HasPrefix(last, "g") && isNumeric(secondLast) {
			version = strings.Join(parts[:len(parts)-2], "-")
		}
	}
	return version
}

func isNumeric(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}
