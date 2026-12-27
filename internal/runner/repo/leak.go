package repo

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/leak"
)

const (
	maxLeakFindings        = 20
	maxLeakFindingsPerFile = 3
	maxLeakDiffFiles       = 200
	maxLeakDiffBytes       = 16 << 20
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
	path       string
	rawPath    string
	newMode    string
	newOID     string
	size       int64
	typeChange bool
}

// checkTreeLeaks looks at what newTree adds to parentTree. Files that a merge takes over
// unchanged from secondParent are already in the repository and are left out.
func (m *Manager) checkTreeLeaks(ctx context.Context, repoPath, parentTree, newTree, secondParent string, allows []string) error {
	raw, errStr, _, err := m.gitRunBytes(ctx, gitOpts{
		gitDir:    repoPath,
		emptyHome: m.emptyHome,
	}, "diff-tree", "-r", "--no-renames", "-z", parentTree, newTree)
	if err != nil {
		return fmt.Errorf("git diff-tree: %w: %s", err, strings.TrimSpace(errStr))
	}
	entries := parseDiffTreeRaw(raw)
	if secondParent != "" && len(entries) > 0 {
		if !isHexOID(secondParent) {
			return fmt.Errorf("invalid merge parent")
		}
		raw, errStr, _, err := m.gitRunBytes(ctx, gitOpts{
			gitDir:    repoPath,
			emptyHome: m.emptyHome,
		}, "diff-tree", "-r", "--no-renames", "-z", secondParent, newTree)
		if err != nil {
			return fmt.Errorf("git diff-tree: %w: %s", err, strings.TrimSpace(errStr))
		}
		own := map[string]bool{}
		for _, e := range parseDiffTreeRaw(raw) {
			own[e.rawPath] = true
		}
		entries = slices.DeleteFunc(entries, func(e changedEntry) bool { return !own[e.rawPath] })
	}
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
					e.size = sz
				}
			}
		}
		if e.newMode == "120000" {
			continue
		}
		toDiff = append(toDiff, e)
	}

	found, err := m.scanAddedLines(ctx, repoPath, parentTree, newTree, toDiff, maxLeakFindings-len(hits))
	if err != nil {
		return err
	}
	hits = append(hits, found...)

	if len(hits) > 0 {
		return &LeakError{Hits: hits}
	}
	return nil
}

// scanAddedLines looks at the added lines of the given files. One git call covers many files;
// a file whose type changed gives two sections in a diff and is asked for on its own.
func (m *Manager) scanAddedLines(ctx context.Context, repoPath, parentTree, newTree string, files []changedEntry, limit int) ([]leak.Finding, error) {
	var batches [][]changedEntry
	var batch []changedEntry
	var bytesIn int64
	for _, e := range files {
		if e.typeChange {
			batches = append(batches, []changedEntry{e})
			continue
		}
		if len(batch) > 0 && (len(batch) >= maxLeakDiffFiles || bytesIn+e.size > maxLeakDiffBytes) {
			batches = append(batches, batch)
			batch, bytesIn = nil, 0
		}
		batch = append(batch, e)
		bytesIn += e.size
	}
	if len(batch) > 0 {
		batches = append(batches, batch)
	}

	var hits []leak.Finding
	for _, files := range batches {
		// Paths are taken literally, and --text looks into files that .gitattributes calls binary.
		args := []string{"--literal-pathspecs", "diff", "--unified=0", "--text", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames"}
		singleTypeChange := len(files) == 1 && files[0].typeChange
		if !singleTypeChange {
			// A path replacing a directory also matches deleted entries below it; keep only A and M.
			args = append(args, "--diff-filter=AM")
		}
		args = append(args, parentTree, newTree, "--")
		for _, e := range files {
			args = append(args, e.rawPath)
		}
		raw, errStr, _, err := m.gitRunBytes(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, args...)
		if err != nil {
			return nil, fmt.Errorf("git diff: %w: %s", err, strings.TrimSpace(errStr))
		}
		sections := splitDiffFiles(raw)
		if singleTypeChange {
			sections = [][]byte{raw}
		}
		if len(sections) != len(files) {
			return nil, fmt.Errorf("git diff: %d files instead of %d", len(sections), len(files))
		}
		for i, e := range files {
			hits = append(hits, scanAddedDiffLines(e.path, sections[i], min(maxLeakFindingsPerFile, limit-len(hits)))...)
			if len(hits) >= limit {
				return hits, nil
			}
		}
	}
	return hits, nil
}

// splitDiffFiles cuts a diff into its files, which git writes in the order of the tree.
// Every line of a hunk begins with +, - or a backslash, so the header cannot be faked by content.
func splitDiffFiles(raw []byte) [][]byte {
	head := []byte("diff --git ")
	var starts []int
	for at := 0; at < len(raw); {
		if bytes.HasPrefix(raw[at:], head) {
			starts = append(starts, at)
		}
		next := bytes.IndexByte(raw[at:], '\n')
		if next < 0 {
			break
		}
		at += next + 1
	}
	out := make([][]byte, len(starts))
	for i, start := range starts {
		end := len(raw)
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		out[i] = raw[start:end]
	}
	return out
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
			path:       p,
			rawPath:    string(tokens[i+1]),
			newMode:    fields[1],
			newOID:     fields[3],
			typeChange: status == "T",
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
