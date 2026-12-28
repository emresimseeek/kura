// Package leak detects sensitive file names, oversized files, private keys,
// token prefixes, and signed web tokens without ever echoing secret values.
package leak

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

const (
	// MaxFileBytes is the maximum size of a file added or modified by an agent turn.
	MaxFileBytes int64 = 5 * 1024 * 1024
	// MaxAllowPatterns is the maximum number of allowlist entries per project.
	MaxAllowPatterns = 100
	// MaxAllowPatternLen is the maximum length of a single allowlist pattern.
	MaxAllowPatternLen = 200
)

// Finding describes one leak-guard hit. It never carries the matched value.
type Finding struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	Kind string `json:"kind"`
}

type rule struct {
	kind string
	re   *regexp.Regexp
	// random keeps ordinary names such as kura_backup_before_upgrade or sk-chase-dot-before
	// out of patterns whose prefix alone is common; nil takes every match.
	random func(string) bool
}

func hasDigit(s string) bool { return strings.ContainsAny(s, "0123456789") }

func hasDigitAndUpper(s string) bool {
	return hasDigit(s) && strings.ContainsAny(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
}

var valueRules = []rule{
	{kind: "private key block", re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},
	{kind: "kura token", re: regexp.MustCompile(`\bkura_(?:runner|pair|err)_[A-Za-z0-9_-]{20,}`), random: hasDigit},
	{kind: "kura token", re: regexp.MustCompile(`\bkura_[A-Za-z0-9_-]{20,}`), random: hasDigitAndUpper},
	{kind: "webhook secret", re: regexp.MustCompile(`\bwhsec_[A-Za-z0-9_-]{20,}`)},
	{kind: "API key", re: regexp.MustCompile(`\bsk-(?:ant-|proj-|live-|test-)?[A-Za-z0-9_-]{20,}`), random: hasDigit},
	{kind: "API key", re: regexp.MustCompile(`\brk_live_[A-Za-z0-9]{16,}`)},
	{kind: "GitHub token", re: regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}`)},
	{kind: "GitHub token", re: regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`)},
	{kind: "GitLab token", re: regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{16,}`)},
	{kind: "AWS access key", re: regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{kind: "API key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}`)},
	{kind: "Slack token", re: regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{10,}`)},
	{kind: "npm token", re: regexp.MustCompile(`\bnpm_[A-Za-z0-9]{20,}`)},
	{kind: "npm login", re: regexp.MustCompile(`(?i)_(?:authToken|auth|password)\s*=\s*["']?[A-Za-z0-9+/=_-]{16,}`)},
	{kind: "PyPI token", re: regexp.MustCompile(`\bpypi-[A-Za-z0-9_-]{20,}`)},
	{kind: "Hugging Face token", re: regexp.MustCompile(`\bhf_[A-Za-z0-9]{20,}`)},
	{kind: "DigitalOcean token", re: regexp.MustCompile(`\bdop_v1_[a-f0-9]{32,}`)},
	{kind: "SendGrid key", re: regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{20,}`)},
	{kind: "signed web token", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)},
}

// URLCredsPattern matches HTTP(S) URLs carrying embedded user:password credentials.
var URLCredsPattern = regexp.MustCompile(`(?i)https?://[^/\s:@]+:[^/\s@]+@`)

var (
	privateKeyBlockPattern = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----(?:.*?-----END [A-Z0-9 ]*PRIVATE KEY-----)?`)
	urlCredsReplacePattern = regexp.MustCompile(`(?i)(https?://)[^/\s:@]+:[^/\s@]+@`)
)

// AssignPattern matches literal credential assignments such as api_key = "...".
var AssignPattern = regexp.MustCompile(`(?i)(?:api[_-]?key|client[_-]?secret|auth[_-]?token|access[_-]?token|private[_-]?key|secret[_-]?key|password)\s*[:=]\s*["']?([^\s"']{16,})["']?`)

// ScanLine returns the kind of the first secret pattern found in line, or "".
func ScanLine(line string) string {
	if line == "" {
		return ""
	}
	for _, r := range valueRules {
		if r.random == nil {
			if r.re.MatchString(line) {
				return r.kind
			}
			continue
		}
		for _, m := range r.re.FindAllString(line, -1) {
			if r.random(m) {
				return r.kind
			}
		}
	}
	return ""
}

// ScanText returns the kind of the first secret pattern found anywhere in s, or "".
func ScanText(s string) string {
	return ScanLine(s)
}

// Scrub replaces well-known secret formats, private key blocks, URL credentials,
// and non-placeholder credential assignments with "[redacted]".
func Scrub(s string) string {
	if s == "" {
		return ""
	}
	s = privateKeyBlockPattern.ReplaceAllString(s, "[redacted]")
	for _, r := range valueRules {
		if r.kind == "private key block" {
			continue
		}
		s = r.re.ReplaceAllStringFunc(s, func(m string) string {
			if r.random != nil && !r.random(m) {
				return m
			}
			return "[redacted]"
		})
	}
	s = urlCredsReplacePattern.ReplaceAllString(s, "${1}[redacted]@")
	if idxs := AssignPattern.FindAllStringSubmatchIndex(s, -1); len(idxs) > 0 {
		var b strings.Builder
		last := 0
		for _, m := range idxs {
			val := s[m[2]:m[3]]
			if LooksLikePlaceholder(val) {
				continue
			}
			b.WriteString(s[last:m[2]])
			b.WriteString("[redacted]")
			last = m[3]
		}
		if last > 0 {
			b.WriteString(s[last:])
			s = b.String()
		}
	}
	return s
}

// LooksLikePlaceholder reports whether an assigned credential value is an obvious placeholder.
func LooksLikePlaceholder(val string) bool {
	lower := strings.ToLower(val)
	return strings.HasPrefix(val, "$") ||
		strings.HasPrefix(val, "<") ||
		strings.Contains(lower, "example") ||
		strings.Contains(lower, "placeholder") ||
		strings.Contains(lower, "changeme") ||
		strings.Contains(lower, "your_") ||
		strings.Contains(lower, "redacted") ||
		strings.Trim(val, "xX*.") == ""
}

var allowedEnvSuffixes = map[string]bool{
	".env.example":  true,
	".env.sample":   true,
	".env.template": true,
}

var sensitiveExactPaths = []string{
	".aws/credentials",
	".docker/config.json",
	".kube/config",
	".claude/.credentials.json",
	".codex/auth.json",
	".local/share/opencode/auth.json",
}

var sensitiveBaseNames = map[string]bool{
	".netrc":                               true,
	".pypirc":                              true,
	".dockercfg":                           true,
	".git-credentials":                     true,
	".htpasswd":                            true,
	"application_default_credentials.json": true,
	"credentials":                          true,
	"credentials.json":                     true,
	"kubeconfig":                           true,
	"runner.json":                          true,
	"secrets.json":                         true,
	"secrets.yaml":                         true,
	"secrets.yml":                          true,
}

var sensitiveExts = []string{
	".pem",
	".key",
	".p12",
	".pfx",
	".kdbx",
	".jks",
	".keystore",
}

var sshPrivatePrefixes = []string{
	"id_rsa",
	"id_ed25519",
	"id_ecdsa",
	"id_dsa",
}

// NormalizePath converts a repo-relative path to clean slash form without leading "./".
func NormalizePath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimPrefix(path.Clean("/"+p), "/")
	if p == "." {
		return ""
	}
	return p
}

// CheckPath reports whether a repo-relative file path looks like a secret or credentials file.
// It returns a Finding kind string, or "" when allowed.
func CheckPath(relPath string) string {
	norm := strings.ToLower(NormalizePath(relPath))
	if norm == "" {
		return ""
	}
	base := path.Base(norm)
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		if allowedEnvSuffixes[base] {
			return ""
		}
		return "sensitive env file"
	}
	for _, ext := range sensitiveExts {
		if strings.HasSuffix(base, ext) {
			return "sensitive key or store file"
		}
	}
	if !strings.HasSuffix(base, ".pub") {
		for _, pref := range sshPrivatePrefixes {
			if base == pref || strings.HasPrefix(base, pref+".") || strings.HasPrefix(base, pref+"_") || strings.HasPrefix(base, pref+"-") {
				return "SSH private key file"
			}
		}
	}
	if sensitiveBaseNames[base] {
		return "credentials file"
	}
	for _, suf := range sensitiveExactPaths {
		if norm == suf || strings.HasSuffix(norm, "/"+suf) {
			return "credentials file"
		}
	}
	return ""
}

// CheckSize reports whether a file exceeds MaxFileBytes.
func CheckSize(size int64) string {
	if size > MaxFileBytes {
		return "file larger than 5 MB"
	}
	return ""
}

// CheckPattern validates a project allowlist pattern.
func CheckPattern(pattern string) error {
	p := strings.TrimSpace(strings.ReplaceAll(pattern, "\\", "/"))
	if p == "" {
		return fmt.Errorf("pattern must not be empty")
	}
	if len(p) > MaxAllowPatternLen {
		return fmt.Errorf("pattern must be at most %d characters", MaxAllowPatternLen)
	}
	if strings.ContainsRune(p, 0) || strings.ContainsAny(p, "\r\n") {
		return fmt.Errorf("pattern must be a single line")
	}
	if strings.HasPrefix(p, "/") {
		return fmt.Errorf("pattern must be relative to the repository root")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return fmt.Errorf("pattern must not contain '..'")
		}
	}
	// Validate glob syntax with path.Match after stripping leading "**/".
	check := strings.TrimPrefix(p, "**/")
	if _, err := path.Match(check, "a"); err != nil {
		return fmt.Errorf("invalid glob pattern")
	}
	return nil
}

// IsAllowed reports whether relPath matches any valid project allowlist pattern.
func IsAllowed(relPath string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	norm := NormalizePath(relPath)
	if norm == "" {
		return false
	}
	for _, raw := range patterns {
		pat := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
		if pat == "" {
			continue
		}
		if strings.HasSuffix(pat, "/") {
			if strings.HasPrefix(norm, pat) {
				return true
			}
			continue
		}
		if strings.HasPrefix(pat, "**/") {
			sub := strings.TrimPrefix(pat, "**/")
			if matchGlob(sub, norm) || matchGlob(sub, path.Base(norm)) {
				return true
			}
			parts := strings.Split(norm, "/")
			for i := 1; i < len(parts); i++ {
				if matchGlob(sub, strings.Join(parts[i:], "/")) {
					return true
				}
			}
			continue
		}
		if pat == norm || matchGlob(pat, norm) {
			return true
		}
	}
	return false
}

func matchGlob(pat, target string) bool {
	ok, err := path.Match(pat, target)
	return err == nil && ok
}

// FormatFindings returns a concise safe sentence naming file, line, and kind,
// never any matched secret value.
func FormatFindings(hits []Finding) string {
	if len(hits) == 0 {
		return ""
	}
	const limit = 10
	parts := make([]string, 0, min(len(hits), limit))
	for i, h := range hits {
		if i >= limit {
			break
		}
		if h.Line > 0 {
			parts = append(parts, fmt.Sprintf("%s:%d (%s)", h.Path, h.Line, h.Kind))
		} else {
			parts = append(parts, fmt.Sprintf("%s (%s)", h.Path, h.Kind))
		}
	}
	msg := "Commit blocked by secret guard: " + strings.Join(parts, ", ")
	if len(hits) > limit {
		msg += fmt.Sprintf(" (+%d more)", len(hits)-limit)
	}
	return msg
}
