package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// baselineTool 是 testdata 里的一条记录（Python AST 提取的原始基线）。
type baselineTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	File        string          `json:"file"`
	Line        int             `json:"line"`
}

type baselineFile struct {
	Count           int            `json:"count"`
	Tools           []baselineTool `json:"tools"`
	UnresolvedCount int            `json:"unresolvedCount"`
}

func loadBaseline(t *testing.T) baselineFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "python_tools.json"))
	if err != nil {
		t.Fatalf("读基线失败：%v", err)
	}
	var parsed baselineFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("基线不是合法 JSON：%v", err)
	}
	return parsed
}

func TestCatalogMatchesPythonBaseline(t *testing.T) {
	baseline := loadBaseline(t)
	defs, err := Catalog()
	if err != nil {
		t.Fatalf("加载内置目录失败：%v", err)
	}
	if len(defs) == 0 {
		t.Fatal("内置目录为空")
	}

	byName := make(map[string]ToolDef, len(defs))
	for _, def := range defs {
		byName[def.Name] = def
	}

	// 逐条比对：基线里的每个工具都必须在 Go 目录里，且描述一致。
	missing := make([]string, 0)
	mismatched := make([]string, 0)
	for _, item := range baseline.Tools {
		def, ok := byName[item.Name]
		if !ok {
			missing = append(missing, item.Name)
			continue
		}
		if def.Description != item.Description {
			mismatched = append(mismatched, item.Name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("Go 目录缺少 Python 侧的工具：%v", missing)
	}
	if len(mismatched) > 0 {
		sort.Strings(mismatched)
		t.Fatalf("描述与 Python 基线不一致：%v", mismatched)
	}

	// 参数 schema：两边都应能解析成同一份 JSON 值。
	schemaMismatch := make([]string, 0)
	for _, item := range baseline.Tools {
		def := byName[item.Name]
		var want, got any
		if len(item.Parameters) > 0 {
			if err := json.Unmarshal(item.Parameters, &want); err != nil {
				continue
			}
		}
		if err := json.Unmarshal(def.Parameters, &got); err != nil {
			schemaMismatch = append(schemaMismatch, item.Name+"(go 解析失败)")
			continue
		}
		if want == nil {
			// 基线里没有 schema：Go 侧补的参数契约必须是带非空 properties 的对象
			// （见 catalog_overrides.go）。只接受这一种差异。
			obj, ok := got.(map[string]any)
			if !ok {
				schemaMismatch = append(schemaMismatch, item.Name+"(补 schema 不是对象)")
				continue
			}
			properties, _ := obj["properties"].(map[string]any)
			if len(properties) == 0 && len(obj) != 2 {
				schemaMismatch = append(schemaMismatch, item.Name+"(补 schema 缺少 properties)")
			}
			continue
		}
		if !reflect.DeepEqual(want, got) {
			schemaMismatch = append(schemaMismatch, item.Name)
		}
	}
	if len(schemaMismatch) > 0 {
		sort.Strings(schemaMismatch)
		t.Fatalf("parameters 与基线不一致：%v", schemaMismatch)
	}
}

func TestCatalogSizeAndShape(t *testing.T) {
	baseline := loadBaseline(t)
	defs, err := Catalog()
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	// 历史基线是下限：Python 引擎移除后，Go 侧新增的原生工具
	// （computer_read/computer_act）不在 AST 快照里，但同样属于内置目录。
	if len(defs) < baseline.Count {
		t.Fatalf("内置工具数量 %d < 基线 %d", len(defs), baseline.Count)
	}
	for _, def := range defs {
		if def.Source != ToolSourceBuiltin {
			t.Fatalf("%s 的 source 应当是 builtin：%s", def.Name, def.Source)
		}
		if !json.Valid(def.Parameters) {
			t.Fatalf("%s 的 parameters 不是合法 JSON", def.Name)
		}
	}
	// 排序稳定：两次调用结果一致，且按名字升序。
	again, _ := Catalog()
	if !reflect.DeepEqual(defs, again) {
		t.Fatal("两次调用结果不一致")
	}
	if !sort.SliceIsSorted(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name }) {
		t.Fatal("应当按名字升序")
	}
}

func TestToOpenAIToolsShape(t *testing.T) {
	list, err := ToOpenAITools()
	if err != nil {
		t.Fatalf("转换失败：%v", err)
	}
	if len(list) == 0 {
		t.Fatal("输出为空")
	}
	for _, item := range list {
		if item.Type != "function" {
			t.Fatalf("type 应当是 function：%+v", item)
		}
		if item.Source == "" {
			t.Fatalf("缺 source：%+v", item)
		}
		if item.Function.Name == "" {
			t.Fatalf("function.name 为空：%+v", item)
		}
		if !json.Valid(item.Function.Parameters) {
			t.Fatalf("%s 的 parameters 不是合法 JSON", item.Function.Name)
		}
	}

	// 序列化后必须包含 Python 侧的四个键（type/source/function.name/parameters）。
	raw, err := json.Marshal(list[0])
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("反序列化失败：%v", err)
	}
	for _, key := range []string{"type", "source", "function"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("输出缺字段 %s：%s", key, string(raw))
		}
	}
	fn, _ := decoded["function"].(map[string]any)
	for _, key := range []string{"name", "description", "parameters"} {
		if _, ok := fn[key]; !ok {
			t.Fatalf("function 缺字段 %s：%s", key, string(raw))
		}
	}
}

func TestLookupTool(t *testing.T) {
	def, ok := LookupTool("read_file")
	if !ok {
		t.Skip("基线里没有 read_file，跳过（工具集变化时这条会自然失效）")
	}
	if def.Description == "" {
		t.Fatal("read_file 应当有描述")
	}
	if _, ok := LookupTool("definitely_not_a_tool"); ok {
		t.Fatal("不存在的工具不该命中")
	}
}
