package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/update"
)

func TestKeygenSignAndVerify(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "release.key")
	sumsFile := filepath.Join(dir, "SHA256SUMS")
	sigFile := filepath.Join(dir, "SHA256SUMS.sig")
	if err := os.WriteFile(sumsFile, []byte("abcd  kura_2.1.0_linux_amd64.tar.gz\n"), 0o644); err != nil {
		t.Fatalf("write sums: %v", err)
	}

	var out, errOut bytes.Buffer
	if err := run([]string{"keygen", "--out", keyFile}, &out, &errOut); err != nil {
		t.Fatalf("keygen: %v", err)
	}
	_, pubLine, ok := strings.Cut(out.String(), "keys.go): ")
	if !ok {
		t.Fatalf("unexpected keygen output: %q", out.String())
	}
	pubHex := strings.TrimSpace(pubLine)

	privRaw, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatalf("read private key: %v", err)
	}
	if lines := strings.Count(strings.TrimSpace(string(privRaw)), "\n"); lines != 0 {
		t.Fatalf("private key must be one line of base64, got %q", string(privRaw))
	}
	t.Setenv(signingKeyEnv, strings.TrimSpace(string(privRaw)))

	out.Reset()
	if err := run([]string{"sign", "--version", "2.1.0", "--sums", sumsFile, "--out", sigFile}, &out, &errOut); err != nil {
		t.Fatalf("sign: %v", err)
	}

	out.Reset()
	if err := run([]string{"verify", "--pub", pubHex, "--version", "2.1.0", "--sums", sumsFile, "--sig", sigFile}, &out, &errOut); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := run([]string{"verify", "--pub", pubHex, "--version", "2.1.1", "--sums", sumsFile, "--sig", sigFile}, &out, &errOut); err == nil {
		t.Fatal("verify must fail for another version")
	}
	if len(update.ReleasePublicKeys) == 0 {
		if err := run([]string{"verify", "--compiled", "--version", "2.1.0", "--sums", sumsFile, "--sig", sigFile}, &out, &errOut); err == nil {
			t.Fatal("verify --compiled must fail when ReleasePublicKeys is empty")
		}
	}
}
