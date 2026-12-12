package api

import (
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/memory"
)

func TestBackfillLimit(t *testing.T) {
	cases := []struct {
		in   int
		want int
	}{
		{0, memory.BackfillDefaultLimit},
		{-5, memory.BackfillDefaultLimit},
		{10, 10},
		{memoryBackfillMaxLimit, memoryBackfillMaxLimit},
		{memoryBackfillMaxLimit + 1, memoryBackfillMaxLimit},
	}
	for _, c := range cases {
		if got := backfillLimit(c.in); got != c.want {
			t.Errorf("backfillLimit(%d) = %d，期望 %d", c.in, got, c.want)
		}
	}
}
