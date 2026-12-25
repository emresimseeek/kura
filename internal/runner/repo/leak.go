package repo

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/leak"
)

const (
	maxLeakFindings        = 20
	maxLeakFindingsPerFile = 3
)

// LeakError reports that a commit was blocked because added or modified files
// tripped the secret, sensitive-file, or size guard. Error() never echoes values.
type LeakError struct {
	Hits []leak.Finding
}

func (e *LeakError) Error() string {
	return leak.FormatFindings(e.Hits)
}

type changedEntry struct {
	path    string
	newMode string
	newOID  string
}

func (m *Manager) checkTreeLeaks(ctx context.Context, repoPath, parentTree, newTree string, allows []string) error {
	raw, errStr, _, err := m.gitRunBytes(ctx, gitOpts{
		gitDir:    repoPath,
		emptyHome: m.emptyHome,
	}, "diff-tree", "-r", "--no-renames", "-z", parentTree, newTree)
	if err != nil {
		return fmt.Errorf("git diff-tree: %w: %s", err, strings.TrimSpace(errStr))
	}
	entries := parseDiffTreeRaw(raw)
	if len(entries) == 0 {
		return nil
	}

	var hits []leak.Finding
	var needSize []changedEntry
	for _, e := range entries {
		if leak.IsAllowed(e.path, allows) {
			continue
		}
		if kind := leak.CheckPath(e.path); kind != "" {
			hits = append(hits, leak.Finding{Path: e.path, Kind: kind})
			if len(hits) >= maxLeakFindings {
				return &LeakError{Hits: hits}
			}
			continue
		}
		if e.newMode == "160000" {
			continue
		}
		needSize = append(needSize, e)
	}
	if len(needSize) == 0 {
		if len(hits) > 0 {
			return &LeakError{Hits: hits}
		}
		return nil
	}

	var batchIn strings.Builder
	for _, e := range needSize {
		batchIn.WriteString(e.newOID)
		batchIn.WriteByte('\n')
	}
	sizeRaw, errStr, _, err := m.gitRunBytes(ctx, gitOpts{
		gitDir:    repoPath,
		emptyHome: m.emptyHome,
		stdin:     batchIn.String(),
	}, "cat-file", "--batch-check")
	if err != nil {
		return fmt.Errorf("git cat-file --batch-check: %w: %s", err, strings.TrimSpace(errStr))
	}
	sizeLines := strings.Split(strings.TrimRight(string(sizeRaw), "\n"), "\n")
	var toDiff []changedEntry
	for i, e := range needSize {
		if i < len(sizeLines) {
			fields := strings.Fields(sizeLines[i])
			if len(fields) >= 3 && fields[1] != "missing" {
				if sz, parseErr := strconv.ParseInt(fields[2], 10, 64); parseErr == nil {
					if kind := leak.CheckSize(sz); kind != "" {
						hits = append(hits, leak.Finding{Path: e.path, Kind: kind})
						if len(hits) >= maxLeakFindings {
							return &LeakError{Hits: hits}
						}
						continue
					}
				}
			}
		}
		if e.newMode == "120000" {
			continue
		}
		toDiff = append(toDiff, e)
	}

	for _, e := range toDiff {
		if len(hits) >= maxLeakFindings {
			break
		}
		diffRaw, errStr, _, err := m.gitRunBytes(ctx, gitOpts{
			gitDir:    repoPath,
			emptyHome: m.emptyHome,
		}, "diff", "--unified=0", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", parentTree, newTree, "--", e.path)
		if err != nil {
			return fmt.Errorf("git diff: %w: %s", err, strings.TrimSpace(errStr))
		}
		fileHits := scanAddedDiffLines(e.path, diffRaw, min(maxLeakFindingsPerFile, maxLeakFindings-len(hits)))
		hits = append(hits, fileHits...)
	}

	if len(hits) > 0 {
		return &LeakError{Hits: hits}
	}
	return nil
}

// parseDiffTreeRaw parses `git diff-tree -r --no-renames -z` output, keeping only A, M, and T entries.
func parseDiffTreeRaw(raw []byte) []changedEntry {
	tokens := bytes.Split(raw, []byte{0})
	var out []changedEntry
	for i := 0; i+1 < len(tokens); i += 2 {
		meta := string(tokens[i])
		if meta == "" {
			break
		}
		// Format: ":<oldMode> <newMode> <oldOID> <newOID> <status>"
		fields := strings.Fields(meta)
		if len(fields) < 5 {
			continue
		}
		status := fields[4]
		if status != "A" && status != "M" && status != "T" {
			continue
		}
		p := leak.NormalizePath(string(tokens[i+1]))
		if p == "" {
			continue
		}
		out = append(out, changedEntry{
			path:    p,
			newMode: fields[1],
			newOID:  fields[3],
		})
	}
	return out
}

// scanAddedDiffLines inspects only added ('+') lines in a unified=0 diff and records file, line, and kind.
func scanAddedDiffLines(relPath string, diffRaw []byte, limit int) []leak.Finding {
	if limit <= 0 || len(diffRaw) == 0 {
		return nil
	}
	var hits []leak.Finding
	inHunk := false
	lineNo := 0
	for _, rawLine := range bytes.Split(diffRaw, []byte{'\n'}) {
		if len(rawLine) == 0 {
			continue
		}
		if bytes.HasPrefix(rawLine, []byte("@@ ")) {
			if n, ok := parseHunkNewStart(string(rawLine)); ok {
				lineNo = n
				inHunk = true
			}
			continue
		}
		if !inHunk {
			continue
		}
		if rawLine[0] == '+' {
			text := strings.TrimSuffix(string(rawLine[1:]), "\r")
			if kind := leak.ScanLine(text); kind != "" {
				hits = append(hits, leak.Finding{Path: relPath, Line: lineNo, Kind: kind})
				if len(hits) >= limit {
					return hits
				}
			}
			lineNo++
			continue
		}
		if rawLine[0] == '\\' {
			continue
		}
		// Unified=0 diffs have only '+' and '-' inside hunks; any other prefix ends the hunk.
		if rawLine[0] != '-' {
			inHunk = false
		}
	}
	return hits
}

func parseHunkNewStart(header string) (int, bool) {
	// Format: "@@ -oldStart[,oldCount] +newStart[,newCount] @@..."
	plusIdx := strings.IndexByte(header, '+')
	if plusIdx < 0 {
		return 0, false
	}
	rest := header[plusIdx+1:]
	end := len(rest)
	for i := 0; i < len(rest); i++ {
		if rest[i] == ',' || rest[i] == ' ' {
			end = i
			break
		}
	}
	n, err := strconv.Atoi(rest[:end])
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}
