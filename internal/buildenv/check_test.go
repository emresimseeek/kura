package buildenv

import (
	"strings"
	"testing"
)

func TestCheckName(t *testing.T) {
	allowed := []string{"APP_ENV", "TEST_DATABASE_URL", "PORT", "_CUSTOM_1", "STRIPE_MOCK_KEY"}
	for _, n := range allowed {
		if err := CheckName(n); err != nil {
			t.Errorf("expected %q allowed, got %v", n, err)
		}
	}
	blocked := []string{
		"", "lower_case", "1ABC", "HAS-DASH", strings.Repeat("A", 65),
		"PATH", "HOME", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES",
		"NODE_OPTIONS", "GIT_SSH_COMMAND", "KURA_TOKEN", "MISE_YES",
		"XDG_CONFIG_HOME", "TMPDIR", "GOTMPDIR", "GOFLAGS", "GOPROXY",
		"PYTHONSTARTUP", "RUSTC_WRAPPER", "NPM_CONFIG_REGISTRY", "HTTP_PROXY",
		"SSH_AUTH_SOCK", "GPG_TTY", "SSL_CERT_FILE", "LC_ALL",
	}
	for _, n := range blocked {
		if err := CheckName(n); err == nil {
			t.Errorf("expected %q blocked", n)
		}
	}
}

func TestCheckValue(t *testing.T) {
	allowed := []string{
		"",
		"test",
		"postgres://postgres:test@localhost:5432/app_test",
		"postgres://postgres:test@127.0.0.1:5432/app_test",
		"postgres://u:p@db:5432/app_test",
		"postgres://u:p@db.example.com:5432/app_test",
		"redis://localhost:6379/0",
		"mongodb://user:pass@mongo.test/app",
		"https://api.example.com/v1",
		"http://user:pass@127.0.0.1:8080/api",
		"dummy-not-a-real-key-1234",
	}
	for _, v := range allowed {
		if err := CheckValue("TEST_VAR", v); err != nil {
			t.Errorf("expected value %q allowed, got %v", v, err)
		}
	}

	blocked := []string{
		strings.Repeat("a", MaxValueBytes+1),
		"abc\x00def",
		"-----BEGIN RSA PRIVATE KEY-----\nabc",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"kura_runner_0123456789abcdef012345",
		"sk-ant-api03-0123456789abcdefghij012345",
		"sk-proj-0123456789abcdefghij012345",
		"ghp_0123456789abcdefghij012345",
		"github_pat_0123456789abcdefghij012345",
		"glpat-0123456789abcdef01",
		"AKIAIOSFODNN7EXAMPLE",
		"AIzaSy0123456789abcdefghij0123456789",
		"xoxb-0123456789-abcdef",
		"npm_0123456789abcdefghij01",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		"postgres://admin:secret@prod.db.internal.company.com:5432/app",
		"postgresql://admin:secret@10.0.0.5:5432/app",
		"redis://default:pw@my-redis.upstash.io:6379",
		"mongodb+srv://u:p@cluster0.abcde.mongodb.net/prod",
		"mysql://root:pw@rds.amazonaws.com/prod",
		"https://alice:hunter2@api.github.com/repos",
	}
	for _, v := range blocked {
		err := CheckValue("TEST_VAR", v)
		if err == nil {
			t.Errorf("expected value %q blocked", v)
			continue
		}
		if len(v) >= 16 && strings.Contains(err.Error(), v) {
			t.Errorf("error leaked secret value: %v", err)
		}
	}
}

func TestCheckTotal(t *testing.T) {
	okVars := map[string]string{}
	for i := range 16 {
		k := "VAR_" + string(rune('A'+i))
		okVars[k] = strings.Repeat("x", MaxValueBytes-len(k))
	}
	if err := CheckTotal(okVars); err != nil {
		t.Fatalf("expected exactly 64 KB allowed, got %v", err)
	}
	okVars["EXTRA"] = "1"
	if err := CheckTotal(okVars); err == nil {
		t.Fatal("expected > 64 KB rejected")
	}
}
