// Package api serves the HTTP API and the web app. Handlers decode, call one
// service method and encode; rules live in the service package.
package api

import (
	"context"
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/klauspost/compress/gzhttp"
	"github.com/klauspost/compress/gzip"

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
	lives sync.WaitGroup
}

// router is what the register functions add their endpoints to.
type router struct {
	*Server
}

// New builds the server. app is the built web app.
func New(s *service.Service, app fs.FS) *Server {
	srv := &Server{Mux: http.NewServeMux(), s: s, origins: http.NewCrossOriginProtection(), appBuild: buildOf(app)}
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
	registerAdmin(r)
	registerLive(r)
	registerGit(r)

	srv.Mux.HandleFunc("GET /api/openapi.json", srv.openAPI())
	srv.Mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "There is no such endpoint")
	})
	srv.Mux.Handle("/", webApp(app))

	srv.handler = srv.logged(srv.secured(compressed(srv.authenticated(srv.Mux))))
	return srv
}

func (srv *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { srv.handler.ServeHTTP(w, r) }

// Shutdown ends live connections, which http.Server does not know about. Call
// Goodbye when it takes no more requests.
func (srv *Server) Shutdown() { srv.stop() }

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

const jsonGzipLevel = gzip.BestSpeed

func compressed(next http.Handler) http.Handler {
	wrap, err := gzhttp.NewWrapper(gzhttp.CompressionLevel(jsonGzipLevel))
	if err != nil {
		panic(err)
	}
	zipped := wrap(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Messages are answered before their work is done, and compressing holds an answer back.
		if r.URL.Path == prefix+"/live" || isGitMessage(r.URL.Path) {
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
	huma.Register(r.API, operation(method, path, summary), func(ctx context.Context, in *In) (*reply[Out], error) {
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
	index, _ := fs.ReadFile(app, "index.html")
	if found := buildName.FindSubmatch(index); found != nil {
		return string(found[1])
	}
	return ""
}

func webApp(app fs.FS) http.Handler {
	files := http.FileServerFS(app)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if info, err := fs.Stat(app, name); err == nil && !info.IsDir() && name != "index.html" && name != ".gitkeep" {
			w.Header().Set("Cache-Control", "no-cache")
			if strings.HasPrefix(name, "assets/") {
				// The build puts a content hash into these names.
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			files.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(name, "assets/") {
			http.NotFound(w, r)
			return
		}
		index, err := fs.ReadFile(app, "index.html")
		if err != nil {
			http.Error(w, "The web app is not part of this build. Run the web build first.", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	})
}
