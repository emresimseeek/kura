package contract

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type wsPair struct {
	client  net.Conn
	backend net.Conn
}

type proxyTargetKey struct{}

type requestKind int

const (
	reqOther requestKind = iota
	reqRunnerPoll
	reqWakePoll
)

func classifyRequest(r *http.Request) requestKind {
	if r.Method != http.MethodPost {
		return reqOther
	}
	switch r.URL.Path {
	case "/api/v1/runner/poll":
		return reqRunnerPoll
	case "/api/v1/wake/poll":
		return reqWakePoll
	default:
		return reqOther
	}
}

type backendFlight struct {
	other      int
	otherPaths map[string]int
	runnerPoll int
	wakePoll   int
}

func (f *backendFlight) describe() string {
	keys := make([]string, 0, len(f.otherPaths))
	for k := range f.otherPaths {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s: %d", k, f.otherPaths[k]))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("other=%d, runner_poll=%d, wake_poll=%d", f.other, f.runnerPoll, f.wakePoll)
	}
	return fmt.Sprintf("other=%d (%s), runner_poll=%d, wake_poll=%d", f.other, strings.Join(parts, ", "), f.runnerPoll, f.wakePoll)
}

// switchingProxy mimics Caddy's blue-green reload behavior: new requests go to
// the active backend, open streaming WebSockets are closed immediately on
// switch so browsers reconnect and refetch, and in-flight HTTP requests (such
// as writes and long polls) continue on the old backend until they finish.
type switchingProxy struct {
	srv *httptest.Server

	mu          sync.Mutex
	active      *url.URL
	hits        map[string]int
	flight      map[string]*backendFlight
	drainNotify chan struct{}
	wsConns     map[*wsPair]struct{}
	proxyErr    []string
}

func newSwitchingProxy(t *testing.T) *switchingProxy {
	t.Helper()
	p := &switchingProxy{
		hits:        map[string]int{},
		flight:      map[string]*backendFlight{},
		drainNotify: make(chan struct{}, 1),
		wsConns:     map[*wsPair]struct{}{},
	}
	transport := &http.Transport{
		DisableCompression: true,
		IdleConnTimeout:    90 * time.Second,
	}
	rp := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			target := pr.In.Context().Value(proxyTargetKey{}).(*url.URL)
			pr.SetURL(target)
			pr.Out.Host = pr.In.Host
			// Keep the caller's X-Forwarded-For so rate limits see each test client separately.
			if xff := pr.In.Header.Values("X-Forwarded-For"); len(xff) > 0 {
				pr.Out.Header["X-Forwarded-For"] = append([]string(nil), xff...)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			p.mu.Lock()
			p.proxyErr = append(p.proxyErr, fmt.Sprintf("%s %s: %v", r.Method, r.URL.Path, err))
			p.mu.Unlock()
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			p.proxyWS(w, r)
			return
		}
		target, kind, label := p.begin(r)
		defer p.end(target.String(), kind, label)
		rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), proxyTargetKey{}, target)))
	}))
	t.Cleanup(func() {
		p.closeAllWS()
		p.srv.Close()
		transport.CloseIdleConnections()
	})
	return p
}

// begin picks the active backend and counts the request under the same lock
// that setActive holds when switching backends.
func (p *switchingProxy) begin(r *http.Request) (*url.URL, requestKind, string) {
	kind := classifyRequest(r)
	label := r.Method + " " + r.URL.Path

	p.mu.Lock()
	defer p.mu.Unlock()

	target := p.active
	key := target.String()
	p.hits[key]++
	f := p.flight[key]
	if f == nil {
		f = &backendFlight{otherPaths: map[string]int{}}
		p.flight[key] = f
	}
	switch kind {
	case reqRunnerPoll:
		f.runnerPoll++
	case reqWakePoll:
		f.wakePoll++
	default:
		f.other++
		f.otherPaths[label]++
	}
	return target, kind, label
}

func (p *switchingProxy) end(rawURL string, kind requestKind, label string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	f := p.flight[rawURL]
	switch kind {
	case reqRunnerPoll:
		f.runnerPoll--
	case reqWakePoll:
		f.wakePoll--
	default:
		f.other--
		if f.otherPaths[label] <= 1 {
			delete(f.otherPaths, label)
		} else {
			f.otherPaths[label]--
		}
	}
	select {
	case p.drainNotify <- struct{}{}:
	default:
	}
}

