package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/webhook"
)

const (
	// DefaultDiskLimitGB is the default disk budget for the runner folder (GiB).
	DefaultDiskLimitGB = 20
	// MaxDiskLimitGB is the upper bound for disk_limit_gb.
	MaxDiskLimitGB = 1000
	// DefaultWorktreeDays is how long clean worktrees of finished issues are kept.
	DefaultWorktreeDays = 3
	// MaxWorktreeDays is the upper bound for worktree_days.
	MaxWorktreeDays = 365
	// DefaultBuildDiskLimitGB is the default disk budget for the builder volume (GiB).
	DefaultBuildDiskLimitGB = buildproto.DefaultBuildDiskLimitGB
	// MaxBuildDiskLimitGB is the upper bound for build_disk_limit_gb.
	MaxBuildDiskLimitGB = buildproto.MaxBuildDiskLimitGB
	// DefaultBuildCopyHours is how long unused builder copies are kept.
	DefaultBuildCopyHours = buildproto.DefaultBuildCopyHours
	// MaxBuildCopyHours is the upper bound for build_copy_hours.
	MaxBuildCopyHours = buildproto.MaxBuildCopyHours
	// DefaultMinFreeGB is the default minimum free space floor (GiB) on large disks.
	DefaultMinFreeGB = buildproto.DefaultMinFreeGB
	// MaxMinFreeGB is the upper bound for min_free_gb.
	MaxMinFreeGB = buildproto.MaxMinFreeGB
	// DefaultProxyRetryHours is how long the runner retries 401/403 answers from something in front of Kura.
	DefaultProxyRetryHours = 24
	// MaxProxyRetryHours is the upper bound for proxy_retry_hours (one year).
	MaxProxyRetryHours = 8760
	// DefaultFinishMinutes is how long a replaced runner keeps running its active
	// jobs before stopping them, committing local work, and returning them to the
	// queue. Matches Kura's default per-job time limit (120 minutes) so a running
	// job and its test round can finish in the same session without keeping an old
	// process alive indefinitely.
	DefaultFinishMinutes = 120
	// MaxFinishMinutes is the upper bound for finish_minutes (24 hours).
	MaxFinishMinutes = 1440
)

// Config is persisted in runner.json with mode 0600.
type Config struct {
	ServerURL        string `json:"server_url"`
	Token            string `json:"token"`
	Name             string `json:"name"`
	RunnerID         string `json:"runner_id,omitempty"`
	DiskLimitGB      int    `json:"disk_limit_gb,omitempty"`
	WorktreeDays     int    `json:"worktree_days,omitempty"`
	BuildDiskLimitGB int    `json:"build_disk_limit_gb,omitempty"`
	BuildCopyHours   int    `json:"build_copy_hours,omitempty"`
	MinFreeGB        int    `json:"min_free_gb,omitempty"`
	ProxyRetryHours  *int   `json:"proxy_retry_hours,omitempty"`
	FinishMinutes    *int   `json:"finish_minutes,omitempty"`
	BuildSocket      string `json:"build_socket,omitempty"`
	BuildProxySocket string `json:"build_proxy_socket,omitempty"`
	BuildProxyAddr   string `json:"build_proxy_addr,omitempty"`
	Browsers         *int   `json:"browsers,omitempty"`
}

func (c Config) proxyRetryHours() int {
	if c.ProxyRetryHours == nil || *c.ProxyRetryHours < 0 {
		return DefaultProxyRetryHours
	}
	return *c.ProxyRetryHours
}

func validateProxyRetryHours(p *int) error {
	if p == nil {
		return nil
	}
	if *p < 0 || *p > MaxProxyRetryHours {
		return fmt.Errorf("proxy_retry_hours must be between 0 and %d (got %d)", MaxProxyRetryHours, *p)
	}
	return nil
}

// finishMinutes resolves KURA_RUNNER_FINISH_MINUTES (env), then runner.json
// finish_minutes, then DefaultFinishMinutes. 0 stops immediately when replaced.
func (c Config) finishMinutes() int {
	if raw := strings.TrimSpace(os.Getenv("KURA_RUNNER_FINISH_MINUTES")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			if n <= 0 {
				return 0
			}
			if n > MaxFinishMinutes {
				return MaxFinishMinutes
			}
			return n
		}
	}
	if c.FinishMinutes == nil || *c.FinishMinutes < 0 {
		return DefaultFinishMinutes
	}
	if *c.FinishMinutes > MaxFinishMinutes {
		return MaxFinishMinutes
	}
	return *c.FinishMinutes
}

func validateFinishMinutes(p *int) error {
	if p == nil {
		return nil
	}
	if *p < 0 || *p > MaxFinishMinutes {
		return fmt.Errorf("finish_minutes must be between 0 and %d (got %d)", MaxFinishMinutes, *p)
	}
	return nil
}

