// Package update checks for, verifies, and installs signed Kura releases.
package update

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// MaxPublicKeys limits the compiled-in signing key list to two entries so a
// key can be rotated while existing binaries trust both the old and new key.
const MaxPublicKeys = 2

// ReleasePublicKeys lists up to two hex-encoded Ed25519 public keys (64 hex
// characters each) trusted to verify SHA256SUMS.sig for Kura releases.
// The private half exists only as a secret of the release workflow. To rotate it,
// ship a release that lists both keys, sign with the new one from then on, and
// drop the old one a few releases later.
var ReleasePublicKeys = []string{
	"bf074e67dff28f0654190088d669fd361443df84a3f6ecf534bbd86a7dc7b44b",
}

// ErrNoPublicKeys is returned when no release signing public key is compiled in.
var ErrNoPublicKeys = errors.New("no release signing public key is compiled into this build")

// ParsePublicKeys decodes and validates 1 to MaxPublicKeys hex-encoded Ed25519 public keys.
func ParsePublicKeys(hexKeys []string) ([]ed25519.PublicKey, error) {
	if len(hexKeys) == 0 {
		return nil, ErrNoPublicKeys
	}
	if len(hexKeys) > MaxPublicKeys {
		return nil, fmt.Errorf("too many release signing public keys (%d, max %d)", len(hexKeys), MaxPublicKeys)
	}
	out := make([]ed25519.PublicKey, 0, len(hexKeys))
	for i, raw := range hexKeys {
		s := strings.TrimSpace(raw)
		if len(s) != ed25519.PublicKeySize*2 {
			return nil, fmt.Errorf("release signing public key %d has invalid length", i+1)
		}
		b, err := hex.DecodeString(s)
		if err != nil || len(b) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("release signing public key %d is not valid hex", i+1)
		}
		out = append(out, ed25519.PublicKey(b))
	}
	return out, nil
}

// CanonicalMessage returns the exact bytes signed by SHA256SUMS.sig.
// Binding the version prevents replaying a signed SHA256SUMS from another release.
func CanonicalMessage(version string, sums []byte) []byte {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	header := fmt.Sprintf("kura-release-v1\nversion=%s\nsha256sums-bytes=%d\n\n", v, len(sums))
	msg := make([]byte, 0, len(header)+len(sums))
	msg = append(msg, header...)
	msg = append(msg, sums...)
	return msg
}

// VerifySumsSignature checks that sig is a valid Ed25519 signature over the
// canonical release message for version and sums using one of keys.
func VerifySumsSignature(version string, sums, sig []byte, keys []ed25519.PublicKey) error {
	if len(keys) == 0 {
		return ErrNoPublicKeys
	}
	if len(keys) > MaxPublicKeys {
		return fmt.Errorf("too many release signing public keys (%d, max %d)", len(keys), MaxPublicKeys)
	}
	if !IsReleaseVersion(version) {
		return fmt.Errorf("invalid release version %q", version)
	}
	if len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("invalid signature size (%d bytes, expected %d)", len(sig), ed25519.SignatureSize)
	}
	msg := CanonicalMessage(version, sums)
	for _, pub := range keys {
		if len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, msg, sig) {
			return nil
		}
	}
	return errors.New("release signature does not match any trusted public key for this version")
}
