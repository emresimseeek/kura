package store

import (
	"testing"
	"time"
)

func TestPostgresConfig(t *testing.T) {
	c, err := postgresConfig("postgres://postgres:test@127.0.0.1:5432/kura?sslmode=disable")
	if err != nil {
		t.Fatalf("postgresConfig: %v", err)
	}
	if c.StatementCacheCapacity != 64 {
		t.Fatalf("StatementCacheCapacity = %d, want 64", c.StatementCacheCapacity)
	}
	if pgMaxIdleConns < 2 || pgMaxIdleConns > 3 {
		t.Fatalf("pgMaxIdleConns = %d, want 2..3", pgMaxIdleConns)
	}
	if pgConnMaxIdleTime < 5*time.Minute {
		t.Fatalf("pgConnMaxIdleTime = %v, want at least 5m", pgConnMaxIdleTime)
	}
}
