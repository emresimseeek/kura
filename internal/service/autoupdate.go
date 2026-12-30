package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/mailer"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/update"
)

const (
	defaultAutoUpdateWaitHours = 24
	maxAutoUpdateWaitHours     = 720
	autoUpdateStateKey         = "autoupdate_state"
	autoUpdateOverdueAfter     = time.Hour
	maxAutoUpdateReports       = 20
	maxAutoUpdateRolledBack    = 50
	maxAutoUpdateTold          = 50

	noticeAutoUpdateInstalled  = "autoupdate.installed"
	noticeAutoUpdateRolledBack = "autoupdate.rolled_back"
	noticeAutoUpdateFailed     = "autoupdate.failed"
	noticeAutoUpdateBadSig     = "autoupdate.bad_signature"
	noticeAutoUpdateOverdue    = "autoupdate.overdue"
)

// releaseBrief stores the minimal metadata of a published stable release.
type releaseBrief struct {
	Tag         string `json:"tag"`
	PublishedAt int64  `json:"published_at"`
}

// AutoUpdateReport is one outcome reported by the host update script.
type AutoUpdateReport struct {
	State   string `json:"state" enum:"started,installed,rolled-back,failed"`
	Version string `json:"version"`
	Detail  string `json:"detail"`
	At      int64  `json:"at"`
}

// AutoUpdateBadSig describes the latest rejected release signature or checksum.
type AutoUpdateBadSig struct {
	Version string `json:"version"`
	Error   string `json:"error"`
	At      int64  `json:"at"`
}

// AutoUpdateStatus is returned inside System and by the admin autoupdate actions.
type AutoUpdateStatus struct {
	Mode              string             `json:"mode" enum:"off,minor,major"`
	WaitHours         int                `json:"wait_hours"`
	QuietStart        string             `json:"quiet_start"`
	QuietEnd          string             `json:"quiet_end"`
	QuietTZ           string             `json:"quiet_tz"`
	Paused            bool               `json:"paused"`
	LastNextAt        *int64             `json:"last_next_at"`
	LastAction        string             `json:"last_action" enum:",nothing,wait,install,installing,watching,bad_signature"`
	LastReason        string             `json:"last_reason"`
	LastCandidate     string             `json:"last_candidate"`
	WaitUntil         *int64             `json:"wait_until"`
	ApprovedVersion   string             `json:"approved_version"`
	InstallNowVersion string             `json:"install_now_version"`
	BadSignature      *AutoUpdateBadSig  `json:"bad_signature"`
	Reports           []AutoUpdateReport `json:"reports"`
}

// AutoUpdateDecision is the JSON result printed by `kura autoupdate next`.
type AutoUpdateDecision struct {
	Action               string            `json:"action"` // nothing | wait | install | bad_signature
	Reason               string            `json:"reason,omitempty"`
	Version              string            `json:"version,omitempty"`
	RunningVersion       string            `json:"running_version,omitempty"`
	Until                *int64            `json:"until,omitempty"`
	Images               map[string]string `json:"images,omitempty"`
	NeedsApproval        bool              `json:"needs_approval,omitempty"`
	InstallNow           bool              `json:"install_now,omitempty"`
	MinChangeoverVersion string            `json:"min_changeover_version,omitempty"`
	ChangeoverAllowed    bool              `json:"changeover_allowed,omitempty"`
	Detail               string            `json:"detail,omitempty"`
}

type autoUpdateFailure struct {
	Count  int   `json:"count"`
	LastAt int64 `json:"last_at"`
}

// autoUpdateState is persisted as JSON in settings under autoUpdateStateKey.
type autoUpdateState struct {
	LastNextAt        int64                        `json:"last_next_at,omitempty"`
	LastDecisionAt    int64                        `json:"last_decision_at,omitempty"`
	LastCheckedAt     int64                        `json:"last_checked_at,omitempty"`
	CheckedNewest     string                       `json:"checked_newest,omitempty"`
	CheckedReleasedAt int64                        `json:"checked_released_at,omitempty"`
	CheckedSecurity   string                       `json:"checked_security,omitempty"`
	LastAction        string                       `json:"last_action,omitempty"`
	LastReason        string                       `json:"last_reason,omitempty"`
	LastCandidate     string                       `json:"last_candidate,omitempty"`
	LastEligibleAt    int64                        `json:"last_eligible_at,omitempty"`
	WaitUntil         int64                        `json:"wait_until,omitempty"`
	EnabledAt         int64                        `json:"enabled_at,omitempty"`
	ApprovedVersion   string                       `json:"approved_version,omitempty"`
	InstallNowVersion string                       `json:"install_now_version,omitempty"`
	InstallNowAt      int64                        `json:"install_now_at,omitempty"`
	RolledBack        []string                     `json:"rolled_back,omitempty"`
	Failures          map[string]autoUpdateFailure `json:"failures,omitempty"`
	BadSigTold        string                       `json:"bad_sig_told,omitempty"`
	BadSigAt          int64                        `json:"bad_sig_at,omitempty"`
	BadSigError       string                       `json:"bad_sig_error,omitempty"`
	OverdueTold       string                       `json:"overdue_told,omitempty"`
	OverdueToldAt     int64                        `json:"overdue_told_at,omitempty"`
	ETag              string                       `json:"etag,omitempty"`
	CachedReleases    []releaseBrief               `json:"cached_releases,omitempty"`
	Reports           []AutoUpdateReport           `json:"reports,omitempty"`
	Told              map[string]int64             `json:"told,omitempty"`
}

