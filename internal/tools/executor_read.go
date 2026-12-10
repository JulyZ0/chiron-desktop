package tools

import (
	"fmt"
	"os"
	"strings"
)

// read_file：按窗口读取文本文件。
//
// 与 Python `core.read_file` 的**逐字段对齐点**：
//
//	窗口参数      offset 起始行、limit 行数（默认 2000）
//	单行裁剪      超过 500 字符截断并附 `… [line truncated: N chars total]`
//	字节预算      累计 64 KiB（成本 = UTF-8 字节数 + 1），超了停在整行边界
//	truncated     = 窗口本身还有更多 或 撞到字节预算
//	trailer       两种文案不同（"byte budget reached" vs "more lines below"），
//	              都带 next_offset，模型据此翻页
//
// 输出：{path,total_lines,offset,limit,truncated,content}

// readFile 读取一个文本文件窗口。
func (e *Executor) readFile(rel string, offset, limit int) (map[string]any, error) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = ReadFileDefaultLimit
	}

	target, err := e.Resolve(rel)
	if err != nil {
		if err == ErrPathEscapes {
			return map[string]any{"error": ErrPathEscapes.Error()}, nil
		}
		return nil, err
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		// 与 Python 同形：错误进结果对象，不返回 Go 错误。
		return map[string]any{"error": err.Error()}, nil
	}

	// 记录指纹：之后的 write_file 会拿它做冲突检测。
	e.guard.Observe(target)

	lines := splitLines(string(raw))
	total := len(lines)
	start := offset
	if start > total {
		start = total
	}
	end := start + limit
	if end > total {
		end = total
	}
	window := lines[start:end]

	kept := make([]string, 0, len(window))
	used := 0
	byteCapped := false
	for _, line := range window {
		clipped := clipLine(line, ReadFileMaxLineChars)
		cost := len(clipped) + 1
		if len(kept) > 0 && used+cost > ReadFileMaxBytes {
			byteCapped = true
			break
		}
		kept = append(kept, clipped)
		used += cost
	}

	content := strings.Join(kept, "\n")
	truncated := end < total || byteCapped
	if truncated {
		nextOffset := start + len(kept)
		if byteCapped {
			content = fmt.Sprintf("%s\n[byte budget reached: this window stopped at %d bytes; pass offset=%d to continue]",
				content, ReadFileMaxBytes, nextOffset)
		} else {
			content = fmt.Sprintf("%s\n[more lines below; pass offset=%d to continue]", content, nextOffset)
		}
	}

	return map[string]any{
		"path":        filepathSlash(rel),
		"total_lines": total,
		"offset":      start,
		"limit":       limit,
		"truncated":   truncated,
		"content":     content,
	}, nil
}

// clipLine 裁剪过长的一行，并附上原始字符数。
//
// 用**字符**而不是字节计数：模型看到的是字符，中文按字节算会提前截断半行。
func clipLine(line string, maxChars int) string {
	runes := []rune(line)
	if len(runes) <= maxChars {
		return line
	}
	return fmt.Sprintf("%s… [line truncated: %d chars total]", string(runes[:maxChars]), len(runes))
}

// splitLines 按行切分，兼容 CRLF。
//
// Python 的 `splitlines()` 会同时处理 `\r\n` / `\n` / `\r`；这里覆盖
// 前两种（纯 `\r` 换行在 Windows/Unix 文本里都极罕见），并去掉行尾 `\r`。
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	raw := strings.Split(text, "\n")
	// 末尾换行会多切出一个空串，Python 的 splitlines 不会。
	if len(raw) > 0 && raw[len(raw)-1] == "" {
		raw = raw[:len(raw)-1]
	}
	lines := make([]string, len(raw))
	for i, line := range raw {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

// filepathSlash 把路径统一成 POSIX 风格（结果里的 path 字段）。
func filepathSlash(p string) string {
	if p == "" {
		return "."
	}
	return strings.ReplaceAll(p, "\\", "/")
}
