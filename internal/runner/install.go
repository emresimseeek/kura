package runner

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

const (
	defaultClaudeBaseURL = "https://downloads.claude.ai/claude-code-releases"
	defaultCodexBaseURL  = "https://releases.openai.com/codex"
	defaultCodexGHAPIURL = "https://api.github.com/repos/openai/codex/releases"
	defaultCodexGHWebURL = "https://github.com/openai/codex/releases/download"
	defaultAGYBaseURL    = "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app"
	defaultOpenCodeURL   = "https://opencode.ai/update/api/latest/cli/npm"
	defaultNPMRegistry   = "https://registry.npmjs.org"

	maxMetadataBytes = 4 << 20
	maxDownloadBytes = 1 << 30
	maxBinaryBytes   = 1 << 30
	metadataTimeout  = 30 * time.Second
	downloadTimeout  = 5 * time.Minute
)

var (
	semverRe      = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.]+)?$`)
	codexSemverRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-alpha(?:\.[0-9]+){0,2}|-beta(?:\.[0-9]+)?)?$`)
	sha256HexRe   = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	sha512HexRe   = regexp.MustCompile(`^[0-9a-fA-F]{128}$`)
)

type installEndpoints struct {
	claudeBaseURL string
	codexBaseURL  string
	codexGHAPIURL string
	codexGHWebURL string
	agyBaseURL    string
	openCodeURL   string
	npmRegistry   string

	claudeHosts   []string
	codexHosts    []string
	agyHosts      []string
	openCodeHosts []string
	allowLoopback bool
}

func defaultInstallEndpoints() installEndpoints {
	return installEndpoints{
		claudeBaseURL: defaultClaudeBaseURL,
		codexBaseURL:  defaultCodexBaseURL,
		codexGHAPIURL: defaultCodexGHAPIURL,
		codexGHWebURL: defaultCodexGHWebURL,
		agyBaseURL:    defaultAGYBaseURL,
		openCodeURL:   defaultOpenCodeURL,
		npmRegistry:   defaultNPMRegistry,
		claudeHosts:   []string{"downloads.claude.ai"},
		codexHosts: []string{
			"releases.openai.com",
			"api.github.com",
			"github.com",
			"objects.githubusercontent.com",
			"release-assets.githubusercontent.com",
		},
		agyHosts: []string{
			"antigravity-cli-auto-updater-974169037036.us-central1.run.app",
			"storage.googleapis.com",
		},
		openCodeHosts: []string{
			"opencode.ai",
			"registry.npmjs.org",
		},
	}
}

// InstallOptions controls how Install downloads and verifies one coding agent program.
type InstallOptions struct {
	Program  string
	Version  string
	BinDir   string
	ShareDir string
	Out      io.Writer

	// Optional overrides for testing.
	goos       string
	goarch     string
	musl       *bool
	cpuChecked bool
	hasAVX2    bool
	missingSSE bool
	httpClient *http.Client
	endpoints  *installEndpoints
}

// InstallResult describes an installed program binary.
type InstallResult struct {
	Program  string
	Version  string
	Path     string
	Verified string
	Note     string
}

// NormalizeProgramName maps common CLI aliases to Kura's canonical program names.
func NormalizeProgramName(name string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "claude", "claude-code", "claude code":
		return program.ClaudeCode, nil
	case "codex":
		return program.Codex, nil
	case "antigravity", "agy":
		return program.Antigravity, nil
	case "opencode":
		return program.OpenCode, nil
	default:
		return "", fmt.Errorf("unknown program %q (expected claude, codex, antigravity, or opencode)", name)
	}
}

// DefaultBinDir returns $HOME/.local/bin on Unix, or %LOCALAPPDATA%\kura\bin on Windows.
func DefaultBinDir() (string, error) {
	if runtime.GOOS == "windows" {
		if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
			return filepath.Join(filepath.Clean(local), "kura", "bin"), nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", errors.New("cannot locate home directory")
	}
	return filepath.Join(home, ".local", "bin"), nil
}

// DefaultShareDir returns $XDG_DATA_HOME/kura-runner (or $HOME/.local/share/kura-runner)
// on Unix, and %LOCALAPPDATA%\kura-runner on Windows.
func DefaultShareDir() (string, error) {
	if runtime.GOOS == "windows" {
		if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
			return filepath.Join(filepath.Clean(local), "kura-runner"), nil
		}
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(filepath.Clean(xdg), "kura-runner"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", errors.New("cannot locate home directory")
	}
	return filepath.Join(home, ".local", "share", "kura-runner"), nil
}

