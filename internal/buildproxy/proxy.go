package buildproxy

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/webhook"
)

const (
	// ControlProtocol is the version spoken on the build-proxy control unix socket.
	ControlProtocol = 1
	// DefaultControlSocket is the default unix socket path shared with the runner container.
	DefaultControlSocket = "/run/kura-proxy/proxy.sock"
	// DefaultListenAddr is the default HTTP/CONNECT listen address inside the internal network.
	DefaultListenAddr = ":3128"

	msgHealth     = "health"
	msgRegister   = "register"
	msgUnregister = "unregister"

	defaultSessionTTL  = 60 * time.Minute
	maxSessionTTL      = 65 * time.Minute
	defaultDialTimeout = 15 * time.Second
	dnsTimeout         = 5 * time.Second
	maxConcurrentConns = 256
	copyBufSize        = 32 << 10
	sweepInterval      = 30 * time.Second
)

// ControlMsg is sent over the private unix control socket between runner and build-proxy.
type ControlMsg struct {
	Type     string   `json:"type"`
	Protocol int      `json:"protocol,omitempty"`
	OK       bool     `json:"ok,omitempty"`
	Error    string   `json:"error,omitempty"`
	ID       string   `json:"id,omitempty"`
	User     string   `json:"user,omitempty"`
	Pass     string   `json:"pass,omitempty"`
	AllowAll bool     `json:"allow_all,omitempty"`
	Hosts    []string `json:"hosts,omitempty"`
	TTLSec   int      `json:"ttl_sec,omitempty"`
	Blocked  []string `json:"blocked,omitempty"`
}

// Resolver resolves host names to IP addresses.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Options configures a build-proxy server.
type Options struct {
	ListenAddr    string
	ControlSocket string
	Log           *slog.Logger
	Resolver      Resolver
	DialContext   func(ctx context.Context, network, address string) (net.Conn, error)
	Now           func() time.Time
	Ready         chan struct{}
	// AllowPrivate is reserved strictly for loopback unit tests with fake upstreams.
	AllowPrivate bool
}

// Server serves HTTP/CONNECT forwarding and a unix control socket for per-build sessions.
type Server struct {
	listenAddr   string
	controlSock  string
	log          *slog.Logger
	resolver     Resolver
	dialFn       func(ctx context.Context, network, address string) (net.Conn, error)
	now          func() time.Time
	ready        chan struct{}
	allowPrivate bool

	mu       sync.Mutex
	sessions map[string]*session

	sem     chan struct{}
	bufPool sync.Pool
	wg      sync.WaitGroup

	boundAddr string
	addrMu    sync.RWMutex
}

type session struct {
	id        string
	user      []byte
	pass      []byte
	allowAll  bool
	hosts     []string
	expiresAt time.Time

	ctx    context.Context
	cancel context.CancelFunc

	mu           sync.Mutex
	blocked      map[string]bool
	blockedOrder []string
	conns        map[net.Conn]struct{}
	closed       bool
}

func (s *session) recordBlocked(host string) {
	clean := SanitizeHost(host)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.blocked[clean] || len(s.blockedOrder) >= MaxBlockedHosts {
		return
	}
	s.blocked[clean] = true
	s.blockedOrder = append(s.blockedOrder, clean)
}

func (s *session) trackConn(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.conns[c] = struct{}{}
	return true
}

func (s *session) untrackConn(c net.Conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
}

func (s *session) closeAndBlocked() []string {
	s.mu.Lock()
	s.closed = true
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	clear(s.conns)
	out := append([]string(nil), s.blockedOrder...)
	s.mu.Unlock()
	s.cancel()
	for _, c := range conns {
		_ = c.Close()
	}
	return out
}

