package service

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/mailer"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	// home is the repository in which Kura is released.
	home = "emresimseeek/kura"

	versionEvery = 24 * time.Hour
	// versionPatience is how old the last answer may get before the page says so.
	versionPatience = 7 * 24 * time.Hour

	noticeVersionSecurity = "version.security"
)

// versionSeen is what the last look for a new version has shown, in the settings.
type versionSeen struct {
	// Tried is the last look, and Checked the last one with an answer.
	Tried   int64  `json:"tried"`
	Checked int64  `json:"checked,omitempty"`
	Etag    string `json:"etag,omitempty"`
	// Newest is the highest version, without the v.
	Newest     string `json:"newest,omitempty"`
	ReleasedAt int64  `json:"released_at,omitempty"`
	// Security is the highest version that repairs a security fault.
	Security string `json:"security,omitempty"`
	// Told is the one that administrators were told about.
	Told string `json:"told,omitempty"`
	// Candidates keeps published stable releases for automatic update overdue checks.
	Candidates []releaseBrief `json:"candidates,omitempty"`
}

// Update says whether there is a newer Kura.
type Update struct {
	State string `json:"state" enum:"off,unknown,current,available" doc:"off also for a build without a version, unknown without an answer for 7 days"`
	// Version, URL and ReleasedAt are those of the newest version, when it is available.
	Version    string `json:"version"`
	URL        string `json:"url"`
	ReleasedAt *int64 `json:"released_at"`
	Security   bool   `json:"security" doc:"A version since the running one repairs a security fault"`
	CheckedAt  *int64 `json:"checked_at" doc:"The last look that had an answer"`
}

// fromSource is what git describe adds when commits or changes follow a version.
var fromSource = regexp.MustCompile(`(-[0-9]+-g[0-9a-f]+)?(-dirty)?$`)

// runningVersion returns false for a build without a version, such as dev.
func runningVersion(name string) (version, bool) {
	name = fromSource.ReplaceAllString(name, "")
	if !isVersionTag(name) {
		return version{}, false
	}
	return parseVersion(name)
}

// before tells whether name is a later version than v. An empty one never is.
func (v version) before(name string) bool {
	other, ok := parseVersion(name)
	return ok && v.compare(other) < 0
}

func versionURL(name string) string { return github.Web + "/" + home + "/releases/tag/v" + name }

// readReleases finds the highest version and the highest one that repairs a security
// fault. GitHub sorts by date, so a repair of an old version can come first.
func (seen *versionSeen) readReleases(list []github.Release) {
	seen.Newest, seen.ReleasedAt, seen.Security, seen.Candidates = "", 0, "", nil
	var newest, security version
	for _, r := range list {
		name, tagged := strings.CutPrefix(r.Tag, "v")
		v, ok := parseVersion(name)
		if !tagged || !ok || !isVersionTag(name) || len(v.pre) > 0 || r.Draft || r.Prerelease {
			continue
		}
		seen.Candidates = append(seen.Candidates, releaseBrief{Tag: r.Tag, PublishedAt: r.PublishedAt.UnixMilli()})
		if seen.Newest == "" || newest.compare(v) < 0 {
			newest, seen.Newest, seen.ReleasedAt = v, name, r.PublishedAt.UnixMilli()
		}
		if securityHeading.MatchString(r.Notes) && (seen.Security == "" || security.compare(v) < 0) {
			security, seen.Security = v, name
		}
	}
}

// securityHeading is that of Keep a Changelog.
var securityHeading = regexp.MustCompile(`(?mi)^#{1,6}[ \t]+security[ \t]*#*[ \t]*\r?$`)