// Install downloads one agent program from its maker's official address, verifies
// the published checksum, and installs it atomically into BinDir (and ShareDir for
// multi-binary packages). It never runs automatically during a job.
func Install(ctx context.Context, opts InstallOptions) (InstallResult, error) {
	canon, err := NormalizeProgramName(opts.Program)
	if err != nil {
		return InstallResult{}, err
	}
	goos := opts.goos
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.goarch
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if goos != "linux" && goos != "darwin" && goos != "windows" {
		return InstallResult{}, fmt.Errorf("installing %s is supported on linux, macOS, and Windows, not %s", canon, goos)
	}
	if goarch != "amd64" && goarch != "arm64" {
		return InstallResult{}, fmt.Errorf("unsupported architecture %s", goarch)
	}

	binDir := strings.TrimSpace(opts.BinDir)
	if binDir == "" {
		binDir, err = DefaultBinDir()
		if err != nil {
			return InstallResult{}, err
		}
	}
	binDir, err = filepath.Abs(binDir)
	if err != nil {
		return InstallResult{}, err
	}
	shareDir := strings.TrimSpace(opts.ShareDir)
	if shareDir == "" {
		shareDir, err = DefaultShareDir()
		if err != nil {
			return InstallResult{}, err
		}
	}
	shareDir, err = filepath.Abs(shareDir)
	if err != nil {
		return InstallResult{}, err
	}

	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return InstallResult{}, err
	}
	if err := os.MkdirAll(shareDir, 0o700); err != nil {
		return InstallResult{}, err
	}

	musl := false
	if goos == "linux" {
		if opts.musl != nil {
			musl = *opts.musl
		} else {
			musl = detectLinuxMusl()
		}
	}

	ep := defaultInstallEndpoints()
	if opts.endpoints != nil {
		ep = *opts.endpoints
	}

	stageRoot := filepath.Join(shareDir, ".tmp")
	if err := os.MkdirAll(stageRoot, 0o700); err != nil {
		return InstallResult{}, err
	}
	tmpDir, err := os.MkdirTemp(stageRoot, "install-*")
	if err != nil {
		return InstallResult{}, err
	}
	defer os.RemoveAll(tmpDir)

	base := opts.httpClient
	if base == nil {
		base = &http.Client{
			Transport: http.DefaultTransport,
		}
	}

	switch canon {
	case program.ClaudeCode:
		return installClaude(ctx, base, ep, opts.Version, goos, goarch, musl, binDir, tmpDir, opts.Out)
	case program.Codex:
		return installCodex(ctx, base, ep, opts.Version, goos, goarch, binDir, shareDir, tmpDir, opts.Out)
	case program.Antigravity:
		return installAntigravity(ctx, base, ep, opts.Version, goos, goarch, musl, binDir, tmpDir, opts.Out)
	case program.OpenCode:
		hasAVX2, missingSSE := opts.hasAVX2, opts.missingSSE
		if !opts.cpuChecked && goos == "linux" && goarch == "amd64" {
			hasAVX2, missingSSE = detectLinuxX64CPU()
		} else if !opts.cpuChecked && goos == "windows" && goarch == "amd64" {
			hasAVX2 = true
		}
		if missingSSE {
			return InstallResult{}, errors.New("opencode requires an x86-64 CPU with SSE4.2 and POPCNT")
		}
		return installOpenCode(ctx, base, ep, opts.Version, goos, goarch, musl, hasAVX2, binDir, tmpDir, opts.Out)
	default:
		return InstallResult{}, fmt.Errorf("unsupported program %q", canon)
	}
}

func installClaude(ctx context.Context, base *http.Client, ep installEndpoints, reqVer, goos, goarch string, musl bool, binDir, tmpDir string, out io.Writer) (InstallResult, error) {
	arch := goarch
	if arch == "amd64" {
		arch = "x64"
	}
	osName := goos
	binName := "claude"
	if goos == "windows" {
		osName = "win32"
		binName = "claude.exe"
	}
	platform := osName + "-" + arch
	if goos == "linux" && musl {
		platform += "-musl"
	}

	ver := strings.TrimPrefix(strings.TrimSpace(reqVer), "v")
	if ver == "" || ver == "latest" || ver == "stable" {
		channel := "latest"
		if ver == "stable" {
			channel = "stable"
		}
		body, err := fetchBytes(ctx, base, ep.claudeBaseURL+"/"+channel, ep.claudeHosts, ep.allowLoopback, 4<<10)
		if err != nil {
			return InstallResult{}, fmt.Errorf("fetch claude %s version: %w", channel, err)
		}
		ver = strings.TrimSpace(string(body))
	}
	if !semverRe.MatchString(ver) {
		return InstallResult{}, fmt.Errorf("invalid claude version %q", ver)
	}

	manifestURL := ep.claudeBaseURL + "/" + ver + "/manifest.json"
	manifestRaw, err := fetchBytes(ctx, base, manifestURL, ep.claudeHosts, ep.allowLoopback, maxMetadataBytes)
	if err != nil {
		return InstallResult{}, fmt.Errorf("fetch claude manifest: %w", err)
	}
	var manifest struct {
		Version   string `json:"version"`
		Platforms map[string]struct {
			Binary   string `json:"binary"`
			Checksum string `json:"checksum"`
			Size     int64  `json:"size"`
		} `json:"platforms"`
	}
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return InstallResult{}, fmt.Errorf("parse claude manifest: %w", err)
	}
	if manifest.Version != "" && manifest.Version != ver {
		return InstallResult{}, fmt.Errorf("claude manifest version mismatch: got %q, expected %q", manifest.Version, ver)
	}
	entry, ok := manifest.Platforms[platform]
	if !ok {
		if goos == "windows" {
			return InstallResult{}, fmt.Errorf("claude %s has no native Windows version for %s.", ver, platform)
		}
		return InstallResult{}, fmt.Errorf("claude %s has no binary for %s", ver, platform)
	}
	if !sha256HexRe.MatchString(entry.Checksum) {
		return InstallResult{}, fmt.Errorf("claude manifest has invalid checksum for %s", platform)
	}
	if entry.Size <= 0 || entry.Size > maxBinaryBytes {
		return InstallResult{}, fmt.Errorf("claude manifest has invalid size for %s", platform)
	}
	remoteBin := binName
	if entry.Binary != "" {
		if entry.Binary != "claude" && entry.Binary != "claude.exe" {
			return InstallResult{}, fmt.Errorf("claude manifest has unexpected binary name %q", entry.Binary)
		}
		remoteBin = entry.Binary
	}

	progress(out, "Downloading claude %s (%s)...\n", ver, platform)
	binURL := ep.claudeBaseURL + "/" + ver + "/" + platform + "/" + remoteBin
	staged := filepath.Join(tmpDir, binName)
	n, sumHex, err := downloadSHA256(ctx, base, binURL, ep.claudeHosts, ep.allowLoopback, staged, entry.Size)
	if err != nil {
		return InstallResult{}, fmt.Errorf("download claude: %w", err)
	}
	if n != entry.Size {
		return InstallResult{}, fmt.Errorf("claude size mismatch: got %d bytes, expected %d", n, entry.Size)
	}
	if !equalHex(sumHex, entry.Checksum) {
		return InstallResult{}, errors.New("claude SHA-256 checksum mismatch")
	}

	dst := filepath.Join(binDir, binName)
	if err := installFileAtomic(staged, dst, 0o755); err != nil {
		return InstallResult{}, err
	}
	return InstallResult{
		Program:  program.ClaudeCode,
		Version:  ver,
		Path:     dst,
		Verified: "sha256 and exact size from manifest.json",
		Note:     "detached PGP signature manifest.json.sig is published by Anthropic; verify externally with gpg if required",
	}, nil
}

