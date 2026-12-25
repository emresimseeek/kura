package update

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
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
	"slices"
	"strings"
	"time"
)

const (
	// DefaultReleaseBaseURL serves exact release assets from GitHub Releases.
	DefaultReleaseBaseURL = "https://github.com/emresimseeek/kura/releases/download"
	// DefaultReleasesAPIURL lists published Kura releases for manual updates without a server.
	DefaultReleasesAPIURL = "https://api.github.com/repos/emresimseeek/kura/releases"

	maxInstanceBytes    = 64 << 10
	maxReleasesBytes    = 8 << 20
	maxSumsBytes        = 1 << 20
	maxSigBytes         = 4096
	maxArchiveBytes     = 128 << 20
	maxBinaryBytes      = 256 << 20
	metadataTimeout     = 30 * time.Second
	downloadTimeout     = 5 * time.Minute
	versionProbeTimeout = 10 * time.Second
)

// DefaultAllowedHosts lists the HTTPS hosts permitted for GitHub release downloads.
var DefaultAllowedHosts = []string{
	"github.com",
	"objects.githubusercontent.com",
	"release-assets.githubusercontent.com",
}

// DefaultAPIHosts lists the HTTPS hosts permitted for the GitHub releases API.
var DefaultAPIHosts = []string{"api.github.com"}

// ErrBusy is returned when another update process holds update.lock.
var ErrBusy = errors.New("another update is already running")

var sha256HexRe = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// Options configures Check, Apply, and Undo. Zero fields use production defaults.
type Options struct {
	RunningVersion   string
	ServerURL        string
	ServerVersion    string
	RequestedVersion string
	Auto             bool

	StateDir string
	ExePath  string

	// Optional overrides for testing.
	PublicKeys     []string
	ReleaseBaseURL string
	ReleasesAPIURL string
	AllowedHosts   []string
	APIHosts       []string
	AllowLoopback  bool
	HTTPClient     *http.Client
	GOOS           string
	GOARCH         string
	Now            func() time.Time
	InContainer    func() bool
	ProbeVersion   func(ctx context.Context, binPath string) (string, error)
}

// Result summarizes what Check, Apply, or Undo did.
type Result struct {
	Action  string // "updated", "available", "current", "skipped", "undone"
	From    string
	To      string
	Message string
}

func (o Options) withDefaults() Options {
	if o.ReleaseBaseURL == "" {
		o.ReleaseBaseURL = DefaultReleaseBaseURL
	}
	if o.ReleasesAPIURL == "" {
		o.ReleasesAPIURL = DefaultReleasesAPIURL
	}
	if len(o.AllowedHosts) == 0 {
		o.AllowedHosts = DefaultAllowedHosts
	}
	if len(o.APIHosts) == 0 {
		o.APIHosts = DefaultAPIHosts
	}
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	if o.GOARCH == "" {
		o.GOARCH = runtime.GOARCH
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.InContainer == nil {
		o.InContainer = InContainer
	}
	if o.ProbeVersion == nil {
		o.ProbeVersion = ProbeVersion
	}
	if o.HTTPClient == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		o.HTTPClient = &http.Client{Transport: tr}
	}
	return o
}

func (o Options) publicKeys() ([]string, bool) {
	if o.PublicKeys != nil {
		return o.PublicKeys, true
	}
	return ReleasePublicKeys, false
}

// ArchiveName returns the release archive filename, expected binary filename
// inside the archive, and whether the archive is a zip file.
func ArchiveName(version, goos, goarch string) (archiveName, binName string, isZip bool, err error) {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if !IsReleaseVersion(v) {
		return "", "", false, fmt.Errorf("invalid release version %q", version)
	}
	switch goarch {
	case "amd64", "arm64":
	default:
		return "", "", false, fmt.Errorf("unsupported architecture %s", goarch)
	}
	switch goos {
	case "linux":
		return fmt.Sprintf("kura_%s_linux_%s.tar.gz", v, goarch), "kura", false, nil
	case "darwin":
		return fmt.Sprintf("kura_%s_macos_%s.tar.gz", v, goarch), "kura", false, nil
	case "windows":
		return fmt.Sprintf("kura_%s_windows_%s.zip", v, goarch), "kura.exe", true, nil
	default:
		return "", "", false, fmt.Errorf("unsupported operating system %s", goos)
	}
}

