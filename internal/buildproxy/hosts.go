// Package buildproxy implements a small forward HTTP/CONNECT proxy that limits
// outbound build traffic to an allowlist of host names per build session.
// It holds no Kura tokens, sign-in files, or repository contents.
package buildproxy

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

const (
	// MaxCustomHosts is the maximum number of project-supplied build network hosts.
	MaxCustomHosts = 100
	// MaxBlockedHosts caps deduplicated refused host entries recorded per build.
	MaxBlockedHosts = 50
)

// DefaultHosts is the built-in build network allowlist derived from the official
// documentation of npm, pnpm, Go, Python, Rust, mise, and GitHub releases, plus
// what runner/builder.Dockerfile and mise fetch at runtime.
// Wildcards are omitted unless a service requires one.
// Note: hosts that accept public uploads (such as GitHub, npm, PyPI, crates.io,
// and storage.googleapis.com) stay reachable on this list; it raises the bar
// against exfiltration rather than making it impossible.
var DefaultHosts = []string{
	// npm, pnpm, yarn, Bun, and Node.js
	"registry.npmjs.org",   // npm, pnpm, yarn, and Bun default registry metadata and tarballs
	"registry.yarnpkg.com", // yarn classic default registry endpoint
	"get.pnpm.io",          // pnpm standalone installer script and release redirector
	"nodejs.org",           // official Node.js binary distributions (nodejs.org/dist/) used by mise

	// Go modules, checksums, and toolchains
	"proxy.golang.org",       // default Go module mirror (GOPROXY)
	"sum.golang.org",         // default Go checksum database (GOSUMDB)
	"go.dev",                 // official Go download index and redirector (go.dev/dl/)
	"dl.google.com",          // official Go toolchain archive downloads (dl.google.com/go/)
	"storage.googleapis.com", // backing object storage for proxy.golang.org redirects and prebuilt archives (shared bucket host)

	// Python (pip, uv, CPython, python-build-standalone)
	"pypi.org",               // PyPI Simple API and JSON metadata index for pip and uv
	"files.pythonhosted.org", // PyPI CDN serving wheels and source distributions
	"www.python.org",         // official CPython source archives and release index
	"astral.sh",              // official uv and ruff installer and release redirect host
	"bootstrap.pypa.io",      // official get-pip.py bootstrap endpoint

	// Rust (Cargo, crates.io, rustup)
	"index.crates.io",      // Cargo sparse registry index metadata
	"static.crates.io",     // Cargo .crate tarball CDN
	"crates.io",            // crates.io API fallback
	"static.rust-lang.org", // rustup manifests, rustc, cargo, and component archives
	"sh.rustup.rs",         // official rustup installer script host

	// mise (runner/builder.Dockerfile pins mise v2026.12.6)
	"mise-versions.jdx.dev", // mise version index used to resolve available tool versions

	// GitHub releases, API, raw registry recipes, and source archives
	"github.com",                           // git dependencies, release downloads, and python-build-standalone releases
	"api.github.com",                       // GitHub REST API used by mise to resolve release versions and assets
	"raw.githubusercontent.com",            // raw files such as mise aqua-registry YAML recipes and checksums
	"codeload.github.com",                  // source archive tarballs and zips for GitHub tags and branches
	"objects.githubusercontent.com",        // signed CDN target for GitHub release asset redirects
	"release-assets.githubusercontent.com", // dedicated GitHub release asset download CDN
}

