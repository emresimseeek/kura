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

		// Every registered OpenAPI route except POST /wake/poll and POST /wake/wrote must refuse the wake key.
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
				if op.method == http.MethodPost && (routePath == "/wake/poll" || routePath == "/wake/wrote") {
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
			{method: http.MethodGet, url: prefix + "/wake/wrote"},
			{method: http.MethodPost, url: prefix + "/runner/poll", body: []byte(`{}`)},
			{method: http.MethodGet, url: prefix + "/oauth/request"},
		} {
			status, body := w.call(extra, wakeHeader)
			if status != http.StatusUnauthorized {
				w.t.Errorf("wake key on %s %s returned %d (%s), want 401", extra.method, extra.url, status, body)
			}
		}

		// Conversely, POST /wake/poll and POST /wake/wrote must refuse anonymous, browser session, regular API key, and invalid tokens.
		poll := endpoint{method: http.MethodPost, url: prefix + "/wake/poll", body: []byte(`{"session_id":"s1","wait_seconds":0}`)}
		wrote := endpoint{method: http.MethodPost, url: prefix + "/wake/wrote", body: []byte(`{"session_id":"s1","question_id":"missing"}`)}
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
			status, body = w.call(wrote, headers)
			if status != http.StatusUnauthorized {
				w.t.Errorf("%s on POST /wake/wrote returned %d (%s), want 401", name, status, body)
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
		c.Env = append(stripEnv(os.Environ(), "CLAUDE_PID", "CLAUDE_CODE_ENTRYPOINT"), "KURA_WAKE_DIR="+wakeDir)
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
	ownScript := filepath.Join(home, ".config", "kura", "wake.sh")
	ownDir := filepath.Join(home, ".config", "kura", "demo-wait")
	otherKuraDir := filepath.Join(home, ".config", "kura", "other-folder")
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
      },
      {
        "hooks": [
          {
            "type": "command",
            "command": "/opt/other/wake.sh run"
          }
        ]
      },
      {
        "hooks": [
          {
            "type": "command",
            "command": "KURA_WAKE_DIR=\"` + otherKuraDir + `\" \"` + ownScript + `\" wait"
          }
        ]
      },
      {
        "hooks": [
          {
            "type": "command",
            "command": "KURA_WAKE_DIR=\"` + ownDir + `\" \"` + ownScript + `\" wait"
          },
          {
            "type": "command",
            "command": "echo shared-group-keep"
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
	countOwnEntries := func(hooks map[string]any, event, folder string) int {
		list, _ := hooks[event].([]any)
		wantDir := filepath.Join(home, ".config", "kura", folder)
		n := 0
		for _, g := range list {
			gm, _ := g.(map[string]any)
			items, _ := gm["hooks"].([]any)
			for _, it := range items {
				im, _ := it.(map[string]any)
				c := strVal(im["command"])
				if strings.Contains(c, ownScript) && strings.Contains(c, wantDir) {
					n++
				}
			}
		}
		return n
	}
	if countOwnEntries(hooks, "SessionStart", "demo-wait") != 1 || countOwnEntries(hooks, "Stop", "demo-wait") != 1 || countOwnEntries(hooks, "PostToolUse", "demo-wait") != 1 {
		t.Fatalf("expected 1 own wake entry on SessionStart, Stop, and PostToolUse: %v", hooks)
	}
	ssList := hooks["SessionStart"].([]any)
	if len(ssList) != 5 {
		t.Fatalf("expected 4 kept entries + 1 new own entry on SessionStart, got %d: %v", len(ssList), ssList)
	}
	rawSS, _ := json.Marshal(ssList)
	for _, keep := range []string{"echo keep-me", "/opt/other/wake.sh run", "other-folder", "echo shared-group-keep"} {
		if !strings.Contains(string(rawSS), keep) {
			t.Fatalf("missing preserved hook %q in SessionStart: %s", keep, rawSS)
		}
	}
	if len(hooks["OtherEvent"].([]any)) != 1 {
		t.Fatalf("OtherEvent was lost: %v", hooks)
	}
	wakeGroup := ssList[len(ssList)-1].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if wakeGroup["async"] != true || wakeGroup["asyncRewake"] != true || wakeGroup["timeout"] != float64(3600) {
		t.Fatalf("unexpected wait hook entry: %v", wakeGroup)
	}
	postGroup := hooks["PostToolUse"].([]any)[0].(map[string]any)
	postHook := postGroup["hooks"].([]any)[0].(map[string]any)
	if postGroup["matcher"] != "mcp__.*__(ask_question|answer_question|message_agent|claim_task)" ||
		postHook["async"] != true ||
		postHook["timeout"] != float64(10) ||
		!strings.HasSuffix(strVal(postHook["command"]), " wrote") {
		t.Fatalf("unexpected PostToolUse hook entry: %v", postGroup)
	}

	// 2. Running setup a second time replaces the old wake.sh entry instead of duplicating it.
	if out, err := runSetup(home, srv.URL, "demo-wait", settingsPath, "wait", "kura_wk_setup_secret_2"); err != nil {
		t.Fatalf("second wait setup failed: %v\n%s", err, out)
	}
	doc = parseHooks(settingsPath)
	hooks = doc["hooks"].(map[string]any)
	if countOwnEntries(hooks, "SessionStart", "demo-wait") != 1 || countOwnEntries(hooks, "Stop", "demo-wait") != 1 || countOwnEntries(hooks, "PostToolUse", "demo-wait") != 1 {
		t.Fatalf("duplicate wake entries after re-run: %v", hooks)
	}
	if len(hooks["SessionStart"].([]any)) != 5 {
		t.Fatalf("existing entry lost on re-run: %v", hooks["SessionStart"])
	}
	gotKey, err := os.ReadFile(filepath.Join(home, ".config", "kura", "demo-wait", "wake-key"))
	if err != nil || strings.TrimSpace(string(gotKey)) != "kura_wk_setup_secret_2" {
		t.Fatalf("updated key mismatch: %q err=%v", string(gotKey), err)
	}
	// 2b. Updating with empty input (Enter) keeps the existing valid key and avoids duplicates.
	if out, err := runSetup(home, srv.URL, "demo-wait", settingsPath, "wait", ""); err != nil {
		t.Fatalf("update without re-entering key failed: %v\n%s", err, out)
	}
	gotKey, err = os.ReadFile(filepath.Join(home, ".config", "kura", "demo-wait", "wake-key"))
	if err != nil || strings.TrimSpace(string(gotKey)) != "kura_wk_setup_secret_2" {
		t.Fatalf("existing key changed on update: %q err=%v", string(gotKey), err)
	}
	if countOwnEntries(parseHooks(settingsPath)["hooks"].(map[string]any), "PostToolUse", "demo-wait") != 1 {
		t.Fatalf("duplicate PostToolUse after update")
	}
	// Loose permissions on the existing key are not treated as valid.
	if err := os.Chmod(filepath.Join(home, ".config", "kura", "demo-wait", "wake-key"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runSetup(home, srv.URL, "demo-wait", settingsPath, "wait", ""); err == nil {
		t.Fatalf("expected failure when existing key has mode 0644, got: %s", out)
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
	if countWakeEntries(checkHooks, "Stop") != 1 || countWakeEntries(checkHooks, "UserPromptSubmit") != 1 || countWakeEntries(checkHooks, "PostToolUse") != 1 {
		t.Fatalf("expected 1 check entry on Stop, UserPromptSubmit, and PostToolUse: %v", checkHooks)
	}
	checkEntry := checkHooks["Stop"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if _, hasAsync := checkEntry["asyncRewake"]; hasAsync || checkEntry["timeout"] != float64(10) {
		t.Fatalf("unexpected check hook entry: %v", checkEntry)
	}
	checkPost := checkHooks["PostToolUse"].([]any)[0].(map[string]any)
	checkPostHook := checkPost["hooks"].([]any)[0].(map[string]any)
	if checkPost["matcher"] != "mcp__.*__(ask_question|answer_question|message_agent|claim_task)" ||
		checkPostHook["async"] != true ||
		checkPostHook["timeout"] != float64(10) ||
		!strings.HasSuffix(strVal(checkPostHook["command"]), " wrote") {
		t.Fatalf("unexpected check PostToolUse hook entry: %v", checkPost)
	}

	// 4. Plugin mode installs kura-wake.js, removes our own old wake-plugin.mjs, and keeps a foreign one.
	pluginDir := filepath.Join(home, "plugins")
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldPlugin := filepath.Join(pluginDir, "wake-plugin.mjs")
	if err := os.WriteFile(oldPlugin, []byte("// Kura wake plugin for OpenCode (not yet tried live).\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runSetup(home, srv.URL, "demo-plugin", pluginDir, "plugin", "kura_wk_plugin_1"); err != nil {
		t.Fatalf("plugin setup failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(pluginDir, "kura-wake.js")); err != nil {
		t.Fatalf("plugin file kura-wake.js missing: %v", err)
	}
	if _, err := os.Stat(oldPlugin); !os.IsNotExist(err) {
		t.Fatalf("old Kura wake-plugin.mjs was not removed: err=%v", err)
	}
	pluginKeyPath := filepath.Join(home, ".config", "kura", "demo-plugin", "wake-key")
	if st, err := os.Stat(pluginKeyPath); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("plugin wake-key missing or wrong mode: err=%v st=%v", err, st)
	}
	foreignContent := "// Someone else's plugin\n"
	if err := os.WriteFile(oldPlugin, []byte(foreignContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runSetup(home, srv.URL, "demo-plugin", pluginDir, "plugin", ""); err != nil {
		t.Fatalf("plugin update without re-entering key failed: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(oldPlugin); err != nil || string(got) != foreignContent {
		t.Fatalf("foreign wake-plugin.mjs was modified or removed: %q err=%v", string(got), err)
	}
	if got, err := os.ReadFile(pluginKeyPath); err != nil || strings.TrimSpace(string(got)) != "kura_wk_plugin_1" {
		t.Fatalf("plugin key changed on update: %q err=%v", string(got), err)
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

func stripEnv(env []string, drop ...string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		skip := false
		for _, k := range drop {
			if strings.HasPrefix(kv, k+"=") {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, kv)
		}
	}
	return out
}

func makeNoJQBinDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, tool := range []string{"curl", "python3", "stat", "uname", "tr", "cat", "mkdir", "chmod", "mktemp", "rm", "mv", "git", "sh", "shasum", "sha256sum", "cksum", "cut", "sleep"} {
		if p, err := exec.LookPath(tool); err == nil {
			if err := os.Symlink(p, filepath.Join(dir, tool)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

func TestWakeHookWroteMode(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "web", "public", "hooks", "wake.sh"))
	if err != nil {
		t.Fatal(err)
	}
	type recorded struct {
		path string
		auth string
		body map[string]any
	}
	var mu sync.Mutex
	var got []recorded
	status := http.StatusNoContent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		got = append(got, recorded{path: r.URL.Path, auth: r.Header.Get("Authorization"), body: body})
		code := status
		mu.Unlock()
		w.WriteHeader(code)
	}))
	defer srv.Close()

	wakeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wakeDir, "wake-key"), []byte("kura_wk_wrote_secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wakeDir, "wake-url"), []byte(srv.URL+"/api/v1/wake/poll\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	repoDir := t.TempDir()
	if out, err := exec.Command("git", "init", repoDir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if out, err := exec.Command("git", "-C", repoDir, "remote", "add", "origin", "https://tok:pass@github.com/nova/app.git").CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v %s", err, out)
	}

	modes := []struct {
		name string
		env  []string
	}{
		{name: "jq", env: append(stripEnv(os.Environ(), "CLAUDE_PID", "CLAUDE_CODE_ENTRYPOINT"), "KURA_WAKE_DIR="+wakeDir)},
	}
	if _, err := exec.LookPath("python3"); err == nil {
		modes = append(modes, struct {
			name string
			env  []string
		}{name: "python", env: []string{"HOME=" + wakeDir, "KURA_WAKE_DIR=" + wakeDir, "PATH=" + makeNoJQBinDir(t)}})
	}

	runWrote := func(env []string, payload map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(payload)
		c := exec.Command("sh", script, "wrote")
		c.Env = env
		c.Stdin = bytes.NewReader(raw)
		var stdout, stderr bytes.Buffer
		c.Stdout = &stdout
		c.Stderr = &stderr
		if err := c.Run(); err != nil {
			t.Fatalf("wrote exited with error: %v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
		}
		if stdout.Len() != 0 || stderr.Len() != 0 {
			t.Fatalf("wrote was not silent: stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	}

	cases := []struct {
		name      string
		payload   map[string]any
		wantKey   string
		wantVal   string
		wantClaim bool
	}{
		{
			name: "ask_question string response",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__ask_question",
				"tool_input":    map[string]any{"task_id": "NOVA-1"},
				"tool_response": `{"question":{"id":"q-str","state":"open"}}`,
			},
			wantKey: "question_id",
			wantVal: "q-str",
		},
		{
			name: "ask_question plan object response",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__ask_question",
				"tool_input":    map[string]any{"task_id": "NOVA-1"},
				"tool_response": map[string]any{"plan": map[string]any{"id": "p-obj", "state": "waiting"}},
			},
			wantKey: "question_id",
			wantVal: "p-obj",
		},
		{
			name: "answer_question content blocks array",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__answer_question",
				"tool_input":    map[string]any{"task_id": "NOVA-2"},
				"tool_response": []any{map[string]any{"type": "text", "text": `{"question":{"id":"q-arr","state":"answered"}}`}},
			},
			wantKey: "question_id",
			wantVal: "q-arr",
		},
		{
			name: "answer_question MCP envelope object",
			payload: map[string]any{
				"session_id": "s-1",
				"cwd":        repoDir,
				"tool_name":  "mcp__kura__answer_question",
				"tool_input": map[string]any{"question_id": "q-in"},
				"tool_response": map[string]any{
					"isError": false,
					"content": []any{map[string]any{"type": "text", "text": `{"question":{"id":"q-env"}}`}},
				},
			},
			wantKey: "question_id",
			wantVal: "q-env",
		},
		{
			name: "question without own id falls back to task_id",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__ask_question",
				"tool_input":    map[string]any{"task_id": "NOVA-4"},
				"tool_response": map[string]any{"question": map[string]any{"id": "", "state": "open"}},
			},
			wantKey: "task_id",
			wantVal: "NOVA-4",
		},
		{
			name: "message_agent string response uses comment.issue_id",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__message_agent",
				"tool_input":    map[string]any{"task": "NOVA-9"},
				"tool_response": `{"comment":{"id":"c-1","issue_id":"iss-9"},"queued":true}`,
			},
			wantKey: "task_id",
			wantVal: "iss-9",
		},
		{
			name: "failed tool call isError sends nothing",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__ask_question",
				"tool_input":    map[string]any{"task_id": "NOVA-1"},
				"tool_response": map[string]any{"isError": true, "question": map[string]any{"id": "q-bad"}},
			},
		},
		{
			name: "failed tool call plain error string sends nothing",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__message_agent",
				"tool_input":    map[string]any{"task": "NOVA-1"},
				"tool_response": "Error: forbidden",
			},
		},
		{
			name: "non-JSON content block sends nothing",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__answer_question",
				"tool_input":    map[string]any{"question_id": "q-x"},
				"tool_response": []any{map[string]any{"type": "text", "text": "not json"}},
			},
		},
		{
			name: "claim_task string response uses task.id",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__claim_task",
				"tool_input":    map[string]any{"task_id": "NOVA-11"},
				"tool_response": `{"task":{"id":"iss-11","key":"NOVA-11"}}`,
			},
			wantKey:   "task_id",
			wantVal:   "iss-11",
			wantClaim: true,
		},
		{
			name: "claim_task by project without input task_id",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__claim_task",
				"tool_input":    map[string]any{"project": "NOVA"},
				"tool_response": map[string]any{"task": map[string]any{"id": "iss-next", "key": "NOVA-12"}},
			},
			wantKey:   "task_id",
			wantVal:   "iss-next",
			wantClaim: true,
		},
		{
			name: "claim_task content block array",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__claim_task",
				"tool_input":    map[string]any{"task_id": "NOVA-13"},
				"tool_response": []any{map[string]any{"type": "text", "text": `{"task":{"id":"iss-13","key":"NOVA-13"}}`}},
			},
			wantKey:   "task_id",
			wantVal:   "iss-13",
			wantClaim: true,
		},
		{
			name: "claim_task refused without task sends nothing",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__claim_task",
				"tool_input":    map[string]any{"task_id": "NOVA-14"},
				"tool_response": map[string]any{"code": "held", "message": "Taken"},
			},
		},
		{
			name: "claim_task isError with task sends nothing",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__claim_task",
				"tool_input":    map[string]any{"task_id": "NOVA-15"},
				"tool_response": map[string]any{"isError": true, "task": map[string]any{"id": "iss-15"}},
			},
		},
		{
			name: "unrelated tool sends nothing",
			payload: map[string]any{
				"session_id":    "s-1",
				"cwd":           repoDir,
				"tool_name":     "mcp__kura__get_task",
				"tool_input":    map[string]any{"task_id": "NOVA-1"},
				"tool_response": `{"question":{"id":"q-x"}}`,
			},
		},
	}

	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			for _, tc := range cases {
				mu.Lock()
				got = nil
				status = http.StatusNoContent
				mu.Unlock()
				runWrote(m.env, tc.payload)
				mu.Lock()
				recs := append([]recorded(nil), got...)
				mu.Unlock()
				if tc.wantKey == "" {
					if len(recs) != 0 {
						t.Fatalf("%s: expected no request, got %v", tc.name, recs)
					}
					continue
				}
				if len(recs) != 1 {
					t.Fatalf("%s: expected 1 request, got %d", tc.name, len(recs))
				}
				r := recs[0]
				if r.path != "/api/v1/wake/wrote" || r.auth != "Bearer kura_wk_wrote_secret" {
					t.Fatalf("%s: unexpected path/auth: %+v", tc.name, r)
				}
				if r.body["session_id"] != "s-1" || r.body["repo"] != "https://github.com/nova/app" || r.body[tc.wantKey] != tc.wantVal {
					t.Fatalf("%s: unexpected body: %v", tc.name, r.body)
				}
				if gotClaim, _ := r.body["claim"].(bool); gotClaim != tc.wantClaim {
					t.Fatalf("%s: claim=%v want=%v body=%v", tc.name, gotClaim, tc.wantClaim, r.body)
				}
			}
		})
	}

	// Older server returning 404 or server error 500 stays completely silent.
	for _, code := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		mu.Lock()
		got = nil
		status = code
		mu.Unlock()
		runWrote(modes[0].env, cases[0].payload)
	}
}

