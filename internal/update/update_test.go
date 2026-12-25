package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type testKey struct {
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
	pubHex string
}

func newTestKey(t *testing.T) testKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return testKey{pub: pub, priv: priv, pubHex: hex.EncodeToString(pub)}
}

func makeTarGz(t *testing.T, entries []struct {
	name     string
	body     []byte
	typeflag byte
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     0o755,
			Size:     int64(len(e.body)),
			Typeflag: tf,
		}
		if tf == tar.TypeSymlink {
			hdr.Size = 0
			hdr.Linkname = "/etc/passwd"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header %s: %v", e.name, err)
		}
		if tf == tar.TypeReg && len(e.body) > 0 {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatalf("tar write %s: %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, entries []struct {
	name string
	body []byte
	mode os.FileMode
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		mode := e.mode
		if mode == 0 {
			mode = 0o755
		}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip create %s: %v", e.name, err)
		}
		if _, err := w.Write(e.body); err != nil {
			t.Fatalf("zip write %s: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

type fakeRelease struct {
	version       string
	archiveBytes  []byte
	sums          []byte
	sig           []byte
	interruptBody bool
	archiveHits   atomic.Int32
	blockArchive  chan struct{}
	archiveStart  chan struct{}
}

func newFakeRelease(t *testing.T, key testKey, version string, binBody []byte) *fakeRelease {
	t.Helper()
	archiveName, binName, isZip, err := ArchiveName(version, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Fatalf("archive name: %v", err)
	}
	var archive []byte
	if isZip {
		archive = makeZip(t, []struct {
			name string
			body []byte
			mode os.FileMode
		}{{name: binName, body: binBody}, {name: "README.md", body: []byte("extra")}})
	} else {
		archive = makeTarGz(t, []struct {
			name     string
			body     []byte
			typeflag byte
		}{{name: binName, body: binBody}, {name: "README.md", body: []byte("extra")}})
	}
	sums := fmt.Appendf(nil, "%s  %s\n", sha256Hex(archive), archiveName)
	sig := ed25519.Sign(key.priv, CanonicalMessage(version, sums))
	return &fakeRelease{
		version:      version,
		archiveBytes: archive,
		sums:         sums,
		sig:          sig,
	}
}

func startReleaseServer(t *testing.T, rel *fakeRelease, serverVer string) *httptest.Server {
	t.Helper()
	archiveName, _, _, err := ArchiveName(rel.version, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Fatalf("archive name: %v", err)
	}
	base := "/v" + rel.version
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/instance", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"version": serverVer})
	})
	mux.HandleFunc(base+"/SHA256SUMS", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(rel.sums)
	})
	mux.HandleFunc(base+"/SHA256SUMS.sig", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(rel.sig)
	})
	mux.HandleFunc(base+"/"+archiveName, func(w http.ResponseWriter, _ *http.Request) {
		rel.archiveHits.Add(1)
		if rel.archiveStart != nil {
			select {
			case rel.archiveStart <- struct{}{}:
			default:
			}
		}
		if rel.blockArchive != nil {
			<-rel.blockArchive
		}
		if rel.interruptBody {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(rel.archiveBytes)+100))
			_, _ = w.Write(rel.archiveBytes[:len(rel.archiveBytes)/2])
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
			return
		}
		_, _ = w.Write(rel.archiveBytes)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func writeFakeBinary(t *testing.T, dir, name, version string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("binary-"+version), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	return p
}

func fakeProbe(_ context.Context, path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	ver, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "binary-")
	if !ok {
		return "", fmt.Errorf("unexpected fake binary %q", string(raw))
	}
	return ver, nil
}

