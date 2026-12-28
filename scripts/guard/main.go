// Command guard checks a pull request for what no other check sees: files that went back to an
// older content of the main branch, and texts that must not become public.
//
//	guard back <base> <head>
//	guard texts <base> <head>   with GUARD_TITLE, GUARD_BODY and GUARD_NAMES
package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: guard back|texts <base> <head>")
		os.Exit(2)
	}
	var found []string
	var err error
	base, head := os.Args[2], os.Args[3]
	switch os.Args[1] {
	case "back":
		found, err = wentBack(base, head)
	case "texts":
		found, err = texts(base, head, os.Getenv("GUARD_TITLE"), os.Getenv("GUARD_BODY"), os.Getenv("GUARD_NAMES"))
	default:
		err = fmt.Errorf("unknown check %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	for _, line := range found {
		fmt.Println(line)
	}
	if len(found) > 0 {
		os.Exit(1)
	}
}

func git(args ...string) (string, error) {
	out, err := exec.Command("git", args...).Output()
	if exit, ok := err.(*exec.ExitError); ok {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, exit.Stderr)
	}
	return string(out), err
}

// change is one line of "git ... --raw": the content of a file before and after.
type change struct{ path, before, after string }

func changes(raw string) []change {
	var all []change
	lines := bufio.NewScanner(strings.NewReader(raw))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		meta, path, ok := strings.Cut(lines.Text(), "\t")
		fields := strings.Fields(meta)
		if ok && len(fields) == 5 && strings.HasPrefix(meta, ":") {
			all = append(all, change{path, fields[2], fields[3]})
		}
	}
	return all
}

// wentBack names the files that head sets to a content the base branch had before its present one.
// That happens when somebody works on an old copy: the merge is clean and takes back what others did.
func wentBack(base, head string) ([]string, error) {
	fork, err := git("merge-base", base, head)
	if err != nil {
		return nil, err
	}
	raw, err := git("diff", "--raw", "--no-abbrev", "--no-renames", strings.TrimSpace(fork), head)
	if err != nil {
		return nil, err
	}
	var found, deleted []string
	for _, c := range changes(raw) {
		if strings.Trim(c.after, "0") == "" {
			deleted = append(deleted, c.path+" is deleted")
			continue
		}
		log, err := git("log", "--first-parent", "-m", "--format=", "--raw", "--no-abbrev", "--no-renames", base, "--", ":(literal)"+c.path)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(changes(log), func(old change) bool { return old.path == c.path && old.before == c.after }) {
			found = append(found, c.path+" goes back to an older content")
		}
	}
	// To delete a file is ordinary work. Beside files that went back it is one the old copy did not have.
	if len(found) > 0 {
		found = append(found, deleted...)
	}
	return found, nil
}

// texts looks for the given names, one on each line, in everything that ends up in the history. It
// says where, and never which name, because the log is public.
func texts(base, head, title, body, names string) ([]string, error) {
	var secret []*regexp.Regexp
	for name := range strings.Lines(names) {
		if name = strings.TrimSpace(name); name != "" {
			secret = append(secret, regexp.MustCompile(`(?i)(^|[^\pL\pN])`+regexp.QuoteMeta(name)+`([^\pL\pN]|$)`))
		}
	}
	var found []string
	look := func(place, text string) {
		n := 0
		for line := range strings.Lines(text) {
			n++
			if slices.ContainsFunc(secret, func(r *regexp.Regexp) bool { return r.MatchString(line) }) {
				found = append(found, fmt.Sprintf("%s, line %d: a name that must not be public", place, n))
			}
		}
	}
	look("title", title)
	look("description", body)
	commits, err := git("log", "--format=%H", base+".."+head)
	if err != nil {
		return nil, err
	}
	for _, commit := range strings.Fields(commits) {
		message, err := git("log", "-1", "--format=%B", commit)
		if err != nil {
			return nil, err
		}
		look("commit "+commit[:10], message)
	}
	diff, err := git("diff", "--unified=0", "--no-color", base+"..."+head)
	if err != nil {
		return nil, err
	}
	file := ""
	for line := range strings.Lines(diff) {
		if path, ok := strings.CutPrefix(line, "+++ b/"); ok {
			file = strings.TrimSpace(path)
		} else if strings.HasPrefix(line, "+") && slices.ContainsFunc(secret, func(r *regexp.Regexp) bool { return r.MatchString(line) }) {
			found = append(found, file+": a name that must not be public")
		}
	}
	return slices.Compact(found), nil
}
