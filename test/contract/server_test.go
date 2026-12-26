package contract

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

// server is one running Kura. Each world has one; tests that need another
// configuration or an unused database start their own.
type server struct {
	url    string // without a trailing slash
	dir    string // working folder, with the data folder in it
	cmd    *exec.Cmd
	exited chan struct{}
	log    *tailLog
	drop   func() // removes its PostgreSQL database
	once   sync.Once
}

// tailLog keeps the last lines the server wrote, for failure messages, and all
// lines that are not about a request, for tests that wait for one of them.
type tailLog struct {
	mu     sync.Mutex
	text   []byte
	line   []byte // the unfinished last line
	events []string
	more   chan struct{} // closed when events grows
}

func (l *tailLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if bytes.Contains(p, []byte("DATA RACE")) || bytes.Contains(p, []byte("goroutine ")) {
		broken.Store(true)
		os.Stderr.Write(p)
	}
	l.text = append(l.text, p...)
	if len(l.text) > 64<<10 {
		l.text = append([]byte(nil), l.text[len(l.text)-32<<10:]...)
	}
	l.line = append(l.line, p...)
	for {
		end := bytes.IndexByte(l.line, '\n')
		if end < 0 {
			return len(p), nil
		}
		if line := string(l.line[:end]); !strings.Contains(line, " msg=request ") {
			l.events = append(l.events, line)
			if l.more != nil {
				close(l.more)
				l.more = nil
			}
		}
		l.line = l.line[end+1:]
	}
}

// wrote says whether a line that is not about a request contains text. When
// not, the channel closes with the next such line.
func (l *tailLog) wrote(text string) (bool, <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if slices.ContainsFunc(l.events, func(line string) bool { return strings.Contains(line, text) }) {
		return true, nil
	}
	if l.more == nil {
		l.more = make(chan struct{})
	}
	return false, l.more
}

func (l *tailLog) tail(lines int) string {
	if l == nil {
		return "(no log, the server was not started by the suite)"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	all := strings.Split(strings.TrimSpace(string(l.text)), "\n")
	return strings.Join(all[max(0, len(all)-lines):], "\n")
}

var (
	tempRoot string
	// started holds all servers, so that none outlives the suite.
	startedMu sync.Mutex
	started   []*server
	// broken is set when a server logs a panic or, built with -race, a data race.
	broken atomic.Bool
)

func TestMain(m *testing.M) {
	var err error
	if tempRoot, err = os.MkdirTemp("", "kura-contract-"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	var stopped sync.WaitGroup
	for _, s := range started {
		stopped.Go(s.stop)
	}
	stopped.Wait()
	os.RemoveAll(tempRoot)
	if broken.Load() {
		fmt.Fprintln(os.Stderr, "a server logged a panic or a data race, see above")
		code = max(code, 1)
	}
	os.Exit(code)
}

// kuraBinary is KURA_CONTRACT_BINARY, or else ./cmd/kura built once.
var kuraBinary = sync.OnceValues(func() (string, error) {
	if path := os.Getenv("KURA_CONTRACT_BINARY"); path != "" {
		return filepath.Abs(path)
	}
	path := filepath.Join(tempRoot, "kura")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", path, "./cmd/kura")
	cmd.Dir = filepath.Join("..", "..")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("go build ./cmd/kura: %w\n%s", err, out)
	}
	return path, nil
})

// listen takes the first free port from KURA_CONTRACT_PORT on, or from 20000.
// Systems give the ports above 32768 to anybody who opens a connection, and a
// server binds its port only after listen has tried it. The UDP port of the same
// number marks it as taken until the suite ends, also for a second suite.
func listen() (net.Listener, error) {
	first, err := strconv.Atoi(os.Getenv("KURA_CONTRACT_PORT"))
	if err != nil {
		first = 20000
	}
	for port := first; port < first+1000; port++ {
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		var mark net.PacketConn
		if mark, err = net.ListenPacket("udp", addr); err != nil {
			continue
		}
		var l net.Listener
		if l, err = net.Listen("tcp", addr); err == nil {
			marksMu.Lock()
			marks = append(marks, mark)
			marksMu.Unlock()
			return l, nil
		}
		mark.Close()
	}
	return nil, err
}

// marks keeps the UDP ports of listen open.
var (
	marksMu sync.Mutex
	marks   []net.PacketConn
)

// database makes an empty PostgreSQL database when the suite runs on that. For
// SQLite the URL is empty.
func database() (url string, drop func(), err error) {
	if os.Getenv("KURA_CONTRACT") != "postgres" {
		return "", func() {}, nil
	}
	u, err := neturl.Parse(os.Getenv("KURA_TEST_POSTGRES_URL"))
	if err != nil {
		return "", nil, err
	}
	name := "kura_contract_" + strings.ToLower(letters(12))
	u.Path = "/" + name
	drop = func() {
		if err := onPostgres("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)"); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	return u.String(), drop, onPostgres("CREATE DATABASE " + name)
}

// onPostgres keeps no connection: a server has a hundred, and each Kura of the
// suite needs some.
func onPostgres(statement string) error {
	ctx := context.Background()
	db, err := store.Open(ctx, os.Getenv("KURA_TEST_POSTGRES_URL"), "")
	if err != nil {
		return err
	}
	defer db.Close()
	return db.Q().Exec(ctx, statement)
}

func serverEnv(addr, baseURL, dir, db string, env map[string]string) []string {
	settings := map[string]string{
		"KURA_ADDR":                   addr,
		"KURA_DATA_DIR":               filepath.Join(dir, "data"),
		"KURA_BASE_URL":               baseURL,
		"KURA_DATABASE_URL":           db,
		"KURA_ALLOW_PRIVATE_WEBHOOKS": "true",
		// Every client of the suite has an address of its own, because sign-in
		// and registration are limited by address.
		"KURA_TRUST_PROXY": "true",
		"TZ":               storetest.Zone,
		// Nothing leaves this machine: only 127.0.0.1 is reached without a proxy,
		// and nobody listens where this one should be. Webhooks never use a proxy,
		// so tests give them an address on 127.0.0.1.
		"HTTP_PROXY":  "http://127.0.0.1:9",
		"HTTPS_PROXY": "http://127.0.0.1:9",
	}
	for k, v := range env {
		settings[k] = v
	}
	// Settings of the person running the suite must not reach the server.
	var out []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "KURA_") {
			out = append(out, kv)
		}
	}
	for k, v := range settings {
		out = append(out, k+"="+v)
	}
	return out
}

