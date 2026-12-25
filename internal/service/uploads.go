package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/files"
)

const (
	// uploadLifetime is how long a link from prepare_upload works.
	uploadLifetime = 10 * time.Minute
	// maxOpenUploads is how many links one key can have waiting at once.
	maxOpenUploads = 20
	// maxWrongUploads is how many unknown, used or expired links an address may try in 15 minutes.
	maxWrongUploads = 30
	// downloadLifetime is how long a link from get_file works.
	downloadLifetime = 10 * time.Minute
	// maxOpenDownloads is how many download links one key can have waiting at once.
	maxOpenDownloads = 20
	// maxWrongDownloads is how many unknown, used or expired download links an address may try in 15 minutes.
	maxWrongDownloads = 30
)

var (
	errUploadGone   = fail(http.StatusGone, "expired", "This upload link is not valid any more")
	errDownloadGone = fail(http.StatusGone, "expired", "This download link is not valid any more")
	errUploadSize   = errors.New("upload size does not match")
	errUploadBroken = errors.New("upload did not arrive completely")
)

// UploadTicket is what prepare_upload answers. The token is in UploadURL and is
// never stored, only its hash is.
type UploadTicket struct {
	UploadURL string `json:"upload_url"`
	ExpiresAt int64  `json:"expires_at"`
	Method    string `json:"method"`
	Next      string `json:"next"`
}

func uploadNext(url string) string {
	return "Send the bytes with: curl -sS --fail-with-body --data-binary \"@FILE\" '" + url +
		"' (curl.exe in PowerShell). Then put markdown from the answer where the picture or file should show: in a description, comment or page."
}

type ticketEntry[T any] struct {
	keyID     string
	expiresAt time.Time
	busy      bool
	data      T
}

type ticketStore[T any] struct {
	mu      sync.Mutex
	tickets map[string]*ticketEntry[T]
}

// sweep deletes expired tickets. The caller holds the lock.
func (u *ticketStore[T]) sweep(now time.Time) {
	for hash, t := range u.tickets {
		if !now.Before(t.expiresAt) {
			delete(u.tickets, hash)
		}
	}
}

// put stores a random-token ticket by hash, enforcing maxOpen per key.
func (u *ticketStore[T]) put(keyID string, data T, now time.Time, lifetime time.Duration, maxOpen int, tooMany string) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	hash := hashToken(token)
	expires := now.Add(lifetime)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.tickets == nil {
		u.tickets = map[string]*ticketEntry[T]{}
	}
	u.sweep(now)
	open := 0
	for _, t := range u.tickets {
		if t.keyID == keyID {
			open++
		}
	}
	if open >= maxOpen {
		return "", time.Time{}, fail(http.StatusTooManyRequests, "rate_limited", tooMany)
	}
	u.tickets[hash] = &ticketEntry[T]{keyID: keyID, expiresAt: expires, data: data}
	return token, expires, nil
}

// lookup finds a valid ticket. With take, it marks it busy so only one use can
// proceed. Unknown, used and expired tickets all fail with gone.
func (u *ticketStore[T]) lookup(token string, now time.Time, gone error, take bool) (string, T, error) {
	var zero T
	hash := hashToken(token)
	u.mu.Lock()
	defer u.mu.Unlock()
	found := u.tickets[hash]
	if found == nil || !now.Before(found.expiresAt) || found.busy {
		if found != nil && !now.Before(found.expiresAt) {
			delete(u.tickets, hash)
		}
		return "", zero, gone
	}
	if take {
		found.busy = true
	}
	return hash, found.data, nil
}

// release makes a claimed ticket usable again after a failed transfer.
func (u *ticketStore[T]) release(hash string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if found := u.tickets[hash]; found != nil {
		found.busy = false
	}
}

// finish uses a ticket up for good.
func (u *ticketStore[T]) finish(hash string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.tickets, hash)
}

