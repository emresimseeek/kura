package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/files"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	ticketUpload   = "upload"
	ticketDownload = "download"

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
		"' (curl.exe in PowerShell). Then put markdown from the answer in text, or pass its id as file_id to create_page/update_page/create_task/update_task (.md/.markdown/.txt, or HTML for HTML pages)."
}

const fileTicketColumns = `token_hash, kind, key_id, expires_at, actor_workspace_id, actor_program, signer_user_id, signer_name, file_id, workspace_id, project_id, issue_id, page_id, template_id, standard_id, file_name, file_size`

type fileTicket struct {
	TokenHash        string `db:"token_hash"`
	Kind             string `db:"kind"`
	KeyID            string `db:"key_id"`
	ExpiresAt        int64  `db:"expires_at"`
	ActorWorkspaceID string `db:"actor_workspace_id"`
	ActorProgram     string `db:"actor_program"`
	SignerUserID     string `db:"signer_user_id"`
	SignerName       string `db:"signer_name"`
	FileID           string `db:"file_id"`
	WorkspaceID      string `db:"workspace_id"`
	ProjectID        string `db:"project_id"`
	IssueID          string `db:"issue_id"`
	PageID           string `db:"page_id"`
	TemplateID       string `db:"template_id"`
	StandardID       string `db:"standard_id"`
	FileName         string `db:"file_name"`
	FileSize         int64  `db:"file_size"`
}

func newFileTicket(kind string, a Actor) fileTicket {
	t := fileTicket{
		Kind:             kind,
		KeyID:            a.KeyID,
		ActorWorkspaceID: a.WorkspaceID,
		ActorProgram:     a.Program,
	}
	if a.AgentID != "" && a.UserID != a.AgentID {
		t.SignerUserID, t.SignerName = a.UserID, a.Name
	}
	return t
}

