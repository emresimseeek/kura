// Package config reads settings from the environment.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type OAuthApp struct{ ClientID, ClientSecret string }

func (a OAuthApp) Enabled() bool { return a.ClientID != "" && a.ClientSecret != "" }

type Config struct {
	Addr           string
	DataDir        string
	DatabaseURL    string
	BaseURL        string
	SMTPURL        string
	SMTPFrom       string
	MaxUploadBytes int64
	Google, GitHub OAuthApp
	// TrustProxy makes X-Forwarded-For the client address. Set it only behind
	// a reverse proxy that overwrites the header.
	TrustProxy bool
	// AllowPrivateWebhooks permits webhook URLs on local networks.
	AllowPrivateWebhooks bool
	SecretKey            []byte
	// BackupDir receives a backup every night, unless it is empty. The last
	// BackupKeep of them are kept.
	BackupDir  string
	BackupKeep int
}

func env(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

// Addr is where the server listens.
func Addr() string { return env("KURA_ADDR", "127.0.0.1:8080") }

func Load() (Config, error) {
	c := Config{
		Addr:                 Addr(),
		DataDir:              env("KURA_DATA_DIR", "./data"),
		DatabaseURL:          env("KURA_DATABASE_URL", ""),
		SMTPURL:              env("KURA_SMTP_URL", ""),
		SMTPFrom:             env("KURA_SMTP_FROM", ""),
		Google:               OAuthApp{env("KURA_GOOGLE_CLIENT_ID", ""), env("KURA_GOOGLE_CLIENT_SECRET", "")},
		GitHub:               OAuthApp{env("KURA_GITHUB_CLIENT_ID", ""), env("KURA_GITHUB_CLIENT_SECRET", "")},
		TrustProxy:           env("KURA_TRUST_PROXY", "false") == "true",
		AllowPrivateWebhooks: env("KURA_ALLOW_PRIVATE_WEBHOOKS", "false") == "true",
		BackupDir:            env("KURA_BACKUP_DIR", ""),
	}
	var err error
	if c.BackupKeep, err = strconv.Atoi(env("KURA_BACKUP_KEEP", "7")); err != nil || c.BackupKeep < 1 {
		return c, errors.New("KURA_BACKUP_KEEP must be a number from 1")
	}
	mb, err := strconv.ParseInt(env("KURA_MAX_UPLOAD_MB", "25"), 10, 64)
	if err != nil || mb < 1 || mb > 2048 {
		return c, errors.New("KURA_MAX_UPLOAD_MB must be a number from 1 to 2048")
	}
	c.MaxUploadBytes = mb << 20
	base := env("KURA_BASE_URL", "http://"+strings.Replace(c.Addr, "0.0.0.0", "127.0.0.1", 1))
	u, err := url.Parse(strings.TrimSuffix(base, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" {
		return c, fmt.Errorf("KURA_BASE_URL must look like https://kura.example.com, got %q", base)
	}
	c.BaseURL = u.String()
	if err := os.MkdirAll(c.DataDir, 0o700); err != nil {
		return c, fmt.Errorf("create data folder: %w", err)
	}
	c.SecretKey, err = secretKey(env("KURA_SECRET_KEY", ""), filepath.Join(c.DataDir, "secret.key"))
	return c, err
}

func secretKey(value, path string) ([]byte, error) {
	if value == "" {
		raw, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			key := make([]byte, 32)
			rand.Read(key)
			return key, os.WriteFile(path, []byte(hex.EncodeToString(key)+"\n"), 0o600)
		}
		if err != nil {
			return nil, err
		}
		value = strings.TrimSpace(string(raw))
	}
	key, err := hex.DecodeString(value)
	if err != nil || len(key) != 32 {
		return nil, errors.New("the secret key must be 64 hexadecimal characters (openssl rand -hex 32)")
	}
	return key, nil
}
