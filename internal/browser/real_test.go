package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRealBrowserSmoke(t *testing.T) {
	bin := os.Getenv("KURA_BROWSER_BIN")
	if bin == "" {
		if p, err := exec.LookPath("chromium-headless-shell"); err == nil {
			bin = p
		}
	}
	if bin == "" {
		t.Skip("chromium-headless-shell not installed")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html>
<html>
<head><title>Smoke</title><style>
body { font-family: sans-serif; padding: 20px; background: #fff; color: #111; }
@media (prefers-color-scheme: dark) { body { background: #141414; color: #eee; } }
</style></head>
<body>
  <h1 id="hdr">Hello</h1>
  <input id="inp" type="text" />
  <button id="btn" onclick="document.getElementById('hdr').textContent = document.getElementById('inp').value || 'Clicked'">Go</button>
  <script>console.log("ready-log");</script>
</body></html>`)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	profile := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	sess, err := Launch(ctx, LaunchOptions{
		Binary:     bin,
		ProfileDir: profile,
		AppPort:    port,
		NoSandbox:  os.Getenv("KURA_BROWSER_NO_SANDBOX") != "false",
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	defer sess.Close()

	if _, err := sess.Open(ctx, "file:///etc/passwd", 800, 600, "light"); err == nil {
		t.Fatal("expected file: refused")
	}
	if _, err := sess.Open(ctx, "data:text/html,hi", 800, 600, "light"); err == nil {
		t.Fatal("expected data: refused")
	}
	if _, err := sess.Open(ctx, "chrome://version", 800, 600, "light"); err == nil {
		t.Fatal("expected chrome: refused")
	}

	info, err := sess.Open(ctx, srv.URL, 1280, 800, "dark")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if info.Title != "Smoke" {
		t.Fatalf("unexpected title: %q", info.Title)
	}

	_, done, err := sess.Act(ctx, []Step{
		{Action: "type", Selector: "#inp", Text: "Updated", Clear: true},
		{Action: "click", Selector: "#btn"},
		{Action: "wait", Text: "Updated", TimeoutMS: 5000},
	})
	if err != nil || done != 3 {
		t.Fatalf("Act: done=%d err=%v", done, err)
	}

	_, text, err := sess.Read(ctx, "text")
	if err != nil || !strings.Contains(text, "Updated") || !strings.Contains(text, "ready-log") || !strings.Contains(text, "BEGIN UNTRUSTED PAGE DATA") {
		t.Fatalf("Read text unexpected: err=%v text=%q", err, text)
	}
	_, tree, err := sess.Read(ctx, "tree")
	if err != nil || !strings.Contains(tree, "heading") {
		t.Fatalf("Read tree unexpected: err=%v tree=%q", err, tree)
	}

	shot, err := sess.Look(ctx, LookOptions{Format: "jpeg"})
	if err != nil {
		t.Fatalf("Look: %v", err)
	}
	if shot.MIME != "image/jpeg" || len(shot.Data) == 0 || len(shot.Data) > MaxScreenshotBytes || max(shot.Width, shot.Height) > MaxScreenshotEdge {
		t.Fatalf("unexpected shot: mime=%q bytes=%d w=%d h=%d", shot.MIME, len(shot.Data), shot.Width, shot.Height)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Fatalf("expected profile dir removed, stat err=%v", err)
	}
}

func TestRealBrowserKeyChords(t *testing.T) {
	bin := os.Getenv("KURA_BROWSER_BIN")
	if bin == "" {
		if p, err := exec.LookPath("chromium-headless-shell"); err == nil {
			bin = p
		}
	}
	if bin == "" {
		t.Skip("chromium-headless-shell not installed")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html>
<html>
<head><title>Keys</title></head>
<body>
  <textarea id="ta"></textarea>
  <pre id="events"></pre>
  <script>
    const ta = document.getElementById('ta');
    const log = [];
    ta.addEventListener('keydown', (e) => {
      log.push([e.key, e.shiftKey, e.ctrlKey, e.metaKey, e.altKey].join(':'));
      document.getElementById('events').textContent = log.join('|');
    });
  </script>
</body></html>`)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	sess, err := Launch(ctx, LaunchOptions{
		Binary:     bin,
		ProfileDir: t.TempDir(),
		AppPort:    port,
		NoSandbox:  os.Getenv("KURA_BROWSER_NO_SANDBOX") != "false",
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	defer sess.Close()

	if _, err := sess.Open(ctx, srv.URL, 800, 600, "light"); err != nil {
		t.Fatalf("Open: %v", err)
	}

	if _, done, err := sess.Act(ctx, []Step{
		{Action: "type", Selector: "#ta", Text: "First line"},
		{Action: "key", Key: "Shift+Enter"},
		{Action: "type", Text: "Second line"},
		{Action: "key", Key: "Enter"},
		{Action: "type", Text: "Third line"},
		{Action: "key", Key: "Control+Enter"},
		{Action: "key", Key: "Meta+Enter"},
		{Action: "key", Key: "Alt+Enter"},
		{Action: "key", Key: "+"},
		{Action: "key", Key: "Shift++"},
	}); err != nil || done != 10 {
		t.Fatalf("Act: done=%d err=%v", done, err)
	}

	val, err := sess.evalString(ctx, `document.getElementById('ta').value`)
	if err != nil {
		t.Fatalf("eval value: %v", err)
	}
	wantVal := "First line\nSecond line\nThird line++"
	if val != wantVal {
		t.Fatalf("textarea value = %q, want %q", val, wantVal)
	}

	events, err := sess.evalString(ctx, `document.getElementById('events').textContent`)
	if err != nil {
		t.Fatalf("eval events: %v", err)
	}
	wantEvents := strings.Join([]string{
		"Enter:true:false:false:false",
		"Enter:false:false:false:false",
		"Enter:false:true:false:false",
		"Enter:false:false:true:false",
		"Enter:false:false:false:true",
		"+:false:false:false:false",
		"+:true:false:false:false",
	}, "|")
	if events != wantEvents {
		t.Fatalf("keydown events = %q, want %q", events, wantEvents)
	}

	if _, _, err := sess.Act(ctx, []Step{
		{Action: "type", Text: "Replaced", Clear: true},
	}); err != nil {
		t.Fatalf("Act clear: %v", err)
	}
	cleared, err := sess.evalString(ctx, `document.getElementById('ta').value`)
	if err != nil {
		t.Fatalf("eval cleared value: %v", err)
	}
	if cleared != "Replaced" {
		t.Fatalf("textarea value after clear+type = %q, want %q", cleared, "Replaced")
	}

	if _, _, err := sess.Act(ctx, []Step{{Action: "key", Key: "Unknown+Enter"}}); err == nil {
		t.Fatal("expected error for unknown modifier")
	}
}
