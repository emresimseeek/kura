package api

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/service"
)

const (
	sessionCookie = "kura_session"
	// maxJSON leaves room for the escaping of the longest allowed text.
	maxJSON = 2 << 20
	// maxPageJSON leaves room for JSON escaping of a 2 MB HTML page.
	maxPageJSON = 6 << 20
)

// exchange is one request with what the middleware learned about it.
type exchange struct {
	w         http.ResponseWriter
	ip, agent string
	actor     service.Actor
	runner    service.RunnerActor
	wake      service.WakeActor
}

type exchangeKey struct{}

func exchangeOf(ctx context.Context) *exchange {
	if x, ok := ctx.Value(exchangeKey{}).(*exchange); ok {
		return x
	}
	return &exchange{}
}

// ActorOf returns the caller. It has no UserID for requests without sign-in,
// which service methods refuse on their own.
func ActorOf(ctx context.Context) service.Actor { return exchangeOf(ctx).actor }

// RunnerOf returns the paired runner caller for /runner/* routes.
func RunnerOf(ctx context.Context) service.RunnerActor { return exchangeOf(ctx).runner }

// WakeOf returns the narrow wake caller for POST /wake/poll and POST /wake/wrote.
func WakeOf(ctx context.Context) service.WakeActor { return exchangeOf(ctx).wake }

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	// An answer that broke off, because the caller has gone, is not begun again.
	if w.status >= 200 {
		return
	}
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// logged writes one line per API request and turns panics into errors.
func (srv *Server) logged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		x := &exchange{w: sw, ip: srv.clientIP(r), agent: r.UserAgent()}
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				srv.s.Log.Error("panic", "path", safePath(r.URL.Path), "value", v, "stack", string(debug.Stack()))
				if sw.status == 0 {
					writeError(sw, http.StatusInternalServerError, "internal", "Something went wrong on the server")
				}
			}
			isTracked := isAPI(r.URL.Path) || strings.HasPrefix(r.URL.Path, "/oauth/")
			if isTracked && r.URL.Path != prefix+"/ready" && r.URL.Path != prefix+"/instance" {
				srv.health.record(sw.status)
			}
			if isTracked && !isQuietHealthCheck(r, sw.status) {
				srv.s.Log.Info("request", "method", r.Method, "path", safePath(r.URL.Path), "status", sw.status,
					"ms", time.Since(start).Milliseconds(), "user", x.actor.UserID, "ip", x.ip)
			}
		}()
		next.ServeHTTP(sw, r.WithContext(context.WithValue(r.Context(), exchangeKey{}, x)))
	})
}

