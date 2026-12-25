// Package buildenv validates dummy environment variable names and values
// passed exclusively to isolated build workers.
package buildenv

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
)

const (
	// MaxEntries is the maximum number of dummy env variables per project.
	MaxEntries = 100
	// MaxValueBytes is the maximum byte length of a single dummy env value.
	MaxValueBytes = 4096
	// MaxTotalBytes is the maximum combined byte length of all dummy env names and values per project.
	MaxTotalBytes = 64 << 10
)

var validNameRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)

var blockedExactNames = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true,
	"IFS": true, "ENV": true, "BASH_ENV": true, "PROMPT_COMMAND": true, "CDPATH": true,
	"TERM": true, "TMPDIR": true, "TEMP": true, "TMP": true,
	"GOTMPDIR": true, "GOFLAGS": true, "GOPROXY": true, "GONOSUMDB": true, "GOSUMDB": true,
	"NODE_OPTIONS": true, "NODE_PATH": true, "NODE_EXTRA_CA_CERTS": true,
	"PYTHONHOME": true, "PYTHONPATH": true, "PYTHONSTARTUP": true,
	"RUBYOPT": true, "RUBYLIB": true, "PERL5OPT": true, "PERL5LIB": true,
	"JAVA_TOOL_OPTIONS": true, "_JAVA_OPTIONS": true,
	"RUSTC_WRAPPER": true, "CARGO_BUILD_RUSTC_WRAPPER": true,
	"EDITOR": true, "VISUAL": true, "PAGER": true,
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true,
	"http_proxy": true, "https_proxy": true, "all_proxy": true, "no_proxy": true,
	"REQUESTS_CA_BUNDLE": true, "CURL_CA_BUNDLE": true,
}

var blockedPrefixes = []string{
	"LD_",
	"DYLD_",
	"GIT_",
	"KURA_",
	"MISE_",
	"XDG_",
	"LC_",
	"SSH_",
	"GPG_",
	"SSL_CERT_",
	"NPM_CONFIG_",
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\bkura_(?:runner_|pair_)?[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\bwhsec_[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\bsk-(?:ant-|proj-|live-|test-)?[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\brk_live_[A-Za-z0-9]{16,}`),
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}`),
	regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{10,}`),
	regexp.MustCompile(`\bnpm_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`\bpypi-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\bhf_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`\bdop_v1_[a-f0-9]{32,}`),
	regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{20,}`),
	// Signed web tokens (JWT).
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
}

var urlRe = regexp.MustCompile(`(?i)\b(?:postgres(?:ql)?|mysql|mariadb|mongodb(?:\+srv)?|redis(?:s)?|sqlserver|amqps?|https?)://[^\s"'` + "`" + `<>]+`)

var dbSchemes = map[string]bool{
	"postgres": true, "postgresql": true,
	"mysql": true, "mariadb": true,
	"mongodb": true, "mongodb+srv": true,
	"redis": true, "rediss": true,
	"sqlserver": true,
	"amqp":      true, "amqps": true,
}

var localServiceHosts = map[string]bool{
	"localhost":  true,
	"postgres":   true,
	"postgresql": true,
	"db":         true,
	"database":   true,
	"mysql":      true,
	"mariadb":    true,
	"redis":      true,
	"mongo":      true,
	"mongodb":    true,
	"sqlite":     true,
}

// CheckName validates that name is a safe dummy env variable identifier and
// does not override variables that control how programs load or run.
func CheckName(name string) error {
	if !validNameRe.MatchString(name) {
		return fmt.Errorf("invalid env variable name %q: use 1 to 64 uppercase letters, digits or underscores, starting with a letter or underscore", name)
	}
	if blockedExactNames[name] {
		return fmt.Errorf("env variable %q is reserved and cannot be set", name)
	}
	for _, p := range blockedPrefixes {
		if strings.HasPrefix(name, p) {
			return fmt.Errorf("env variable %q uses reserved prefix %s", name, p)
		}
	}
	return nil
}

// CheckValue validates length and refuses values that look like real secrets,
// private keys, JWTs, or non-local database addresses. Errors never echo value.
func CheckValue(name, value string) error {
	if len(value) > MaxValueBytes {
		return fmt.Errorf("env variable %q exceeds %d bytes", name, MaxValueBytes)
	}
	if strings.ContainsRune(value, 0) {
		return fmt.Errorf("env variable %q must not contain NUL bytes", name)
	}
	for _, re := range secretPatterns {
		if re.MatchString(value) {
			return fmt.Errorf("env variable %q looks like a real secret, token or private key; use dummy values only", name)
		}
	}
	for _, raw := range urlRe.FindAllString(value, -1) {
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		scheme := strings.ToLower(u.Scheme)
		host := strings.ToLower(u.Hostname())
		if dbSchemes[scheme] {
			if !isLocalOrExampleHost(host) {
				return fmt.Errorf("env variable %q contains a database address pointing to a non-local host; use localhost or an example domain", name)
			}
			continue
		}
		if u.User != nil && !isLocalOrExampleHost(host) {
			return fmt.Errorf("env variable %q contains URL credentials for a non-local host; use dummy local values only", name)
		}
	}
	return nil
}

// Check validates both name and value.
func Check(name, value string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	return CheckValue(name, value)
}

// CheckTotal enforces the combined size limit across all variables in a project.
func CheckTotal(vars map[string]string) error {
	total := 0
	for k, v := range vars {
		total += len(k) + len(v)
		if total > MaxTotalBytes {
			return fmt.Errorf("total project environment variables exceed %d bytes (64 KB)", MaxTotalBytes)
		}
	}
	return nil
}

func isLocalOrExampleHost(host string) bool {
	if host == "" {
		return true
	}
	if localServiceHosts[host] {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsUnspecified()
	}
	if strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".test") ||
		strings.HasSuffix(host, ".invalid") ||
		strings.HasSuffix(host, ".example") {
		return true
	}
	for _, d := range []string{"example.com", "example.org", "example.net"} {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}
