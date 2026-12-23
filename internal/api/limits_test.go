package api

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"github.com/emresimseeek/kura/internal/files"
	"github.com/emresimseeek/kura/internal/live"
	"github.com/emresimseeek/kura/internal/service"
)

// counted tells how much of a body was read.
type counted struct {
	io.Reader
	n int64
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.n += int64(n)
	return n, err
}

type spaces struct{}

func (spaces) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

// TestImportBody covers who may make the server read a file, and how large.
func TestImportBody(t *testing.T) {
	each(t, func(w *world) {
		send := func(headers map[string]string, size, length int64, fields ...string) (int, string, int64) {
			var head bytes.Buffer
			form := multipart.NewWriter(&head)
			for i := 0; i < len(fields); i += 2 {
				must(0, form.WriteField(fields[i], fields[i+1]))(w.t)
			}
			must(form.CreateFormFile("file", "a.csv"))(w.t)
			head.WriteString("title\nImported\n")
			body := &counted{Reader: io.MultiReader(&head, io.LimitReader(spaces{}, size), strings.NewReader("\r\n--"+form.Boundary()+"--\r\n"))}
			r := httptest.NewRequestWithContext(w.t.Context(), "POST", "http://kura.test"+prefix+"/workspaces/"+w.ws+"/import", body)
			r.ContentLength = length
			r.Header.Set("Content-Type", form.FormDataContentType())
			for name, value := range headers {
				r.Header.Set(name, value)
			}
			out := httptest.NewRecorder()
			w.ServeHTTP(out, r)
			return out.Code, out.Body.String(), body.n
		}
		for _, x := range []struct {
			who     string
			headers map[string]string
			status  int
		}{
			{"nobody", nil, 401}, {"an outsider", w.session("Oscar"), 404}, {"a viewer", w.session("Vera"), 403}, {"a read key", w.key("read"), 403},
		} {
			if status, body, read := send(x.headers, 10<<20, -1); status != x.status || read != 0 {
				w.t.Errorf("%s: %d after %d bytes, %s", x.who, status, read, body)
			}
		}
		// The limit is not the one for uploads, which is 1 MiB here.
		if status, body, _ := send(w.session("Mia"), 3<<20, -1, "project_id", w.p); status != 200 || !strings.Contains(body, `"created":1`) {
			w.t.Errorf("a file of 3 MiB: %d %s", status, body)
		}
		if status, body, read := send(w.session("Mia"), service.MaxImportBytes, service.MaxImportBytes+2<<20, "project_id", w.p); status != 413 || read != 0 {
			w.t.Errorf("a large file: %d after %d bytes, %s", status, read, body)
		}
		if status, body, read := send(w.session("Mia"), service.MaxImportBytes+10<<20, -1, "project_id", w.p); status != 413 || read > maxImportRequest+1<<20 {
			w.t.Errorf("a large file of unknown size: %d after %d bytes, %s", status, read, body)
		}
	})
}

// TestImportDryRun covers that a preview asked for in another way never makes the pages.
func TestImportDryRun(t *testing.T) {
	each(t, func(w *world) {
		var space string
		if err := w.s.DB.Q().Get(w.t.Context(), &space, `SELECT id FROM spaces WHERE project_id = ?`, w.p); err != nil {
			w.t.Fatal(err)
		}
		var raw bytes.Buffer
		z := zip.NewWriter(&raw)
		must(z.Create("a.md"))(w.t)
		must(0, z.Close())(w.t)
		for _, x := range []struct {
			value  string
			status int
			made   bool
		}{{"true", 200, false}, {"True", 200, false}, {"1", 200, false}, {"yes", 422, false}, {" true", 422, false}, {"false", 200, true}, {"", 200, true}} {
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			must(0, form.WriteField("dry_run", x.value))(w.t)
			must(must(form.CreateFormFile("file", "a.zip"))(w.t).Write(raw.Bytes()))(w.t)
			must(0, form.Close())(w.t)
			status, answer := w.call(endpoint{method: "POST", url: prefix + "/spaces/" + space + "/import", body: body.Bytes(), kind: form.FormDataContentType()}, w.session("Mia"))
			if made := status == 200 && !strings.Contains(answer, `"page_id":null}`); status != x.status || made != x.made {
				w.t.Errorf("dry_run=%q: %d %s", x.value, status, answer)
			}
		}
	})
}

