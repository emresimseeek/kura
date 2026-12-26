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

	// Verify the python3 fallback emits the same compact JSON when jq is absent from PATH.
	if _, err := exec.LookPath("python3"); err == nil {
		noJQDir := t.TempDir()
		for _, tool := range []string{"curl", "python3", "stat", "uname", "tr", "cat", "mkdir", "chmod", "mktemp", "rm", "mv", "git", "sh"} {
			if p, err := exec.LookPath(tool); err == nil {
				if err := os.Symlink(p, filepath.Join(noJQDir, tool)); err != nil {
					t.Fatal(err)
				}
			}
		}
		runNoJQ := func(event, sessionID string) string {
			t.Helper()
			c := exec.Command("sh", script, "check")
			c.Env = []string{"HOME=" + wakeDir, "KURA_WAKE_DIR=" + wakeDir, "PATH=" + noJQDir}
			input, _ := json.Marshal(map[string]any{
				"session_id":      sessionID,
				"cwd":             repoDir,
				"hook_event_name": event,
			})
			c.Stdin = bytes.NewReader(input)
			out, err := c.Output()
			if err != nil {
				t.Fatalf("no-jq check %s failed: %v", event, err)
			}
			return string(out)
		}
		stopOut := runNoJQ("Stop", "sess-check-py")
		if !strings.Contains(stopOut, `"decision":"block"`) || !strings.Contains(stopOut, "NOVA-12") {
			t.Fatalf("unexpected python3 fallback Stop output: %q", stopOut)
		}
		// As on Windows: python3 only points to the store, Python 3 is called python and ends lines with CR LF.
		python, _ := exec.LookPath("python3")
		if err := os.Remove(filepath.Join(noJQDir, "python3")); err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{
			"python3": "exit 49",
			"python":  python + ` "$@" > "$HOME/out" || exit $?; while IFS= read -r l; do printf '%s\r\n' "$l"; done < "$HOME/out"`,
		} {
			if err := os.WriteFile(filepath.Join(noJQDir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		promptOut := runNoJQ("UserPromptSubmit", "sess-check-py-prompt")
		if !strings.Contains(promptOut, `"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":`) || !strings.Contains(promptOut, "NOVA-12") {
			t.Fatalf("unexpected python3 fallback UserPromptSubmit output: %q", promptOut)
		}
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

func TestWakeHookSetupScript(t *testing.T) {
	hooksDir, err := filepath.Abs(filepath.Join("..", "..", "web", "public", "hooks"))
	if err != nil {
		t.Fatal(err)
	}
	setupPath := filepath.Join(hooksDir, "setup.sh")
	setupBytes, err := os.ReadFile(setupPath)
	if err != nil {
		t.Fatalf("setup script missing: %v", err)
	}
	lowerSetup := strings.ToLower(string(setupBytes))
	for _, banned := range []string{"cl" + "aude", "anth" + "ropic"} {
		if strings.Contains(lowerSetup, banned) {
			t.Fatalf("setup.sh must not contain %q", banned)
		}
	}

	srv := httptest.NewServer(http.StripPrefix("/hooks/", http.FileServer(http.Dir(hooksDir))))
	defer srv.Close()

	runSetup := func(home, origin, folder, target, mode, key string) (string, error) {
		c := exec.Command("sh", setupPath, origin, folder, target, mode)
		c.Env = append(os.Environ(), "HOME="+home)
		c.Stdin = strings.NewReader(key + "\n")
		out, err := c.CombinedOutput()
		return string(out), err
	}

	// As on Windows, where python3 only points to the store and Python 3 is called python.
	if python, err := exec.LookPath("python3"); err == nil {
		names := t.TempDir()
		for name, body := range map[string]string{"python3": "exit 49", "python": "exec " + python + ` "$@"`} {
			if err := os.WriteFile(filepath.Join(names, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", names+string(os.PathListSeparator)+os.Getenv("PATH"))
	}

	home := t.TempDir()
	settingsDir := filepath.Join(home, "cfg")
	if err := os.MkdirAll(settingsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(settingsDir, "settings.json")
	initial := `{
  "theme": "dark",
  "hooks": {
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "echo keep-me"
          }
        ]
      }
    ],
    "OtherEvent": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "echo other"
          }
        ]
      }
    ]
  }
}
`
	if err := os.WriteFile(settingsPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Wait mode writes key/url with mode 0600, fetches wake.sh, preserves existing entries.
	const secretKey = "kura_wk_setup_secret_1"
	out, err := runSetup(home, srv.URL, "demo-wait", settingsPath, "wait", secretKey)
	if err != nil {
		t.Fatalf("wait setup failed: %v\n%s", err, out)
	}
	if strings.Contains(out, secretKey) {
		t.Fatalf("setup output leaked wake key: %q", out)
	}

	for _, rel := range []string{"wake-key", "wake-url"} {
		p := filepath.Join(home, ".config", "kura", "demo-wait", rel)
		st, err := os.Stat(p)
		if err != nil {
			t.Fatalf("missing %s: %v", rel, err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 0600", rel, st.Mode().Perm())
		}
	}
	if st, err := os.Stat(filepath.Join(home, ".config", "kura", "wake.sh")); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("wake.sh missing or wrong mode: err=%v st=%v", err, st)
	}

	parseHooks := func(path string) map[string]any {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	countWakeEntries := func(hooks map[string]any, event string) int {
		list, _ := hooks[event].([]any)
		n := 0
		for _, g := range list {
			gm, _ := g.(map[string]any)
			items, _ := gm["hooks"].([]any)
			for _, it := range items {
				im, _ := it.(map[string]any)
				if strings.Contains(strVal(im["command"]), "wake.sh") {
					n++
				}
			}
		}
		return n
	}

	doc := parseHooks(settingsPath)
	if doc["theme"] != "dark" {
		t.Fatalf("existing theme setting lost: %v", doc)
	}
	hooks := doc["hooks"].(map[string]any)
	if countWakeEntries(hooks, "SessionStart") != 1 || countWakeEntries(hooks, "Stop") != 1 {
		t.Fatalf("expected 1 wake entry on SessionStart and Stop: %v", hooks)
	}
	ssList := hooks["SessionStart"].([]any)
	if len(ssList) != 2 {
		t.Fatalf("expected kept entry + wake entry on SessionStart, got %d", len(ssList))
	}
	if len(hooks["OtherEvent"].([]any)) != 1 {
		t.Fatalf("OtherEvent was lost: %v", hooks)
	}
	wakeGroup := ssList[1].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if wakeGroup["asyncRewake"] != true || wakeGroup["timeout"] != float64(3600) {
		t.Fatalf("unexpected wait hook entry: %v", wakeGroup)
	}

	// 2. Running setup a second time replaces the old wake.sh entry instead of duplicating it.
	if out, err := runSetup(home, srv.URL, "demo-wait", settingsPath, "wait", "kura_wk_setup_secret_2"); err != nil {
		t.Fatalf("second wait setup failed: %v\n%s", err, out)
	}
	doc = parseHooks(settingsPath)
	hooks = doc["hooks"].(map[string]any)
	if countWakeEntries(hooks, "SessionStart") != 1 || countWakeEntries(hooks, "Stop") != 1 {
		t.Fatalf("duplicate wake entries after re-run: %v", hooks)
	}
	if len(hooks["SessionStart"].([]any)) != 2 {
		t.Fatalf("existing entry lost on re-run: %v", hooks["SessionStart"])
	}
	gotKey, err := os.ReadFile(filepath.Join(home, ".config", "kura", "demo-wait", "wake-key"))
	if err != nil || strings.TrimSpace(string(gotKey)) != "kura_wk_setup_secret_2" {
		t.Fatalf("updated key mismatch: %q err=%v", string(gotKey), err)
	}

	// 3. Symlink settings file updates the target without replacing the symlink.
	realPath := filepath.Join(settingsDir, "real-check.json")
	linkPath := filepath.Join(settingsDir, "link-check.json")
	if err := os.WriteFile(realPath, []byte(`{"keep":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realPath, linkPath); err != nil {
		t.Fatal(err)
	}
	if out, err := runSetup(home, srv.URL, "demo-check", linkPath, "check", "kura_wk_check_1"); err != nil {
		t.Fatalf("check setup on symlink failed: %v\n%s", err, out)
	}
	if lst, err := os.Lstat(linkPath); err != nil || lst.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink was replaced: err=%v mode=%v", err, lst)
	}
	checkDoc := parseHooks(realPath)
	if checkDoc["keep"] != true {
		t.Fatalf("target keep field lost: %v", checkDoc)
	}
	checkHooks := checkDoc["hooks"].(map[string]any)
	if countWakeEntries(checkHooks, "Stop") != 1 || countWakeEntries(checkHooks, "UserPromptSubmit") != 1 {
		t.Fatalf("expected 1 check entry on Stop and UserPromptSubmit: %v", checkHooks)
	}
	checkEntry := checkHooks["Stop"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if _, hasAsync := checkEntry["asyncRewake"]; hasAsync || checkEntry["timeout"] != float64(10) {
		t.Fatalf("unexpected check hook entry: %v", checkEntry)
	}

	// 4. Plugin mode downloads wake-plugin.mjs and stores mode 0600 key/url.
	pluginDir := filepath.Join(home, "plugins")
	if out, err := runSetup(home, srv.URL, "demo-plugin", pluginDir, "plugin", "kura_wk_plugin_1"); err != nil {
		t.Fatalf("plugin setup failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(pluginDir, "wake-plugin.mjs")); err != nil {
		t.Fatalf("plugin file missing: %v", err)
	}
	if st, err := os.Stat(filepath.Join(home, ".config", "kura", "demo-plugin", "wake-key")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("plugin wake-key missing or wrong mode: err=%v st=%v", err, st)
	}

	// 5. Broken JSON stays untouched with a clear error message.
	brokenPath := filepath.Join(settingsDir, "broken.json")
	brokenRaw := "{ not valid json"
	if err := os.WriteFile(brokenPath, []byte(brokenRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = runSetup(home, srv.URL, "demo-wait", brokenPath, "wait", "kura_wk_broken")
	if err == nil {
		t.Fatalf("expected failure on broken JSON, got success: %s", out)
	}
	if !strings.Contains(strings.ToLower(out), "not valid json") {
		t.Fatalf("expected clear JSON error message, got: %q", out)
	}
	afterBroken, err := os.ReadFile(brokenPath)
	if err != nil || string(afterBroken) != brokenRaw {
		t.Fatalf("broken JSON file was modified: %q err=%v", string(afterBroken), err)
	}

	// 6. Invalid arguments are refused.
	for name, args := range map[string][4]string{
		"bad origin": {"ftp://example.com", "demo-wait", settingsPath, "wait"},
		"bad folder": {srv.URL, "Bad_Name", settingsPath, "wait"},
		"bad mode":   {srv.URL, "demo-wait", settingsPath, "bogus"},
	} {
		if out, err := runSetup(home, args[0], args[1], args[2], args[3], "kura_wk_x"); err == nil {
			t.Errorf("%s: expected error, got ok: %s", name, out)
		}
	}
}

func strVal(v any) string {
	s, _ := v.(string)
	return s
}
