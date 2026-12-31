package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/argon2"

	"github.com/emresimseeek/kura/internal/store"
)

type User struct {
	ID           string  `db:"id" json:"id"`
	Kind         string  `db:"kind" json:"kind"`
	OwnerID      *string `db:"owner_id" json:"owner_id"`
	ProgramOf    *string `db:"program_of" json:"program_of" doc:"The agent whose key a program uses that works under this name. null for others"`
	Program      *string `db:"program" json:"program" doc:"The program of an agent, such as claude code. null for people and unknown"`
	AgentType    *string `db:"agent_type" json:"agent_type" enum:"runner,program" doc:"runner works on a runner, program connects with a key. null for people"`
	Email        *string `db:"email" json:"email"`
	VerifiedAt   *int64  `db:"email_verified_at" json:"-"`
	Name         string  `db:"name" json:"name"`
	OwnerName    *string `db:"-" json:"owner_name" doc:"Name of the owner of an agent. null for people and when missing"`
	AvatarFileID *string `db:"avatar_file_id" json:"avatar_file_id"`
	Locale       string  `db:"locale" json:"locale"`
	TimeZone     string  `db:"time_zone" json:"time_zone"`
	// Only the account itself shows these.
	WeekStart      string  `db:"week_start" json:"-"`
	ProjectView    string  `db:"project_view" json:"-"`
	ThemeMode      *string `db:"theme_mode" json:"-"`
	ThemeGround    string  `db:"theme_ground" json:"-"`
	ThemeAccent    string  `db:"theme_accent" json:"-"`
	ThemeFont      string  `db:"theme_font" json:"-"`
	ThemeCodeFont  string  `db:"theme_code_font" json:"-"`
	ShowGitHubStar bool    `db:"show_github_star" json:"-"`
	IsAdmin        bool    `db:"is_admin" json:"is_admin"`
	PausedAt       *int64  `db:"agent_paused_at" json:"-"`
	DisabledAt     *int64  `db:"disabled_at" json:"disabled_at"`
	CreatedAt      int64   `db:"created_at" json:"created_at"`
	UpdatedAt      int64   `db:"updated_at" json:"updated_at"`
}

type Session struct {
	ID         string `db:"id" json:"id"`
	UserID     string `db:"user_id" json:"-"`
	TokenHash  string `db:"token_hash" json:"-"`
	IP         string `db:"ip" json:"ip"`
	UserAgent  string `db:"user_agent" json:"user_agent"`
	LastSeenAt int64  `db:"last_seen_at" json:"last_seen_at"`
	ExpiresAt  int64  `db:"expires_at" json:"expires_at"`
	CreatedAt  int64  `db:"created_at" json:"created_at"`
	Current    bool   `db:"-" json:"current"`
}

const SessionLifetime = 30 * 24 * time.Hour

// Passwords

const argonTime, argonMemory, argonKeyLen = 2, 19 * 1024, 32

