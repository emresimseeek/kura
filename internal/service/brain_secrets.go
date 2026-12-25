package service

import (
	"regexp"
	"strings"
)

var secretPatterns = []*regexp.Regexp{
	// PEM private keys (RSA, EC, OpenSSH, PKCS#8, PGP, etc.).
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	// Kura tokens and webhook secrets.
	regexp.MustCompile(`\bkura_(?:runner_|pair_)?[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\bwhsec_[A-Za-z0-9_-]{20,}`),
	// Provider API keys and personal access tokens.
	regexp.MustCompile(`\bsk-(?:ant-|proj-|live-|test-)?[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\brk_live_[A-Za-z0-9]{16,}`),
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}`),
	regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{10,}`),
	// Compact JWTs.
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
	// Embedded credentials in URLs.
	regexp.MustCompile(`(?i)https?://[^/\s:@]+:[^/\s@]+@`),
}

var secretAssignRe = regexp.MustCompile(`(?i)(?:api[_-]?key|client[_-]?secret|auth[_-]?token|access[_-]?token|private[_-]?key|secret[_-]?key|password)\s*[:=]\s*["']?([^\s"']{16,})["']?`)

var errBrainSecret = invalid("Brain text must not contain secrets, tokens or private keys")

// checkNoSecrets rejects well-known token formats, private key blocks, URL credentials,
// and literal credential assignments without echoing the matched value.
func checkNoSecrets(texts ...string) error {
	for _, v := range texts {
		if v == "" {
			continue
		}
		for _, re := range secretPatterns {
			if re.MatchString(v) {
				return errBrainSecret
			}
		}
		for _, m := range secretAssignRe.FindAllStringSubmatch(v, -1) {
			val := strings.TrimSpace(m[1])
			if looksLikePlaceholder(val) {
				continue
			}
			return errBrainSecret
		}
	}
	return nil
}

func looksLikePlaceholder(val string) bool {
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