// New creates a build-proxy server.
func New(opts Options) (*Server, error) {
	if opts.ListenAddr == "" {
		opts.ListenAddr = DefaultListenAddr
	}
	if opts.ControlSocket == "" {
		opts.ControlSocket = DefaultControlSocket
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opts.Resolver == nil {
		opts.Resolver = net.DefaultResolver
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	dialFn := opts.DialContext
	if dialFn == nil {
		dialer := &net.Dialer{Timeout: defaultDialTimeout}
		if !opts.AllowPrivate {
			dialer.Control = func(_, address string, _ syscall.RawConn) error {
				ap, err := netip.ParseAddrPort(address)
				if err != nil || webhook.IsBlockedIP(ap.Addr()) {
					return webhook.ErrBlockedAddress
				}
				return nil
			}
		}
		dialFn = dialer.DialContext
	}
	s := &Server{
		listenAddr:   opts.ListenAddr,
		controlSock:  opts.ControlSocket,
		log:          opts.Log,
		resolver:     opts.Resolver,
		dialFn:       dialFn,
		now:          opts.Now,
		ready:        opts.Ready,
		allowPrivate: opts.AllowPrivate,
		sessions:     map[string]*session{},
		sem:          make(chan struct{}, maxConcurrentConns),
	}
	s.bufPool.New = func() any {
		b := make([]byte, copyBufSize)
		return &b
	}
	return s, nil
}

// Addr returns the bound proxy TCP listen address once Run starts.
func (s *Server) Addr() string {
	s.addrMu.RLock()
	defer s.addrMu.RUnlock()
	return s.boundAddr
}

// Run starts the HTTP/CONNECT proxy listener and control unix socket until ctx is canceled.
func (s *Server) Run(ctx context.Context) error {
	if !platformSupported {
		return errors.New("build proxy is not supported on Windows yet")
	}
	sockDir := filepath.Dir(s.controlSock)
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", sockDir, err)
	}
	if st, err := os.Lstat(sockDir); err != nil {
		return err
	} else if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return fmt.Errorf("%s must be a real directory", sockDir)
	}
	if st, err := os.Lstat(s.controlSock); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("socket path %s is a symlink", s.controlSock)
		}
		if err := os.Remove(s.controlSock); err != nil {
			return fmt.Errorf("remove stale socket: %w", err)
		}
	}

	restoreUmask := setSocketUmask()
	ctrlLn, err := net.Listen("unix", s.controlSock)
	restoreUmask()
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.controlSock, err)
	}
	if err := os.Chmod(s.controlSock, 0o600); err != nil {
		_ = ctrlLn.Close()
		_ = os.Remove(s.controlSock)
		return err
	}
	defer func() {
		_ = ctrlLn.Close()
		_ = os.Remove(s.controlSock)
	}()

	httpLn, err := net.Listen("tcp", s.listenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.listenAddr, err)
	}
	s.addrMu.Lock()
	s.boundAddr = httpLn.Addr().String()
	s.addrMu.Unlock()

	srv := &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       30 * time.Second,
		ErrorLog:          slog.NewLogLogger(slog.NewTextHandler(io.Discard, nil), slog.LevelError),
	}

	if s.ready != nil {
		close(s.ready)
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.sweepLoop(ctx)
	}()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.serveControl(ctx, ctrlLn)
	}()

	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(httpLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	s.log.Info("build proxy listening", "addr", s.Addr(), "control", s.controlSock)

	var retErr error
	select {
	case <-ctx.Done():
	case err := <-errCh:
		retErr = err
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = srv.Shutdown(shutdownCtx)
	cancel()
	_ = ctrlLn.Close()
	s.closeAllSessions()
	s.wg.Wait()
	return retErr
}

func (s *Server) serveControl(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			s.log.Warn("control accept failed", "err", err)
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			s.handleControl(conn)
		}()
	}
}

func (s *Server) handleControl(conn net.Conn) {
	var msg ControlMsg
	if err := buildproto.ReadFrame(conn, &msg); err != nil {
		if !errors.Is(err, io.EOF) {
			_ = buildproto.WriteFrame(conn, ControlMsg{Error: err.Error()})
		}
		return
	}
	switch msg.Type {
	case msgHealth:
		_ = buildproto.WriteFrame(conn, ControlMsg{Type: msgHealth, Protocol: ControlProtocol, OK: true})
	case msgRegister:
		if err := s.register(msg); err != nil {
			_ = buildproto.WriteFrame(conn, ControlMsg{Type: msgRegister, Error: err.Error()})
			return
		}
		_ = buildproto.WriteFrame(conn, ControlMsg{Type: msgRegister, Protocol: ControlProtocol, OK: true})
	case msgUnregister:
		blocked := s.unregister(msg.ID)
		_ = buildproto.WriteFrame(conn, ControlMsg{Type: msgUnregister, Protocol: ControlProtocol, OK: true, Blocked: blocked})
	default:
		_ = buildproto.WriteFrame(conn, ControlMsg{Error: "unknown control message"})
	}
}