// Check inspects the target version without downloading release assets or modifying state.
func Check(ctx context.Context, opts Options) (Result, error) {
	opts = opts.withDefaults()
	stateDir := opts.StateDir
	if stateDir == "" {
		var err error
		stateDir, err = DefaultStateDir()
		if err != nil {
			return Result{}, err
		}
	}
	st, _ := LoadState(stateDir)
	serverVer := strings.TrimSpace(opts.ServerVersion)
	if serverVer == "" && strings.TrimSpace(opts.ServerURL) != "" {
		var err error
		serverVer, err = FetchServerVersion(ctx, opts.HTTPClient, opts.ServerURL, opts.AllowLoopback)
		if err != nil {
			return Result{}, err
		}
	}
	latest := ""
	if serverVer == "" && strings.TrimSpace(opts.RequestedVersion) == "" {
		var err error
		latest, err = FetchLatestRelease(ctx, opts.HTTPClient, opts.ReleasesAPIURL, opts.APIHosts, opts.AllowLoopback)
		if err != nil {
			return Result{}, err
		}
	}
	decision, err := SelectTarget(TargetInput{
		Running:          opts.RunningVersion,
		ServerVersion:    serverVer,
		RequestedVersion: opts.RequestedVersion,
		LatestRelease:    latest,
		SkipVersion:      st.SkipVersion,
		Auto:             false,
	})
	if err != nil {
		return Result{}, err
	}
	if decision.Skip {
		return Result{Action: "current", From: opts.RunningVersion, Message: fmt.Sprintf("kura %s: %s.", opts.RunningVersion, decision.Reason)}, nil
	}
	msg := fmt.Sprintf("Update available: %s -> %s.", opts.RunningVersion, decision.Version)
	keys, _ := opts.publicKeys()
	if _, err := ParsePublicKeys(keys); err != nil {
		msg += fmt.Sprintf(" Cannot update: %v.", err)
	} else {
		if exe, err := ResolveExecutable(opts.ExePath); err == nil {
			if mgr, ok := IsPackageManagerPath(exe); ok {
				msg += fmt.Sprintf(" Managed by %s.", mgr)
			} else if err := CheckWritable(exe); err != nil {
				msg += " Binary is not writable by this user."
			}
		}
	}
	return Result{Action: "available", From: opts.RunningVersion, To: decision.Version, Message: msg}, nil
}