type uploadTicket struct {
	actor       Actor
	issueID     string
	pageID      string
	workspaceID string
	name        string
	size        int64
}

// PrepareUpload checks the target and the size and gives a one-use link. The
// upload itself stores the file through AddFile or AddWorkspaceFile.
func (s *Service) PrepareUpload(ctx context.Context, a Actor, issueID, pageID, workspaceID, name string, size int64) (UploadTicket, error) {
	if a.KeyID == "" || a.UserID == "" || !a.allows(ScopeWrite) {
		return UploadTicket{}, errForbidden
	}
	if issueID != "" && pageID != "" {
		return UploadTicket{}, invalid("Give either task_id or page_id, not both")
	}
	q := s.DB.Q()
	switch {
	case issueID != "" || pageID != "":
		if _, err := s.target(ctx, q, a, issueID, pageID, canWrite); err != nil {
			return UploadTicket{}, err
		}
	default:
		if workspaceID == "" {
			return UploadTicket{}, invalid("Give task_id, page_id or workspace")
		}
		if err := s.writesSomewhere(ctx, q, a, workspaceID); err != nil {
			return UploadTicket{}, err
		}
	}
	clean, err := fileName(name)
	if err != nil {
		return UploadTicket{}, err
	}
	if size <= 0 {
		return UploadTicket{}, invalid("size must be more than 0")
	}
	if size > s.Cfg.MaxUploadBytes {
		return UploadTicket{}, fail(http.StatusRequestEntityTooLarge, "too_large", "The file is too large")
	}
	check, err := s.checkDiskSpace()
	if err == nil && check != nil {
		err = check(size)
	}
	if err != nil {
		return UploadTicket{}, err
	}
	token, expires, err := s.uploads.put(a.KeyID, uploadTicket{
		actor: a, issueID: issueID, pageID: pageID, workspaceID: workspaceID, name: clean, size: size,
	}, s.clock(), uploadLifetime, maxOpenUploads, "Too many upload links are open for this key. Wait for one to expire or use it")
	if err != nil {
		return UploadTicket{}, err
	}
	url := strings.TrimSuffix(s.Cfg.BaseURL, "/") + "/api/v1/uploads/" + token
	return UploadTicket{UploadURL: url, ExpiresAt: expires.UnixMilli(), Method: "POST", Next: uploadNext(url)}, nil
}

// DownloadTicket is what get_file answers for files it cannot show inline. The
// token is in DownloadURL and is never stored, only its hash is.
type DownloadTicket struct {
	DownloadURL string `json:"download_url"`
	ExpiresAt   int64  `json:"expires_at"`
	Method      string `json:"method"`
	Next        string `json:"next"`
}

func downloadNext(url string) string {
	return "Save it once with: curl -sS --fail-with-body -o 'FILE' '" + url + "' (curl.exe in PowerShell); FILE is a new path you choose. Works once within 10 minutes without your key; HEAD checks without using it."
}

type downloadTicket struct {
	actor       Actor
	fileID      string
	workspaceID string
	projectID   string
	issueID     string
	pageID      string
	templateID  string
	standardID  string
}

// PrepareDownload checks read access to fileID and returns a one-use link.
func (s *Service) PrepareDownload(ctx context.Context, a Actor, fileID string) (DownloadTicket, error) {
	if a.KeyID == "" || a.UserID == "" || !a.allows(ScopeRead) {
		return DownloadTicket{}, errForbidden
	}
	q := s.DB.Q()
	f, c, err := s.file(ctx, q, a, fileID, canRead)
	if err != nil {
		return DownloadTicket{}, err
	}
	if f.WorkspaceID != nil && f.IssueID == nil && f.PageID == nil && f.TemplateID == nil && f.StandardID == nil {
		if _, err := s.workspaceRole(ctx, q, a, *f.WorkspaceID, canRead); err != nil {
			return DownloadTicket{}, err
		}
	}
	token, expires, err := s.downloads.put(a.KeyID, downloadTicket{
		actor: a, fileID: f.ID, workspaceID: deref(f.WorkspaceID), projectID: c.ProjectID,
		issueID: deref(f.IssueID), pageID: deref(f.PageID), templateID: deref(f.TemplateID), standardID: deref(f.StandardID),
	}, s.clock(), downloadLifetime, maxOpenDownloads, "Too many download links are open for this key. Wait for one to expire or use it")
	if err != nil {
		return DownloadTicket{}, err
	}
	url := strings.TrimSuffix(s.Cfg.BaseURL, "/") + "/api/v1/downloads/" + token
	return DownloadTicket{DownloadURL: url, ExpiresAt: expires.UnixMilli(), Method: "GET", Next: downloadNext(url)}, nil
}

