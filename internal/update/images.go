package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	// ImagesManifestName is the release asset describing container image digests
	// and migration compatibility for automated server updates.
	ImagesManifestName = "images.json"

	// DefaultMinChangeoverVersion is the oldest release that holds the
	// PostgreSQL advisory lock for background jobs.
	DefaultMinChangeoverVersion = "2.4.0"

	maxImagesManifestBytes = 64 << 10
)

var (
	// RequiredImages lists every container image published in a Kura release.
	RequiredImages = []string{"kura", "kura-runner", "kura-builder"}

	// ErrManifestMissing indicates the release has no images.json asset (for
	// example a release published before automated server updates existed).
	ErrManifestMissing = errors.New("release has no images.json")

	// ErrBadSignature indicates signature, checksum, or manifest verification failed.
	ErrBadSignature = errors.New("release verification failed")

	digestRe          = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	migrationHeaderRe = regexp.MustCompile(`(?mi)^--[ \t]*kura:(breaking|irreversible|needs-approval)\b`)
	notesApprovalRe   = regexp.MustCompile(`(?i)\b(cannot be taken back|cannot be rolled back|breaks the (previous|older) version|incompatible with the (previous|older) version|irreversible migration|breaking migration|needs approval|requires approval|do not start an older version)\b`)
)

// ImageManifest is the contents of images.json attached to each signed release.
type ImageManifest struct {
	Version              string            `json:"version"`
	Images               map[string]string `json:"images"`
	NeedsApproval        bool              `json:"needs_approval"`
	MinChangeoverVersion string            `json:"min_changeover_version"`
}

// BuildImageManifest validates inputs and constructs an ImageManifest.
func BuildImageManifest(version, kuraDigest, runnerDigest, builderDigest string, needsApproval bool, minChangeover string) (ImageManifest, error) {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if !IsReleaseVersion(v) {
		return ImageManifest{}, fmt.Errorf("invalid release version %q", version)
	}
	images := map[string]string{
		"kura":         strings.ToLower(strings.TrimSpace(kuraDigest)),
		"kura-runner":  strings.ToLower(strings.TrimSpace(runnerDigest)),
		"kura-builder": strings.ToLower(strings.TrimSpace(builderDigest)),
	}
	for _, name := range RequiredImages {
		if !digestRe.MatchString(images[name]) {
			return ImageManifest{}, fmt.Errorf("invalid digest for %s: %q", name, images[name])
		}
	}
	mc := strings.TrimPrefix(strings.TrimSpace(minChangeover), "v")
	if mc == "" {
		mc = DefaultMinChangeoverVersion
		if needsApproval {
			mc = v
		}
	}
	if !IsReleaseVersion(mc) {
		return ImageManifest{}, fmt.Errorf("invalid min_changeover_version %q", minChangeover)
	}
	return ImageManifest{
		Version:              v,
		Images:               images,
		NeedsApproval:        needsApproval,
		MinChangeoverVersion: mc,
	}, nil
}

// DetectNeedsApproval reports whether release notes or newly added migration
// files signal an irreversible or backwards-incompatible database migration.
// addedMigrations maps filename (base or relative path) to file contents.
func DetectNeedsApproval(notes string, addedMigrations map[string]string) bool {
	if notesApprovalRe.MatchString(notes) {
		return true
	}
	for name, content := range addedMigrations {
		base := strings.ToLower(filepath.Base(name))
		if strings.HasSuffix(base, ".breaking") || strings.HasSuffix(base, ".irreversible") {
			return true
		}
		if strings.HasSuffix(base, ".sql") && migrationHeaderRe.MatchString(content) {
			return true
		}
	}
	return false
}

// ParseImageManifest parses and validates raw images.json bytes for wantVersion.
func ParseImageManifest(raw []byte, wantVersion string) (ImageManifest, error) {
	want := strings.TrimPrefix(strings.TrimSpace(wantVersion), "v")
	if !IsReleaseVersion(want) {
		return ImageManifest{}, fmt.Errorf("invalid release version %q", wantVersion)
	}
	var m ImageManifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return ImageManifest{}, fmt.Errorf("invalid %s: %w", ImagesManifestName, err)
	}
	m.Version = strings.TrimPrefix(strings.TrimSpace(m.Version), "v")
	if m.Version != want {
		return ImageManifest{}, fmt.Errorf("%s version %q does not match release %q", ImagesManifestName, m.Version, want)
	}
	if len(m.Images) != len(RequiredImages) {
		return ImageManifest{}, fmt.Errorf("%s must list exactly %d images", ImagesManifestName, len(RequiredImages))
	}
	for _, name := range RequiredImages {
		d, ok := m.Images[name]
		if !ok || !digestRe.MatchString(strings.ToLower(strings.TrimSpace(d))) {
			return ImageManifest{}, fmt.Errorf("%s has invalid digest for %s", ImagesManifestName, name)
		}
		m.Images[name] = strings.ToLower(strings.TrimSpace(d))
	}
	m.MinChangeoverVersion = strings.TrimPrefix(strings.TrimSpace(m.MinChangeoverVersion), "v")
	if !IsReleaseVersion(m.MinChangeoverVersion) {
		return ImageManifest{}, fmt.Errorf("%s has invalid min_changeover_version %q", ImagesManifestName, m.MinChangeoverVersion)
	}
	return m, nil
}

