package leak

import (
	"strings"
	"testing"
)

func TestCheckPath(t *testing.T) {
	blocked := []string{
		".env",
		"sub/.env",
		".env.local",
		".env.production",
		"certs/server.pem",
		"keys/dev.key",
		"ssh/id_rsa",
		"ssh/id_rsa_prod",
		"store.p12",
		"vault.kdbx",
		".aws/credentials",
		".claude/.credentials.json",
		".codex/auth.json",
		".local/share/opencode/auth.json",
		"runner.json",
	}
	for _, p := range blocked {
		if kind := CheckPath(p); kind == "" {
			t.Errorf("CheckPath(%q) = empty, want hit", p)
		}
	}
	allowed := []string{
		".env.example",
		".env.sample",
		".env.template",
		"sub/.env.example",
		"ssh/id_rsa.pub",
		"internal/service/keys.go",
		"README.md",
		".npmrc",
	}
	for _, p := range allowed {
		if kind := CheckPath(p); kind != "" {
			t.Errorf("CheckPath(%q) = %q, want empty", p, kind)
		}
	}
}

func TestScanLineAndFormatNoValue(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcDEF1234567890"
	kuraTok := "kura_runner_abcdefghijklmnopqrstuvwxyz12"
	priv := "-----BEGIN OPENSSH PRIVATE KEY-----"

	cases := []struct {
		line string
		want string
	}{
		{"token = " + jwt, "signed web token"},
		{"auth=" + kuraTok, "kura token"},
		{priv, "private key block"},
		{"plain code line", ""},
		{"//registry.npmjs.org/:_authToken=abcdef0123456789abcd", "npm login"},
		{"//registry.npmjs.org/:_authToken=${NPM_TOKEN}", ""},
		{"func kura_backup_before_upgrade_of_database()", ""},
		{".sk-chase-dot-before-animation {}", ""},
	}
	for _, tc := range cases {
		if got := ScanLine(tc.line); got != tc.want {
			t.Errorf("ScanLine(%q) = %q, want %q", tc.want, got, tc.want)
		}
	}

	hits := []Finding{{Path: "a.go", Line: 12, Kind: "kura token"}, {Path: ".env", Kind: "sensitive env file"}}
	msg := FormatFindings(hits)
	if !strings.Contains(msg, "a.go:12 (kura token)") || !strings.Contains(msg, ".env (sensitive env file)") {
		t.Fatalf("unexpected format: %s", msg)
	}
	if strings.Contains(msg, kuraTok) || strings.Contains(msg, jwt) {
		t.Fatalf("format leaked secret value: %s", msg)
	}
}

func TestAllowPatterns(t *testing.T) {
	for _, bad := range []string{"", "/abs/.env", "../escape", "a/../b", "bad\nline"} {
		if err := CheckPattern(bad); err == nil {
			t.Errorf("CheckPattern(%q) succeeded, want error", bad)
		}
	}
	allows := []string{"testdata/fake.pem", "fixtures/*.key", "**/sample.env", "vendor/"}
	if !IsAllowed("testdata/fake.pem", allows) {
		t.Errorf("expected exact match allowed")
	}
	if !IsAllowed("fixtures/test.key", allows) {
		t.Errorf("expected glob match allowed")
	}
	if !IsAllowed("a/b/sample.env", allows) {
		t.Errorf("expected ** match allowed")
	}
	if !IsAllowed("vendor/pkg/key.pem", allows) {
		t.Errorf("expected dir prefix allowed")
	}
	if IsAllowed("prod/real.pem", allows) {
		t.Errorf("expected unmatched path blocked")
	}
}

func TestScrub(t *testing.T) {
	kuraTok := "kura" + "_runner_abcdefghijklmnopqrstuvwxyz12"
	skTok := "sk" + "-ant-1234567890abcdefghijklmnop"
	priv := "-----BEGIN " + "OPENSSH PRIVATE KEY-----\nabc123secretbody\n-----END " + "OPENSSH PRIVATE KEY-----"
	raw := "key=" + kuraTok + " api=" + skTok + " url=https://alice:hunter2pw@example.com/p api_key=realSecretValue12345 placeholder=example_value_12345 func=kura_backup_before_upgrade_of_database\n" + priv
	got := Scrub(raw)
	for _, secret := range []string{kuraTok, skTok, "hunter2pw", "realSecretValue12345", "abc123secretbody", "BEGIN OPENSSH PRIVATE KEY"} {
		if strings.Contains(got, secret) {
			t.Errorf("Scrub leaked %q in %q", secret, got)
		}
	}
	for _, keep := range []string{"placeholder=example_value_12345", "kura_backup_before_upgrade_of_database", "[redacted]"} {
		if !strings.Contains(got, keep) {
			t.Errorf("Scrub should keep %q in %q", keep, got)
		}
	}
}
