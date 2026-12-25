package service

import (
	"fmt"
	"strings"
)

// unifiedDiff produces a compact line diff between two brain page versions.
// Brain texts are bounded to at most 8 KiB, so standard LCS stays small;
// a cell guard keeps adversarial many-line inputs fast and bounded.
func unifiedDiff(beforeTitle, beforeBody, afterTitle, afterBody string) string {
	var b strings.Builder
	if beforeTitle != afterTitle {
		if beforeTitle != "" {
			fmt.Fprintf(&b, "- title: %s\n", beforeTitle)
		}
		if afterTitle != "" {
			fmt.Fprintf(&b, "+ title: %s\n", afterTitle)
		}
	}
	oldLines := splitDiffLines(beforeBody)
	newLines := splitDiffLines(afterBody)
	if len(oldLines) == 0 && len(newLines) == 0 {
		return strings.TrimSuffix(b.String(), "\n")
	}

	const maxLCSCells = 250_000
	if len(oldLines)*len(newLines) > maxLCSCells {
		for _, l := range oldLines {
			fmt.Fprintf(&b, "-%s\n", l)
		}
		for _, l := range newLines {
			fmt.Fprintf(&b, "+%s\n", l)
		}
		return strings.TrimSuffix(b.String(), "\n")
	}

	// Trim matching prefix and suffix so unchanged text adds no matrix cost.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd, newEnd := len(oldLines), len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}
	if prefix == len(oldLines) && prefix == len(newLines) {
		return strings.TrimSuffix(b.String(), "\n")
	}

	a := oldLines[prefix:oldEnd]
	c := newLines[prefix:newEnd]
	dp := make([][]int, len(a)+1)
	for i := range dp {
		dp[i] = make([]int, len(c)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(c) - 1; j >= 0; j-- {
			if a[i] == c[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	if prefix > 0 {
		fmt.Fprintf(&b, "@@ -%d +%d @@\n", prefix+1, prefix+1)
	} else {
		b.WriteString("@@ -1 +1 @@\n")
	}
	if prefix > 0 {
		fmt.Fprintf(&b, " %s\n", oldLines[prefix-1])
	}
	i, j := 0, 0
	for i < len(a) && j < len(c) {
		switch {
		case a[i] == c[j]:
			fmt.Fprintf(&b, " %s\n", a[i])
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			fmt.Fprintf(&b, "-%s\n", a[i])
			i++
		default:
			fmt.Fprintf(&b, "+%s\n", c[j])
			j++
		}
	}
	for ; i < len(a); i++ {
		fmt.Fprintf(&b, "-%s\n", a[i])
	}
	for ; j < len(c); j++ {
		fmt.Fprintf(&b, "+%s\n", c[j])
	}
	if oldEnd < len(oldLines) {
		fmt.Fprintf(&b, " %s\n", oldLines[oldEnd])
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}
