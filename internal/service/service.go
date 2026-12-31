// Package service holds Kura's rules: who may do what, and what follows.
// The HTTP API and the MCP server both call it.
package service

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/files"
	"github.com/emresimseeek/kura/internal/live"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/webhook"
)

type Service struct {
	DB      *store.DB
	Cfg     config.Config
	Live    *live.Hub
	Files   *files.Store
	Log     *slog.Logger
	Started time.Time
	Version string
	// Archives keeps backups in a bucket. It is nil unless that is set up.
	Archives *files.Archives
	// HTTP calls providers of sign-ins and GitHub.
	HTTP *http.Client
	// Wake receives a value when there is new background work.
	Wake chan struct{}
	// WakeCalls receives one when calls of API keys wait to be written.
	WakeCalls chan struct{}
	// WakeGit receives one when a repository should be read soon.
	WakeGit chan struct{}
	// WakeRules receives one when runs of automations wait.
	WakeRules chan struct{}
	// WakeImports receives one when an import should run soon.
	WakeImports chan struct{}

	// clock tells the time where a day follows from it. Tests set it.
	clock func() time.Time
	// diskSpace reports free and total bytes of the local data volume. Tests set it.
	diskSpace func() (free, total uint64, ok bool, err error)
	// checkFreeSpace reports free bytes on the data volume before loading a backup dump. Tests set it.
	checkFreeSpace func() (uint64, error)
	// checkLoadLimit caps how long loading a backup dump may take. Tests set it.
	checkLoadLimit time.Duration
	// checkDumpLoad loads and validates a backup dump into a temporary SQLite file. Tests set it.
	checkDumpLoad func(ctx context.Context, dumpPath, dbPath string, engine store.Dialect, version string) (store.Contents, error)
	// checkOpenDump opens the temporary dump file during backup checks. Tests set it.
	checkOpenDump func(path string, flag int, perm os.FileMode) (dumpTempFile, error)
	// backupMu keeps NightlyBackup from running twice at once.
	backupMu sync.Mutex
	// beforeUnpushedDeliver runs inside notifyUnpushedAfterMerge before delivery. Tests set it.
	beforeUnpushedDeliver func(q *store.Q) error
	// pushing holds the work whose push is being passed on, one at a time for each.
	pushing sync.Map
	// beforeAuthProviderTx runs outside SaveAuthProvider/DeleteAuthProvider transactions. Tests set it.
	beforeAuthProviderTx func(op, name string)
	// afterAuthProviderLock runs inside SaveAuthProvider/DeleteAuthProvider transactions after locking and reading. Tests set it.
	afterAuthProviderLock func(q *store.Q, op, name string)
	aead                  cipher.AEAD
	hooks                 *http.Client
	// limits counts for 15 minutes, shortLinks for an hour, daily for a day, errorLimits and publicLimits for a minute.
	limits, shortLinks, daily, errorLimits, publicLimits *limiter
	// hashing and importing hold one value for each that runs.
	hashing, importing chan struct{}
	// visitorTurns holds a value for each text being prepared for visitors, visitorWait is how
	// long another one waits for that.
	visitorTurns chan struct{}
	visitorWait  time.Duration
	// hashMemory is what a new password hash needs, in KiB.
	hashMemory      uint32
	calls           callLog
	news            newsState
	waiting         waitingQuestions
	mailbox         mailboxHub
	wake            wakeHub
	wakeLost        wakeLostState
	git             gitClients
	oidc            oidcState
	googleKeys      googleKeySetState
	ssoWarn         ssoWarnState
	runners         runnerHub
	selfErr         selfErrors
	pollTimeout     time.Duration
	wakePollTimeout time.Duration
	importTurnTime  time.Duration
	// onImportStep runs at named stages inside runNextImport. Tests set it.
	onImportStep     func(step, id string)
	importRetrySleep func(ctx context.Context, d time.Duration) error
	jiraHTTP         *http.Client
	maxImportIssues  int64
	maxImportItems   int64
	importBatchSize  int
	importMu         sync.RWMutex
	importSources    map[string]ImportSource
	activeImports    map[string]context.CancelFunc
	stop             context.CancelFunc
	stopped          context.Context
	ready            atomic.Bool
}