func (s *Service) hashPassword(password string) string {
	s.hashing <- struct{}{}
	defer func() { <-s.hashing }()
	salt := make([]byte, 16)
	rand.Read(salt)
	key := argon2.IDKey([]byte(password), salt, argonTime, s.hashMemory, 1, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=1$%s$%s", s.hashMemory, argonTime,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}

func (s *Service) checkPassword(encoded, password string) bool {
	s.hashing <- struct{}{}
	defer func() { <-s.hashing }()
	var memory, passes uint32
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 {
		return false
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=1", &memory, &passes); err != nil {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare(argon2.IDKey([]byte(password), salt, passes, memory, 1, uint32(len(want))), want) == 1
}

func validPassword(p string) error {
	if len(p) < 10 {
		return invalid("Use a password with at least 10 characters")
	}
	if len(p) > 512 {
		return invalid("The password is too long")
	}
	return nil
}

func normalEmail(v string) (string, error) {
	a, err := mail.ParseAddress(strings.TrimSpace(v))
	// Quoted parts could hold characters that end the address early in a mail
	// command.
	if err != nil || a.Name != "" || len(a.Address) > 254 || strings.ContainsAny(a.Address, " \t<>\"\\,;") {
		return "", invalid("Enter a valid email address")
	}
	email := lowerEmail(a.Address)
	if email == "" {
		return "", invalid("Enter a valid email address")
	}
	return email, nil
}

// lowerEmail is an address as accounts have it, in lower case. It is empty when that
// would make an ASCII letter of another one, such as k of the Kelvin sign: to a mail
// server these are two addresses, so whoever has one does not have the other.
func lowerEmail(v string) string {
	if strings.ContainsFunc(v, func(r rune) bool { return r > unicode.MaxASCII && unicode.ToLower(r) <= unicode.MaxASCII }) {
		return ""
	}
	return strings.ToLower(v)
}

// SameEmail reports whether v is the address of an account, in any case. Unlike
// strings.EqualFold it does not take a letter for one that only looks like it.
func SameEmail(account, v string) bool { return account != "" && lowerEmail(v) == account }

// First run and sign-in

func (s *Service) NeedsSetup(ctx context.Context) (bool, error) {
	var hasHuman bool
	err := s.DB.Q().Get(ctx, &hasHuman, `SELECT EXISTS (SELECT 1 FROM users WHERE kind = 'human')`)
	return !hasHuman, err
}

type SetupInput struct{ Name, Email, Password, Workspace, Locale, TimeZone string }

// Setup creates the first account, which administers the installation.
func (s *Service) Setup(ctx context.Context, in SetupInput, ip, agent string) (User, string, error) {
	var u User
	var token string
	done := fail(409, "already_set_up", "Kura is already set up")
	if err := validPassword(in.Password); err != nil {
		return u, "", err
	}
	if open, err := s.NeedsSetup(ctx); err != nil {
		return u, "", err
	} else if !open {
		return u, "", done
	}
	hash := s.hashPassword(in.Password)
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		// Writing the same row makes a second setup wait for this one.
		if err := saveSetting(ctx, q, "registration", "closed"); err != nil {
			return err
		}
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM users WHERE kind = 'human'`); err != nil {
			return err
		}
		if n > 0 {
			return done
		}
		var err error
		if u, err = createUser(ctx, q, newUser{Name: in.Name, Email: in.Email, Hash: hash, Locale: in.Locale, TimeZone: in.TimeZone, Admin: true, SeenVersion: s.newsVersion()}); err != nil {
			return err
		}
		if _, err = createWorkspace(ctx, q, u.ID, in.Workspace); err != nil {
			return err
		}
		if err := s.mailVerification(ctx, q, u, deref(u.Email)); err != nil {
			return err
		}
		token, err = createSession(ctx, q, u.ID, ip, agent)
		return err
	})
	return u, token, err
}

type newUser struct {
	Name, Email, Hash, Locale, TimeZone, SeenVersion string
	Admin, Verified                                  bool
}

func createUser(ctx context.Context, q *store.Q, in newUser) (User, error) {
	now := store.Now()
	u := User{ID: store.NewID(), Kind: "human", Locale: "en", TimeZone: "UTC", IsAdmin: in.Admin, CreatedAt: now, UpdatedAt: now}
	var err error
	if u.Name, err = line("Name", in.Name, 1, 80); err != nil {
		return u, err
	}
	email, err := normalEmail(in.Email)
	if err != nil {
		return u, err
	}
	u.Email = &email
	if in.Verified {
		u.VerifiedAt = &now
	}
	if in.Locale == "tr" {
		u.Locale = "tr"
	}
	// The browser suggests the zone. One this server does not know must not
	// keep anybody out; it can be changed later.
	if validTimeZone(in.TimeZone) == nil {
		u.TimeZone = in.TimeZone
	}
	err = q.Insert(ctx, "users", "id, kind, email, email_verified_at, name, locale, time_zone, is_admin, created_at, updated_at",
		u.ID, u.Kind, u.Email, u.VerifiedAt, u.Name, u.Locale, u.TimeZone, u.IsAdmin, now, now)
	if err != nil {
		return u, orConflict(err, "An account with this email already exists")
	}
	if err := markNewUserNewsSeen(ctx, q, u.ID, in.SeenVersion, now); err != nil {
		return u, err
	}
	if in.Hash != "" {
		err = q.Insert(ctx, "passwords", "user_id, hash, updated_at", u.ID, in.Hash, now)
	}
	return u, err
}

func validTimeZone(name string) error {
	if name == "" || name == "Local" || len(name) > 64 {
		return invalid("Unknown time zone")
	}
	if _, err := time.LoadLocation(name); err != nil {
		return invalid("Unknown time zone")
	}
	return nil
}

// location is where a stored time zone lies. One that this system does not
// know counts as UTC.
func location(timeZone string) *time.Location {
	if zone, err := time.LoadLocation(timeZone); err == nil {
		return zone
	}
	return time.UTC
}

// startOf returns the first moment of a date like 2026-01-31 in a zone. Where
// clocks change at midnight that is not always 00:00, and time.Date may then
// return an hour of the day before.
func startOf(date string, zone *time.Location) (time.Time, error) {
	t, err := time.ParseInLocation(time.DateOnly, date, zone)
	if err == nil && t.Format(time.DateOnly) < date {
		t = t.Add(time.Hour)
	}
	return t, err
}

// endOf returns the first moment after a date in a zone.
func endOf(date string, zone *time.Location) (time.Time, error) {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return day, err
	}
	return startOf(day.AddDate(0, 0, 1).Format(time.DateOnly), zone)
}

func createSession(ctx context.Context, q *store.Q, userID, ip, agent string) (string, error) {
	token, now := randomToken(""), store.Now()
	agent = strings.ToValidUTF8(agent[:min(len(agent), 300)], "")
	return token, q.Insert(ctx, "sessions", "id, user_id, token_hash, ip, user_agent, last_seen_at, expires_at, created_at",
		store.NewID(), userID, hashToken(token), ip, agent, now, now+SessionLifetime.Milliseconds(), now)
}

var errUnverified = fail(403, "email_unverified", "Open the link that was sent to your email address first")

// signIn opens a session. When the address has to be verified first, it mails
// the link and returns no token; the caller then answers errUnverified, after
// the commit that sends the link.
func (s *Service) signIn(ctx context.Context, q *store.Q, u User, ip, agent string) (string, error) {
	set, err := s.settings(ctx, q)
	if err != nil {
		return "", err
	}
	if s.mustVerify(set, u) {
		return "", s.mailVerification(ctx, q, u, deref(u.Email))
	}
	return createSession(ctx, q, u.ID, ip, agent)
}

func (s *Service) mustVerify(set Settings, u User) bool {
	return set.RequireEmailVerification && s.Cfg.SMTPURL != "" && u.VerifiedAt == nil && !u.IsAdmin
}

type LoginInput struct{ Email, Password, Code string }

func (s *Service) Login(ctx context.Context, in LoginInput, ip, agent string) (User, string, error) {
	email, address := lowerEmail(strings.TrimSpace(in.Email)), addressKey(ip)
	bad := fail(401, "bad_credentials", "The email or password is not right")
	if len(email) > 254 {
		return User{}, "", bad
	}
	here, all := []limit{{"login:" + email + " " + address, 10}, {"login-ip:" + address, 50}}, limit{"login:" + email, 100}
	undo, err := s.limits.take(append(here, all)...)
	if err != nil && s.limits.full(all) && s.signedInFrom(ctx, email, address) {
		// Whoever uses up the tries for the account does not keep its owner out.
		undo, err = s.limits.take(here...)
	}
	if err != nil {
		return User{}, "", err
	}
	var row struct {
		User
		Hash string `db:"hash"`
	}
	const query = `SELECT u.*, p.hash FROM users u JOIN passwords p ON p.user_id = u.id WHERE u.email = ? AND u.kind = 'human'`
	err = s.DB.Q().Get(ctx, &row, query, email)
	if store.NotFound(err) {
		s.hashPassword(in.Password) // Take as long as for a real account.
		return User{}, "", bad
	}
	if err != nil {
		return User{}, "", err
	}
	checked := row.Hash
	if !s.checkPassword(checked, in.Password) {
		return User{}, "", bad
	}
	var token string
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		// The account may have been disabled or got another password since.
		if err := q.Lock(ctx, "users", row.ID); err != nil {
			return err
		}
		if err := q.Get(ctx, &row, query, email); store.NotFound(err) {
			return bad
		} else if err != nil {
			return err
		}
		if row.Hash != checked || row.DisabledAt != nil {
			return bad
		}
		on, err := twoFactorOn(ctx, q, row.ID)
		if err != nil {
			return err
		}
		if on && in.Code == "" {
			undo()
			return fail(401, "two_factor_required", "Enter the code from your authenticator app")
		}
		if on {
			if err := s.tryCode(ctx, q, row.ID, row.Hash, in.Code); err != nil {
				return err
			}
		}
		token, err = s.signIn(ctx, q, row.User, ip, agent)
		return err
	})
	if err != nil {
		if _, code, _ := StatusOf(err); code == "bad_code" {
			s.warnOfCodes(ctx, row.User, checked)
		}
		return User{}, "", err
	}
	undo()
	if token == "" {
		return User{}, "", errUnverified
	}
	return row.User, token, nil
}

// signedInFrom reports whether the account has a session that was last used
// from this address.
func (s *Service) signedInFrom(ctx context.Context, email, address string) bool {
	var ips []string
	err := s.DB.Q().Select(ctx, &ips, `SELECT s.ip FROM sessions s JOIN users u ON u.id = s.user_id WHERE u.email = ? AND s.expires_at > ?`, email, store.Now())
	return err == nil && slices.ContainsFunc(ips, func(ip string) bool { return addressKey(ip) == address })
}

// codesPerDay are the limits for wrong codes after a right password. The first
// starts again with a new password, so that somebody who knew the old one does
// not keep the owner out. The second also stops those who can reset it.
func codesPerDay(userID, hash string) []limit {
	return []limit{{"code:" + userID + " " + hash, 20}, {"code:" + userID, 60}}
}

// tryCode is useCode with limits for the account, because whoever has the
// password can change addresses. It must be called after the password was
// checked: nobody else may use up these tries.
func (s *Service) tryCode(ctx context.Context, q *store.Q, userID, hash, code string) error {
	undoDay, err := s.daily.take(codesPerDay(userID, hash)...)
	if err != nil {
		return fail(429, "too_many_codes", "Too many wrong codes today. Choose a new password, or try again tomorrow")
	}
	undo, err := s.limits.take(limit{"code:" + userID + " " + hash, 10})
	if err != nil {
		undoDay()
		return err
	}
	if err := s.useCode(ctx, q, userID, code); err != nil {
		return err
	}
	undoDay()
	undo()
	return nil
}

// warnOfCodes mails the owner of an account once a day when somebody with the
// password used up the tries for the code.
func (s *Service) warnOfCodes(ctx context.Context, u User, hash string) {
	if s.Cfg.SMTPURL == "" || !s.daily.full(codesPerDay(u.ID, hash)...) {
		return
	}
	if _, err := s.daily.take(limit{"code-mail:" + u.ID + " " + hash, 1}); err != nil {
		return
	}
	if err := s.mailLink(ctx, s.DB.Q(), "codes", deref(u.Email), u.Locale, s.Cfg.BaseURL+"/forgot-password"); err != nil {
		s.Log.Error("the mail about wrong codes was not sent", "user", u.ID, "err", err)
	}
}

// SessionActor resolves a session cookie.
func (s *Service) SessionActor(ctx context.Context, token, ip string) (Actor, error) {
	var row struct {
		User
		SessionID string `db:"session_id"`
		SeenAt    int64  `db:"seen_at"`
	}
	now := store.Now()
	err := s.DB.Q().Get(ctx, &row, `SELECT u.*, s.id AS session_id, s.last_seen_at AS seen_at FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ? AND u.disabled_at IS NULL`, hashToken(token), now)
	if store.NotFound(err) {
		return Actor{}, errSignIn
	}
	if err != nil {
		return Actor{}, err
	}
	if now-row.SeenAt > 5*60_000 {
		if err := s.DB.Q().Exec(ctx, `UPDATE sessions SET last_seen_at = ?, expires_at = ?, ip = ? WHERE id = ?`,
			now, now+SessionLifetime.Milliseconds(), ip, row.SessionID); err != nil {
			return Actor{}, err
		}
	}
	return Actor{UserID: row.ID, Name: row.Name, Kind: row.Kind, IsAdmin: row.IsAdmin, Via: "web", IP: ip, SessionID: row.SessionID}, nil
}

func (s *Service) Logout(ctx context.Context, a Actor, token string) error {
	// The live connection of this browser ends too. Others connect again.
	defer s.Live.Disconnect(a.UserID)
	return s.DB.Q().Exec(ctx, `DELETE FROM sessions WHERE token_hash = ?`, hashToken(token))
}

func sessionsOf(ctx context.Context, q *store.Q, userID, currentID string) ([]Session, error) {
	var out []Session
	err := q.Select(ctx, &out, `SELECT * FROM sessions WHERE user_id = ? AND expires_at > ? ORDER BY id DESC`, userID, store.Now())
	for i := range out {
		out[i].Current = out[i].ID == currentID
	}
	return orEmpty(out), err
}

func (s *Service) Sessions(ctx context.Context, a Actor) ([]Session, error) {
	if err := a.Person(); err != nil {
		return nil, err
	}
	return sessionsOf(ctx, s.DB.Q(), a.UserID, a.SessionID)
}

// endSessions ends one session of a user, or all but the one to keep when id
// is empty.
func (s *Service) endSessions(ctx context.Context, q *store.Q, userID, id, keep string) error {
	if id == "" {
		if err := q.Exec(ctx, `DELETE FROM sessions WHERE user_id = ? AND id <> ?`, userID, keep); err != nil {
			return err
		}
		// A program that was allowed a moment ago has not fetched its tokens yet.
		if err := q.Exec(ctx, `DELETE FROM oauth_codes WHERE user_id = ? AND used_at IS NULL`, userID); err != nil {
			return err
		}
	} else if n, err := q.ExecN(ctx, `DELETE FROM sessions WHERE user_id = ? AND id = ?`, userID, id); err != nil {
		return err
	} else if n == 0 {
		return errNotFound
	}
	q.AfterCommit(func() { s.Live.Disconnect(userID) })
	return nil
}

// RevokeSession ends one session, or every other session when id is empty.
func (s *Service) RevokeSession(ctx context.Context, a Actor, id string) error {
	if err := a.Person(); err != nil {
		return err
	}
	return s.endSessions(ctx, s.DB.Q(), a.UserID, id, a.SessionID)
}

// Account

type Account struct {
	User
	HasPassword   bool     `json:"has_password"`
	TwoFactor     bool     `json:"two_factor"`
	Providers     []string `json:"providers"`
	EmailVerified bool     `json:"email_verified"`
	PendingEmail  *string  `json:"pending_email"`
	FirstDay      string   `json:"week_start" enum:"monday,sunday,saturday"`
	OpensWith     string   `json:"project_view" enum:"board,list,backlog,calendar,timeline"`
	Mode          *string  `json:"theme_mode" enum:"system,light,dark" doc:"Null until one was chosen, which means system"`
	Ground        string   `json:"theme_ground" enum:"kura,neutral,stone,zinc,mauve,olive,mist,taupe"`
	Accent        string   `json:"theme_accent" enum:"none,red,orange,amber,yellow,lime,green,emerald,teal,cyan,sky,blue,pink,rose"`
	Font          string   `json:"theme_font" enum:"geist,inter,ibm-plex-sans,source-sans-3,figtree,nunito-sans,atkinson-hyperlegible-next,source-serif-4,system"`
	CodeFont      string   `json:"theme_code_font" enum:"geist-mono,jetbrains-mono,ibm-plex-mono,system"`
	StarLink      bool     `json:"show_github_star"`
	HasUnseenNews bool     `json:"has_unseen_news"`
}

// What a theme is made of. The web app has the colors, in themes.css, and the fonts, in fonts.css.
var (
	themeModes     = []string{"system", "light", "dark"}
	themeGrounds   = []string{"kura", "neutral", "stone", "zinc", "mauve", "olive", "mist", "taupe"}
	themeAccents   = []string{"none", "red", "orange", "amber", "yellow", "lime", "green", "emerald", "teal", "cyan", "sky", "blue", "pink", "rose"}
	themeFonts     = []string{"geist", "inter", "ibm-plex-sans", "source-sans-3", "figtree", "nunito-sans", "atkinson-hyperlegible-next", "source-serif-4", "system"}
	themeCodeFonts = []string{"geist-mono", "jetbrains-mono", "ibm-plex-mono", "system"}
)

func (s *Service) Me(ctx context.Context, a Actor) (Account, error) {
	out := Account{Providers: []string{}}
	if a.UserID == "" {
		return out, errSignIn
	}
	q := s.DB.Q()
	if err := q.Get(ctx, &out.User, `SELECT * FROM users WHERE id = ?`, a.UserID); err != nil {
		return out, err
	}
	var n int
	if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM passwords WHERE user_id = ?`, a.UserID); err != nil {
		return out, err
	}
	out.HasPassword = n > 0
	var err error
	if out.TwoFactor, err = twoFactorOn(ctx, q, a.UserID); err != nil {
		return out, err
	}
	out.EmailVerified = out.VerifiedAt != nil
	out.FirstDay, out.OpensWith = out.WeekStart, out.ProjectView
	out.Mode, out.Ground, out.Accent = out.ThemeMode, out.ThemeGround, out.ThemeAccent
	out.Font, out.CodeFont = out.ThemeFont, out.ThemeCodeFont
	out.StarLink = out.ShowGitHubStar
	if out.HasUnseenNews, err = s.hasUnseenNews(ctx, q, a.UserID); err != nil {
		return out, err
	}
	if out.PendingEmail, err = pendingEmail(ctx, q, out.User); err != nil {
		return out, err
	}
	linked, err := s.providersOf(ctx, q, a.UserID)
	out.Providers = orEmpty(linked[a.UserID])
	return out, err
}

type ProfileInput struct {
	Name           *string `json:"name,omitempty"`
	Email          *string `json:"email,omitempty"`
	Locale         *string `json:"locale,omitempty"`
	TimeZone       *string `json:"time_zone,omitempty"`
	AvatarFileID   *string `json:"avatar_file_id,omitempty"`
	WeekStart      *string `json:"week_start,omitempty" enum:"monday,sunday,saturday"`
	ProjectView    *string `json:"project_view,omitempty" enum:"board,list,backlog,calendar,timeline"`
	ThemeMode      *string `json:"theme_mode,omitempty" enum:"system,light,dark"`
	ThemeGround    *string `json:"theme_ground,omitempty" enum:"kura,neutral,stone,zinc,mauve,olive,mist,taupe"`
	ThemeAccent    *string `json:"theme_accent,omitempty" enum:"none,red,orange,amber,yellow,lime,green,emerald,teal,cyan,sky,blue,pink,rose"`
	ThemeFont      *string `json:"theme_font,omitempty" enum:"geist,inter,ibm-plex-sans,source-sans-3,figtree,nunito-sans,atkinson-hyperlegible-next,source-serif-4,system"`
	ThemeCodeFont  *string `json:"theme_code_font,omitempty" enum:"geist-mono,jetbrains-mono,ibm-plex-mono,system"`
	ShowGitHubStar *bool   `json:"show_github_star,omitempty"`
	Password       *string `json:"password,omitempty" doc:"The current password, to change the email address"`
}

// lockUser loads an account that is about to change.
func lockUser(ctx context.Context, q *store.Q, id string) (User, error) {
	var u User
	if err := q.Lock(ctx, "users", id); err != nil {
		return u, err
	}
	err := q.Get(ctx, &u, `SELECT * FROM users WHERE id = ?`, id)
	return u, orNotFound(err)
}

func (s *Service) UpdateMe(ctx context.Context, a Actor, in ProfileInput) (Account, error) {
	if err := a.Person(); err != nil {
		return Account{}, err
	}
	var email string
	if in.Email != nil {
		var err error
		if email, err = normalEmail(*in.Email); err != nil {
			return Account{}, err
		}
		me, err := s.Me(ctx, a)
		if err != nil {
			return Account{}, err
		}
		if email != deref(me.Email) {
			if err := s.confirmPassword(ctx, a, deref(in.Password)); err != nil {
				return Account{}, err
			}
		}
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		u, err := lockUser(ctx, q, a.UserID)
		if err != nil {
			return err
		}
		if in.Email != nil {
			// The password was asked for before the lock. A new one ended the session since.
			if err := stillSignedIn(ctx, q, a); err != nil {
				return err
			}
		}
		if in.Name != nil {
			if u.Name, err = line("Name", *in.Name, 1, 80); err != nil {
				return err
			}
		}
		if in.Locale != nil {
			if !oneOf(*in.Locale, "en", "tr") {
				return invalid("Unknown language")
			}
			u.Locale = *in.Locale
		}
		if in.TimeZone != nil {
			if err := validTimeZone(*in.TimeZone); err != nil {
				return err
			}
			u.TimeZone = *in.TimeZone
		}
		if in.WeekStart != nil {
			if !oneOf(*in.WeekStart, "monday", "sunday", "saturday") {
				return invalid("Unknown first day of the week")
			}
			u.WeekStart = *in.WeekStart
		}
		if in.ProjectView != nil {
			if !oneOf(*in.ProjectView, "board", "list", "backlog", "calendar", "timeline") {
				return invalid("Unknown view")
			}
			u.ProjectView = *in.ProjectView
		}
		if in.ThemeMode != nil {
			if !oneOf(*in.ThemeMode, themeModes...) {
				return invalid("Unknown theme mode")
			}
			u.ThemeMode = in.ThemeMode
		}
		if in.ThemeGround != nil {
			if !oneOf(*in.ThemeGround, themeGrounds...) {
				return invalid("Unknown theme ground")
			}
			u.ThemeGround = *in.ThemeGround
		}
		if in.ThemeAccent != nil {
			if !oneOf(*in.ThemeAccent, themeAccents...) {
				return invalid("Unknown theme accent")
			}
			u.ThemeAccent = *in.ThemeAccent
		}
		if in.ThemeFont != nil {
			if !oneOf(*in.ThemeFont, themeFonts...) {
				return invalid("Unknown font")
			}
			u.ThemeFont = *in.ThemeFont
		}
		if in.ThemeCodeFont != nil {
			if !oneOf(*in.ThemeCodeFont, themeCodeFonts...) {
				return invalid("Unknown code font")
			}
			u.ThemeCodeFont = *in.ThemeCodeFont
		}
		if in.ShowGitHubStar != nil {
			u.ShowGitHubStar = *in.ShowGitHubStar
		}
		if in.AvatarFileID != nil {
			if *in.AvatarFileID != "" {
				var n int
				if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM files WHERE id = ? AND uploaded_by = ? AND workspace_id IS NULL AND mime_type LIKE 'image/%'`, *in.AvatarFileID, a.UserID); err != nil {
					return err
				}
				if n == 0 {
					return invalid("Upload an image first")
				}
			}
			u.AvatarFileID = optional(*in.AvatarFileID)
		}
		if err := q.Exec(ctx, `UPDATE users SET name = ?, locale = ?, time_zone = ?, avatar_file_id = ?, week_start = ?, project_view = ?,
			theme_mode = ?, theme_ground = ?, theme_accent = ?, theme_font = ?, theme_code_font = ?, show_github_star = ?, updated_at = ? WHERE id = ?`,
			u.Name, u.Locale, u.TimeZone, u.AvatarFileID, u.WeekStart, u.ProjectView,
			u.ThemeMode, u.ThemeGround, u.ThemeAccent, u.ThemeFont, u.ThemeCodeFont, u.ShowGitHubStar, store.Now(), u.ID); err != nil {
			return err
		}
		if in.Email == nil {
			return nil
		}
		return s.requestEmail(ctx, q, a, u, email)
	})
	if err != nil {
		return Account{}, err
	}
	return s.Me(ctx, a)
}

// confirmPassword protects sensitive account changes. Accounts that sign in
// only through a provider have no password to confirm. Call it before a
// transaction, because checking takes a while.
func (s *Service) confirmPassword(ctx context.Context, a Actor, password string) error {
	undo, err := s.limits.take(limit{"confirm:" + a.UserID, 10})
	if err != nil {
		return err
	}
	var hash string
	err = s.DB.Q().Get(ctx, &hash, `SELECT hash FROM passwords WHERE user_id = ?`, a.UserID)
	if err != nil && !store.NotFound(err) {
		return err
	}
	if err == nil && !s.checkPassword(hash, password) {
		return fail(403, "bad_password", "The current password is not right")
	}
	undo()
	return nil
}

func setPassword(ctx context.Context, q *store.Q, userID, hash string) error {
	return q.Exec(ctx, `INSERT INTO passwords (user_id, hash, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET hash = excluded.hash, updated_at = excluded.updated_at`, userID, hash, store.Now())
}

func (s *Service) ChangePassword(ctx context.Context, a Actor, current, next string) error {
	if err := a.Person(); err != nil {
		return err
	}
	if err := validPassword(next); err != nil {
		return err
	}
	if err := s.confirmPassword(ctx, a, current); err != nil {
		return err
	}
	hash := s.hashPassword(next)
	return s.DB.Tx(ctx, func(q *store.Q) error {
		// The current password was asked for before the lock. A new one ended the session since.
		if err := q.Lock(ctx, "users", a.UserID); err != nil {
			return err
		}
		if err := stillSignedIn(ctx, q, a); err != nil {
			return err
		}
		if err := s.replacePassword(ctx, q, a.UserID, hash, a.SessionID); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "password.changed", "user", a.UserID, nil)
	})
}

// Links to choose a password. The prefix says how the link travelled: only a
// mailed one proves that the address belongs to the person.
const (
	mailedReset = "m-"
	handedReset = "h-"
)

func (s *Service) resetLink(ctx context.Context, q *store.Q, userID, kind string, lifetime time.Duration) (string, error) {
	token := randomToken(kind)
	return s.Cfg.BaseURL + "/reset-password?token=" + url.QueryEscape(token),
		q.Insert(ctx, "password_resets", "token_hash, user_id, expires_at", hashToken(token), userID, store.Now()+lifetime.Milliseconds())
}

// RequestPasswordReset sends a link when the account exists. The caller is
// never told whether it does. The account is looked up later, because the time
// to answer would tell.
func (s *Service) RequestPasswordReset(ctx context.Context, email, ip string) error {
	if s.Cfg.SMTPURL == "" {
		return fail(409, "no_email", "This server does not send email. Ask an administrator to reset your password")
	}
	email = lowerEmail(strings.TrimSpace(email))
	if len(email) > 254 {
		return nil
	}
	if _, err := s.limits.take(limit{"reset-ip:" + addressKey(ip), 10}, limit{"reset:" + email, 5}); err != nil {
		return err
	}
	return s.enqueue(ctx, s.DB.Q(), "reset", email)
}

func (s *Service) mailReset(ctx context.Context, email string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var u User
		err := q.Get(ctx, &u, `SELECT * FROM users WHERE email = ? AND kind = 'human' AND disabled_at IS NULL`, email)
		if store.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		link, err := s.resetLink(ctx, q, u.ID, mailedReset, time.Hour)
		if err != nil {
			return err
		}
		return s.mailLink(ctx, q, "reset", email, u.Locale, link)
	})
}

func (s *Service) ResetPassword(ctx context.Context, token, next, ip string) error {
	if err := validPassword(next); err != nil {
		return err
	}
	expired := fail(410, "expired", "This link has expired. Ask for a new one")
	var userID string
	find := func(q *store.Q) error {
		err := q.Get(ctx, &userID, `SELECT r.user_id FROM password_resets r JOIN users u ON u.id = r.user_id
			WHERE r.token_hash = ? AND r.expires_at > ? AND u.disabled_at IS NULL`, hashToken(token), store.Now())
		if store.NotFound(err) {
			return expired
		}
		return err
	}
	// Hashing is slow, so nobody without a link gets that far.
	if err := find(s.DB.Q()); err != nil {
		return err
	}
	hash := s.hashPassword(next)
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := find(q); err != nil {
			return err
		}
		if n, err := q.ExecN(ctx, `DELETE FROM password_resets WHERE token_hash = ?`, hashToken(token)); err != nil {
			return err
		} else if n == 0 {
			return expired
		}
		if strings.HasPrefix(token, mailedReset) {
			n, err := q.ExecN(ctx, `UPDATE users SET email_verified_at = ? WHERE id = ? AND email_verified_at IS NULL`, store.Now(), userID)
			if err != nil {
				return err
			}
			if n > 0 {
				wakeIDs := s.wakeEndedIDs(ctx, q, userID, false)
				if err := dropOtherAccess(ctx, q, userID); err != nil {
					return err
				}
				s.wakeEnded(q, wakeIDs...)
			}
		}
		if err := s.replacePassword(ctx, q, userID, hash, ""); err != nil {
			return err
		}
		return s.audit(ctx, q, Actor{UserID: userID, Via: "web", IP: ip}, "password.reset", "user", userID, nil)
	})
}

// dropOtherAccess ends every way into an account besides its password. Someone
// else may have made the account with an address that was not theirs, and left
// themselves a way back.
func dropOtherAccess(ctx context.Context, q *store.Q, userID string) error {
	if err := dropLinks(ctx, q, userID); err != nil {
		return err
	}
	if err := q.Exec(ctx, `DELETE FROM calendar_feeds WHERE user_id = ?`, userID); err != nil {
		return err
	}
	return q.Exec(ctx, `UPDATE api_keys SET revoked_at = ? WHERE revoked_at IS NULL
		AND user_id IN (SELECT id FROM users WHERE id = ? OR owner_id = ?)`, store.Now(), userID, userID)
}

// replacePassword also ends open links, a change of address that nobody confirmed yet, the programs connected by a sign-in in the browser
// and all sessions but the one to keep. API keys stay.
func (s *Service) replacePassword(ctx context.Context, q *store.Q, userID, hash, keepSession string) error {
	// Waits for a sign-in with the old password, whose session must end too.
	if err := q.Lock(ctx, "users", userID); err != nil {
		return err
	}
	if err := setPassword(ctx, q, userID, hash); err != nil {
		return err
	}
	if err := q.Exec(ctx, `DELETE FROM password_resets WHERE user_id = ?`, userID); err != nil {
		return err
	}
	// Its link needs no sign-in, so it must not outlive the password that asked for it.
	// The link that confirms the present address stays: only its mailbox has it.
	if err := q.Exec(ctx, `DELETE FROM email_verifications WHERE user_id = ?
		AND email <> COALESCE((SELECT email FROM users WHERE id = ?), '')`, userID, userID); err != nil {
		return err
	}
	wakeIDs := s.wakeEndedIDs(ctx, q, userID, true)
	if err := q.Exec(ctx, `UPDATE api_keys SET revoked_at = ? WHERE kind = 'browser' AND revoked_at IS NULL
		AND user_id IN (SELECT id FROM users WHERE owner_id = ?)`, store.Now(), userID); err != nil {
		return err
	}
	s.wakeEnded(q, wakeIDs...)
	return s.endSessions(ctx, q, userID, "", keepSession)
}

// SetPasswordByEmail is for the command line on the server.
func (s *Service) SetPasswordByEmail(ctx context.Context, email, next string) error {
	if err := validPassword(next); err != nil {
		return err
	}
	hash := s.hashPassword(next)
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var id string
		if err := q.Get(ctx, &id, `SELECT id FROM users WHERE email = ?`, lowerEmail(strings.TrimSpace(email))); err != nil {
			return orNotFound(err)
		}
		return s.replacePassword(ctx, q, id, hash, "")
	})
}

// AddUser is for the command line on the server.
func (s *Service) AddUser(ctx context.Context, name, email, password string, admin bool) (User, error) {
	if err := validPassword(password); err != nil {
		return User{}, err
	}
	hash := s.hashPassword(password)
	var u User
	err := s.DB.Tx(ctx, func(q *store.Q) (err error) {
		u, err = createUser(ctx, q, newUser{Name: name, Email: email, Hash: hash, Admin: admin, SeenVersion: s.newsVersion()})
		return err
	})
	return u, err
}

func (s *Service) DisableTwoFactorByEmail(ctx context.Context, email string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var id string
		if err := q.Get(ctx, &id, `SELECT id FROM users WHERE email = ?`, lowerEmail(strings.TrimSpace(email))); err != nil {
			return orNotFound(err)
		}
		return dropTwoFactor(ctx, q, id)
	})
}

// Two-factor sign-in (RFC 6238, SHA-1, 6 digits, 30 seconds)

func twoFactorOn(ctx context.Context, q *store.Q, userID string) (bool, error) {
	var n int
	err := q.Get(ctx, &n, `SELECT COUNT(*) FROM two_factor WHERE user_id = ? AND confirmed_at IS NOT NULL`, userID)
	return n > 0, err
}

func dropTwoFactor(ctx context.Context, q *store.Q, userID string) error {
	if err := q.Exec(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
		return err
	}
	return q.Exec(ctx, `DELETE FROM two_factor WHERE user_id = ?`, userID)
}

func totp(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, secret)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[off:])&0x7fffffff)%1_000_000)
}

var errTwoFactorOn = fail(409, "already_on", "Two-factor sign-in is already on")

type TwoFactorSetup struct {
	Secret string `json:"secret"`
	URI    string `json:"uri"`
}

func (s *Service) StartTwoFactor(ctx context.Context, a Actor, password string) (TwoFactorSetup, error) {
	var out TwoFactorSetup
	if err := a.Person(); err != nil {
		return out, err
	}
	if err := s.confirmPassword(ctx, a, password); err != nil {
		return out, err
	}
	raw := make([]byte, 20)
	rand.Read(raw)
	out.Secret = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		u, err := lockUser(ctx, q, a.UserID)
		if err != nil {
			return err
		}
		if on, err := twoFactorOn(ctx, q, a.UserID); err != nil {
			return err
		} else if on {
			return errTwoFactorOn
		}
		out.URI = "otpauth://totp/" + url.PathEscape("Kura:"+deref(u.Email)) + "?secret=" + out.Secret + "&issuer=Kura"
		if err := dropTwoFactor(ctx, q, a.UserID); err != nil {
			return err
		}
		return q.Insert(ctx, "two_factor", "user_id, secret", a.UserID, s.seal("totp:"+a.UserID, string(raw)))
	})
	return out, err
}

// ConfirmTwoFactor turns the second factor on and returns recovery codes once.
func (s *Service) ConfirmTwoFactor(ctx context.Context, a Actor, code string) ([]string, error) {
	if err := a.Person(); err != nil {
		return nil, err
	}
	undo, err := s.limits.take(limit{"confirm:" + a.UserID, 10})
	if err != nil {
		return nil, err
	}
	var codes []string
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		// Checked first, or this would tell whether a guessed code is right.
		if on, err := twoFactorOn(ctx, q, a.UserID); err != nil {
			return err
		} else if on {
			return errTwoFactorOn
		}
		if err := s.useCode(ctx, q, a.UserID, code); err != nil {
			return err
		}
		n, err := q.ExecN(ctx, `UPDATE two_factor SET confirmed_at = ? WHERE user_id = ? AND confirmed_at IS NULL`, store.Now(), a.UserID)
		if err != nil {
			return err
		}
		if n == 0 {
			return errTwoFactorOn
		}
		for range 10 {
			raw := make([]byte, 8)
			rand.Read(raw)
			h := hex.EncodeToString(raw)
			c := h[:8] + "-" + h[8:]
			codes = append(codes, c)
			if err := q.Insert(ctx, "recovery_codes", "id, user_id, code_hash", store.NewID(), a.UserID, hashToken(c)); err != nil {
				return err
			}
		}
		return s.audit(ctx, q, a, "two_factor.enabled", "user", a.UserID, nil)
	})
	if err != nil {
		return nil, err
	}
	undo()
	return codes, nil
}

func (s *Service) DisableTwoFactor(ctx context.Context, a Actor, password string) error {
	if err := a.Person(); err != nil {
		return err
	}
	if err := s.confirmPassword(ctx, a, password); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := s.audit(ctx, q, a, "two_factor.disabled", "user", a.UserID, nil); err != nil {
			return err
		}
		return dropTwoFactor(ctx, q, a.UserID)
	})
}

// useCode accepts a current authenticator code or an unused recovery code.
// Each works once.
func (s *Service) useCode(ctx context.Context, q *store.Q, userID, code string) error {
	bad := fail(401, "bad_code", "The code is not right")
	code = strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(code)))
	if len(code) == 16 {
		code = code[:8] + "-" + code[8:]
		n, err := q.ExecN(ctx, `UPDATE recovery_codes SET used_at = ? WHERE user_id = ? AND code_hash = ? AND used_at IS NULL`, store.Now(), userID, hashToken(code))
		if err == nil && n == 0 {
			return bad
		}
		return err
	}
	var row struct {
		Secret string `db:"secret"`
		Last   int64  `db:"last_used_step"`
	}
	if err := q.Get(ctx, &row, `SELECT secret, last_used_step FROM two_factor WHERE user_id = ?`, userID); err != nil {
		if store.NotFound(err) {
			return fail(409, "wrong_state", "Start two-factor sign-in first")
		}
		return err
	}
	secret, err := s.unseal("totp:"+userID, row.Secret)
	if err != nil {
		return err
	}
	now := time.Now().Unix() / 30
	for step := now - 1; step <= now+1; step++ {
		if step > row.Last && subtle.ConstantTimeCompare([]byte(totp([]byte(secret), step)), []byte(code)) == 1 {
			n, err := q.ExecN(ctx, `UPDATE two_factor SET last_used_step = ? WHERE user_id = ? AND last_used_step < ?`, step, userID, step)
			if err == nil && n == 0 {
				return bad
			}
			return err
		}
	}
	return bad
}

// API keys

const (
	apiKeyKindKey     = "key"
	apiKeyKindBrowser = "browser"
)

type APIKey struct {
	ID         string   `db:"id" json:"id"`
	UserID     string   `db:"user_id" json:"user_id"`
	Kind       string   `db:"kind" json:"kind" enum:"key,browser"`
	Name       string   `db:"name" json:"name"`
	Prefix     string   `db:"prefix" json:"prefix"`
	KeyHash    string   `db:"key_hash" json:"-"`
	ScopesRaw  string   `db:"scopes" json:"-"`
	Limited    bool     `db:"limited" json:"limited"`
	Hidden     bool     `db:"hidden" json:"-"`
	Scopes     []string `db:"-" json:"scopes"`
	ProjectIDs []string `db:"-" json:"project_ids"`
	OwnNames   bool     `db:"own_names" json:"own_names" doc:"Each program that uses the key of an agent works under its own name"`
	LastUsedAt *int64   `db:"last_used_at" json:"last_used_at"`
	// What is known about the last use, a moment after it.
	LastUsedIP      string  `db:"last_used_ip" json:"last_used_ip"`
	LastUsedVia     *string `db:"last_used_via" json:"last_used_via" enum:"api,mcp"`
	LastUsedClient  string  `db:"last_used_client" json:"last_used_client"`
	LastAction      string  `db:"last_action" json:"last_action"`
	LastKuraVersion string  `db:"-" json:"last_kura_version" doc:"Version of kura that last reported tokens with this key, while still in the call record"`
	ExpiresAt       *int64  `db:"expires_at" json:"expires_at"`
	RevokedAt       *int64  `db:"revoked_at" json:"revoked_at"`
	CreatedAt       int64   `db:"created_at" json:"created_at"`
	// Only in the list for the person who manages the key.
	LastCall *APIKeyCall `db:"-" json:"last_call"`
}

// managedUser checks that the caller may manage keys of userID: their own, or
// those of an agent they own.
func (s *Service) managedUser(ctx context.Context, q *store.Q, a Actor, userID string) (string, error) {
	if err := a.Person(); err != nil {
		return "", err
	}
	if userID == "" || userID == a.UserID {
		return a.UserID, nil
	}
	var n int
	err := q.Get(ctx, &n, `SELECT COUNT(*) FROM users WHERE id = ? AND kind = 'agent' AND owner_id = ?`, userID, a.UserID)
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", errNotFound
	}
	return userID, nil
}

type APIKeyQuery struct {
	UserID  string `query:"user_id" doc:"An agent of the caller"`
	Agents  bool   `query:"agents" doc:"Also the keys of all agents of the caller"`
	Revoked bool   `query:"revoked" doc:"Also revoked keys, until they are removed after 30 days"`
}

func (s *Service) APIKeys(ctx context.Context, a Actor, in APIKeyQuery) ([]APIKey, error) {
	q := s.DB.Q()
	userID, err := s.managedUser(ctx, q, a, in.UserID)
	if err != nil {
		return nil, err
	}
	where, args := `user_id = ?`, []any{userID}
	if in.Agents && userID == a.UserID {
		where, args = `user_id IN (SELECT id FROM users WHERE id = ? OR (kind = 'agent' AND owner_id = ?))`, []any{userID, userID}
	}
	if !in.Revoked {
		where += notRevoked
	}
	keys, err := selectKeys(ctx, q, where, args...)
	if err != nil {
		return nil, err
	}
	return keys, lastCalls(ctx, q, a, keys, where, args)
}

const notRevoked = ` AND revoked_at IS NULL`

func keysOf(ctx context.Context, q *store.Q, userID string) ([]APIKey, error) {
	return selectKeys(ctx, q, `user_id = ?`+notRevoked, userID)
}

// selectKeys loads keys, newest first. Ephemeral job keys are hidden.
func selectKeys(ctx context.Context, q *store.Q, where string, args ...any) ([]APIKey, error) {
	var keys []APIKey
	if err := q.Select(ctx, &keys, `SELECT * FROM api_keys WHERE (`+where+`) AND NOT hidden ORDER BY id DESC`, args...); err != nil {
		return nil, err
	}
	var places []struct {
		KeyID     string `db:"api_key_id"`
		ProjectID string `db:"project_id"`
	}
	if err := q.Select(ctx, &places, `SELECT api_key_id, project_id FROM api_key_projects
		WHERE api_key_id IN (SELECT id FROM api_keys WHERE (`+where+`) AND NOT hidden)`, args...); err != nil {
		return nil, err
	}
	projects := map[string][]string{}
	for _, p := range places {
		projects[p.KeyID] = append(projects[p.KeyID], p.ProjectID)
	}
	for i, k := range keys {
		slices.Sort(projects[k.ID])
		keys[i].Scopes, keys[i].ProjectIDs = strings.Split(k.ScopesRaw, ","), orEmpty(projects[k.ID])
		keys[i].LastUsedClient = shownClient(k.LastUsedClient)
	}
	return orEmpty(keys), nil
}

type APIKeyInput struct {
	UserID     string   `json:"user_id,omitempty" doc:"An agent of the caller"`
	Name       string   `json:"name"`
	Scopes     []string `json:"scopes,omitempty" enum:"read,write,delete"`
	ProjectIDs []string `json:"project_ids,omitempty" doc:"Empty means every project"`
	ExpiresAt  *int64   `json:"expires_at,omitempty"`
	OwnNames   *bool    `json:"own_names,omitempty" doc:"Default true"`
}

// CreateAPIKey returns the key text once. Only its hash is stored.
func (s *Service) CreateAPIKey(ctx context.Context, a Actor, in APIKeyInput) (APIKey, string, error) {
	slices.Sort(in.ProjectIDs)
	k := APIKey{ID: store.NewID(), Kind: apiKeyKindKey, ExpiresAt: in.ExpiresAt, CreatedAt: store.Now(), ProjectIDs: orEmpty(slices.Compact(in.ProjectIDs)), Limited: len(in.ProjectIDs) > 0,
		OwnNames: in.OwnNames == nil || *in.OwnNames}
	if k.ExpiresAt != nil && *k.ExpiresAt <= k.CreatedAt {
		return k, "", invalid("The key would already be expired")
	}
	var err error
	if k.Name, err = line("Name", in.Name, 1, 60); err != nil {
		return k, "", err
	}
	if len(in.Scopes) == 0 {
		in.Scopes = []string{ScopeRead, ScopeWrite}
	}
	for _, sc := range in.Scopes {
		if !oneOf(sc, ScopeRead, ScopeWrite, ScopeDelete) {
			return k, "", invalid("Unknown scope " + QuoteName(sc))
		}
	}
	if !slices.Contains(in.Scopes, ScopeRead) {
		return k, "", invalid("A key needs at least the read scope")
	}
	k.Scopes = slices.DeleteFunc([]string{ScopeRead, ScopeWrite, ScopeDelete}, func(sc string) bool { return !slices.Contains(in.Scopes, sc) })
	token := newAPIKey()
	k.Prefix = token[:10]
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if k.UserID, err = s.managedUser(ctx, q, a, in.UserID); err != nil {
			return err
		}
		if err := notAName(ctx, q, k.UserID, anything); err != nil {
			return err
		}
		if k.UserID != a.UserID {
			var agentType string
			if err := q.Get(ctx, &agentType, `SELECT COALESCE(agent_type, '') FROM users WHERE id = ?`, k.UserID); err != nil {
				return err
			}
			if agentType == agentRunner {
				return fail(409, "wrong_state", "A runner agent gets its key for each job")
			}
		}
		if err := q.Insert(ctx, "api_keys", "id, user_id, name, prefix, key_hash, scopes, limited, own_names, expires_at, created_at",
			k.ID, k.UserID, k.Name, k.Prefix, hashToken(token), strings.Join(k.Scopes, ","), k.Limited, k.OwnNames, k.ExpiresAt, k.CreatedAt); err != nil {
			return err
		}
		if err := s.markNewsTold(ctx, q, newsScopeKey, k.ID, k.CreatedAt); err != nil {
			return err
		}
		for _, p := range k.ProjectIDs {
			if _, err := s.project(ctx, q, a, p, canRead); err != nil {
				return err
			}
			if err := q.Insert(ctx, "api_key_projects", "api_key_id, project_id", k.ID, p); err != nil {
				return err
			}
		}
		return s.audit(ctx, q, a, "api_key.created", "api_key", k.ID, map[string]any{"name": k.Name, "scopes": k.Scopes})
	})
	return k, token, err
}

type APIKeyChange struct {
	Name       *string   `json:"name,omitempty"`
	Limited    *bool     `json:"limited,omitempty" doc:"false lets the key work in every project"`
	ProjectIDs *[]string `json:"project_ids,omitempty" doc:"Limits the key to these projects"`
	ExpiresAt  *int64    `json:"expires_at,omitempty" doc:"0 means never"`
	OwnNames   *bool     `json:"own_names,omitempty"`
}

// places returns the projects of a key after a change. A list that is empty by
// mistake must not open every project, so that has to be said in words.
func (in APIKeyChange) places(k APIKey) (limited bool, projects []string, err error) {
	given := k.ProjectIDs
	if in.ProjectIDs != nil {
		given = slices.Compact(slices.Sorted(slices.Values(*in.ProjectIDs)))
	}
	switch {
	case in.Limited != nil && !*in.Limited:
		if in.ProjectIDs != nil && len(given) > 0 {
			return false, nil, invalid("A key for every project cannot have a list of projects")
		}
		return false, []string{}, nil
	case len(given) > 0:
		return true, given, nil
	case !k.Limited && in.Limited != nil:
		return false, nil, invalid("Choose the projects of the key")
	case k.Limited && len(k.ProjectIDs) > 0:
		return false, nil, invalid("Choose at least one project, or send limited: false for every project")
	}
	return k.Limited, []string{}, nil
}

// UpdateAPIKey changes a key without a new secret, within what CreateAPIKey
// allows. Its scopes stay, so nobody who holds the key can suddenly do more
// kinds of things with it.
func (s *Service) UpdateAPIKey(ctx context.Context, a Actor, id string, in APIKeyChange) (APIKey, error) {
	if err := a.Person(); err != nil {
		return APIKey{}, err
	}
	var k APIKey
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if in.OwnNames != nil {
			// Issues can go from one name to another, so everything around them comes first.
			var userID string
			if err := q.Get(ctx, &userID, `SELECT user_id FROM api_keys WHERE id = ?`, id); err != nil {
				return orNotFound(err)
			}
			if _, err := s.managedUser(ctx, q, a, userID); err != nil {
				return err
			}
			if _, err := lockAgent(ctx, q, userID); err != nil {
				return err
			}
		}
		if err := q.Lock(ctx, "api_keys", id); err != nil {
			return err
		}
		found, err := selectKeys(ctx, q, `id = ?`+notRevoked, id)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return errNotFound
		}
		k = found[0]
		if _, err := s.managedUser(ctx, q, a, k.UserID); err != nil {
			return err
		}
		var changed []string
		if in.Name != nil {
			name, err := line("Name", *in.Name, 1, 60)
			if err != nil {
				return err
			}
			if name != k.Name {
				k.Name, changed = name, append(changed, "name")
			}
		}
		if in.ExpiresAt != nil && (k.ExpiresAt == nil && *in.ExpiresAt != 0 || k.ExpiresAt != nil && *in.ExpiresAt != *k.ExpiresAt) {
			if *in.ExpiresAt != 0 && *in.ExpiresAt <= store.Now() {
				return invalid("The key would already be expired")
			}
			k.ExpiresAt, changed = in.ExpiresAt, append(changed, "expires_at")
			if *in.ExpiresAt == 0 {
				k.ExpiresAt = nil
			}
		}
		if in.OwnNames != nil && *in.OwnNames != k.OwnNames {
			if k.Kind == apiKeyKindBrowser && *in.OwnNames {
				return invalid("A browser connection cannot use separate program names")
			}
			k.OwnNames, changed = *in.OwnNames, append(changed, "own_names")
		}
		limited, projects, err := in.places(k)
		if err != nil {
			return err
		}
		if limited != k.Limited || !slices.Equal(projects, k.ProjectIDs) {
			for _, p := range projects {
				if slices.Contains(k.ProjectIDs, p) {
					continue
				}
				if _, err := s.project(ctx, q, a, p, canRead); err != nil {
					return err
				}
				if err := q.Insert(ctx, "api_key_projects", "api_key_id, project_id", id, p); err != nil {
					return err
				}
			}
			for _, p := range k.ProjectIDs {
				if slices.Contains(projects, p) {
					continue
				}
				if err := q.Exec(ctx, `DELETE FROM api_key_projects WHERE api_key_id = ? AND project_id = ?`, id, p); err != nil {
					return err
				}
			}
			k.Limited, k.ProjectIDs, changed = limited, projects, append(changed, "projects")
		}
		if len(changed) == 0 {
			return nil
		}
		if err := q.Exec(ctx, `UPDATE api_keys SET name = ?, limited = ?, own_names = ?, expires_at = ? WHERE id = ?`, k.Name, k.Limited, k.OwnNames, k.ExpiresAt, id); err != nil {
			return err
		}
		if slices.Contains(changed, "own_names") && !k.OwnNames {
			if err := s.endNames(ctx, q, a, k); err != nil {
				return err
			}
		}
		return s.audit(ctx, q, a, "api_key.updated", "api_key", id, map[string]any{"changed": changed, "limited": k.Limited})
	})
	return k, err
}

func (s *Service) RevokeAPIKey(ctx context.Context, a Actor, id string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var userID string
		if err := q.Get(ctx, &userID, `SELECT user_id FROM api_keys WHERE id = ? AND revoked_at IS NULL AND NOT hidden`, id); err != nil {
			return orNotFound(err)
		}
		if _, err := s.managedUser(ctx, q, a, userID); err != nil {
			return err
		}
		return s.revokeKey(ctx, q, a, id)
	})
}

func (s *Service) revokeKey(ctx context.Context, q *store.Q, a Actor, id string) error {
	if err := q.Exec(ctx, `UPDATE api_keys SET revoked_at = ? WHERE id = ?`, store.Now(), id); err != nil {
		return err
	}
	s.wakeEnded(q, id)
	return s.audit(ctx, q, a, "api_key.revoked", "api_key", id, nil)
}

// KeyActor resolves a bearer API key. RecordCall or UseKey note that it was used.
func (s *Service) KeyActor(ctx context.Context, token, via, ip string) (Actor, error) {
	if strings.HasPrefix(token, runnerTokenPrefix) || strings.HasPrefix(token, OAuthAccessPrefix) || strings.HasPrefix(token, OAuthRefreshPrefix) || strings.HasPrefix(token, WakeKeyPrefix) {
		return Actor{}, fail(401, "bad_key", "The API key is not valid")
	}
	return s.keyActorQ(ctx, s.DB.Q(), "k.key_hash = ? AND k.kind = 'key'", hashToken(token), via, ip)
}

// KeyActorByID resolves an API key that is already known, for work that began
// with a key and continues later, such as an upload. Revoked, expired and
// disabled keys fail like an unknown one.
func (s *Service) KeyActorByID(ctx context.Context, keyID, via, ip string) (Actor, error) {
	return s.keyActorQ(ctx, s.DB.Q(), "k.id = ?", keyID, via, ip)
}

func (s *Service) keyActorQ(ctx context.Context, q *store.Q, where, lookup, via, ip string) (Actor, error) {
	var row struct {
		User
		KeyID    string `db:"key_id"`
		Scopes   string `db:"scopes"`
		Limited  bool   `db:"limited"`
		OwnNames bool   `db:"own_names"`
	}
	err := q.Get(ctx, &row, `SELECT u.*, k.id AS key_id, k.scopes, k.limited, k.own_names FROM api_keys k JOIN users u ON u.id = k.user_id
		LEFT JOIN users o ON o.id = u.owner_id
		WHERE `+where+` AND k.revoked_at IS NULL AND (k.expires_at IS NULL OR k.expires_at > ?)
			AND u.disabled_at IS NULL AND o.disabled_at IS NULL`, lookup, s.clock().UnixMilli())
	if store.NotFound(err) {
		return Actor{}, fail(401, "bad_key", "The API key is not valid")
	}
	if err != nil {
		return Actor{}, err
	}
	a := Actor{UserID: row.ID, Name: row.Name, Kind: row.Kind, Via: via, IP: ip, KeyID: row.KeyID, Scopes: strings.Split(row.Scopes, ","), Limited: row.Limited, paused: row.PausedAt != nil}
	if err := q.Select(ctx, &a.Projects, `SELECT project_id FROM api_key_projects WHERE api_key_id = ?`, row.KeyID); err != nil {
		return Actor{}, err
	}
	if a.Kind == "agent" {
		a.AgentID, a.AgentName, a.ownNames, a.agentType, a.program = row.ID, row.Name, row.OwnNames, deref(row.AgentType), row.Program
		if a.signatures, err = signaturesOf(ctx, q, row.ID); err != nil {
			return Actor{}, err
		}
		var job struct {
			ID           string  `db:"id"`
			ProjectID    string  `db:"project_id"`
			IssueID      *string `db:"issue_id"`
			OutsideIssue bool    `db:"outside_issue"`
		}
		err = q.Get(ctx, &job, `SELECT id, project_id, issue_id, outside_issue FROM agent_jobs
			WHERE key_id = ? AND agent_id = ? AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL))
			ORDER BY id DESC LIMIT 1`, row.KeyID, row.ID)
		if err == nil {
			a.JobID, a.JobProjectID, a.JobIssueID = job.ID, job.ProjectID, deref(job.IssueID)
			a.JobOutside = job.OutsideIssue
			if !a.JobOutside && a.JobIssueID != "" {
				if a.JobOutside, err = issueFromOutsideSource(ctx, q, a.JobIssueID); err != nil {
					return Actor{}, err
				}
			}
		} else if !store.NotFound(err) {
			return Actor{}, err
		}
	}
	return a, nil
}