const maxAutoUpdateFailures = 20

var autoUpdateFailureBackoffs = [...]time.Duration{
	time.Hour,
	6 * time.Hour,
	24 * time.Hour,
}

func failureRetryAt(f autoUpdateFailure) (until int64, permanent bool) {
	if f.Count <= 0 {
		return 0, false
	}
	if f.Count > len(autoUpdateFailureBackoffs) {
		return 0, true
	}
	return time.UnixMilli(f.LastAt).Add(autoUpdateFailureBackoffs[f.Count-1]).UnixMilli(), false
}

func trimFailureMap(m map[string]autoUpdateFailure, limit int) {
	for len(m) > limit {
		oldestKey := ""
		var oldestAt int64
		for k, f := range m {
			if oldestKey == "" || f.LastAt < oldestAt {
				oldestKey, oldestAt = k, f.LastAt
			}
		}
		delete(m, oldestKey)
	}
}

func validateAutoUpdateQuietWindow(start, end, tz string) error {
	start, end, tz = strings.TrimSpace(start), strings.TrimSpace(end), strings.TrimSpace(tz)
	if tz != "" {
		if _, err := time.LoadLocation(tz); err != nil {
			return invalid("Unknown time zone")
		}
	}
	if start == "" && end == "" {
		return nil
	}
	if start == "" || end == "" {
		return invalid("Quiet hours require both from and to times")
	}
	fromMin, err := parseClockMinutes(start)
	if err != nil {
		return err
	}
	toMin, err := parseClockMinutes(end)
	if err != nil {
		return err
	}
	if fromMin == toMin {
		return invalid("Quiet hours from and to must differ")
	}
	return nil
}

func autoUpdateQuietHours(start, end, tz string, now time.Time) (bool, int64) {
	if strings.TrimSpace(start) == "" || strings.TrimSpace(end) == "" {
		return false, 0
	}
	loc := time.UTC
	if strings.TrimSpace(tz) != "" {
		if loaded, err := time.LoadLocation(strings.TrimSpace(tz)); err == nil {
			loc = loaded
		}
	}
	qh := QuietHours{Enabled: true, Days: quietWeekdays, From: start, To: end}
	return inQuietHours(qh, loc, now)
}

func fitsAutoUpdateMode(running, candidate update.Version, mode string) bool {
	if running.Compare(candidate) >= 0 {
		return false
	}
	switch mode {
	case "minor":
		return candidate.Major == running.Major && candidate.Minor == running.Minor
	case "major":
		return candidate.Major == running.Major
	default:
		return false
	}
}

func pickAutoUpdateCandidates(running update.Version, mode string, releases []github.Release) (inRange *github.Release, outOfRange *github.Release) {
	var bestIn, bestOut update.Version
	for i := range releases {
		r := &releases[i]
		if r.Draft || r.Prerelease {
			continue
		}
		name, tagged := strings.CutPrefix(r.Tag, "v")
		if !tagged || !update.IsReleaseVersion(name) {
			continue
		}
		v, ok := update.ParseVersion(name)
		if !ok || v.IsPreRelease() || running.Compare(v) >= 0 {
			continue
		}
		if fitsAutoUpdateMode(running, v, mode) {
			if inRange == nil || bestIn.Compare(v) < 0 {
				bestIn, inRange = v, r
			}
		} else if outOfRange == nil || bestOut.Compare(v) < 0 {
			bestOut, outOfRange = v, r
		}
	}
	return inRange, outOfRange
}

func releaseVersionName(r *github.Release) string {
	return strings.TrimPrefix(r.Tag, "v")
}

// AutoUpdateInput carries all inputs for the pure decision function DecideAutoUpdate.
type AutoUpdateInput struct {
	Running       string
	Layout        string // auto | blue-green | single
	Now           time.Time
	Mode          string
	WaitHours     int
	QuietStart    string
	QuietEnd      string
	QuietTZ       string
	Paused        bool
	Approved      string
	InstallNow    string
	RolledBack    []string
	Failures      map[string]autoUpdateFailure
	Releases      []github.Release
	FetchManifest func(ctx context.Context, version string) (update.ImageManifest, error)
}

func runningReleaseVersion(raw string) (update.Version, bool) {
	name := fromSource.ReplaceAllString(strings.TrimSpace(raw), "")
	name = strings.TrimPrefix(name, "v")
	if !update.IsReleaseVersion(name) {
		return update.Version{}, false
	}
	return update.ParseVersion(name)
}

