package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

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

// TestImportTurn covers that files wait for each other before they are in memory.
func TestImportTurn(t *testing.T) {
	each(t, func(w *world) {
		done, err := w.s.ImportTurn(w.t.Context())
		must(0, err)(w.t)
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		must(0, form.WriteField("project_id", w.p))(w.t)
		part := must(form.CreateFormFile("file", "a.csv"))(w.t)
		_, _ = part.Write([]byte("title\nImported\n"))
		_ = form.Close()
		answer := make(chan int)
		go func() {
			r := httptest.NewRequestWithContext(w.t.Context(), "POST", "http://kura.test"+prefix+"/workspaces/"+w.ws+"/import", &body)
			r.Header.Set("Content-Type", form.FormDataContentType())
			r.Header.Set("Cookie", w.session("Mia")["Cookie"])
			out := httptest.NewRecorder()
			w.ServeHTTP(out, r)
			answer <- out.Code
		}()
		select {
		case status := <-answer:
			w.t.Fatalf("answered %d while another import runs", status)
		case <-time.After(200 * time.Millisecond):
		}
		done()
		if status := <-answer; status != 200 {
			w.t.Errorf("answered %d", status)
		}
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
		// open reports whether the connection stays open for a moment.
		open := func(c *websocket.Conn) (bool, websocket.StatusCode) {
			ctx, cancel := context.WithTimeout(w.t.Context(), 300*time.Millisecond)
			defer cancel()
			_, _, err := c.Read(ctx)
			return errors.Is(err, context.DeadlineExceeded), websocket.CloseStatus(err)
		}
		var first *websocket.Conn
		for range live.MaxPerUser {
			if c := dial("Mia"); first == nil {
				first = c
			}
		}
		if ok, code := open(dial("Mia")); ok || code != tooManyConnections {
			w.t.Errorf("one connection too many: open %v, code %d", ok, code)
		}
		if n := w.s.Live.Count(); n != live.MaxPerUser {
			w.t.Errorf("%d connections", n)
		}
		if ok, code := open(dial("Vera")); !ok {
			w.t.Errorf("somebody else was refused with %d", code)
		}
		// A closed one makes room.
		_ = first.Close(websocket.StatusNormalClosure, "")
		for i := 0; w.s.Live.Count() > live.MaxPerUser-1 && i < 100; i++ {
			time.Sleep(20 * time.Millisecond)
		}
		if ok, code := open(dial("Mia")); !ok {
			w.t.Errorf("refused with %d though one was closed", code)
		}
	})
}
