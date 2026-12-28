package update

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func startScriptReleaseServer(t *testing.T, version string, files map[string][]byte) *httptest.Server {
	t.Helper()
	base := "/v" + version
	mux := http.NewServeMux()
	mux.HandleFunc(base+"/", func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Path[len(base)+1:]
		body, ok := files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchScriptAndSum(t *testing.T) {
	key := newTestKey(t)
	other := newTestKey(t)
	autoBody := []byte("#!/bin/sh\necho autoupdate\n")
	changeBody := []byte("#!/bin/sh\necho changeover\n")
	autoSum := sha256Hex(autoBody)
	changeSum := sha256Hex(changeBody)
	sums := []byte(fmt.Sprintf("%s  %s\n%s  %s\n", autoSum, AutoUpdateScriptName, changeSum, ChangeoverScriptName))
	sig := ed25519.Sign(key.priv, CanonicalMessage("2.5.7", sums))

	srv := startScriptReleaseServer(t, "2.5.7", map[string][]byte{
		AutoUpdateScriptName: autoBody,
		ChangeoverScriptName: changeBody,
		"SHA256SUMS":         sums,
		"SHA256SUMS.sig":     sig,
	})
	opts := Options{
		PublicKeys:     []string{key.pubHex},
		ReleaseBaseURL: srv.URL,
		AllowLoopback:  true,
	}

	got, sum, err := FetchScript(t.Context(), opts, "2.5.7", AutoUpdateScriptName)
	if err != nil {
		t.Fatalf("FetchScript autoupdate.sh: %v", err)
	}
	if !bytes.Equal(got, autoBody) || sum != autoSum {
		t.Fatalf("unexpected script result: sum=%s len=%d", sum, len(got))
	}
	gotSum, err := FetchScriptSum(t.Context(), opts, "2.5.7", ChangeoverScriptName)
	if err != nil || gotSum != changeSum {
		t.Fatalf("FetchScriptSum changeover.sh = (%q, %v), want %q", gotSum, err, changeSum)
	}

	// Only autoupdate.sh and changeover.sh are permitted.
	for _, badName := range []string{"", "compose.yaml", "images.json", "../autoupdate.sh", " autoupdate.sh"} {
		if _, _, err := FetchScript(t.Context(), opts, "2.5.7", badName); err == nil {
			t.Errorf("FetchScript(%q) succeeded, want error", badName)
		}
		if _, err := FetchScriptSum(t.Context(), opts, "2.5.7", badName); err == nil {
			t.Errorf("FetchScriptSum(%q) succeeded, want error", badName)
		}
	}

	// Bad signature (wrong key) and signature for another version fail with ErrBadSignature.
	wrongKeyOpts := opts
	wrongKeyOpts.PublicKeys = []string{other.pubHex}
	if _, _, err := FetchScript(t.Context(), wrongKeyOpts, "2.5.7", AutoUpdateScriptName); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("wrong key FetchScript err = %v, want ErrBadSignature", err)
	}
	if _, err := FetchScriptSum(t.Context(), wrongKeyOpts, "2.5.7", AutoUpdateScriptName); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("wrong key FetchScriptSum err = %v, want ErrBadSignature", err)
	}
	wrongVerSrv := startScriptReleaseServer(t, "2.5.7", map[string][]byte{
		AutoUpdateScriptName: autoBody,
		"SHA256SUMS":         sums,
		"SHA256SUMS.sig":     ed25519.Sign(key.priv, CanonicalMessage("2.5.6", sums)),
	})
	wrongVerOpts := opts
	wrongVerOpts.ReleaseBaseURL = wrongVerSrv.URL
	if _, _, err := FetchScript(t.Context(), wrongVerOpts, "2.5.7", AutoUpdateScriptName); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("wrong version signature err = %v, want ErrBadSignature", err)
	}

	// Tampered script bytes fail checksum check with ErrBadSignature.
	tamperedSrv := startScriptReleaseServer(t, "2.5.7", map[string][]byte{
		AutoUpdateScriptName: append(bytes.Clone(autoBody), '#'),
		"SHA256SUMS":         sums,
		"SHA256SUMS.sig":     sig,
	})
	tamperedOpts := opts
	tamperedOpts.ReleaseBaseURL = tamperedSrv.URL
	if _, _, err := FetchScript(t.Context(), tamperedOpts, "2.5.7", AutoUpdateScriptName); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("tampered script err = %v, want ErrBadSignature", err)
	}

	// Release before 2.5.7 without scripts returns ErrScriptMissing.
	oldSums := []byte(fmt.Sprintf("%s  kura_2.5.6_linux_amd64.tar.gz\n", sha256Hex([]byte("archive"))))
	oldSig := ed25519.Sign(key.priv, CanonicalMessage("2.5.6", oldSums))
	oldSrv := startScriptReleaseServer(t, "2.5.6", map[string][]byte{
		"SHA256SUMS":     oldSums,
		"SHA256SUMS.sig": oldSig,
	})
	oldOpts := opts
	oldOpts.ReleaseBaseURL = oldSrv.URL
	if _, _, err := FetchScript(t.Context(), oldOpts, "2.5.6", AutoUpdateScriptName); !errors.Is(err, ErrScriptMissing) {
		t.Fatalf("missing script err = %v, want ErrScriptMissing", err)
	}
	if _, err := FetchScriptSum(t.Context(), oldOpts, "2.5.6", AutoUpdateScriptName); !errors.Is(err, ErrScriptMissing) {
		t.Fatalf("missing script sum err = %v, want ErrScriptMissing", err)
	}

	// Missing SHA256SUMS.sig fails with ErrBadSignature, not ErrScriptMissing.
	noSigSrv := startScriptReleaseServer(t, "2.5.7", map[string][]byte{
		AutoUpdateScriptName: autoBody,
		"SHA256SUMS":         sums,
	})
	noSigOpts := opts
	noSigOpts.ReleaseBaseURL = noSigSrv.URL
	if _, _, err := FetchScript(t.Context(), noSigOpts, "2.5.7", AutoUpdateScriptName); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("missing sig err = %v, want ErrBadSignature", err)
	}

	// Script asset served with a validly signed SHA256SUMS that omits it returns ErrScriptMissing.
	unlistedSrv := startScriptReleaseServer(t, "2.5.6", map[string][]byte{
		AutoUpdateScriptName: autoBody,
		"SHA256SUMS":         oldSums,
		"SHA256SUMS.sig":     oldSig,
	})
	unlistedOpts := opts
	unlistedOpts.ReleaseBaseURL = unlistedSrv.URL
	if _, _, err := FetchScript(t.Context(), unlistedOpts, "2.5.6", AutoUpdateScriptName); !errors.Is(err, ErrScriptMissing) {
		t.Fatalf("unlisted script asset err = %v, want ErrScriptMissing", err)
	}

	// Empty script is rejected even with matching signed checksum.
	emptySums := []byte(fmt.Sprintf("%s  %s\n", sha256Hex(nil), AutoUpdateScriptName))
	emptySig := ed25519.Sign(key.priv, CanonicalMessage("2.5.7", emptySums))
	emptySrv := startScriptReleaseServer(t, "2.5.7", map[string][]byte{
		AutoUpdateScriptName: {},
		"SHA256SUMS":         emptySums,
		"SHA256SUMS.sig":     emptySig,
	})
	emptyOpts := opts
	emptyOpts.ReleaseBaseURL = emptySrv.URL
	if _, _, err := FetchScript(t.Context(), emptyOpts, "2.5.7", AutoUpdateScriptName); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("empty script err = %v, want ErrBadSignature", err)
	}

	// Oversized script is rejected.
	bigBody := bytes.Repeat([]byte("#"), maxScriptBytes+1)
	bigSums := []byte(fmt.Sprintf("%s  %s\n", sha256Hex(bigBody), AutoUpdateScriptName))
	bigSig := ed25519.Sign(key.priv, CanonicalMessage("2.5.7", bigSums))
	bigSrv := startScriptReleaseServer(t, "2.5.7", map[string][]byte{
		AutoUpdateScriptName: bigBody,
		"SHA256SUMS":         bigSums,
		"SHA256SUMS.sig":     bigSig,
	})
	bigOpts := opts
	bigOpts.ReleaseBaseURL = bigSrv.URL
	if _, _, err := FetchScript(t.Context(), bigOpts, "2.5.7", AutoUpdateScriptName); err == nil {
		t.Fatal("oversized script succeeded, want error")
	}
}
