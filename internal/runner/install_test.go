package runner

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func makeTarGz(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, data := range entries {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(data)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %s: %v", name, err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("write tar body %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func sha512Hex(b []byte) string {
	s := sha512.Sum512(b)
	return hex.EncodeToString(s[:])
}

func sha512SRI(b []byte) string {
	s := sha512.Sum512(b)
	return "sha512-" + base64.StdEncoding.EncodeToString(s[:])
}

func testEndpoints(base string) *installEndpoints {
	return &installEndpoints{
		claudeBaseURL: base + "/claude",
		codexBaseURL:  base + "/codex",
		codexGHAPIURL: base + "/codex-gh-api",
		codexGHWebURL: base + "/codex-gh-web",
		agyBaseURL:    base + "/agy",
		openCodeURL:   base + "/opencode/latest",
		npmRegistry:   base + "/npm",
		allowLoopback: true,
	}
}

func TestInstallClaudeVerifiesChecksumAndSize(t *testing.T) {
	payload := []byte("#!/bin/sh\necho claude 2.1.352\n")
	sum := sha256Hex(payload)
	badSum := strings.Repeat("0", 64)

	var servedSum string
	servedSum = sum
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/claude/latest":
			_, _ = w.Write([]byte("2.1.352\n"))
		case "/claude/2.1.352/manifest.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": "2.1.352",
				"platforms": map[string]any{
					"linux-x64": map[string]any{
						"binary":   "claude",
						"checksum": servedSum,
						"size":     len(payload),
					},
				},
			})
		case "/claude/2.1.352/linux-x64/claude":
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	shareDir := filepath.Join(tmp, "share")

	res, err := Install(context.Background(), InstallOptions{
		Program:   "claude",
		BinDir:    binDir,
		ShareDir:  shareDir,
		goos:      "linux",
		goarch:    "amd64",
		musl:      boolPtr(false),
		endpoints: testEndpoints(srv.URL),
	})
	if err != nil {
		t.Fatalf("Install claude: %v", err)
	}
	if res.Version != "2.1.352" {
		t.Fatalf("version = %q, want 2.1.352", res.Version)
	}
	got, err := os.ReadFile(filepath.Join(binDir, "claude"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("installed claude mismatch: %v", err)
	}

	servedSum = badSum
	if _, err := Install(context.Background(), InstallOptions{
		Program:   "claude code",
		Version:   "2.1.352",
		BinDir:    filepath.Join(tmp, "bin2"),
		ShareDir:  shareDir,
		goos:      "linux",
		goarch:    "amd64",
		musl:      boolPtr(false),
		endpoints: testEndpoints(srv.URL),
	}); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}
}

func TestInstallCodexVerifiesMetadataAndSums(t *testing.T) {
	codexBin := []byte("codex-bin")
	helperBin := []byte("helper-bin")
	archive := makeTarGz(t, map[string][]byte{
		"bin/codex":                codexBin,
		"bin/codex-code-mode-host": helperBin,
	})
	archiveSum := sha256Hex(archive)
	assetName := "codex-package-x86_64-unknown-linux-musl.tar.gz"
	sumsTxt := []byte(fmt.Sprintf("%s  %s\n", archiveSum, assetName))
	sumsSum := sha256Hex(sumsTxt)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/codex/channels/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "rust-v0.180.0",
				"assets": []map[string]any{
					{"name": assetName, "digest": "sha256:" + archiveSum},
					{"name": "codex-package_SHA256SUMS", "digest": "sha256:" + sumsSum},
				},
			})
		case "/codex/releases/0.180.0/codex-package_SHA256SUMS":
			_, _ = w.Write(sumsTxt)
		case "/codex/releases/0.180.0/" + assetName:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	shareDir := filepath.Join(tmp, "share")

	res, err := Install(context.Background(), InstallOptions{
		Program:   "codex",
		BinDir:    binDir,
		ShareDir:  shareDir,
		goos:      "linux",
		goarch:    "amd64",
		endpoints: testEndpoints(srv.URL),
	})
	if err != nil {
		t.Fatalf("Install codex: %v", err)
	}
	if res.Version != "0.180.0" {
		t.Fatalf("version = %q, want 0.180.0", res.Version)
	}
	got, err := os.ReadFile(filepath.Join(binDir, "codex"))
	if err != nil || !bytes.Equal(got, codexBin) {
		t.Fatalf("codex binary mismatch: %v", err)
	}
	gotHelper, err := os.ReadFile(filepath.Join(binDir, "codex-code-mode-host"))
	if err != nil || !bytes.Equal(gotHelper, helperBin) {
		t.Fatalf("helper binary mismatch: %v", err)
	}
}

