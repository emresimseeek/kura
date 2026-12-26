package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type obj = map[string]any

const (
	sessionCookie = "kura_session"
	password      = "made-up passphrase 4711"
)

// client is one caller: a browser session, an API key, or nobody.
type client struct {
	srv    *server
	name   string
	cookie *http.Cookie
	token  string
	id     string // user ID
	email  string
	ip     string // the address the server sees
}

var clients atomic.Uint32

// upload is a request body sent as multipart/form-data.
type upload struct {
	name, mimeType string
	content        []byte
	fields         map[string]string
}

// request is what a case builder returns. Its path is below /api/v1.
type request struct {
	path string
	body any // nil, upload, json.RawMessage, or something to encode as JSON
	// watch is a path the administrator reads before and after a refused
	// request: it must not have changed anything.
	watch string
}

type response struct {
	status int
	header http.Header
	body   []byte
	sent   string // for messages
	srv    *server
}

var httpClient = &http.Client{
	Timeout:       60 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s *server) client(name string) *client {
	n := clients.Add(1)
	return &client{srv: s, name: name, ip: fmt.Sprintf("10.%d.%d.%d", n>>16&255, n>>8&255, n&255)}
}

// send makes a request the way a browser or a program would. Browsers send
// Origin with everything that changes state; header can replace it,
// or remove it with "".
func (c *client) send(t *testing.T, method, path string, body any, header ...string) *response {
	t.Helper()
	var reader io.Reader
	contentType := ""
	switch b := body.(type) {
	case nil:
	case upload:
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		for k, v := range b.fields {
			w.WriteField(k, v)
		}
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", multipart.FileContentDisposition("file", b.name))
		h.Set("Content-Type", b.mimeType)
		part, err := w.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		part.Write(b.content)
		w.Close()
		reader, contentType = &buf, w.FormDataContentType()
	default:
		raw, err := json.Marshal(b)
		if m, ok := b.(json.RawMessage); ok { // may be broken on purpose
			raw, err = m, nil
		}
		if err != nil {
			t.Fatal(err)
		}
		reader, contentType = bytes.NewReader(raw), "application/json"
	}
	req, err := http.NewRequest(method, c.srv.url+"/api/v1"+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("X-Forwarded-For", c.ip)
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	} else if method != "GET" {
		req.Header.Set("Origin", c.srv.url)
	}
	for i := 0; i+1 < len(header); i += 2 {
		if req.Header.Set(header[i], header[i+1]); header[i+1] == "" {
			req.Header.Del(header[i])
		}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s as %s: %v\n%s", method, path, c.name, err, c.srv.log.tail(20))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s as %s: %v", method, path, c.name, err)
	}
	r := &response{status: resp.StatusCode, header: resp.Header, body: raw, srv: c.srv,
		sent: fmt.Sprintf("%s %s as %s", method, path, c.name)}
	for _, k := range resp.Cookies() {
		if k.Name == sessionCookie && c.token == "" {
			if k.MaxAge < 0 || k.Value == "" {
				c.cookie = nil
			} else {
				c.cookie = &http.Cookie{Name: k.Name, Value: k.Value}
			}
		}
	}
	if r.status >= 500 {
		t.Errorf("%s: %s\nserver log:\n%s", r.sent, r, c.srv.log.tail(15))
	}
	recordFlowCall(t, method, path, false, r.status)
	return r
}

func (r *response) String() string {
	body := r.body
	if len(body) > 300 {
		body = append(slices.Clone(body[:300]), "..."...)
	}
	return fmt.Sprintf("%d %s", r.status, body)
}

// theChecker is built from the types in docs/api.md.
var theChecker = sync.OnceValues(func() (*checker, error) {
	doc, err := readDocument(documentPath)
	if err != nil {
		return nil, err
	}
	return newChecker(doc.shapes, fieldTypes)
})

var (
	reportedMu sync.Mutex
	reported   = map[string]bool{}
	index      = regexp.MustCompile(`\[\d+\]`)
	gotValue   = regexp.MustCompile(`, got .*$`)
)

// reportShape fails for each problem the first time it is seen. One wrong
// field of Issue would otherwise fail nearly every test of the suite; later
// ones are only logged.
func reportShape(t *testing.T, where string, problems []string) {
	t.Helper()
	for _, p := range problems {
		id := gotValue.ReplaceAllString(index.ReplaceAllString(p, "[]"), "")
		reportedMu.Lock()
		seen := reported[id]
		reported[id] = true
		reportedMu.Unlock()
		if seen {
			t.Logf("%s: %s (reported before)", where, p)
		} else {
			t.Errorf("%s: %s", where, p)
		}
	}
}

// decode checks the shape of a body and returns its value.
func (r *response) decode(t *testing.T, shapeText string) any {
	t.Helper()
	c, err := theChecker()
	if err != nil {
		t.Fatal(err)
	}
	s, err := parseShape(shapeText)
	if err != nil {
		t.Fatalf("shape %q: %v", shapeText, err)
	}
	if ct := r.header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		reportShape(t, r.sent, []string{"JSON answer: want content type application/json, got " + ct})
	}
	v, problems := c.checkJSON(r.body, s)
	reportShape(t, r.sent, problems)
	return v
}