func TestEmptyCompiledPublicKeysRefusesUpdate(t *testing.T) {
	if _, err := ParsePublicKeys(ReleasePublicKeys); err != nil {
		t.Fatalf("compiled public keys: %v", err)
	}
	if _, err := ParsePublicKeys([]string{}); !errors.Is(err, ErrNoPublicKeys) {
		t.Fatalf("ParsePublicKeys(empty) = %v, want ErrNoPublicKeys", err)
	}
	key := newTestKey(t)
	rel := newFakeRelease(t, key, "2.1.0", []byte("binary-2.1.0"))
	srv := startReleaseServer(t, rel, "2.1.0")
	dir := t.TempDir()
	stateDir := t.TempDir()
	exe := writeFakeBinary(t, dir, "kura", "2.0.0")

	_, err := Apply(t.Context(), Options{
		RunningVersion: "2.0.0",
		ServerURL:      srv.URL,
		StateDir:       stateDir,
		ExePath:        exe,
		PublicKeys:     []string{},
		ReleaseBaseURL: srv.URL,
		AllowLoopback:  true,
		InContainer:    func() bool { return false },
		ProbeVersion:   fakeProbe,
	})
	if !errors.Is(err, ErrNoPublicKeys) {
		t.Fatalf("Apply with an empty key list = %v, want ErrNoPublicKeys", err)
	}
	if rel.archiveHits.Load() != 0 {
		t.Fatal("archive must not be downloaded when public key list is empty")
	}
}

