// Package textlimit 提供「按字节限制但保持 UTF-8 完整」的文本截断。
//
// 这个包存在的理由：本仓有 8 处需要「截到 N 字节」的场景，其中 6 处
// 直接用了 `s[:limit]`，会在多字节字符中间切断，产生**非法 UTF-8**。
//
// 非法 UTF-8 的后果不是崩溃而是**静默的数据损坏**：JSON 序列化会把
// 坏字节替换成替换字符（U+FFFD），日志里出现乱码，而数据库可能直接
// 拒绝写入。
//
// 为什么按字节而不是按字符：这些场景的上限来自**字节配额**（日志行
// 长度、HTTP 头大小、数据库列宽）。按字符截会让一个含中文的字符串
// 超配额三倍。
package textlimit

import "unicode/utf8"

// Bytes 按字节截断文本，但不切断多字节字符。
//
// **两步**：
//
//  1. `limit <= 0` 或已经够短 → 原样返回
//  2. 按字节切，然后**逐个字节回退到合法边界**
//
// 回退最多 3 次：UTF-8 最长 4 字节，切在一个 4 字节字符的第 1 字节后
// 需要退 1 次；切在第 3 字节后需要退 3 次。
//
// 结果保证：`len(结果) <= limit` 且 `utf8.ValidString(结果)`。
// **代价是可能比 limit 少 1–3 字节**——那比产生坏数据好。
func Bytes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(text) <= limit {
		return text
	}

	cut := text[:limit]
	// **逐个字节回退到合法边界**
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

// BytesWithSuffix 按字节截断并附加后缀。
//
// 与 `Bytes` 的区别：**后缀的长度计入 `limit`**。所以
// `BytesWithSuffix("很长的文本", 10, "…")` 得到的字符串总字节数
// 不超过 10。
//
// 后缀本身比 `limit` 还长时**只返回后缀**——那是一种退让：调用方
// 明确要求了这个后缀，丢掉它比超限更糟。
func BytesWithSuffix(text string, limit int, suffix string) string {
	if limit <= 0 {
		return ""
	}
	suffixLen := len(suffix)
	if suffixLen >= limit {
		return suffix
	}
	if len(text) <= limit {
		return text
	}
	return Bytes(text, limit-suffixLen) + suffix
}

// Runes 按字符数截断。
//
// 与 `Bytes` 的对照：那个按字节，这个按字符。**用途不同**：
//
//	按字节 → 配额约束（日志行、HTTP 头、数据库列）
//	按字符 → 展示约束（界面上的「最多 50 字」）
//
// 混用两者是最常见的错误：一个 50 字的中文标题按字节算是 150 字节，
// 按字节截成 50 会让标题只剩 16 个字。
func Runes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// RunesWithSuffix 按字符数截断并附加后缀。
//
// **后缀的字符数计入 `limit`**。
func RunesWithSuffix(text string, limit int, suffix string) string {
	if limit <= 0 {
		return ""
	}
	suffixLen := len([]rune(suffix))
	if suffixLen >= limit {
		return suffix
	}
	if len([]rune(text)) <= limit {
		return text
	}
	return Runes(text, limit-suffixLen) + suffix
}

// TrimToBytes 把文本截到不超过 maxBytes，同时不切断字符。
//
// 与 `Bytes` 相同，保留这个别名是为了让调用点的意图更明确：
// 「我要的是字节上限，不是字符数」。
//
// Deprecated: 用 `Bytes`。两个名字做同一件事只会让读者犹豫。
func TrimToBytes(text string, maxBytes int) string {
	return Bytes(text, maxBytes)
}