// want stops the test unless the status is one of those given.
func (r *response) want(t *testing.T, status ...int) *response {
	t.Helper()
	if !slices.Contains(status, r.status) {
		t.Fatalf("%s: want status %v, got %s", r.sent, status, r)
	}
	if r.status == 204 && len(r.body) > 0 {
		t.Errorf("%s: 204 with a body", r.sent)
	}
	return r
}

// refused checks an error answer: status, code and exactly the documented fields.
func (r *response) refused(t *testing.T, status int, code string) {
	t.Helper()
	if r.status != status {
		t.Errorf("%s: want %d %s, got %s", r.sent, status, code, r)
		return
	}
	v, _ := r.errorBody(t).(obj)
	if v["code"] != code {
		t.Errorf("%s: want code %q, got %s", r.sent, code, r)
	}
}

// refusedSomehow is for refusals whose status the document leaves open. It must
// still be an error of the caller in the documented form.
func (r *response) refusedSomehow(t *testing.T, status ...int) {
	t.Helper()
	if r.status < 400 || r.status > 499 || len(status) > 0 && !slices.Contains(status, r.status) {
		t.Errorf("%s: want a refusal %v, got %s", r.sent, status, r)
		return
	}
	r.errorBody(t)
}

func (r *response) errorBody(t *testing.T) any {
	t.Helper()
	ct := r.header.Get("Content-Type")
	if ct != "application/problem+json" {
		reportShape(t, r.sent, []string{"Error: want content type application/problem+json, got " + ct})
	}
	c, err := theChecker()
	if err != nil {
		t.Fatal(err)
	}
	s, _ := parseShape("{status: int, code: id, detail: id, missing?: StandardMissing[]}")
	v, problems := c.checkJSON(r.body, s)
	for i, p := range problems {
		problems[i] = "Error " + p
	}
	reportShape(t, r.sent, problems)
	if m, ok := v.(obj); ok && fmt.Sprint(m["status"]) != fmt.Sprint(r.status) {
		reportShape(t, r.sent, []string{fmt.Sprintf("Error.status: want the HTTP status %d, got %v", r.status, m["status"])})
	}
	return v
}

// call makes a request that must succeed with 200, or 204 for the shape "".
// The answer is checked and returned.
func (c *client) call(t *testing.T, method, path string, body any, shapeText string) any {
	t.Helper()
	r := c.send(t, method, path, body)
	if shapeText == "" {
		r.want(t, 204)
		return nil
	}
	r.want(t, 200)
	return r.decode(t, shapeText)
}

func (c *client) object(t *testing.T, method, path string, body any, shapeText string) obj {
	t.Helper()
	v, ok := c.call(t, method, path, body, shapeText).(obj)
	if !ok {
		t.Fatalf("%s %s as %s: the answer is not an object", method, path, c.name)
	}
	return v
}

func (c *client) list(t *testing.T, path, shapeText string) []obj {
	t.Helper()
	v, ok := c.call(t, "GET", path, nil, shapeText).([]any)
	if !ok {
		t.Fatalf("GET %s as %s: the answer is not an array", path, c.name)
	}
	return objects(v)
}

// must is for steps whose answer does not matter.
func (c *client) must(t *testing.T, method, path string, body any) {
	t.Helper()
	c.send(t, method, path, body).want(t, 200, 204)
}

func objects(v any) []obj {
	var out []obj
	list, _ := v.([]any)
	for _, item := range list {
		if m, ok := item.(obj); ok {
			out = append(out, m)
		}
	}
	return out
}

// str reads a text at a path of keys; "" when there is none.
func str(v any, keys ...string) string {
	for _, k := range keys {
		m, _ := v.(obj)
		v = m[k]
	}
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	}
	return ""
}

func num(v any, keys ...string) int64 {
	n, _ := asInt(json.Number(str(v, keys...)))
	return n
}

func texts(v any) []string {
	var out []string
	list, _ := v.([]any)
	for _, item := range list {
		s, _ := item.(string)
		out = append(out, s)
	}
	return out
}

// pluck lists one field of many objects.
func pluck(list []obj, field string) []string {
	out := []string{}
	for _, o := range list {
		out = append(out, str(o, field))
	}
	return out
}

func find(list []obj, field, value string) obj {
	for _, o := range list {
		if str(o, field) == value {
			return o
		}
	}
	return nil
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if !bytes.Equal(g, w) {
		t.Errorf("%s: want %s, got %s", what, w, g)
	}
}

// sameSet compares without regard to order.
func sameSet(t *testing.T, what string, got, want []string) {
	t.Helper()
	g, w := append([]string{}, got...), append([]string{}, want...)
	slices.Sort(g)
	slices.Sort(w)
	same(t, what, g, w)
}

func q(s string) string { return url.QueryEscape(s) }

// eventually waits for something that happens after the answer was sent.
func eventually(t *testing.T, what string, limit time.Duration, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(limit); !ok(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen within %s", what, limit)
		}
	}
}