// DecideAutoUpdate evaluates whether the host should install a newer release,
// wait (with reason and optional deadline), do nothing, or alert on bad signature.
func DecideAutoUpdate(ctx context.Context, in AutoUpdateInput) (AutoUpdateDecision, error) {
	running, ok := runningReleaseVersion(in.Running)
	if !ok {
		return AutoUpdateDecision{Action: "nothing", Reason: "dev_build", RunningVersion: in.Running}, nil
	}
	runStr := running.String()
	mode := firstNonEmpty(in.Mode, "off")
	if mode == "off" {
		return AutoUpdateDecision{Action: "wait", Reason: "off", RunningVersion: runStr}, nil
	}
	if in.Paused {
		return AutoUpdateDecision{Action: "wait", Reason: "paused", RunningVersion: runStr}, nil
	}

	cand, outOfRange := pickAutoUpdateCandidates(running, mode, in.Releases)
	if cand == nil {
		if outOfRange != nil {
			return AutoUpdateDecision{
				Action:         "wait",
				Reason:         "out_of_range",
				Version:        releaseVersionName(outOfRange),
				RunningVersion: runStr,
			}, nil
		}
		return AutoUpdateDecision{Action: "nothing", Reason: "up_to_date", RunningVersion: runStr}, nil
	}

	ver := releaseVersionName(cand)
	installNow := in.InstallNow == ver
	if !installNow && slices.Contains(in.RolledBack, ver) {
		return AutoUpdateDecision{Action: "wait", Reason: "rolled_back", Version: ver, RunningVersion: runStr}, nil
	}

	if in.FetchManifest == nil {
		return AutoUpdateDecision{}, errors.New("manifest fetcher is not configured")
	}
	manifest, err := in.FetchManifest(ctx, ver)
	if err != nil {
		if errors.Is(err, update.ErrBadSignature) {
			return AutoUpdateDecision{
				Action:         "bad_signature",
				Reason:         "bad_signature",
				Version:        ver,
				RunningVersion: runStr,
				Detail:         cleanOneLine(err.Error(), 300),
			}, nil
		}
		if errors.Is(err, update.ErrManifestMissing) {
			return AutoUpdateDecision{
				Action:         "wait",
				Reason:         "no_manifest",
				Version:        ver,
				RunningVersion: runStr,
			}, nil
		}
		return AutoUpdateDecision{}, err
	}

	minCO, ok := update.ParseVersion(manifest.MinChangeoverVersion)
	changeoverOK := ok && running.Compare(minCO) >= 0
	if in.Layout == "blue-green" && !changeoverOK {
		return AutoUpdateDecision{
			Action:               "wait",
			Reason:               "changeover_not_allowed",
			Version:              ver,
			RunningVersion:       runStr,
			MinChangeoverVersion: manifest.MinChangeoverVersion,
			ChangeoverAllowed:    false,
		}, nil
	}

	if manifest.NeedsApproval && in.Approved != ver {
		return AutoUpdateDecision{
			Action:               "wait",
			Reason:               "needs_approval",
			Version:              ver,
			RunningVersion:       runStr,
			MinChangeoverVersion: manifest.MinChangeoverVersion,
		}, nil
	}

	if !installNow {
		if failInfo, hasFail := in.Failures[ver]; hasFail && failInfo.Count > 0 {
			retryAt, permanent := failureRetryAt(failInfo)
			if permanent {
				return AutoUpdateDecision{
					Action:         "wait",
					Reason:         "failed_before",
					Version:        ver,
					RunningVersion: runStr,
				}, nil
			}
			if in.Now.UnixMilli() < retryAt {
				return AutoUpdateDecision{
					Action:         "wait",
					Reason:         "failed_before",
					Version:        ver,
					RunningVersion: runStr,
					Until:          &retryAt,
				}, nil
			}
		}
		if in.WaitHours > 0 {
			if cand.PublishedAt.IsZero() {
				return AutoUpdateDecision{
					Action:         "wait",
					Reason:         "waiting_time",
					Version:        ver,
					RunningVersion: runStr,
				}, nil
			}
			eligibleAt := cand.PublishedAt.Add(time.Duration(in.WaitHours) * time.Hour)
			if in.Now.Before(eligibleAt) {
				until := eligibleAt.UnixMilli()
				return AutoUpdateDecision{
					Action:         "wait",
					Reason:         "waiting_time",
					Version:        ver,
					RunningVersion: runStr,
					Until:          &until,
				}, nil
			}
		}
		if quiet, until := autoUpdateQuietHours(in.QuietStart, in.QuietEnd, in.QuietTZ, in.Now); quiet {
			return AutoUpdateDecision{
				Action:         "wait",
				Reason:         "quiet_hours",
				Version:        ver,
				RunningVersion: runStr,
				Until:          &until,
			}, nil
		}
	}

	return AutoUpdateDecision{
		Action:               "install",
		Version:              ver,
		RunningVersion:       runStr,
		Images:               manifest.Images,
		NeedsApproval:        manifest.NeedsApproval,
		InstallNow:           installNow,
		MinChangeoverVersion: manifest.MinChangeoverVersion,
		ChangeoverAllowed:    changeoverOK,
	}, nil
}

var errAutoUpdateStateRetry = errors.New("autoupdate state changed concurrently")

