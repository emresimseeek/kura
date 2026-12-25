package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallWindowsPrograms(t *testing.T) {
	claudeBin := []byte("MZ-claude")
	codexArchive := makeTarGz(t, map[string][]byte{
		"bin/codex.exe":                                   []byte("MZ-codex"),
		"bin/codex-code-mode-host.exe":                    []byte("MZ-host"),
		"codex-resources/codex-command-runner.exe":        []byte("MZ-runner"),
		"codex-resources/codex-windows-sandbox-setup.exe": []byte("MZ-setup"),
		"codex-path/rg.exe":                               []byte("MZ-rg"),
	})
	codexArchiveSum := sha256Hex(codexArchive)
	codexSums := []byte(codexArchiveSum + "  codex-package-x86_64-pc-windows-msvc.tar.gz\n")
	codexSumsSum := sha256Hex(codexSums)
	agyBin := []byte("MZ-agy")
	openCodeArchive := makeTarGz(t, map[string][]byte{
		"package/bin/opencode.exe": []byte("MZ-opencode"),
	})

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/claude/latest":
			_, _ = w.Write([]byte("2.1.358\n"))
		case "/claude/2.1.358/manifest.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": "2.1.358",
				"platforms": map[string]any{
					"win32-x64": map[string]any{
						"binary":   "claude.exe",
						"checksum": sha256Hex(claudeBin),
						"size":     len(claudeBin),
					},
				},
			})
		case "/claude/2.1.358/win32-x64/claude.exe":
			_, _ = w.Write(claudeBin)
		case "/codex/channels/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "rust-v0.180.0",
				"assets": []map[string]any{
					{"name": "codex-package-x86_64-pc-windows-msvc.tar.gz", "digest": "sha256:" + codexArchiveSum},
					{"name": "codex-package_SHA256SUMS", "digest": "sha256:" + codexSumsSum},
				},
			})
		case "/codex/releases/0.180.0/codex-package_SHA256SUMS":
			_, _ = w.Write(codexSums)
		case "/codex/releases/0.180.0/codex-package-x86_64-pc-windows-msvc.tar.gz":
			_, _ = w.Write(codexArchive)
		case "/agy/manifests/windows_amd64.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": "1.6.4",
				"url":     srvURL + "/agy/cli_windows_x64.exe",
				"sha512":  sha512Hex(agyBin),
			})
		case "/agy/cli_windows_x64.exe":
			_, _ = w.Write(agyBin)
		case "/opencode/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version":  "2.6.7",
				"metadata": map[string]any{"package": "@opencode/cli"},
			})
		case "/npm/@opencode%2fcli-windows-x64/2.6.7", "/npm/@opencode/cli-windows-x64/2.6.7":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"dist": map[string]any{
					"tarball":   srvURL + "/npm/opencode-win.tgz",
					"integrity": sha512SRI(openCodeArchive),
				},
			})
		case "/npm/opencode-win.tgz":
			_, _ = w.Write(openCodeArchive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	shareDir := filepath.Join(tmp, "share")
	for _, prog := range []struct {
		name string
		file string
		want string
	}{
		{"claude", "claude.exe", string(claudeBin)},
		{"codex", "codex.exe", "MZ-codex"},
		{"antigravity", "agy.exe", string(agyBin)},
		{"opencode", "opencode.exe", "MZ-opencode"},
	} {
		res, err := Install(context.Background(), InstallOptions{
			Program:    prog.name,
			BinDir:     binDir,
			ShareDir:   shareDir,
			goos:       "windows",
			goarch:     "amd64",
			cpuChecked: true,
			hasAVX2:    true,
			endpoints:  testEndpoints(srv.URL),
		})
		if err != nil {
			t.Fatalf("Install %s on windows: %v", prog.name, err)
		}
		if filepath.Base(res.Path) != prog.file {
			t.Fatalf("%s installed to %s, want %s", prog.name, res.Path, prog.file)
		}
		data, err := os.ReadFile(res.Path)
		if err != nil || string(data) != prog.want {
			t.Fatalf("%s content mismatch: got %q err=%v", prog.name, string(data), err)
		}
		if prog.name == "codex" {
			helper := filepath.Join(shareDir, "codex", "0.180.0", "codex-resources", "codex-windows-sandbox-setup.exe")
			if _, err := os.Stat(helper); err != nil {
				t.Fatalf("expected codex helper %s: %v", helper, err)
			}
		}
	}

	// Missing native Windows binary reports a clear one-sentence error.
	_, err := Install(context.Background(), InstallOptions{
		Program:   "claude",
		BinDir:    binDir,
		ShareDir:  shareDir,
		goos:      "windows",
		goarch:    "arm64",
		endpoints: testEndpoints(srv.URL),
	})
	if err == nil || !strings.Contains(err.Error(), "no native Windows version") {
		t.Fatalf("expected native Windows error, got %v", err)
	}
}