// Apply checks guards, resolves the target version, verifies SHA256SUMS.sig,
// checks SHA-256 of the archive, extracts only the expected binary with a size
// cap, probes `<new> version`, and atomically exchanges the binary.
func Apply(ctx context.Context, opts Options) (Result, error) {
	opts = opts.withDefaults()
	if opts.Auto {
		if AutoDisabledEnv() {
			return Result{Action: "skipped", From: opts.RunningVersion, Message: "Automatic updates are disabled by KURA_AUTO_UPDATE."}, nil
		}
		if IsDevBuild(opts.RunningVersion) {
			return Result{Action: "skipped", From: opts.RunningVersion, Message: "Development build is never updated automatically."}, nil
		}
		if opts.InContainer() {
			return Result{Action: "skipped", From: opts.RunningVersion, Message: "Automatic updates are disabled inside containers."}, nil
		}
	}

	stateDir := opts.StateDir
	if stateDir == "" {
		var err error
		stateDir, err = DefaultStateDir()
		if err != nil {
			return Result{}, err
		}
	}
	f, locked, err := tryLockFile(lockPath(stateDir))
	if err != nil {
		return Result{}, err
	}
	if !locked {
		return Result{}, ErrBusy
	}
	defer unlockFile(f)

	st, err := LoadState(stateDir)
	if err != nil {
		return Result{}, err
	}
	if opts.Auto && !st.AutoEnabled() {
		return Result{Action: "skipped", From: opts.RunningVersion, Message: "Automatic updates are turned off."}, nil
	}

	fail := func(err error) (Result, error) {
		if opts.Auto {
			st.LastError = singleLine(err.Error(), 200)
			_ = SaveState(stateDir, st)
		}
		return Result{}, err
	}

	rawExe := opts.ExePath
	if rawExe == "" {
		rawExe, err = os.Executable()
		if err != nil {
			return fail(err)
		}
	}
	if mgr, ok := IsPackageManagerPath(rawExe); ok {
		return fail(fmt.Errorf("kura is managed by %s; update it there", mgr))
	}
	exePath, err := ResolveExecutable(rawExe)
	if err != nil {
		return fail(err)
	}
	if mgr, ok := IsPackageManagerPath(exePath); ok {
		return fail(fmt.Errorf("kura is managed by %s; update it there", mgr))
	}
	if err := CheckWritable(exePath); err != nil {
		return fail(fmt.Errorf("cannot update %s: %w", exePath, err))
	}

	serverVer := strings.TrimSpace(opts.ServerVersion)
	if serverVer == "" && strings.TrimSpace(opts.ServerURL) != "" {
		serverVer, err = FetchServerVersion(ctx, opts.HTTPClient, opts.ServerURL, opts.AllowLoopback)
		if err != nil {
			return fail(err)
		}
	}
	latest := ""
	if serverVer == "" && !opts.Auto && strings.TrimSpace(opts.RequestedVersion) == "" {
		latest, err = FetchLatestRelease(ctx, opts.HTTPClient, opts.ReleasesAPIURL, opts.APIHosts, opts.AllowLoopback)
		if err != nil {
			return fail(err)
		}
	}
	decision, err := SelectTarget(TargetInput{
		Running:          opts.RunningVersion,
		ServerVersion:    serverVer,
		RequestedVersion: opts.RequestedVersion,
		LatestRelease:    latest,
		SkipVersion:      st.SkipVersion,
		Auto:             opts.Auto,
	})
	if err != nil {
		return fail(err)
	}
	if decision.Skip {
		return Result{Action: "skipped", From: opts.RunningVersion, Message: fmt.Sprintf("kura %s: %s.", opts.RunningVersion, decision.Reason)}, nil
	}

	keysRaw, _ := opts.publicKeys()
	pubKeys, err := ParsePublicKeys(keysRaw)
	if err != nil {
		return fail(err)
	}

	target := decision.Version
	archiveName, binName, isZip, err := ArchiveName(target, opts.GOOS, opts.GOARCH)
	if err != nil {
		return fail(err)
	}

	releaseBase := strings.TrimRight(opts.ReleaseBaseURL, "/") + "/v" + target
	// Step 1: download SHA256SUMS and SHA256SUMS.sig and verify the signature first.
	sumsBytes, err := fetchBytes(ctx, opts.HTTPClient, releaseBase+"/SHA256SUMS", opts.AllowedHosts, opts.AllowLoopback, maxSumsBytes)
	if err != nil {
		return fail(fmt.Errorf("download SHA256SUMS for %s: %w", target, err))
	}
	sigBytes, err := fetchBytes(ctx, opts.HTTPClient, releaseBase+"/SHA256SUMS.sig", opts.AllowedHosts, opts.AllowLoopback, maxSigBytes)
	if err != nil {
		return fail(fmt.Errorf("download SHA256SUMS.sig for %s: %w", target, err))
	}
	if err := VerifySumsSignature(target, sumsBytes, sigBytes, pubKeys); err != nil {
		return fail(err)
	}

	// Step 2: read the expected checksum for this platform's archive.
	wantSum, err := ParseSHA256Sums(sumsBytes, archiveName)
	if err != nil {
		return fail(err)
	}

	// Step 3: download the archive next to the executable and verify its SHA-256 checksum.
	targetDir := filepath.Dir(exePath)
	archiveFile, err := os.CreateTemp(targetDir, ".kura-archive-*")
	if err != nil {
		return fail(err)
	}
	archivePath := archiveFile.Name()
	_ = archiveFile.Close()
	defer os.Remove(archivePath)

	if err := downloadAndVerifySHA256(ctx, opts.HTTPClient, releaseBase+"/"+archiveName, opts.AllowedHosts, opts.AllowLoopback, archivePath, maxArchiveBytes, wantSum); err != nil {
		return fail(err)
	}

	// Step 4: extract only the single expected binary with a size cap, fsynced next to exePath.
	stagedFile, err := os.CreateTemp(targetDir, ".kura-update-*")
	if err != nil {
		return fail(err)
	}
	stagedPath := stagedFile.Name()
	_ = stagedFile.Close()
	swapped := false
	defer func() {
		if !swapped {
			_ = os.Remove(stagedPath)
		}
	}()

	if err := ExtractBinary(archivePath, isZip, binName, stagedPath, maxBinaryBytes); err != nil {
		return fail(err)
	}
	_ = os.Remove(archivePath)

	// Step 5: start the staged binary with `version` and compare.
	gotVer, err := opts.ProbeVersion(ctx, stagedPath)
	if err != nil {
		return fail(err)
	}
	if strings.TrimPrefix(gotVer, "v") != target {
		return fail(fmt.Errorf("staged binary reported version %q, expected %q", gotVer, target))
	}

	// Step 6: exchange atomically, keeping the previous file as kura.old.
	oldPath := exePath + ".old"
	if err := replaceExecutable(stagedPath, exePath, oldPath); err != nil {
		return fail(err)
	}
	swapped = true

	st.PendingNew = target
	st.PendingOld = strings.TrimPrefix(strings.TrimSpace(opts.RunningVersion), "v")
	st.UpdatedTo = target
	st.UpdatedAtUnix = opts.Now().Unix()
	st.LastError = ""
	if !opts.Auto {
		st.SkipVersion = ""
	} else if st.SkipVersion != "" {
		if skip, ok := ParseVersion(st.SkipVersion); ok {
			if next, okNext := ParseVersion(target); okNext && next.Compare(skip) > 0 {
				st.SkipVersion = ""
			}
		}
	}
	if err := SaveState(stateDir, st); err != nil {
		return Result{
			Action:  "updated",
			From:    opts.RunningVersion,
			To:      target,
			Message: fmt.Sprintf("Updated kura %s -> %s (could not save state: %v).", opts.RunningVersion, target, err),
		}, nil
	}

	return Result{
		Action:  "updated",
		From:    opts.RunningVersion,
		To:      target,
		Message: fmt.Sprintf("Updated kura %s -> %s. Run kura update --undo to go back.", opts.RunningVersion, target),
	}, nil
}