// putTicket stores a random-token ticket by hash in file_tickets, enforcing
// maxOpen per key and kind. Expired rows are ignored and swept for that key.
func (s *Service) putTicket(ctx context.Context, t fileTicket, now time.Time, lifetime time.Duration, maxOpen int, tooMany string) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	t.TokenHash = hashToken(token)
	expires := now.Add(lifetime)
	t.ExpiresAt = expires.UnixMilli()
	nowMS := now.UnixMilli()
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "api_keys", t.KeyID); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM file_tickets WHERE key_id = ? AND kind = ? AND expires_at <= ?`, t.KeyID, t.Kind, nowMS); err != nil {
			return err
		}
		var open int
		if err := q.Get(ctx, &open, `SELECT COUNT(*) FROM file_tickets WHERE key_id = ? AND kind = ? AND expires_at > ?`, t.KeyID, t.Kind, nowMS); err != nil {
			return err
		}
		if open >= maxOpen {
			return fail(http.StatusTooManyRequests, "rate_limited", tooMany)
		}
		return q.Insert(ctx, "file_tickets", fileTicketColumns,
			t.TokenHash, t.Kind, t.KeyID, t.ExpiresAt, t.ActorWorkspaceID, t.ActorProgram, t.SignerUserID, t.SignerName,
			t.FileID, t.WorkspaceID, t.ProjectID, t.IssueID, t.PageID, t.TemplateID, t.StandardID, t.FileName, t.FileSize)
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return token, expires, nil
}

// takeTicket finds a valid ticket. With take, one conditional UPDATE claims it
// first so only one caller across all servers proceeds. Unknown, used, wrong-kind
// and expired tickets all fail with gone.
func (s *Service) takeTicket(ctx context.Context, token, kind string, now time.Time, gone error, take bool) (fileTicket, error) {
	hash := hashToken(token)
	nowMS := now.UnixMilli()
	var t fileTicket
	if !take {
		err := s.DB.Q().Get(ctx, &t, `SELECT `+fileTicketColumns+` FROM file_tickets
			WHERE token_hash = ? AND kind = ? AND claimed_at IS NULL AND expires_at > ?`, hash, kind, nowMS)
		if store.NotFound(err) {
			return fileTicket{}, gone
		}
		return t, err
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		n, err := q.ExecN(ctx, `UPDATE file_tickets SET claimed_at = ?
			WHERE token_hash = ? AND kind = ? AND claimed_at IS NULL AND expires_at > ?`, nowMS, hash, kind, nowMS)
		if err != nil {
			return err
		}
		if n == 0 {
			return gone
		}
		return q.Get(ctx, &t, `SELECT `+fileTicketColumns+` FROM file_tickets WHERE token_hash = ?`, hash)
	})
	if err != nil {
		return fileTicket{}, err
	}
	return t, nil
}

// releaseTicket makes a claimed ticket usable again after a failed transfer.
func (s *Service) releaseTicket(ctx context.Context, hash string) {
	if err := s.DB.Q().Exec(context.WithoutCancel(ctx), `UPDATE file_tickets SET claimed_at = NULL WHERE token_hash = ?`, hash); err != nil {
		s.Log.Error("could not release file link", "err", err)
	}
}

// finishTicket uses a ticket up for good.
func (s *Service) finishTicket(ctx context.Context, hash string) {
	if err := s.DB.Q().Exec(context.WithoutCancel(ctx), `DELETE FROM file_tickets WHERE token_hash = ?`, hash); err != nil {
		s.Log.Error("could not finish file link", "err", err)
	}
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
		c, err := s.target(ctx, q, a, issueID, pageID, canWrite)
		if err != nil {
			return UploadTicket{}, err
		}
		if err := checkOutsideAttach(ctx, q, a, c); err != nil {
			return UploadTicket{}, err
		}
	default:
		if workspaceID == "" {
			return UploadTicket{}, invalid("Give task_id, page_id or workspace")
		}
		if err := s.writesSomewhere(ctx, q, a, workspaceID); err != nil {
			return UploadTicket{}, err
		}
		if a.outsideConfined() {
			return UploadTicket{}, errOutsideScope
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
	t := newFileTicket(ticketUpload, a)
	t.IssueID, t.PageID, t.WorkspaceID, t.FileName, t.FileSize = issueID, pageID, workspaceID, clean, size
	token, expires, err := s.putTicket(ctx, t, s.clock(), uploadLifetime, maxOpenUploads, "Too many upload links are open for this key. Wait for one to expire or use it")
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

type textContent struct {
	*bytes.Reader
	size int64
}

func (c textContent) Close() error { return nil }
func (c textContent) Size() int64  { return c.size }

func textDownloadFile(name, mimeType, body string, updatedAt int64) (File, files.Content) {
	sum := sha256.Sum256([]byte(body))
	raw := []byte(body)
	size := int64(len(raw))
	return File{
		Name:      name,
		MimeType:  mimeType,
		Size:      size,
		SHA256:    hex.EncodeToString(sum[:]),
		CreatedAt: updatedAt,
	}, textContent{Reader: bytes.NewReader(raw), size: size}
}

func (s *Service) issueDownloadTicket(ctx context.Context, t fileTicket) (DownloadTicket, error) {
	token, expires, err := s.putTicket(ctx, t, s.clock(), downloadLifetime, maxOpenDownloads, "Too many download links are open for this key. Wait for one to expire or use it")
	if err != nil {
		return DownloadTicket{}, err
	}
	url := strings.TrimSuffix(s.Cfg.BaseURL, "/") + "/api/v1/downloads/" + token
	return DownloadTicket{DownloadURL: url, ExpiresAt: expires.UnixMilli(), Method: "GET", Next: downloadNext(url)}, nil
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
	t := newFileTicket(ticketDownload, a)
	t.FileID, t.WorkspaceID, t.ProjectID = f.ID, deref(f.WorkspaceID), c.ProjectID
	t.IssueID, t.PageID, t.TemplateID, t.StandardID = deref(f.IssueID), deref(f.PageID), deref(f.TemplateID), deref(f.StandardID)
	return s.issueDownloadTicket(ctx, t)
}

// PreparePageDownload checks read access to pageID and returns a one-use link
// that serves the page's Markdown or raw HTML source as an attachment.
func (s *Service) PreparePageDownload(ctx context.Context, a Actor, pageID string) (DownloadTicket, error) {
	if a.KeyID == "" || a.UserID == "" || !a.allows(ScopeRead) {
		return DownloadTicket{}, errForbidden
	}
	p, sp, err := s.page(ctx, s.DB.Q(), a, pageID, canRead)
	if err != nil {
		return DownloadTicket{}, err
	}
	t := newFileTicket(ticketDownload, a)
	t.WorkspaceID, t.ProjectID, t.PageID = sp.WorkspaceID, deref(sp.ProjectID), p.ID
	return s.issueDownloadTicket(ctx, t)
}

// PrepareIssueDownload checks read access to ref and returns a one-use link
// that serves the issue's Markdown description as an attachment.
func (s *Service) PrepareIssueDownload(ctx context.Context, a Actor, ref string) (DownloadTicket, error) {
	if a.KeyID == "" || a.UserID == "" || !a.allows(ScopeRead) {
		return DownloadTicket{}, errForbidden
	}
	is, acc, err := s.issue(ctx, s.DB.Q(), a, ref, canRead)
	if err != nil {
		return DownloadTicket{}, err
	}
	t := newFileTicket(ticketDownload, a)
	t.WorkspaceID, t.ProjectID, t.IssueID = acc.Project.WorkspaceID, is.ProjectID, is.ID
	return s.issueDownloadTicket(ctx, t)
}

// ticketActor reloads the key of the caller. Revoked keys, stopped agents and
// rights that changed since the link was issued are noticed here, and the file
// methods check the target again.
func (s *Service) ticketActor(ctx context.Context, t fileTicket, ip string) (Actor, error) {
	a, err := s.KeyActorByID(ctx, t.KeyID, "mcp", ip)
	if err != nil {
		return Actor{}, err
	}
	a.WorkspaceID, a.Program = t.ActorWorkspaceID, t.ActorProgram
	if t.SignerUserID != "" && a.AgentID != "" && t.SignerUserID != a.AgentID && a.ownNames {
		if i := slices.IndexFunc(a.signatures, func(x signature) bool { return x.UserID == t.SignerUserID && x.Name == t.SignerName }); i >= 0 {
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
	ticket, err := s.takeTicket(ctx, token, ticketDownload, s.clock(), errDownloadGone, consume)
	if err != nil {
		if errors.Is(err, errDownloadGone) {
			if _, limitErr := s.limits.take(wrongDownloads(ip)); limitErr != nil {
				return File{}, nil, limitErr
			}
		}
		return File{}, nil, err
	}
	failUse := func(err error) {
		if !consume {
			return
		}
		if status, _, _ := StatusOf(err); status >= http.StatusInternalServerError {
			s.releaseTicket(ctx, ticket.TokenHash)
		} else {
			s.finishTicket(ctx, ticket.TokenHash)
		}
	}
	actor, err := s.ticketActor(ctx, ticket, ip)
	if err != nil {
		failUse(err)
		return File{}, nil, err
	}
	q := s.DB.Q()
	if ticket.FileID == "" {
		var f File
		var content files.Content
		switch {
		case ticket.PageID != "" && ticket.IssueID == "":
			p, sp, err := s.page(ctx, q, actor, ticket.PageID, canRead)
			if err != nil {
				failUse(err)
				return File{}, nil, err
			}
			if sp.WorkspaceID != ticket.WorkspaceID || deref(sp.ProjectID) != ticket.ProjectID || p.ID != ticket.PageID {
				failUse(errDownloadGone)
				return File{}, nil, errDownloadGone
			}
			ext, mimeType := ".md", "text/markdown; charset=utf-8"
			if p.Kind == pageKindHTML {
				ext, mimeType = ".html", "text/html; charset=utf-8"
			}
			f, content = textDownloadFile(safeName(p.Title)+ext, mimeType, p.Body, p.UpdatedAt)
		case ticket.IssueID != "" && ticket.PageID == "":
			is, acc, err := s.issue(ctx, q, actor, ticket.IssueID, canRead)
			if err != nil {
				failUse(err)
				return File{}, nil, err
			}
			if acc.Project.WorkspaceID != ticket.WorkspaceID || is.ProjectID != ticket.ProjectID || is.ID != ticket.IssueID {
				failUse(errDownloadGone)
				return File{}, nil, errDownloadGone
			}
			f, content = textDownloadFile(safeName(is.Key)+".md", "text/markdown; charset=utf-8", is.Description, is.UpdatedAt)
		default:
			failUse(errDownloadGone)
			return File{}, nil, errDownloadGone
		}
		if consume {
			s.finishTicket(ctx, ticket.TokenHash)
		}
		noteActor(ctx, actor)
		return f, content, nil
	}
	f, c, err := s.file(ctx, q, actor, ticket.FileID, canRead)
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
	if deref(f.WorkspaceID) != ticket.WorkspaceID || c.ProjectID != ticket.ProjectID ||
		deref(f.IssueID) != ticket.IssueID || deref(f.PageID) != ticket.PageID ||
		deref(f.TemplateID) != ticket.TemplateID || deref(f.StandardID) != ticket.StandardID {
		failUse(errDownloadGone)
		return File{}, nil, errDownloadGone
	}
	content, err := s.openStoredFile(ctx, f)
	if err != nil {
		failUse(err)
		return File{}, nil, err
	}
	if consume {
		s.finishTicket(ctx, ticket.TokenHash)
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
	ticket, err := s.takeTicket(ctx, token, ticketUpload, s.clock(), errUploadGone, true)
	if err != nil {
		if errors.Is(err, errUploadGone) {
			if _, limitErr := s.limits.take(wrongUploads(ip)); limitErr != nil {
				return File{}, limitErr
			}
		}
		return File{}, err
	}
	if contentLength >= 0 && contentLength != ticket.FileSize {
		s.releaseTicket(ctx, ticket.TokenHash)
		return File{}, invalid("The body must be exactly the size that prepare_upload was told")
	}
	actor, err := s.ticketActor(ctx, ticket, ip)
	if err != nil {
		s.releaseTicket(ctx, ticket.TokenHash)
		return File{}, err
	}
	check, err := s.checkDiskSpace()
	if err == nil && check != nil {
		err = check(ticket.FileSize)
	}
	if err != nil {
		s.releaseTicket(ctx, ticket.TokenHash)
		return File{}, err
	}
	body := &exactReader{r: r, left: ticket.FileSize}
	var f File
	if ticket.IssueID != "" || ticket.PageID != "" {
		f, err = s.addFile(ctx, actor, ticket.IssueID, ticket.PageID, ticket.FileName, body, nil)
	} else if err = s.writesSomewhere(ctx, s.DB.Q(), actor, ticket.WorkspaceID); err == nil {
		f, err = s.addWorkspaceFile(ctx, actor, ticket.WorkspaceID, ticket.FileName, body, nil)
	}
	if err != nil {
		s.releaseTicket(ctx, ticket.TokenHash)
		switch {
		case errors.Is(err, errUploadSize):
			return File{}, invalid("The body must be exactly the size that prepare_upload was told")
		case errors.Is(err, errUploadBroken):
			return File{}, invalid("The file did not arrive completely")
		}
		return File{}, err
	}
	s.finishTicket(ctx, ticket.TokenHash)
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
