package api

import (
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func TestRequestsOfKeysAreRecorded(t *testing.T) {
	each(t, func(w *world) {
		w.s.Cfg.TrustProxy = true
		key, token, err := w.s.CreateAPIKey(t.Context(), w.owner, service.APIKeyInput{Name: "Recorded"})
		must(token, err)(t)
		issue := w.params["issue"]
		for _, x := range [][2]string{
			{"GET", "/issues/" + issue}, {"DELETE", "/issues/" + issue}, {"PATCH", "/me"}, {"GET", "/nowhere/secret"}, {"GET", "/issues/NOVA-999?q=secret"},
		} {
			r := httptest.NewRequestWithContext(t.Context(), x[0], "http://kura.test"+prefix+x[1], nil)
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set("X-Forwarded-For", "198.51.100.1, 192.0.2.9")
			r.Header.Set("User-Agent", "curl/8.7.1 (made up)")
			w.ServeHTTP(httptest.NewRecorder(), r)
		}
		// A person leaves no record.
		w.call(endpoint{method: "GET", url: prefix + "/me"}, w.session("Olga"))
		must(0, w.s.FlushCalls(t.Context()))(t)

		got := must(w.s.APIKeyCalls(t.Context(), w.owner, key.ID, service.APIKeyCallQuery{}))(t)
		slices.Reverse(got)
		want := [][2]string{{"GET /issues/{issue}", "ok"}, {"DELETE /issues/{issue}", "forbidden"}, {"PATCH /me", "invalid"},
			{"GET (unknown)", "not_found"}, {"GET /issues/{issue}", "not_found"}}
		if len(got) != len(want) {
			t.Fatalf("%d calls instead of %d", len(got), len(want))
		}
		for i, c := range got {
			if c.Action != want[i][0] || c.Status != want[i][1] || c.IP != "192.0.2.9" || c.Client != "curl 8.7.1" || c.Via != "api" {
				t.Errorf("call %d is %+v, want %v", i, c, want[i])
			}
			if c.Writes != (i == 1 || i == 2) || (c.IssueID != nil) != (i < 2) {
				t.Errorf("call %d is %+v", i, c)
			}
		}
	})
}
