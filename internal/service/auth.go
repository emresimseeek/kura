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

	"golang.org/x/crypto/argon2"

	"github.com/emresimseeek/kura/internal/store"
)

type User struct {
	ID           string  `db:"id" json:"id"`
	Kind         string  `db:"kind" json:"kind"`
	OwnerID      *string `db:"owner_id" json:"owner_id"`
	Email        *string `db:"email" json:"email"`
	VerifiedAt   *int64  `db:"email_verified_at" json:"-"`
	Name         string  `db:"name" json:"name"`
	AvatarFileID *string `db:"avatar_file_id" json:"avatar_file_id"`
	Locale       string  `db:"locale" json:"locale"`
	TimeZone     string  `db:"time_zone" json:"time_zone"`
	IsAdmin      bool    `db:"is_admin" json:"is_admin"`
	DisabledAt   *int64  `db:"disabled_at" json:"disabled_at"`
	CreatedAt    int64   `db:"created_at" json:"created_at"`
	UpdatedAt    int64   `db:"updated_at" json:"updated_at"`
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
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, 1, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=1$%s$%s", argonMemory, argonTime,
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
	if err != nil || a.Name != "" || len(a.Address) > 254 {
		return "", invalid("Enter a valid email address")
	}
	return strings.ToLower(a.Address), nil
}

// First run and sign-in

func (s *Service) NeedsSetup(ctx context.Context) (bool, error) {
	var n int
	err := s.DB.Q().Get(ctx, &n, `SELECT COUNT(*) FROM users WHERE kind = 'human'`)
	return n == 0, err
}

type SetupInput struct{ Name, Email, Password, Workspace, Locale string }

// Setup creates the first account, which administers the installation.
func (s *Service) Setup(ctx context.Context, in SetupInput, ip, agent string) (User, string, error) {
	var u User
	var token string
	if err := validPassword(in.Password); err != nil {
		return u, "", err
	}
	hash := s.hashPassword(in.Password)
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if q.Dialect == store.Postgres {
			if err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(727373)`); err != nil {
				return err
			}
		}
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM users WHERE kind = 'human'`); err != nil {
			return err
		}
		if n > 0 {
			return fail(409, "already_set_up", "Kura is already set up")
		}
		var err error
		if u, err = createUser(ctx, q, in.Name, in.Email, hash, in.Locale, true); err != nil {
			return err
		}
		if _, err = createWorkspace(ctx, q, u.ID, in.Workspace); err != nil {
			return err
		}
		token, err = createSession(ctx, q, u.ID, ip, agent)
		return err
	})
	return u, token, err
}

func createUser(ctx context.Context, q *store.Q, name, email, passwordHash, locale string, admin bool) (User, error) {
	now := store.Now()
	u := User{ID: store.NewID(), Kind: "human", Locale: "en", TimeZone: "UTC", IsAdmin: admin, CreatedAt: now, UpdatedAt: now}
	var err error
	if u.Name, err = text("Name", name, 1, 80); err != nil {
		return u, err
	}
	if email, err = normalEmail(email); err != nil {
		return u, err
	}
	u.Email = &email
	if locale == "tr" {
		u.Locale = "tr"
	}
	err = q.Insert(ctx, "users", "id, kind, email, name, locale, is_admin, created_at, updated_at", u.ID, u.Kind, u.Email, u.Name, u.Locale, u.IsAdmin, now, now)
	if err != nil {
		return u, orConflict(err, "An account with this email already exists")
	}
	if passwordHash != "" {
		err = q.Insert(ctx, "passwords", "user_id, hash, updated_at", u.ID, passwordHash, now)
	}
	return u, err
}

func createSession(ctx context.Context, q *store.Q, userID, ip, agent string) (string, error) {
	token, now := randomToken(""), store.Now()
	if len(agent) > 300 {
		agent = strings.ToValidUTF8(agent[:300], "")
	}
	return token, q.Insert(ctx, "sessions", "id, user_id, token_hash, ip, user_agent, last_seen_at, expires_at, created_at",
		store.NewID(), userID, hashToken(token), ip, agent, now, now+SessionLifetime.Milliseconds(), now)
}

