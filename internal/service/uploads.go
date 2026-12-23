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
)

const (
	// uploadLifetime is how long a link from prepare_upload works.
	uploadLifetime = 10 * time.Minute
	// maxOpenUploads is how many links one key can have waiting at once.
	maxOpenUploads = 20
	// maxWrongUploads is how many unknown, used or expired links an address may try in 15 minutes.
	maxWrongUploads = 30
)

var (
	errUploadGone   = fail(http.StatusGone, "expired", "This upload link is not valid any more")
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

type uploadTicket struct {
	keyID       string
	actor       Actor
	issueID     string
	pageID      string
	workspaceID string
	name        string
	size        int64
	expiresAt   time.Time
	busy        bool
}

type uploadStore struct {
	mu      sync.Mutex
	tickets map[string]*uploadTicket
}

// sweep deletes expired tickets. The caller holds the lock.
func (u *uploadStore) sweep(now time.Time) {
	for hash, t := range u.tickets {
		if !now.Before(t.expiresAt) {
			delete(u.tickets, hash)
		}
	}
}

// claim marks a ticket busy, so that only one upload can use it. Unknown, used
// and expired tickets all fail the same way.
func (u *uploadStore) claim(token string, now time.Time) (string, uploadTicket, error) {
	hash := hashToken(token)
	u.mu.Lock()
	defer u.mu.Unlock()
	found := u.tickets[hash]
	if found == nil || !now.Before(found.expiresAt) || found.busy {
		if found != nil && !now.Before(found.expiresAt) {
			delete(u.tickets, hash)
		}
		return "", uploadTicket{}, errUploadGone
	}
	found.busy = true
	return hash, *found, nil
}

// release makes a claimed ticket usable again after a failed transfer.
func (u *uploadStore) release(hash string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if found := u.tickets[hash]; found != nil {
		found.busy = false
	}
}

// finish uses a ticket up for good.
func (u *uploadStore) finish(hash string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.tickets, hash)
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
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return UploadTicket{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	hash := hashToken(token)
	now := s.clock()
	expires := now.Add(uploadLifetime)
	u := &s.uploads
	u.mu.Lock()
	if u.tickets == nil {
		u.tickets = map[string]*uploadTicket{}
	}
	u.sweep(now)
	open := 0
	for _, t := range u.tickets {
		if t.keyID == a.KeyID {
			open++
		}
	}
	if open >= maxOpenUploads {
		u.mu.Unlock()
		return UploadTicket{}, fail(http.StatusTooManyRequests, "rate_limited", "Too many upload links are open for this key. Wait for one to expire or use it")
	}
	u.tickets[hash] = &uploadTicket{keyID: a.KeyID, actor: a, issueID: issueID, pageID: pageID, workspaceID: workspaceID,
		name: clean, size: size, expiresAt: expires}
	u.mu.Unlock()
	url := strings.TrimSuffix(s.Cfg.BaseURL, "/") + "/api/v1/uploads/" + token
	return UploadTicket{UploadURL: url, ExpiresAt: expires.UnixMilli(), Method: "POST", Next: uploadNext(url)}, nil
}

// uploadActor reloads the key of the caller. Revoked keys, stopped agents and
// rights that changed since prepare_upload are noticed here, and the file
// methods check the target again.
func (s *Service) uploadActor(ctx context.Context, saved Actor, ip string) (Actor, error) {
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

func wrongUploads(ip string) limit { return limit{"upload:" + addressKey(ip), maxWrongUploads} }

// UploadFile stores a file that prepare_upload announced. token is the right
// to do so. Unknown, used and expired tokens get the same answer.
func (s *Service) UploadFile(ctx context.Context, token, ip string, contentLength int64, r io.Reader) (File, error) {
	if token == "" {
		return File{}, errUploadGone
	}
	undo, err := s.limits.take(wrongUploads(ip))
	if err != nil {
		return File{}, err
	}
	hash, ticket, err := s.uploads.claim(token, s.clock())
	if err != nil {
		return File{}, err
	}
	undo()
	if contentLength >= 0 && contentLength != ticket.size {
		s.uploads.release(hash)
		return File{}, invalid("The body must be exactly the size that prepare_upload was told")
	}
	actor, err := s.uploadActor(ctx, ticket.actor, ip)
	if err != nil {
		s.uploads.release(hash)
		return File{}, err
	}
	body := &exactReader{r: r, left: ticket.size}
	var f File
	if ticket.issueID != "" || ticket.pageID != "" {
		f, err = s.AddFile(ctx, actor, ticket.issueID, ticket.pageID, ticket.name, body)
	} else {
		f, err = s.AddWorkspaceFile(ctx, actor, ticket.workspaceID, ticket.name, body)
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