func startServer(env map[string]string) (*server, error) {
	bin, err := kuraBinary()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(tempRoot, "data-")
	if err != nil {
		return nil, err
	}
	db, drop, err := database()
	if err != nil {
		return nil, err
	}
	return startBinary(bin, dir, db, drop, env)
}

func startBinary(bin, dir, db string, drop func(), env map[string]string) (*server, error) {
	l, err := listen()
	if err != nil {
		return nil, err
	}
	addr := l.Addr().String()
	l.Close()

	s := &server{url: "http://" + addr, dir: dir, log: &tailLog{}, exited: make(chan struct{}), drop: drop}
	s.cmd = exec.Command(bin, "serve")
	s.cmd.Dir = dir
	s.cmd.Stdout, s.cmd.Stderr = s.log, s.log
	s.cmd.Env = serverEnv(addr, s.url, dir, db, env)
	if err := s.cmd.Start(); err != nil {
		return nil, err
	}
	startedMu.Lock()
	started = append(started, s)
	startedMu.Unlock()
	go func() {
		s.cmd.Wait()
		close(s.exited)
	}()

	deadline := time.Now().Add(30 * time.Second)
	client := &http.Client{Timeout: 2 * time.Second}
	for {
		resp, err := client.Get(s.url + "/api/v1/instance")
		if err == nil {
			resp.Body.Close()
			return s, nil
		}
		select {
		case <-s.exited:
			return nil, fmt.Errorf("kura serve stopped at once:\n%s", s.log.tail(30))
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			s.stop()
			return nil, fmt.Errorf("kura serve did not answer within 30 seconds: %v\n%s", err, s.log.tail(30))
		}
	}
}

func (s *server) stop() {
	s.once.Do(func() {
		defer s.drop()
		s.cmd.Process.Signal(os.Interrupt)
		select {
		case <-s.exited:
		case <-time.After(5 * time.Second):
			s.cmd.Process.Kill()
			<-s.exited
		}
	})
}

// needServer skips tests that start Kura unless KURA_CONTRACT names a database.
func needServer(t *testing.T) {
	t.Helper()
	switch os.Getenv("KURA_CONTRACT") {
	case "":
		t.Skip("set KURA_CONTRACT to sqlite or postgres to run this against a server")
	case "postgres":
		if os.Getenv("KURA_TEST_POSTGRES_URL") == "" {
			t.Fatal("KURA_CONTRACT=postgres needs KURA_TEST_POSTGRES_URL")
		}
	case "sqlite":
	default:
		t.Fatal("KURA_CONTRACT must be sqlite or postgres")
	}
}

// ownServer starts a fresh server for one test.
func ownServer(t *testing.T, env map[string]string) *server {
	t.Helper()
	needServer(t)
	watchFlowCalls(t)
	s, err := startServer(env)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.stop)
	return s
}

// mailbox is a minimal SMTP server that keeps what it receives.
type mailbox struct {
	addr  string
	mails chan string
}

func newMailbox(t *testing.T) *mailbox {
	t.Helper()
	l, err := listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	box := &mailbox{addr: l.Addr().String(), mails: make(chan string, 20)}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go box.serve(conn)
		}
	}()
	return box
}

func (b *mailbox) serve(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	say := func(line string) { fmt.Fprintf(conn, "%s\r\n", line) }
	say("220 mail.example.com ready")
	var pending, data []byte
	inData := false
	buf := make([]byte, 4096)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return
		}
		pending = append(pending, buf[:n]...)
		for {
			line, rest, ok := bytes.Cut(pending, []byte("\r\n"))
			if !ok {
				break
			}
			pending = rest
			if inData {
				if string(line) == "." {
					inData = false
					select {
					case b.mails <- string(data):
					default:
					}
					data = nil
					say("250 ok")
					continue
				}
				data = append(append(data, line...), '\n')
				continue
			}
			verb, _, _ := strings.Cut(strings.ToUpper(string(line)), " ")
			switch verb {
			case "EHLO", "HELO":
				say("250 mail.example.com")
			case "DATA":
				inData = true
				say("354 go on")
			case "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}
}

// link waits for a mail to an address and returns the link in it that starts
// with prefix. Other mails are skipped.
func (b *mailbox) link(t *testing.T, to, prefix string) string {
	t.Helper()
	for deadline := time.After(20 * time.Second); ; {
		select {
		case m := <-b.mails:
			if link := linkIn(m, prefix); link != "" && strings.Contains(m, to) {
				return link
			}
		case <-deadline:
			t.Fatalf("no mail to %s with a link to %s arrived within 20 seconds", to, prefix)
		}
	}
}