// waitDrained waits until no ordinary HTTP request remains in flight to rawURL
// and confirms the expected long polls are still held there. WebSockets are
// closed by setActive (and dropped immediately if the active backend changed
// while dialing), so they need not hold up the wait.
func (p *switchingProxy) waitDrained(t *testing.T, rawURL string, wantRunnerPolls, wantWakePolls int) {
	t.Helper()
	ctx := t.Context()
	for {
		p.mu.Lock()
		if p.active != nil && p.active.String() == rawURL {
			p.mu.Unlock()
			t.Fatalf("cannot wait for %s to drain while it is still active", rawURL)
		}
		f := p.flight[rawURL]
		var other, runnerPolls, wakePolls int
		desc := "other=0, runner_poll=0, wake_poll=0"
		if f != nil {
			other, runnerPolls, wakePolls = f.other, f.runnerPoll, f.wakePoll
			desc = f.describe()
		}
		p.mu.Unlock()

		if runnerPolls != wantRunnerPolls || wakePolls != wantWakePolls {
			t.Fatalf("unexpected held polls on %s before stop (want runner=%d wake=%d): %s",
				rawURL, wantRunnerPolls, wantWakePolls, desc)
		}
		if other == 0 {
			return
		}
		select {
		case <-p.drainNotify:
		case <-ctx.Done():
			t.Fatalf("requests still in flight to %s before stop: %s", rawURL, desc)
		}
	}
}

func (p *switchingProxy) setActive(rawURL string) {
	u, err := url.Parse(rawURL)
	if err != nil {
		panic(err)
	}
	p.mu.Lock()
	p.active = u
	pairs := p.takeWSLocked()
	p.mu.Unlock()
	closeWSPairs(pairs)
}

func (p *switchingProxy) closeAllWS() {
	p.mu.Lock()
	pairs := p.takeWSLocked()
	p.mu.Unlock()
	closeWSPairs(pairs)
}

func (p *switchingProxy) takeWSLocked() []*wsPair {
	pairs := make([]*wsPair, 0, len(p.wsConns))
	for pair := range p.wsConns {
		pairs = append(pairs, pair)
	}
	clear(p.wsConns)
	return pairs
}

func closeWSPairs(pairs []*wsPair) {
	for _, pair := range pairs {
		_ = pair.client.Close()
		_ = pair.backend.Close()
	}
}

func (p *switchingProxy) count(rawURL string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hits[rawURL]
}

func (p *switchingProxy) errors() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.proxyErr...)
}

