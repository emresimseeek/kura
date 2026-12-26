package service

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/files"
	"github.com/emresimseeek/kura/internal/store"
)

func TestRemoveTempFiles(t *testing.T) {
	for dialect, want := range map[store.Dialect][]string{store.SQLite: {"blob"}, store.Postgres: {"blob", "tmp-new"}} {
		t.Run(string(dialect), func(t *testing.T) {
			dir := t.TempDir()
			for name, age := range map[string]time.Duration{"tmp-new": 0, "tmp-old": 2 * time.Hour, "blob": 2 * time.Hour} {
				path, written := filepath.Join(dir, name), time.Now().Add(-age)
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, written, written); err != nil {
					t.Fatal(err)
				}
			}
			s := &Service{DB: &store.DB{Dialect: dialect}, Files: files.New(dir)}
			s.RemoveTempFiles()
			var got []string
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				got = append(got, e.Name())
			}
			if !slices.Equal(got, want) {
				t.Errorf("left are %v, want %v", got, want)
			}
		})
	}
}