func TestUpdateHappyPathRotationAndConfirm(t *testing.T) {
	oldKey := newTestKey(t)
	newKey := newTestKey(t)
	rel := newFakeRelease(t, newKey, "2.1.0", []byte("binary-2.1.0"))
	srv := startReleaseServer(t, rel, "2.1.0")
	dir := t.TempDir()
	stateDir := t.TempDir()
	exe := writeFakeBinary(t, dir, "kura", "2.0.0")
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	res, err := Apply(t.Context(), Options{
		RunningVersion: "2.0.0",
		ServerURL:      srv.URL,
		StateDir:       stateDir,
		ExePath:        exe,
		PublicKeys:     []string{oldKey.pubHex, newKey.pubHex},
		ReleaseBaseURL: srv.URL,
		AllowLoopback:  true,
		Now:            func() time.Time { return now },
		InContainer:    func() bool { return false },
		ProbeVersion:   fakeProbe,
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if res.Action != "updated" || res.To != "2.1.0" {
		t.Fatalf("unexpected result: %+v", res)
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "binary-2.1.0" {
		t.Fatalf("new binary = %q, want binary-2.1.0", string(got))
	}
	oldBytes, err := os.ReadFile(exe + ".old")
	if err != nil || string(oldBytes) != "binary-2.0.0" {
		t.Fatalf("old backup = %q (err=%v), want binary-2.0.0", string(oldBytes), err)
	}
	if next, due := PendingRestart(stateDir, "2.0.0"); !due || next != "2.1.0" {
		t.Fatalf("PendingRestart = (%q, %v), want (2.1.0, true)", next, due)
	}

	ConfirmRunning(exe, "2.1.0", stateDir)
	if _, err := os.Stat(exe + ".old"); err != nil {
		t.Fatalf("kura.old must stay for --undo after the new version ran, err=%v", err)
	}
	if next, due := PendingRestart(stateDir, "2.0.0"); !due || next != "2.1.0" {
		t.Fatalf("a runner on the old version must still see the update, got (%q, %v)", next, due)
	}
	if _, due := PendingRestart(stateDir, "2.1.0"); due {
		t.Fatal("PendingRestart should be false after confirming new version")
	}

	// Third key must be rejected.
	third := newTestKey(t)
	if _, err := ParsePublicKeys([]string{oldKey.pubHex, newKey.pubHex, third.pubHex}); err == nil {
		t.Fatal("expected error for more than 2 public keys")
	}
}

func TestUpdateRejectsBadSignatureReplayChecksumAndInterrupt(t *testing.T) {
	key := newTestKey(t)
	otherKey := newTestKey(t)

	t.Run("bad signature", func(t *testing.T) {
		rel := newFakeRelease(t, otherKey, "2.1.0", []byte("binary-2.1.0"))
		srv := startReleaseServer(t, rel, "2.1.0")
		dir, stateDir := t.TempDir(), t.TempDir()
		exe := writeFakeBinary(t, dir, "kura", "2.0.0")
		_, err := Apply(t.Context(), Options{
			RunningVersion: "2.0.0", ServerURL: srv.URL, StateDir: stateDir, ExePath: exe,
			PublicKeys: []string{key.pubHex}, ReleaseBaseURL: srv.URL, AllowLoopback: true,
			InContainer: func() bool { return false }, ProbeVersion: fakeProbe,
		})
		if err == nil {
			t.Fatal("expected error for bad signature")
		}
		if rel.archiveHits.Load() != 0 {
			t.Fatal("archive must not be downloaded after signature failure")
		}
		if got, _ := os.ReadFile(exe); string(got) != "binary-2.0.0" {
			t.Fatalf("binary modified on bad signature: %q", string(got))
		}
	})

	t.Run("signature of another version", func(t *testing.T) {
		rel := newFakeRelease(t, key, "2.1.0", []byte("binary-2.1.0"))
		rel.sig = ed25519.Sign(key.priv, CanonicalMessage("2.0.9", rel.sums))
		srv := startReleaseServer(t, rel, "2.1.0")
		dir, stateDir := t.TempDir(), t.TempDir()
		exe := writeFakeBinary(t, dir, "kura", "2.0.0")
		_, err := Apply(t.Context(), Options{
			RunningVersion: "2.0.0", ServerURL: srv.URL, StateDir: stateDir, ExePath: exe,
			PublicKeys: []string{key.pubHex}, ReleaseBaseURL: srv.URL, AllowLoopback: true,
			InContainer: func() bool { return false }, ProbeVersion: fakeProbe,
		})
		if err == nil {
			t.Fatal("expected error for replayed signature of another version")
		}
		if rel.archiveHits.Load() != 0 {
			t.Fatal("archive must not be downloaded after version signature mismatch")
		}
	})

	t.Run("bad checksum", func(t *testing.T) {
		rel := newFakeRelease(t, key, "2.1.0", []byte("binary-2.1.0"))
		rel.archiveBytes = append(bytes.Clone(rel.archiveBytes), '!')
		srv := startReleaseServer(t, rel, "2.1.0")
		dir, stateDir := t.TempDir(), t.TempDir()
		exe := writeFakeBinary(t, dir, "kura", "2.0.0")
		_, err := Apply(t.Context(), Options{
			RunningVersion: "2.0.0", ServerURL: srv.URL, StateDir: stateDir, ExePath: exe,
			PublicKeys: []string{key.pubHex}, ReleaseBaseURL: srv.URL, AllowLoopback: true,
			InContainer: func() bool { return false }, ProbeVersion: fakeProbe,
		})
		if err == nil || !strings.Contains(err.Error(), "checksum") {
			t.Fatalf("expected checksum mismatch error, got %v", err)
		}
		if got, _ := os.ReadFile(exe); string(got) != "binary-2.0.0" {
			t.Fatalf("binary modified on bad checksum: %q", string(got))
		}
	})

	t.Run("interrupted download", func(t *testing.T) {
		rel := newFakeRelease(t, key, "2.1.0", []byte("binary-2.1.0"))
		rel.interruptBody = true
		srv := startReleaseServer(t, rel, "2.1.0")
		dir, stateDir := t.TempDir(), t.TempDir()
		exe := writeFakeBinary(t, dir, "kura", "2.0.0")
		_, err := Apply(t.Context(), Options{
			RunningVersion: "2.0.0", ServerURL: srv.URL, StateDir: stateDir, ExePath: exe,
			PublicKeys: []string{key.pubHex}, ReleaseBaseURL: srv.URL, AllowLoopback: true,
			InContainer: func() bool { return false }, ProbeVersion: fakeProbe,
		})
		if err == nil {
			t.Fatal("expected error for interrupted download")
		}
		if got, _ := os.ReadFile(exe); string(got) != "binary-2.0.0" {
			t.Fatalf("binary modified on interrupted download: %q", string(got))
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 1 {
			t.Fatalf("expected no leftover temp files, found %d entries", len(entries))
		}
	})
}

func TestUpdateConcurrencyAndAutoLock(t *testing.T) {
	key := newTestKey(t)
	rel := newFakeRelease(t, key, "2.1.0", []byte("binary-2.1.0"))
	rel.archiveStart = make(chan struct{}, 1)
	rel.blockArchive = make(chan struct{})
	srv := startReleaseServer(t, rel, "2.1.0")
	dir, stateDir := t.TempDir(), t.TempDir()
	exe := writeFakeBinary(t, dir, "kura", "2.0.0")

	opts := Options{
		RunningVersion: "2.0.0", ServerURL: srv.URL, StateDir: stateDir, ExePath: exe,
		PublicKeys: []string{key.pubHex}, ReleaseBaseURL: srv.URL, AllowLoopback: true,
		InContainer: func() bool { return false }, ProbeVersion: fakeProbe,
	}
	done := make(chan error, 1)
	go func() {
		_, err := Apply(t.Context(), opts)
		done <- err
	}()
	<-rel.archiveStart

	_, err := Apply(t.Context(), opts)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("second concurrent Apply = %v, want ErrBusy", err)
	}
	close(rel.blockArchive)
	if err := <-done; err != nil {
		t.Fatalf("first Apply failed: %v", err)
	}

	// Parallel AutoCheck calls within 24h spawn at most once.
	autoState := t.TempDir()
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	var spawns atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			MaybeSpawnAutoUpdate(AutoCheckOptions{
				RunningVersion: "2.0.0",
				ServerURL:      srv.URL,
				StateDir:       autoState,
				ExePath:        exe,
				Now:            func() time.Time { return now },
				InContainer:    func() bool { return false },
				Spawn: func(string, []string, []string) error {
					spawns.Add(1)
					return nil
				},
			})
		})
	}
	wg.Wait()
	if spawns.Load() != 1 {
		t.Fatalf("spawns = %d, want 1", spawns.Load())
	}

	// After 23h59m still skipped; after 24h spawns again.
	if MaybeSpawnAutoUpdate(AutoCheckOptions{
		RunningVersion: "2.0.0", ServerURL: srv.URL, StateDir: autoState, ExePath: exe,
		Now:         func() time.Time { return now.Add(23*time.Hour + 59*time.Minute) },
		InContainer: func() bool { return false },
		Spawn:       func(string, []string, []string) error { spawns.Add(1); return nil },
	}) {
		t.Fatal("should not spawn before 24 hours")
	}
	if !MaybeSpawnAutoUpdate(AutoCheckOptions{
		RunningVersion: "2.0.0", ServerURL: srv.URL, StateDir: autoState, ExePath: exe,
		Now:         func() time.Time { return now.Add(24 * time.Hour) },
		InContainer: func() bool { return false },
		Spawn:       func(string, []string, []string) error { spawns.Add(1); return nil },
	}) {
		t.Fatal("expected spawn after 24 hours")
	}
}