type codexReleaseDoc struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name   string `json:"name"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

func installCodex(ctx context.Context, base *http.Client, ep installEndpoints, reqVer, goos, goarch string, binDir, shareDir, tmpDir string, out io.Writer) (InstallResult, error) {
	var target string
	switch goos + "/" + goarch {
	case "linux/amd64":
		target = "x86_64-unknown-linux-musl"
	case "linux/arm64":
		target = "aarch64-unknown-linux-musl"
	case "darwin/amd64":
		target = "x86_64-apple-darwin"
	case "darwin/arm64":
		target = "aarch64-apple-darwin"
	case "windows/amd64":
		target = "x86_64-pc-windows-msvc"
	case "windows/arm64":
		target = "aarch64-pc-windows-msvc"
	default:
		return InstallResult{}, fmt.Errorf("unsupported codex platform %s/%s", goos, goarch)
	}

	ver := strings.TrimSpace(reqVer)
	ver = strings.TrimPrefix(ver, "rust-v")
	ver = strings.TrimPrefix(ver, "v")
	if ver == "" || ver == "latest" {
		ver = "latest"
	} else if !codexSemverRe.MatchString(ver) {
		return InstallResult{}, fmt.Errorf("invalid codex version %q", ver)
	}

	meta, resolvedVer, fromPrimary, err := fetchCodexRelease(ctx, base, ep, ver)
	if err != nil {
		return InstallResult{}, err
	}
	assetName := "codex-package-" + target + ".tar.gz"
	sumsName := "codex-package_SHA256SUMS"
	assetDigest, ok := findCodexAssetSHA256(meta, assetName)
	if !ok {
		return InstallResult{}, fmt.Errorf("codex %s release metadata lacks SHA-256 digest for %s", resolvedVer, assetName)
	}
	sumsDigest, ok := findCodexAssetSHA256(meta, sumsName)
	if !ok {
		return InstallResult{}, fmt.Errorf("codex %s release metadata lacks SHA-256 digest for %s", resolvedVer, sumsName)
	}

	assetBase := ep.codexGHWebURL + "/rust-v" + resolvedVer
	if fromPrimary {
		assetBase = ep.codexBaseURL + "/releases/" + resolvedVer
	}

	sumsPath := filepath.Join(tmpDir, sumsName)
	if _, gotSumsHex, err := downloadSHA256(ctx, base, assetBase+"/"+sumsName, ep.codexHosts, ep.allowLoopback, sumsPath, maxMetadataBytes); err != nil {
		return InstallResult{}, fmt.Errorf("download codex checksums: %w", err)
	} else if !equalHex(gotSumsHex, sumsDigest) {
		return InstallResult{}, errors.New("codex SHA256SUMS digest mismatch")
	}
	sumsRaw, err := os.ReadFile(sumsPath)
	if err != nil {
		return InstallResult{}, err
	}
	sumsEntry, ok := parseSHA256SumsEntry(sumsRaw, assetName)
	if !ok {
		return InstallResult{}, fmt.Errorf("%s not found in %s", assetName, sumsName)
	}
	if !equalHex(sumsEntry, assetDigest) {
		return InstallResult{}, errors.New("codex release metadata digest does not match SHA256SUMS")
	}

	progress(out, "Downloading codex %s (%s)...\n", resolvedVer, target)
	archivePath := filepath.Join(tmpDir, assetName)
	if _, gotHex, err := downloadSHA256(ctx, base, assetBase+"/"+assetName, ep.codexHosts, ep.allowLoopback, archivePath, maxDownloadBytes); err != nil {
		return InstallResult{}, fmt.Errorf("download codex archive: %w", err)
	} else if !equalHex(gotHex, assetDigest) {
		return InstallResult{}, errors.New("codex archive SHA-256 checksum mismatch")
	}

	relRoot := filepath.Join(shareDir, "codex", resolvedVer)
	stageRel := filepath.Join(tmpDir, "codex-release")
	want := map[string]string{
		"bin/codex":                "bin/codex",
		"bin/codex-code-mode-host": "bin/codex-code-mode-host",
		"bin/codex-exec-server":    "bin/codex-exec-server",
	}
	required := []string{"bin/codex"}
	installBins := []string{"bin/codex", "bin/codex-code-mode-host", "bin/codex-exec-server"}
	if goos == "windows" {
		want = map[string]string{
			"bin/codex.exe":                                   "bin/codex.exe",
			"bin/codex-code-mode-host.exe":                    "bin/codex-code-mode-host.exe",
			"bin/codex-exec-server.exe":                       "bin/codex-exec-server.exe",
			"codex-resources/codex-command-runner.exe":        "codex-resources/codex-command-runner.exe",
			"codex-resources/codex-windows-sandbox-setup.exe": "codex-resources/codex-windows-sandbox-setup.exe",
			"codex-path/rg.exe":                               "codex-path/rg.exe",
		}
		required = []string{"bin/codex.exe"}
		installBins = []string{"bin/codex.exe", "bin/codex-code-mode-host.exe", "bin/codex-exec-server.exe"}
	}
	found, err := extractTarGz(archivePath, stageRel, want, required)
	if err != nil {
		return InstallResult{}, fmt.Errorf("extract codex archive: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(relRoot), 0o700); err != nil {
		return InstallResult{}, err
	}
	// Replace an existing directory for this version cleanly if re-installing.
	backupRel := ""
	if _, err := os.Stat(relRoot); err == nil {
		backupRel = relRoot + ".old-" + filepath.Base(tmpDir)
		if err := os.Rename(relRoot, backupRel); err != nil {
			return InstallResult{}, err
		}
	}
	if err := os.Rename(stageRel, relRoot); err != nil {
		if backupRel != "" {
			_ = os.Rename(backupRel, relRoot)
		}
		return InstallResult{}, err
	}
	if backupRel != "" {
		_ = os.RemoveAll(backupRel)
	}

	for _, rel := range installBins {
		if !found[rel] {
			continue
		}
		name := path.Base(rel)
		src := filepath.Join(relRoot, filepath.FromSlash(rel))
		dstBin := filepath.Join(binDir, name)
		if goos == "windows" {
			if err := installFileAtomic(src, dstBin, 0o755); err != nil {
				return InstallResult{}, err
			}
		} else {
			if err := replaceSymlinkAtomic(src, dstBin); err != nil {
				return InstallResult{}, err
			}
		}
	}
	mainName := "codex"
	note := "sigstore bundle (.sigstore) is published on the release; verify externally with cosign if required"
	if goos == "windows" {
		mainName = "codex.exe"
		note = fmt.Sprintf("companion binaries were extracted to %s; sigstore bundle (.sigstore) is published on the release for optional cosign verification", relRoot)
	}
	dst := filepath.Join(binDir, mainName)
	return InstallResult{
		Program:  program.Codex,
		Version:  resolvedVer,
		Path:     dst,
		Verified: "sha256 from release metadata and codex-package_SHA256SUMS",
		Note:     note,
	}, nil
}

func fetchCodexRelease(ctx context.Context, base *http.Client, ep installEndpoints, ver string) (codexReleaseDoc, string, bool, error) {
	primaryURL := ep.codexBaseURL + "/channels/latest"
	ghURL := ep.codexGHAPIURL + "/latest"
	if ver != "latest" {
		primaryURL = ep.codexBaseURL + "/releases/" + ver + "/release.json"
		ghURL = ep.codexGHAPIURL + "/tags/rust-v" + ver
	}
	if raw, err := fetchBytes(ctx, base, primaryURL, ep.codexHosts, ep.allowLoopback, maxMetadataBytes); err == nil {
		var doc codexReleaseDoc
		if json.Unmarshal(raw, &doc) == nil {
			if resolved, err := codexTagVersion(doc.TagName, ver); err == nil {
				return doc, resolved, true, nil
			}
		}
	}
	raw, err := fetchBytes(ctx, base, ghURL, ep.codexHosts, ep.allowLoopback, maxMetadataBytes)
	if err != nil {
		return codexReleaseDoc{}, "", false, fmt.Errorf("fetch codex release metadata: %w", err)
	}
	var doc codexReleaseDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return codexReleaseDoc{}, "", false, fmt.Errorf("parse codex release metadata: %w", err)
	}
	resolved, err := codexTagVersion(doc.TagName, ver)
	if err != nil {
		return codexReleaseDoc{}, "", false, err
	}
	return doc, resolved, false, nil
}

func codexTagVersion(tag, reqVer string) (string, error) {
	if !strings.HasPrefix(tag, "rust-v") {
		return "", fmt.Errorf("unexpected codex tag %q", tag)
	}
	resolved := strings.TrimPrefix(tag, "rust-v")
	if !codexSemverRe.MatchString(resolved) {
		return "", fmt.Errorf("invalid codex release version %q", resolved)
	}
	if reqVer != "latest" && resolved != reqVer {
		return "", fmt.Errorf("codex release version mismatch: got %q, expected %q", resolved, reqVer)
	}
	return resolved, nil
}

func findCodexAssetSHA256(doc codexReleaseDoc, name string) (string, bool) {
	for _, a := range doc.Assets {
		if a.Name != name {
			continue
		}
		d, ok := strings.CutPrefix(a.Digest, "sha256:")
		if ok && sha256HexRe.MatchString(d) {
			return strings.ToLower(d), true
		}
		return "", false
	}
	return "", false
}

func parseSHA256SumsEntry(data []byte, asset string) (string, bool) {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		if fields[1] == asset && sha256HexRe.MatchString(fields[0]) {
			return strings.ToLower(fields[0]), true
		}
	}
	return "", false
}

func installAntigravity(ctx context.Context, base *http.Client, ep installEndpoints, reqVer, goos, goarch string, musl bool, binDir, tmpDir string, out io.Writer) (InstallResult, error) {
	if goos == "linux" && musl {
		return InstallResult{}, errors.New("antigravity requires glibc on Linux; musl libc (such as Alpine) is not supported")
	}
	platform := goos + "_" + goarch
	manifestURL := ep.agyBaseURL + "/manifests/" + platform + ".json"
	raw, err := fetchBytes(ctx, base, manifestURL, ep.agyHosts, ep.allowLoopback, maxMetadataBytes)
	if err != nil {
		return InstallResult{}, fmt.Errorf("fetch antigravity manifest: %w", err)
	}
	var manifest struct {
		Version string `json:"version"`
		URL     string `json:"url"`
		SHA512  string `json:"sha512"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return InstallResult{}, fmt.Errorf("parse antigravity manifest: %w", err)
	}
	if !semverRe.MatchString(manifest.Version) {
		return InstallResult{}, fmt.Errorf("invalid antigravity manifest version %q", manifest.Version)
	}
	if !sha512HexRe.MatchString(manifest.SHA512) {
		return InstallResult{}, errors.New("invalid antigravity manifest sha512 checksum")
	}
	if want := strings.TrimPrefix(strings.TrimSpace(reqVer), "v"); want != "" && want != "latest" && want != manifest.Version {
		return InstallResult{}, fmt.Errorf("antigravity manifest serves only the current version (%s), not %s", manifest.Version, want)
	}
	if err := validateDownloadURL(manifest.URL, ep.agyHosts, ep.allowLoopback); err != nil {
		return InstallResult{}, fmt.Errorf("invalid antigravity download url: %w", err)
	}

	progress(out, "Downloading antigravity %s (%s)...\n", manifest.Version, platform)
	isTarGz := strings.Contains(manifest.URL, ".tar.gz")
	payloadPath := filepath.Join(tmpDir, "agy.payload")
	if _, gotHex, err := downloadSHA512(ctx, base, manifest.URL, ep.agyHosts, ep.allowLoopback, payloadPath, maxDownloadBytes); err != nil {
		return InstallResult{}, fmt.Errorf("download antigravity: %w", err)
	} else if !equalHex(gotHex, manifest.SHA512) {
		return InstallResult{}, errors.New("antigravity SHA-512 checksum mismatch")
	}

	staged := payloadPath
	if isTarGz {
		extractDir := filepath.Join(tmpDir, "agy-extract")
		want := map[string]string{"antigravity": "agy"}
		if _, err := extractTarGz(payloadPath, extractDir, want, []string{"antigravity"}); err != nil {
			return InstallResult{}, fmt.Errorf("extract antigravity archive: %w", err)
		}
		staged = filepath.Join(extractDir, "agy")
	}
	binName := "agy"
	if goos == "windows" {
		binName = "agy.exe"
	}
	dst := filepath.Join(binDir, binName)
	if err := installFileAtomic(staged, dst, 0o755); err != nil {
		return InstallResult{}, err
	}
	return InstallResult{
		Program:  program.Antigravity,
		Version:  manifest.Version,
		Path:     dst,
		Verified: "sha512 from official platform manifest",
		Note:     "Antigravity's official installer notes that agy self-updates in the background during regular runs",
	}, nil
}