// ticketActor reloads the key of the caller. Revoked keys, stopped agents and
// rights that changed since the link was issued are noticed here, and the file
// methods check the target again.
func (s *Service) ticketActor(ctx context.Context, saved Actor, ip string) (Actor, error) {
	a, err := s.KeyActorByID(ctx, saved.KeyID, "mcp", ip)
	if err != nil {
		return Actor{}, err
	}
	a.WorkspaceID, a.Program = saved.WorkspaceID, saved.Program
	if saved.AgentID != "" && saved.UserID != saved.AgentID && a.ownNames {
		if i := slices.IndexFunc(a.signatures, func(x signature) bool { return x.UserID == saved.UserID && x.Name == saved.Name }); i >= 0 {
			a.UserID, a.Name = a.signatures[i].UserID, a.signatures[i].Name
		}
	}
	return a, nil
}

func wrongUploads(ip string) limit   { return limit{"upload:" + addressKey(ip), maxWrongUploads} }
func wrongDownloads(ip string) limit { return limit{"download:" + addressKey(ip), maxWrongDownloads} }

// DownloadFile opens a file for a link from get_file. consume is false for
// HEAD so it checks without using the link up. Unknown, used, expired and moved
// links fail the same way.
func (s *Service) DownloadFile(ctx context.Context, token, ip string, consume bool) (File, files.Content, error) {
	if token == "" {
		return File{}, nil, errDownloadGone
	}
	hash, ticket, err := s.downloads.lookup(token, s.clock(), errDownloadGone, consume)
	if err != nil {
		if _, limitErr := s.limits.take(wrongDownloads(ip)); limitErr != nil {
			return File{}, nil, limitErr
		}
		return File{}, nil, err
	}
	failUse := func(err error) {
		if !consume {
			return
		}
		if status, _, _ := StatusOf(err); status >= http.StatusInternalServerError {
			s.downloads.release(hash)
		} else {
			s.downloads.finish(hash)
		}
	}
	actor, err := s.ticketActor(ctx, ticket.actor, ip)
	if err != nil {
		failUse(err)
		return File{}, nil, err
	}
	q := s.DB.Q()
	f, c, err := s.file(ctx, q, actor, ticket.fileID, canRead)
	if err != nil {
		failUse(err)
		return File{}, nil, err
	}
	if f.WorkspaceID != nil && f.IssueID == nil && f.PageID == nil && f.TemplateID == nil && f.StandardID == nil {
		if _, err := s.workspaceRole(ctx, q, actor, *f.WorkspaceID, canRead); err != nil {
			failUse(err)
			return File{}, nil, err
		}
	}
	if deref(f.WorkspaceID) != ticket.workspaceID || c.ProjectID != ticket.projectID ||
		deref(f.IssueID) != ticket.issueID || deref(f.PageID) != ticket.pageID ||
		deref(f.TemplateID) != ticket.templateID || deref(f.StandardID) != ticket.standardID {
		failUse(errDownloadGone)
		return File{}, nil, errDownloadGone
	}
	content, err := s.openStoredFile(ctx, f)
	if err != nil {
		failUse(err)
		return File{}, nil, err
	}
	if consume {
		s.downloads.finish(hash)
	}
	noteActor(ctx, actor)
	return f, content, nil
}

