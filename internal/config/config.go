// Package config reads settings from the environment.
package config

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/mailer"
	"github.com/emresimseeek/kura/internal/outbound"
)

type OAuthApp struct{ ClientID, ClientSecret string }

func (a OAuthApp) Enabled() bool { return a.ClientID != "" && a.ClientSecret != "" }

// S3 is a bucket for files or for backups.
type S3 struct {
	Endpoint, Bucket, Region, Prefix, AccessKeyID, SecretAccessKey string
	// PathStyle is "true", "false" or empty, meaning by the endpoint.
	PathStyle string
}

func (s S3) Enabled() bool { return s.Bucket != "" }

type Config struct {
	Addr           string
	DataDir        string
	DatabaseURL    string
	BaseURL        string
	SMTPURL        string
	SMTPFrom       string
	MaxUploadBytes int64
	Google, GitHub OAuthApp
	OIDC           OIDC
	// S3 is where files are kept instead of the data folder.
	S3 S3
	// TrustProxy makes X-Forwarded-For the client address. Set it only behind
	// a reverse proxy that overwrites the header.
	TrustProxy bool
	// AllowPrivateWebhooks permits webhook URLs on local networks.
	AllowPrivateWebhooks bool
	// ImportPrivateHosts lists exact host:port entries allowed for imports on
	// private networks and plain http. Cloud metadata addresses stay refused.
	ImportPrivateHosts []string
	SecretKey          []byte
	// BackupDir and BackupS3 each receive a backup every night, unless they are
	// empty. The last BackupKeep of them are kept in each place.
	BackupDir  string
	BackupS3   S3
	BackupKeep int
}

// FilesDir holds the uploaded files, or only those on their way to S3.
func (c Config) FilesDir() string { return filepath.Join(c.DataDir, "files") }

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
		Addr:        Addr(),
		DataDir:     env("KURA_DATA_DIR", "./data"),
		DatabaseURL: env("KURA_DATABASE_URL", ""),
		SMTPURL:     env("KURA_SMTP_URL", ""),
		SMTPFrom:    env("KURA_SMTP_FROM", ""),
		Google:      OAuthApp{env("KURA_GOOGLE_CLIENT_ID", ""), env("KURA_GOOGLE_CLIENT_SECRET", "")},
		GitHub:      OAuthApp{env("KURA_GITHUB_CLIENT_ID", ""), env("KURA_GITHUB_CLIENT_SECRET", "")},
		BackupDir:   env("KURA_BACKUP_DIR", ""),
	}
	var err error
	if c.BackupKeep, err = strconv.Atoi(env("KURA_BACKUP_KEEP", "7")); err != nil || c.BackupKeep < 1 {
		return c, errors.New("KURA_BACKUP_KEEP must be a number from 1")
	}
	if c.TrustProxy, err = flag("KURA_TRUST_PROXY"); err != nil {
		return c, err
	}
	if c.AllowPrivateWebhooks, err = flag("KURA_ALLOW_PRIVATE_WEBHOOKS"); err != nil {
		return c, err
	}
	if c.ImportPrivateHosts, err = outbound.ParseHostList(env("KURA_IMPORT_PRIVATE_HOSTS", "")); err != nil {
		return c, fmt.Errorf("KURA_IMPORT_PRIVATE_HOSTS: %w", err)
	}
	for name, app := range map[string]OAuthApp{"GOOGLE": c.Google, "GITHUB": c.GitHub} {
		if (app.ClientID == "") != (app.ClientSecret == "") {
			return c, fmt.Errorf("set both KURA_%[1]s_CLIENT_ID and KURA_%[1]s_CLIENT_SECRET, or neither", name)
		}
	}
	if c.OIDC, err = loadOIDC(); err != nil {
		return c, err
	}
	if c.SMTPURL != "" {
		// Without a sender one is made from the other settings.
		if _, err := mailer.New(c.SMTPURL, cmp.Or(c.SMTPFrom, "kura@localhost")); err != nil {
			return c, fmt.Errorf("KURA_SMTP_URL and KURA_SMTP_FROM: %w", err)
		}
	}
	mb, err := strconv.ParseInt(env("KURA_MAX_UPLOAD_MB", "25"), 10, 64)
	if err != nil || mb < 1 || mb > 2048 {
		return c, errors.New("KURA_MAX_UPLOAD_MB must be a number from 1 to 2048")
	}
	c.MaxUploadBytes = mb << 20
	host, port, err := net.SplitHostPort(c.Addr)
	if err != nil || port == "" {
		return c, fmt.Errorf("KURA_ADDR must look like 127.0.0.1:8080, got %q", c.Addr)
	}
	if ip, err := netip.ParseAddr(host); host == "" || err == nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	if c.BaseURL, err = baseURL(env("KURA_BASE_URL", "http://"+net.JoinHostPort(host, port))); err != nil {
		return c, err
	}
	if c.S3, err = loadS3("KURA_S3_", "to keep files in the data folder"); err != nil {
		return c, err
	}
	if c.BackupS3, err = loadS3("KURA_BACKUP_S3_", "to send no backups to a bucket"); err != nil {
		return c, err
	}
	if err := os.MkdirAll(c.DataDir, 0o700); err != nil {
		return c, fmt.Errorf("create data folder: %w", err)
	}
	c.SecretKey, err = secretKey(env("KURA_SECRET_KEY", ""), filepath.Join(c.DataDir, "secret.key"))
	return c, err
}