// VerifyImagesManifest checks the Ed25519 signature of SHA256SUMS, confirms
// images.json matches its checksum entry in SHA256SUMS, and validates the manifest.
// Any failure wraps ErrBadSignature so callers can distinguish tampering from network errors.
func VerifyImagesManifest(version string, sums, sig, imagesJSON []byte, keys []ed25519.PublicKey) (ImageManifest, error) {
	if err := VerifySumsSignature(version, sums, sig, keys); err != nil {
		return ImageManifest{}, fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	wantSum, err := ParseSHA256Sums(sums, ImagesManifestName)
	if err != nil {
		return ImageManifest{}, fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	sum := sha256.Sum256(imagesJSON)
	if !equalHex(hex.EncodeToString(sum[:]), wantSum) {
		return ImageManifest{}, fmt.Errorf("%w: %s SHA-256 checksum mismatch", ErrBadSignature, ImagesManifestName)
	}
	m, err := ParseImageManifest(imagesJSON, version)
	if err != nil {
		return ImageManifest{}, fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	return m, nil
}

// AppendImagesChecksum appends the SHA-256 entry for images.json to sumsPath.
// It fails if images.json is already present in the file.
func AppendImagesChecksum(sumsPath string, imagesJSON []byte) error {
	existing, err := os.ReadFile(sumsPath)
	if err != nil {
		return err
	}
	if _, err := ParseSHA256Sums(existing, ImagesManifestName); err == nil {
		return fmt.Errorf("%s already contains an entry for %s", sumsPath, ImagesManifestName)
	}
	sum := sha256.Sum256(imagesJSON)
	line := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), ImagesManifestName)
	var out bytes.Buffer
	out.Write(existing)
	if len(existing) > 0 && existing[len(existing)-1] != '\n' {
		out.WriteByte('\n')
	}
	out.WriteString(line)
	return os.WriteFile(sumsPath, out.Bytes(), 0o644)
}

type httpStatusError struct {
	code int
}

func (e httpStatusError) Error() string { return fmt.Sprintf("unexpected HTTP %d", e.code) }

func fetchReleaseFile(ctx context.Context, base *http.Client, rawURL string, allowedHosts []string, allowLoopback bool, limit int64) ([]byte, error) {
	if err := validateURL(rawURL, allowedHosts, allowLoopback); err != nil {
		return nil, err
	}
	client := scopedClient(base, allowedHosts, allowLoopback, metadataTimeout)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "kura-update")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, httpStatusError{code: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return data, nil
}

// FetchImagesManifest downloads images.json, SHA256SUMS, and SHA256SUMS.sig for
// version from ReleaseBaseURL and verifies both the signature and checksum.
// Returns ErrManifestMissing when images.json returns HTTP 404, and wraps
// ErrBadSignature when verification or manifest validation fails.
func FetchImagesManifest(ctx context.Context, opts Options, version string) (ImageManifest, error) {
	opts = opts.withDefaults()
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if !IsReleaseVersion(v) {
		return ImageManifest{}, fmt.Errorf("invalid release version %q", version)
	}
	keysRaw, _ := opts.publicKeys()
	pubKeys, err := ParsePublicKeys(keysRaw)
	if err != nil {
		return ImageManifest{}, err
	}
	releaseBase := strings.TrimRight(opts.ReleaseBaseURL, "/") + "/v" + v
	imagesJSON, err := fetchReleaseFile(ctx, opts.HTTPClient, releaseBase+"/"+ImagesManifestName, opts.AllowedHosts, opts.AllowLoopback, maxImagesManifestBytes)
	if err != nil {
		var statusErr httpStatusError
		if errors.As(err, &statusErr) && statusErr.code == http.StatusNotFound {
			return ImageManifest{}, fmt.Errorf("%w for %s", ErrManifestMissing, v)
		}
		return ImageManifest{}, fmt.Errorf("download %s for %s: %w", ImagesManifestName, v, err)
	}
	sumsBytes, err := fetchReleaseFile(ctx, opts.HTTPClient, releaseBase+"/SHA256SUMS", opts.AllowedHosts, opts.AllowLoopback, maxSumsBytes)
	if err != nil {
		var statusErr httpStatusError
		if errors.As(err, &statusErr) && statusErr.code == http.StatusNotFound {
			return ImageManifest{}, fmt.Errorf("%w: SHA256SUMS missing for %s", ErrBadSignature, v)
		}
		return ImageManifest{}, fmt.Errorf("download SHA256SUMS for %s: %w", v, err)
	}
	sigBytes, err := fetchReleaseFile(ctx, opts.HTTPClient, releaseBase+"/SHA256SUMS.sig", opts.AllowedHosts, opts.AllowLoopback, maxSigBytes)
	if err != nil {
		var statusErr httpStatusError
		if errors.As(err, &statusErr) && statusErr.code == http.StatusNotFound {
			return ImageManifest{}, fmt.Errorf("%w: SHA256SUMS.sig missing for %s", ErrBadSignature, v)
		}
		return ImageManifest{}, fmt.Errorf("download SHA256SUMS.sig for %s: %w", v, err)
	}
	return VerifyImagesManifest(v, sumsBytes, sigBytes, imagesJSON, pubKeys)
}
