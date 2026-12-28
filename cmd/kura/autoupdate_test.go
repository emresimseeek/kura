package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/update"
)

func TestAutoUpdateScriptCommand(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	scriptBody := []byte("#!/bin/sh\necho ok\n")
	digest := sha256.Sum256(scriptBody)
	sumHex := hex.EncodeToString(digest[:])
	sums := []byte(fmt.Sprintf("%s  %s\n", sumHex, update.AutoUpdateScriptName))
	sig := ed25519.Sign(priv, update.CanonicalMessage("2.5.7", sums))

	files := map[string][]byte{
		update.AutoUpdateScriptName: scriptBody,
		"SHA256SUMS":                sums,
		"SHA256SUMS.sig":            sig,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/v2.5.7/")
		body, ok := files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	opts := update.Options{
		PublicKeys:     []string{hex.EncodeToString(pub)},
		ReleaseBaseURL: srv.URL,
		AllowLoopback:  true,
	}

	var out bytes.Buffer
	if err := autoUpdateScript(t.Context(), []string{"--version", "2.5.7", "--name", "autoupdate.sh"}, &out, opts); err != nil {
		t.Fatalf("autoUpdateScript failed: %v", err)
	}
	if !bytes.Equal(out.Bytes(), scriptBody) {
		t.Fatalf("stdout = %q, want %q", out.String(), string(scriptBody))
	}

	out.Reset()
	if err := autoUpdateScript(t.Context(), []string{"--version", "2.5.7", "--name", "autoupdate.sh", "--sum"}, &out, opts); err != nil {
		t.Fatalf("autoUpdateScript --sum failed: %v", err)
	}
	if out.String() != sumHex+"\n" {
		t.Fatalf("stdout = %q, want %q", out.String(), sumHex+"\n")
	}

	// Invalid calls and failed verification write nothing to stdout.
	for _, args := range [][]string{
		{},
		{"--version", "2.5.7"},
		{"--name", "autoupdate.sh"},
		{"--version", "2.5.7", "--name", "compose.yaml"},
		{"--version", "2.5.7", "--name", "autoupdate.sh", "extra"},
		{"--unknown"},
	} {
		out.Reset()
		if err := autoUpdateScript(t.Context(), args, &out, opts); err == nil {
			t.Errorf("args %v succeeded, want error", args)
		}
		if out.Len() != 0 {
			t.Errorf("args %v wrote %q to stdout on error", args, out.String())
		}
	}

	files[update.AutoUpdateScriptName] = []byte("#!/bin/sh\necho tampered\n")
	out.Reset()
	if err := autoUpdateScript(t.Context(), []string{"--version", "2.5.7", "--name", "autoupdate.sh"}, &out, opts); err == nil {
		t.Fatal("tampered script succeeded, want error")
	}
	if out.Len() != 0 {
		t.Fatalf("tampered script wrote %q to stdout", out.String())
	}
}
