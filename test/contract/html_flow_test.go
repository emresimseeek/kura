package contract

import (
	"strings"
	"testing"
)

func TestHTMLPage(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	spaceID := str(w.proj, "space_id")
	const doc = `<!doctype html><html><body><h1>Contract Report</h1><script>document.title="ok"</script></body></html>`
	page := w.admin.object(t, "POST", "/spaces/"+spaceID+"/pages", obj{
		"title": "Contract Report",
		"kind":  "html",
		"body":  doc,
	}, "Page")
	id := str(page, "id")
	same(t, "kind", str(page, "kind"), "html")

	resp := w.callers[member].send(t, "GET", "/html-pages/"+id, nil).want(t, 200)
	if !strings.HasPrefix(string(resp.body), doc) {
		t.Errorf("body = %q, want it to begin with the saved document", resp.body)
	}
	same(t, "content-type", resp.header.Get("Content-Type"), "text/html; charset=utf-8")
	same(t, "nosniff", resp.header.Get("X-Content-Type-Options"), "nosniff")
	same(t, "cache-control", resp.header.Get("Cache-Control"), "private, no-store")
	same(t, "x-frame-options", resp.header.Get("X-Frame-Options"), "SAMEORIGIN")
	same(t, "set-cookie", resp.header.Get("Set-Cookie"), "")
	same(t, "csp", resp.header.Get("Content-Security-Policy"),
		"sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'")
	w.callers[outsider].send(t, "GET", "/html-pages/"+id, nil).want(t, 404)
	w.callers[signedOut].send(t, "GET", "/html-pages/"+id, nil).want(t, 401)
}