// Undo restores kura.old and pins the version moved away from so automatic
// updates do not reinstall it until a newer version is published.
func Undo(ctx context.Context, opts Options) (Result, error) {
	opts = opts.withDefaults()
	stateDir := opts.StateDir
	if stateDir == "" {
		var err error
		stateDir, err = DefaultStateDir()
		if err != nil {
			return Result{}, err
		}
	}
	f, locked, err := tryLockFile(lockPath(stateDir))
	if err != nil {
		return Result{}, err
	}
	if !locked {
		return Result{}, ErrBusy
	}
	defer unlockFile(f)

	rawExe := opts.ExePath
	if rawExe == "" {
		rawExe, err = os.Executable()
		if err != nil {
			return Result{}, err
		}
	}
	if mgr, ok := IsPackageManagerPath(rawExe); ok {
		return Result{}, fmt.Errorf("kura is managed by %s; downgrade it there", mgr)
	}
	exePath, err := ResolveExecutable(rawExe)
	if err != nil {
		return Result{}, err
	}
	if mgr, ok := IsPackageManagerPath(exePath); ok {
		return Result{}, fmt.Errorf("kura is managed by %s; downgrade it there", mgr)
	}
	if err := CheckWritable(exePath); err != nil {
		return Result{}, fmt.Errorf("cannot update %s: %w", exePath, err)
	}

	oldPath := exePath + ".old"
	stInfo, err := os.Lstat(oldPath)
	if errors.Is(err, os.ErrNotExist) {
		return Result{}, errors.New("no previous version (kura.old) is available to restore")
	}
	if err != nil {
		return Result{}, err
	}
	if stInfo.Mode()&os.ModeSymlink != 0 || !stInfo.Mode().IsRegular() {
		return Result{}, errors.New("backup binary kura.old is not a regular file")
	}

	oldVer, err := opts.ProbeVersion(ctx, oldPath)
	if err != nil {
		return Result{}, fmt.Errorf("backup binary cannot run: %w", err)
	}

	if err := undoExecutable(exePath, oldPath); err != nil {
		return Result{}, err
	}

	st, _ := LoadState(stateDir)
	st.PendingNew = ""
	st.PendingOld = ""
	st.UpdatedTo = ""
	st.LastError = ""
	if IsReleaseVersion(opts.RunningVersion) {
		st.SkipVersion = strings.TrimPrefix(strings.TrimSpace(opts.RunningVersion), "v")
	}
	if err := SaveState(stateDir, st); err != nil {
		return Result{
			Action:  "undone",
			From:    opts.RunningVersion,
			To:      oldVer,
			Message: fmt.Sprintf("Restored kura %s (could not save undo pin: %v).", oldVer, err),
		}, nil
	}
	return Result{
		Action:  "undone",
		From:    opts.RunningVersion,
		To:      oldVer,
		Message: fmt.Sprintf("Restored kura %s. Automatic updates will skip %s until a newer version is released.", oldVer, opts.RunningVersion),
	}, nil
}

