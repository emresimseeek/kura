package service

import (
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
)

func TestRunningVersion(t *testing.T) {
	for name, want := range map[string]string{
		"1.3.0": "1.3.0", "v1.3.0": "1.3.0", "1.4.0-rc.1": "1.4.0-rc.1", "1.3.0-5-g1a2b3c4": "1.3.0", "1.3.0-dirty": "1.3.0",
		"1.4.0-rc.1-5-g1a2b3c4-dirty": "1.4.0-rc.1", "dev": "", "test": "", "": "", "1a2b3c4": "", "1234567": "", "1234567-dirty": "",
	} {
		v, ok := runningVersion(name)
		if ok != (want != "") {
			t.Errorf("%q is a version: %t", name, ok)
			continue
		}
		if other, _ := parseVersion(want); ok && v.compare(other) != 0 {
			t.Errorf("%q is not %s", name, want)
		}
	}
}

func TestReadReleases(t *testing.T) {
	at := time.UnixMilli(1000)
	repair := "### Added\n\n- A page\n\n### Security\n\n- A fault\n"
	for _, tc := range []struct {
		name             string
		list             []github.Release
		newest, security string
	}{
		{"none", nil, "", ""},
		{"sorted by date", []github.Release{{Tag: "v1.3.1", PublishedAt: at}, {Tag: "v1.10.0", PublishedAt: at}, {Tag: "v1.9.0", PublishedAt: at}}, "1.10.0", ""},
		{"drafts and early ones", []github.Release{{Tag: "v2.0.0", Draft: true}, {Tag: "v1.9.0", Prerelease: true}, {Tag: "v1.8.0-rc.1"}, {Tag: "v1.7.0"}}, "1.7.0", ""},
		{"other tags", []github.Release{{Tag: "nightly"}, {Tag: "v9"}, {Tag: "3.0.0"}, {Tag: "web-v4.0.0"}, {Tag: "v1.7.0"}}, "1.7.0", ""},
		{"a repair before the newest", []github.Release{{Tag: "v1.9.0"}, {Tag: "v1.8.1", Notes: repair}, {Tag: "v1.8.0", Notes: repair}}, "1.9.0", "1.8.1"},
		{"windows lines", []github.Release{{Tag: "v1.9.0", Notes: strings.ReplaceAll(repair, "\n", "\r\n")}}, "1.9.0", "1.9.0"},
		{"only the word", []github.Release{{Tag: "v1.9.0", Notes: "### Added\n\n- Security keys\n\nSecurity\n\n### Security keys\n"}}, "1.9.0", ""},
	} {
		seen := versionSeen{Newest: "8.0.0", Security: "8.0.0"}
		seen.readReleases(tc.list)
		if seen.Newest != tc.newest || seen.Security != tc.security {
			t.Errorf("%s: newest %q, security %q", tc.name, seen.Newest, seen.Security)
		}
	}
}

// releasePage is what GitHub says, and what it was asked.
type releasePage struct {
	list  []github.Release
	down  bool
	asked []*http.Request
	// meanwhile runs while the answer is on its way.
	meanwhile func()
}

func (p *releasePage) RoundTrip(r *http.Request) (*http.Response, error) {
	p.asked = append(p.asked, r)
	if p.meanwhile != nil {
		p.meanwhile()
	}
	if p.down {
		return nil, errors.New("no network")
	}
	body := toJSON(p.list)
	etag := `"` + hashToken(body) + `"`
	res := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Etag": {etag}}, Request: r}
	if r.Header.Get("If-None-Match") == etag {
		res.StatusCode, res.Body = http.StatusNotModified, http.NoBody
	}
	return res, nil
}

