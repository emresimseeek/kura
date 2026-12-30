package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/update"
)

func testManifest(ver string, needsApproval bool, minCO string) update.ImageManifest {
	if minCO == "" {
		minCO = "2.4.0"
		if needsApproval {
			minCO = ver
		}
	}
	return update.ImageManifest{
		Version: ver,
		Images: map[string]string{
			"kura":         "sha256:" + strings.Repeat("a", 64),
			"kura-runner":  "sha256:" + strings.Repeat("b", 64),
			"kura-builder": "sha256:" + strings.Repeat("c", 64),
		},
		NeedsApproval:        needsApproval,
		MinChangeoverVersion: minCO,
	}
}

func TestDecideAutoUpdateTable(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	oldPub := now.Add(-48 * time.Hour)
	newPub := now.Add(-2 * time.Hour)

	cases := []struct {
		name         string
		in           AutoUpdateInput
		wantAction   string
		wantReason   string
		wantVersion  string
		wantUntil    bool
		wantChangeOK bool
	}{
		{
			name:       "dev build does nothing",
			in:         AutoUpdateInput{Running: "dev", Now: now, Mode: "major"},
			wantAction: "nothing",
			wantReason: "dev_build",
		},
		{
			name:       "off waits",
			in:         AutoUpdateInput{Running: "2.5.0", Now: now, Mode: "off"},
			wantAction: "wait",
			wantReason: "off",
		},
		{
			name:       "paused waits",
			in:         AutoUpdateInput{Running: "2.5.0", Now: now, Mode: "major", Paused: true},
			wantAction: "wait",
			wantReason: "paused",
		},
		{
			name: "ignores drafts, prereleases, and older versions",
			in: AutoUpdateInput{
				Running: "2.5.0", Now: now, Mode: "major",
				Releases: []github.Release{
					{Tag: "v2.4.9", PublishedAt: oldPub},
					{Tag: "v2.5.0", PublishedAt: oldPub},
					{Tag: "v2.5.1", Draft: true, PublishedAt: oldPub},
					{Tag: "v2.5.2", Prerelease: true, PublishedAt: oldPub},
					{Tag: "v2.6.0-rc.1", PublishedAt: oldPub},
				},
			},
			wantAction: "nothing",
			wantReason: "up_to_date",
		},
		{
			name: "minor mode waits when only next second or first number available",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor",
				Releases: []github.Release{
					{Tag: "v2.5.0", PublishedAt: oldPub},
					{Tag: "v3.0.0", PublishedAt: oldPub},
				},
			},
			wantAction:  "wait",
			wantReason:  "out_of_range",
			wantVersion: "3.0.0",
		},
		{
			name: "major mode waits when only next major available",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "major",
				Releases: []github.Release{{Tag: "v3.0.0", PublishedAt: oldPub}},
			},
			wantAction:  "wait",
			wantReason:  "out_of_range",
			wantVersion: "3.0.0",
		},
		{
			name: "rolled back version waits",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor", RolledBack: []string{"2.4.3"},
				Releases: []github.Release{{Tag: "v2.4.3", PublishedAt: oldPub}},
			},
			wantAction:  "wait",
			wantReason:  "rolled_back",
			wantVersion: "2.4.3",
		},
		{
			name: "missing manifest waits without bad signature alarm",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor",
				Releases: []github.Release{{Tag: "v2.4.3", PublishedAt: oldPub}},
				FetchManifest: func(context.Context, string) (update.ImageManifest, error) {
					return update.ImageManifest{}, update.ErrManifestMissing
				},
			},
			wantAction:  "wait",
			wantReason:  "no_manifest",
			wantVersion: "2.4.3",
		},
		{
			name: "bad signature is its own answer",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor",
				Releases: []github.Release{{Tag: "v2.4.3", PublishedAt: oldPub}},
				FetchManifest: func(context.Context, string) (update.ImageManifest, error) {
					return update.ImageManifest{}, fmt.Errorf("%w: forged", update.ErrBadSignature)
				},
			},
			wantAction:  "bad_signature",
			wantReason:  "bad_signature",
			wantVersion: "2.4.3",
		},
		{
			name: "needs approval waits until approved",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "major", WaitHours: 24,
				Releases: []github.Release{{Tag: "v2.5.0", PublishedAt: oldPub}},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, true, "2.5.0"), nil
				},
			},
			wantAction:  "wait",
			wantReason:  "needs_approval",
			wantVersion: "2.5.0",
		},
		{
			name: "approved breaking release installs with changeover_allowed false",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "major", WaitHours: 24, Approved: "2.5.0",
				Releases: []github.Release{{Tag: "v2.5.0", PublishedAt: oldPub}},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, true, "2.5.0"), nil
				},
			},
			wantAction:   "install",
			wantVersion:  "2.5.0",
			wantChangeOK: false,
		},
		{
			name: "younger than waiting time waits with until",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor", WaitHours: 24,
				Releases: []github.Release{{Tag: "v2.4.3", PublishedAt: newPub}},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, false, "2.4.0"), nil
				},
			},
			wantAction:  "wait",
			wantReason:  "waiting_time",
			wantVersion: "2.4.3",
			wantUntil:   true,
		},
		{
			name: "quiet hours daytime waits with until",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor", WaitHours: 24,
				QuietStart: "09:00", QuietEnd: "17:00", QuietTZ: "UTC",
				Releases: []github.Release{{Tag: "v2.4.3", PublishedAt: oldPub}},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, false, "2.4.0"), nil
				},
			},
			wantAction:  "wait",
			wantReason:  "quiet_hours",
			wantVersion: "2.4.3",
			wantUntil:   true,
		},
		{
			name: "quiet hours overnight waits with until",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: time.Date(2026, 6, 15, 23, 30, 0, 0, time.UTC), Mode: "minor", WaitHours: 24,
				QuietStart: "22:00", QuietEnd: "06:00", QuietTZ: "UTC",
				Releases: []github.Release{{Tag: "v2.4.3", PublishedAt: oldPub}},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, false, "2.4.0"), nil
				},
			},
			wantAction:  "wait",
			wantReason:  "quiet_hours",
			wantVersion: "2.4.3",
			wantUntil:   true,
		},
		{
			name: "install now skips waiting time and quiet hours",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor", WaitHours: 24,
				QuietStart: "09:00", QuietEnd: "17:00", QuietTZ: "UTC",
				InstallNow: "2.4.3",
				Releases:   []github.Release{{Tag: "v2.4.3", PublishedAt: newPub}},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, false, "2.4.0"), nil
				},
			},
			wantAction:   "install",
			wantVersion:  "2.4.3",
			wantChangeOK: true,
		},
		{
			name: "minor mode picks highest 2.4.x and ignores 2.5.0",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor", WaitHours: 24,
				Releases: []github.Release{
					{Tag: "v2.5.0", PublishedAt: oldPub},
					{Tag: "v2.4.3", PublishedAt: oldPub},
					{Tag: "v2.4.5", PublishedAt: oldPub},
				},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, false, "2.4.0"), nil
				},
			},
			wantAction:   "install",
			wantVersion:  "2.4.5",
			wantChangeOK: true,
		},
		{
			name: "blue-green layout waits with changeover_not_allowed",
			in: AutoUpdateInput{
				Running: "2.4.2", Layout: "blue-green", Now: now, Mode: "major", WaitHours: 24, Approved: "2.5.0",
				Releases: []github.Release{{Tag: "v2.5.0", PublishedAt: oldPub}},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, true, "2.5.0"), nil
				},
			},
			wantAction:  "wait",
			wantReason:  "changeover_not_allowed",
			wantVersion: "2.5.0",
		},
		{
			name: "failed before waits 1h after first failure",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor", WaitHours: 24,
				Failures: map[string]autoUpdateFailure{"2.4.3": {Count: 1, LastAt: now.Add(-30 * time.Minute).UnixMilli()}},
				Releases: []github.Release{{Tag: "v2.4.3", PublishedAt: oldPub}},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, false, "2.4.0"), nil
				},
			},
			wantAction:  "wait",
			wantReason:  "failed_before",
			wantVersion: "2.4.3",
			wantUntil:   true,
		},
		{
			name: "failed before retries after 1h",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor", WaitHours: 24,
				Failures: map[string]autoUpdateFailure{"2.4.3": {Count: 1, LastAt: now.Add(-61 * time.Minute).UnixMilli()}},
				Releases: []github.Release{{Tag: "v2.4.3", PublishedAt: oldPub}},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, false, "2.4.0"), nil
				},
			},
			wantAction:   "install",
			wantVersion:  "2.4.3",
			wantChangeOK: true,
		},
		{
			name: "failed before waits 6h after second failure",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor", WaitHours: 24,
				Failures: map[string]autoUpdateFailure{"2.4.3": {Count: 2, LastAt: now.Add(-2 * time.Hour).UnixMilli()}},
				Releases: []github.Release{{Tag: "v2.4.3", PublishedAt: oldPub}},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, false, "2.4.0"), nil
				},
			},
			wantAction:  "wait",
			wantReason:  "failed_before",
			wantVersion: "2.4.3",
			wantUntil:   true,
		},
		{
			name: "failed before waits 24h after third failure",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor", WaitHours: 24,
				Failures: map[string]autoUpdateFailure{"2.4.3": {Count: 3, LastAt: now.Add(-12 * time.Hour).UnixMilli()}},
				Releases: []github.Release{{Tag: "v2.4.3", PublishedAt: oldPub}},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, false, "2.4.0"), nil
				},
			},
			wantAction:  "wait",
			wantReason:  "failed_before",
			wantVersion: "2.4.3",
			wantUntil:   true,
		},
		{
			name: "failed before stops retrying after fourth failure without install now",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor", WaitHours: 24,
				Failures: map[string]autoUpdateFailure{"2.4.3": {Count: 4, LastAt: now.Add(-72 * time.Hour).UnixMilli()}},
				Releases: []github.Release{{Tag: "v2.4.3", PublishedAt: oldPub}},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, false, "2.4.0"), nil
				},
			},
			wantAction:  "wait",
			wantReason:  "failed_before",
			wantVersion: "2.4.3",
		},
		{
			name: "install now lifts fourth failure and rolled back",
			in: AutoUpdateInput{
				Running: "2.4.2", Now: now, Mode: "minor", WaitHours: 24, InstallNow: "2.4.3",
				RolledBack: []string{"2.4.3"},
				Failures:   map[string]autoUpdateFailure{"2.4.3": {Count: 4, LastAt: now.Add(-72 * time.Hour).UnixMilli()}},
				Releases:   []github.Release{{Tag: "v2.4.3", PublishedAt: oldPub}},
				FetchManifest: func(_ context.Context, v string) (update.ImageManifest, error) {
					return testManifest(v, false, "2.4.0"), nil
				},
			},
			wantAction:   "install",
			wantVersion:  "2.4.3",
			wantChangeOK: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecideAutoUpdate(ctx, tc.in)
			if err != nil {
				t.Fatalf("DecideAutoUpdate: %v", err)
			}
			if got.Action != tc.wantAction || got.Reason != tc.wantReason || got.Version != tc.wantVersion {
				t.Fatalf("got %+v, want action=%q reason=%q version=%q", got, tc.wantAction, tc.wantReason, tc.wantVersion)
			}
			if tc.wantAction == "install" && tc.in.InstallNow != "" && !got.InstallNow {
				t.Fatalf("expected install_now=true, got %+v", got)
			}
			if tc.wantUntil && (got.Until == nil || *got.Until <= tc.in.Now.UnixMilli()) {
				t.Fatalf("expected future until timestamp, got %v", got.Until)
			}
			if !tc.wantUntil && tc.wantReason == "failed_before" && got.Until != nil {
				t.Fatalf("expected permanent failed_before with nil until, got %v", *got.Until)
			}
			if tc.wantAction == "install" && got.ChangeoverAllowed != tc.wantChangeOK {
				t.Fatalf("changeover_allowed = %v, want %v", got.ChangeoverAllowed, tc.wantChangeOK)
			}
		})
	}
}