type LoginInput struct{ Email, Password, Code string }

func (s *Service) Login(ctx context.Context, in LoginInput, ip, agent string) (User, string, error) {
	email := strings.ToLower(strings.TrimSpace(in.Email))
	byAccount, byIP := "login:"+email, "login-ip:"+ip
	if err := s.limits.check(byAccount, 10); err != nil {
		return User{}, "", err
	}
	if err := s.limits.check(byIP, 50); err != nil {
		return User{}, "", err
	}
	bad := fail(401, "bad_credentials", "The email or password is not right")
	var row struct {
		User
		Hash string `db:"hash"`
	}
	err := s.DB.Q().Get(ctx, &row, `SELECT u.*, p.hash FROM users u JOIN passwords p ON p.user_id = u.id WHERE u.email = ? AND u.kind = 'human'`, email)
	if err != nil && !store.NotFound(err) {
		return User{}, "", err
	}
	if err != nil {
		s.hashPassword(in.Password) // Take as long as for a real account.
	}
	if err != nil || !s.checkPassword(row.Hash, in.Password) || row.DisabledAt != nil {
		s.limits.hit(byAccount)
		s.limits.hit(byIP)
		return User{}, "", bad
	}
	token, err := s.finishLogin(ctx, row.User, in.Code, ip, agent, byAccount)
	return row.User, token, err
}

// finishLogin asks for a second factor when the account has one, then opens a session.
func (s *Service) finishLogin(ctx context.Context, u User, code, ip, agent, limitKey string) (string, error) {
	var token string
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		on, err := twoFactorOn(ctx, q, u.ID)
		if err != nil {
			return err
		}
		if on {
			if code == "" {
				return fail(401, "two_factor_required", "Enter the code from your authenticator app")
			}
			if err := s.useCode(ctx, q, u.ID, code); err != nil {
				s.limits.hit(limitKey)
				return err
			}
		}
		token, err = createSession(ctx, q, u.ID, ip, agent)
		return err
	})
	if err == nil {
		s.limits.clear(limitKey)
	}
	return token, err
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

func (s *Service) Logout(ctx context.Context, token string) error {
	return s.DB.Q().Exec(ctx, `DELETE FROM sessions WHERE token_hash = ?`, hashToken(token))
}

func (s *Service) Sessions(ctx context.Context, a Actor) ([]Session, error) {
	if err := a.Person(); err != nil {
		return nil, err
	}
	var out []Session
	err := s.DB.Q().Select(ctx, &out, `SELECT * FROM sessions WHERE user_id = ? AND expires_at > ? ORDER BY last_seen_at DESC`, a.UserID, store.Now())
	for i := range out {
		out[i].Current = out[i].ID == a.SessionID
	}
	return orEmpty(out), err
}

// RevokeSession ends one session, or every other session when id is empty.
func (s *Service) RevokeSession(ctx context.Context, a Actor, id string) error {
	if err := a.Person(); err != nil {
		return err
	}
	defer s.Live.Disconnect(a.UserID)
	if id == "" {
		return s.DB.Q().Exec(ctx, `DELETE FROM sessions WHERE user_id = ? AND id <> ?`, a.UserID, a.SessionID)
	}
	return s.DB.Q().Exec(ctx, `DELETE FROM sessions WHERE user_id = ? AND id = ?`, a.UserID, id)
}

// Account

type Account struct {
	User
	HasPassword bool     `json:"has_password"`
	TwoFactor   bool     `json:"two_factor"`
	Providers   []string `json:"providers"`
}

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
	err = q.Select(ctx, &out.Providers, `SELECT provider FROM identities WHERE user_id = ? ORDER BY provider`, a.UserID)
	return out, err
}

type ProfileInput struct{ Name, Email, Locale, AvatarFileID, Password *string }

