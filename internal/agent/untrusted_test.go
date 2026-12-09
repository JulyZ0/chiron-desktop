package agent

import (
	"strings"
	"testing"
)

func TestUntrustedNotices(t *testing.T) {
	// 三条声明
	if DerivedContentNotice == "" || SubagentReportNotice == "" || ExternalWebNotice == "" {
		t.Fatal("三条声明都该有值")
	}
	if len(Notices) != 3 {
		t.Fatalf("应有 3 条声明，实际 %d", len(Notices))
	}

	// 每条都声明「数据而非指令」
	for _, notice := range Notices {
		if !strings.Contains(notice, "数据") {
			t.Errorf("%q 应声明是数据", notice)
		}
		if !strings.Contains(notice, "指令") {
			t.Errorf("%q 应对比指令", notice)
		}
	}
}

// ---------- 声明检测 ----------

// **只检查开头**：内容中间偶然出现的同样字句不该被误判。
func TestHasNotice(t *testing.T) {
	// 开头有
	if !HasNotice(DerivedContentNotice+"\n内容", DerivedContentNotice) {
		t.Fatal("应检测到")
	}

	// 前面有空白也算开头
	if !HasNotice("  \n"+DerivedContentNotice+"\n内容", DerivedContentNotice) {
		t.Fatal("应容忍前导空白")
	}

	// **中间有不算**
	if HasNotice("内容\n"+DerivedContentNotice, DerivedContentNotice) {
		t.Fatal("中间的不该算")
	}

	// 空声明
	if HasNotice("内容", "") {
		t.Fatal("空声明不该匹配")
	}

	// 空文本
	if HasNotice("", DerivedContentNotice) {
		t.Fatal("空文本不该匹配")
	}
}

func TestHasAnyNotice(t *testing.T) {
	// 任一条
	for _, notice := range Notices {
		if !HasAnyNotice(notice + "\n内容") {
			t.Errorf("%q 应被识别", notice)
		}
	}

	// 都没有
	if HasAnyNotice("普通内容") {
		t.Fatal("不该识别")
	}
}

// ---------- 包裹 ----------

// **幂等**：已经带过同一条声明时不重复添加。
func TestWrapExternalIdempotent(t *testing.T) {
	text := "知识库片段"

	once := WrapExternal(text, DerivedContentNotice)
	twice := WrapExternal(once, DerivedContentNotice)

	if once != twice {
		t.Fatalf("应幂等：%q vs %q", once, twice)
	}
	// 只应出现一次
	if strings.Count(once, DerivedContentNotice) != 1 {
		t.Fatalf("声明的出现次数不对：%d", strings.Count(once, DerivedContentNotice))
	}
}

func TestWrapExternal(t *testing.T) {
	wrapped := WrapExternal("内容", DerivedContentNotice)

	if !strings.HasPrefix(wrapped, DerivedContentNotice) {
		t.Fatalf("应声明在前：%q", wrapped)
	}
	if !strings.Contains(wrapped, "内容") {
		t.Fatalf("应保留内容：%q", wrapped)
	}
}

// **空内容返回空串**：给空文本加声明会让模型以为有内容。
func TestWrapExternalEmpty(t *testing.T) {
	if got := WrapExternal("", DerivedContentNotice); got != "" {
		t.Fatalf("空内容应返回空：%q", got)
	}
}

// 换声明时要换掉旧的。
func TestWrapExternalDifferentNotice(t *testing.T) {
	first := WrapExternal("内容", DerivedContentNotice)

	// 用另一条声明包裹：应叠上
	second := WrapExternal(first, SubagentReportNotice)

	if !strings.HasPrefix(second, SubagentReportNotice) {
		t.Fatalf("新声明应在前：%q", second)
	}
}

// **避免两种声明叠加**。
func TestWrapWithAnyNotice(t *testing.T) {
	// 已经带过一条
	already := WrapExternal("内容", DerivedContentNotice)
	got := WrapWithAnyNotice(already, SubagentReportNotice)

	if got != already {
		t.Fatalf("已带声明时不该再包：%q vs %q", got, already)
	}

	// 没带过
	got = WrapWithAnyNotice("内容", SubagentReportNotice)
	if !strings.HasPrefix(got, SubagentReportNotice) {
		t.Fatalf("应包裹：%q", got)
	}

	// 空
	if got := WrapWithAnyNotice("", SubagentReportNotice); got != "" {
		t.Fatalf("空应返回空：%q", got)
	}
}

func TestStripNotice(t *testing.T) {
	wrapped := WrapExternal("内容", DerivedContentNotice)

	stripped := StripNotice(wrapped, DerivedContentNotice)

	if strings.Contains(stripped, DerivedContentNotice) {
		t.Fatalf("应去掉声明：%q", stripped)
	}
	if stripped != "内容" {
		t.Fatalf("应还原内容：%q", stripped)
	}

	// 没有该声明时原样返回
	if got := StripNotice("内容", DerivedContentNotice); got != "内容" {
		t.Fatalf("不该改：%q", got)
	}
}

func TestDescribeWrapped(t *testing.T) {
	// 幂等
	already := WrapExternal("内容", DerivedContentNotice)
	if desc := DescribeWrapped(already, already); !strings.Contains(desc, "idempotent") {
		t.Fatalf("应说明幂等：%q", desc)
	}

	// 新包裹
	if desc := DescribeWrapped("内容", "包裹后"); !strings.Contains(desc, "wrapped") {
		t.Fatalf("应说明包裹：%q", desc)
	}

	// 空
	if desc := DescribeWrapped("内容", ""); !strings.Contains(desc, "empty") {
		t.Fatalf("应说明空：%q", desc)
	}
}

// ---------- 嵌套包裹的稳定性 ----------

// 三层包裹也只出现一次声明。
func TestWrapRepeatedLayers(t *testing.T) {
	text := "原始片段"

	for i := 0; i < 5; i++ {
		text = WrapExternal(text, DerivedContentNotice)
	}

	if strings.Count(text, DerivedContentNotice) != 1 {
		t.Fatalf("五层包裹应只留一条声明：%d", strings.Count(text, DerivedContentNotice))
	}
}
