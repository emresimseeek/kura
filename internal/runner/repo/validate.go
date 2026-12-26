package repo

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	// ErrInvalidName reports an unsafe repository, issue key, or branch name.
	ErrInvalidName = errors.New("invalid repository or branch name")
	// ErrInvalidURL reports a clone URL that is not allowed.
	ErrInvalidURL = errors.New("invalid clone URL")
	// ErrInvalidToken reports a malformed git credential.
	ErrInvalidToken = errors.New("invalid git token")

	repoSegRe  = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	issueKeyRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
)

// ValidateRepoName checks that name is safe to use under repos/<name>.git.
func ValidateRepoName(name string) error {
	if name == "" || len(name) > 200 || strings.ContainsRune(name, '\\') || strings.ContainsRune(name, 0) {
		return fmt.Errorf("%w: repository name %q", ErrInvalidName, name)
	}
	parts := strings.Split(name, "/")
	if len(parts) > 4 {
		return fmt.Errorf("%w: repository name has too many segments", ErrInvalidName)
	}
	for _, seg := range parts {
		if !isSafePathSegment(seg, repoSegRe) {
			return fmt.Errorf("%w: repository segment %q", ErrInvalidName, seg)
		}
	}
	return nil
}

// ValidateIssueKey checks that key is a single safe directory name for work/<key>.
func ValidateIssueKey(key string) error {
	if key == "" || len(key) > 64 || !isSafePathSegment(key, issueKeyRe) {
		return fmt.Errorf("%w: issue key %q", ErrInvalidName, key)
	}
	return nil
}

// ValidateBranchName enforces git-check-ref-format --branch rules without invoking git.
func ValidateBranchName(name string) error {
	if name == "" || len(name) > 255 {
		return fmt.Errorf("%w: branch %q", ErrInvalidName, name)
	}
	if name == "@" || strings.EqualFold(name, "HEAD") {
		return fmt.Errorf("%w: branch %q is reserved", ErrInvalidName, name)
	}
	if strings.HasPrefix(name, "-") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") {
		return fmt.Errorf("%w: branch %q", ErrInvalidName, name)
	}
	if strings.Contains(name, "..") || strings.Contains(name, "//") || strings.Contains(name, "@{") {
		return fmt.Errorf("%w: branch %q", ErrInvalidName, name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c <= 0x20 || c == 0x7f {
			return fmt.Errorf("%w: branch contains control or space character", ErrInvalidName)
		}
		switch c {
		case '~', '^', ':', '?', '*', '[', '\\':
			return fmt.Errorf("%w: branch contains %q", ErrInvalidName, c)
		}
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, ".lock") {
			return fmt.Errorf("%w: branch component %q", ErrInvalidName, part)
		}
	}
	return nil
}

// ValidateJobBranch checks that branch is valid, not the default branch, and matches
// kura/<lower issue key> or a numbered fresh retry branch kura/<lower issue key>-<n> (n >= 2).
func ValidateJobBranch(branch, issueKey, defaultBranch string) error {
	return ValidateJobBranchAny(branch, issueKey, defaultBranch, nil)
}

// ValidateJobBranchAny checks that branch is valid, not the default branch, and matches
// kura/<lower key> or kura/<lower key>-<n> (n >= 2) for issueKey or any former project key.
func ValidateJobBranchAny(branch, issueKey, defaultBranch string, formerKeys []string) error {
	return ValidateJobBranchFor(branch, "", issueKey, defaultBranch, formerKeys)
}