func TestWakeHookOneShotAndOtherProject(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "web", "public", "hooks", "wake.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var hits int
	respBody := `{"items":[{"id":"q1","kind":"question","key":"ORBIT-4","other_project":"ORBIT"}],"count":1,"questions":1,"plans":0}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hits++
		body := respBody
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	wakeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wakeDir, "wake-key"), []byte("kura_wk_oneshot\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wakeDir, "wake-url"), []byte(srv.URL+"/api/v1/wake/poll\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Spawn a helper shell whose argv stays visible via ps until its stdin closes.
	spawnHolder := func(args ...string) string {
		t.Helper()
		cmdArgs := append([]string{"-c", "read _ || true", "_"}, args...)
		c := exec.Command("sh", cmdArgs...)
		in, err := c.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = in.Close()
			_ = c.Wait()
		})
		return strconv.Itoa(c.Process.Pid)
	}

	runWait := func(env []string) (int, string, string) {
		t.Helper()
		c := exec.Command("sh", script, "wait")
		c.Env = env
		c.Stdin = strings.NewReader(`{"session_id":"s-one","hook_event_name":"SessionStart"}`)
		var out, errBuf bytes.Buffer
		c.Stdout = &out
		c.Stderr = &errBuf
		err := c.Run()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				t.Fatal(err)
			}
		}
		return code, out.String(), errBuf.String()
	}

	baseEnv := append(stripEnv(os.Environ(), "CLAUDE_PID", "CLAUDE_CODE_ENTRYPOINT"), "KURA_WAKE_DIR="+wakeDir)

	// One-shot runs exit 0 immediately without polling, even with inherited non-sdk entrypoint.
	for _, tc := range []struct {
		name  string
		entry string
		args  []string
	}{
		{"-p with inherited entrypoint", "another-host", []string{"-p", "hi"}},
		{"--print with inherited entrypoint", "another-host", []string{"--print", "hi"}},
		{"missing pid with sdk-cli entrypoint", "sdk-cli", nil},
	} {
		mu.Lock()
		hits = 0
		mu.Unlock()
		env := append(append([]string(nil), baseEnv...), "CLAUDE_CODE_ENTRYPOINT="+tc.entry)
		if tc.args != nil {
			env = append(env, "CLAUDE_PID="+spawnHolder(tc.args...))
		}
		code, out, errOut := runWait(env)
		mu.Lock()
		gotHits := hits
		mu.Unlock()
		if code != 0 || out != "" || errOut != "" || gotHits != 0 {
			t.Fatalf("%s: got code=%d out=%q err=%q hits=%d", tc.name, code, out, errOut, gotHits)
		}
	}

	// Lasting stream-json sessions still wait and wake even when entrypoint is sdk-cli.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"stream-json space", []string{"-p", "--input-format", "stream-json"}},
		{"stream-json equals", []string{"-p", "--input-format=stream-json"}},
	} {
		env := append(append([]string(nil), baseEnv...), "CLAUDE_CODE_ENTRYPOINT=sdk-cli", "CLAUDE_PID="+spawnHolder(tc.args...))
		code, _, errOut := runWait(env)
		if code != 2 || !strings.Contains(errOut, " This is about project ORBIT, not about this folder.") {
			t.Fatalf("%s: got code=%d err=%q", tc.name, code, errOut)
		}
	}

	// Verify Python fallback produces the same other_project suffix (including deduplicated multiple projects).
	if _, err := exec.LookPath("python3"); err == nil {
		mu.Lock()
		respBody = `{"items":[{"id":"q1","kind":"question","key":"ORBIT-4","other_project":"ORBIT"},{"id":"q2","kind":"question","key":"NOVA-2","other_project":"NOVA"},{"id":"q3","kind":"question","key":"ORBIT-5","other_project":"ORBIT"}],"count":3,"questions":3,"plans":0}`
		mu.Unlock()
		pyEnv := []string{"HOME=" + wakeDir, "KURA_WAKE_DIR=" + wakeDir, "PATH=" + makeNoJQBinDir(t)}
		code, _, errOut := runWait(pyEnv)
		if code != 2 || !strings.Contains(errOut, " This is about projects ORBIT, NOVA, not about this folder.") {
			t.Fatalf("python other_project: got code=%d err=%q", code, errOut)
		}
		code, _, jqErr := runWait(baseEnv)
		if code != 2 || jqErr != errOut {
			t.Fatalf("jq and python notices differ:\njq: %q\npy: %q", jqErr, errOut)
		}
	}
}

func TestWakePluginScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("node unavailable in CI: %v", err)
		}
		t.Skipf("node not installed: %v", err)
	}
	if verOut, err := exec.CommandContext(t.Context(), node, "--version").CombinedOutput(); err != nil {
		reason := err.Error()
		if msg := strings.TrimSpace(string(verOut)); msg != "" {
			reason += ": " + msg
		}
		if os.Getenv("CI") != "" {
			t.Fatalf("node unavailable in CI (%s --version): %s", node, reason)
		}
		t.Skipf("node cannot run (%s --version): %s", node, reason)
	}
	plugin, err := filepath.Abs(filepath.Join("..", "..", "web", "public", "hooks", "wake-plugin.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var wrote []map[string]any
	wroteDone := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/wake/wrote" {
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			mu.Lock()
			wrote = append(wrote, body)
			mu.Unlock()
			wroteDone <- struct{}{}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"id":"q1","kind":"question","key":"ORBIT-4","other_project":"ORBIT"}],"count":1,"questions":1,"plans":0}`))
	}))
	defer srv.Close()

	wakeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wakeDir, "wake-key"), []byte("kura_wk_plugin_test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wakeDir, "wake-url"), []byte(srv.URL+"/api/v1/wake/poll\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	driver := `
import { pathToFileURL } from "node:url";
const mod = await import(pathToFileURL(process.env.PLUGIN_PATH).href);
let afterHook;
let resolvePrompt;
const prompted = new Promise((r) => { resolvePrompt = r; });
const ctx = {
  location: { directory: "" },
  event: {
    async *subscribe() {
      yield { type: "session.execution.succeeded", data: { sessionID: "ses-1" } };
    },
  },
  session: {
    async prompt(p) {
      await afterHook({
        status: "completed",
        sessionID: "ses-1",
        tool: "kura_ask_question",
        info: { name: "ask_question" },
        input: { task_id: "NOVA-1" },
        result: { output: { question: { id: "q-99" } } },
      });
      await afterHook({
        status: "error",
        sessionID: "ses-1",
        tool: "kura_ask_question",
        info: { name: "ask_question" },
        input: { task_id: "NOVA-1" },
        error: new Error("failed"),
      });
      await afterHook({
        status: "completed",
        sessionID: "ses-1",
        tool: "kura_message_agent",
        info: { name: "message_agent" },
        input: { task: "NOVA-7" },
        result: { content: [{ type: "text", text: JSON.stringify({ comment: { issue_id: "iss-7" } }) }] },
      });
      await afterHook({
        status: "completed",
        sessionID: "ses-1",
        tool: "kura_claim_task",
        info: { name: "claim_task" },
        input: { project: "NOVA" },
        result: { output: { task: { id: "iss-11", key: "NOVA-11" } } },
      });
      await afterHook({
        status: "completed",
        sessionID: "ses-1",
        tool: "kura_claim_task",
        info: { name: "claim_task" },
        input: { task_id: "NOVA-12" },
        result: { output: { code: "held", message: "Taken" } },
      });
      resolvePrompt(p);
    },
  },
  tool: {
    async hook(name, fn) {
      if (name === "execute.after") afterHook = fn;
    },
  },
};
const stop = await mod.default.setup(ctx);
console.log(JSON.stringify(await prompted));
// Keep the plugin alive until Go confirms both wrote requests arrived and closes stdin.
process.stdin.resume();
await new Promise((r) => process.stdin.once("end", r));
stop();
`
	c := exec.CommandContext(t.Context(), node, "--input-type=module", "-e", driver)
	c.Env = append(os.Environ(), "KURA_WAKE_DIR="+wakeDir, "PLUGIN_PATH="+plugin)
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	c.Stdout = &out
	c.Stderr = &errBuf
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- c.Wait()
	}()
	for i := range 3 {
		select {
		case <-wroteDone:
		case err := <-waitDone:
			_ = in.Close()
			status := "exit status 0"
			if err != nil {
				status = err.Error()
			}
			t.Fatalf("node plugin driver exited early after %d/3 wrote requests: %s\nstdout=%s\nstderr=%s", i, status, out.String(), errBuf.String())
		case <-t.Context().Done():
			_ = in.Close()
			err := <-waitDone
			t.Fatalf("node plugin driver canceled after %d/3 wrote requests: %v (wait: %v)\nstdout=%s\nstderr=%s", i, t.Context().Err(), err, out.String(), errBuf.String())
		}
	}
	_ = in.Close()
	if err := <-waitDone; err != nil {
		t.Fatalf("node plugin driver failed: %v\nstdout=%s\nstderr=%s", err, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), " This is about project ORBIT, not about this folder.") {
		t.Fatalf("plugin notice missing other_project suffix: %s", out.String())
	}
	mu.Lock()
	gotWrote := append([]map[string]any(nil), wrote...)
	mu.Unlock()
	if len(gotWrote) != 3 {
		t.Fatalf("expected 3 wrote calls, got %v", gotWrote)
	}
	sawQ, sawT, sawC := false, false, false
	for _, body := range gotWrote {
		if body["session_id"] == "ses-1" && body["question_id"] == "q-99" {
			sawQ = true
		}
		if body["session_id"] == "ses-1" && body["task_id"] == "iss-7" && body["claim"] == nil {
			sawT = true
		}
		if body["session_id"] == "ses-1" && body["task_id"] == "iss-11" && body["claim"] == true {
			sawC = true
		}
	}
	if !sawQ || !sawT || !sawC {
		t.Fatalf("unexpected wrote payloads: %v", gotWrote)
	}
}