func (p *switchingProxy) proxyWS(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	target := p.active
	p.hits[target.String()]++
	p.mu.Unlock()

	backendConn, err := net.DialTimeout("tcp", target.Host, 5*time.Second)
	if err != nil {
		p.mu.Lock()
		p.proxyErr = append(p.proxyErr, fmt.Sprintf("ws dial %s: %v", target.Host, err))
		p.mu.Unlock()
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = backendConn.Close()
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	clientConn, clientRW, err := hj.Hijack()
	if err != nil {
		_ = backendConn.Close()
		return
	}
	pair := &wsPair{client: clientConn, backend: backendConn}
	p.mu.Lock()
	// Close immediately if the active backend changed while dialing.
	if p.active.String() != target.String() {
		p.mu.Unlock()
		_ = clientConn.Close()
		_ = backendConn.Close()
		return
	}
	p.wsConns[pair] = struct{}{}
	p.mu.Unlock()

	outReq := r.Clone(context.Background())
	outReq.URL.Scheme = target.Scheme
	outReq.URL.Host = target.Host
	outReq.Host = r.Host
	if err := outReq.Write(backendConn); err != nil {
		p.dropWS(pair)
		return
	}
	if buffered := clientRW.Reader.Buffered(); buffered > 0 {
		if _, err := io.CopyN(backendConn, clientRW.Reader, int64(buffered)); err != nil {
			p.dropWS(pair)
			return
		}
	}
	go func() {
		_, _ = io.Copy(backendConn, clientConn)
		p.dropWS(pair)
	}()
	go func() {
		_, _ = io.Copy(clientConn, backendConn)
		p.dropWS(pair)
	}()
}

// liveWatch drains a live WebSocket continuously so bursty writes never fill a
// channel and trigger a slow-subscriber disconnect during the test.
type liveWatch struct {
	mu     sync.Mutex
	seen   []obj
	closed bool
	notify chan struct{}
}

func (w *liveWatch) signal() {
	select {
	case w.notify <- struct{}{}:
	default:
	}
}

func (w *liveWatch) waitFor(t *testing.T, what string, match func(obj) bool) {
	t.Helper()
	ctx := t.Context()
	for {
		w.mu.Lock()
		for _, m := range w.seen {
			if match(m) {
				w.mu.Unlock()
				return
			}
		}
		isClosed := w.closed
		w.mu.Unlock()
		if isClosed {
			t.Fatalf("live connection closed before %s", what)
		}
		select {
		case <-w.notify:
		case <-ctx.Done():
			t.Fatalf("test ended before %s arrived", what)
		}
	}
}

func (w *liveWatch) waitClosed(t *testing.T, after string) {
	t.Helper()
	ctx := t.Context()
	for {
		w.mu.Lock()
		isClosed := w.closed
		w.mu.Unlock()
		if isClosed {
			return
		}
		select {
		case <-w.notify:
		case <-ctx.Done():
			t.Fatalf("live connection stayed open after %s", after)
		}
	}
}

func assertReady(t *testing.T, srv *server) {
	t.Helper()
	resp, err := httpClient.Get(srv.url + "/api/v1/ready")
	if err != nil {
		t.Fatalf("GET %s/api/v1/ready: %v", srv.url, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"ready":true`) {
		t.Fatalf("GET %s/api/v1/ready: status=%d body=%s, want 200 ready=true", srv.url, resp.StatusCode, raw)
	}
}

// waitPollOpen asks open until the server shows that it holds the poll.
func waitPollOpen(t *testing.T, done <-chan pollResult, what string, open func() bool) {
	t.Helper()
	for !open() {
		select {
		case early := <-done:
			t.Fatalf("%s returned early: status=%d err=%v body=%s", what, early.status, early.err, early.body)
		case <-t.Context().Done():
			t.Fatalf("%s was not open before the test ended", what)
		default:
		}
	}
}

func runnerOnline(t *testing.T, admin *client, runnerID string) func() bool {
	return func() bool {
		r := find(rawList(t, admin, "/runners"), "id", runnerID)
		return r != nil && r["online"] == true
	}
}

func (p *switchingProxy) dropWS(pair *wsPair) {
	p.mu.Lock()
	delete(p.wsConns, pair)
	p.mu.Unlock()
	_ = pair.client.Close()
	_ = pair.backend.Close()
}

func TestChangeoverOnPostgres(t *testing.T) {
	if os.Getenv("KURA_CONTRACT") != "postgres" {
		t.Skip("set KURA_CONTRACT=postgres to run blue-green change-over tests on PostgreSQL")
	}
	t.Parallel()
	needServer(t)

	bin, err := kuraBinary()
	if err != nil {
		t.Fatal(err)
	}
	dbURL, drop, err := database()
	if err != nil {
		t.Fatal(err)
	}
	// Registered before server cleanups so drop runs after both servers stop.
	t.Cleanup(drop)

	dirA, err := os.MkdirTemp(tempRoot, "co-a-")
	if err != nil {
		t.Fatal(err)
	}
	dirB, err := os.MkdirTemp(tempRoot, "co-b-")
	if err != nil {
		t.Fatal(err)
	}
	// Share the same local data folder (like deploy/compose.yaml) so files and secret.key are shared.
	sharedData := filepath.Join(dirA, "data")
	keyBytes := make([]byte, 32)
	if _, err := rand.Read(keyBytes); err != nil {
		t.Fatal(err)
	}

	proxy := newSwitchingProxy(t)
	env := map[string]string{
		"KURA_BASE_URL":   proxy.srv.URL,
		"KURA_DATA_DIR":   sharedData,
		"KURA_SECRET_KEY": hex.EncodeToString(keyBytes),
	}

	migrate := exec.Command(bin, "migrate")
	migrate.Dir = dirA
	migrate.Env = serverEnv("127.0.0.1:0", proxy.srv.URL, dirA, dbURL, env)
	if out, err := migrate.CombinedOutput(); err != nil {
		t.Fatalf("%s migrate failed: %v\n%s", bin, err, out)
	}

	sA, err := startBinary(bin, dirA, dbURL, func() {}, env)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sA.stop)
	assertReady(t, sA)
	waitForLog(t, sA, "running background work")
	proxy.setActive(sA.url)

	// Pretend a client talks only to the proxy URL, as behind Caddy.
	viaProxy := &server{url: proxy.srv.URL}
	admin := viaProxy.client("co-admin")
	account := rawObject(t, admin, "POST", "/setup", obj{
		"name":      "Pat Example",
		"email":     "pat@example.com",
		"password":  password,
		"workspace": "Changeover",
		"locale":    "en",
	})
	admin.id, admin.email = str(account, "id"), "pat@example.com"
	ws := str(rawList(t, admin, "/workspaces")[0], "id")
	proj := rawObject(t, admin, "POST", "/workspaces/"+ws+"/projects", obj{"name": "Changeover", "key": "CHG"})
	projID := str(proj, "id")

	// API key for MCP upload/download links and for a wake hook.
	agent := str(rawObject(t, admin, "POST", "/workspaces/"+ws+"/agents", obj{"name": "Helper"}), "user", "id")
	agentKeyObj := rawObject(t, admin, "POST", "/me/api-keys", obj{
		"user_id":     agent,
		"name":        "co-mcp",
		"scopes":      allScopes,
		"project_ids": []string{},
	})
	agentKey := viaProxy.client("co-mcp")
	agentKey.token, agentKey.id = str(agentKeyObj, "token"), agent
	wakeKeyPath := "/me/api-keys/" + str(agentKeyObj, "id") + "/wake-key"
	wakeKeyObj := rawObject(t, admin, "POST", wakeKeyPath, nil)
	wakeToken := str(wakeKeyObj, "token")

	// Also verify a separate real binary that fails to connect leaves sA untouched.
	// Note: TestChangeoverScript verifies changeover.sh removes a container that never answers ready.
	badEnv := map[string]string{
		"KURA_BASE_URL":     proxy.srv.URL,
		"KURA_DATA_DIR":     t.TempDir(),
		"KURA_SECRET_KEY":   hex.EncodeToString(keyBytes),
		"KURA_DATABASE_URL": "postgres://127.0.0.1:1/nope?sslmode=disable&connect_timeout=1",
	}
	if badSrv, badErr := startBinary(bin, t.TempDir(), badEnv["KURA_DATABASE_URL"], func() {}, badEnv); badErr == nil {
		badSrv.stop()
		t.Fatal("expected binary with unreachable database to fail startup")
	}
	// A candidate that never reports ready leaves the old server serving untouched.
	unready := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"code":"not_ready","message":"starting"}}`))
	}))
	t.Cleanup(unready.Close)
	resp, err := httpClient.Get(unready.URL + "/api/v1/ready")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unready server /api/v1/ready = %d, want 503", resp.StatusCode)
	}
	seedIssue := rawObject(t, admin, "POST", "/projects/"+projID+"/issues", obj{"title": "co-seed"})
	seedKey := str(seedIssue, "key")

	// Create one-use upload and download links on sA before the switch.
	mcpClient := agentKey.tools(t, "http")
	const upContent = "uploaded after change-over"
	upPrep := mcpClient.use(t, "prepare_upload", obj{"task_id": seedKey, "name": "after.txt", "size": len(upContent)})
	preUploadURL := str(upPrep, "upload_url")

	// Use a PDF so get_file returns a one-use download_url instead of inline text.
	const dlContent = "%PDF-1.4\ndownloaded after change-over"
	dlPrep := mcpClient.use(t, "prepare_upload", obj{"task_id": seedKey, "name": "before.pdf", "size": len(dlContent)})
	dlFile := postRawUpload(t, str(dlPrep, "upload_url"), dlContent)
	dlGet := mcpClient.use(t, "get_file", obj{"file": str(dlFile, "url")})
	preDownloadURL := str(dlGet, "download_url")
	if !strings.HasPrefix(preUploadURL, proxy.srv.URL+"/api/v1/uploads/") || !strings.HasPrefix(preDownloadURL, proxy.srv.URL+"/api/v1/downloads/") {
		t.Fatalf("unexpected pre-switch link URLs: up=%q down=%q", preUploadURL, preDownloadURL)
	}

	// Pair a runner on sA before steady traffic starts; we hold its poll open right
	// before stopping sA so the 25-second poll timeout cannot expire early in slow CI.
	codeObj := rawObject(t, admin, "POST", "/runners/code", nil)
	pairData := rawObject(t, viaProxy.client("co-pair"), "POST", "/runner/pair", obj{
		"code":     str(codeObj, "code"),
		"name":     "co-runner",
		"platform": "linux/amd64",
		"version":  "2.4.0",
	})
	runnerID, runnerToken := str(pairData, "runner", "id"), str(pairData, "token")

	// Browser-like live client: dials /api/v1/live through the proxy.
	openLive := func() *liveWatch {
		t.Helper()
		header := http.Header{"X-Forwarded-For": {admin.ip}, "Origin": {proxy.srv.URL}, "Cookie": {admin.cookie.String()}}
		conn, _, err := websocket.Dial(t.Context(), proxy.srv.URL+"/api/v1/live", &websocket.DialOptions{HTTPHeader: header})
		if err != nil {
			t.Fatalf("GET /live via proxy: %v", err)
		}
		t.Cleanup(func() { conn.CloseNow() })
		w := &liveWatch{notify: make(chan struct{}, 1)}
		go func() {
			defer func() {
				w.mu.Lock()
				w.closed = true
				w.mu.Unlock()
				w.signal()
			}()
			for {
				_, raw, err := conn.Read(context.Background())
				if err != nil {
					return
				}
				var m obj
				if json.Unmarshal(raw, &m) != nil {
					m = obj{"kind": "not JSON: " + string(raw)}
				}
				w.mu.Lock()
				w.seen = append(w.seen, m)
				w.mu.Unlock()
				w.signal()
			}
		}()
		// Dial returns after the server has subscribed to live.Hub and accepted the
		// WebSocket upgrade (contract builds omit web/dist, so no build frame is sent).
		return w
	}

	wsClient := openLive()

	// Steady readers and writers hitting the proxy continuously across all switches.
	var (
		writeSeq    atomic.Int64
		readCount   atomic.Int64
		writeCount  atomic.Int64
		writeNotify = make(chan struct{}, 1)
		readNotify  = make(chan struct{}, 1)
		failMu      sync.Mutex
		failures    []string
		expectedMu  sync.Mutex
		expectedSet = map[string]int{"co-seed": 1}
		stopTraffic = make(chan struct{})
		trafficWG   sync.WaitGroup
	)
	ping := func(ch chan struct{}) {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	recordFail := func(msg string) {
		failMu.Lock()
		failures = append(failures, msg)
		failMu.Unlock()
		ping(writeNotify)
		ping(readNotify)
	}
	waitCount := func(counter *atomic.Int64, ch <-chan struct{}, target int64, what string) {
		t.Helper()
		ctx := t.Context()
		for counter.Load() < target {
			failMu.Lock()
			f := append([]string(nil), failures...)
			failMu.Unlock()
			if len(f) > 0 {
				t.Fatalf("request failed while waiting for %s (%d/%d): %v", what, counter.Load(), target, f)
			}
			select {
			case <-ch:
			case <-ctx.Done():
				t.Fatalf("only %d/%d %s completed before test ended", counter.Load(), target, what)
			}
		}
	}
	cookieHeader := admin.cookie.String()
	localClient := &http.Client{
		Timeout:   20 * time.Second,
		Transport: &http.Transport{DisableCompression: true, IdleConnTimeout: 90 * time.Second},
	}
	defer localClient.CloseIdleConnections()

	for i := range 2 {
		ip := fmt.Sprintf("10.200.0.%d", i+1)
		trafficWG.Add(1)
		go func() {
			defer trafficWG.Done()
			for {
				select {
				case <-stopTraffic:
					return
				default:
				}
				seq := writeSeq.Add(1)
				title := fmt.Sprintf("co-write-%d", seq)
				body, _ := json.Marshal(obj{"title": title})
				req, err := http.NewRequest(http.MethodPost, proxy.srv.URL+"/api/v1/projects/"+projID+"/issues", bytes.NewReader(body))
				if err != nil {
					recordFail(err.Error())
					return
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Origin", proxy.srv.URL)
				req.Header.Set("Cookie", cookieHeader)
				req.Header.Set("X-Forwarded-For", ip)
				resp, err := localClient.Do(req)
				if err != nil {
					recordFail(fmt.Sprintf("write %s: %v", title, err))
					continue
				}
				raw, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					recordFail(fmt.Sprintf("write %s: status %d (%s)", title, resp.StatusCode, raw))
					continue
				}
				expectedMu.Lock()
				expectedSet[title]++
				expectedMu.Unlock()
				writeCount.Add(1)
				ping(writeNotify)
			}
		}()
	}

	for i := range 2 {
		ip := fmt.Sprintf("10.200.1.%d", i+1)
		trafficWG.Add(1)
		go func() {
			defer trafficWG.Done()
			for {
				select {
				case <-stopTraffic:
					return
				default:
				}
				req, err := http.NewRequest(http.MethodGet, proxy.srv.URL+"/api/v1/workspaces/"+ws+"/issues?project_id="+projID+"&limit=5000", nil)
				if err != nil {
					recordFail(err.Error())
					return
				}
				req.Header.Set("Cookie", cookieHeader)
				req.Header.Set("X-Forwarded-For", ip)
				resp, err := localClient.Do(req)
				if err != nil {
					recordFail(fmt.Sprintf("read: %v", err))
					continue
				}
				raw, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					recordFail(fmt.Sprintf("read: status %d (%s)", resp.StatusCode, raw))
					continue
				}
				readCount.Add(1)
				ping(readNotify)
			}
		}()
	}

	waitCount(&writeCount, writeNotify, 5, "writes on sA")
	waitCount(&readCount, readNotify, 5, "reads on sA")

	// Start sB beside sA and wait until it reports ready and waits for the job lock.
	sB, err := startBinary(bin, dirB, dbURL, func() {}, env)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sB.stop)
	assertReady(t, sB)
	waitForLog(t, sB, "another server runs background work; waiting")

	listAllTitles := func() map[string]int {
		t.Helper()
		counts := map[string]int{}
		for offset := 0; ; {
			body := rawObject(t, admin, "GET", fmt.Sprintf("/workspaces/%s/issues?project_id=%s&limit=5000&offset=%d", ws, projID, offset), nil)
			items := objects(body["items"])
			for _, item := range items {
				counts[str(item, "title")]++
			}
			offset += len(items)
			if len(items) == 0 || int64(offset) >= num(body, "total") {
				return counts
			}
		}
	}

	// Switch proxy from sA to sB while keeping sA running.
	sBHitsBefore := proxy.count(sB.url)
	proxy.setActive(sB.url)
	wsClient.waitClosed(t, "proxy switch to sB")

	// Write an event while the browser WebSocket is disconnected (hits sB).
	between := rawObject(t, admin, "POST", "/projects/"+projID+"/issues", obj{"title": "co-between-switch"})
	betweenID := str(between, "id")
	expectedMu.Lock()
	expectedSet["co-between-switch"]++
	expectedMu.Unlock()

	wBefore := writeCount.Load()
	rBefore := readCount.Load()
	waitCount(&writeCount, writeNotify, wBefore+5, "writes on sB")
	waitCount(&readCount, readNotify, rBefore+5, "reads on sB")
	if proxy.count(sB.url) <= sBHitsBefore {
		t.Fatalf("expected requests to hit sB after switch (before=%d after=%d)", sBHitsBefore, proxy.count(sB.url))
	}

	// Reconnect and refetch everything, as web/src/api/live.ts does after onclose.
	wsClient = openLive()
	if got := listAllTitles(); got["co-between-switch"] != 1 {
		t.Fatalf("after reconnect refetch, co-between-switch count = %d, want 1", got["co-between-switch"])
	}
	afterSwitch := rawObject(t, admin, "POST", "/projects/"+projID+"/issues", obj{"title": "co-after-switch"})
	afterSwitchID := str(afterSwitch, "id")
	expectedMu.Lock()
	expectedSet["co-after-switch"]++
	expectedMu.Unlock()
	wsClient.waitFor(t, "event written on sB after reconnect", func(m obj) bool {
		return m["issue_id"] == afterSwitchID && m["kind"] == "issue.created"
	})

	// Use the pre-switch upload and download links through the proxy (now hitting sB).
	upFile := postRawUpload(t, preUploadURL, upContent)
	same(t, "pre-switch upload content via sB", string(admin.send(t, "GET", "/files/"+str(upFile, "id"), nil).want(t, 200).body), upContent)

	headReq, err := http.NewRequest(http.MethodHead, preDownloadURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	headResp, err := httpClient.Do(headReq)
	if err != nil {
		t.Fatal(err)
	}
	headResp.Body.Close()
	same(t, "HEAD pre-switch download on sB", headResp.StatusCode, http.StatusOK)

	dlReq, err := http.NewRequest(http.MethodGet, preDownloadURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	dlResp, err := httpClient.Do(dlReq)
	if err != nil {
		t.Fatal(err)
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	same(t, "GET pre-switch download status on sB", dlResp.StatusCode, http.StatusOK)
	same(t, "GET pre-switch download body on sB", string(dlBytes), dlContent)

	dlAgainReq, err := http.NewRequest(http.MethodGet, preDownloadURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	dlAgainResp, err := httpClient.Do(dlAgainReq)
	if err != nil {
		t.Fatal(err)
	}
	dlAgainResp.Body.Close()
	same(t, "second GET pre-switch download status on sB", dlAgainResp.StatusCode, http.StatusGone)

	// Roll back to sA while sA is still running.
	assertReady(t, sA)
	onGreen := rawObject(t, admin, "POST", "/projects/"+projID+"/issues", obj{"title": "co-before-rollback"})
	_ = onGreen
	expectedMu.Lock()
	expectedSet["co-before-rollback"]++
	expectedMu.Unlock()

	sAHitsBeforeRollback := proxy.count(sA.url)
	proxy.setActive(sA.url)
	wsClient.waitClosed(t, "rollback to sA")
	wsClient = openLive()
	if got := listAllTitles(); got["co-before-rollback"] != 1 {
		t.Fatalf("after rollback refetch on sA, co-before-rollback count = %d, want 1", got["co-before-rollback"])
	}
	afterRollback := rawObject(t, admin, "POST", "/projects/"+projID+"/issues", obj{"title": "co-after-rollback"})
	afterRollbackID := str(afterRollback, "id")
	expectedMu.Lock()
	expectedSet["co-after-rollback"]++
	expectedMu.Unlock()
	wsClient.waitFor(t, "event written on sA after rollback", func(m obj) bool {
		return m["issue_id"] == afterRollbackID && m["kind"] == "issue.created"
	})

	wBefore = writeCount.Load()
	rBefore = readCount.Load()
	waitCount(&writeCount, writeNotify, wBefore+3, "writes on sA after rollback")
	waitCount(&readCount, readNotify, rBefore+3, "reads on sA after rollback")
	if proxy.count(sA.url) <= sAHitsBeforeRollback {
		t.Fatalf("expected requests to hit sA after rollback (before=%d after=%d)", sAHitsBeforeRollback, proxy.count(sA.url))
	}

	// Open a runner poll and a wake poll against sA right before switching away and stopping sA.
	runnerPollDone := make(chan pollResult, 1)
	go func() {
		runnerPollDone <- postPoll(proxy.srv.URL, runnerToken, obj{"instance": "co-r1", "free": 1, "build_ready": false})
	}()
	waitPollOpen(t, runnerPollDone, "runner poll on sA", runnerOnline(t, admin, runnerID))

	wakePollDone := make(chan pollResult, 1)
	go func() {
		wakePollDone <- postWakePoll(proxy.srv.URL, wakeToken, obj{"session_id": "co-sess-1", "wait_seconds": 25})
	}()
	// The key counts as used only once a server handles the poll. A poll that is
	// still on its way when sA closes its port is refused, not ended.
	waitPollOpen(t, wakePollDone, "wake poll on sA", func() bool {
		return rawObject(t, admin, "GET", wakeKeyPath, nil)["last_used_at"] != nil
	})

	// Switch forward to sB again and stop sA.
	proxy.setActive(sB.url)
	wsClient.waitClosed(t, "final switch to sB")
	proxy.waitDrained(t, sA.url, 1, 1)
	sA.stop()

	// Both long polls held open on sA must return 200 empty cleanly on shutdown.
	select {
	case res := <-runnerPollDone:
		if res.err != nil || res.status != http.StatusOK {
			t.Fatalf("runner poll on stopping sA: status=%d err=%v body=%s", res.status, res.err, res.body)
		}
	case <-t.Context().Done():
		t.Fatal("runner poll on sA did not end when sA stopped")
	}
	select {
	case res := <-wakePollDone:
		if res.err != nil || res.status != http.StatusOK {
			t.Fatalf("wake poll on stopping sA: status=%d err=%v body=%s", res.status, res.err, res.body)
		}
		var wakeBody obj
		if err := json.Unmarshal(res.body, &wakeBody); err != nil {
			t.Fatalf("wake poll returned invalid JSON: %v (%s)", err, res.body)
		}
		if len(objects(wakeBody["items"])) != 0 {
			t.Fatalf("wake poll on stopping sA returned unexpected items: %v", wakeBody["items"])
		}
	case <-t.Context().Done():
		t.Fatal("wake poll on sA did not end when sA stopped")
	}

	// sB takes over background work immediately after sA releases the lock.
	waitForLog(t, sB, "running background work")

	// Re-open the runner poll on sB and confirm sB wakes it.
	runnerPollB := make(chan pollResult, 1)
	go func() {
		runnerPollB <- postPoll(proxy.srv.URL, runnerToken, obj{"instance": "co-r1", "free": 1, "build_ready": false})
	}()
	waitPollOpen(t, runnerPollB, "runner poll on sB", runnerOnline(t, admin, runnerID))
	check := rawObject(t, admin, "POST", "/runners/"+runnerID+"/check", nil)
	pollB := <-runnerPollB
	if pollB.err != nil || pollB.status != http.StatusOK || !strings.Contains(string(pollB.body), str(check, "check_request_id")) {
		t.Fatalf("runner poll on sB failed: status=%d err=%v body=%s", pollB.status, pollB.err, pollB.body)
	}

	wBefore = writeCount.Load()
	rBefore = readCount.Load()
	waitCount(&writeCount, writeNotify, wBefore+5, "writes on sB after sA stopped")
	waitCount(&readCount, readNotify, rBefore+5, "reads on sB after sA stopped")

	close(stopTraffic)
	trafficWG.Wait()

	// Final browser reconnect refetch sees every written issue exactly once.
	_ = openLive()
	gotTitles := listAllTitles()
	expectedMu.Lock()
	defer expectedMu.Unlock()
	if len(gotTitles) != len(expectedSet) {
		t.Errorf("issue count mismatch: got %d, want %d", len(gotTitles), len(expectedSet))
	}
	for title, want := range expectedSet {
		if gotTitles[title] != want {
			t.Errorf("issue %q count = %d, want %d", title, gotTitles[title], want)
		}
	}
	for title, got := range gotTitles {
		if expectedSet[title] != got {
			t.Errorf("unexpected or duplicate issue %q: got %d, want %d", title, got, expectedSet[title])
		}
	}
	if gotTitles["co-between-switch"] != 1 || betweenID == "" {
		t.Errorf("event written between disconnect and reconnect missing: %q", betweenID)
	}

	failMu.Lock()
	defer failMu.Unlock()
	if len(failures) > 0 {
		t.Fatalf("requests failed during change-over: %v", failures)
	}
	if errs := proxy.errors(); len(errs) > 0 {
		t.Fatalf("proxy recorded errors during change-over: %v", errs)
	}
	if proxy.count(sA.url) == 0 || proxy.count(sB.url) == 0 {
		t.Fatalf("expected traffic on both servers: sA=%d sB=%d", proxy.count(sA.url), proxy.count(sB.url))
	}
}

func postRawUpload(t *testing.T, uploadURL, content string) obj {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, uploadURL, strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s: status %d (%s), want 200", uploadURL, resp.StatusCode, raw)
	}
	var out obj
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("POST %s: invalid JSON: %v (%s)", uploadURL, err, raw)
	}
	return out
}

func postWakePoll(baseURL, token string, body obj) pollResult {
	raw, err := json.Marshal(body)
	if err != nil {
		return pollResult{err: err}
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/v1/wake/poll", bytes.NewReader(raw))
	if err != nil {
		return pollResult{err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Forwarded-For", "10.99.99.2")
	resp, err := httpClient.Do(req)
	if err != nil {
		return pollResult{err: err}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return pollResult{status: resp.StatusCode, body: data, err: err}
}
