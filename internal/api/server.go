// Package api serves the HTTP API and the web app. Handlers decode, call one
// service method and encode; rules live in the service package.
package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/klauspost/compress/gzhttp"
	kpgzip "github.com/klauspost/compress/gzip"

	"github.com/emresimseeek/kura/internal/service"
)

const prefix = "/api/v1"

// Server is the HTTP handler. Other packages can mount handlers on Mux; paths
// under /api/ and /mcp are authenticated, see ActorOf.
type Server struct {
	Mux *http.ServeMux
	API huma.API

	s       *service.Service
	handler http.Handler
	origins *http.CrossOriginProtection
	stop    context.CancelFunc
	stopped context.Context
	// appBuild names the web app, and is empty without one.
	appBuild string
	// lives counts the live connections.
	lives  sync.WaitGroup
	health *healthCounter
}

// router is what the register functions add their endpoints to.
type router struct {
	*Server
}

// New builds the server. app is the built web app.
func New(s *service.Service, app fs.FS) *Server {
	srv := &Server{Mux: http.NewServeMux(), s: s, origins: http.NewCrossOriginProtection(), appBuild: buildOf(app), health: newHealthCounter()}
	srv.stopped, srv.stop = context.WithCancel(context.Background())
	if err := srv.origins.AddTrustedOrigin(s.Cfg.BaseURL); err != nil {
		s.Log.Error("base URL is not a valid origin", "err", err)
	}

	config := huma.DefaultConfig("Kura", s.Version)
	config.OpenAPIPath, config.DocsPath, config.SchemasPath, config.CreateHooks = "", "", "", nil
	config.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"session": {Type: "apiKey", In: "cookie", Name: sessionCookie},
		"key":     {Type: "http", Scheme: "bearer"},
	}
	srv.API = humago.NewWithPrefix(srv.Mux, prefix, config)

	r := &router{srv}
	registerAccount(r)
	registerWorkspaces(r)
	registerConversations(r)
	registerProjects(r)
	registerStandards(r)
	registerIssues(r)
	registerDiscussion(r)
	registerControl(r)
	registerIssueTemplates(r)
	registerReminders(r)
	registerFlow(r)
	registerUsage(r)
	registerWiki(r)
	registerPageState(r)
	registerPlanning(r)
	registerFind(r)
	registerTransfer(r)
	registerImports(r)
	registerAdmin(r)
	registerLive(r)
	registerGit(r)
	registerRunners(r)
	registerRunnerPush(r)
	registerBuilds(r)
	registerLeakAllows(r)
	registerBrain(r)
	registerErrorSources(r)
	registerOAuth(r, app)
	registerWake(r)
	registerShortLinks(r)
	registerReports(r)

	srv.Mux.HandleFunc("GET "+internalHealthPath, srv.handleAutoupdateHealth)
	srv.Mux.HandleFunc("GET /api/openapi.json", srv.openAPI())
	srv.Mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "There is no such endpoint")
	})
	srv.Mux.HandleFunc("GET /s/{code}", srv.handleShortLink(app))
	srv.Mux.Handle("/", webApp(app, s.Cfg.BaseURL))

	srv.handler = srv.logged(srv.secured(compressed(srv.authenticated(srv.Mux))))
	return srv
}

