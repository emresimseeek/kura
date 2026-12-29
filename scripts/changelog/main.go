// Command changelog validates changelog fragments in changes/ and folds them
// (along with any lines under ## [Unreleased]) into a new CHANGELOG.md release.
//
//	go run ./scripts/changelog check [--dir changes]
//	go run ./scripts/changelog release [--date YYYY-MM-DD] [--dir changes] [--changelog CHANGELOG.md] <version>
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type sectionSpec struct {
	name    string
	heading string
}

// sectionOrder matches the canonical order written into CHANGELOG.md.
var sectionOrder = []sectionSpec{
	{name: "When you update", heading: "**When you update:**"},
	{name: "Added", heading: "### Added"},
	{name: "Changed", heading: "### Changed"},
	{name: "Fixed", heading: "### Fixed"},
	{name: "Removed", heading: "### Removed"},
	{name: "Security", heading: "### Security"},
}

const (
	defaultDir       = "changes"
	defaultChangelog = "CHANGELOG.md"
	defaultTagPrefix = "https://github.com/emresimseeek/kura/releases/tag/"
	validNamesList   = "When you update, Added, Changed, Fixed, Removed, Security"
	validHeadsList   = "### When you update, ### Added, ### Changed, ### Fixed, ### Removed, ### Security"
)

var (
	versionRe   = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
	linkLineRe  = regexp.MustCompile(`^\[([^]]+)\]:[ \t]+(.+)$`)
	tagPrefixRe = regexp.MustCompile(`^(https?://[^ \t]+/releases/tag/)v[^ \t]+$`)
	commentRe   = regexp.MustCompile(`(?s)<!--.*?-->`)
)

type entry struct {
	section int
	body    string
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr, time.Now().UTC()); err != nil {
		fmt.Fprintln(os.Stderr, "changelog:", err)
		os.Exit(1)
	}
}

func run(args []string, out, errOut io.Writer, now time.Time) error {
	if len(args) == 0 {
		return errors.New("usage: changelog <check|release> [flags]")
	}
	switch args[0] {
	case "check":
		return runCheck(args[1:], out, errOut)
	case "release":
		return runRelease(args[1:], out, errOut, now)
	default:
		return fmt.Errorf("unknown subcommand %q (expected check or release)", args[0])
	}
}

func runCheck(args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(errOut)
	dir := fs.String("dir", defaultDir, "directory holding changelog fragment files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("check takes no positional arguments")
	}
	files, entries, err := loadDir(*dir)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "checked %d changelog file(s), %d entr(y/ies)\n", len(files), len(entries))
	return nil
}

func runRelease(args []string, out, errOut io.Writer, now time.Time) error {
	fs := flag.NewFlagSet("release", flag.ContinueOnError)
	fs.SetOutput(errOut)
	date := fs.String("date", now.UTC().Format(time.DateOnly), "release date (YYYY-MM-DD)")
	dir := fs.String("dir", defaultDir, "directory holding changelog fragment files")
	changelogPath := fs.String("changelog", defaultChangelog, "path to CHANGELOG.md")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: release [--date YYYY-MM-DD] [--dir changes] [--changelog CHANGELOG.md] <version>")
	}
	version := strings.TrimPrefix(strings.TrimSpace(fs.Arg(0)), "v")
	if !versionRe.MatchString(version) {
		return fmt.Errorf("invalid version %q (expected X.Y.Z or X.Y.Z-pre)", fs.Arg(0))
	}
	if _, err := time.Parse(time.DateOnly, *date); err != nil {
		return fmt.Errorf("invalid date %q (expected YYYY-MM-DD)", *date)
	}
	files, dirEntries, err := loadDir(*dir)
	if err != nil {
		return err
	}
	info, err := os.Stat(*changelogPath)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(*changelogPath)
	if err != nil {
		return err
	}
	updated, tookUnreleased, err := applyRelease(string(raw), *changelogPath, version, *date, dirEntries)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(*changelogPath, []byte(updated), info.Mode().Perm()); err != nil {
		return err
	}
	for _, path := range files {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("remove %s: %w", path, err)
		}
	}
	if len(files) > 0 {
		// Remove the directory only when it is empty; keep it otherwise.
		_ = os.Remove(*dir)
	}
	fmt.Fprintf(out, "released %s (%s): merged %d file(s)", version, *date, len(files))
	if tookUnreleased > 0 {
		fmt.Fprintf(out, " and %d section(s) from [Unreleased]", tookUnreleased)
	}
	fmt.Fprintf(out, " into %s\n", *changelogPath)
	return nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".changelog-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// loadDir reads and validates every fragment file inside dir in sorted name order.