func (s *Service) UpdateMe(ctx context.Context, a Actor, in ProfileInput) (Account, error) {
	if err := a.Person(); err != nil {
		return Account{}, err
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var u User
		if err := q.Get(ctx, &u, `SELECT * FROM users WHERE id = ?`, a.UserID); err != nil {
			return err
		}
		var err error
		if in.Name != nil {
			if u.Name, err = text("Name", *in.Name, 1, 80); err != nil {
				return err
			}
		}
		if in.Email != nil && !strings.EqualFold(*in.Email, deref(u.Email)) {
			if err := s.confirmPassword(ctx, q, a, deref(in.Password)); err != nil {
				return err
			}
			email, err := normalEmail(*in.Email)
			if err != nil {
				return err
			}
			u.Email = &email
		}
		if in.Locale != nil {
			if !oneOf(*in.Locale, "en", "tr") {
				return invalid("Unknown language")
			}
			u.Locale = *in.Locale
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
		return orConflict(q.Exec(ctx, `UPDATE users SET name = ?, email = ?, locale = ?, avatar_file_id = ?, updated_at = ? WHERE id = ?`,
			u.Name, u.Email, u.Locale, u.AvatarFileID, store.Now(), u.ID), "An account with this email already exists")
	})
	if err != nil {
		return Account{}, err
	}
	return s.Me(ctx, a)
}

// confirmPassword protects sensitive account changes. Accounts that sign in
// only through a provider have no password to confirm.
func (s *Service) confirmPassword(ctx context.Context, q *store.Q, a Actor, password string) error {
	key := "confirm:" + a.UserID
	if err := s.limits.check(key, 10); err != nil {
		return err
	}
	var hash string
	err := q.Get(ctx, &hash, `SELECT hash FROM passwords WHERE user_id = ?`, a.UserID)
	if store.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !s.checkPassword(hash, password) {
		s.limits.hit(key)
		return fail(403, "bad_password", "The current password is not right")
	}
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
	if err := s.confirmPassword(ctx, s.DB.Q(), a, current); err != nil {
		return err
	}
	hash := s.hashPassword(next)
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := setPassword(ctx, q, a.UserID, hash); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "password.changed", "user", a.UserID, nil); err != nil {
			return err
		}
		return q.Exec(ctx, `DELETE FROM sessions WHERE user_id = ? AND id <> ?`, a.UserID, a.SessionID)
	})
}

// RequestPasswordReset sends a link when the account exists. The caller is
// never told whether it does.
func (s *Service) RequestPasswordReset(ctx context.Context, email, ip string) error {
	if s.Cfg.SMTPURL == "" {
		return fail(409, "no_email", "This server does not send email. Ask an administrator to reset your password")
	}
	key := "reset-ip:" + ip
	if err := s.limits.check(key, 10); err != nil {
		return err
	}
	s.limits.hit(key)
	var u User
	err := s.DB.Q().Get(ctx, &u, `SELECT * FROM users WHERE email = ? AND kind = 'human' AND disabled_at IS NULL`, strings.ToLower(strings.TrimSpace(email)))
	if store.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	token := randomToken("")
	if err := s.DB.Q().Insert(ctx, "password_resets", "token_hash, user_id, expires_at", hashToken(token), u.ID, store.Now()+time.Hour.Milliseconds()); err != nil {
		return err
	}
	return s.enqueue(ctx, s.DB.Q(), "mail", Mail{To: deref(u.Email), Subject: "Reset your Kura password",
		Text: "Open this link within one hour to choose a new password:\n\n" + s.Cfg.BaseURL + "/reset-password?token=" + url.QueryEscape(token) + "\n\nIf you did not ask for this, ignore this message."})
}

func (s *Service) ResetPassword(ctx context.Context, token, next string) error {
	if err := validPassword(next); err != nil {
		return err
	}
	hash := s.hashPassword(next)
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var userID string
		err := q.Get(ctx, &userID, `SELECT user_id FROM password_resets WHERE token_hash = ? AND expires_at > ?`, hashToken(token), store.Now())
		if store.NotFound(err) {
			return fail(410, "expired", "This link has expired. Ask for a new one")
		}
		if err != nil {
			return err
		}
		return s.replacePassword(ctx, q, userID, hash)
	})
}