func New(db *store.DB, cfg config.Config, log *slog.Logger, version string) (*Service, error) {
	block, err := aes.NewCipher(cfg.SecretKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	blobs := files.New(cfg.FilesDir())
	if cfg.S3.Enabled() {
		if blobs, err = files.NewS3(cfg.FilesDir(), files.S3(cfg.S3)); err != nil {
			return nil, err
		}
	}
	var archives *files.Archives
	if cfg.BackupS3.Enabled() {
		if archives, err = files.NewArchives(files.S3(cfg.BackupS3)); err != nil {
			return nil, fmt.Errorf("the bucket for backups: %w", err)
		}
	}
	stopped, stop := context.WithCancel(context.Background())
	s := &Service{
		DB: db, Cfg: cfg, Live: live.NewHub(), Files: blobs, Archives: archives, Log: log, Started: time.Now(), Version: version,
		HTTP: &http.Client{Timeout: 15 * time.Second},
		Wake: make(chan struct{}, 1), WakeCalls: make(chan struct{}, 1), WakeGit: make(chan struct{}, 1), WakeRules: make(chan struct{}, 1), WakeImports: make(chan struct{}, 1),
		clock: time.Now, diskSpace: blobs.Space,
		checkFreeSpace: func() (uint64, error) { free, _, err := files.FreeSpace(cfg.DataDir); return free, err },
		checkLoadLimit: defaultCheckLoadLimit,
		aead:           aead, hooks: webhook.NewClient(cfg.AllowPrivateWebhooks), limits: newLimiter(15 * time.Minute), shortLinks: newLimiter(time.Hour), daily: newLimiter(24 * time.Hour), errorLimits: newLimiter(time.Minute), publicLimits: newLimiter(time.Minute), hashing: make(chan struct{}, 2),
		visitorTurns: make(chan struct{}, visitorSlots()), visitorWait: visitorWait,
		importing: make(chan struct{}, 1), hashMemory: argonMemory, pollTimeout: runnerPollTimeout,
		selfErr: newSelfErrors(cfg),
		stop:    stop, stopped: stopped,
	}
	s.registerJiraSources()
	return s, nil
}

// Shutdown signals waiting polls to answer empty at once without taking work.
func (s *Service) Shutdown() {
	if s.stop != nil {
		s.stop()
	}
}

func (s *Service) isStopping() bool {
	return s.stopped != nil && s.stopped.Err() != nil
}

// StoppingDone is closed when the server begins to stop, for whatever would wait on.
func (s *Service) StoppingDone() <-chan struct{} {
	if s.stopped == nil {
		return nil
	}
	return s.stopped.Done()
}

// Readiness is returned by GET /ready.
type Readiness struct {
	Ready bool `json:"ready"`
}

// SetReady marks startup work (such as database migrations) complete.
func (s *Service) SetReady() { s.ready.Store(true) }

// Ready reports whether startup work finished and the server is not stopping.
func (s *Service) Ready() bool { return s.ready.Load() && !s.isStopping() }

// Readiness reports whether the server can take traffic, or fails with 503 not_ready.
func (s *Service) Readiness() (Readiness, error) {
	if !s.Ready() {
		return Readiness{}, fail(http.StatusServiceUnavailable, "not_ready", "The server is not ready")
	}
	return Readiness{Ready: true}, nil
}

// Error is a failure the caller can act on. Anything else is a server error.
type Error struct {
	Status  int
	Code    string
	Message string
	// Missing says what a standard_unmet or done_unmet lacks.
	Missing []StandardMissing
	// Conflict carries both texts when a brain undo finds a newer revision.
	Conflict *BrainUndoConflict
	cause    error
}

func (e *Error) Error() string { return e.Message }

// Unwrap lets store.NotFound match errNotFound without changing its pointer identity.
func (e *Error) Unwrap() error { return e.cause }

func fail(status int, code, message string) error {
	return &Error{Status: status, Code: code, Message: message}
}

func invalid(message string) error { return fail(http.StatusUnprocessableEntity, "invalid", message) }

var (
	// errNotFound matches store.NotFound and errors.Is(..., sql.ErrNoRows). Access
	// checks return it too, so callers that treat missing as safe to create or skip
	// must not pass an access-check error to store.NotFound.
	errNotFound  = &Error{Status: http.StatusNotFound, Code: "not_found", Message: "Not found, or you do not have access to it", cause: sql.ErrNoRows}
	errForbidden = fail(http.StatusForbidden, "forbidden", "You do not have permission to do this")
	errStale     = fail(http.StatusConflict, "stale", "Someone else changed this in the meantime")
	errSignIn    = fail(http.StatusUnauthorized, "unauthenticated", "Sign in to continue")
)

func orNotFound(err error) error {
	if store.NotFound(err) {
		return errNotFound
	}
	return err
}

func orConflict(err error, message string) error {
	if store.Conflict(err) {
		return fail(http.StatusConflict, "exists", message)
	}
	return err
}

// StatusOf is used by outer layers that need a status for any error.
func StatusOf(err error) (status int, code, message string) {
	var e *Error
	if errors.As(err, &e) {
		return e.Status, e.Code, e.Message
	}
	if store.Unreachable(err) {
		return http.StatusServiceUnavailable, "database_unavailable", "The database cannot be reached right now. Try again in a moment"
	}
	return http.StatusInternalServerError, "internal", "Something went wrong on the server"
}

// MissingOf returns what is missing according to a standard_unmet or done_unmet error.
func MissingOf(err error) []StandardMissing {
	var e *Error
	if errors.As(err, &e) {
		return e.Missing
	}
	return nil
}

// ConflictOf returns both texts from a stale brain undo error.
func ConflictOf(err error) *BrainUndoConflict {
	var e *Error
	if errors.As(err, &e) {
		return e.Conflict
	}
	return nil
}

// SetClock replaces the service clock (including rate limiters and Started)
// for deterministic simulations and returns a function that restores the previous clock.
func (s *Service) SetClock(fn func() time.Time) func() {
	if fn == nil {
		fn = time.Now
	}
	prevClock, prevStarted := s.clock, s.Started
	s.clock = fn
	s.Started = fn()
	for _, l := range []*limiter{s.limits, s.shortLinks, s.daily, s.errorLimits} {
		if l != nil {
			l.setClock(fn)
		}
	}
	return func() {
		s.clock = prevClock
		s.Started = prevStarted
		for _, l := range []*limiter{s.limits, s.shortLinks, s.daily, s.errorLimits} {
			if l != nil {
				l.setClock(prevClock)
			}
		}
	}
}

// SetPollTimeout configures how long PollRunner waits when no job is queued.
func (s *Service) SetPollTimeout(d time.Duration) {
	s.pollTimeout = d
}

var randHook atomic.Pointer[io.Reader]

// SetRandReader replaces the randomness source used for tokens, sealed values,
// and untrusted-data fence nonces for deterministic simulations and returns a
// function that restores the previous source. Do not use in parallel tests.
func SetRandReader(r io.Reader) func() {
	var p *io.Reader
	if r != nil {
		p = &r
	}
	prev := randHook.Swap(p)
	return func() { randHook.Store(prev) }
}

func randRead(b []byte) (int, error) {
	if r := randHook.Load(); r != nil {
		return io.ReadFull(*r, b)
	}
	return rand.Read(b)
}

func randomToken(prefix string) string {
	b := make([]byte, 32)
	randRead(b)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

// newAPIKey makes the token of an API key.
func newAPIKey() string { return freeOfOtherPrefixes(func() string { return randomToken("kura_") }) }

// freeOfOtherPrefixes takes the next token until one does not begin like a token of another
// kind. The random part can spell such a beginning, and the key would then never be accepted.
func freeOfOtherPrefixes(next func() string) string {
	for {
		token := next()
		if !slices.ContainsFunc([]string{
			runnerTokenPrefix, runnerCodePrefix, errorTokenPrefix, WakeKeyPrefix,
			OAuthAccessPrefix, OAuthRefreshPrefix, oauthCodePrefix, oauthClientPrefix,
		}, func(prefix string) bool { return strings.HasPrefix(token, prefix) }) {
			return token
		}
	}
}

// hashToken is a plain SHA-256: tokens are 256 random bits, so they cannot be guessed.
func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// seal encrypts a value kept in the database. purpose binds it to its use.
func (s *Service) seal(purpose, plain string) string {
	nonce := make([]byte, s.aead.NonceSize())
	randRead(nonce)
	return base64.StdEncoding.EncodeToString(s.aead.Seal(nonce, nonce, []byte(plain), []byte(purpose)))
}

func (s *Service) unseal(purpose, sealed string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < s.aead.NonceSize() {
		return "", errors.New("damaged secret")
	}
	n := s.aead.NonceSize()
	plain, err := s.aead.Open(nil, raw[:n], raw[n:], []byte(purpose))
	if err != nil {
		return "", errors.New("a stored secret cannot be read; was KURA_SECRET_KEY changed?")
	}
	return string(plain), nil
}

// text trims a value and checks its length in characters.
func text(field, value string, minLen, maxLen int) (string, error) {
	value = strings.TrimSpace(value)
	if n := utf8.RuneCountInString(value); n < minLen {
		return "", invalid(field + " is required")
	} else if n > maxLen {
		return "", invalid(field + " is too long")
	}
	return value, nil
}

// line is text for a name, which stays on one line and in its own direction
// wherever it is shown: in mails, lists and names of downloads.
func line(field, value string, minLen, maxLen int) (string, error) {
	return text(field, strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r), r == '\u2028', r == '\u2029':
			return ' '
		case r >= '\u202a' && r <= '\u202e', r >= '\u2066' && r <= '\u2069':
			return -1
		}
		return r
	}, value), minLen, maxLen)
}