func TestCheckVersion(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		page := &releasePage{list: []github.Release{{Tag: "v1.8.0", PublishedAt: time.UnixMilli(5000)}}}
		now := time.Now()
		e.HTTP, e.clock, e.Version = &http.Client{Transport: page}, func() time.Time { return now }, "1.8.0"
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		e.owner.IsAdmin = true
		e.join("Mia Member", "member")
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		look := func(calls int) Update {
			t.Helper()
			before := len(page.asked)
			e.ok(e.CheckVersion(ctx, now))
			if n := len(page.asked) - before; n != calls {
				t.Errorf("GitHub was asked %d times, want %d", n, calls)
			}
			set := must(e.settings(ctx, e.DB.Q()))(t)
			return must(e.update(ctx, e.DB.Q(), set))(t)
		}
		is := func(got Update, state, version string, security bool) {
			t.Helper()
			if got.State != state || got.Version != version || got.Security != security {
				t.Errorf("got %+v, want %s %q, security %t", got, state, version, security)
			}
		}
		told := func(want int) {
			t.Helper()
			notices := e.count(`SELECT COUNT(*) FROM system_notices WHERE kind = 'version.security'`)
			mails := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'mail'`)
			if notices != want || mails != want {
				t.Errorf("%d notices and %d mails, want %d", notices, mails, want)
			}
		}
		day := func() { now = now.Add(versionEvery) }

		// A build without a version, and one where it is switched off, never ask.
		e.Version = "dev"
		is(look(0), "off", "", false)
		e.Version = "1.8.0"
		must(e.SetSettings(ctx, e.owner, SettingsInput{VersionCheck: ptr(false)}))(t)
		is(look(0), "off", "", false)
		must(e.SetSettings(ctx, e.owner, SettingsInput{VersionCheck: ptr(true)}))(t)

		// Once a day, also after a failure or a restart.
		page.down = true
		is(look(1), "unknown", "", false)
		now = now.Add(23 * time.Hour)
		is(look(0), "unknown", "", false)
		now = now.Add(time.Hour)
		page.down = false
		if got := look(1); got.State != "current" || deref64(got.CheckedAt) != now.UnixMilli() {
			t.Errorf("got %+v", got)
		}
		day()
		is(look(1), "current", "", false) // Nothing new, by the etag.
		if page.asked[len(page.asked)-1].Header.Get("If-None-Match") == "" {
			t.Error("the etag was not sent")
		}

		// The question has nothing in it about who asks.
		for _, r := range page.asked {
			if got := r.Method + " " + r.URL.String(); got != "GET https://api.github.com/repos/emresimseeek/kura/releases?per_page=30" {
				t.Errorf("asked for %s", got)
			}
			names := slices.Sorted(maps.Keys(r.Header))
			names = slices.DeleteFunc(names, func(n string) bool { return n == "If-None-Match" })
			if !slices.Equal(names, []string{"Accept", "User-Agent", "X-Github-Api-Version"}) || r.UserAgent() != "Kura" {
				t.Errorf("the headers tell more than they should: %v", r.Header)
			}
		}

		page.list = append(page.list, github.Release{Tag: "v1.9.0", PublishedAt: time.UnixMilli(6000)})
		day()
		got := look(1)
		is(got, "available", "1.9.0", false)
		if got.URL != "https://github.com/emresimseeek/kura/releases/tag/v1.9.0" || deref64(got.ReleasedAt) != 6000 {
			t.Errorf("got %+v", got)
		}
		told(0)

		// A repair is told once, however often it is seen, also with a newer version.
		page.list = append(page.list, github.Release{Tag: "v1.9.1", Notes: "### Security\n\n- A fault"})
		day()
		is(look(1), "available", "1.9.1", true)
		told(1)
		page.list = append(page.list, github.Release{Tag: "v1.10.0"})
		day()
		is(look(1), "available", "1.10.0", true)
		told(1)

		// An update shows at once, and an old version on purpose tells nobody again.
		e.Version = "1.9.1"
		is(look(0), "available", "1.10.0", false)
		e.Version = "1.10.0"
		is(look(0), "current", "", false)
		e.Version = "1.8.0"
		day()
		is(look(1), "available", "1.10.0", true)
		told(1)

		// What was withdrawn is gone at the next look.
		page.list = page.list[:1]
		day()
		is(look(1), "current", "", false)

		// Switched off while the answer was on its way.
		page.list = append(page.list, github.Release{Tag: "v2.0.0", Notes: "## Security\n"})
		page.meanwhile = func() {
			must(e.SetSettings(ctx, e.owner, SettingsInput{VersionCheck: ptr(false)}))(t)
		}
		day()
		is(look(1), "off", "", false)
		page.meanwhile = nil
		must(e.SetSettings(ctx, e.owner, SettingsInput{VersionCheck: ptr(true)}))(t)
		is(look(0), "current", "", false)
		told(1)

		// After a week without an answer the page says so.
		page.down = true
		now = now.Add(versionPatience)
		is(look(1), "unknown", "", false)

		// Another server that took over meanwhile has asked already.
		page.down = false
		page.meanwhile = func() { e.sql(`UPDATE settings SET value = '{"tried":1}' WHERE key = 'version_seen'`) }
		day()
		is(look(1), "unknown", "", false)
		told(1)
	})
}

func deref64(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}