func isQuietHealthCheck(r *http.Request, status int) bool {
	return status == http.StatusOK &&
		(r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		(r.URL.Path == prefix+"/instance" || r.URL.Path == prefix+"/ready") &&
		r.Header.Get("Authorization") == "" &&
		r.Header.Get("Cookie") == ""
}

func isMCP(path string) bool {
	return path == "/mcp" || strings.HasPrefix(path, "/mcp/")
}

func isAPI(path string) bool {
	return strings.HasPrefix(path, "/api/") || isMCP(path)
}

// safePath hides tokens that are part of a path. Queries are never logged.
func safePath(path string) string {
	for _, p := range []string{prefix + "/invitations/", prefix + "/calendar/", prefix + "/uploads/", prefix + "/downloads/", prefix + "/errors/", gitPath} {
		if strings.HasPrefix(path, p) {
			return p + "..."
		}
	}
	return path
}

// clientIP trusts X-Forwarded-For only behind a proxy, and then its last entry,
// which is the one the proxy itself added.
func (srv *Server) clientIP(r *http.Request) string {
	if srv.s.Cfg.TrustProxy {
		if values := r.Header.Values("X-Forwarded-For"); len(values) > 0 {
			last := values[len(values)-1]
			last = strings.TrimSpace(last[strings.LastIndexByte(last, ',')+1:])
			if net.ParseIP(last) != nil {
				return last
			}
			// Some proxies add the port.
			if addr, err := netip.ParseAddrPort(last); err == nil {
				return addr.Addr().String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// The editor and some components set inline styles; scripts come only from here. The
// one form that goes elsewhere creates an app at GitHub. frame-src allows only Kura's
// dedicated sandboxed HTML page route.
const baseContentPolicy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; " +
	"connect-src 'self'; media-src 'self'; manifest-src 'self'; form-action 'self' https://github.com; base-uri 'none'; frame-ancestors 'none'"

const (
	htmlPagePrefix       = prefix + "/html-pages/"
	publicHTMLPagePrefix = prefix + "/public/html-pages/"
	// htmlPagePolicy sandboxes HTML wiki pages even when opened directly in a tab.
	htmlPagePolicy = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
		"img-src data: blob:; font-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
)

func (srv *Server) contentPolicy() string {
	frameSrc := "'none'"
	if base := strings.TrimSuffix(srv.s.Cfg.BaseURL, "/"); base != "" {
		frameSrc = base + htmlPagePrefix + " " + base + publicHTMLPagePrefix
	}
	return baseContentPolicy + "; frame-src " + frameSrc
}

func isHTMLPage(path string) bool {
	return strings.HasPrefix(path, htmlPagePrefix) || strings.HasPrefix(path, publicHTMLPagePrefix)
}

func isPageJSONWrite(r *http.Request) bool {
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, prefix+"/spaces/") && strings.HasSuffix(r.URL.Path, "/pages") {
		return true
	}
	if r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, prefix+"/pages/") {
		rest := strings.TrimPrefix(r.URL.Path, prefix+"/pages/")
		return rest != "" && !strings.Contains(rest, "/")
	}
	return false
}

func (srv *Server) secured(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		if isHTMLPage(r.URL.Path) {
			h.Set("Content-Security-Policy", htmlPagePolicy)
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "SAMEORIGIN")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Cross-Origin-Opener-Policy", "same-origin")
			h.Set("Cross-Origin-Resource-Policy", "same-origin")
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
			if isPublicWikiPath(r.URL.Path) {
				h.Set("Cache-Control", "no-store")
				h.Set("X-Robots-Tag", "noindex")
			} else {
				h.Set("Cache-Control", "private, no-store")
			}
		} else {
			h.Set("Content-Security-Policy", srv.contentPolicy())
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "same-origin")
			h.Set("Cross-Origin-Opener-Policy", "same-origin")
			h.Set("Cross-Origin-Resource-Policy", "same-origin")
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
			if isAPI(r.URL.Path) {
				h.Set("Cache-Control", "no-store")
			}
			if isPublicReleaseNotesPath(r.URL.Path) || isPublicWikiPath(r.URL.Path) {
				h.Set("Cache-Control", "no-store")
				h.Set("X-Robots-Tag", "noindex")
			}
		}
		if strings.HasPrefix(srv.s.Cfg.BaseURL, "https://") {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// authenticated finds the caller of API requests and limits their bodies. An
// API key that does not work is refused; an expired session only means that
// nobody is signed in.
func (srv *Server) authenticated(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAPI(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if (r.URL.Path == prefix+"/wake/poll" || r.URL.Path == prefix+"/wake/wrote") && r.Method == http.MethodPost {
			// Only wake keys open /wake/poll and /wake/wrote; cookies, API keys, OAuth tokens, and runner tokens are rejected.
			header := r.Header.Get("Authorization")
			scheme, token, _ := strings.Cut(header, " ")
			if header == "" || !strings.EqualFold(scheme, "Bearer") {
				writeError(w, http.StatusUnauthorized, "unauthenticated", "Use Authorization: Bearer with a wake key")
				return
			}
			x := exchangeOf(r.Context())
			wa, err := srv.s.WakeKeyActor(r.Context(), strings.TrimSpace(token), x.ip)
			if err != nil {
				srv.writeFailure(w, err)
				return
			}
			x.wake = wa
			x.actor = service.Actor{Via: "wake", IP: x.ip}
			r.Body = http.MaxBytesReader(w, r.Body, maxWakeBody)
			next.ServeHTTP(w, r)
			return
		}
		if header := r.Header.Get("Authorization"); header != "" {
			if scheme, token, _ := strings.Cut(header, " "); strings.EqualFold(scheme, "Bearer") &&
				strings.HasPrefix(strings.TrimSpace(token), service.WakeKeyPrefix) {
				writeError(w, http.StatusUnauthorized, "bad_key", "This wake key can only call POST /api/v1/wake/poll and POST /api/v1/wake/wrote")
				return
			}
		}
		if isGitMessage(r.URL.Path) {
			// Whoever sends it is nobody here, whatever cookies or keys come along.
			r.Body = http.MaxBytesReader(w, r.Body, github.MaxMessage)
			next.ServeHTTP(w, r)
			return
		}
		if isErrorIngest(r.URL.Path) {
			// The error token in Authorization or the path is the right. Cookies and keys mean nothing here.
			r.Body = http.MaxBytesReader(w, r.Body, maxErrorRequestBytes)
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, prefix+"/uploads/") || strings.HasPrefix(r.URL.Path, prefix+"/downloads/") {
			// The token in the path is the right. Cookies and keys mean nothing here.
			limit := srv.s.Cfg.MaxUploadBytes + 1
			if strings.HasPrefix(r.URL.Path, prefix+"/downloads/") {
				limit = 0
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == prefix+"/runner/pair" {
			// Pairing uses a one-use code in the body; cookies and keys mean nothing here.
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
			next.ServeHTTP(w, r)
			return
		}
		if isPush(r.URL.Path) {
			srv.authenticatePush(next, w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, prefix+"/runner/") {
			// Only runner tokens open /runner/*; cookies and normal API keys are rejected.
			header := r.Header.Get("Authorization")
			scheme, token, _ := strings.Cut(header, " ")
			if header == "" || !strings.EqualFold(scheme, "Bearer") {
				writeError(w, http.StatusUnauthorized, "unauthenticated", "Use Authorization: Bearer with a runner token")
				return
			}
			x := exchangeOf(r.Context())
			ra, err := srv.s.RunnerActor(r.Context(), strings.TrimSpace(token), x.ip)
			if err != nil {
				srv.writeFailure(w, err)
				return
			}
			x.runner = ra
			x.actor = service.Actor{Via: "runner", IP: x.ip}
			limit := int64(maxJSON)
			if strings.HasSuffix(r.URL.Path, "/steps") {
				limit = maxRunnerStepsBytes
			} else if strings.HasSuffix(r.URL.Path, "/screenshot") {
				limit = maxRunnerScreenshotBytes
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			next.ServeHTTP(w, r)
			return
		}
		x := exchangeOf(r.Context())
		x.actor = service.Actor{Via: "web", IP: x.ip}
		if header := r.Header.Get("Authorization"); header != "" {
			scheme, token, _ := strings.Cut(header, " ")
			mcpReq := isMCP(r.URL.Path)
			if !strings.EqualFold(scheme, "Bearer") {
				if mcpReq {
					w.Header().Set("WWW-Authenticate", service.MCPChallenge(srv.s.Cfg.BaseURL, true))
				}
				writeError(w, http.StatusUnauthorized, "unauthenticated", "Use Authorization: Bearer with an API key")
				return
			}
			token = strings.TrimSpace(token)
			var (
				a   service.Actor
				err error
			)
			if mcpReq {
				if strings.HasPrefix(token, service.OAuthAccessPrefix) {
					a, err = srv.s.OAuthAccessActor(r.Context(), token, x.ip)
				} else {
					a, err = srv.s.KeyActor(r.Context(), token, "mcp", x.ip)
				}
			} else {
				a, err = srv.s.KeyActor(r.Context(), token, "api", x.ip)
			}
			if err != nil {
				if mcpReq {
					if status, _, _ := service.StatusOf(err); status == http.StatusUnauthorized {
						w.Header().Set("WWW-Authenticate", service.MCPChallenge(srv.s.Cfg.BaseURL, true))
					}
				}
				srv.writeFailure(w, err)
				return
			}
			x.actor = a
			x.actor.Program = service.ProgramOf(x.agent)
		} else {
			// Browsers attach the cookie to any request, so writes must come from our own pages.
			if err := srv.origins.Check(r); err != nil {
				writeError(w, http.StatusForbidden, "bad_origin", "This request came from another site")
				return
			}
			if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
				a, err := srv.s.SessionActor(r.Context(), c.Value, x.ip)
				if status, _, _ := service.StatusOf(err); err != nil && status != http.StatusUnauthorized {
					srv.writeFailure(w, err)
					return
				} else if err == nil {
					x.actor = a
					if r.Method != http.MethodGet && r.Method != http.MethodHead {
						r = r.WithContext(service.WithAction(r.Context()))
					}
				}
			}
		}
		x.actor.WorkspaceID = r.URL.Query().Get("workspace_id")
		limit := int64(maxJSON)
		if strings.HasPrefix(r.URL.Path, prefix+"/") && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			limit = srv.s.Cfg.MaxUploadBytes + 1<<20
			if strings.HasPrefix(r.URL.Path, prefix+"/workspaces/") && strings.HasSuffix(r.URL.Path, "/import") {
				limit = maxImportRequest
			} else if strings.HasPrefix(r.URL.Path, prefix+"/spaces/") && strings.HasSuffix(r.URL.Path, "/import") {
				limit = maxWikiZipRequest
			}
		} else if isPageJSONWrite(r) {
			limit = maxPageJSON
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		// The MCP server records the tools that a request calls.
		if x.actor.KeyID != "" && x.actor.Via == "api" {
			srv.recorded(next, w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// recorded notes what a request did for the owner of its API key.
func (srv *Server) recorded(next http.Handler, w http.ResponseWriter, r *http.Request) {
	x := exchangeOf(r.Context())
	r = r.WithContext(service.WithCall(r.Context()))
	answer := &answerWriter{statusWriter: statusWriter{ResponseWriter: w}}
	// Unless the handler comes back, it panicked.
	status := "internal"
	defer func() {
		srv.s.RecordCall(r.Context(), x.actor, service.Call{Action: actionOf(r), Status: status, Client: service.ProgramOf(x.agent),
			Writes: r.Method != http.MethodGet && r.Method != http.MethodHead})
	}()
	next.ServeHTTP(answer, r)
	status = answer.code()
}

// answerWriter keeps the beginning of an error, which has its code.
type answerWriter struct {
	statusWriter
	head []byte
}

func (w *answerWriter) Write(b []byte) (int, error) {
	if w.status >= 400 {
		w.head = append(w.head, b[:min(len(b), 200-len(w.head))]...)
	}
	return w.statusWriter.Write(b)
}

var codeRe = regexp.MustCompile(`"code":"(\w+)"`)

func (w *answerWriter) code() string {
	if w.status < 400 {
		return "ok"
	}
	if found := codeRe.FindSubmatch(w.head); found != nil {
		return string(found[1])
	}
	return strconv.Itoa(w.status)
}

// actionOf names an endpoint by its pattern, because a path can hold secrets.
// The multiplexer has set it when the request was served.
func actionOf(r *http.Request) string {
	if method, path, ok := strings.Cut(r.Pattern, " "); ok {
		return method + " " + strings.TrimPrefix(path, prefix)
	}
	// The method is any word that the program chose.
	if slices.Contains([]string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}, r.Method) {
		return r.Method + " (unknown)"
	}
	return "(unknown)"
}

// tellAction says in the answer under which ID the changes of a request can be taken back.
func tellAction(ctx context.Context) {
	if id := service.ActionID(ctx); id != "" {
		if x := exchangeOf(ctx); x.w != nil {
			x.w.Header().Set("Kura-Change", id)
		}
	}
}

// setSession signs the browser in, or out with an empty token. The server
// decides when a session ends, so the cookie itself lives as long as allowed.
func (srv *Server) setSession(ctx context.Context, token string) {
	c := &http.Cookie{Name: sessionCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: strings.HasPrefix(srv.s.Cfg.BaseURL, "https://"), MaxAge: 400 * 24 * 3600}
	if token == "" {
		c.MaxAge = -1
	}
	if x := exchangeOf(ctx); x.w != nil {
		http.SetCookie(x.w, c)
	}
}