// A missing directory is treated as empty.
func loadDir(dir string) ([]string, []entry, error) {
	items, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	var files []string
	var entries []entry
	var problems []error
	for _, item := range items {
		path := filepath.Join(dir, item.Name())
		if item.IsDir() {
			problems = append(problems, fmt.Errorf("%s: subdirectories are not allowed (put .md files directly in %s)", path, dir))
			continue
		}
		if filepath.Ext(item.Name()) != ".md" {
			problems = append(problems, fmt.Errorf("%s: expected a .md file", path))
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		parsed, err := parseSections(string(raw), path, false)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		files = append(files, path)
		entries = append(entries, parsed...)
	}
	if err := errors.Join(problems...); err != nil {
		return nil, nil, err
	}
	return files, entries, nil
}

func matchSectionHeader(trimmed string) (idx int, isHeader bool, err error) {
	if strings.HasPrefix(trimmed, "### ") {
		name := strings.TrimSpace(strings.TrimPrefix(trimmed, "### "))
		for i, s := range sectionOrder {
			if strings.EqualFold(name, s.name) {
				return i, true, nil
			}
		}
		return -1, true, fmt.Errorf("unknown section %q (expected one of: %s)", name, validNamesList)
	}
	if strings.EqualFold(trimmed, "**When you update:**") || strings.EqualFold(trimmed, "**When you update**:") {
		return 0, true, nil
	}
	if strings.HasPrefix(trimmed, "#") {
		return -1, true, fmt.Errorf("invalid heading %q (use one of: %s)", trimmed, validHeadsList)
	}
	return -1, false, nil
}

func parseSections(text, source string, allowEmpty bool) ([]entry, error) {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	if strings.TrimSpace(commentRe.ReplaceAllString(normalized, "")) == "" {
		if allowEmpty {
			return nil, nil
		}
		return nil, fmt.Errorf("%s: file has no text (start with one of: %s)", source, validHeadsList)
	}
	lines := strings.Split(normalized, "\n")
	var entries []entry
	current := -1
	var body []string
	var commentOpen bool

	flush := func(endLine int) error {
		if current < 0 {
			return nil
		}
		formatted, err := formatBody(body)
		if err != nil {
			return fmt.Errorf("%s:%d: section %q %w", source, endLine, sectionOrder[current].name, err)
		}
		entries = append(entries, entry{section: current, body: formatted})
		current = -1
		body = nil
		return nil
	}

	for i, line := range lines {
		lineNo := i + 1
		trimmed := strings.TrimSpace(line)
		if linkLineRe.MatchString(trimmed) {
			return nil, fmt.Errorf("%s:%d: release link line %q is not allowed here (the release command updates links at the bottom of CHANGELOG.md)", source, lineNo, trimmed)
		}
		if idx, isHeader, err := matchSectionHeader(trimmed); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", source, lineNo, err)
		} else if isHeader {
			if err := flush(lineNo); err != nil {
				return nil, err
			}
			current = idx
			continue
		}
		if current < 0 {
			cleaned, nextOpen := stripCommentsLine(trimmed, commentOpen)
			commentOpen = nextOpen
			if cleaned != "" {
				return nil, fmt.Errorf("%s:%d: text before section heading (start with one of: %s)", source, lineNo, validHeadsList)
			}
			continue
		}
		body = append(body, strings.TrimRight(line, " \t"))
	}
	if err := flush(len(lines)); err != nil {
		return nil, err
	}
	if len(entries) == 0 && !allowEmpty {
		return nil, fmt.Errorf("%s: no section found (start with one of: %s)", source, validHeadsList)
	}
	return entries, nil
}

func stripCommentsLine(s string, inComment bool) (string, bool) {
	var out strings.Builder
	for s != "" {
		if inComment {
			_, after, ok := strings.Cut(s, "-->")
			if !ok {
				return strings.TrimSpace(out.String()), true
			}
			s = after
			inComment = false
			continue
		}
		before, after, ok := strings.Cut(s, "<!--")
		out.WriteString(before)
		if !ok {
			break
		}
		s = after
		inComment = true
	}
	return strings.TrimSpace(out.String()), inComment
}

