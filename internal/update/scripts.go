package update

import (
	"context"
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

// FetchScript verifies SHA256SUMS and SHA256SUMS.sig via FetchScriptSum, then
// downloads name (autoupdate.sh or changeover.sh) and checks that it is
// non-empty and matches the signed SHA-256 digest before returning its bytes
// and lowercase hex digest. Returns ErrScriptMissing when the signed
// SHA256SUMS omits name or the script returns HTTP 404, and wraps
// ErrBadSignature when verification fails.
func FetchScript(ctx context.Context, opts Options, version, name string) ([]byte, string, error) {
	opts = opts.withDefaults()
	wantSum, err := FetchScriptSum(ctx, opts, version, name)
	if err != nil {
		return nil, "", err
	}
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	releaseBase := strings.TrimRight(opts.ReleaseBaseURL, "/") + "/v" + v
	scriptBytes, err := fetchReleaseFile(ctx, opts.HTTPClient, releaseBase+"/"+name, opts.AllowedHosts, opts.AllowLoopback, maxScriptBytes)
	if err != nil {
		var statusErr httpStatusError
		if errors.As(err, &statusErr) && statusErr.code == http.StatusNotFound {
			return nil, "", fmt.Errorf("%w: %s for %s", ErrScriptMissing, name, v)
		}
		return nil, "", fmt.Errorf("download %s for %s: %w", name, v, err)
	}
	if len(scriptBytes) == 0 {
		return nil, "", fmt.Errorf("%w: %s is empty", ErrBadSignature, name)
	}
	sum := sha256.Sum256(scriptBytes)
	if !equalHex(hex.EncodeToString(sum[:]), wantSum) {
		return nil, "", fmt.Errorf("%w: %s SHA-256 checksum mismatch", ErrBadSignature, name)
	}
	return scriptBytes, wantSum, nil
}