// FetchServerVersion queries GET <serverURL>/api/v1/instance for the server's version.
func FetchServerVersion(ctx context.Context, base *http.Client, serverURL string, allowLoopback bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("invalid server URL %q", serverURL)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	switch scheme {
	case "https":
	case "http":
		// A server at home often has no certificate. The answer only names a
		// version; the release itself is signed and comes over HTTPS.
		host = "http://" + host
	default:
		return "", fmt.Errorf("unsupported scheme %q in server URL", u.Scheme)
	}
	p := strings.TrimRight(u.Path, "/")
	p = strings.TrimSuffix(p, "/mcp")
	p = strings.TrimSuffix(p, "/api/v1")
	p = strings.TrimRight(p, "/")
	u.Path = p + "/api/v1/instance"
	u.RawPath, u.RawQuery, u.Fragment = "", "", ""

	allowed := []string{host}
	raw, err := fetchBytes(ctx, base, u.String(), allowed, allowLoopback, maxInstanceBytes)
	if err != nil {
		return "", fmt.Errorf("fetch server version: %w", err)
	}
	var doc struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", errors.New("server returned invalid instance metadata")
	}
	return strings.TrimSpace(doc.Version), nil
}

// FetchLatestRelease returns the highest non-draft, non-prerelease version tag from GitHub Releases.
func FetchLatestRelease(ctx context.Context, base *http.Client, apiURL string, allowedHosts []string, allowLoopback bool) (string, error) {
	raw, err := fetchBytes(ctx, base, apiURL, allowedHosts, allowLoopback, maxReleasesBytes)
	if err != nil {
		return "", fmt.Errorf("fetch releases: %w", err)
	}
	var list []struct {
		TagName    string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return "", errors.New("invalid releases response")
	}
	var best Version
	found := false
	for _, r := range list {
		if r.Draft || r.Prerelease {
			continue
		}
		name, ok := strings.CutPrefix(r.TagName, "v")
		if !ok {
			continue
		}
		v, ok := ParseVersion(name)
		if !ok || v.IsPreRelease() {
			continue
		}
		if !found || v.Compare(best) > 0 {
			best, found = v, true
		}
	}
	if !found {
		return "", errors.New("no stable release found")
	}
	return best.String(), nil
}

// ParseSHA256Sums finds the unique SHA-256 hex digest for archiveName in sums.
func ParseSHA256Sums(sums []byte, archiveName string) (string, error) {
	var found string
	for _, rawLine := range strings.Split(string(sums), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name != archiveName {
			continue
		}
		if !sha256HexRe.MatchString(fields[0]) {
			return "", fmt.Errorf("invalid SHA-256 checksum for %s", archiveName)
		}
		sum := strings.ToLower(fields[0])
		if found != "" && found != sum {
			return "", fmt.Errorf("conflicting checksum entries for %s", archiveName)
		}
		found = sum
	}
	if found == "" {
		return "", fmt.Errorf("%s not found in SHA256SUMS", archiveName)
	}
	return found, nil
}

// ExtractBinary extracts only the single regular file named binName from a
// .tar.gz or .zip archive into dstPath, enforcing maxBytes and fsyncing before close.
func ExtractBinary(archivePath string, isZip bool, binName, dstPath string, maxBytes int64) error {
	if isZip {
		return extractSingleZip(archivePath, binName, dstPath, maxBytes)
	}
	return extractSingleTarGz(archivePath, binName, dstPath, maxBytes)
}