// ValidateJobBranchFor checks that branch is valid, not the default branch, and matches
// either the neutral issue branch kura/<id tail> (when issueID is set), kura/<lower key>,
// or a former project key, each optionally followed by a fresh retry suffix -<n> (n >= 2).
func ValidateJobBranchFor(branch, issueID, issueKey, defaultBranch string, formerKeys []string) error {
	if err := ValidateIssueKey(issueKey); err != nil {
		return err
	}
	if err := ValidateBranchName(defaultBranch); err != nil {
		return err
	}
	if err := ValidateBranchName(branch); err != nil {
		return err
	}
	if branch == defaultBranch {
		return fmt.Errorf("%w: job branch cannot be the default branch", ErrInvalidName)
	}
	if issueID != "" && matchesJobBranchBase(branch, NeutralJobBranch(issueID)) {
		return nil
	}
	if matchesJobBranchKey(branch, issueKey) {
		return nil
	}
	if num := issueNumberSuffix(issueKey); num != "" {
		for _, fk := range formerKeys {
			cand := fk + "-" + num
			if ValidateIssueKey(cand) == nil && matchesJobBranchKey(branch, cand) {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: job branch %q does not match allowed branch for %q", ErrInvalidName, branch, issueKey)
}

func matchesJobBranchKey(branch, key string) bool {
	return matchesJobBranchBase(branch, "kura/"+strings.ToLower(key))
}

func matchesJobBranchBase(branch, base string) bool {
	if base == "" {
		return false
	}
	if branch == base {
		return true
	}
	rest, ok := strings.CutPrefix(branch, base+"-")
	if !ok || rest == "" || rest[0] == '0' {
		return false
	}
	if len(rest) == 1 && rest[0] == '1' {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return false
		}
	}
	return true
}

func issueNumberSuffix(key string) string {
	idx := strings.LastIndexByte(key, '-')
	if idx <= 0 || idx+1 >= len(key) {
		return ""
	}
	num := key[idx+1:]
	for i := 0; i < len(num); i++ {
		if num[i] < '0' || num[i] > '9' {
			return ""
		}
	}
	return num
}

// ValidateCloneURL accepts only clean https URLs (or http for loopback hosts)
// without embedded credentials, query parameters, or fragments.
func ValidateCloneURL(raw string) (*url.URL, bool, error) {
	if raw == "" || strings.HasPrefix(raw, "-") || hasBadControl(raw) {
		return nil, false, fmt.Errorf("%w: malformed URL", ErrInvalidURL)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, false, fmt.Errorf("%w: %q", ErrInvalidURL, raw)
	}
	scheme := strings.ToLower(u.Scheme)
	hostOnly := strings.ToLower(u.Hostname())
	isLoopback := hostOnly == "localhost" || hostOnly == "127.0.0.1" || hostOnly == "::1"
	if ip := net.ParseIP(hostOnly); ip != nil && ip.IsLoopback() {
		isLoopback = true
	}
	switch scheme {
	case "https":
	case "http":
		if !isLoopback {
			return nil, false, fmt.Errorf("%w: http is allowed only for localhost", ErrInvalidURL)
		}
	default:
		return nil, false, fmt.Errorf("%w: scheme %q is not allowed", ErrInvalidURL, u.Scheme)
	}
	if u.Path == "" || u.Path == "/" || strings.Contains(u.Path, "\\") || hasDotDotSegment(u.Path) {
		return nil, false, fmt.Errorf("%w: invalid path", ErrInvalidURL)
	}
	u.Scheme = scheme
	u.Host = strings.ToLower(u.Host)
	return u, scheme == "http", nil
}

// ValidateToken rejects empty tokens or tokens containing line breaks or NUL bytes.
func ValidateToken(token string) error {
	if token == "" || hasBadControl(token) {
		return ErrInvalidToken
	}
	return nil
}

func isSafePathSegment(seg string, re *regexp.Regexp) bool {
	if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") || strings.HasPrefix(seg, "-") || strings.HasSuffix(seg, ".") {
		return false
	}
	if !re.MatchString(seg) {
		return false
	}
	base := seg
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return false
	}
	return true
}

func hasBadControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func hasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func isDirectChild(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." || rel == ".." {
		return false
	}
	return !strings.ContainsRune(rel, filepath.Separator) && !filepath.IsAbs(rel)
}