// CheckVersion looks once a day whether there is a newer Kura, unless that is
// switched off. The question has nothing about this server in it. That there is no
// answer is normal for a server without internet, so it is no error.
func (s *Service) CheckVersion(ctx context.Context, now time.Time) error {
	running, ok := runningVersion(s.Version)
	if !ok {
		return nil
	}
	q := s.DB.Q()
	set, err := s.settings(ctx, q)
	if err != nil || !set.VersionCheck {
		return err
	}
	before, err := setting(ctx, q, "version_seen", "{}")
	if err != nil {
		return err
	}
	seen := fromJSON[versionSeen](before)
	if since := now.UnixMilli() - seen.Tried; since >= 0 && since < versionEvery.Milliseconds() {
		return nil
	}
	// Written first, so that neither a failure nor a restart asks again today. While
	// one server takes over from another both may be here, and one of them asks.
	seen.Tried = now.UnixMilli()
	if err := q.Exec(ctx, `INSERT INTO settings (key, value) VALUES ('version_seen', '{}') ON CONFLICT (key) DO NOTHING`); err != nil {
		return err
	}
	asking := toJSON(seen)
	if n, err := q.ExecN(ctx, `UPDATE settings SET value = ? WHERE key = 'version_seen' AND value = ?`, asking, before); err != nil || n == 0 {
		return err
	}
	list, etag, err := s.github().PublicReleases(ctx, home, seen.Etag)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err == nil:
		seen.Etag = etag
		seen.readReleases(list)
	case github.KindOf(err) != github.NotChanged:
		s.Log.Debug("no answer about new versions", "err", err)
		return nil
	}
	seen.Checked = now.UnixMilli()
	return s.DB.Tx(ctx, func(q *store.Q) error {
		// It can be switched off while the answer is on its way.
		if set, err := s.settings(ctx, q); err != nil || !set.VersionCheck {
			return err
		}
		tell := running.before(seen.Security)
		if told, ok := parseVersion(seen.Told); ok && tell {
			tell = told.before(seen.Security)
		}
		if tell {
			seen.Told = seen.Security
		}
		if n, err := q.ExecN(ctx, `UPDATE settings SET value = ? WHERE key = 'version_seen' AND value = ?`, toJSON(seen), asking); err != nil || n == 0 || !tell {
			return err
		}
		link := s.Cfg.BaseURL + "/settings/admin/system"
		return s.tellAdmins(ctx, q, noticeVersionSecurity, map[string]any{"version": seen.Newest, "url": versionURL(seen.Newest)},
			func(installation string, u User) Mail {
				return versionMail(installation, *u.Email, u.Locale, link, seen.Newest)
			})
	})
}

// update compares with the running version now, so an update shows at once.
func (s *Service) update(ctx context.Context, q *store.Q, set Settings) (Update, error) {
	out := Update{State: "off"}
	running, ok := runningVersion(s.Version)
	if !ok || !set.VersionCheck {
		return out, nil
	}
	raw, err := setting(ctx, q, "version_seen", "{}")
	if err != nil {
		return out, err
	}
	seen := fromJSON[versionSeen](raw)
	autoRaw, err := setting(ctx, q, autoUpdateStateKey, "{}")
	if err != nil {
		return out, err
	}
	auto := fromJSON[autoUpdateState](autoRaw)
	checked, newest, releasedAt, security := seen.Checked, seen.Newest, seen.ReleasedAt, seen.Security
	if auto.LastCheckedAt > checked {
		checked, newest, releasedAt, security = auto.LastCheckedAt, auto.CheckedNewest, auto.CheckedReleasedAt, auto.CheckedSecurity
	}
	out.State = "unknown"
	if checked == 0 {
		return out, nil
	}
	out.CheckedAt = &checked
	switch {
	case running.before(newest):
		// Known is known, however old the answer is.
		out.State, out.Version, out.URL, out.ReleasedAt = "available", newest, versionURL(newest), &releasedAt
		out.Security = running.before(security)
	case s.clock().UnixMilli()-checked <= versionPatience.Milliseconds():
		out.State = "current"
	}
	return out, nil
}

// versionTexts are the subject and the text of the mail about a security repair.
var versionTexts = map[string][2]string{
	"en": {"%s: version %s repairs a security fault", "Version %s of Kura is out. It, or a version before it that this server does not have either, repairs a security fault. Update soon.\n\nWhat is new: %s\nThis server: %s\n"},
	"tr": {"%s: %s sürümü bir güvenlik açığını kapatıyor", "Kura'nın %s sürümü çıktı. Bu sürüm ya da ondan önceki, bu sunucuda olmayan bir sürüm bir güvenlik açığını kapatıyor. En kısa sürede güncelle.\n\nYenilikler: %s\nBu sunucu: %s\n"},
}

func versionMail(installation, to, locale, link, name string) Mail {
	lang := "en"
	if locale == "tr" {
		lang = "tr"
	}
	texts := versionTexts[lang]
	releaseURL := versionURL(name)
	heading, button, small := "Security update available", "See what is new", "This server: "+link
	sentence := fmt.Sprintf("Version %s of Kura is out. It, or a version before it that this server does not have either, repairs a security fault. Update soon.", name)
	if lang == "tr" {
		heading, button, small = "Güvenlik güncellemesi var", "Yenilikleri gör", "Bu sunucu: "+link
		sentence = fmt.Sprintf("Kura'nın %s sürümü çıktı. Bu sürüm ya da ondan önceki, bu sunucuda olmayan bir sürüm bir güvenlik açığını kapatıyor. En kısa sürede güncelle.", name)
	}
	return Mail{
		To:      to,
		Subject: fmt.Sprintf(texts[0], installation, name),
		Text:    fmt.Sprintf(texts[1], name, releaseURL, link),
		HTML: &mailer.Content{
			Lang:         lang,
			Installation: installation,
			Heading:      heading,
			Paragraphs:   []string{sentence},
			ButtonLabel:  button,
			ButtonURL:    releaseURL,
			Small:        small,
		},
	}
}