func updateAutoUpdateStateTx(ctx context.Context, q *store.Q, fn func(q *store.Q, st *autoUpdateState) error) (bool, error) {
	if err := q.Exec(ctx, `INSERT INTO settings (key, value) VALUES (?, '{}') ON CONFLICT (key) DO NOTHING`, autoUpdateStateKey); err != nil {
		return false, err
	}
	raw, err := setting(ctx, q, autoUpdateStateKey, "{}")
	if err != nil {
		return false, err
	}
	st := fromJSON[autoUpdateState](raw)
	if err := fn(q, &st); err != nil {
		return false, err
	}
	after := toJSON(st)
	if after == raw {
		return true, nil
	}
	n, err := q.ExecN(ctx, `UPDATE settings SET value = ? WHERE key = ? AND value = ?`, after, autoUpdateStateKey, raw)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *Service) updateAutoUpdateState(ctx context.Context, fn func(q *store.Q, st *autoUpdateState) error) error {
	for range 5 {
		var ok bool
		err := s.DB.Tx(ctx, func(q *store.Q) error {
			var txErr error
			ok, txErr = updateAutoUpdateStateTx(ctx, q, fn)
			return txErr
		})
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return errStale
}

// AutoUpdateNext checks GitHub releases, verifies release metadata when a
// candidate matches policy, records LastNextAt, alerts admins once on a bad
// signature, and returns the decision for the host script.
func (s *Service) AutoUpdateNext(ctx context.Context, now time.Time, layout string, opts update.Options) (AutoUpdateDecision, error) {
	if layout == "" {
		layout = "auto"
	}
	if !oneOf(layout, "auto", "blue-green", "single") {
		return AutoUpdateDecision{}, invalid("layout must be auto, blue-green or single")
	}
	q := s.DB.Q()
	set, err := s.settings(ctx, q)
	if err != nil {
		return AutoUpdateDecision{}, err
	}
	raw, err := setting(ctx, q, autoUpdateStateKey, "{}")
	if err != nil {
		return AutoUpdateDecision{}, err
	}
	st := fromJSON[autoUpdateState](raw)

	_, ok := runningReleaseVersion(s.Version)
	if !ok || set.AutoUpdateMode == "off" || set.AutoUpdatePaused {
		dec, err := DecideAutoUpdate(ctx, AutoUpdateInput{
			Running:    s.Version,
			Layout:     layout,
			Now:        now,
			Mode:       set.AutoUpdateMode,
			WaitHours:  set.AutoUpdateWaitHours,
			QuietStart: set.AutoUpdateQuietStart,
			QuietEnd:   set.AutoUpdateQuietEnd,
			QuietTZ:    set.AutoUpdateQuietTZ,
			Paused:     set.AutoUpdatePaused,
		})
		if err != nil {
			return AutoUpdateDecision{}, err
		}
		if err := s.updateAutoUpdateState(ctx, func(_ *store.Q, cur *autoUpdateState) error {
			cur.LastNextAt = now.UnixMilli()
			cur.LastDecisionAt = now.UnixMilli()
			cur.LastAction = dec.Action
			cur.LastReason = dec.Reason
			cur.LastCandidate = ""
			cur.WaitUntil = 0
			return nil
		}); err != nil {
			return AutoUpdateDecision{}, err
		}
		return dec, nil
	}

	var releases []github.Release
	newETag := st.ETag
	sendETag := st.ETag
	// Force one full fetch after upgrading from a state without release check summary fields.
	if st.LastCheckedAt == 0 {
		sendETag = ""
	}
	fetched, etag, fetchErr := s.github().PublicReleases(ctx, home, sendETag)
	switch {
	case ctx.Err() != nil:
		return AutoUpdateDecision{}, ctx.Err()
	case fetchErr == nil:
		newETag = etag
		releases = fetched
	case github.KindOf(fetchErr) == github.NotChanged:
		for _, c := range st.CachedReleases {
			releases = append(releases, github.Release{Tag: c.Tag, PublishedAt: time.UnixMilli(c.PublishedAt)})
		}
	default:
		_ = s.updateAutoUpdateState(ctx, func(_ *store.Q, cur *autoUpdateState) error {
			cur.LastNextAt = now.UnixMilli()
			return nil
		})
		return AutoUpdateDecision{}, fmt.Errorf("fetch releases: %w", fetchErr)
	}

	if opts.HTTPClient == nil {
		opts.HTTPClient = s.HTTP
	}
	dec, err := DecideAutoUpdate(ctx, AutoUpdateInput{
		Running:    s.Version,
		Layout:     layout,
		Now:        now,
		Mode:       set.AutoUpdateMode,
		WaitHours:  set.AutoUpdateWaitHours,
		QuietStart: set.AutoUpdateQuietStart,
		QuietEnd:   set.AutoUpdateQuietEnd,
		QuietTZ:    set.AutoUpdateQuietTZ,
		Paused:     set.AutoUpdatePaused,
		Approved:   st.ApprovedVersion,
		InstallNow: st.InstallNowVersion,
		RolledBack: st.RolledBack,
		Failures:   st.Failures,
		Releases:   releases,
		FetchManifest: func(ctx context.Context, ver string) (update.ImageManifest, error) {
			return update.FetchImagesManifest(ctx, opts, ver)
		},
	})
	if err != nil {
		_ = s.updateAutoUpdateState(ctx, func(_ *store.Q, cur *autoUpdateState) error {
			cur.LastNextAt = now.UnixMilli()
			return nil
		})
		return AutoUpdateDecision{}, err
	}

	cached := st.CachedReleases
	var rSeen versionSeen
	if fetchErr == nil {
		rSeen.readReleases(releases)
		cached = rSeen.Candidates
	}

	var badSigNow bool
	if err := s.updateAutoUpdateState(ctx, func(q *store.Q, cur *autoUpdateState) error {
		badSigNow = false
		prevCandidate := cur.LastCandidate
		cur.LastNextAt = now.UnixMilli()
		cur.LastDecisionAt = now.UnixMilli()
		if fetchErr == nil {
			cur.LastCheckedAt = now.UnixMilli()
			cur.CheckedNewest = rSeen.Newest
			cur.CheckedReleasedAt = rSeen.ReleasedAt
			cur.CheckedSecurity = rSeen.Security
		} else if github.KindOf(fetchErr) == github.NotChanged && cur.LastCheckedAt > 0 {
			cur.LastCheckedAt = now.UnixMilli()
		}
		cur.ETag = newETag
		cur.CachedReleases = cached
		cur.LastAction = dec.Action
		cur.LastReason = dec.Reason
		cur.LastCandidate = dec.Version
		if dec.Until != nil {
			cur.WaitUntil = *dec.Until
		} else {
			cur.WaitUntil = 0
		}
		if dec.Action == "install" {
			if cur.LastEligibleAt == 0 || prevCandidate != dec.Version {
				cur.LastEligibleAt = now.UnixMilli()
			}
		} else {
			cur.LastEligibleAt = 0
		}
		if dec.Action == "bad_signature" && cur.BadSigTold != dec.Version {
			cur.BadSigTold = dec.Version
			cur.BadSigAt = now.UnixMilli()
			cur.BadSigError = dec.Detail
			badSigNow = true
			link := s.Cfg.BaseURL + "/settings/admin/system"
			details := map[string]any{"version": dec.Version, "detail": dec.Detail}
			return s.tellAdmins(ctx, q, noticeAutoUpdateBadSig, details, func(installation string, u User) Mail {
				return autoUpdateMail(installation, *u.Email, u.Locale, link, noticeAutoUpdateBadSig, dec.Version, dec.Detail)
			})
		}
		return nil
	}); err != nil {
		return AutoUpdateDecision{}, err
	}
	if badSigNow {
		s.recordSelfErrorSafely(ctx, SelfError{
			Source:  "update",
			Title:   "Automatic update signature check failed",
			Detail:  dec.Detail,
			Version: dec.Version,
			At:      now,
		})
	}
	return dec, nil
}

// RecordAutoUpdateReport stores a lifecycle event reported by the host script
// and notifies administrators once per (state, version). Installed sends an
// inbox notice only; rolled-back and failed also send email.
func (s *Service) RecordAutoUpdateReport(ctx context.Context, now time.Time, state, ver, detail string) error {
	if !oneOf(state, "started", "installed", "rolled-back", "failed") {
		return invalid("state must be started, installed, rolled-back or failed")
	}
	normVer := strings.TrimPrefix(strings.TrimSpace(ver), "v")
	if !update.IsReleaseVersion(normVer) {
		return invalid("version must be a release version like 2.4.2")
	}
	detail = cleanOneLine(detail, 500)
	err := s.updateAutoUpdateState(ctx, func(q *store.Q, cur *autoUpdateState) error {
		rep := AutoUpdateReport{State: state, Version: normVer, Detail: detail, At: now.UnixMilli()}
		cur.Reports = append([]AutoUpdateReport{rep}, cur.Reports...)
		if len(cur.Reports) > maxAutoUpdateReports {
			cur.Reports = cur.Reports[:maxAutoUpdateReports]
		}
		switch state {
		case "installed":
			delete(cur.Failures, normVer)
			cur.RolledBack = slices.DeleteFunc(cur.RolledBack, func(v string) bool { return v == normVer })
			if cur.InstallNowVersion == normVer {
				cur.InstallNowVersion, cur.InstallNowAt = "", 0
			}
			if cur.ApprovedVersion == normVer {
				cur.ApprovedVersion = ""
			}
			if cur.OverdueTold == normVer {
				cur.OverdueTold, cur.OverdueToldAt = "", 0
			}
			if cur.LastCandidate == normVer {
				cur.LastEligibleAt = 0
			}
		case "rolled-back":
			if !slices.Contains(cur.RolledBack, normVer) {
				cur.RolledBack = append(cur.RolledBack, normVer)
				if len(cur.RolledBack) > maxAutoUpdateRolledBack {
					cur.RolledBack = cur.RolledBack[len(cur.RolledBack)-maxAutoUpdateRolledBack:]
				}
			}
			if cur.InstallNowVersion == normVer {
				cur.InstallNowVersion, cur.InstallNowAt = "", 0
			}
			if cur.LastCandidate == normVer {
				cur.LastEligibleAt = 0
			}
		case "failed":
			if cur.Failures == nil {
				cur.Failures = map[string]autoUpdateFailure{}
			}
			f := cur.Failures[normVer]
			f.Count++
			f.LastAt = now.UnixMilli()
			cur.Failures[normVer] = f
			trimFailureMap(cur.Failures, maxAutoUpdateFailures)
			if cur.InstallNowVersion == normVer {
				cur.InstallNowVersion, cur.InstallNowAt = "", 0
			}
		}

		if state == "started" {
			return nil
		}
		if cur.Told == nil {
			cur.Told = map[string]int64{}
		}
		toldKey := state + ":" + normVer
		if _, already := cur.Told[toldKey]; already {
			return nil
		}
		cur.Told[toldKey] = now.UnixMilli()
		trimToldMap(cur.Told, maxAutoUpdateTold)

		details := map[string]any{"version": normVer}
		if detail != "" {
			details["detail"] = detail
		}
		link := s.Cfg.BaseURL + "/settings/admin/system"
		switch state {
		case "installed":
			return s.tellAdminsInbox(ctx, q, noticeAutoUpdateInstalled, details)
		case "rolled-back":
			return s.tellAdmins(ctx, q, noticeAutoUpdateRolledBack, details, func(installation string, u User) Mail {
				return autoUpdateMail(installation, *u.Email, u.Locale, link, noticeAutoUpdateRolledBack, normVer, detail)
			})
		case "failed":
			return s.tellAdmins(ctx, q, noticeAutoUpdateFailed, details, func(installation string, u User) Mail {
				return autoUpdateMail(installation, *u.Email, u.Locale, link, noticeAutoUpdateFailed, normVer, detail)
			})
		}
		return nil
	})
	if err != nil {
		return err
	}
	if state == "failed" || state == "rolled-back" {
		title := "Automatic update failed"
		if state == "rolled-back" {
			title = "Automatic update rolled back"
		}
		s.recordSelfErrorSafely(ctx, SelfError{
			Source:  "update",
			Title:   title,
			Detail:  detail,
			Version: normVer,
			At:      now,
		})
	}
	return nil
}

func trimToldMap(m map[string]int64, limit int) {
	for len(m) > limit {
		oldestKey := ""
		var oldestAt int64
		for k, at := range m {
			if oldestKey == "" || at < oldestAt {
				oldestKey, oldestAt = k, at
			}
		}
		delete(m, oldestKey)
	}
}

func (s *Service) tellAdminsInbox(ctx context.Context, q *store.Q, kind string, details map[string]any) error {
	var admins []User
	if err := q.Select(ctx, &admins, `SELECT * FROM users WHERE is_admin AND disabled_at IS NULL AND kind = 'human' ORDER BY id`); err != nil {
		return err
	}
	for _, u := range admins {
		if err := s.addNotice(ctx, q, u.ID, kind, details); err != nil {
			return err
		}
	}
	return nil
}

// AllowAutoUpdateVersion lets an administrator approve a release whose
// migrations require explicit approval.
func (s *Service) AllowAutoUpdateVersion(ctx context.Context, a Actor, ver string) (AutoUpdateStatus, error) {
	if err := a.admin(); err != nil {
		return AutoUpdateStatus{}, err
	}
	normVer := strings.TrimPrefix(strings.TrimSpace(ver), "v")
	if !update.IsReleaseVersion(normVer) {
		return AutoUpdateStatus{}, invalid("version must be a release version like 2.4.2")
	}
	if err := s.updateAutoUpdateState(ctx, func(q *store.Q, cur *autoUpdateState) error {
		cur.ApprovedVersion = normVer
		if cur.OverdueTold == normVer {
			cur.OverdueTold, cur.OverdueToldAt = "", 0
		}
		return s.audit(ctx, q, a, "autoupdate.allowed", "settings", "", map[string]any{"version": normVer})
	}); err != nil {
		return AutoUpdateStatus{}, err
	}
	return s.autoUpdateStatus(ctx, s.DB.Q())
}

// RequestAutoUpdateInstallNow lets an administrator skip the waiting time and
// quiet window for a compatible release.
func (s *Service) RequestAutoUpdateInstallNow(ctx context.Context, a Actor, ver string) (AutoUpdateStatus, error) {
	if err := a.admin(); err != nil {
		return AutoUpdateStatus{}, err
	}
	running, ok := runningReleaseVersion(s.Version)
	if !ok {
		return AutoUpdateStatus{}, invalid("No release version is running")
	}
	normVer := strings.TrimPrefix(strings.TrimSpace(ver), "v")
	if normVer == "" {
		raw, err := setting(ctx, s.DB.Q(), autoUpdateStateKey, "{}")
		if err != nil {
			return AutoUpdateStatus{}, err
		}
		st := fromJSON[autoUpdateState](raw)
		normVer = st.LastCandidate
		if normVer == "" {
			vRaw, err := setting(ctx, s.DB.Q(), "version_seen", "{}")
			if err != nil {
				return AutoUpdateStatus{}, err
			}
			normVer = fromJSON[versionSeen](vRaw).Newest
		}
	}
	if !update.IsReleaseVersion(normVer) {
		return AutoUpdateStatus{}, invalid("No update version is available")
	}
	target, _ := update.ParseVersion(normVer)
	if running.Compare(target) >= 0 {
		return AutoUpdateStatus{}, invalid("Cannot install a version older than or equal to the running one")
	}
	now := s.clock().UnixMilli()
	if err := s.updateAutoUpdateState(ctx, func(q *store.Q, cur *autoUpdateState) error {
		cur.InstallNowVersion = normVer
		cur.InstallNowAt = now
		if cur.OverdueTold == normVer {
			cur.OverdueTold, cur.OverdueToldAt = "", 0
		}
		return s.audit(ctx, q, a, "autoupdate.install_requested", "settings", "", map[string]any{"version": normVer})
	}); err != nil {
		return AutoUpdateStatus{}, err
	}
	return s.autoUpdateStatus(ctx, s.DB.Q())
}

// WatchAutoUpdate tells administrators once when a fitting release is still
// not installed an hour after it became eligible and the host update script
// has not called `kura autoupdate next` in the past hour.
func (s *Service) WatchAutoUpdate(ctx context.Context, now time.Time) error {
	running, ok := runningReleaseVersion(s.Version)
	if !ok {
		return nil
	}
	q := s.DB.Q()
	set, err := s.settings(ctx, q)
	if err != nil || set.AutoUpdateMode == "off" || set.AutoUpdatePaused {
		return err
	}
	vRaw, err := setting(ctx, q, "version_seen", "{}")
	if err != nil {
		return err
	}
	seen := fromJSON[versionSeen](vRaw)
	var releases []github.Release
	for _, c := range seen.Candidates {
		releases = append(releases, github.Release{Tag: c.Tag, PublishedAt: time.UnixMilli(c.PublishedAt)})
	}
	if len(releases) == 0 && seen.Newest != "" && seen.ReleasedAt > 0 {
		releases = append(releases, github.Release{Tag: "v" + seen.Newest, PublishedAt: time.UnixMilli(seen.ReleasedAt)})
	}
	cand, _ := pickAutoUpdateCandidates(running, set.AutoUpdateMode, releases)
	if cand == nil {
		return nil
	}
	ver := releaseVersionName(cand)

	stRaw, err := setting(ctx, q, autoUpdateStateKey, "{}")
	if err != nil {
		return err
	}
	st := fromJSON[autoUpdateState](stRaw)
	if slices.Contains(st.RolledBack, ver) || st.BadSigTold == ver || st.OverdueTold == ver {
		return nil
	}
	if st.LastCandidate == ver && (st.LastReason == "needs_approval" && st.ApprovedVersion != ver || st.LastReason == "no_manifest" || st.LastReason == "changeover_not_allowed") {
		return nil
	}
	if f, ok := st.Failures[ver]; ok && f.Count > 0 && st.InstallNowVersion != ver {
		retryAt, permanent := failureRetryAt(f)
		if permanent || now.UnixMilli() < retryAt {
			return nil
		}
	}

	var eligibleAt time.Time
	if st.InstallNowVersion == ver && st.InstallNowAt > 0 {
		eligibleAt = time.UnixMilli(st.InstallNowAt)
	} else {
		if cand.PublishedAt.IsZero() {
			return nil
		}
		eligibleAt = cand.PublishedAt.Add(time.Duration(set.AutoUpdateWaitHours) * time.Hour)
		if quiet, _ := autoUpdateQuietHours(set.AutoUpdateQuietStart, set.AutoUpdateQuietEnd, set.AutoUpdateQuietTZ, now); quiet {
			return nil
		}
	}
	if st.EnabledAt > 0 {
		enabled := time.UnixMilli(st.EnabledAt)
		if enabled.After(eligibleAt) {
			eligibleAt = enabled
		}
	}
	if now.Before(eligibleAt.Add(autoUpdateOverdueAfter)) {
		return nil
	}
	if st.LastNextAt > 0 && now.Sub(time.UnixMilli(st.LastNextAt)) < autoUpdateOverdueAfter {
		return nil
	}

	return s.updateAutoUpdateState(ctx, func(q *store.Q, cur *autoUpdateState) error {
		if cur.OverdueTold == ver {
			return nil
		}
		cur.OverdueTold = ver
		cur.OverdueToldAt = now.UnixMilli()
		details := map[string]any{"version": ver, "detail": "the update service on the server does not answer"}
		link := s.Cfg.BaseURL + "/settings/admin/system"
		return s.tellAdmins(ctx, q, noticeAutoUpdateOverdue, details, func(installation string, u User) Mail {
			return autoUpdateMail(installation, *u.Email, u.Locale, link, noticeAutoUpdateOverdue, ver, "the update service on the server does not answer")
		})
	})
}

// resolveAutoUpdateStatus derives the visible auto-update state from the stored
// state, the running version, and the newest report. started and installed
// apply at or after LastNextAt; rolled-back and failed hold until a check
// stores a decision (LastDecisionAt).
func resolveAutoUpdateStatus(st autoUpdateState, rawVersion string, nowMilli int64) (action, reason, candidate string, waitUntil *int64) {
	action, reason, candidate = st.LastAction, st.LastReason, st.LastCandidate
	if st.WaitUntil > 0 {
		v := st.WaitUntil
		waitUntil = &v
	}
	running, hasRunning := runningReleaseVersion(rawVersion)
	decisionAt := st.LastDecisionAt
	if decisionAt == 0 {
		decisionAt = st.LastNextAt
	}

	if len(st.Reports) > 0 {
		rep := st.Reports[0]
		repVer, hasRepVer := runningReleaseVersion(rep.Version)
		switch rep.State {
		case "started":
			if rep.At >= st.LastNextAt && hasRunning && hasRepVer {
				if cmp := running.Compare(repVer); cmp < 0 {
					return "installing", "", repVer.String(), nil
				} else if cmp == 0 {
					return "watching", "", repVer.String(), nil
				}
			}
		case "installed":
			if rep.At >= st.LastNextAt {
				cand, hasCand := runningReleaseVersion(candidate)
				if candidate == "" || (hasCand && hasRepVer && cand.Compare(repVer) <= 0) {
					return "nothing", "up_to_date", "", nil
				}
			}
		case "rolled-back":
			if rep.At >= decisionAt && hasRepVer && (!hasRunning || running.Compare(repVer) < 0) {
				return "wait", "rolled_back", repVer.String(), nil
			}
		case "failed":
			if rep.At >= decisionAt && hasRepVer {
				var until *int64
				if f, ok := st.Failures[repVer.String()]; ok && f.Count > 0 {
					if retryAt, permanent := failureRetryAt(f); !permanent && nowMilli < retryAt {
						until = &retryAt
					}
				}
				return "wait", "failed_before", repVer.String(), until
			}
		}
	}

	if candidate != "" && hasRunning {
		if cand, ok := runningReleaseVersion(candidate); ok && running.Compare(cand) >= 0 {
			return "nothing", "up_to_date", "", nil
		}
	}
	if action == "install" {
		cand, ok := runningReleaseVersion(candidate)
		if !hasRunning || !ok || running.Compare(cand) >= 0 {
			return "nothing", "up_to_date", "", nil
		}
		candStr := cand.String()
		if st.InstallNowVersion != candStr {
			if slices.Contains(st.RolledBack, candStr) {
				return "wait", "rolled_back", candStr, nil
			}
			if f, hasFail := st.Failures[candStr]; hasFail && f.Count > 0 {
				if retryAt, permanent := failureRetryAt(f); permanent {
					return "wait", "failed_before", candStr, nil
				} else if nowMilli < retryAt {
					return "wait", "failed_before", candStr, &retryAt
				}
			}
		}
	}
	return action, reason, candidate, waitUntil
}

func (s *Service) autoUpdateStatus(ctx context.Context, q *store.Q) (AutoUpdateStatus, error) {
	set, err := s.settings(ctx, q)
	if err != nil {
		return AutoUpdateStatus{}, err
	}
	raw, err := setting(ctx, q, autoUpdateStateKey, "{}")
	if err != nil {
		return AutoUpdateStatus{}, err
	}
	st := fromJSON[autoUpdateState](raw)
	action, reason, candidate, waitUntil := resolveAutoUpdateStatus(st, s.Version, s.clock().UnixMilli())
	out := AutoUpdateStatus{
		Mode:              set.AutoUpdateMode,
		WaitHours:         set.AutoUpdateWaitHours,
		QuietStart:        set.AutoUpdateQuietStart,
		QuietEnd:          set.AutoUpdateQuietEnd,
		QuietTZ:           set.AutoUpdateQuietTZ,
		Paused:            set.AutoUpdatePaused,
		LastAction:        action,
		LastReason:        reason,
		LastCandidate:     candidate,
		WaitUntil:         waitUntil,
		ApprovedVersion:   st.ApprovedVersion,
		InstallNowVersion: st.InstallNowVersion,
		Reports:           orEmpty(st.Reports),
	}
	if st.LastNextAt > 0 {
		v := st.LastNextAt
		out.LastNextAt = &v
	}
	if st.BadSigAt > 0 {
		out.BadSignature = &AutoUpdateBadSig{Version: st.BadSigTold, Error: st.BadSigError, At: st.BadSigAt}
	}
	return out, nil
}

var autoUpdateMailTexts = map[string]map[string][2]string{
	"en": {
		noticeAutoUpdateRolledBack: {"%s: automatic update to %s was rolled back", "Kura could not stay healthy on version %s and went back to the previous version."},
		noticeAutoUpdateFailed:     {"%s: automatic update to %s failed", "Kura could not install version %s."},
		noticeAutoUpdateBadSig:     {"%s: signature check failed for version %s", "The release signature or checksum for version %s did not verify. It was not installed."},
		noticeAutoUpdateOverdue:    {"%s: the update service on the server does not answer", "Version %s is ready to install, but the update service on the server has not checked in."},
	},
	"tr": {
		noticeAutoUpdateRolledBack: {"%s: %s sürümüne otomatik güncelleme geri alındı", "Kura %s sürümünde sağlıklı kalamadı ve önceki sürüme geri döndü."},
		noticeAutoUpdateFailed:     {"%s: %s sürümüne otomatik güncelleme başarısız oldu", "Kura %s sürümünü kuramadı."},
		noticeAutoUpdateBadSig:     {"%s: %s sürümünün imza kontrolü başarısız oldu", "%s sürümünün release imzası veya checksum değeri doğrulanamadı. Kurulmadı."},
		noticeAutoUpdateOverdue:    {"%s: sunucudaki güncelleme servisi yanıt vermiyor", "%s sürümü kuruluma hazır, ancak sunucudaki güncelleme servisi yanıt vermedi."},
	},
}

func autoUpdateMail(installation, to, locale, link, kind, ver, detail string) Mail {
	lang := "en"
	if locale == "tr" {
		lang = "tr"
	}
	texts := autoUpdateMailTexts[lang][kind]
	sentence := fmt.Sprintf(texts[1], ver)
	subject := fmt.Sprintf(texts[0], installation, ver)
	if kind == noticeAutoUpdateOverdue {
		subject = fmt.Sprintf(texts[0], installation)
	}
	text := sentence
	quote := ""
	if detail != "" {
		text += "\n\n" + detail
		quote = unlinked(detail)
	}
	heading, button := "Automatic update needs attention", "Open system state"
	if lang == "tr" {
		heading, button = "Otomatik güncelleme ilgi bekliyor", "Sistem durumunu aç"
	}
	return Mail{
		To:      to,
		Subject: subject,
		Text:    text + "\n\n" + link + "\n",
		HTML: &mailer.Content{
			Lang:         lang,
			Installation: installation,
			Heading:      heading,
			Paragraphs:   []string{sentence},
			Quote:        quote,
			ButtonLabel:  button,
			ButtonURL:    link,
		},
	}
}