func (s *Server) register(msg ControlMsg) error {
	if msg.ID == "" || len(msg.ID) > 128 {
		return errors.New("invalid build id")
	}
	if len(msg.User) < 16 || len(msg.Pass) < 16 || len(msg.User) > 128 || len(msg.Pass) > 128 {
		return errors.New("invalid proxy credentials")
	}
	var allowed []string
	if !msg.AllowAll {
		custom, err := ValidateHosts(msg.Hosts)
		if err != nil {
			return err
		}
		allowed = AllowedHosts(custom)
	}
	ttl := defaultSessionTTL
	if msg.TTLSec > 0 {
		ttl = time.Duration(msg.TTLSec) * time.Second
		if ttl > maxSessionTTL {
			ttl = maxSessionTTL
		}
	}
	sctx, cancel := context.WithCancel(context.Background())
	sess := &session{
		id:        msg.ID,
		user:      []byte(msg.User),
		pass:      []byte(msg.Pass),
		allowAll:  msg.AllowAll,
		hosts:     allowed,
		expiresAt: s.now().Add(ttl),
		ctx:       sctx,
		cancel:    cancel,
		blocked:   map[string]bool{},
		conns:     map[net.Conn]struct{}{},
	}
	s.mu.Lock()
	if old := s.sessions[msg.ID]; old != nil && subtle.ConstantTimeCompare(old.user, sess.user)&subtle.ConstantTimeCompare(old.pass, sess.pass) == 1 {
		// The same session asks for more time. Its rights stay as they were registered.
		old.expiresAt = sess.expiresAt
		s.mu.Unlock()
		cancel()
		return nil
	}
	if old := s.sessions[msg.ID]; old != nil {
		delete(s.sessions, msg.ID)
		go old.closeAndBlocked()
	}
	s.sessions[msg.ID] = sess
	s.mu.Unlock()
	return nil
}

func (s *Server) unregister(id string) []string {
	s.mu.Lock()
	sess := s.sessions[id]
	if sess != nil {
		delete(s.sessions, id)
	}
	s.mu.Unlock()
	if sess == nil {
		return nil
	}
	return sess.closeAndBlocked()
}

func (s *Server) closeAllSessions() {
	s.mu.Lock()
	all := make([]*session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		all = append(all, sess)
	}
	clear(s.sessions)
	s.mu.Unlock()
	for _, sess := range all {
		sess.closeAndBlocked()
	}
}

func (s *Server) sweepLoop(ctx context.Context) {
	tick := time.NewTicker(sweepInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			now := s.now()
			var expired []*session
			s.mu.Lock()
			for id, sess := range s.sessions {
				if now.After(sess.expiresAt) {
					expired = append(expired, sess)
					delete(s.sessions, id)
				}
			}
			s.mu.Unlock()
			for _, sess := range expired {
				sess.closeAndBlocked()
			}
		}
	}
}

func (s *Server) authenticate(header string) *session {
	user, pass, ok := parseBasicAuth(header)
	if !ok {
		return nil
	}
	now := s.now()
	uBytes := []byte(user)
	pBytes := []byte(pass)
	var matched *session
	s.mu.Lock()
	for _, sess := range s.sessions {
		uOK := subtle.ConstantTimeCompare(sess.user, uBytes)
		pOK := subtle.ConstantTimeCompare(sess.pass, pBytes)
		if uOK&pOK == 1 && !now.After(sess.expiresAt) {
			matched = sess
		}
	}
	s.mu.Unlock()
	return matched
}

func parseBasicAuth(auth string) (user, pass string, ok bool) {
	prefix, enc, found := strings.Cut(auth, " ")
	if !found || !strings.EqualFold(prefix, "Basic") {
		return "", "", false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(enc))
	if err != nil {
		return "", "", false
	}
	u, p, found := strings.Cut(string(raw), ":")
	if !found || u == "" || p == "" {
		return "", "", false
	}
	return u, p, true
}