// maxBrowsers resolves KURA_BROWSERS (env), then runner.json browsers, then DefaultMaxBrowsers.
// 0 switches browser tools off.
func (c Config) maxBrowsers() int {
	if raw := strings.TrimSpace(os.Getenv("KURA_BROWSERS")); raw != "" {
		var n int
		if _, err := fmt.Sscanf(raw, "%d", &n); err == nil {
			if n <= 0 {
				return 0
			}
			if n > buildproto.MaxBrowsersLimit {
				return buildproto.MaxBrowsersLimit
			}
			return n
		}
	}
	if c.Browsers != nil {
		if *c.Browsers <= 0 {
			return 0
		}
		if *c.Browsers > buildproto.MaxBrowsersLimit {
			return buildproto.MaxBrowsersLimit
		}
		return *c.Browsers
	}
	return buildproto.DefaultMaxBrowsers
}

func (c Config) diskLimitGB() int {
	if c.DiskLimitGB <= 0 {
		return DefaultDiskLimitGB
	}
	return c.DiskLimitGB
}

func (c Config) diskLimitBytes() int64 {
	return int64(c.diskLimitGB()) << 30
}

func (c Config) worktreeDays() int {
	if c.WorktreeDays <= 0 {
		return DefaultWorktreeDays
	}
	return c.WorktreeDays
}

func (c Config) buildDiskLimitGB() int {
	if c.BuildDiskLimitGB <= 0 {
		return DefaultBuildDiskLimitGB
	}
	return c.BuildDiskLimitGB
}

func (c Config) buildCopyHours() int {
	if c.BuildCopyHours <= 0 {
		return DefaultBuildCopyHours
	}
	return c.BuildCopyHours
}

func validateDiskField(name string, v, maxV int) error {
	if v == 0 {
		return nil
	}
	if v < 0 || v > maxV {
		return fmt.Errorf("%s must be between 1 and %d (got %d)", name, maxV, v)
	}
	return nil
}

// ValidateDiskConfig checks disk limit fields in runner.json. Zero means unset/default.
func ValidateDiskConfig(cfg Config) error {
	for _, f := range []struct {
		name string
		val  int
		max  int
	}{
		{"disk_limit_gb", cfg.DiskLimitGB, MaxDiskLimitGB},
		{"worktree_days", cfg.WorktreeDays, MaxWorktreeDays},
		{"build_disk_limit_gb", cfg.BuildDiskLimitGB, MaxBuildDiskLimitGB},
		{"build_copy_hours", cfg.BuildCopyHours, MaxBuildCopyHours},
		{"min_free_gb", cfg.MinFreeGB, MaxMinFreeGB},
	} {
		if err := validateDiskField(f.name, f.val, f.max); err != nil {
			return err
		}
	}
	return nil
}

func mergeDiskSettings(base Config, ov DiskSettings) (Config, []string) {
	out := base
	var warnings []string
	apply := func(name string, p *int, maxV int, dst *int) {
		if p == nil {
			return
		}
		if *p < 1 || *p > maxV {
			warnings = append(warnings, fmt.Sprintf("ignoring invalid %s=%d (must be 1..%d)", name, *p, maxV))
			return
		}
		*dst = *p
	}
	apply("disk_limit_gb", ov.DiskLimitGB, MaxDiskLimitGB, &out.DiskLimitGB)
	apply("worktree_days", ov.WorktreeDays, MaxWorktreeDays, &out.WorktreeDays)
	apply("build_disk_limit_gb", ov.BuildDiskLimitGB, MaxBuildDiskLimitGB, &out.BuildDiskLimitGB)
	apply("build_copy_hours", ov.BuildCopyHours, MaxBuildCopyHours, &out.BuildCopyHours)
	apply("min_free_gb", ov.MinFreeGB, MaxMinFreeGB, &out.MinFreeGB)
	return out, warnings
}

func sanitizeRemoteDiskSettings(in DiskSettings) (DiskSettings, []string) {
	var clean DiskSettings
	var warnings []string
	keep := func(name string, p *int, maxV int, dst **int) {
		if p == nil {
			return
		}
		if *p < 1 || *p > maxV {
			warnings = append(warnings, fmt.Sprintf("ignoring invalid %s=%d (must be 1..%d)", name, *p, maxV))
			return
		}
		v := *p
		*dst = &v
	}
	keep("disk_limit_gb", in.DiskLimitGB, MaxDiskLimitGB, &clean.DiskLimitGB)
	keep("worktree_days", in.WorktreeDays, MaxWorktreeDays, &clean.WorktreeDays)
	keep("build_disk_limit_gb", in.BuildDiskLimitGB, MaxBuildDiskLimitGB, &clean.BuildDiskLimitGB)
	keep("build_copy_hours", in.BuildCopyHours, MaxBuildCopyHours, &clean.BuildCopyHours)
	keep("min_free_gb", in.MinFreeGB, MaxMinFreeGB, &clean.MinFreeGB)
	return clean, warnings
}

