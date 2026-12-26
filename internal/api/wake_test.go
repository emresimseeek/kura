package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func TestWakeKeyRefusedOnEveryOtherRouteAndMCP(t *testing.T) {
	each(t, func(w *world) {
		ctx := w.t.Context()
		_, keyTok, err := w.s.CreateAPIKey(ctx, w.owner, service.APIKeyInput{
			Name:   "Parent",
			Scopes: []string{service.ScopeRead, service.ScopeWrite, service.ScopeDelete},
		})
		must(keyTok, err)(w.t)
		parent, err := w.s.KeyActor(ctx, keyTok, "api", "192.0.2.1")
		must(parent, err)(w.t)
		wk := must(w.s.CreateWakeKey(ctx, w.owner, parent.KeyID))(w.t)
		wakeHeader := map[string]string{"Authorization": "Bearer " + wk.Token}

		// Every registered OpenAPI route except POST /wake/poll must refuse the wake key.
		paths := w.API.OpenAPI().Paths
		if len(paths) == 0 {
			w.t.Fatal("expected registered OpenAPI routes")
		}
		replacer := strings.NewReplacer(
			"{id}", "missing-id",
			"{issue}", "missing-issue",
			"{slug}", "missing-slug",
			"{key}", "missing-key",
			"{token}", "missing-token",
			"{provider}", "google",
			"{name}", "missing-name",
		)
		checked := 0
		for routePath, item := range paths {
			if item == nil {
				continue
			}
			for _, op := range []struct {
				method string
				exists bool
			}{
				{http.MethodGet, item.Get != nil},
				{http.MethodPost, item.Post != nil},
				{http.MethodPut, item.Put != nil},
				{http.MethodPatch, item.Patch != nil},
				{http.MethodDelete, item.Delete != nil},
			} {
				if !op.exists {
					continue
				}
				if op.method == http.MethodPost && routePath == "/wake/poll" {
					continue
				}
				url := prefix + replacer.Replace(routePath)
				var payload []byte
				if op.method != http.MethodGet && op.method != http.MethodDelete {
					payload = []byte(`{}`)
				}
				status, body := w.call(endpoint{method: op.method, url: url, body: payload}, wakeHeader)
				if status != http.StatusUnauthorized {
					w.t.Errorf("wake key on %s %s returned %d (%s), want 401", op.method, routePath, status, body)
				}
				checked++
			}
		}
		if checked < 50 {
			w.t.Fatalf("too few routes checked: %d", checked)
		}

		// Extra non-OpenAPI API and MCP routes must also refuse the wake key.
		for _, extra := range []endpoint{
			{method: http.MethodPost, url: "/mcp", body: []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`)},
			{method: http.MethodGet, url: "/mcp"},
			{method: http.MethodGet, url: prefix + "/live"},
			{method: http.MethodGet, url: prefix + "/wake/poll"},
			{method: http.MethodPost, url: prefix + "/runner/poll", body: []byte(`{}`)},
			{method: http.MethodGet, url: prefix + "/oauth/request"},
		} {
			status, body := w.call(extra, wakeHeader)
			if status != http.StatusUnauthorized {
				w.t.Errorf("wake key on %s %s returned %d (%s), want 401", extra.method, extra.url, status, body)
			}
		}

		// Conversely, POST /wake/poll must refuse anonymous, browser session, regular API key, and invalid tokens.
		poll := endpoint{method: http.MethodPost, url: prefix + "/wake/poll", body: []byte(`{"session_id":"s1","wait_seconds":0}`)}
		for name, headers := range map[string]map[string]string{
			"none":    nil,
			"session": w.session("Olga"),
			"api-key": {"Authorization": "Bearer " + keyTok},
			"bad-key": {"Authorization": "Bearer kura_wk_invalid"},
		} {
			status, body := w.call(poll, headers)
			if status != http.StatusUnauthorized {
				w.t.Errorf("%s on POST /wake/poll returned %d (%s), want 401", name, status, body)
			}
		}

		// Valid wake key succeeds on POST /wake/poll and is not gzip-compressed.
		req := httptest.NewRequest(http.MethodPost, "http://kura.test"+prefix+"/wake/poll", bytes.NewReader(poll.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Encoding", "gzip")
		req.Header.Set("Authorization", "Bearer "+wk.Token)
		rec := httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			w.t.Fatalf("valid wake key returned %d: %s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Content-Encoding") == "gzip" {
			w.t.Fatalf("wake poll response must not be gzipped")
		}
	})
}

func TestWakeHookScriptProcessesAndSafety(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "web", "public", "hooks", "wake.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("hook script missing: %v", err)
	}

	var mu sync.Mutex
	var gotAuth []string
	var gotRepos []string
	reqCh := make(chan struct{}, 10)
	releaseCh := make(chan struct{})
	mode := "hold"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			SessionID   string `json:"session_id"`
			Repo        string `json:"repo"`
			WaitSeconds int    `json:"wait_seconds"`
		}
		_ = json.Unmarshal(body, &payload)
		mu.Lock()
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		gotRepos = append(gotRepos, payload.Repo)
		curMode := mode
		mu.Unlock()
		select {
		case reqCh <- struct{}{}:
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		switch curMode {
		case "hold":
			select {
			case <-r.Context().Done():
			case <-releaseCh:
				_, _ = w.Write([]byte(`{"items":[],"count":0,"questions":0,"plans":0}`))
			}
		case "wake":
			_, _ = w.Write([]byte(`{"items":[{"id":"q1","kind":"question","key":"NOVA-12"}],"count":1,"questions":1,"plans":0}`))
		case "401":
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer func() {
		close(releaseCh)
		srv.Close()
	}()

	wakeDir := t.TempDir()
	keyPath := filepath.Join(wakeDir, "wake-key")
	urlPath := filepath.Join(wakeDir, "wake-url")
	if err := os.WriteFile(keyPath, []byte("kura_wk_secret_value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(urlPath, []byte(srv.URL+"/api/v1/wake/poll\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Build a throwaway git repo whose origin URL includes credentials.
	repoDir := t.TempDir()
	cmd := exec.Command("git", "init", repoDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	cmd = exec.Command("git", "-C", repoDir, "remote", "add", "origin", "https://user:supersecret@github.com/nova-works/rocket.git")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v %s", err, out)
	}

	startHook := func(hookMode, event, sessionID string) (*exec.Cmd, *bytes.Buffer, *bytes.Buffer) {
		c := exec.Command("sh", script, hookMode)
		c.Env = append(os.Environ(), "KURA_WAKE_DIR="+wakeDir)
		input, _ := json.Marshal(map[string]any{
			"session_id":      sessionID,
			"cwd":             repoDir,
			"hook_event_name": event,
		})
		c.Stdin = bytes.NewReader(input)
		var stdout, stderr bytes.Buffer
		c.Stdout = &stdout
		c.Stderr = &stderr
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		return c, &stdout, &stderr
	}

	// 1. Replacement: starting a second waiter for the same session terminates the first.
	c1, _, _ := startHook("wait", "SessionStart", "sess-1")
	<-reqCh
	// Confirm key is not present in command line of the hook or its child.
	if psOut, err := exec.Command("ps", "-ax", "-o", "args=").Output(); err == nil {
		if strings.Contains(string(psOut), "kura_wk_secret_value") {
			_ = c1.Process.Signal(syscall.SIGTERM)
			t.Fatalf("wake key leaked into process arguments")
		}
	}
	c2, _, _ := startHook("wait", "Stop", "sess-1")
	<-reqCh
	if err := c1.Wait(); err != nil {
		t.Fatalf("replaced hook exited with error: %v", err)
	}
	// Terminate c2 and confirm no PID file or child curl stays behind.
	_ = c2.Process.Signal(syscall.SIGTERM)
	if err := c2.Wait(); err != nil {
		t.Fatalf("terminated hook exited with error: %v", err)
	}
	pidFiles, _ := filepath.Glob(filepath.Join(wakeDir, "wake-*.pid"))
	for _, pf := range pidFiles {
		raw, _ := os.ReadFile(pf)
		fields := strings.Fields(string(raw))
		for _, f := range fields {
			if pid, err := strconv.Atoi(f); err == nil && pid > 0 {
				if p, err := os.FindProcess(pid); err == nil && p.Signal(syscall.Signal(0)) == nil {
					t.Errorf("process %d from %s still alive after hook exit", pid, pf)
				}
			}
		}
	}

	// 2. Verify repo URL had credentials stripped and auth header was sent.
	mu.Lock()
	repos := append([]string(nil), gotRepos...)
	auths := append([]string(nil), gotAuth...)
	mu.Unlock()
	if len(repos) == 0 || strings.Contains(repos[0], "supersecret") || strings.Contains(repos[0], "user") {
		t.Fatalf("credentials were not stripped from repo: %v", repos)
	}
	if len(auths) == 0 || auths[0] != "Bearer kura_wk_secret_value" {
		t.Fatalf("unexpected auth headers: %v", auths)
	}

	// 3. Wake response exits 2 with stderr message in wait mode, JSON in check mode.
	mu.Lock()
	mode = "wake"
	mu.Unlock()
	cw, cwOut, cwErr := startHook("wait", "Stop", "sess-wake")
	err = cw.Wait()
	if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() != 2 {
		t.Fatalf("expected exit code 2 on wake, got %v (stderr=%q)", err, cwErr.String())
	}
	if cwOut.Len() != 0 || !strings.Contains(cwErr.String(), "NOVA-12") {
		t.Fatalf("unexpected wake wait output stdout=%q stderr=%q", cwOut.String(), cwErr.String())
	}

	cc, ccOut, ccErr := startHook("check", "Stop", "sess-check")
	if err := cc.Wait(); err != nil {
		t.Fatalf("check mode Stop failed: %v stderr=%q", err, ccErr.String())
	}
	if !strings.Contains(ccOut.String(), `"decision":"block"`) || !strings.Contains(ccOut.String(), "NOVA-12") {
		t.Fatalf("unexpected check Stop output: %q", ccOut.String())
	}

	// 4. Ended key (401) exits 0 silently without retrying.
	mu.Lock()
	mode = "401"
	gotAuth = nil
	mu.Unlock()
	c401, c401Out, c401Err := startHook("wait", "SessionStart", "sess-401")
	if err := c401.Wait(); err != nil {
		t.Fatalf("401 hook returned error: %v", err)
	}
	if c401Out.Len() != 0 || c401Err.Len() != 0 {
		t.Fatalf("401 hook was not silent: stdout=%q stderr=%q", c401Out.String(), c401Err.String())
	}
	mu.Lock()
	attempts := len(gotAuth)
	mu.Unlock()
	if attempts != 1 {
		t.Fatalf("401 hook retried (%d attempts)", attempts)
	}

	// 5. Loose key permissions (0644) exits 0 silently without calling the server.
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotAuth = nil
	mu.Unlock()
	cp, _, _ := startHook("wait", "SessionStart", "sess-perm")
	if err := cp.Wait(); err != nil {
		t.Fatalf("loose-perm hook returned error: %v", err)
	}
	mu.Lock()
	attempts = len(gotAuth)
	mu.Unlock()
	if attempts != 0 {
		t.Fatalf("loose-perm hook called server %d times", attempts)
	}
}
