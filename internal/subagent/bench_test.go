package subagent

import (
	"strings"
	"testing"
)

var benchRedacted string

func BenchmarkRedactText(b *testing.B) {
	text := strings.Repeat(
		"Authorization: Bearer abcdefghijklmnopqrstuvwxyz password=hunter2hunter2 "+
			"sk-abcdefghijklmnopqrstuvwxyz\n", 20)
	b.ReportAllocs()
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchRedacted, _ = RedactText(text, nil, nil)
	}
}
