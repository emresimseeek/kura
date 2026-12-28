package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// repository starts an empty one in the current directory and returns a function that commits files.
// An empty text deletes the file.
func repository(t *testing.T) func(message string, files map[string]string) string {
	t.Helper()
	t.Chdir(t.TempDir())
	for name, value := range map[string]string{
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_SYSTEM": os.DevNull,
		"GIT_AUTHOR_NAME": "Ada", "GIT_AUTHOR_EMAIL": "ada@example.test",
		"GIT_COMMITTER_NAME": "Ada", "GIT_COMMITTER_EMAIL": "ada@example.test",
	} {
		t.Setenv(name, value)
	}
	run := func(args ...string) string {
		out, err := git(args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	run("init", "-q", "-b", "main")
	return func(message string, files map[string]string) string {
		for name, text := range files {
			if text == "" {
				run("rm", "-q", name)
				continue
			}
			if err := os.WriteFile(filepath.Clean(name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			run("add", name)
		}
		run("commit", "-q", "-m", message)
		return run("rev-parse", "HEAD")
	}
}

func TestWentBack(t *testing.T) {
	commit := repository(t)
	commit("first", map[string]string{"a": "one\n", "b": "one\n"})
	base := commit("second", map[string]string{"a": "two\n", "new": "new\n"})

	ordinary := commit("work", map[string]string{"b": "two\n", "new": ""})
	if found, err := wentBack(base, ordinary); err != nil || len(found) != 0 {
		t.Errorf("ordinary work: %q, %v", found, err)
	}
	old := commit("an old copy", map[string]string{"a": "one\n"})
	want := []string{"a goes back to an older content", "new is deleted"}
	if found, err := wentBack(base, old); err != nil || !slices.Equal(found, want) {
		t.Errorf("an old copy: %q, %v; want %q", found, err, want)
	}
}

func TestTexts(t *testing.T) {
	commit := repository(t)
	base := commit("first", map[string]string{"a": "one\n"})
	clean := commit("fix(web): say who Acmeter is", map[string]string{"a": "two\n"})
	if found, err := texts(base, clean, "fix: a", "Nothing here.", "Acme\n"); err != nil || len(found) != 0 {
		t.Errorf("clean: %q, %v", found, err)
	}
	head := commit("fix: a\n\nSeen at Acme's.", map[string]string{"a": "acme\n"})
	found, err := texts(base, head, "fix for ACME", "ok\nas ACME asked", "Acme\n")
	if err != nil || len(found) != 4 {
		t.Errorf("got %q, %v; want the title, the description, the commit and the file", found, err)
	}
	if strings.Contains(strings.ToLower(strings.Join(found, " ")), "acme") {
		t.Errorf("the public log names it: %q", found)
	}
}