// TestImportTurn covers that files wait for each other before they are in memory.
func TestImportTurn(t *testing.T) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_, _ = must(form.CreateFormFile("file", "a.csv"))(t).Write([]byte("title\nImported\n"))
	must(0, form.Close())(t)
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/import", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	refused := errors.New("no turn")
	if in, err := importInput(r, files.New(t.TempDir()), func() error { return refused }); !errors.Is(err, refused) || in.Data != nil {
		t.Errorf("without a turn %d bytes were read: %v", len(in.Data), err)
	}

	each(t, func(w *world) {
		done := must(w.s.ImportTurn(w.t.Context()))(w.t)
		ended, end := context.WithCancel(w.t.Context())
		end()
		if _, err := w.s.ImportTurn(ended); !errors.Is(err, context.Canceled) {
			w.t.Errorf("two imports have a turn: %v", err)
		}
		done()
		must(w.s.ImportTurn(w.t.Context()))(w.t)()
	})
}

// TestAgentBody covers that a content type does not raise the limit for /mcp.
func TestAgentBody(t *testing.T) {
	each(t, func(w *world) {
		w.s.Cfg.MaxUploadBytes = 50 << 20
		var read int64
		w.Mux.HandleFunc("POST /mcp", func(_ http.ResponseWriter, r *http.Request) { read, _ = io.Copy(io.Discard, r.Body) })
		r := httptest.NewRequestWithContext(w.t.Context(), "POST", "http://kura.test/mcp", io.LimitReader(spaces{}, 20<<20))
		r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
		w.ServeHTTP(httptest.NewRecorder(), r)
		if read != maxJSON {
			w.t.Errorf("%d bytes were read", read)
		}
	})
}

func TestMembersShowLittle(t *testing.T) {
	each(t, func(w *world) {
		w.sql(`UPDATE users SET locale = 'tr', time_zone = 'Europe/Istanbul' WHERE is_admin`)
		for _, name := range []string{"Olga", "Mia", "Vera"} {
			status, body := w.call(endpoint{method: "GET", url: prefix + "/workspaces/" + w.ws + "/members"}, w.session(name))
			if status != 200 || !strings.Contains(body, "Olga") || !strings.Contains(body, "disabled_at") {
				w.t.Errorf("%s: %d %s", name, status, body)
			}
			for _, field := range []string{"is_admin", "locale", "time_zone", "Istanbul"} {
				if strings.Contains(body, field) {
					w.t.Errorf("%s sees %s of others: %s", name, field, body)
				}
			}
		}
	})
}

func TestLiveConnectionsOfOnePerson(t *testing.T) {
	each(t, func(w *world) {
		server := httptest.NewServer(w)
		defer server.Close()
		dial := func(name string) *websocket.Conn {
			w.t.Helper()
			header := http.Header{"Origin": {server.URL}, "Cookie": {w.session(name)["Cookie"]}}
			c, _, err := websocket.Dial(w.t.Context(), server.URL+prefix+"/live", &websocket.DialOptions{HTTPHeader: header})
			must(c, err)(w.t)
			w.t.Cleanup(func() { _ = c.CloseNow() })
			return c
		}
		for range live.MaxPerUser {
			dial("Mia")
		}
		if _, _, err := dial("Mia").Read(w.t.Context()); websocket.CloseStatus(err) != tooManyConnections {
			w.t.Errorf("one connection too many ended with %v", err)
		}
		if n := w.s.Live.Count(); n != live.MaxPerUser {
			w.t.Errorf("%d connections", n)
		}
		dial("Vera")
		if n := w.s.Live.Count(); n != live.MaxPerUser+1 {
			w.t.Errorf("%d connections with one of somebody else", n)
		}
	})
}