func formatBody(lines []string) (string, error) {
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	end := len(lines)
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if start == end {
		return "", errors.New("has no text (add a \"- ...\" line)")
	}
	trimmedLines := slices.Clone(lines[start:end])
	withoutComments := commentRe.ReplaceAllString(strings.Join(trimmedLines, "\n"), "")
	hasContent := false
	for line := range strings.Lines(withoutComments) {
		t := strings.TrimSpace(line)
		t = strings.TrimLeft(t, "-*")
		if strings.TrimSpace(t) != "" {
			hasContent = true
			break
		}
	}
	if !hasContent {
		return "", errors.New("has no text (add a \"- ...\" line)")
	}
	switch {
	case strings.HasPrefix(trimmedLines[0], "- ") || strings.HasPrefix(trimmedLines[0], "-\t"):
		// Keep bullet lists and wrapped continuation lines as written.
	case strings.HasPrefix(trimmedLines[0], "* "):
		for i, l := range trimmedLines {
			if rest, ok := strings.CutPrefix(l, "* "); ok {
				trimmedLines[i] = "- " + rest
			}
		}
	default:
		trimmedLines[0] = "- " + trimmedLines[0]
	}
	return strings.Join(trimmedLines, "\n"), nil
}

func applyRelease(raw, source, version, date string, dirEntries []entry) (updated string, tookUnreleased int, err error) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	unreleasedIdx := -1
	versionHead := "## [" + version + "]"
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "## [Unreleased]" {
			if unreleasedIdx >= 0 {
				return "", 0, fmt.Errorf("%s:%d: duplicate ## [Unreleased] section", source, i+1)
			}
			unreleasedIdx = i
		}
		if trimmed == versionHead || strings.HasPrefix(trimmed, versionHead+" ") {
			return "", 0, fmt.Errorf("%s:%d: already has a section for %s", source, i+1, version)
		}
		if m := linkLineRe.FindStringSubmatch(trimmed); m != nil && m[1] == version {
			return "", 0, fmt.Errorf("%s:%d: already has a release link for %s", source, i+1, version)
		}
	}
	if unreleasedIdx < 0 {
		return "", 0, fmt.Errorf("%s: missing ## [Unreleased] heading", source)
	}

	nextIdx := len(lines)
	for i := unreleasedIdx + 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "## ") || linkLineRe.MatchString(trimmed) {
			nextIdx = i
			break
		}
	}

	unreleasedText := strings.Join(lines[unreleasedIdx+1:nextIdx], "\n")
	unreleasedEntries, err := parseSections(unreleasedText, source+" [Unreleased]", true)
	if err != nil {
		return "", 0, err
	}
	tookUnreleased = len(unreleasedEntries)

	grouped := make([][]string, len(sectionOrder))
	for _, e := range unreleasedEntries {
		grouped[e.section] = append(grouped[e.section], e.body)
	}
	for _, e := range dirEntries {
		grouped[e.section] = append(grouped[e.section], e.body)
	}

	var sectionBuf strings.Builder
	fmt.Fprintf(&sectionBuf, "## [%s] - %s\n", version, date)
	hasAny := false
	for i, spec := range sectionOrder {
		if len(grouped[i]) == 0 {
			continue
		}
		hasAny = true
		fmt.Fprintf(&sectionBuf, "\n%s\n\n%s\n", spec.heading, strings.Join(grouped[i], "\n"))
	}
	if !hasAny {
		return "", 0, fmt.Errorf("no changes found for %s (add a file in changes/ or entries under ## [Unreleased])", version)
	}

	restStart := nextIdx
	for restStart < len(lines) && strings.TrimSpace(lines[restStart]) == "" {
		restStart++
	}

	var outLines []string
	outLines = append(outLines, lines[:unreleasedIdx+1]...)
	outLines = append(outLines, "")
	outLines = append(outLines, strings.Split(strings.TrimRight(sectionBuf.String(), "\n"), "\n")...)
	if restStart < len(lines) {
		outLines = append(outLines, "")
		outLines = append(outLines, lines[restStart:]...)
	}

	// Insert the release link right before the first existing link line.
	firstLink := -1
	tagPrefix := defaultTagPrefix
	for i, line := range outLines {
		if m := linkLineRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			firstLink = i
			if pm := tagPrefixRe.FindStringSubmatch(strings.TrimSpace(m[2])); pm != nil {
				tagPrefix = pm[1]
			}
			break
		}
	}
	linkLine := fmt.Sprintf("[%s]: %sv%s", version, tagPrefix, version)
	if firstLink >= 0 {
		outLines = slices.Insert(outLines, firstLink, linkLine)
	} else {
		for len(outLines) > 0 && outLines[len(outLines)-1] == "" {
			outLines = outLines[:len(outLines)-1]
		}
		outLines = append(outLines, "", linkLine)
	}

	result := strings.TrimRight(strings.Join(outLines, "\n"), "\n") + "\n"
	return result, tookUnreleased, nil
}