// QuoteName puts a user-chosen name in double quotes with quotation marks, line
// breaks, control characters and bidi overrides removed.
func QuoteName(name string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune("\"\u201c\u201d\u201e\u201f\u00ab\u00bb\u2033\uff02", r):
			return -1
		case unicode.IsControl(r), r == '\u2028', r == '\u2029':
			return ' '
		case r >= '\u202a' && r <= '\u202e', r >= '\u2066' && r <= '\u2069':
			return -1
		}
		return r
	}, name)
	return `"` + strings.Join(strings.Fields(clean), " ") + `"`
}

const maxBody = 500_000

func body(value string) (string, error) {
	if len(value) > maxBody {
		return "", invalid("The text is too long")
	}
	return strings.ReplaceAll(value, "\r\n", "\n"), nil
}

// colors are the names a label, status or other colored thing can have.
var colors = []string{"gray", "red", "orange", "amber", "green", "teal", "blue", "indigo", "purple", "pink"}

func color(value string) (string, error) {
	if value == "" {
		return "gray", nil
	}
	if !slices.Contains(colors, value) {
		return "", invalid("Unknown color")
	}
	return value, nil
}

var iconRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// iconName checks the name of a Lucide icon. An empty one is the default icon.
func iconName(value string) (string, error) {
	if value != "" && (len(value) > 40 || !iconRe.MatchString(value)) {
		return "", invalid("The icon must be a name like circle-check")
	}
	return value, nil
}