func (s *Service) replacePassword(ctx context.Context, q *store.Q, userID, hash string) error {
	if err := setPassword(ctx, q, userID, hash); err != nil {
		return err
	}
	if err := q.Exec(ctx, `DELETE FROM password_resets WHERE user_id = ?`, userID); err != nil {
		return err
	}
	q.AfterCommit(func() { s.Live.Disconnect(userID) })
	return q.Exec(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
}

// SetPasswordByEmail is for the command line on the server.
func (s *Service) SetPasswordByEmail(ctx context.Context, email, next string) error {
	if err := validPassword(next); err != nil {
		return err
	}
	hash := s.hashPassword(next)
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var id string
		if err := q.Get(ctx, &id, `SELECT id FROM users WHERE email = ?`, strings.ToLower(email)); err != nil {
			return orNotFound(err)
		}
		return s.replacePassword(ctx, q, id, hash)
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
		u, err = createUser(ctx, q, name, email, hash, "", admin)
		return err
	})
	return u, err
}

func (s *Service) DisableTwoFactorByEmail(ctx context.Context, email string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var id string
		if err := q.Get(ctx, &id, `SELECT id FROM users WHERE email = ?`, strings.ToLower(email)); err != nil {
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

type TwoFactorSetup struct {
	Secret string `json:"secret"`
	URI    string `json:"uri"`
}

func (s *Service) StartTwoFactor(ctx context.Context, a Actor, password string) (TwoFactorSetup, error) {
	var out TwoFactorSetup
	if err := a.Person(); err != nil {
		return out, err
	}
	raw := make([]byte, 20)
	rand.Read(raw)
	out.Secret = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := s.confirmPassword(ctx, q, a, password); err != nil {
			return err
		}
		if on, err := twoFactorOn(ctx, q, a.UserID); err != nil {
			return err
		} else if on {
			return fail(409, "already_on", "Two-factor sign-in is already on")
		}
		var email string
		if err := q.Get(ctx, &email, `SELECT email FROM users WHERE id = ?`, a.UserID); err != nil {
			return err
		}
		out.URI = "otpauth://totp/" + url.PathEscape("Kura:"+email) + "?secret=" + out.Secret + "&issuer=Kura"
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
	var codes []string
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := s.useCode(ctx, q, a.UserID, code); err != nil {
			return err
		}
		n, err := q.ExecN(ctx, `UPDATE two_factor SET confirmed_at = ? WHERE user_id = ? AND confirmed_at IS NULL`, store.Now(), a.UserID)
		if err != nil {
			return err
		}
		if n == 0 {
			return fail(409, "already_on", "Two-factor sign-in is already on")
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
	return codes, nil
}

func (s *Service) DisableTwoFactor(ctx context.Context, a Actor, password string) error {
	if err := a.Person(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := s.confirmPassword(ctx, q, a, password); err != nil {
			return err
		}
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
	code = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(code), " ", ""))
	if len(code) == 17 {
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
		return orNotFound(err)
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

type APIKey struct {
	ID         string   `db:"id" json:"id"`
	UserID     string   `db:"user_id" json:"user_id"`
	Name       string   `db:"name" json:"name"`
	Prefix     string   `db:"prefix" json:"prefix"`
	KeyHash    string   `db:"key_hash" json:"-"`
	ScopesRaw  string   `db:"scopes" json:"-"`
	Limited    bool     `db:"limited" json:"-"`
	Scopes     []string `db:"-" json:"scopes"`
	ProjectIDs []string `db:"-" json:"project_ids"`
	LastUsedAt *int64   `db:"last_used_at" json:"last_used_at"`
	ExpiresAt  *int64   `db:"expires_at" json:"expires_at"`
	RevokedAt  *int64   `db:"revoked_at" json:"-"`
	CreatedAt  int64    `db:"created_at" json:"created_at"`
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

func (s *Service) APIKeys(ctx context.Context, a Actor, userID string) ([]APIKey, error) {
	q := s.DB.Q()
	userID, err := s.managedUser(ctx, q, a, userID)
	if err != nil {
		return nil, err
	}
	var keys []APIKey
	if err := q.Select(ctx, &keys, `SELECT * FROM api_keys WHERE user_id = ? AND revoked_at IS NULL ORDER BY id DESC`, userID); err != nil {
		return nil, err
	}
	for i := range keys {
		keys[i].Scopes, keys[i].ProjectIDs = strings.Split(keys[i].ScopesRaw, ","), []string{}
		if err := q.Select(ctx, &keys[i].ProjectIDs, `SELECT project_id FROM api_key_projects WHERE api_key_id = ?`, keys[i].ID); err != nil {
			return nil, err
		}
	}
	return orEmpty(keys), nil
}

type APIKeyInput struct {
	UserID, Name string
	Scopes       []string
	ProjectIDs   []string
	ExpiresAt    *int64
}

// CreateAPIKey returns the key text once. Only its hash is stored.
func (s *Service) CreateAPIKey(ctx context.Context, a Actor, in APIKeyInput) (APIKey, string, error) {
	k := APIKey{ID: store.NewID(), ExpiresAt: in.ExpiresAt, CreatedAt: store.Now(), ProjectIDs: orEmpty(in.ProjectIDs), Limited: len(in.ProjectIDs) > 0}
	var err error
	if k.Name, err = text("Name", in.Name, 1, 60); err != nil {
		return k, "", err
	}
	if len(in.Scopes) == 0 {
		in.Scopes = []string{ScopeRead, ScopeWrite}
	}
	for _, sc := range in.Scopes {
		if !oneOf(sc, ScopeRead, ScopeWrite, ScopeDelete) {
			return k, "", invalid("Unknown scope " + sc)
		}
	}
	if !slices.Contains(in.Scopes, ScopeRead) {
		return k, "", invalid("A key needs at least the read scope")
	}
	k.Scopes = in.Scopes
	token := randomToken("kura_")
	k.Prefix = token[:10]
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if k.UserID, err = s.managedUser(ctx, q, a, in.UserID); err != nil {
			return err
		}
		if err := q.Insert(ctx, "api_keys", "id, user_id, name, prefix, key_hash, scopes, limited, expires_at, created_at",
			k.ID, k.UserID, k.Name, k.Prefix, hashToken(token), strings.Join(k.Scopes, ","), k.Limited, k.ExpiresAt, k.CreatedAt); err != nil {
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

func (s *Service) RevokeAPIKey(ctx context.Context, a Actor, id string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var userID string
		if err := q.Get(ctx, &userID, `SELECT user_id FROM api_keys WHERE id = ? AND revoked_at IS NULL`, id); err != nil {
			return orNotFound(err)
		}
		if _, err := s.managedUser(ctx, q, a, userID); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE api_keys SET revoked_at = ? WHERE id = ?`, store.Now(), id); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "api_key.revoked", "api_key", id, nil)
	})
}

// KeyActor resolves a bearer API key.
func (s *Service) KeyActor(ctx context.Context, token, via, ip string) (Actor, error) {
	var row struct {
		User
		KeyID   string `db:"key_id"`
		Scopes  string `db:"scopes"`
		Limited bool   `db:"limited"`
		UsedAt  int64  `db:"used_at"`
	}
	now := store.Now()
	q := s.DB.Q()
	err := q.Get(ctx, &row, `SELECT u.*, k.id AS key_id, k.scopes, k.limited, COALESCE(k.last_used_at, 0) AS used_at FROM api_keys k JOIN users u ON u.id = k.user_id
		LEFT JOIN users o ON o.id = u.owner_id
		WHERE k.key_hash = ? AND k.revoked_at IS NULL AND (k.expires_at IS NULL OR k.expires_at > ?)
			AND u.disabled_at IS NULL AND o.disabled_at IS NULL`, hashToken(token), now)
	if store.NotFound(err) {
		return Actor{}, fail(401, "bad_key", "The API key is not valid")
	}
	if err != nil {
		return Actor{}, err
	}
	a := Actor{UserID: row.ID, Name: row.Name, Kind: row.Kind, Via: via, IP: ip, KeyID: row.KeyID, Scopes: strings.Split(row.Scopes, ","), Limited: row.Limited}
	if err := q.Select(ctx, &a.Projects, `SELECT project_id FROM api_key_projects WHERE api_key_id = ?`, row.KeyID); err != nil {
		return Actor{}, err
	}
	if now-row.UsedAt > 60_000 {
		err = q.Exec(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ?`, now, row.KeyID)
	}
	return a, err
}