func TestInstallAntigravityChecksSHA512MuslAndVersion(t *testing.T) {
	agyBin := []byte("agy-binary")
	archive := makeTarGz(t, map[string][]byte{"antigravity": agyBin})
	sum512 := sha512Hex(archive)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/agy/manifests/linux_arm64.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": "1.6.4",
				"url":     srv.URL + "/agy/cli_linux_arm64.tar.gz",
				"sha512":  sum512,
			})
		case "/agy/cli_linux_arm64.tar.gz":
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	shareDir := filepath.Join(tmp, "share")

	if _, err := Install(context.Background(), InstallOptions{
		Program:   "agy",
		BinDir:    binDir,
		ShareDir:  shareDir,
		goos:      "linux",
		goarch:    "arm64",
		musl:      boolPtr(true),
		endpoints: testEndpoints(srv.URL),
	}); err == nil || !strings.Contains(err.Error(), "glibc") {
		t.Fatalf("expected glibc error on musl, got %v", err)
	}

	if _, err := Install(context.Background(), InstallOptions{
		Program:   "antigravity",
		Version:   "1.5.0",
		BinDir:    binDir,
		ShareDir:  shareDir,
		goos:      "linux",
		goarch:    "arm64",
		musl:      boolPtr(false),
		endpoints: testEndpoints(srv.URL),
	}); err == nil || !strings.Contains(err.Error(), "1.6.4") {
		t.Fatalf("expected current version mismatch error, got %v", err)
	}

	res, err := Install(context.Background(), InstallOptions{
		Program:   "antigravity",
		BinDir:    binDir,
		ShareDir:  shareDir,
		goos:      "linux",
		goarch:    "arm64",
		musl:      boolPtr(false),
		endpoints: testEndpoints(srv.URL),
	})
	if err != nil {
		t.Fatalf("Install agy: %v", err)
	}
	if res.Version != "1.6.4" {
		t.Fatalf("version = %q, want 1.6.4", res.Version)
	}
	got, err := os.ReadFile(filepath.Join(binDir, "agy"))
	if err != nil || !bytes.Equal(got, agyBin) {
		t.Fatalf("agy binary mismatch: %v", err)
	}
}

func TestInstallOpenCodeVerifiesSRIIntegrityAndBaseline(t *testing.T) {
	ocBin := []byte("opencode-bin")
	archive := makeTarGz(t, map[string][]byte{"package/bin/opencode": ocBin})
	sri := sha512SRI(archive)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/opencode/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version":  "2.6.7",
				"metadata": map[string]any{"package": "@opencode/cli"},
			})
		case "/npm/@opencode%2fcli-linux-x64-baseline/2.6.7":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"dist": map[string]any{
					"tarball":   srv.URL + "/npm/cli-linux-x64-baseline-2.6.7.tgz",
					"integrity": sri,
				},
			})
		case "/npm/cli-linux-x64-baseline-2.6.7.tgz":
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	shareDir := filepath.Join(tmp, "share")

	res, err := Install(context.Background(), InstallOptions{
		Program:    "opencode",
		BinDir:     binDir,
		ShareDir:   shareDir,
		goos:       "linux",
		goarch:     "amd64",
		musl:       boolPtr(false),
		cpuChecked: true,
		hasAVX2:    false,
		missingSSE: false,
		endpoints:  testEndpoints(srv.URL),
	})
	if err != nil {
		t.Fatalf("Install opencode: %v", err)
	}
	if res.Version != "2.6.7" {
		t.Fatalf("version = %q, want 2.6.7", res.Version)
	}
	got, err := os.ReadFile(filepath.Join(binDir, "opencode"))
	if err != nil || !bytes.Equal(got, ocBin) {
		t.Fatalf("opencode binary mismatch: %v", err)
	}
}

func TestExtractTarGzRejectsTraversalAndSymlink(t *testing.T) {
	tmp := t.TempDir()
	traversal := makeTarGz(t, map[string][]byte{"../escape": []byte("bad")})
	p1 := filepath.Join(tmp, "traversal.tgz")
	if err := os.WriteFile(p1, traversal, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := extractTarGz(p1, filepath.Join(tmp, "out1"), map[string]string{"antigravity": "agy"}, []string{"antigravity"}); err == nil {
		t.Fatal("expected traversal rejection")
	}

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	_ = tw.WriteHeader(&tar.Header{Name: "antigravity", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
	_ = tw.Close()
	_ = gw.Close()
	p2 := filepath.Join(tmp, "symlink.tgz")
	if err := os.WriteFile(p2, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := extractTarGz(p2, filepath.Join(tmp, "out2"), map[string]string{"antigravity": "agy"}, []string{"antigravity"}); err == nil {
		t.Fatal("expected symlink rejection")
	}
}

func TestValidateDownloadURL(t *testing.T) {
	hosts := []string{"downloads.claude.ai"}
	if err := validateDownloadURL("https://downloads.claude.ai/a/b", hosts, false); err != nil {
		t.Fatalf("unexpected error for allowed host: %v", err)
	}
	if err := validateDownloadURL("http://downloads.claude.ai/a/b", hosts, false); err == nil {
		t.Fatal("expected HTTP rejection")
	}
	if err := validateDownloadURL("https://example.invalid/a/b", hosts, false); err == nil {
		t.Fatal("expected disallowed host rejection")
	}
	if err := validateDownloadURL("http://127.0.0.1:8080/a", hosts, false); err == nil {
		t.Fatal("expected loopback HTTP rejection when allowLoopback=false")
	}
}