func installOpenCode(ctx context.Context, base *http.Client, ep installEndpoints, reqVer, goos, goarch string, musl, hasAVX2 bool, binDir, tmpDir string, out io.Writer) (InstallResult, error) {
	arch := goarch
	if arch == "amd64" {
		arch = "x64"
	}
	target := goos + "-" + arch
	if goarch == "amd64" && goos == "linux" && !hasAVX2 {
		target += "-baseline"
	}
	if goos == "linux" && musl {
		target += "-musl"
	}

	ver := strings.TrimPrefix(strings.TrimSpace(reqVer), "v")
	scope := "@opencode"
	if ver == "" || ver == "latest" {
		raw, err := fetchBytes(ctx, base, ep.openCodeURL, ep.openCodeHosts, ep.allowLoopback, maxMetadataBytes)
		if err != nil {
			return InstallResult{}, fmt.Errorf("fetch opencode latest version: %w", err)
		}
		var meta struct {
			Version  string `json:"version"`
			Package  string `json:"package"`
			Metadata struct {
				Package string `json:"package"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(raw, &meta); err != nil {
			return InstallResult{}, fmt.Errorf("parse opencode latest metadata: %w", err)
		}
		ver = strings.TrimSpace(meta.Version)
		pkg := strings.TrimSpace(meta.Metadata.Package)
		if pkg == "" {
			pkg = strings.TrimSpace(meta.Package)
		}
		if strings.HasSuffix(pkg, "/cli") {
			scope = strings.TrimSuffix(pkg, "/cli")
		}
	}
	if !semverRe.MatchString(ver) {
		return InstallResult{}, fmt.Errorf("invalid opencode version %q", ver)
	}

	candidates := []string{scope + "/cli-" + target}
	if strings.HasPrefix(ver, "1.") || strings.HasPrefix(ver, "0.") {
		candidates = []string{"opencode-" + target}
	} else if scope != "@opencode-ai" && strings.TrimSpace(reqVer) != "" && reqVer != "latest" {
		candidates = append(candidates, "@opencode-ai/cli-"+target)
	}

	var npmMeta struct {
		Dist struct {
			Tarball   string `json:"tarball"`
			Integrity string `json:"integrity"`
		} `json:"dist"`
	}
	var lastErr error
	for _, pkg := range candidates {
		escaped := strings.ReplaceAll(pkg, "/", "%2f")
		metaURL := ep.npmRegistry + "/" + escaped + "/" + ver
		raw, err := fetchBytes(ctx, base, metaURL, ep.openCodeHosts, ep.allowLoopback, maxMetadataBytes)
		if err != nil {
			lastErr = err
			continue
		}
		if err := json.Unmarshal(raw, &npmMeta); err != nil {
			lastErr = fmt.Errorf("parse npm metadata for %s@%s: %w", pkg, ver, err)
			continue
		}
		lastErr = nil
		break
	}
	if lastErr != nil {
		return InstallResult{}, fmt.Errorf("fetch opencode package metadata: %w", lastErr)
	}
	expectedSRI, err := parseSHA512SRI(npmMeta.Dist.Integrity)
	if err != nil {
		return InstallResult{}, fmt.Errorf("invalid opencode npm integrity checksum: %w", err)
	}
	if err := validateDownloadURL(npmMeta.Dist.Tarball, ep.openCodeHosts, ep.allowLoopback); err != nil {
		return InstallResult{}, fmt.Errorf("invalid opencode tarball url: %w", err)
	}

	progress(out, "Downloading opencode %s (%s)...\n", ver, target)
	archivePath := filepath.Join(tmpDir, "opencode.tgz")
	if _, gotSum, err := downloadSHA512Raw(ctx, base, npmMeta.Dist.Tarball, ep.openCodeHosts, ep.allowLoopback, archivePath, maxDownloadBytes); err != nil {
		return InstallResult{}, fmt.Errorf("download opencode archive: %w", err)
	} else if subtle.ConstantTimeCompare(gotSum, expectedSRI) != 1 {
		return InstallResult{}, errors.New("opencode SHA-512 integrity mismatch")
	}

	extractDir := filepath.Join(tmpDir, "opencode-extract")
	entryName := "package/bin/opencode"
	binName := "opencode"
	if goos == "windows" {
		entryName = "package/bin/opencode.exe"
		binName = "opencode.exe"
	}
	want := map[string]string{entryName: binName}
	if _, err := extractTarGz(archivePath, extractDir, want, []string{entryName}); err != nil {
		return InstallResult{}, fmt.Errorf("extract opencode archive: %w", err)
	}
	dst := filepath.Join(binDir, binName)
	if err := installFileAtomic(filepath.Join(extractDir, binName), dst, 0o755); err != nil {
		return InstallResult{}, err
	}
	return InstallResult{
		Program:  program.OpenCode,
		Version:  ver,
		Path:     dst,
		Verified: "sha512 integrity from npm registry metadata",
	}, nil
}

func parseSHA512SRI(s string) ([]byte, error) {
	b64, ok := strings.CutPrefix(strings.TrimSpace(s), "sha512-")
	if !ok || b64 == "" {
		return nil, errors.New("missing sha512- prefix")
	}
	sum, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	if len(sum) != sha512.Size {
		return nil, fmt.Errorf("unexpected sha512 digest length %d", len(sum))
	}
	return sum, nil
}

func validateDownloadURL(raw string, allowedHosts []string, allowLoopback bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("malformed URL %q", raw)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	switch scheme {
	case "https":
	case "http":
		if allowLoopback && isLoopbackHost(host) {
			return nil
		}
		return fmt.Errorf("refusing non-HTTPS URL %q", raw)
	default:
		return fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	if allowLoopback && isLoopbackHost(host) {
		return nil
	}
	for _, h := range allowedHosts {
		if host == strings.ToLower(h) {
			return nil
		}
	}
	return fmt.Errorf("host %q is not an allowed official download host", host)
}

func isLoopbackHost(host string) bool {
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func scopedHTTPClient(base *http.Client, allowedHosts []string, allowLoopback bool, timeout time.Duration) *http.Client {
	c := *base
	c.Timeout = timeout
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		if err := validateDownloadURL(req.URL.String(), allowedHosts, allowLoopback); err != nil {
			return fmt.Errorf("blocked redirect: %w", err)
		}
		prev := via[len(via)-1]
		if strings.EqualFold(prev.URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
			return errors.New("refused redirect downgrade from HTTPS to HTTP")
		}
		return nil
	}
	return &c
}

func fetchBytes(ctx context.Context, base *http.Client, rawURL string, allowedHosts []string, allowLoopback bool, limit int64) ([]byte, error) {
	if err := validateDownloadURL(rawURL, allowedHosts, allowLoopback); err != nil {
		return nil, err
	}
	client := scopedHTTPClient(base, allowedHosts, allowLoopback, metadataTimeout)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "kura-runner")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return data, nil
}

func downloadSHA256(ctx context.Context, base *http.Client, rawURL string, allowedHosts []string, allowLoopback bool, dst string, limit int64) (int64, string, error) {
	h := sha256.New()
	n, sum, err := downloadHashed(ctx, base, rawURL, allowedHosts, allowLoopback, dst, limit, h.Write, h.Sum)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(sum), nil
}

func downloadSHA512(ctx context.Context, base *http.Client, rawURL string, allowedHosts []string, allowLoopback bool, dst string, limit int64) (int64, string, error) {
	n, sum, err := downloadSHA512Raw(ctx, base, rawURL, allowedHosts, allowLoopback, dst, limit)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(sum), nil
}

func downloadSHA512Raw(ctx context.Context, base *http.Client, rawURL string, allowedHosts []string, allowLoopback bool, dst string, limit int64) (int64, []byte, error) {
	h := sha512.New()
	return downloadHashed(ctx, base, rawURL, allowedHosts, allowLoopback, dst, limit, h.Write, h.Sum)
}

func downloadHashed(ctx context.Context, base *http.Client, rawURL string, allowedHosts []string, allowLoopback bool, dst string, limit int64, writeHash func([]byte) (int, error), sumHash func([]byte) []byte) (int64, []byte, error) {
	if err := validateDownloadURL(rawURL, allowedHosts, allowLoopback); err != nil {
		return 0, nil, err
	}
	client := scopedHTTPClient(base, allowedHosts, allowLoopback, downloadTimeout)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", "kura-runner")
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, nil, fmt.Errorf("unexpected HTTP %d", resp.StatusCode)
	}

	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, nil, err
	}
	hw := hashWriter{fn: writeHash}
	n, copyErr := io.Copy(io.MultiWriter(f, hw), io.LimitReader(resp.Body, limit+1))
	closeErr := f.Close()
	if copyErr != nil {
		return 0, nil, copyErr
	}
	if closeErr != nil {
		return 0, nil, closeErr
	}
	if n > limit {
		return 0, nil, fmt.Errorf("download exceeds %d bytes", limit)
	}
	return n, sumHash(nil), nil
}

type hashWriter struct {
	fn func([]byte) (int, error)
}

func (w hashWriter) Write(p []byte) (int, error) { return w.fn(p) }

// extractTarGz extracts only exact allowlisted regular-file entries from archivePath into dstDir.
// Traversal paths, symlinks, hardlinks, devices, and duplicates are rejected.
func extractTarGz(archivePath, dstDir string, allow map[string]string, required []string) (map[string]bool, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	found := make(map[string]bool)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		clean := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if clean == "." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") || strings.Contains(clean, `\`) {
			return nil, fmt.Errorf("unsafe archive entry %q", hdr.Name)
		}
		relOut, wanted := allow[clean]
		if !wanted {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("archive entry %q is not a regular file", hdr.Name)
		}
		if found[clean] {
			return nil, fmt.Errorf("duplicate archive entry %q", hdr.Name)
		}
		if hdr.Size < 0 || hdr.Size > maxBinaryBytes {
			return nil, fmt.Errorf("archive entry %q exceeds size limit", hdr.Name)
		}

		outPath := filepath.Join(dstDir, filepath.FromSlash(relOut))
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return nil, err
		}
		outFile, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return nil, err
		}
		n, copyErr := io.Copy(outFile, io.LimitReader(tr, maxBinaryBytes+1))
		closeErr := outFile.Close()
		if copyErr != nil {
			return nil, copyErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if n > maxBinaryBytes || n != hdr.Size {
			return nil, fmt.Errorf("archive entry %q size mismatch", hdr.Name)
		}
		if err := os.Chmod(outPath, 0o755); err != nil {
			return nil, err
		}
		found[clean] = true
	}
	for _, req := range required {
		if !found[req] {
			return nil, fmt.Errorf("archive missing expected file %q", req)
		}
	}
	return found, nil
}

func installFileAtomic(src, dst string, mode os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".kura-install-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(tmp, in)
	_ = in.Close()
	if copyErr != nil {
		return copyErr
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	ok = true
	return nil
}

func replaceSymlinkAtomic(target, linkPath string) error {
	dir := filepath.Dir(linkPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpLink := filepath.Join(dir, fmt.Sprintf(".kura-link-%d-%s", os.Getpid(), filepath.Base(linkPath)))
	_ = os.Remove(tmpLink)
	if err := os.Symlink(target, tmpLink); err != nil {
		return err
	}
	if err := os.Rename(tmpLink, linkPath); err != nil {
		_ = os.Remove(tmpLink)
		return err
	}
	return nil
}

func equalHex(a, b string) bool {
	ab, err1 := hex.DecodeString(strings.ToLower(strings.TrimSpace(a)))
	bb, err2 := hex.DecodeString(strings.ToLower(strings.TrimSpace(b)))
	if err1 != nil || err2 != nil || len(ab) != len(bb) {
		return false
	}
	return subtle.ConstantTimeCompare(ab, bb) == 1
}

func detectLinuxMusl() bool {
	if _, err := os.Stat("/etc/alpine-release"); err == nil {
		return true
	}
	for _, p := range []string{"/lib/libc.musl-x86_64.so.1", "/lib/libc.musl-aarch64.so.1"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func detectLinuxX64CPU() (hasAVX2, missingSSE bool) {
	raw, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return true, false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "flags") {
			continue
		}
		_, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(val)
		var sse42, popcnt bool
		for _, f := range fields {
			switch f {
			case "avx2":
				hasAVX2 = true
			case "sse4_2":
				sse42 = true
			case "popcnt":
				popcnt = true
			}
		}
		return hasAVX2, !(sse42 && popcnt)
	}
	return true, false
}

func progress(w io.Writer, format string, args ...any) {
	if w != nil {
		_, _ = fmt.Fprintf(w, format, args...)
	}
}

var codexBinaryNames = []string{"codex", "codex-code-mode-host", "codex-exec-server"}

// resolveCodexVersionDir returns <shareDir>/codex/<version> if <binDir>/codex
// is a symlink pointing inside it, or "" otherwise.
func resolveCodexVersionDir(shareDir, binDir string) string {
	return resolveCodexTargetDir(shareDir, filepath.Join(binDir, "codex"))
}

func resolveCodexTargetDir(shareDir, linkPath string) string {
	codexRoot := filepath.Clean(filepath.Join(shareDir, "codex"))
	target, err := os.Readlink(linkPath)
	if err != nil || target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(linkPath), target)
	}
	target = filepath.Clean(target)
	rel, err := filepath.Rel(codexRoot, target)
	if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." {
		return ""
	}
	ver, _, ok := strings.Cut(rel, string(filepath.Separator))
	if !ok || ver == "" || ver == "." || ver == ".." {
		return ""
	}
	return filepath.Join(codexRoot, ver)
}

// pruneOldCodexVersions removes unused version directories under
// <shareDir>/codex/, keeping the current symlink target(s) in binDir and any
// directory in keepDirs (used by running Codex jobs).
func pruneOldCodexVersions(shareDir, binDir string, keepDirs map[string]bool) []string {
	return pruneOldCodexVersionsWithGuard(shareDir, binDir, keepDirs, nil)
}

func pruneOldCodexVersionsWithGuard(shareDir, binDir string, keepDirs map[string]bool, lockDir func(dir string) func()) []string {
	codexRoot := filepath.Clean(filepath.Join(shareDir, "codex"))
	st, err := os.Lstat(codexRoot)
	if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return nil
	}
	keep := map[string]bool{}
	foundCurrent := false
	for _, name := range codexBinaryNames {
		if dir := resolveCodexTargetDir(shareDir, filepath.Join(binDir, name)); dir != "" {
			keep[filepath.Clean(dir)] = true
			foundCurrent = true
		}
	}
	if !foundCurrent {
		return nil
	}
	for dir, v := range keepDirs {
		if v && dir != "" {
			keep[filepath.Clean(dir)] = true
		}
	}
	entries, err := os.ReadDir(codexRoot)
	if err != nil {
		return nil
	}
	var removed []string
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		dir := filepath.Clean(filepath.Join(codexRoot, e.Name()))
		if keep[dir] {
			continue
		}
		var unlock func()
		if lockDir != nil {
			unlock = lockDir(dir)
			if unlock == nil {
				continue
			}
		}
		if err := os.RemoveAll(dir); err == nil {
			removed = append(removed, dir)
		}
		if unlock != nil {
			unlock()
		}
	}
	return removed
}
