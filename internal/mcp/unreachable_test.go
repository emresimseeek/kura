package mcp

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/service/servicetest"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

type captureErrHandler struct {
	slog.Handler
	errs []error
}

func (h *captureErrHandler) Handle(ctx context.Context, r slog.Record) error {
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "err" {
			if err, ok := a.Value.Any().(error); ok {
				h.errs = append(h.errs, err)
			}
		}
		return true
	})
	return h.Handler.Handle(ctx, r)
}

func TestToolDatabaseUnavailable(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		var log bytes.Buffer
		capHandler := &captureErrHandler{Handler: slog.NewTextHandler(&log, nil)}
		cfg := config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", MaxUploadBytes: 1 << 20, SecretKey: bytes.Repeat([]byte{7}, 32)}
		s, err := service.New(db, cfg, slog.New(capHandler), "test")
		if err != nil {
			t.Fatal(err)
		}
		s.Log = slog.New(s.SelfErrorHandler(capHandler))
		s.HTTP = servicetest.LocalHTTP(t)

		pgCfg, err := pgconn.ParseConfig("postgres://tester:wrong@db.test:5432/app?sslmode=disable")
		if err != nil {
			t.Fatal(err)
		}
		pgCfg.LookupFunc = func(context.Context, string) ([]string, error) {
			return nil, &net.DNSError{Err: "no such host", Name: "db.test", Server: "127.0.0.11:53", IsNotFound: true}
		}
		_, dbErr := pgconn.ConnectConfig(t.Context(), pgCfg)
		if dbErr == nil {
			t.Fatal("expected DNS connect error")
		}

		ts := &toolset{
			server:    sdk.NewServer(&sdk.Implementation{Name: "kura", Version: "test"}, nil),
			s:         s,
			deletable: true,
			kinds:     map[string]kind{},
			inputs:    map[string]map[string]bool{},
		}
		add(ts, "test_unreachable", reads, "test", func(context.Context, *call, struct{}) (any, error) {
			return nil, dbErr
		})

		serverTransport, clientTransport := sdk.NewInMemoryTransports()
		ss, err := ts.server.Connect(t.Context(), serverTransport, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ss.Close() })
		cs, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(t.Context(), clientTransport, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cs.Close() })

		res, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "test_unreachable", Arguments: map[string]any{}})
		if err != nil {
			t.Fatalf("CallTool transport error: %v", err)
		}
		if !res.IsError || len(res.Content) == 0 {
			t.Fatalf("got res=%+v, want error result", res)
		}
		text := res.Content[0].(*sdk.TextContent).Text
		if !strings.HasPrefix(text, "database_unavailable: ") {
			t.Fatalf("got %q, want prefix database_unavailable:", text)
		}
		if !strings.Contains(log.String(), "tool failed") || !strings.Contains(log.String(), "test_unreachable") {
			t.Fatalf("missing tool failed log line in %q", log.String())
		}
		if len(capHandler.errs) != 1 || !store.Unreachable(capHandler.errs[0]) {
			t.Fatalf("logged errs = %v, want unreachable error", capHandler.errs)
		}
	})
}
