package usage

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func TestSend(t *testing.T) {
	var paths, bodies []string
	kura := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		paths, bodies = append(paths, r.Method+" "+r.URL.Path), append(bodies, string(raw))
		if r.Header.Get("Authorization") != "Bearer key" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("User-Agent") != "kura/1" {
			t.Errorf("headers %v", r.Header)
		}
		fmt.Fprint(w, `{"saved":1,"refused":["`+run2+`"]}`)
	}))
	defer kura.Close()
	report := Report{Session: strings.Repeat("a", 64), Runs: []service.RunLines{
		{ID: run1, Lines: []service.UsageLine{line("model-a", false, 1, 10), line("model-b", true, 2, 10)}},
		{ID: run2, Lines: []service.UsageLine{line("model-a", false, 4, 10)}},
	}, Loose: []service.UsageLine{line("model-z", false, 8, 10)}}
	want := `{"session":"` + report.Session + `","runs":[` +
		`{"id":"` + run1 + `","lines":[{"model":"model-a","helper":false,"input":1,"cache_write":10,"cache_read":100,"output":2},` +
		`{"model":"model-b","helper":true,"input":2,"cache_write":20,"cache_read":200,"output":4}]},` +
		`{"id":"` + run2 + `","lines":[{"model":"model-a","helper":false,"input":4,"cache_write":40,"cache_read":400,"output":8}]}]}`
	for address, path := range map[string]string{"": "/api/v1/usage", "/": "/api/v1/usage", "/mcp": "/api/v1/usage", "/below/mcp/": "/below/api/v1/usage"} {
		paths, bodies = nil, nil
		sent, err := Send(t.Context(), kura.URL+address, "key", "1", report)
		if err != nil || sent != (Sent{Saved: 1, Refused: 1}) {
			t.Errorf("%q: sent %+v, error %v", address, sent, err)
		}
		if !reflect.DeepEqual(paths, []string{"PUT " + path}) || !reflect.DeepEqual(bodies, []string{want}) {
			t.Errorf("%q: asked %v with %v\nwant %s", address, paths, bodies, want)
		}
	}
	paths = nil
	if sent, err := Send(t.Context(), kura.URL, "key", "1", Report{Session: report.Session, Loose: report.Loose}); err != nil || sent != (Sent{}) || paths != nil {
		t.Errorf("without a run: sent %+v, asked %v, error %v", sent, paths, err)
	}
}

// A long session goes over in parts that Kura takes, and nothing is lost or there twice.
func TestSendInParts(t *testing.T) {
	seen := map[string]int{}
	requests := 0
	kura := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var in service.UsageInput
		if err := json.Unmarshal(raw, &in); err != nil || len(raw) > 64<<10 || len(in.Runs) > 50 || len(in.Runs) == 0 {
			t.Errorf("%d bytes with %d runs, error %v", len(raw), len(in.Runs), err)
		}
		requests++
		for _, run := range in.Runs {
			seen[run.ID]++
		}
		_ = json.NewEncoder(w).Encode(service.UsageSaved{Saved: len(in.Runs)})
	}))
	defer kura.Close()
	var r Report
	for i := range 120 {
		run := service.RunLines{ID: fmt.Sprintf("00000000-0000-4000-8000-%012d", i)}
		// The first ones are large, the others many.
		for j := range max(1, 20-i) {
			run.Lines = append(run.Lines, line(strings.Repeat("ş", 78)+fmt.Sprintf("%02d", j), false, 1e7, 10))
		}
		r.Runs = append(r.Runs, run)
	}
	sent, err := Send(t.Context(), kura.URL, "key", "1", r)
	if err != nil || sent.Saved != 120 || len(seen) != 120 || requests < 3 {
		t.Errorf("sent %+v, %d runs in %d requests, error %v", sent, len(seen), requests, err)
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("%s was sent %d times", id, n)
		}
	}
}

func TestSendRefused(t *testing.T) {
	one := Report{Session: "s", Runs: []service.RunLines{{ID: run1, Lines: []service.UsageLine{line("m", false, 1, 0)}}}}
	many := Report{Session: "s", Runs: []service.RunLines{{ID: run1}}}
	for i := range 21 {
		many.Runs[0].Lines = append(many.Runs[0].Lines, line(fmt.Sprint("m", i), false, 1, 0))
	}
	tests := []struct {
		name   string
		status int
		body   string
		report Report
		want   string
		asked  bool
	}{
		{"problem", 403, `{"code":"forbidden","detail":"This key cannot write."}`, one, "This key cannot write.", true},
		{"older Kura", 404, "", one, "an older one", true},
		{"another address", 302, "", one, "check KURA_URL", true},
		{"another page", 200, "<html>", one, "is not Kura", true},
		{"too much", 200, "{}", Report{Session: "s", Runs: []service.RunLines{{ID: run1, Lines: []service.UsageLine{line("m", false, 1e9, 0)}}}}, "cannot be right", false},
		{"too many models", 200, "{}", many, "more than 20 models", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			asked := 0
			kura := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				asked++
				w.Header().Set("Location", "/login")
				w.WriteHeader(tt.status)
				fmt.Fprint(w, tt.body)
			}))
			defer kura.Close()
			_, err := Send(t.Context(), kura.URL, "secret-key", "1", tt.report)
			if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), "secret-key") {
				t.Errorf("error %v, want %q", err, tt.want)
			}
			if (asked == 1) != tt.asked || asked > 1 {
				t.Errorf("asked %d times", asked)
			}
		})
	}
	for _, address := range []string{"", "kura.example.com", "ftp://kura.example.com", "https://"} {
		if _, err := Send(t.Context(), address, "key", "1", one); err == nil || !strings.Contains(err.Error(), "KURA_URL") {
			t.Errorf("%q: error %v", address, err)
		}
	}
}
