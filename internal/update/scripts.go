package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

const (
	// AutoUpdateScriptName is the host script that drives automated server updates.
	AutoUpdateScriptName = "autoupdate.sh"
	// ChangeoverScriptName is the host script that switches blue-green containers.
	ChangeoverScriptName = "changeover.sh"

	maxScriptBytes = 1 << 20
)

var (
	// AllowedUpdateScripts lists the only release script files FetchScript and
	// FetchScriptSum accept.
	AllowedUpdateScripts = []string{AutoUpdateScriptName, ChangeoverScriptName}

	// ErrScriptMissing indicates the release does not publish the requested
	// script (for example a release published before 2.5.7).
	ErrScriptMissing = errors.New("release has no update script")
)

func validateScriptName(name string) error {
	if !slices.Contains(AllowedUpdateScripts, name) {
		return fmt.Errorf("script name %q is not allowed (expected %s or %s)", name, AutoUpdateScriptName, ChangeoverScriptName)
	}
	return nil
}

// VerifyScript checks the Ed25519 signature of SHA256SUMS for version, confirms
// name is listed in SHA256SUMS, verifies script is non-empty and matches that
// SHA-256 checksum, and returns the lowercase hex checksum.
func VerifyScript(version, name string, sums, sig, script []byte, keys []ed25519.PublicKey) (string, error) {
	if err := validateScriptName(name); err != nil {
		return "", err
	}
	if err := VerifySumsSignature(version, sums, sig, keys); err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	wantSum, err := ParseSHA256Sums(sums, name)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	if len(script) == 0 {
		return "", fmt.Errorf("%w: %s is empty", ErrBadSignature, name)
	}
	sum := sha256.Sum256(script)
	if !equalHex(hex.EncodeToString(sum[:]), wantSum) {
		return "", fmt.Errorf("%w: %s SHA-256 checksum mismatch", ErrBadSignature, name)
	}
	return wantSum, nil
}

func fetchSumsAndSig(ctx context.Context, opts Options, v string) (sums, sig []byte, err error) {
	releaseBase := strings.TrimRight(opts.ReleaseBaseURL, "/") + "/v" + v
	sums, err = fetchReleaseFile(ctx, opts.HTTPClient, releaseBase+"/SHA256SUMS", opts.AllowedHosts, opts.AllowLoopback, maxSumsBytes)
	if err != nil {
		var statusErr httpStatusError
		if errors.As(err, &statusErr) && statusErr.code == http.StatusNotFound {
			return nil, nil, fmt.Errorf("%w: SHA256SUMS missing for %s", ErrBadSignature, v)
		}
		return nil, nil, fmt.Errorf("download SHA256SUMS for %s: %w", v, err)
	}
	sig, err = fetchReleaseFile(ctx, opts.HTTPClient, releaseBase+"/SHA256SUMS.sig", opts.AllowedHosts, opts.AllowLoopback, maxSigBytes)
	if err != nil {
		var statusErr httpStatusError
		if errors.As(err, &statusErr) && statusErr.code == http.StatusNotFound {
			return nil, nil, fmt.Errorf("%w: SHA256SUMS.sig missing for %s", ErrBadSignature, v)
		}
		return nil, nil, fmt.Errorf("download SHA256SUMS.sig for %s: %w", v, err)
	}
	return sums, sig, nil
}

// FetchScript downloads name (autoupdate.sh or changeover.sh), SHA256SUMS, and
// SHA256SUMS.sig for version from ReleaseBaseURL and verifies both the signature
// and checksum before returning the script bytes and lowercase SHA-256 hex digest.
// Returns ErrScriptMissing when the script returns HTTP 404, and wraps
// ErrBadSignature when verification fails.
func FetchScript(ctx context.Context, opts Options, version, name string) ([]byte, string, error) {
	if err := validateScriptName(name); err != nil {
		return nil, "", err
	}
	opts = opts.withDefaults()
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if !IsReleaseVersion(v) {
		return nil, "", fmt.Errorf("invalid release version %q", version)
	}
	keysRaw, _ := opts.publicKeys()
	pubKeys, err := ParsePublicKeys(keysRaw)
	if err != nil {
		return nil, "", err
	}
	releaseBase := strings.TrimRight(opts.ReleaseBaseURL, "/") + "/v" + v
	scriptBytes, err := fetchReleaseFile(ctx, opts.HTTPClient, releaseBase+"/"+name, opts.AllowedHosts, opts.AllowLoopback, maxScriptBytes)
	if err != nil {
		var statusErr httpStatusError
		if errors.As(err, &statusErr) && statusErr.code == http.StatusNotFound {
			return nil, "", fmt.Errorf("%w: %s for %s", ErrScriptMissing, name, v)
		}
		return nil, "", fmt.Errorf("download %s for %s: %w", name, v, err)
	}
	sumsBytes, sigBytes, err := fetchSumsAndSig(ctx, opts, v)
	if err != nil {
		return nil, "", err
	}
	sum, err := VerifyScript(v, name, sumsBytes, sigBytes, scriptBytes, pubKeys)
	if err != nil {
		return nil, "", err
	}
	return scriptBytes, sum, nil
}

// FetchScriptSum downloads SHA256SUMS and SHA256SUMS.sig for version, verifies
// the signature against the trusted keys, and returns the signed lowercase
// SHA-256 hex digest for name. Returns ErrScriptMissing when the validly signed
// SHA256SUMS does not list name (for example a release before 2.5.7).
func FetchScriptSum(ctx context.Context, opts Options, version, name string) (string, error) {
	if err := validateScriptName(name); err != nil {
		return "", err
	}
	opts = opts.withDefaults()
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if !IsReleaseVersion(v) {
		return "", fmt.Errorf("invalid release version %q", version)
	}
	keysRaw, _ := opts.publicKeys()
	pubKeys, err := ParsePublicKeys(keysRaw)
	if err != nil {
		return "", err
	}
	sumsBytes, sigBytes, err := fetchSumsAndSig(ctx, opts, v)
	if err != nil {
		return "", err
	}
	if err := VerifySumsSignature(v, sumsBytes, sigBytes, pubKeys); err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	sum, err := ParseSHA256Sums(sumsBytes, name)
	if err != nil {
		return "", fmt.Errorf("%w: %s for %s", ErrScriptMissing, name, v)
	}
	return sum, nil
}
