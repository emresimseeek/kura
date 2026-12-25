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
	"strings"

	"github.com/emresimseeek/kura/internal/webhook"
)

const (
	// DefaultDiskLimitGB is the default disk budget for the runner folder (GiB).
	DefaultDiskLimitGB = 20
	// DefaultWorktreeDays is how long clean worktrees of finished issues are kept.
	DefaultWorktreeDays = 3
)

// Config is persisted in runner.json with mode 0600.
type Config struct {
	ServerURL    string `json:"server_url"`
	Token        string `json:"token"`
	Name         string `json:"name"`
	RunnerID     string `json:"runner_id,omitempty"`
	DiskLimitGB  int    `json:"disk_limit_gb,omitempty"`
	WorktreeDays int    `json:"worktree_days,omitempty"`
	BuildSocket  string `json:"build_socket,omitempty"`
}

func (c Config) diskLimitBytes() int64 {
	gb := c.DiskLimitGB
	if gb <= 0 {
		gb = DefaultDiskLimitGB
	}
	return int64(gb) << 30
}

func (c Config) worktreeDays() int {
	if c.WorktreeDays <= 0 {
		return DefaultWorktreeDays
	}
	return c.WorktreeDays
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
	return cfg, nil
}

// SaveConfig writes runner.json atomically with mode 0600 inside dir (0700).
func SaveConfig(dir string, cfg Config) error {
	norm, err := ValidateServerURL(cfg.ServerURL)
	if err != nil {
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
