package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestVerifyImagesManifest(t *testing.T) {
	key := newTestKey(t)
	other := newTestKey(t)
	d1 := "sha256:" + strings.Repeat("a", 64)
	d2 := "sha256:" + strings.Repeat("b", 64)
	d3 := "sha256:" + strings.Repeat("c", 64)

	m, err := BuildImageManifest("2.5.0", d1, d2, d3, false, "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	imgSum := sha256.Sum256(raw)
	archiveSum := strings.Repeat("1", 64)
	sums := []byte(fmt.Sprintf("%s  kura_2.5.0_linux_amd64.tar.gz\n%s  images.json\n", archiveSum, hex.EncodeToString(imgSum[:])))
	sig := ed25519.Sign(key.priv, CanonicalMessage("2.5.0", sums))

	// Valid manifest and signature pass, and older clients still read SHA256SUMS.
	got, err := VerifyImagesManifest("2.5.0", sums, sig, raw, []ed25519.PublicKey{key.pub})
	if err != nil {
		t.Fatalf("VerifyImagesManifest valid: %v", err)
	}
	if got.Version != "2.5.0" || got.Images["kura"] != d1 || got.MinChangeoverVersion != DefaultMinChangeoverVersion {
		t.Fatalf("unexpected manifest: %+v", got)
	}
	if parsed, err := ParseSHA256Sums(sums, "kura_2.5.0_linux_amd64.tar.gz"); err != nil || parsed != archiveSum {
		t.Fatalf("older client checksum lookup failed: %q %v", parsed, err)
	}

	// Wrong key, tampered images.json, and wrong version all wrap ErrBadSignature.
	if _, err := VerifyImagesManifest("2.5.0", sums, sig, raw, []ed25519.PublicKey{other.pub}); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("wrong key err = %v, want ErrBadSignature", err)
	}
	tampered := bytesReplace(raw, d1, "sha256:"+strings.Repeat("d", 64))
	if _, err := VerifyImagesManifest("2.5.0", sums, sig, tampered, []ed25519.PublicKey{key.pub}); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("tampered images.json err = %v, want ErrBadSignature", err)
	}
	if _, err := VerifyImagesManifest("2.5.1", sums, sig, raw, []ed25519.PublicKey{key.pub}); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("wrong version err = %v, want ErrBadSignature", err)
	}
}

func TestDetectNeedsApproval(t *testing.T) {
	if DetectNeedsApproval("### Changed\n- Minor UI polish", map[string]string{"0055_add_col.sql": "ALTER TABLE x ADD y TEXT;"}) {
		t.Fatal("ordinary release must not require approval")
	}
	if !DetectNeedsApproval("This migration cannot be taken back.", nil) {
		t.Fatal("notes saying migration cannot be taken back must require approval")
	}
	if !DetectNeedsApproval("", map[string]string{"internal/store/migrations/0055_drop.breaking": ""}) {
		t.Fatal(".breaking marker must require approval")
	}
	if !DetectNeedsApproval("", map[string]string{"internal/store/migrations/0055_drop.sql": "-- kura:irreversible\nDROP TABLE old;"}) {
		t.Fatal("-- kura:irreversible header must require approval")
	}
	m, err := BuildImageManifest("2.6.0", "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64), "sha256:"+strings.Repeat("c", 64), true, "")
	if err != nil {
		t.Fatal(err)
	}
	if m.MinChangeoverVersion != "2.6.0" {
		t.Fatalf("breaking release min_changeover_version = %q, want 2.6.0", m.MinChangeoverVersion)
	}
}

func bytesReplace(in []byte, old, repl string) []byte {
	return []byte(strings.Replace(string(in), old, repl, 1))
}