// ServeHTTP handles both CONNECT tunnels and plain HTTP proxy requests.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sess := s.authenticate(r.Header.Get("Proxy-Authorization"))
	if sess == nil {
		w.Header().Set("Proxy-Authenticate", `Basic realm="kura-build-proxy"`)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusProxyAuthRequired)
		_, _ = io.WriteString(w, "build-proxy: proxy authentication required\n")
		return
	}

	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	default:
		http.Error(w, "build-proxy: too many connections", http.StatusServiceUnavailable)
		return
	}

	if r.Method == http.MethodConnect {
		s.handleConnect(w, r, sess)
		return
	}
	s.handleHTTP(w, r, sess)
}

func (s *Server) checkTarget(ctx context.Context, sess *session, host string, port int) ([]netip.Addr, int, string) {
	if port != 80 && port != 443 {
		label := SanitizeHost(host) + ":" + strconv.Itoa(port)
		sess.recordBlocked(label)
		return nil, http.StatusForbidden, FormatRefused(label)
	}
	clean := normalizeTargetHost(host)
	if clean == "" {
		return nil, http.StatusBadRequest, "build-proxy: invalid host"
	}
	if !sess.allowAll && !HostAllowed(clean, port, sess.hosts) {
		sess.recordBlocked(clean)
		return nil, http.StatusForbidden, FormatRefused(clean)
	}
	ips, err := s.resolveAllowedIPs(ctx, clean)
	if err != nil {
		if errors.Is(err, webhook.ErrBlockedAddress) {
			sess.recordBlocked(clean)
			return nil, http.StatusForbidden, FormatRefused(clean)
		}
		return nil, http.StatusBadGateway, "build-proxy: could not resolve " + SanitizeHost(clean)
	}
	return ips, 0, ""
}

func (s *Server) resolveAllowedIPs(ctx context.Context, host string) ([]netip.Addr, error) {
	if !s.allowPrivate && (host == "localhost" || strings.HasSuffix(host, ".localhost")) {
		return nil, webhook.ErrBlockedAddress
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !s.allowPrivate && webhook.IsBlockedIP(ip) {
			return nil, webhook.ErrBlockedAddress
		}
		return []netip.Addr{ip.Unmap()}, nil
	}
	dctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	addrs, err := s.resolver.LookupNetIP(dctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, errors.New("no addresses returned")
	}
	out := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		if !s.allowPrivate && webhook.IsBlockedIP(a) {
			return nil, webhook.ErrBlockedAddress
		}
		out = append(out, a.Unmap())
	}
	return out, nil
}

func (s *Server) dialValidated(ctx context.Context, ips []netip.Addr, port int) (net.Conn, error) {
	p := strconv.Itoa(port)
	var lastErr error
	for _, ip := range ips {
		c, err := s.dialFn(ctx, "tcp", net.JoinHostPort(ip.String(), p))
		if err == nil {
			return c, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no reachable address")
	}
	return nil, lastErr
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request, sess *session) {
	target := r.Host
	if target == "" {
		target = r.RequestURI
	}
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		http.Error(w, "build-proxy: invalid CONNECT target", http.StatusBadRequest)
		return
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		http.Error(w, "build-proxy: invalid CONNECT port", http.StatusBadRequest)
		return
	}
	dctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		select {
		case <-sess.ctx.Done():
			cancel()
		case <-dctx.Done():
		}
	}()

	ips, status, msg := s.checkTarget(dctx, sess, host, port)
	if status != 0 {
		writePlainError(w, status, msg)
		return
	}
	upstream, err := s.dialValidated(dctx, ips, port)
	if err != nil {
		writePlainError(w, http.StatusBadGateway, "build-proxy: upstream dial failed for "+SanitizeHost(host))
		return
	}
	if !sess.trackConn(upstream) {
		_ = upstream.Close()
		writePlainError(w, http.StatusProxyAuthRequired, "build-proxy: build session ended")
		return
	}
	defer func() {
		sess.untrackConn(upstream)
		_ = upstream.Close()
	}()

	hj, ok := w.(http.Hijacker)
	if !ok {
		writePlainError(w, http.StatusInternalServerError, "build-proxy: hijack unsupported")
		return
	}
	client, buf, err := hj.Hijack()
	if err != nil {
		return
	}
	if !sess.trackConn(client) {
		_ = client.Close()
		return
	}
	defer func() {
		sess.untrackConn(client)
		_ = client.Close()
	}()

	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	s.relay(client, buf.Reader, upstream)
}