type fakeReleaseTransport struct {
	releases []github.Release
	assets   map[string][]byte
}

func (f *fakeReleaseTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "api.github.com" {
		raw := toJSON(f.releases)
		etag := `"` + hashToken(raw) + `"`
		if r.Header.Get("If-None-Match") == etag {
			return &http.Response{StatusCode: http.StatusNotModified, Body: http.NoBody, Header: http.Header{"Etag": {etag}}, Request: r}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(raw)),
			Header:     http.Header{"Etag": {etag}, "Content-Type": {"application/json"}},
			Request:    r,
		}, nil
	}
	body, ok := f.assets[r.URL.Path]
	if !ok {
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("missing")), Header: http.Header{}, Request: r}, nil
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(string(body))),
		Header:     http.Header{},
		Request:    r,
	}, nil
}

func signTestAssets(priv ed25519.PrivateKey, ver string, manifest update.ImageManifest) map[string][]byte {
	imgBytes, _ := json.Marshal(manifest)
	sum := sha256.Sum256(imgBytes)
	sums := []byte(fmt.Sprintf("%s  images.json\n", hex.EncodeToString(sum[:])))
	sig := ed25519.Sign(priv, update.CanonicalMessage(ver, sums))
	base := "/emresimseeek/kura/releases/download/v" + ver
	return map[string][]byte{
		base + "/images.json":    imgBytes,
		base + "/SHA256SUMS":     sums,
		base + "/SHA256SUMS.sig": sig,
	}
}