func effectiveMinFreeBytes(totalBytes uint64, manualGB int) uint64 {
	return buildproto.EffectiveMinFreeBytes(totalBytes, manualGB)
}

func resumeFreeThreshold(lowThreshold, totalBytes uint64, manualGB int) uint64 {
	margin := uint64(1 << 30)
	if manualGB <= 0 && totalBytes > 0 {
		if capMargin := totalBytes / 20; capMargin < margin {
			margin = capMargin
		}
	}
	return lowThreshold + margin
}

// DefaultDir returns KURA_RUNNER_DIR or <user config dir>/kura/runner.
func DefaultDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("KURA_RUNNER_DIR")); env != "" {
		return filepath.Clean(env), nil
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cannot locate user config directory: %w", err)
	}
	return filepath.Join(cfgDir, "kura", "runner"), nil
}

// ValidateServerURL requires https except for loopback hosts, and strips any
// trailing slash or /api/v1 or /mcp suffix.
func ValidateServerURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("server address is empty")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("invalid server address %q", raw)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	isLoopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		isLoopback = true
	}
	switch scheme {
	case "https":
	case "http":
		if !isLoopback {
			return "", errors.New("server address must use https (http is allowed only for localhost)")
		}
	default:
		return "", fmt.Errorf("unsupported scheme %q in server address", u.Scheme)
	}
	p := strings.TrimRight(u.Path, "/")
	p = strings.TrimSuffix(p, "/mcp")
	p = strings.TrimSuffix(p, "/api/v1")
	p = strings.TrimRight(p, "/")
	u.Scheme = scheme
	u.Host = strings.ToLower(u.Host)
	u.Path = p
	u.RawPath = ""
	return u.String(), nil
}

func normalizeJobInternet(v string) string {
	switch v {
	case InternetDocs:
		return InternetDocs
	case InternetRead:
		return InternetRead
	case InternetOpen:
		return InternetOpen
	default:
		// Empty or unrecognized values fail closed.
		return InternetOff
	}
}

var externalMCPNameRe = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

func validateExternalMCPServer(srv MCPServer) error {
	if srv.Name == "kura" || !externalMCPNameRe.MatchString(srv.Name) {
		return errors.New("invalid server name")
	}
	u, err := url.Parse(srv.URL)
	if err != nil || u.Scheme != "https" {
		return errors.New("server URL must use https")
	}
	return webhook.CheckURL(srv.URL, false)
}

func validateMCPURL(mcpURL, serverURL string) error {
	if mcpURL == "" {
		return errors.New("job mcp_url is empty")
	}
	mu, err := url.Parse(mcpURL)
	if err != nil || mu.Host == "" || mu.User != nil {
		return errors.New("invalid job mcp_url")
	}
	su, err := url.Parse(serverURL)
	if err != nil {
		return err
	}
	ms := strings.ToLower(mu.Scheme)
	mh := strings.ToLower(mu.Host)
	if ms != strings.ToLower(su.Scheme) || mh != strings.ToLower(su.Host) {
		return errors.New("job mcp_url origin does not match runner server")
	}
	return nil
}

// ConfigPath returns the path to runner.json inside dir.
func ConfigPath(dir string) string {
	return filepath.Join(dir, "runner.json")
}

// LoadConfig reads runner.json from dir, refusing symlinks.
func LoadConfig(dir string) (Config, error) {
	raw, err := readFileNoSymlink(ConfigPath(dir), 64<<10)
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("invalid runner.json: %w", err)
	}
	norm, err := ValidateServerURL(cfg.ServerURL)
	if err != nil {
		return Config{}, err
	}
	cfg.ServerURL = norm
	if cfg.Token == "" {
		return Config{}, errors.New("runner.json has no token")
	}
	if err := ValidateDiskConfig(cfg); err != nil {
		return Config{}, err
	}
	if err := validateProxyRetryHours(cfg.ProxyRetryHours); err != nil {
		return Config{}, err
	}
	if err := validateFinishMinutes(cfg.FinishMinutes); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// SaveConfig writes runner.json atomically with mode 0600 inside dir (0700).
func SaveConfig(dir string, cfg Config) error {
	norm, err := ValidateServerURL(cfg.ServerURL)
	if err != nil {
		return err
	}
	if err := ValidateDiskConfig(cfg); err != nil {
		return err
	}
	if err := validateProxyRetryHours(cfg.ProxyRetryHours); err != nil {
		return err
	}
	if err := validateFinishMinutes(cfg.FinishMinutes); err != nil {
		return err
	}
	cfg.ServerURL = norm
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if st, err := os.Lstat(ConfigPath(dir)); err == nil && st.Mode()&os.ModeSymlink != 0 {
		return errors.New("runner.json is a symlink")
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writeFileAtomic(ConfigPath(dir), raw, 0o600)
}