// ValidateHost validates one custom build allowlist entry.
// Accepted form: optional leading "*." (with at least two labels remaining),
// DNS host name (no IP literals, no scheme, no path/userinfo/query), and an
// optional ":443" or ":80" port suffix. Returns the normalized lowercase entry.
func ValidateHost(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", errors.New("host must not be empty")
	}
	if strings.Contains(s, "://") {
		return "", fmt.Errorf("host %q must not include a scheme", raw)
	}
	if strings.ContainsAny(s, "/\\?#@"+" \t\r\n") {
		return "", fmt.Errorf("host %q must be a bare host name without path, query, credentials, or spaces", raw)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("host %q contains a control character", raw)
		}
	}
	if strings.HasPrefix(s, "[") || strings.Contains(s, "]") {
		return "", fmt.Errorf("host %q must be a host name, not an IP address", raw)
	}

	host := s
	portSuffix := ""
	if idx := strings.LastIndexByte(s, ':'); idx >= 0 {
		if strings.IndexByte(s, ':') != idx {
			return "", fmt.Errorf("host %q must be a host name, not an IP address", raw)
		}
		host = s[:idx]
		portStr := s[idx+1:]
		if portStr != "443" && portStr != "80" {
			return "", fmt.Errorf("host %q may only specify port 443 or 80", raw)
		}
		portSuffix = ":" + portStr
	}

	wildcard := false
	if strings.HasPrefix(host, "*.") {
		wildcard = true
		host = host[2:]
	} else if strings.ContainsRune(host, '*') {
		return "", fmt.Errorf("host %q may only use a leading wildcard (*.)", raw)
	}

	if host == "" || len(host) > 253 {
		return "", fmt.Errorf("host %q is invalid", raw)
	}
	if strings.HasSuffix(host, ".") || strings.HasPrefix(host, ".") {
		return "", fmt.Errorf("host %q must not start or end with a dot", raw)
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", fmt.Errorf("host %q must be a host name, not an IP address", raw)
	}
	labels := strings.Split(host, ".")
	if wildcard && len(labels) < 2 {
		return "", fmt.Errorf("wildcard host %q must include at least two domain labels", raw)
	}
	for _, lbl := range labels {
		if !validDNSLabel(lbl) {
			return "", fmt.Errorf("host %q has an invalid label", raw)
		}
	}
	if wildcard {
		return "*." + host + portSuffix, nil
	}
	return host + portSuffix, nil
}

func validDNSLabel(lbl string) bool {
	if len(lbl) == 0 || len(lbl) > 63 {
		return false
	}
	for i := 0; i < len(lbl); i++ {
		c := lbl[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if i == 0 || i == len(lbl)-1 {
			if !isAlnum {
				return false
			}
			continue
		}
		if !isAlnum && c != '-' {
			return false
		}
	}
	return true
}

// ValidateHosts validates and deduplicates up to MaxCustomHosts entries.
func ValidateHosts(hosts []string) ([]string, error) {
	if len(hosts) > MaxCustomHosts {
		return nil, fmt.Errorf("at most %d custom build addresses are allowed", MaxCustomHosts)
	}
	out := make([]string, 0, len(hosts))
	seen := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		norm, err := ValidateHost(h)
		if err != nil {
			return nil, err
		}
		if seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out, nil
}

// AllowedHosts merges DefaultHosts with validated custom entries.
func AllowedHosts(custom []string) []string {
	out := make([]string, 0, len(DefaultHosts)+len(custom))
	out = append(out, DefaultHosts...)
	for _, c := range custom {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// HostAllowed reports whether (host, port) matches any entry in rules.
// Only ports 80 and 443 are permitted; IP literals never match allowlist rules.
func HostAllowed(host string, port int, rules []string) bool {
	if port != 80 && port != 443 {
		return false
	}
	clean := normalizeTargetHost(host)
	if clean == "" {
		return false
	}
	if _, err := netip.ParseAddr(clean); err == nil {
		return false
	}
	for _, rule := range rules {
		rHost, rPort, wildcard := parseRule(rule)
		if rHost == "" {
			continue
		}
		if rPort != 0 && rPort != port {
			continue
		}
		if wildcard {
			if strings.HasSuffix(clean, "."+rHost) && len(clean) > len(rHost)+1 {
				return true
			}
			continue
		}
		if clean == rHost {
			return true
		}
	}
	return false
}

func parseRule(rule string) (host string, port int, wildcard bool) {
	s := strings.ToLower(strings.TrimSpace(rule))
	if idx := strings.LastIndexByte(s, ':'); idx >= 0 && strings.IndexByte(s, ':') == idx {
		p, err := strconv.Atoi(s[idx+1:])
		if err != nil || (p != 80 && p != 443) {
			return "", 0, false
		}
		port = p
		s = s[:idx]
	}
	if strings.HasPrefix(s, "*.") {
		wildcard = true
		s = s[2:]
	}
	s = strings.TrimSuffix(s, ".")
	return s, port, wildcard
}

func normalizeTargetHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimSuffix(h, ".")
	if h == "" || strings.ContainsAny(h, "/\\?#@ \t\r\n") {
		return ""
	}
	return h
}

// SanitizeHost strips control characters and caps length for safe single-line output.
func SanitizeHost(host string) string {
	var b strings.Builder
	for i := 0; i < len(host) && b.Len() < 253; i++ {
		c := host[i]
		if c >= 0x20 && c < 0x7f {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return "(invalid)"
	}
	return b.String()
}

// FormatRefused formats the single-line message written to HTTP responses and build output.
func FormatRefused(host string) string {
	return "build-proxy: refused " + SanitizeHost(host) + " (a project manager can add host names in the settings of the project; private addresses and other ports stay closed)"
}
