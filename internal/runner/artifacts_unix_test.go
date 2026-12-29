//go:build unix

package runner

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestUnpackArtifactZipRefusesExistingNamedPipe(t *testing.T) {
	workDir := t.TempDir()
	pipePath := filepath.Join(workDir, "pipe")
	if err := syscall.Mkfifo(pipePath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	zp, _, _ := writeZipFile(t, t.TempDir(), []zipSpec{
		{name: "new.txt", body: []byte("fresh")},
		{name: "pipe", body: []byte("blocked")},
	})

	for _, overwrite := range []bool{false, true} {
		_, _, _, err := unpackArtifactZip(workDir, zp, "", overwrite)
		if err == nil || !strings.Contains(err.Error(), "non-regular") {
			t.Fatalf("overwrite=%v: expected non-regular refusal, got %v", overwrite, err)
		}
		if _, statErr := os.Stat(filepath.Join(workDir, "new.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("overwrite=%v: earlier archive file should not have been written", overwrite)
		}
	}
	info, err := os.Lstat(pipePath)
	if err != nil {
		t.Fatalf("lstat pipe: %v", err)
	}
	if info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("expected named pipe to remain untouched, got mode %v", info.Mode())
	}
}