func TestAutoUpdateNextReportsAndOverdue(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		otherPub, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}

		now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.Version = "2.5.0"
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		e.owner.IsAdmin = true
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"

		mode := "minor"
		waitHours := 24
		must(e.SetSettings(ctx, e.owner, SettingsInput{AutoUpdateMode: &mode, AutoUpdateWaitHours: &waitHours}))(t)

		pubAt := now.Add(-30 * time.Hour)
		ft := &fakeReleaseTransport{
			releases: []github.Release{{Tag: "v2.5.1", PublishedAt: pubAt}},
			assets:   signTestAssets(priv, "2.5.1", testManifest("2.5.1", false, "2.4.0")),
		}
		e.HTTP = &http.Client{Transport: ft}

		// Valid signed release returns install.
		opts := update.Options{
			PublicKeys: []string{hex.EncodeToString(pub)},
			HTTPClient: e.HTTP,
		}
		dec, err := e.AutoUpdateNext(ctx, now, "auto", opts)
		if err != nil || dec.Action != "install" || dec.Version != "2.5.1" || !dec.ChangeoverAllowed {
			t.Fatalf("valid next = %+v (err=%v)", dec, err)
		}

		// Withdrawn release is never installed on the following check.
		ft.releases = nil
		dec, err = e.AutoUpdateNext(ctx, now.Add(5*time.Minute), "auto", opts)
		if err != nil || dec.Action != "nothing" {
			t.Fatalf("withdrawn next = %+v (err=%v)", dec, err)
		}

		// Wrong signature alerts admins once (inbox + mail) and never installs.
		ft.releases = []github.Release{{Tag: "v2.5.2", PublishedAt: pubAt}}
		ft.assets = signTestAssets(priv, "2.5.2", testManifest("2.5.2", false, "2.4.0"))
		badOpts := update.Options{
			PublicKeys: []string{hex.EncodeToString(otherPub)},
			HTTPClient: e.HTTP,
		}
		for range 2 {
			dec, err = e.AutoUpdateNext(ctx, now.Add(10*time.Minute), "auto", badOpts)
			if err != nil || dec.Action != "bad_signature" {
				t.Fatalf("bad sig next = %+v (err=%v)", dec, err)
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE kind = ?`, noticeAutoUpdateBadSig); n != 1 {
			t.Fatalf("bad signature notices = %d, want 1", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'mail'`); n != 1 {
			t.Fatalf("bad signature mails = %d, want 1", n)
		}

		// Report rules: started has no notice; installed has inbox only; rolled-back and failed add mail once.
		e.ok(e.RecordAutoUpdateReport(ctx, now, "started", "2.5.1", ""))
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE kind LIKE 'autoupdate.%' AND kind <> ?`, noticeAutoUpdateBadSig); n != 0 {
			t.Fatalf("started must not notify, got %d", n)
		}
		e.ok(e.RecordAutoUpdateReport(ctx, now, "installed", "2.5.1", "ok"))
		e.ok(e.RecordAutoUpdateReport(ctx, now, "installed", "2.5.1", "ok again"))
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE kind = ?`, noticeAutoUpdateInstalled); n != 1 {
			t.Fatalf("installed notices = %d, want 1", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'mail'`); n != 1 {
			t.Fatalf("installed must not send mail, mails = %d", n)
		}

		e.ok(e.RecordAutoUpdateReport(ctx, now, "rolled-back", "2.5.3", "5xx rate"))
		e.ok(e.RecordAutoUpdateReport(ctx, now, "rolled-back", "2.5.3", "dup"))
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE kind = ?`, noticeAutoUpdateRolledBack); n != 1 {
			t.Fatalf("rolled-back notices = %d, want 1", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'mail'`); n != 2 {
			t.Fatalf("rolled-back should send 1 mail, total mails = %d", n)
		}

		e.ok(e.RecordAutoUpdateReport(ctx, now, "failed", "2.5.4", "backup failed"))
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE kind = ?`, noticeAutoUpdateFailed); n != 1 {
			t.Fatalf("failed notices = %d, want 1", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'mail'`); n != 3 {
			t.Fatalf("failed should send 1 mail, total mails = %d", n)
		}

		// Rolled-back version is skipped by DecideAutoUpdate / next.
		ft.releases = []github.Release{{Tag: "v2.5.3", PublishedAt: pubAt}}
		ft.assets = signTestAssets(priv, "2.5.3", testManifest("2.5.3", false, "2.4.0"))
		dec, err = e.AutoUpdateNext(ctx, now.Add(15*time.Minute), "auto", opts)
		if err != nil || dec.Action != "wait" || dec.Reason != "rolled_back" {
			t.Fatalf("rolled-back version next = %+v (err=%v)", dec, err)
		}

		// Overdue alert fires once when a fitting release is eligible and next has not called in 1h.
		e.sql(`DELETE FROM settings WHERE key = 'version_seen'`)
		seen := versionSeen{
			Checked:    now.UnixMilli(),
			Newest:     "2.5.5",
			ReleasedAt: now.Add(-30 * time.Hour).UnixMilli(),
			Candidates: []releaseBrief{{Tag: "v2.5.5", PublishedAt: now.Add(-30 * time.Hour).UnixMilli()}},
		}
		e.ok(saveSetting(ctx, e.DB.Q(), "version_seen", toJSON(seen)))

		// Recent next call suppresses overdue alert.
		e.ok(e.WatchAutoUpdate(ctx, now.Add(20*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE kind = ?`, noticeAutoUpdateOverdue); n != 0 {
			t.Fatalf("recent next must suppress overdue alert, got %d", n)
		}

		// After >1h without next call, alert fires once.
		later := now.Add(2 * time.Hour)
		e.ok(e.WatchAutoUpdate(ctx, later))
		e.ok(e.WatchAutoUpdate(ctx, later.Add(time.Hour)))
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE kind = ?`, noticeAutoUpdateOverdue); n != 1 {
			t.Fatalf("overdue notices = %d, want 1", n)
		}

		// Quiet window validation and non-admin refusal.
		member := e.join("Sam Member", "member")
		if _, err := e.AllowAutoUpdateVersion(ctx, member, "2.5.5"); err == nil {
			t.Fatal("non-admin must not allow versions")
		}
		if _, err := e.RequestAutoUpdateInstallNow(ctx, member, "2.5.5"); err == nil {
			t.Fatal("non-admin must not request install now")
		}
		if st, err := e.AllowAutoUpdateVersion(ctx, e.owner, "2.5.5"); err != nil || st.ApprovedVersion != "2.5.5" {
			t.Fatalf("admin allow = %+v (err=%v)", st, err)
		}
		if st, err := e.RequestAutoUpdateInstallNow(ctx, e.owner, "2.5.5"); err != nil || st.InstallNowVersion != "2.5.5" {
			t.Fatalf("admin install now = %+v (err=%v)", st, err)
		}
		if _, err := e.RequestAutoUpdateInstallNow(ctx, e.owner, "2.4.0"); err == nil {
			t.Fatal("install now must refuse older version")
		}
		qStart := "09:00"
		if _, err := e.SetSettings(ctx, e.owner, SettingsInput{AutoUpdateQuietStart: &qStart}); err == nil {
			t.Fatal("quiet start without end must be rejected")
		}
		qEnd := "09:00"
		if _, err := e.SetSettings(ctx, e.owner, SettingsInput{AutoUpdateQuietStart: &qStart, AutoUpdateQuietEnd: &qEnd}); err == nil {
			t.Fatal("equal quiet start and end must be rejected")
		}
		qEnd = "17:00"
		must(e.SetSettings(ctx, e.owner, SettingsInput{AutoUpdateQuietStart: &qStart, AutoUpdateQuietEnd: &qEnd}))(t)
	})
}

type trackingReleaseTransport struct {
	fakeReleaseTransport
	down         bool
	manifestDown bool
	lastIfNone   string
	releaseCalls int
}

func (f *trackingReleaseTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "api.github.com" {
		f.releaseCalls++
		f.lastIfNone = r.Header.Get("If-None-Match")
		if f.down {
			return &http.Response{
				StatusCode: http.StatusBadGateway,
				Body:       io.NopCloser(strings.NewReader("down")),
				Header:     http.Header{},
				Request:    r,
			}, nil
		}
	} else if f.manifestDown {
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Body:       io.NopCloser(strings.NewReader("manifest down")),
			Header:     http.Header{},
			Request:    r,
		}, nil
	}
	return f.fakeReleaseTransport.RoundTrip(r)
}

func TestAutoUpdateStatusStates(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC).UnixMilli()
	retryAt := base + int64(time.Hour/time.Millisecond)

	cases := []struct {
		name          string
		st            autoUpdateState
		running       string
		now           int64
		wantAction    string
		wantReason    string
		wantCandidate string
		wantUntil     *int64
	}{
		{
			name: "ready to install newer candidate",
			st: autoUpdateState{
				LastNextAt:    base,
				LastAction:    "install",
				LastCandidate: "2.6.1",
			},
			running:       "2.6.0",
			now:           base + 1000,
			wantAction:    "install",
			wantCandidate: "2.6.1",
		},
		{
			name: "candidate equal to running without started report is up to date",
			st: autoUpdateState{
				LastNextAt:    base,
				LastAction:    "install",
				LastCandidate: "2.6.1",
			},
			running:    "2.6.1",
			now:        base + 1000,
			wantAction: "nothing",
			wantReason: "up_to_date",
		},
		{
			name: "candidate older than running is up to date",
			st: autoUpdateState{
				LastNextAt:    base,
				LastAction:    "install",
				LastCandidate: "2.6.1",
			},
			running:    "2.6.2",
			now:        base + 1000,
			wantAction: "nothing",
			wantReason: "up_to_date",
		},
		{
			name: "started before switch shows installing",
			st: autoUpdateState{
				LastNextAt:    base,
				LastAction:    "install",
				LastCandidate: "2.6.1",
				Reports:       []AutoUpdateReport{{State: "started", Version: "2.6.1", At: base + 1000}},
			},
			running:       "2.6.0",
			now:           base + 2000,
			wantAction:    "installing",
			wantCandidate: "2.6.1",
		},
		{
			name: "started at same millisecond as last check shows installing",
			st: autoUpdateState{
				LastNextAt:    base,
				LastAction:    "install",
				LastCandidate: "2.6.1",
				Reports:       []AutoUpdateReport{{State: "started", Version: "2.6.1", At: base}},
			},
			running:       "2.6.0",
			now:           base,
			wantAction:    "installing",
			wantCandidate: "2.6.1",
		},
		{
			name: "switched to target version before installed shows watching",
			st: autoUpdateState{
				LastNextAt:    base,
				LastAction:    "install",
				LastCandidate: "2.6.1",
				Reports:       []AutoUpdateReport{{State: "started", Version: "2.6.1", At: base + 1000}},
			},
			running:       "2.6.1",
			now:           base + 2000,
			wantAction:    "watching",
			wantCandidate: "2.6.1",
		},
		{
			name: "old started before last_next_at does not hold page in installing",
			st: autoUpdateState{
				LastNextAt:    base + 5000,
				LastAction:    "install",
				LastCandidate: "2.6.1",
				Reports:       []AutoUpdateReport{{State: "started", Version: "2.6.1", At: base + 1000}},
			},
			running:       "2.6.0",
			now:           base + 6000,
			wantAction:    "install",
			wantCandidate: "2.6.1",
		},
		{
			name: "old started before last_next_at does not hold page in watching",
			st: autoUpdateState{
				LastNextAt: base + 5000,
				LastAction: "nothing",
				LastReason: "up_to_date",
				Reports:    []AutoUpdateReport{{State: "started", Version: "2.6.1", At: base + 1000}},
			},
			running:    "2.6.1",
			now:        base + 6000,
			wantAction: "nothing",
			wantReason: "up_to_date",
		},
		{
			name: "installed report clears ready state while last_next_at stays old",
			st: autoUpdateState{
				LastNextAt:    base,
				LastAction:    "install",
				LastCandidate: "2.6.1",
				Reports:       []AutoUpdateReport{{State: "installed", Version: "2.6.1", At: base + 1800_000}},
			},
			running:    "2.6.1",
			now:        base + 3600_000,
			wantAction: "nothing",
			wantReason: "up_to_date",
		},
		{
			name: "rolled-back report shows rolled_back immediately",
			st: autoUpdateState{
				LastNextAt:    base,
				LastAction:    "install",
				LastCandidate: "2.6.1",
				Reports:       []AutoUpdateReport{{State: "rolled-back", Version: "2.6.1", At: base + 5000}},
			},
			running:       "2.6.0",
			now:           base + 6000,
			wantAction:    "wait",
			wantReason:    "rolled_back",
			wantCandidate: "2.6.1",
		},
		{
			name: "rolled-back report for already running version is up to date",
			st: autoUpdateState{
				LastNextAt:    base,
				LastAction:    "install",
				LastCandidate: "2.6.1",
				Reports:       []AutoUpdateReport{{State: "rolled-back", Version: "2.6.1", At: base + 5000}},
			},
			running:    "2.6.1",
			now:        base + 6000,
			wantAction: "nothing",
			wantReason: "up_to_date",
		},
		{
			name: "failed report shows failed_before with active retry deadline",
			st: autoUpdateState{
				LastNextAt:    base,
				LastAction:    "install",
				LastCandidate: "2.6.1",
				Failures:      map[string]autoUpdateFailure{"2.6.1": {Count: 1, LastAt: base}},
				Reports:       []AutoUpdateReport{{State: "failed", Version: "2.6.1", At: base}},
			},
			running:       "2.6.0",
			now:           base + 1000,
			wantAction:    "wait",
			wantReason:    "failed_before",
			wantCandidate: "2.6.1",
			wantUntil:     &retryAt,
		},
		{
			name: "failed report omits expired retry deadline",
			st: autoUpdateState{
				LastNextAt:    base,
				LastAction:    "install",
				LastCandidate: "2.6.1",
				Failures:      map[string]autoUpdateFailure{"2.6.1": {Count: 1, LastAt: base}},
				Reports:       []AutoUpdateReport{{State: "failed", Version: "2.6.1", At: base}},
			},
			running:       "2.6.0",
			now:           retryAt + 1000,
			wantAction:    "wait",
			wantReason:    "failed_before",
			wantCandidate: "2.6.1",
		},
		{
			name: "failed report after fourth attempt has no deadline",
			st: autoUpdateState{
				LastNextAt:    base,
				LastAction:    "install",
				LastCandidate: "2.6.1",
				Failures:      map[string]autoUpdateFailure{"2.6.1": {Count: 4, LastAt: base}},
				Reports:       []AutoUpdateReport{{State: "failed", Version: "2.6.1", At: base}},
			},
			running:       "2.6.0",
			now:           base + 1000,
			wantAction:    "wait",
			wantReason:    "failed_before",
			wantCandidate: "2.6.1",
		},
		{
			name: "rolled-back holds across failed check that moved last_next_at",
			st: autoUpdateState{
				LastNextAt:     base + 5000,
				LastDecisionAt: base,
				LastAction:     "install",
				LastCandidate:  "2.6.1",
				RolledBack:     []string{"2.6.1"},
				Reports:        []AutoUpdateReport{{State: "rolled-back", Version: "2.6.1", At: base + 1000}},
			},
			running:       "2.6.0",
			now:           base + 6000,
			wantAction:    "wait",
			wantReason:    "rolled_back",
			wantCandidate: "2.6.1",
		},
		{
			name: "failed holds across failed check even after retry window expires",
			st: autoUpdateState{
				LastNextAt:     retryAt + 5000,
				LastDecisionAt: base,
				LastAction:     "install",
				LastCandidate:  "2.6.1",
				Failures:       map[string]autoUpdateFailure{"2.6.1": {Count: 1, LastAt: base + 1000}},
				Reports:        []AutoUpdateReport{{State: "failed", Version: "2.6.1", At: base + 1000}},
			},
			running:       "2.6.0",
			now:           retryAt + 6000,
			wantAction:    "wait",
			wantReason:    "failed_before",
			wantCandidate: "2.6.1",
		},
		{
			name: "legacy state without last_decision_at keeps rolled_back from RolledBack",
			st: autoUpdateState{
				LastNextAt:    base + 5000,
				LastAction:    "install",
				LastCandidate: "2.6.1",
				RolledBack:    []string{"2.6.1"},
				Reports:       []AutoUpdateReport{{State: "rolled-back", Version: "2.6.1", At: base + 1000}},
			},
			running:       "2.6.0",
			now:           base + 6000,
			wantAction:    "wait",
			wantReason:    "rolled_back",
			wantCandidate: "2.6.1",
		},
		{
			name: "legacy state without last_decision_at keeps failed_before during retry backoff",
			st: autoUpdateState{
				LastNextAt:    base + 5000,
				LastAction:    "install",
				LastCandidate: "2.6.1",
				Failures:      map[string]autoUpdateFailure{"2.6.1": {Count: 1, LastAt: base}},
				Reports:       []AutoUpdateReport{{State: "failed", Version: "2.6.1", At: base}},
			},
			running:       "2.6.0",
			now:           base + 6000,
			wantAction:    "wait",
			wantReason:    "failed_before",
			wantCandidate: "2.6.1",
			wantUntil:     &retryAt,
		},
		{
			name: "legacy state without last_decision_at keeps permanent failed_before",
			st: autoUpdateState{
				LastNextAt:    base + 5000,
				LastAction:    "install",
				LastCandidate: "2.6.1",
				Failures:      map[string]autoUpdateFailure{"2.6.1": {Count: 4, LastAt: base}},
				Reports:       []AutoUpdateReport{{State: "failed", Version: "2.6.1", At: base}},
			},
			running:       "2.6.0",
			now:           retryAt + 6000,
			wantAction:    "wait",
			wantReason:    "failed_before",
			wantCandidate: "2.6.1",
		},
		{
			name: "started before failed check still counts as over",
			st: autoUpdateState{
				LastNextAt:     base + 5000,
				LastDecisionAt: base,
				LastAction:     "install",
				LastCandidate:  "2.6.1",
				Reports:        []AutoUpdateReport{{State: "started", Version: "2.6.1", At: base + 1000}},
			},
			running:       "2.6.0",
			now:           base + 6000,
			wantAction:    "install",
			wantCandidate: "2.6.1",
		},
		{
			name: "install now shows install after decision follows rolled-back",
			st: autoUpdateState{
				LastNextAt:        base + 5000,
				LastDecisionAt:    base + 5000,
				LastAction:        "install",
				LastCandidate:     "2.6.1",
				InstallNowVersion: "2.6.1",
				RolledBack:        []string{"2.6.1"},
				Reports:           []AutoUpdateReport{{State: "rolled-back", Version: "2.6.1", At: base + 1000}},
			},
			running:       "2.6.0",
			now:           base + 6000,
			wantAction:    "install",
			wantCandidate: "2.6.1",
		},
		{
			name: "install now shows install after decision follows failed",
			st: autoUpdateState{
				LastNextAt:        base + 5000,
				LastDecisionAt:    base + 5000,
				LastAction:        "install",
				LastCandidate:     "2.6.1",
				InstallNowVersion: "2.6.1",
				Failures:          map[string]autoUpdateFailure{"2.6.1": {Count: 4, LastAt: base}},
				Reports:           []AutoUpdateReport{{State: "failed", Version: "2.6.1", At: base + 1000}},
			},
			running:       "2.6.0",
			now:           base + 6000,
			wantAction:    "install",
			wantCandidate: "2.6.1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			action, reason, candidate, until := resolveAutoUpdateStatus(tc.st, tc.running, tc.now)
			if action != tc.wantAction || reason != tc.wantReason || candidate != tc.wantCandidate {
				t.Fatalf("got (%q, %q, %q), want (%q, %q, %q)", action, reason, candidate, tc.wantAction, tc.wantReason, tc.wantCandidate)
			}
			gotUntil := deref64(until)
			wantUntil := deref64(tc.wantUntil)
			if gotUntil != wantUntil {
				t.Fatalf("wait_until = %d, want %d", gotUntil, wantUntil)
			}
		})
	}
}

func TestSystemAutoUpdateFlowAndReleaseCheckTime(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}

		now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.Version = "2.6.0"
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		e.owner.IsAdmin = true

		// Simulate CheckVersion having checked 20 hours ago when 2.6.0 was newest.
		oldCheck := now.Add(-20 * time.Hour).UnixMilli()
		e.ok(saveSetting(ctx, e.DB.Q(), "version_seen", toJSON(versionSeen{
			Tried:   oldCheck,
			Checked: oldCheck,
			Newest:  "2.6.0",
		})))

		pubAt := now.Add(-30 * time.Hour)
		ft := &trackingReleaseTransport{
			fakeReleaseTransport: fakeReleaseTransport{
				releases: []github.Release{{Tag: "v2.6.1", PublishedAt: pubAt, Notes: "### Security\n\n- Fix"}},
				assets:   signTestAssets(priv, "2.6.1", testManifest("2.6.1", false, "2.4.0")),
			},
		}
		e.HTTP = &http.Client{Transport: ft}
		opts := update.Options{
			PublicKeys: []string{hex.EncodeToString(pub)},
			HTTPClient: e.HTTP,
		}

		// Mode off, paused, and failed GitHub calls must not advance System.Update.CheckedAt.
		if _, err := e.AutoUpdateNext(ctx, now, "auto", opts); err != nil {
			t.Fatalf("off next: %v", err)
		}
		sys := must(e.System(ctx, e.owner))(t)
		if deref64(sys.Update.CheckedAt) != oldCheck {
			t.Fatalf("off next changed update checked_at: %v", sys.Update.CheckedAt)
		}

		mode := "minor"
		paused := true
		waitHours := 24
		must(e.SetSettings(ctx, e.owner, SettingsInput{
			AutoUpdateMode:      &mode,
			AutoUpdatePaused:    &paused,
			AutoUpdateWaitHours: &waitHours,
		}))(t)
		if _, err := e.AutoUpdateNext(ctx, now.Add(time.Minute), "auto", opts); err != nil {
			t.Fatalf("paused next: %v", err)
		}
		sys = must(e.System(ctx, e.owner))(t)
		if deref64(sys.Update.CheckedAt) != oldCheck {
			t.Fatalf("paused next changed update checked_at: %v", sys.Update.CheckedAt)
		}

		paused = false
		must(e.SetSettings(ctx, e.owner, SettingsInput{AutoUpdatePaused: &paused}))(t)
		ft.down = true
		if _, err := e.AutoUpdateNext(ctx, now.Add(2*time.Minute), "auto", opts); err == nil {
			t.Fatal("expected error when GitHub is down")
		}
		sys = must(e.System(ctx, e.owner))(t)
		if deref64(sys.Update.CheckedAt) != oldCheck {
			t.Fatalf("failed next changed update checked_at: %v", sys.Update.CheckedAt)
		}

		// Seed a legacy ETag without LastCheckedAt; next must omit If-None-Match once.
		e.ok(e.updateAutoUpdateState(ctx, func(_ *store.Q, cur *autoUpdateState) error {
			cur.ETag = `"legacy-etag"`
			return nil
		}))

		// A successful fetch populates System.Update (including security) and returns install.
		ft.down = false
		t1 := now.Add(3 * time.Minute)
		now = t1
		dec, err := e.AutoUpdateNext(ctx, t1, "auto", opts)
		if err != nil || dec.Action != "install" || dec.Version != "2.6.1" {
			t.Fatalf("next = %+v (err=%v)", dec, err)
		}
		if ft.lastIfNone != "" {
			t.Fatalf("expected empty If-None-Match on upgrade without LastCheckedAt, got %q", ft.lastIfNone)
		}
		sys = must(e.System(ctx, e.owner))(t)
		if sys.Update.State != "available" || sys.Update.Version != "2.6.1" || !sys.Update.Security || deref64(sys.Update.CheckedAt) != t1.UnixMilli() {
			t.Fatalf("update after 200 = %+v", sys.Update)
		}
		if sys.AutoUpdate.LastAction != "install" || sys.AutoUpdate.LastCandidate != "2.6.1" {
			t.Fatalf("auto_update ready = %+v", sys.AutoUpdate)
		}

		// 304 Not Modified advances CheckedAt and keeps version and security metadata.
		t2 := now.Add(5 * time.Minute)
		now = t2
		dec, err = e.AutoUpdateNext(ctx, t2, "auto", opts)
		if err != nil || dec.Action != "install" || dec.Version != "2.6.1" {
			t.Fatalf("304 next = %+v (err=%v)", dec, err)
		}
		if ft.lastIfNone == "" {
			t.Fatal("expected If-None-Match on subsequent check")
		}
		sys = must(e.System(ctx, e.owner))(t)
		if sys.Update.State != "available" || sys.Update.Version != "2.6.1" || !sys.Update.Security || deref64(sys.Update.CheckedAt) != t2.UnixMilli() {
			t.Fatalf("update after 304 = %+v", sys.Update)
		}

		// Started before switch -> installing.
		t3 := now.Add(time.Minute)
		now = t3
		e.ok(e.RecordAutoUpdateReport(ctx, t3, "started", "2.6.1", ""))
		sys = must(e.System(ctx, e.owner))(t)
		if sys.AutoUpdate.LastAction != "installing" || sys.AutoUpdate.LastCandidate != "2.6.1" {
			t.Fatalf("auto_update installing = %+v", sys.AutoUpdate)
		}

		// Switched to 2.6.1 before installed -> watching (and Update is now current).
		e.Version = "2.6.1"
		sys = must(e.System(ctx, e.owner))(t)
		if sys.AutoUpdate.LastAction != "watching" || sys.AutoUpdate.LastCandidate != "2.6.1" {
			t.Fatalf("auto_update watching = %+v", sys.AutoUpdate)
		}
		if sys.Update.State != "current" || deref64(sys.Update.CheckedAt) != t2.UnixMilli() {
			t.Fatalf("update after switch = %+v", sys.Update)
		}

		// Installed -> up to date even though last_next_at is still older.
		t4 := now.Add(30 * time.Minute)
		now = t4
		e.ok(e.RecordAutoUpdateReport(ctx, t4, "installed", "2.6.1", ""))
		sys = must(e.System(ctx, e.owner))(t)
		if sys.AutoUpdate.LastAction != "nothing" || sys.AutoUpdate.LastReason != "up_to_date" || sys.AutoUpdate.LastCandidate != "" {
			t.Fatalf("auto_update installed = %+v", sys.AutoUpdate)
		}

		// Rolled back for a newer release shows rolled_back immediately.
		e.Version = "2.6.0"
		t5 := now.Add(time.Minute)
		now = t5
		e.ok(e.RecordAutoUpdateReport(ctx, t5, "rolled-back", "2.6.1", "unhealthy"))
		sys = must(e.System(ctx, e.owner))(t)
		if sys.AutoUpdate.LastAction != "wait" || sys.AutoUpdate.LastReason != "rolled_back" || sys.AutoUpdate.LastCandidate != "2.6.1" {
			t.Fatalf("auto_update rolled-back = %+v", sys.AutoUpdate)
		}

		// Failed shows failed_before with retry time from failureRetryAt.
		t6 := now.Add(time.Minute)
		now = t6
		e.ok(e.RecordAutoUpdateReport(ctx, t6, "failed", "2.6.2", "backup failed"))
		sys = must(e.System(ctx, e.owner))(t)
		wantRetry := t6.Add(time.Hour).UnixMilli()
		if sys.AutoUpdate.LastAction != "wait" || sys.AutoUpdate.LastReason != "failed_before" || sys.AutoUpdate.LastCandidate != "2.6.2" || deref64(sys.AutoUpdate.WaitUntil) != wantRetry {
			t.Fatalf("auto_update failed = %+v, want wait_until=%d", sys.AutoUpdate, wantRetry)
		}
	})
}

func TestAutoUpdateFailedNextKeepsReportState(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}

		now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.Version = "2.6.0"
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		e.owner.IsAdmin = true

		mode := "minor"
		waitHours := 24
		must(e.SetSettings(ctx, e.owner, SettingsInput{
			AutoUpdateMode:      &mode,
			AutoUpdateWaitHours: &waitHours,
		}))(t)

		pubAt := now.Add(-30 * time.Hour)
		ft := &trackingReleaseTransport{
			fakeReleaseTransport: fakeReleaseTransport{
				releases: []github.Release{{Tag: "v2.6.1", PublishedAt: pubAt}},
				assets:   signTestAssets(priv, "2.6.1", testManifest("2.6.1", false, "2.4.0")),
			},
		}
		e.HTTP = &http.Client{Transport: ft}
		opts := update.Options{
			PublicKeys: []string{hex.EncodeToString(pub)},
			HTTPClient: e.HTTP,
		}

		// Store an install decision for 2.6.1.
		dec, err := e.AutoUpdateNext(ctx, now, "auto", opts)
		if err != nil || dec.Action != "install" || dec.Version != "2.6.1" {
			t.Fatalf("initial next = %+v (err=%v)", dec, err)
		}

		// An old started report counts as over after a failed check.
		now = now.Add(time.Minute)
		e.ok(e.RecordAutoUpdateReport(ctx, now, "started", "2.6.1", ""))
		sys := must(e.System(ctx, e.owner))(t)
		if sys.AutoUpdate.LastAction != "installing" {
			t.Fatalf("expected installing after started, got %+v", sys.AutoUpdate)
		}
		ft.down = true
		now = now.Add(time.Minute)
		if _, err := e.AutoUpdateNext(ctx, now, "auto", opts); err == nil {
			t.Fatal("expected error when GitHub is down after started")
		}
		sys = must(e.System(ctx, e.owner))(t)
		if sys.AutoUpdate.LastAction != "install" || sys.AutoUpdate.LastCandidate != "2.6.1" {
			t.Fatalf("old started must count as over after failed next, got %+v", sys.AutoUpdate)
		}

		// Rolled-back report must hold when a subsequent check fails (GitHub down).
		now = now.Add(time.Minute)
		e.ok(e.RecordAutoUpdateReport(ctx, now, "rolled-back", "2.6.1", "unhealthy"))
		now = now.Add(5 * time.Minute)
		if _, err := e.AutoUpdateNext(ctx, now, "auto", opts); err == nil {
			t.Fatal("expected error when GitHub is down after rolled-back")
		}
		sys = must(e.System(ctx, e.owner))(t)
		if sys.AutoUpdate.LastAction != "wait" || sys.AutoUpdate.LastReason != "rolled_back" || sys.AutoUpdate.LastCandidate != "2.6.1" {
			t.Fatalf("rolled-back lost after failed next: %+v", sys.AutoUpdate)
		}
		if deref64(sys.AutoUpdate.LastNextAt) != now.UnixMilli() {
			t.Fatalf("last_next_at = %v, want %d", sys.AutoUpdate.LastNextAt, now.UnixMilli())
		}

		// Install now for 2.6.1 shows as ready again once a check stores that decision.
		now = now.Add(time.Minute)
		if _, err := e.RequestAutoUpdateInstallNow(ctx, e.owner, "2.6.1"); err != nil {
			t.Fatalf("install now: %v", err)
		}
		ft.down = false
		now = now.Add(time.Minute)
		dec, err = e.AutoUpdateNext(ctx, now, "auto", opts)
		if err != nil || dec.Action != "install" || dec.Version != "2.6.1" {
			t.Fatalf("install now next = %+v (err=%v)", dec, err)
		}
		sys = must(e.System(ctx, e.owner))(t)
		if sys.AutoUpdate.LastAction != "install" || sys.AutoUpdate.LastCandidate != "2.6.1" {
			t.Fatalf("install now must show install after successful next, got %+v", sys.AutoUpdate)
		}

		// Switch to a fresh candidate 2.6.2 and verify failed holds when GitHub or only the manifest is down.
		ft.releases = []github.Release{{Tag: "v2.6.2", PublishedAt: pubAt}}
		ft.assets = signTestAssets(priv, "2.6.2", testManifest("2.6.2", false, "2.4.0"))
		now = now.Add(time.Minute)
		dec, err = e.AutoUpdateNext(ctx, now, "auto", opts)
		if err != nil || dec.Action != "install" || dec.Version != "2.6.2" {
			t.Fatalf("2.6.2 next = %+v (err=%v)", dec, err)
		}

		now = now.Add(time.Minute)
		e.ok(e.RecordAutoUpdateReport(ctx, now, "failed", "2.6.2", "backup failed"))
		wantRetry := now.Add(time.Hour).UnixMilli()

		ft.down = true
		now = now.Add(5 * time.Minute)
		if _, err := e.AutoUpdateNext(ctx, now, "auto", opts); err == nil {
			t.Fatal("expected error when GitHub is down after failed")
		}
		sys = must(e.System(ctx, e.owner))(t)
		if sys.AutoUpdate.LastAction != "wait" || sys.AutoUpdate.LastReason != "failed_before" || sys.AutoUpdate.LastCandidate != "2.6.2" || deref64(sys.AutoUpdate.WaitUntil) != wantRetry {
			t.Fatalf("failed lost after GitHub-down next: %+v", sys.AutoUpdate)
		}

		ft.down = false
		ft.manifestDown = true
		now = now.Add(5 * time.Minute)
		if _, err := e.AutoUpdateNext(ctx, now, "auto", opts); err == nil {
			t.Fatal("expected error when manifest is down after failed")
		}
		sys = must(e.System(ctx, e.owner))(t)
		if sys.AutoUpdate.LastAction != "wait" || sys.AutoUpdate.LastReason != "failed_before" || sys.AutoUpdate.LastCandidate != "2.6.2" || deref64(sys.AutoUpdate.WaitUntil) != wantRetry {
			t.Fatalf("failed lost after manifest-down next: %+v", sys.AutoUpdate)
		}

		// Even past the retry window, a failed check must not restore the stale install decision.
		ft.down = true
		ft.manifestDown = false
		now = time.UnixMilli(wantRetry).Add(time.Minute)
		if _, err := e.AutoUpdateNext(ctx, now, "auto", opts); err == nil {
			t.Fatal("expected error when GitHub is down past retry window")
		}
		sys = must(e.System(ctx, e.owner))(t)
		if sys.AutoUpdate.LastAction != "wait" || sys.AutoUpdate.LastReason != "failed_before" || sys.AutoUpdate.LastCandidate != "2.6.2" || sys.AutoUpdate.WaitUntil != nil {
			t.Fatalf("failed lost past retry window on failed next: %+v", sys.AutoUpdate)
		}

		// Once a check succeeds after the retry window, install is shown again.
		ft.down = false
		now = now.Add(time.Minute)
		dec, err = e.AutoUpdateNext(ctx, now, "auto", opts)
		if err != nil || dec.Action != "install" || dec.Version != "2.6.2" {
			t.Fatalf("retry next = %+v (err=%v)", dec, err)
		}
		sys = must(e.System(ctx, e.owner))(t)
		if sys.AutoUpdate.LastAction != "install" || sys.AutoUpdate.LastCandidate != "2.6.2" {
			t.Fatalf("expected install after retry next succeeded, got %+v", sys.AutoUpdate)
		}

		// Also verify a kept report arriving just before a failed check holds.
		now = now.Add(time.Minute)
		e.ok(e.RecordAutoUpdateReport(ctx, now, "rolled-back", "2.6.2", "kept report"))
		ft.down = true
		now = now.Add(time.Second)
		if _, err := e.AutoUpdateNext(ctx, now, "auto", opts); err == nil {
			t.Fatal("expected error when GitHub is down after kept report")
		}
		sys = must(e.System(ctx, e.owner))(t)
		if sys.AutoUpdate.LastAction != "wait" || sys.AutoUpdate.LastReason != "rolled_back" || sys.AutoUpdate.LastCandidate != "2.6.2" {
			t.Fatalf("kept rolled-back report lost after failed next: %+v", sys.AutoUpdate)
		}
	})
}