func flag(name string) (bool, error) {
	v, err := strconv.ParseBool(env(name, "false"))
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", name)
	}
	return v, nil
}

// baseURL returns raw the way browsers write it in the Origin header.
func baseURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSuffix(raw, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.Path != "" || strings.ContainsAny(raw, "?#") {
		return "", errors.New("KURA_BASE_URL must look like https://kura.example.com, without a path or password")
	}
	defaultPort := map[string]string{"http": ":80", "https": ":443"}[u.Scheme]
	return u.Scheme + "://" + strings.TrimSuffix(strings.ToLower(u.Host), defaultPort), nil
}

// loadS3 reads the settings that begin with prefix. without says what it means
// to have none of them.
func loadS3(prefix, without string) (S3, error) {
	s := S3{
		Endpoint:        strings.TrimSuffix(env(prefix+"ENDPOINT", ""), "/"),
		Bucket:          env(prefix+"BUCKET", ""),
		Region:          env(prefix+"REGION", ""),
		Prefix:          strings.Trim(env(prefix+"PREFIX", ""), "/"),
		AccessKeyID:     env(prefix+"ACCESS_KEY_ID", ""),
		SecretAccessKey: env(prefix+"SECRET_ACCESS_KEY", ""),
		PathStyle:       env(prefix+"PATH_STYLE", ""),
	}
	if s == (S3{}) {
		return s, nil
	}
	var missing []string
	for _, x := range []struct{ name, value string }{
		{prefix + "ENDPOINT", s.Endpoint}, {prefix + "BUCKET", s.Bucket},
		{prefix + "ACCESS_KEY_ID", s.AccessKeyID}, {prefix + "SECRET_ACCESS_KEY", s.SecretAccessKey},
	} {
		if x.value == "" {
			missing = append(missing, x.name)
		}
	}
	if missing != nil {
		return s, fmt.Errorf("the %[1]s settings are incomplete, set %[2]s, or remove all %[1]s settings %[3]s", prefix, strings.Join(missing, ", "), without)
	}
	// The value is not repeated, because it could contain a password.
	u, err := url.Parse(s.Endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || s.Endpoint != u.Scheme+"://"+u.Host {
		return s, errors.New(prefix + "ENDPOINT must look like https://s3.example.com, without the bucket and without a path")
	}
	if s.PathStyle != "" {
		on, err := flag(prefix + "PATH_STYLE")
		if err != nil {
			return s, err
		}
		s.PathStyle = strconv.FormatBool(on)
	}
	for part := range strings.SplitSeq(s.Prefix, "/") {
		if s.Prefix != "" && (part == "" || part == "." || part == "..") {
			return s, errors.New(prefix + "PREFIX must look like kura or team/kura")
		}
	}
	return s, nil
}

func secretKey(value, path string) ([]byte, error) {
	if value == "" {
		// Creating the file fails if it exists, so that two programs starting
		// together never use different keys.
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			key := make([]byte, 32)
			rand.Read(key)
			_, err = f.WriteString(hex.EncodeToString(key) + "\n")
			if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
				_ = os.Remove(path) // A partial key would stop every later start.
			}
			return key, err
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		raw, err := os.ReadFile(path)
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