func (srv *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { srv.handler.ServeHTTP(w, r) }

// Shutdown ends live connections and waiting polls, which http.Server does not
// know how to interrupt. Call Goodbye when it takes no more requests.
func (srv *Server) Shutdown() {
	srv.stop()
	srv.s.Shutdown()
}

// Goodbye waits a moment until the browsers have been told, so that they do not
// see a broken connection.
func (srv *Server) Goodbye() {
	done := make(chan struct{})
	go func() {
		srv.lives.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func (srv *Server) openAPI() http.HandlerFunc {
	doc := sync.OnceValues(srv.API.OpenAPI().MarshalJSON)
	return func(w http.ResponseWriter, _ *http.Request) {
		raw, err := doc()
		if err != nil {
			srv.writeFailure(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}
}

const jsonGzipLevel = kpgzip.BestSpeed

func isExport(path string) bool {
	return strings.HasPrefix(path, prefix+"/projects/") && strings.HasSuffix(path, "/export")
}

func isArtifactDownload(path string) bool {
	return strings.HasPrefix(path, prefix+"/runner/jobs/") && strings.HasSuffix(path, "/artifacts/download")
}

func compressed(next http.Handler) http.Handler {
	wrap, err := gzhttp.NewWrapper(gzhttp.CompressionLevel(jsonGzipLevel))
	if err != nil {
		panic(err)
	}
	zipped := wrap(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Messages are answered before their work is done, and compressing holds an answer back.
		// Project exports and artifact archives are already prepared/compressed with Content-Length set.
		if r.URL.Path == prefix+"/live" || r.URL.Path == prefix+"/runner/poll" || r.URL.Path == prefix+"/wake/poll" || isGitMessage(r.URL.Path) || isExport(r.URL.Path) || isArtifactDownload(r.URL.Path) || isPush(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		zipped.ServeHTTP(w, r)
	})
}

// Endpoints

type reply[T any] struct{ Body T }

func operation(method, path, summary string) huma.Operation {
	tag, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	return huma.Operation{
		OperationID: strings.ReplaceAll(strings.ToLower(summary), " ", "-"), Method: method, Path: path, Summary: summary,
		Tags: []string{tag}, MaxBodyBytes: maxJSON,
	}
}

// route adds an endpoint that answers 200 with the result of fn as JSON. in
// holds path, query and header fields and Body. The summary is also the
// operation ID, so it must be unique.
func route[In, Out any](r *router, method, path, summary string, fn func(ctx context.Context, a service.Actor, in *In) (Out, error)) {
	routeWithLimit(r, method, path, summary, maxJSON, fn)
}

func routeWithLimit[In, Out any](r *router, method, path, summary string, limit int64, fn func(ctx context.Context, a service.Actor, in *In) (Out, error)) {
	op := operation(method, path, summary)
	op.MaxBodyBytes = limit
	huma.Register(r.API, op, func(ctx context.Context, in *In) (*reply[Out], error) {
		out, err := fn(ctx, ActorOf(ctx), in)
		if err != nil {
			return nil, r.failure(err)
		}
		tellAction(ctx)
		return &reply[Out]{out}, nil
	})
}

// action adds an endpoint that answers 204 without a body.
func action[In any](r *router, method, path, summary string, fn func(ctx context.Context, a service.Actor, in *In) error) {
	op := operation(method, path, summary)
	op.DefaultStatus = http.StatusNoContent
	huma.Register(r.API, op, func(ctx context.Context, in *In) (*struct{}, error) {
		return nil, r.failure(fn(ctx, ActorOf(ctx), in))
	})
}

// raw adds an endpoint that handles HTTP itself, for uploads, downloads and
// redirects. An error it returns is written when nothing was sent yet.
func raw(r *router, method, path, summary string, fn func(w http.ResponseWriter, req *http.Request, a service.Actor) error) {
	op := operation(method, path, summary)
	op.Responses = map[string]*huma.Response{"default": {Description: "See docs/api.md"}}
	for _, part := range strings.Split(path, "/") {
		if name, ok := strings.CutPrefix(part, "{"); ok {
			name, _, _ = strings.Cut(name, "}")
			op.Parameters = append(op.Parameters, &huma.Param{Name: name, In: "path", Required: true, Schema: &huma.Schema{Type: huma.TypeString}})
		}
	}
	r.API.OpenAPI().AddOperation(&op)
	// ServeMux has no wildcards within a segment, so a suffix is left to fn.
	r.Mux.HandleFunc(method+" "+prefix+strings.ReplaceAll(path, "}.ics", "}"), func(w http.ResponseWriter, req *http.Request) {
		if err := fn(w, req, ActorOf(req.Context())); err != nil {
			r.writeFailure(w, err)
		}
	})
}

// IDPath is the input of endpoints that need only an ID. Types embedded in an
// input must be exported: huma silently skips the fields of others.
type IDPath struct {
	ID string `path:"id"`
}

// Web app

var buildName = regexp.MustCompile(`<meta name="app-build" content="(\w+)"`)

// buildOf returns the name that the web build wrote into index.html. An open
// page compares it with its own to notice that the server has another one.
func buildOf(app fs.FS) string {
	index, err := fs.ReadFile(app, "index.html")
	if errors.Is(err, fs.ErrNotExist) {
		if gz, gzErr := fs.ReadFile(app, "index.html.gz"); gzErr == nil {
			index, _ = gunzipBytes(gz)
		}
	}
	if found := buildName.FindSubmatch(index); found != nil {
		return string(found[1])
	}
	return ""
}

var gzipReaders = sync.Pool{New: func() any { return new(gzip.Reader) }}

func gunzipBytes(gz []byte) ([]byte, error) {
	gr := gzipReaders.Get().(*gzip.Reader)
	defer gzipReaders.Put(gr)
	if err := gr.Reset(bytes.NewReader(gz)); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(gr)
	closeErr := gr.Close()
	if err != nil {
		return nil, err
	}
	return raw, closeErr
}

// acceptsGzip reports whether the request accepts gzip encoding with q > 0.
func acceptsGzip(r *http.Request) bool {
	wildcard := false
	for _, header := range r.Header.Values("Accept-Encoding") {
		for part := range strings.SplitSeq(header, ",") {
			name, params, _ := strings.Cut(part, ";")
			enc := strings.ToLower(strings.TrimSpace(name))
			if enc != "gzip" && enc != "*" {
				continue
			}
			q := 1.0
			for param := range strings.SplitSeq(params, ";") {
				k, v, ok := strings.Cut(param, "=")
				if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
					if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
						q = parsed
					} else {
						q = 0
					}
				}
			}
			if enc == "gzip" {
				return q > 0
			}
			wildcard = q > 0
		}
	}
	return wildcard
}

func contentTypeOf(name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".json":
		return "application/json"
	case ".webmanifest":
		return "application/manifest+json"
	case ".wasm":
		return "application/wasm"
	case ".ico":
		return "image/x-icon"
	case ".xml":
		return "application/xml"
	case ".txt":
		return "text/plain; charset=utf-8"
	}
	return mime.TypeByExtension(ext)
}

func servePrecompressed(w http.ResponseWriter, r *http.Request, name, contentType string, gz []byte) {
	h := w.Header()
	h.Set("Vary", "Accept-Encoding")
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	if acceptsGzip(r) && r.Header.Get("Range") == "" {
		h.Set("Content-Encoding", "gzip")
		h.Set("Content-Length", strconv.Itoa(len(gz)))
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write(gz)
		return
	}
	plain, err := gunzipBytes(gz)
	if err != nil {
		http.Error(w, "Invalid compressed asset", http.StatusInternalServerError)
		return
	}
	if contentType == "" {
		h.Set("Content-Type", http.DetectContentType(plain))
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(plain))
}

func cacheControlOf(name string) string {
	if strings.HasPrefix(name, "assets/") {
		// The build puts a content hash into these names.
		return "public, max-age=31536000, immutable"
	}
	return "no-cache"
}

func webApp(app fs.FS, baseURL string) http.Handler {
	files := http.FileServerFS(app)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if strings.HasSuffix(name, ".gz") {
			http.NotFound(w, r)
			return
		}
		if name != "" && name != "index.html" && name != ".gitkeep" && fs.ValidPath(name) {
			if info, err := fs.Stat(app, name); err == nil && !info.IsDir() {
				w.Header().Set("Cache-Control", cacheControlOf(name))
				if r.URL.Path == linkCardImage {
					// Some chats show the picture of a link card from its own address.
					w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
				}
				files.ServeHTTP(w, r)
				return
			}
			if gz, err := fs.ReadFile(app, name+".gz"); err == nil {
				w.Header().Set("Cache-Control", cacheControlOf(name))
				servePrecompressed(w, r, name, contentTypeOf(name), gz)
				return
			}
		}
		if strings.HasPrefix(name, "assets/") {
			http.NotFound(w, r)
			return
		}
		serveIndex(w, r, app, baseURL)
	})
}

func serveIndex(w http.ResponseWriter, r *http.Request, app fs.FS, baseURL string) {
	index, err := fs.ReadFile(app, "index.html")
	if err != nil {
		var gz []byte
		if gz, err = fs.ReadFile(app, "index.html.gz"); err == nil {
			index, err = gunzipBytes(gz)
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		http.Error(w, "The web app is not part of this build. Run the web build first.", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "Invalid compressed asset", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-cache")
	}
	_, _ = w.Write(withLinkCard(index, baseURL, r.URL.Path))
}
