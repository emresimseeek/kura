package files

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func countFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSave(t *testing.T) {
	broken := errors.New("broken")
	tests := []struct {
		name  string
		r     io.Reader
		body  string
		limit int64
		mime  string
		err   error
	}{
		{name: "text", body: "hello", limit: 100, mime: "text/plain; charset=utf-8"},
		{name: "exact limit", body: "hello", limit: 5, mime: "text/plain; charset=utf-8"},
		{name: "png", body: "\x89PNG\r\n\x1a\n" + strings.Repeat("x", 2000), limit: 5000, mime: "image/png"},
		{name: "too large", body: "hello", limit: 4, err: ErrTooLarge},
		{name: "read error", r: io.MultiReader(strings.NewReader("ab"), iotest.ErrReader(broken)), limit: 100, err: broken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "store")
			s := New(dir)
			r := tt.r
			if r == nil {
				r = strings.NewReader(tt.body)
			}
			blob, err := s.Save(t.Context(), r, tt.limit)
			if !errors.Is(err, tt.err) {
				t.Fatalf("err = %v, want %v", err, tt.err)
			}
			if tt.err != nil {
				if n := countFiles(t, dir); n != 0 {
					t.Fatalf("%d files left behind", n)
				}
				return
			}
			sum := sha256.Sum256([]byte(tt.body))
			want := Blob{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(tt.body)), MIME: tt.mime}
			if blob != want {
				t.Fatalf("blob = %+v, want %+v", blob, want)
			}
			if again, err := s.Save(t.Context(), strings.NewReader(tt.body), tt.limit); err != nil || again != want {
				t.Fatalf("second save = %+v, %v", again, err)
			}
			if n := countFiles(t, dir); n != 1 {
				t.Fatalf("files = %d, want 1", n)
			}
			f, err := s.Open(t.Context(), blob.SHA256)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			got, err := io.ReadAll(f)
			if err != nil || string(got) != tt.body {
				t.Fatalf("content mismatch: %v", err)
			}
			if runtime.GOOS != "windows" {
				name := f.(diskFile).Name()
				for path, mode := range map[string]os.FileMode{name: 0o600, filepath.Dir(name): 0o700, dir: 0o700} {
					info, err := os.Stat(path)
					if err != nil || info.Mode().Perm() != mode {
						t.Fatalf("%s mode = %v, %v", path, info.Mode().Perm(), err)
					}
				}
			}
		})
	}
}

func TestHold(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	s := New(dir)
	h, err := s.Hold(strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	part := make([]byte, 2)
	if _, err := h.ReadAt(part, 3); err != nil || string(part) != "lo" || h.Size != 5 {
		t.Errorf("%q of %d bytes, %v", part, h.Size, err)
	}
	if err := h.Close(); err != nil {
		t.Error(err)
	}
	broken := errors.New("broken")
	if _, err := s.Hold(io.MultiReader(strings.NewReader("ab"), iotest.ErrReader(broken))); !errors.Is(err, broken) {
		t.Errorf("err = %v", err)
	}
	if n := countFiles(t, dir); n != 0 {
		t.Errorf("%d files are left", n)
	}
}

func TestInvalidHash(t *testing.T) {
	s := New(t.TempDir())
	for _, sha := range []string{"", "abc", strings.Repeat("A", 64), strings.Repeat("g", 64), "../" + strings.Repeat("a", 61), strings.Repeat("a", 65)} {
		if _, err := s.Open(t.Context(), sha); !errors.Is(err, ErrInvalidHash) {
			t.Errorf("Open(%q) = %v", sha, err)
		}
		if err := s.Remove(t.Context(), sha); !errors.Is(err, ErrInvalidHash) {
			t.Errorf("Remove(%q) = %v", sha, err)
		}
	}
}

func TestListRemoveFree(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "store"))
	list := func() map[string]int64 {
		got := map[string]int64{}
		err := s.List(t.Context(), func(sha string, modified time.Time, size int64) error {
			if modified.IsZero() {
				t.Error("zero modification time")
			}
			got[sha] = size
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if len(list()) != 0 {
		t.Fatal("missing folder should list nothing")
	}
	a, err := s.Save(t.Context(), strings.NewReader("a"), 10)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Save(t.Context(), strings.NewReader("bb"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := list(); len(got) != 2 || got[a.SHA256] != 1 || got[b.SHA256] != 2 {
		t.Fatalf("list = %v", got)
	}
	stop := errors.New("stop")
	if err := s.List(t.Context(), func(string, time.Time, int64) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("list error = %v", err)
	}
	for range 2 {
		if err := s.Remove(t.Context(), a.SHA256); err != nil {
			t.Fatal(err)
		}
	}
	if got := list(); len(got) != 1 {
		t.Fatalf("list after remove = %v", got)
	}
	if free, err := s.FreeBytes(); err != nil || free == 0 {
		t.Fatalf("free = %d, %v", free, err)
	}
	if free, total, ok, err := s.Space(); err != nil || !ok || free == 0 || total < free {
		t.Fatalf("space = (%d, %d, %v, %v)", free, total, ok, err)
	}
	s3, err := NewS3(t.TempDir(), S3{Endpoint: "http://127.0.0.1:9000", Bucket: "kura-test", AccessKeyID: "a", SecretAccessKey: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := s3.Space(); err != nil || ok {
		t.Fatalf("s3 space ok = %v, err = %v", ok, err)
	}
}
