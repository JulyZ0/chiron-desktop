package runtime

// Profile 是一次解析得到的"要注入什么"的绑定集合（见 docs/plans.md §5.1）。
//
// 它是**多 kind 的向量**：混合语言项目（Python + Node + JDK 同仓库）
// 必须能同时绑定三套运行时。`Runtimes` 的顺序有意义——它决定 PATH 拼装次序。
type Profile struct {
	// Scope 是作用域键：workspace / project-root / global。
	Scope string
	// ScopeID 是作用域标识（project-root 时是根的规范路径）。
	ScopeID string
	// Key 是 env 目录键（ProfileKey 的结果）。
	Key string
	// Runtimes 按声明顺序排列。
	Runtimes []RuntimeRef
}

// RefFor 返回某 kind 的绑定。
func (p Profile) RefFor(kind Kind) (RuntimeRef, bool) {
	for _, ref := range p.Runtimes {
		if ref.Kind == kind {
			return ref, true
		}
	}
	return RuntimeRef{}, false
}

// LockProfileOf 把 Profile 转成锁文件里的作用域描述。
func LockProfileOf(p Profile) LockProfile {
	return LockProfile{ScopeKind: p.Scope, ScopeID: p.ScopeID, Key: p.Key}
}