func TestWakeWroteContract(t *testing.T) {
	each(t, func(w *world) {
		ctx := w.t.Context()
		bot1 := must(w.s.CreateAgent(ctx, w.owner, w.ws, "BotOne"))(w.t)
		bot2 := must(w.s.CreateAgent(ctx, w.owner, w.ws, "BotTwo"))(w.t)
		k1, tok1, err := w.s.CreateAPIKey(ctx, w.owner, service.APIKeyInput{
			UserID: bot1.User.ID, Name: "K1", Scopes: []string{service.ScopeRead, service.ScopeWrite},
		})
		must(tok1, err)(w.t)
		k2, tok2, err := w.s.CreateAPIKey(ctx, w.owner, service.APIKeyInput{
			UserID: bot2.User.ID, Name: "K2", Scopes: []string{service.ScopeRead, service.ScopeWrite},
		})
		must(tok2, err)(w.t)
		a1 := must(w.s.KeyActor(ctx, tok1, "mcp", "192.0.2.1"))(w.t)
		wk1 := must(w.s.CreateWakeKey(ctx, w.owner, k1.ID))(w.t)
		wk2 := must(w.s.CreateWakeKey(ctx, w.owner, k2.ID))(w.t)
		h1 := map[string]string{"Authorization": "Bearer " + wk1.Token}
		h2 := map[string]string{"Authorization": "Bearer " + wk2.Token}

		is := must(w.s.CreateIssue(ctx, w.owner, w.p, service.IssueInput{Title: ptr("Hook contract")}))(w.t)
		q := must(w.s.AskQuestion(ctx, a1, is.ID, service.QuestionInput{
			Body: "Proceed?", Options: []string{"Yes", "No"}, ToUserID: w.owner.UserID,
		}))(w.t)
		must(w.s.AddComment(ctx, a1, is.ID, "", "Ping", ""))(w.t)

		postWrote := func(headers map[string]string, payload map[string]any) (int, string) {
			b, _ := json.Marshal(payload)
			return w.call(endpoint{method: http.MethodPost, url: prefix + "/wake/wrote", body: b}, headers)
		}

		isClaim := must(w.s.CreateIssue(ctx, w.owner, w.p, service.IssueInput{Title: ptr("Claim contract")}))(w.t)
		must(w.s.ClaimIssue(ctx, a1, isClaim.ID, service.ClaimInput{}))(w.t)

		// Success: 204 for question_id, task_id (key and ID), and claim: true.
		for _, payload := range []map[string]any{
			{"session_id": "s-1", "repo": "github.com/acme/app", "question_id": q.ID},
			{"session_id": "s-1", "repo": "github.com/acme/app", "task_id": is.Key},
			{"session_id": "s-2", "task_id": is.ID},
			{"session_id": "s-hold", "repo": "github.com/acme/app", "task_id": isClaim.Key, "claim": true},
			{"session_id": "s-hold-2", "task_id": isClaim.ID, "claim": true},
		} {
			if st, body := postWrote(h1, payload); st != http.StatusNoContent {
				w.t.Fatalf("POST /wake/wrote %v returned %d: %s", payload, st, body)
			}
		}

		// GET /questions/{id} exposes delivery state and reason when wake keys exist with no open session.
		st, body := w.call(endpoint{method: http.MethodGet, url: prefix + "/questions/" + q.ID}, w.session("Olga"))
		if st != http.StatusOK || !strings.Contains(body, `"state":"no_session"`) || !strings.Contains(body, `"reason":"asleep"`) || !strings.Contains(body, `"next":`) {
			w.t.Fatalf("GET /questions/%s returned %d: %s", q.ID, st, body)
		}
		if strings.Contains(body, "session_id") || strings.Contains(body, wk1.Prefix) || strings.Contains(body, wk2.Prefix) {
			w.t.Fatalf("GET /questions/%s leaked private wake field: %s", q.ID, body)
		}

		// Invalid input: 422.
		for _, bad := range []map[string]any{
			{"session_id": "", "question_id": q.ID},
			{"session_id": "has space", "question_id": q.ID},
			{"session_id": strings.Repeat("a", 129), "question_id": q.ID},
			{"session_id": "s-1"},
			{"session_id": "s-1", "question_id": q.ID, "task_id": is.ID},
			{"session_id": "s-1", "question_id": q.ID, "claim": true},
			{"session_id": "s-1", "question_id": strings.Repeat("x", 129)},
		} {
			if st, b := postWrote(h1, bad); st != http.StatusUnprocessableEntity {
				w.t.Errorf("invalid POST /wake/wrote %v returned %d: %s", bad, st, b)
			}
		}

		// Denied access: another connection gets 404, missing target gets 404, bad/non-wake auth gets 401.
		for _, denied := range []struct {
			headers map[string]string
			payload map[string]any
			want    int
		}{
			{h2, map[string]any{"session_id": "s-x", "question_id": q.ID}, http.StatusNotFound},
			{h2, map[string]any{"session_id": "s-x", "task_id": is.Key}, http.StatusNotFound},
			{h2, map[string]any{"session_id": "s-x", "task_id": isClaim.Key, "claim": true}, http.StatusNotFound},
			{h1, map[string]any{"session_id": "s-x", "task_id": is.Key, "claim": true}, http.StatusNotFound},
			{h1, map[string]any{"session_id": "s-x", "question_id": "missing-q"}, http.StatusNotFound},
			{h1, map[string]any{"session_id": "s-x", "task_id": "missing-task"}, http.StatusNotFound},
			{map[string]string{"Authorization": "Bearer " + tok1}, map[string]any{"session_id": "s-x", "question_id": q.ID}, http.StatusUnauthorized},
			{nil, map[string]any{"session_id": "s-x", "question_id": q.ID}, http.StatusUnauthorized},
		} {
			if st, b := postWrote(denied.headers, denied.payload); st != denied.want {
				w.t.Errorf("denied POST /wake/wrote %v returned %d (%s), want %d", denied.payload, st, b, denied.want)
			}
		}
	})
}