func TestUpdateUndoPinsVersionAndSkipsDowngrade(t *testing.T) {
	key := newTestKey(t)
	rel210 := newFakeRelease(t, key, "2.1.0", []byte("binary-2.1.0"))
	srv := startReleaseServer(t, rel210, "2.1.0")
	dir, stateDir := t.TempDir(), t.TempDir()
	exe := writeFakeBinary(t, dir, "kura", "2.0.0")

	if _, err := Apply(t.Context(), Options{
		RunningVersion: "2.0.0", ServerURL: srv.URL, StateDir: stateDir, ExePath: exe,
		PublicKeys: []string{key.pubHex}, ReleaseBaseURL: srv.URL, AllowLoopback: true,
		InContainer: func() bool { return false }, ProbeVersion: fakeProbe,
	}); err != nil {
		t.Fatalf("update 2.0.0 -> 2.1.0 failed: %v", err)
	}

	undoRes, err := Undo(t.Context(), Options{
		RunningVersion: "2.1.0", StateDir: stateDir, ExePath: exe, ProbeVersion: fakeProbe,
	})
	if err != nil {
		t.Fatalf("Undo failed: %v", err)
	}
	if undoRes.Action != "undone" || undoRes.To != "2.0.0" {
		t.Fatalf("unexpected undo result: %+v", undoRes)
	}
	if got, _ := os.ReadFile(exe); string(got) != "binary-2.0.0" {
		t.Fatalf("binary after undo = %q, want binary-2.0.0", string(got))
	}

	// Auto-update must skip 2.1.0 until a higher version appears.
	skipRes, err := Apply(t.Context(), Options{
		RunningVersion: "2.0.0", ServerURL: srv.URL, StateDir: stateDir, ExePath: exe,
		Auto: true, PublicKeys: []string{key.pubHex}, ReleaseBaseURL: srv.URL, AllowLoopback: true,
		InContainer: func() bool { return false }, ProbeVersion: fakeProbe,
	})
	if err != nil || skipRes.Action != "skipped" {
		t.Fatalf("expected 2.1.0 to be skipped after undo, got res=%+v err=%v", skipRes, err)
	}

	// Next release 2.1.1 clears the pin and updates automatically.
	rel211 := newFakeRelease(t, key, "2.1.1", []byte("binary-2.1.1"))
	srv211 := startReleaseServer(t, rel211, "2.1.1")
	res211, err := Apply(t.Context(), Options{
		RunningVersion: "2.0.0", ServerURL: srv211.URL, StateDir: stateDir, ExePath: exe,
		Auto: true, PublicKeys: []string{key.pubHex}, ReleaseBaseURL: srv211.URL, AllowLoopback: true,
		InContainer: func() bool { return false }, ProbeVersion: fakeProbe,
	})
	if err != nil || res211.Action != "updated" || res211.To != "2.1.1" {
		t.Fatalf("expected auto-update to 2.1.1, got res=%+v err=%v", res211, err)
	}

	// Downgrade from 2.1.1 to 2.1.0 is refused.
	downRes, err := SelectTarget(TargetInput{Running: "2.1.1", ServerVersion: "2.1.0", Auto: true})
	if err != nil || !downRes.Skip {
		t.Fatalf("expected downgrade skip, got res=%+v err=%v", downRes, err)
	}
}