// UploadFile stores a file that prepare_upload announced. token is the right
// to do so. Unknown, used and expired tokens get the same answer.
func (s *Service) UploadFile(ctx context.Context, token, ip string, contentLength int64, r io.Reader) (File, error) {
	if token == "" {
		return File{}, errUploadGone
	}
	hash, ticket, err := s.uploads.lookup(token, s.clock(), errUploadGone, true)
	if err != nil {
		if _, limitErr := s.limits.take(wrongUploads(ip)); limitErr != nil {
			return File{}, limitErr
		}
		return File{}, err
	}
	if contentLength >= 0 && contentLength != ticket.size {
		s.uploads.release(hash)
		return File{}, invalid("The body must be exactly the size that prepare_upload was told")
	}
	actor, err := s.ticketActor(ctx, ticket.actor, ip)
	if err != nil {
		s.uploads.release(hash)
		return File{}, err
	}
	check, err := s.checkDiskSpace()
	if err == nil && check != nil {
		err = check(ticket.size)
	}
	if err != nil {
		s.uploads.release(hash)
		return File{}, err
	}
	body := &exactReader{r: r, left: ticket.size}
	var f File
	if ticket.issueID != "" || ticket.pageID != "" {
		f, err = s.addFile(ctx, actor, ticket.issueID, ticket.pageID, ticket.name, body, nil)
	} else if err = s.writesSomewhere(ctx, s.DB.Q(), actor, ticket.workspaceID); err == nil {
		f, err = s.addWorkspaceFile(ctx, actor, ticket.workspaceID, ticket.name, body, nil)
	}
	if err != nil {
		s.uploads.release(hash)
		switch {
		case errors.Is(err, errUploadSize):
			return File{}, invalid("The body must be exactly the size that prepare_upload was told")
		case errors.Is(err, errUploadBroken):
			return File{}, invalid("The file did not arrive completely")
		}
		return File{}, err
	}
	s.uploads.finish(hash)
	noteActor(ctx, actor)
	return f, nil
}

// exactReader reads exactly size bytes and then peeks one more, so that a body
// that is longer or shorter than announced fails before the file is kept.
type exactReader struct {
	r    io.Reader
	left int64
	done bool
	end  error
}

func (e *exactReader) Read(p []byte) (int, error) {
	if e.left > 0 {
		if int64(len(p)) > e.left {
			p = p[:e.left]
		}
		n, err := e.r.Read(p)
		e.left -= int64(n)
		if err == io.EOF {
			if e.left > 0 {
				e.done, e.end = true, errUploadSize
				if n > 0 {
					return n, nil
				}
				return 0, e.end
			}
			return n, nil
		}
		if err != nil {
			e.done, e.end = true, fmt.Errorf("%w: %w", errUploadBroken, err)
			if n > 0 {
				return n, nil
			}
			return 0, e.end
		}
		return n, nil
	}
	if e.done {
		return 0, e.end
	}
	e.done = true
	var one [1]byte
	for {
		n, err := e.r.Read(one[:])
		if n > 0 {
			e.end = errUploadSize
			return 0, e.end
		}
		if err == io.EOF {
			e.end = io.EOF
			return 0, io.EOF
		}
		if err != nil {
			e.end = fmt.Errorf("%w: %w", errUploadBroken, err)
			return 0, e.end
		}
	}
}

// Markdown is how a file is placed into a text: a picture for images that
// browsers show inline, and a link for everything else.
func (f File) Markdown() string {
	name := markdownName(f.Name)
	if f.Inline() {
		return "![" + name + "](" + f.URL + ")"
	}
	return "[" + name + "](" + f.URL + ")"
}

// markdownName escapes the signs that Markdown reads in the text of a link.
func markdownName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if strings.ContainsRune("\\`*_[]<>|~", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
