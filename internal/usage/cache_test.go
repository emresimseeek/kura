package usage

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func withTempCache(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	prev := userCacheDir
	userCacheDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { userCacheDir = prev })
	return filepath.Join(dir, "kura", "usage")
}

func TestIncrementalCacheMatchesFullRead(t *testing.T) {
	programs := []struct {
		name string
		src  string
	}{
		{"claude-code", "testdata/claude-code/session.jsonl"},
		{"codex", "testdata/codex/thread.jsonl"},
		{"gemini-cli", "testdata/gemini-cli/chats/session-2026-01-05.jsonl"},
	}
	for _, p := range programs {
		t.Run(p.name, func(t *testing.T) {
			raw, err := os.ReadFile(p.src)
			if err != nil {
				t.Fatal(err)
			}
			// Full read with its own cache dir.
			withTempCache(t)
			want, err := readFile(t, p.name, p.src)
			if err != nil {
				t.Fatal(err)
			}

			// Incremental read with a fresh cache dir, appending one line at a time
			// and inserting a half-written line halfway through.
			cacheDir := withTempCache(t)
			workDir := t.TempDir()
			if err := os.CopyFS(workDir, os.DirFS(filepath.Dir(p.src))); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(workDir, filepath.Base(p.src))
			allLines := strings.SplitAfter(string(raw), "\n")
			var buf strings.Builder
			for i, l := range allLines {
				if l == "" {
					continue
				}
				buf.WriteString(l)
				if i == len(allLines)/2 {
					// Write a partial line without trailing newline first.
					if err := os.WriteFile(target, []byte(buf.String()+`{"partial`), 0o600); err != nil {
						t.Fatal(err)
					}
					if _, err := readFile(t, p.name, target); err != nil {
						t.Fatalf("partial read failed: %v", err)
					}
				}
				if err := os.WriteFile(target, []byte(buf.String()), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := readFile(t, p.name, target); err != nil {
					t.Fatalf("incremental read at line %d failed: %v", i, err)
				}
			}
			got, err := readFile(t, p.name, target)
			if err != nil {
				t.Fatal(err)
			}
			got.Session, want.Session = "", ""
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got  %+v\nwant %+v", got, want)
			}
			// Verify directory mode 0700 and file mode 0600, and no raw path leaked inside.
			dinfo, err := os.Stat(cacheDir)
			if err != nil {
				t.Fatal(err)
			}
			if dinfo.Mode().Perm() != 0o700 {
				t.Errorf("cache dir mode = %o, want 0700", dinfo.Mode().Perm())
			}
			entries, err := os.ReadDir(cacheDir)
			if err != nil || len(entries) == 0 {
				t.Fatalf("expected cache files, got %d, err %v", len(entries), err)
			}
			for _, e := range entries {
				fi, err := e.Info()
				if err != nil {
					t.Fatal(err)
				}
				if fi.Mode().Perm() != 0o600 {
					t.Errorf("cache file mode = %o, want 0600", fi.Mode().Perm())
				}
				data, err := os.ReadFile(filepath.Join(cacheDir, e.Name()))
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(data), target) {
					t.Errorf("cache file contains record path")
				}
			}
		})
	}
}

func TestCacheResetsOnTruncatePrefixOrCorruption(t *testing.T) {
	cacheDir := withTempCache(t)
	src := "testdata/codex/thread.jsonl"
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "thread.jsonl")
	if err := os.WriteFile(target, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	want, err := readFile(t, "codex", target)
	if err != nil {
		t.Fatal(err)
	}

	// Corrupt cache file.
	entries, err := os.ReadDir(cacheDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 cache file, got %d err %v", len(entries), err)
	}
	cf := filepath.Join(cacheDir, entries[0].Name())
	if err := os.WriteFile(cf, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readFile(t, "codex", target)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("after corrupt cache: got %+v err %v, want %+v", got, err, want)
	}

	// Wrong version.
	if err := os.WriteFile(cf, []byte(`{"version":999,"offset":1,"head_len":0,"head":"","state":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = readFile(t, "codex", target)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("after version mismatch: got %+v err %v, want %+v", got, err, want)
	}

	// Replaced file with shorter content or changed prefix.
	alt := strings.Replace(string(raw), `"id":"thread-1"`, `"id":"thread-x"`, 1)
	alt = strings.ReplaceAll(alt, `"thread_id":"thread-1"`, `"thread_id":"thread-x"`)
	if err := os.WriteFile(target, []byte(alt), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = readFile(t, "codex", target)
	if err != nil || got.Session == want.Session {
		t.Fatalf("after prefix change: expected different session hash, got %q err %v", got.Session, err)
	}
}

func TestCachePrunesOldFiles(t *testing.T) {
	cacheDir := withTempCache(t)
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(cacheDir, "old.json")
	newFile := filepath.Join(cacheDir, "new.json")
	if err := os.WriteFile(oldFile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-31 * 24 * time.Hour)
	if err := os.Chtimes(oldFile, past, past); err != nil {
		t.Fatal(err)
	}
	pruneCache(cacheDir, time.Now())
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Errorf("old cache file should have been removed")
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Errorf("new cache file should remain: %v", err)
	}
}

func TestReadCachedStopsOnBudgetAndResumes(t *testing.T) {
	withTempCache(t)
	path := filepath.Join(t.TempDir(), "data.txt")
	content := "line-1\nline-2\nline-3\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	type st struct {
		Lines []string
	}
	var s st
	room := int64(len("line-1\n") + 2)
	stopped, err := readCached(t.Context(), "test", path, &room, &s, func() { s = st{} }, func(b []byte) error {
		s.Lines = append(s.Lines, strings.TrimSpace(string(b)))
		return nil
	})
	if err != nil || !stopped || !reflect.DeepEqual(s.Lines, []string{"line-1"}) {
		t.Fatalf("first pass: stopped=%v lines=%v err=%v", stopped, s.Lines, err)
	}
	room = int64(maxRecord)
	s = st{}
	stopped, err = readCached(t.Context(), "test", path, &room, &s, func() { s = st{} }, func(b []byte) error {
		s.Lines = append(s.Lines, strings.TrimSpace(string(b)))
		return nil
	})
	if err != nil || stopped || !reflect.DeepEqual(s.Lines, []string{"line-1", "line-2", "line-3"}) {
		t.Fatalf("second pass: stopped=%v lines=%v err=%v", stopped, s.Lines, err)
	}
	// Canceled context stops cleanly without error.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	room = int64(maxRecord)
	s = st{}
	stopped, err = readCached(ctx, "test", path, &room, &s, func() { s = st{} }, func(b []byte) error {
		s.Lines = append(s.Lines, strings.TrimSpace(string(b)))
		return nil
	})
	if err != nil || !stopped {
		t.Fatalf("canceled pass: stopped=%v err=%v", stopped, err)
	}
}