func date(field, value string) error {
	if _, err := time.Parse(time.DateOnly, value); err != nil {
		return invalid(field + " must be a date like 2026-01-31")
	}
	return nil
}

// optional turns "" into NULL.
func optional(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func toJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func fromJSON[T any](raw string) (v T) {
	_ = json.Unmarshal([]byte(raw), &v)
	return v
}

func orEmpty[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func oneOf(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}

// nextRank returns a rank after every row matching where.
func nextRank(ctx context.Context, q *store.Q, table, where string, args ...any) (string, error) {
	var last string
	if err := q.Get(ctx, &last, "SELECT COALESCE(MAX(rank), '') FROM "+table+" WHERE "+where, args...); err != nil {
		return "", err
	}
	return store.RankBetween(last, "")
}

// rankAfter returns a rank directly after the row afterID, or before all rows
// when afterID is empty. where selects the siblings.
func rankAfter(ctx context.Context, q *store.Q, table, movingID, afterID, where string, args ...any) (string, error) {
	prev := ""
	if afterID != "" {
		if err := q.Get(ctx, &prev, "SELECT rank FROM "+table+" WHERE id = ? AND "+where, append([]any{afterID}, args...)...); err != nil {
			return "", orNotFound(err)
		}
	}
	var next string
	if err := q.Get(ctx, &next, "SELECT COALESCE(MIN(rank), '') FROM "+table+" WHERE rank > ? AND id <> ? AND "+where,
		append([]any{prev, movingID}, args...)...); err != nil {
		return "", err
	}
	return store.RankBetween(prev, next)
}

// filter collects conditions for a WHERE clause.
type filter struct {
	parts []string
	args  []any
}

func (f *filter) add(sql string, args ...any) {
	f.parts = append(f.parts, "("+sql+")")
	f.args = append(f.args, args...)
}

// in adds column IN (values). No values match nothing.
func (f *filter) in(column string, values []string) {
	if len(values) == 0 {
		f.add("1 = 0")
		return
	}
	args := make([]any, len(values))
	for i, v := range values {
		args[i] = v
	}
	f.add(column+" IN ("+strings.TrimSuffix(strings.Repeat("?, ", len(values)), ", ")+")", args...)
}

func (f *filter) String() string { return strings.Join(f.parts, " AND ") }