func (s *Server) relay(client net.Conn, clientReader io.Reader, upstream net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	copyHalf := func(dst net.Conn, src io.Reader, closeOnErr net.Conn) {
		defer wg.Done()
		bp := s.bufPool.Get().(*[]byte)
		defer s.bufPool.Put(bp)
		_, err := io.CopyBuffer(dst, src, *bp)
		if err != nil {
			_ = closeOnErr.Close()
			_ = dst.Close()
			return
		}
		if tc, ok := dst.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		} else {
			_ = dst.Close()
		}
	}
	go copyHalf(upstream, clientReader, client)
	go copyHalf(client, upstream, upstream)
	wg.Wait()
}

func (s *Server) handleHTTP(w http.ResponseWriter, r *http.Request, sess *session) {
	if !r.URL.IsAbs() || r.URL.Hostname() == "" {
		writePlainError(w, http.StatusBadRequest, "build-proxy: absolute HTTP URL required")
		return
	}
	if r.URL.Scheme != "http" {
		writePlainError(w, http.StatusForbidden, "build-proxy: only http scheme is supported without CONNECT")
		return
	}
	if r.URL.User != nil {
		writePlainError(w, http.StatusBadRequest, "build-proxy: URL credentials are not allowed")
		return
	}
	port := 80
	if ps := r.URL.Port(); ps != "" {
		p, err := strconv.Atoi(ps)
		if err != nil || p < 1 || p > 65535 {
			writePlainError(w, http.StatusBadRequest, "build-proxy: invalid port")
			return
		}
		port = p
	}

	dctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		select {
		case <-sess.ctx.Done():
			cancel()
		case <-dctx.Done():
		}
	}()

	ips, status, msg := s.checkTarget(dctx, sess, r.URL.Hostname(), port)
	if status != 0 {
		writePlainError(w, status, msg)
		return
	}

	outReq := r.Clone(dctx)
	outReq.RequestURI = ""
	outReq.Host = r.URL.Host
	stripHopHeaders(outReq.Header)
	outReq.Header.Del("Proxy-Authorization")
	outReq.Header.Del("Proxy-Connection")

	var connMu sync.Mutex
	var tracked []net.Conn
	defer func() {
		connMu.Lock()
		defer connMu.Unlock()
		for _, c := range tracked {
			sess.untrackConn(c)
			_ = c.Close()
		}
	}()

	tr := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			c, err := s.dialValidated(ctx, ips, port)
			if err != nil {
				return nil, err
			}
			if !sess.trackConn(c) {
				_ = c.Close()
				return nil, errors.New("session ended")
			}
			connMu.Lock()
			tracked = append(tracked, c)
			connMu.Unlock()
			return c, nil
		},
	}
	// RoundTrip never follows redirects; the client receives 3xx and re-enters the proxy.
	resp, err := tr.RoundTrip(outReq)
	if err != nil {
		writePlainError(w, http.StatusBadGateway, "build-proxy: upstream request failed for "+SanitizeHost(r.URL.Hostname()))
		return
	}
	defer resp.Body.Close()

	stripHopHeaders(resp.Header)
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	bp := s.bufPool.Get().(*[]byte)
	defer s.bufPool.Put(bp)
	_, _ = io.CopyBuffer(w, resp.Body, *bp)
}

var hopHeaders = []string{
	"Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Te",
	"Trailer",
	"Transfer-Encoding",
	"Upgrade",
}

func stripHopHeaders(h http.Header) {
	for _, connVal := range h.Values("Connection") {
		for _, f := range strings.Split(connVal, ",") {
			if name := strings.TrimSpace(f); name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range hopHeaders {
		h.Del(name)
	}
}

func writePlainError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Connection", "close")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, msg+"\n")
}