func cleanArchiveEntry(name string) (string, bool) {
	if strings.Contains(name, `\`) {
		return "", false
	}
	clean := path.Clean(strings.TrimPrefix(name, "./"))
	if clean == "." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return clean, true
}

func extractSingleTarGz(archivePath, binName, dstPath string, maxBytes int64) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("open archive gzip: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	found := false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}
		clean, ok := cleanArchiveEntry(hdr.Name)
		if !ok {
			return fmt.Errorf("unsafe archive entry %q", hdr.Name)
		}
		if clean != binName {
			continue
		}
		if found {
			return fmt.Errorf("duplicate archive entry %q", binName)
		}
		if hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("archive entry %q is not a regular file", binName)
		}
		if hdr.Size < 0 || hdr.Size > maxBytes {
			return fmt.Errorf("archive entry %q exceeds size limit", binName)
		}
		if err := writeExecutableStream(dstPath, tr, hdr.Size, maxBytes); err != nil {
			return err
		}
		found = true
	}
	if !found {
		return fmt.Errorf("archive missing expected binary %q", binName)
	}
	return nil
}

func extractSingleZip(archivePath, binName, dstPath string, maxBytes int64) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("open zip archive: %w", err)
	}
	defer zr.Close()

	found := false
	for _, entry := range zr.File {
		clean, ok := cleanArchiveEntry(entry.Name)
		if !ok {
			return fmt.Errorf("unsafe archive entry %q", entry.Name)
		}
		if clean != binName {
			continue
		}
		if found {
			return fmt.Errorf("duplicate archive entry %q", binName)
		}
		mode := entry.FileInfo().Mode()
		if mode&os.ModeSymlink != 0 || !mode.IsRegular() {
			return fmt.Errorf("archive entry %q is not a regular file", binName)
		}
		if entry.UncompressedSize64 > uint64(maxBytes) {
			return fmt.Errorf("archive entry %q exceeds size limit", binName)
		}
		rc, err := entry.Open()
		if err != nil {
			return err
		}
		writeErr := writeExecutableStream(dstPath, rc, int64(entry.UncompressedSize64), maxBytes)
		_ = rc.Close()
		if writeErr != nil {
			return writeErr
		}
		found = true
	}
	if !found {
		return fmt.Errorf("archive missing expected binary %q", binName)
	}
	return nil
}

func writeExecutableStream(dstPath string, r io.Reader, expectedSize, maxBytes int64) error {
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(out, io.LimitReader(r, maxBytes+1))
	if copyErr == nil && n > maxBytes {
		copyErr = fmt.Errorf("extracted binary exceeds %d bytes", maxBytes)
	}
	if copyErr == nil && n != expectedSize {
		copyErr = fmt.Errorf("extracted binary size mismatch (%d != %d)", n, expectedSize)
	}
	if copyErr == nil {
		copyErr = out.Chmod(0o755)
	}
	if copyErr == nil {
		copyErr = out.Sync()
	}
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func downloadAndVerifySHA256(ctx context.Context, base *http.Client, rawURL string, allowedHosts []string, allowLoopback bool, dstPath string, limit int64, wantHex string) error {
	if err := validateURL(rawURL, allowedHosts, allowLoopback); err != nil {
		return err
	}
	client := scopedClient(base, allowedHosts, allowLoopback, downloadTimeout)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "kura-update")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download archive: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download archive: unexpected HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, limit+1))
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("download interrupted: %w", copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if n > limit {
		return fmt.Errorf("archive exceeds %d bytes", limit)
	}
	gotHex := hex.EncodeToString(h.Sum(nil))
	if !equalHex(gotHex, wantHex) {
		return errors.New("archive SHA-256 checksum mismatch")
	}
	return nil
}

func fetchBytes(ctx context.Context, base *http.Client, rawURL string, allowedHosts []string, allowLoopback bool, limit int64) ([]byte, error) {
	if err := validateURL(rawURL, allowedHosts, allowLoopback); err != nil {
		return nil, err
	}
	client := scopedClient(base, allowedHosts, allowLoopback, metadataTimeout)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "kura-update")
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

func scopedClient(base *http.Client, allowedHosts []string, allowLoopback bool, timeout time.Duration) *http.Client {
	c := *base
	c.Timeout = timeout
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		if err := validateURL(req.URL.String(), allowedHosts, allowLoopback); err != nil {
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

// validateURL allows HTTPS to the listed hosts. An entry "http://host" allows
// plain HTTP to that one host.
func validateURL(raw string, allowedHosts []string, allowLoopback bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("malformed URL %q", raw)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	switch scheme {
	case "https":
	case "http":
		if (allowLoopback && isLoopbackHost(host)) || slices.Contains(allowedHosts, "http://"+host) {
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
	return fmt.Errorf("host %q is not allowed", host)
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

func equalHex(a, b string) bool {
	ab, err1 := hex.DecodeString(strings.ToLower(strings.TrimSpace(a)))
	bb, err2 := hex.DecodeString(strings.ToLower(strings.TrimSpace(b)))
	if err1 != nil || err2 != nil || len(ab) != len(bb) {
		return false
	}
	return subtle.ConstantTimeCompare(ab, bb) == 1
}

func singleLine(s string, maxLen int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > maxLen {
		return string(r[:maxLen])
	}
	return s
}
