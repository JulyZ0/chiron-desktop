package plugins

import (
	"os"
	"path/filepath"
	"strings"
)

// UserZcodeRoot 返回用户安装插件的根目录。
//
// 与内置根分开：内置包随安装包分发、只读；用户安装的包写在
// PluginDataDir 下，升级应用不会覆盖。
func UserZcodeRoot() string {
	return filepath.Join(PluginDataDir(), "zcode-plugins")
}

// ZcodeRoots 返回用户根与内置根（去重、存在才返回）。
//
// 用户根在前：同名包由用户安装的版本优先。安装器会拒绝同名
// 重复安装，但内置包与用户包同名时仍需一个明确顺序。
func ZcodeRoots() []string {
	candidates := []string{UserZcodeRoot(), ResolveZcodeRoot()}
	seen := make(map[string]bool, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || seen[candidate] {
			continue
		}
		seen[candidate] = true
		info, err := os.Stat(candidate)
		if err != nil || !info.IsDir() {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

// LoadAllZcodePackages 合并多个插件根，按包名去重。
func LoadAllZcodePackages(options ZcodeVerifyOptions) []ZcodePackage {
	seen := make(map[string]bool)
	out := make([]ZcodePackage, 0, 16)
	for _, root := range ZcodeRoots() {
		for _, pkg := range LoadZcodePackages(root, options) {
			if seen[pkg.Name] {
				continue
			}
			seen[pkg.Name] = true
			out = append(out, pkg)
		}
	}
	return out
}

// AllEnabledZcodeSkillRoots 合并所有根下的技能目录。
func AllEnabledZcodeSkillRoots() []string {
	seen := make(map[string]bool)
	out := make([]string, 0, 16)
	for _, root := range ZcodeRoots() {
		for _, skills := range EnabledZcodeSkillRoots(root) {
			if seen[skills] {
				continue
			}
			seen[skills] = true
			out = append(out, skills)
		}
	}
	return out
}

// AllZcodeCommands 合并所有根下的命令，按命令名去重。
func AllZcodeCommands() []ZcodeCommand {
	seen := make(map[string]bool)
	out := make([]ZcodeCommand, 0, 32)
	for _, root := range ZcodeRoots() {
		for _, command := range LoadZcodeCommands(root) {
			if seen[command.Name] {
				continue
			}
			seen[command.Name] = true
			out = append(out, command)
		}
	}
	return out
}

// AllZcodeCommandDescriptors 合并所有根下的命令描述。
func AllZcodeCommandDescriptors() []map[string]any {
	seen := make(map[string]bool)
	out := make([]map[string]any, 0, 32)
	for _, root := range ZcodeRoots() {
		for _, item := range ZcodeCommandDescriptors(root) {
			name, _ := item["name"].(string)
			if name != "" && seen[name] {
				continue
			}
			if name != "" {
				seen[name] = true
			}
			out = append(out, item)
		}
	}
	return out
}