func TestUpdateGuardsAndSelectTarget(t *testing.T) {
	// No write rights.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		roDir := t.TempDir()
		exe := writeFakeBinary(t, roDir, "kura", "2.0.0")
		if err := os.Chmod(roDir, 0o555); err != nil {
			t.Fatalf("chmod: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(roDir, 0o755) })
		if err := CheckWritable(exe); err == nil {
			t.Fatal("expected error for unwritable directory")
		}
	}

	// Container, dev build, env off, auto off.
	t.Setenv("KURA_AUTO_UPDATE", "off")
	if !AutoDisabledEnv() {
		t.Fatal("expected AutoDisabledEnv true")
	}
	t.Setenv("KURA_AUTO_UPDATE", "")
	if MaybeSpawnAutoUpdate(AutoCheckOptions{RunningVersion: "dev", ServerURL: "https://kura.example.com", StateDir: t.TempDir(), ExePath: writeFakeBinary(t, t.TempDir(), "kura", "dev"), InContainer: func() bool { return false }}) {
		t.Fatal("dev build must not auto-update")
	}
	if MaybeSpawnAutoUpdate(AutoCheckOptions{RunningVersion: "2.0.0", ServerURL: "https://kura.example.com", StateDir: t.TempDir(), ExePath: writeFakeBinary(t, t.TempDir(), "kura", "2.0.0"), InContainer: func() bool { return true }}) {
		t.Fatal("container must not auto-update")
	}
	stateDir := t.TempDir()
	if err := SetAuto(stateDir, false); err != nil {
		t.Fatalf("SetAuto: %v", err)
	}
	if MaybeSpawnAutoUpdate(AutoCheckOptions{RunningVersion: "2.0.0", ServerURL: "https://kura.example.com", StateDir: stateDir, ExePath: writeFakeBinary(t, t.TempDir(), "kura", "2.0.0"), InContainer: func() bool { return false }}) {
		t.Fatal("auto=off must not auto-update")
	}

	// Package manager paths.
	for _, p := range []string{"/opt/homebrew/Cellar/kura/2.0.0/bin/kura", "/nix/store/abc-kura/bin/kura", "/usr/bin/kura"} {
		if _, ok := IsPackageManagerPath(p); !ok {
			t.Errorf("expected %s to be detected as package manager path", p)
		}
	}

	// Version rules: pre-release and major mismatch refused.
	if res, err := SelectTarget(TargetInput{Running: "2.0.0", ServerVersion: "2.1.0-rc.1", Auto: true}); err != nil || !res.Skip {
		t.Fatalf("expected pre-release server skip, got %+v %v", res, err)
	}
	if _, err := SelectTarget(TargetInput{Running: "2.0.0", ServerVersion: "2.1.0", RequestedVersion: "3.0.0"}); err == nil {
		t.Fatal("expected error for major mismatch against server")
	}
	if _, err := SelectTarget(TargetInput{Running: "2.0.0", RequestedVersion: "2.1.0-beta.1"}); err == nil {
		t.Fatal("expected error for requested pre-release")
	}
}

func TestExtractBinarySafety(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "out")

	// Path traversal rejected.
	badTar := makeTarGz(t, []struct {
		name     string
		body     []byte
		typeflag byte
	}{{name: "../kura", body: []byte("evil")}})
	p := filepath.Join(dir, "traversal.tar.gz")
	_ = os.WriteFile(p, badTar, 0o600)
	if err := ExtractBinary(p, false, "kura", dst, 1024); err == nil {
		t.Fatal("expected error for traversal entry")
	}

	// Symlink entry rejected.
	symTar := makeTarGz(t, []struct {
		name     string
		body     []byte
		typeflag byte
	}{{name: "kura", typeflag: tar.TypeSymlink}})
	p = filepath.Join(dir, "sym.tar.gz")
	_ = os.WriteFile(p, symTar, 0o600)
	if err := ExtractBinary(p, false, "kura", dst, 1024); err == nil {
		t.Fatal("expected error for symlink entry")
	}

	// Size cap rejected.
	bigTar := makeTarGz(t, []struct {
		name     string
		body     []byte
		typeflag byte
	}{{name: "kura", body: bytes.Repeat([]byte("a"), 200)}})
	p = filepath.Join(dir, "big.tar.gz")
	_ = os.WriteFile(p, bigTar, 0o600)
	if err := ExtractBinary(p, false, "kura", dst, 100); err == nil {
		t.Fatal("expected error for oversized binary")
	}

	// Zip extraction picks only the single expected file.
	goodZip := makeZip(t, []struct {
		name string
		body []byte
		mode os.FileMode
	}{{name: "kura.exe", body: []byte("binary-2.1.0")}, {name: "README.md", body: []byte("ignore")}})
	p = filepath.Join(dir, "good.zip")
	_ = os.WriteFile(p, goodZip, 0o600)
	if err := ExtractBinary(p, true, "kura.exe", dst, 1024); err != nil {
		t.Fatalf("ExtractBinary zip failed: %v", err)
	}
	got, _ := os.ReadFile(dst)
	if string(got) != "binary-2.1.0" {
		t.Fatalf("extracted zip binary = %q", string(got))
	}
}
