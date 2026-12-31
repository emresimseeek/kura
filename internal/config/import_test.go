package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestImportPrivateHosts(t *testing.T) {
	t.Setenv("KURA_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("KURA_IMPORT_PRIVATE_HOSTS", "Jira.Internal:443, 10.0.4.7:8080")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	want := "jira.internal:443,10.0.4.7:8080"
	if strings.Join(cfg.ImportPrivateHosts, ",") != want {
		t.Fatalf("ImportPrivateHosts = %v, want %s", cfg.ImportPrivateHosts, want)
	}

	for _, bad := range []string{"*.internal:443", "10.0.0.0/8", "jira.internal", "169.254.169.254:80", "100.100.100.200:80"} {
		t.Setenv("KURA_IMPORT_PRIVATE_HOSTS", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "KURA_IMPORT_PRIVATE_HOSTS") {
			t.Errorf("Load(%q) = %v, want error naming KURA_IMPORT_PRIVATE_HOSTS", bad, err)
		}
	}
}
