package api

type DiffKind string

const (
	DiffSame DiffKind = "same"
	DiffAdd  DiffKind = "add"
	DiffDel  DiffKind = "del"
)

type DiffLine struct {
	Kind DiffKind `json:"kind"`
	Text string   `json:"text"`
}

type PlanDiff struct {
	Lines     []DiffLine `json:"lines"`
	Added     int        `json:"added"`
	Removed   int        `json:"removed"`
	Truncated bool       `json:"truncated"`
}

const maxDiffLines = 2000

func splitPlanLines(s string) []string {
	if s == "" {
		return nil
	}
	out := make([]string, 0, 16)
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, trimCR(s[start:i]))
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, trimCR(s[start:]))
	}
	return out
}

func trimCR(s string) string {
	if n := len(s); n > 0 && s[n-1] == '\r' {
		return s[:n-1]
	}
	return s
}

func diffPlans(oldText, newText string) PlanDiff {
	oldLines, newLines := splitPlanLines(oldText), splitPlanLines(newText)
	if len(oldLines) > maxDiffLines || len(newLines) > maxDiffLines {
		return wholeRewrite(oldLines, newLines)
	}
	return lcsDiff(oldLines, newLines)
}

func wholeRewrite(oldLines, newLines []string) PlanDiff {
	diff := PlanDiff{Truncated: true}
	for _, line := range oldLines {
		diff.Lines = append(diff.Lines, DiffLine{Kind: DiffDel, Text: line})
		diff.Removed++
	}
	for _, line := range newLines {
		diff.Lines = append(diff.Lines, DiffLine{Kind: DiffAdd, Text: line})
		diff.Added++
	}
	return diff
}

func lcsDiff(oldLines, newLines []string) PlanDiff {
	n, m := len(oldLines), len(newLines)
	dp := make([][]int32, n+1)
	for i := range dp {
		dp[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	diff := PlanDiff{Lines: make([]DiffLine, 0, n+m)}
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case oldLines[i] == newLines[j]:
			diff.Lines = append(diff.Lines, DiffLine{Kind: DiffSame, Text: oldLines[i]})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			diff.Lines = append(diff.Lines, DiffLine{Kind: DiffDel, Text: oldLines[i]})
			diff.Removed++
			i++
		default:
			diff.Lines = append(diff.Lines, DiffLine{Kind: DiffAdd, Text: newLines[j]})
			diff.Added++
			j++
		}
	}
	for ; i < n; i++ {
		diff.Lines = append(diff.Lines, DiffLine{Kind: DiffDel, Text: oldLines[i]})
		diff.Removed++
	}
	for ; j < m; j++ {
		diff.Lines = append(diff.Lines, DiffLine{Kind: DiffAdd, Text: newLines[j]})
		diff.Added++
	}
	return diff
}
