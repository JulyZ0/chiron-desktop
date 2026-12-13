package tools

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// 内置工具目录。
//
// 数据来源：`catalog.json`（由 `scripts/gen_tool_catalog.py` 从 Python 侧的
// AST 基线生成）。这里只做三件事：解析、校验、按 OpenAI 工具格式输出。
//
// **为什么现在就落这一层**：`/v1/tools` 是 16 条仍转发给引擎的路径之一。
// 切换它需要 Go 侧先有「工具是什么」的事实来源；执行器可以晚一步接，
// 但描述符（名字/描述/参数 schema）必须先与 Python 对齐——否则切完
// 模型看到的工具表会悄悄变化，这是最难发现的一类回归。

// ToolSource 是工具来源。与 Python 侧 `SOURCE_BUILTIN` 等常量一致。
const (
	ToolSourceBuiltin = "builtin"
	// ToolSourceDeployment 是用户部署的扩展（Python: extensions.py）。
	ToolSourceDeployment = "deployment"
	// ToolSourceSkill 是技能池注册的工具（Python: pool.py）。
	ToolSourceSkill = "skill"
)

// ToolDef 是一个工具定义。
type ToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	Source      string          `json:"source"`
}

// catalogFile 是 catalog.json 的结构。
type catalogFile struct {
	GeneratedFrom string    `json:"generatedFrom"`
	Count         int       `json:"count"`
	Tools         []ToolDef `json:"tools"`
}

//go:embed catalog.json
var catalogJSON []byte

var (
	catalogOnce sync.Once
	catalogList []ToolDef
	catalogErr  error
	catalogBy   map[string]ToolDef
)

// loadCatalog 解析并校验内置目录（只做一次）。
//
// 校验项刻意严格：名字非空且唯一、parameters 是合法 JSON 对象。
// 目录是构建期产物，坏数据应该在第一次调用时**立刻暴露**，
// 而不是在模型调用时才变成一条莫名奇妙的工具错误。
func loadCatalog() {
	var parsed catalogFile
	if err := json.Unmarshal(catalogJSON, &parsed); err != nil {
		catalogErr = fmt.Errorf("内置工具目录不是合法 JSON：%w", err)
		return
	}
	byName := make(map[string]ToolDef, len(parsed.Tools))
	list := make([]ToolDef, 0, len(parsed.Tools))
	for _, def := range parsed.Tools {
		if def.Name == "" {
			catalogErr = errors.New("内置工具目录里有空名字")
			return
		}
		if _, dup := byName[def.Name]; dup {
			catalogErr = fmt.Errorf("内置工具目录里名字重复：%s", def.Name)
			return
		}
		if len(def.Parameters) == 0 {
			def.Parameters = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		var probe map[string]any
		if err := json.Unmarshal(def.Parameters, &probe); err != nil {
			catalogErr = fmt.Errorf("工具 %s 的 parameters 不是 JSON 对象：%w", def.Name, err)
			return
		}
		if def.Source == "" {
			def.Source = ToolSourceBuiltin
		}
		byName[def.Name] = def
		list = append(list, def)
	}
	// Go 侧新增工具（不在 Python AST 快照里）：与基线工具走同一套校验。
	// 基线测试只校验 baseline → Go 的单向覆盖，追加不会冲突。
	for _, def := range extraToolDefs {
		if def.Name == "" {
			catalogErr = errors.New("内置工具目录里有空名字")
			return
		}
		if _, dup := byName[def.Name]; dup {
			catalogErr = fmt.Errorf("内置工具目录里名字重复：%s", def.Name)
			return
		}
		if len(def.Parameters) == 0 {
			def.Parameters = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		var probe map[string]any
		if err := json.Unmarshal(def.Parameters, &probe); err != nil {
			catalogErr = fmt.Errorf("工具 %s 的 parameters 不是 JSON 对象：%w", def.Name, err)
			return
		}
		if def.Source == "" {
			def.Source = ToolSourceBuiltin
		}
		byName[def.Name] = def
		list = append(list, def)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	catalogList = list
	catalogBy = byName
}

// Catalog 返回内置工具定义（按名字排序，副本）。
func Catalog() ([]ToolDef, error) {
	catalogOnce.Do(loadCatalog)
	if catalogErr != nil {
		return nil, catalogErr
	}
	out := make([]ToolDef, len(catalogList))
	for index, def := range catalogList {
		out[index] = withSchemaOverride(def)
	}
	return out, nil
}

// LookupTool 按名字取一个内置工具。
func LookupTool(name string) (ToolDef, bool) {
	catalogOnce.Do(loadCatalog)
	if catalogErr != nil {
		return ToolDef{}, false
	}
	def, ok := catalogBy[name]
	if ok {
		def = withSchemaOverride(def)
	}
	return def, ok
}

// OpenAITool 是 `/v1/tools` 的单条输出。
//
// 字段与 Python 的 `registry.to_openai_tools()` 一致：
// `type` + `source` + `function{name,description,parameters}`。
// `source` 是 Python 侧扩展字段（非 OpenAI 官方），前端用它区分来源。
type OpenAITool struct {
	Type     string         `json:"type"`
	Source   string         `json:"source"`
	Function OpenAIFunction `json:"function"`
}

// OpenAIFunction 是 function 子对象。
type OpenAIFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// ToOpenAITools 把内置目录转成 `/v1/tools` 的形状。
//
// **只输出可路由的工具**：目录里仍有引擎退场后留下的声明（speech_to_text、
// browser_*、skill_* …），把它们发给模型等于让它调用不存在的实现。
// 完整目录仍可通过 `Catalog()` 读取（管理面展示用）。
//
// deployment（用户扩展）与 skill（技能池）在 Python 侧是运行时注册的，
// Go 侧要等对应能力落地后合并进来。
func ToOpenAITools() ([]OpenAITool, error) {
	defs, err := Catalog()
	if err != nil {
		return nil, err
	}
	defs = RoutableToolDefs(defs)
	out := make([]OpenAITool, 0, len(defs))
	for _, def := range defs {
		out = append(out, OpenAITool{
			Type:   "function",
			Source: def.Source,
			Function: OpenAIFunction{
				Name:        def.Name,
				Description: def.Description,
				Parameters:  def.Parameters,
			},
		})
	}
	return out, nil
}
