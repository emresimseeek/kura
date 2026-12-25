package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/browser"
	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

// UploadScreenshot validates image content (PNG/JPEG) and posts it to
// POST /api/v1/runner/jobs/{id}/screenshot as multipart/form-data.
func (c *Client) UploadScreenshot(ctx context.Context, jobID string, attempt int, name, text string, data []byte) (ScreenshotResponse, error) {
	var out ScreenshotResponse
	mimeType, _, _, err := browser.CheckImage(data, browser.MaxUploadImageBytes, browser.MaxUploadImageDim)
	if err != nil {
		return out, fmt.Errorf("invalid screenshot: %w", err)
	}
	if name == "" {
		if mimeType == "image/png" {
			name = "screenshot.png"
		} else {
			name = "screenshot.jpg"
		}
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("attempt", fmt.Sprintf("%d", attempt))
	_ = mw.WriteField("name", name)
	_ = mw.WriteField("text", text)
	part, err := mw.CreateFormFile("image", name)
	if err != nil {
		return out, err
	}
	if _, err := part.Write(data); err != nil {
		return out, err
	}
	if err := mw.Close(); err != nil {
		return out, err
	}

	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	target, err := c.endpoint("/jobs/" + url.PathEscape(jobID) + "/screenshot")
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, &buf)
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	if c.version != "" {
		req.Header.Set("User-Agent", "kura-runner/"+c.version)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)

	res, err := c.http.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		return out, err
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return out, &APIError{Status: res.StatusCode, Code: "redirect", Detail: "unexpected redirect from server"}
	}
	if res.StatusCode >= 400 {
		var p struct {
			Code   string `json:"code"`
			Error  string `json:"error"`
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(raw, &p)
		code := p.Code
		if code == "" {
			code = p.Error
		}
		if code == "" {
			return out, &APIError{Status: res.StatusCode, notKura: true}
		}
		detail := singleLine(p.Detail, 300)
		if c.token != "" {
			detail = strings.ReplaceAll(detail, c.token, "[redacted]")
		}
		return out, &APIError{Status: res.StatusCode, Code: code, Detail: detail}
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("invalid response from screenshot upload: %w", err)
	}
	return out, nil
}

type workerAppParams struct {
	ID         string
	ProjectID  string
	WorkKey    string
	RepoName   string
	Command    string
	Port       int
	Env        map[string]string
	TimeoutSec int
	SetupCmd   string
	RunSetup   bool
	FullSync   bool
	ProxyURL   string
	ToSend     []syncFileRef
	Deleted    []string
	OnOutput   func([]byte)
}

type workerAppHandle struct {
	conn     net.Conn
	id       string
	port     int
	needFull bool
	setupRan bool
	setupOK  bool
	synced   bool // the copy on the builder holds exactly what was sent
	sent     []syncFileRef
	done     chan struct{}
	once     sync.Once
	mu       sync.Mutex
	exitErr  error
}

func (h *workerAppHandle) Stop() {
	h.once.Do(func() {
		_ = buildproto.WriteFrame(h.conn, buildproto.WorkerMsg{Type: buildproto.MsgAppStop, ID: h.id})
		_ = h.conn.Close()
	})
}

// StartApp sends the files and waits until the app listens. With an error it may still
// return a handle, which then only says what the builder has received. Ending ctx ends
// the start, not an app that runs.
func (c *BuildWorkerClient) StartApp(ctx context.Context, rm *repo.Manager, p workerAppParams) (*workerAppHandle, error) {
	if err := buildproto.ValidateProjectID(p.ProjectID); err != nil {
		return nil, err
	}
	if err := buildproto.ValidateWorkKey(p.WorkKey); err != nil {
		return nil, err
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return nil, err
	}
	stopWatch := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopWatch()
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type:       buildproto.MsgAppStart,
		Protocol:   buildproto.ProtocolVersion,
		ID:         p.ID,
		ProjectID:  p.ProjectID,
		WorkKey:    p.WorkKey,
		Command:    p.Command,
		Port:       p.Port,
		Env:        p.Env,
		TimeoutSec: p.TimeoutSec,
		SetupCmd:   p.SetupCmd,
		RunSetup:   p.RunSetup,
		FullSync:   p.FullSync,
		ProxyURL:   p.ProxyURL,
	}); err != nil {
		_ = conn.Close()
		return nil, err
	}

	// Stream deletes and files using the same format as RunBuild.
	for i := 0; i < len(p.Deleted); i += 100 {
		end := min(i+100, len(p.Deleted))
		if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
			Type:    buildproto.MsgSyncDelete,
			ID:      p.ID,
			Deleted: p.Deleted[i:end],
		}); err != nil {
			var res workerRunResult
			if earlyReply(conn, &res, &err) && res.NeedFull {
				_ = conn.Close()
				return &workerAppHandle{needFull: true}, nil
			}
			_ = conn.Close()
			return nil, err
		}
	}
	var br *repo.BlobReader
	if len(p.ToSend) > 0 {
		br, err = rm.OpenBlobReader(ctx, p.RepoName)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		defer br.Close()
	}
	var totalBytes int64
	sent := make([]syncFileRef, 0, len(p.ToSend))
	for _, ref := range p.ToSend {
		data, err := br.Read(ref.Entry.OID, buildproto.MaxSyncInFileBytes)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		if ref.Entry.Mode == "120000" {
			target := string(data)
			if buildproto.ValidateSymlinkTarget(ref.Path, target) != nil {
				continue
			}
			if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
				Type: buildproto.MsgFileStart,
				ID:   p.ID,
				File: &buildproto.FileEntry{Path: ref.Path, Mode: "120000", Target: target},
			}); err != nil {
				_ = conn.Close()
				return nil, err
			}
			sent = append(sent, ref)
			continue
		}
		totalBytes += int64(len(data))
		if totalBytes > buildproto.MaxSyncInTotal {
			_ = conn.Close()
			return nil, errors.New("worktree exceeds build sync size limit")
		}
		if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
			Type: buildproto.MsgFileStart,
			ID:   p.ID,
			File: &buildproto.FileEntry{Path: ref.Path, Mode: ref.Entry.Mode, Size: int64(len(data))},
		}); err != nil {
			_ = conn.Close()
			return nil, err
		}
		for off := 0; off < len(data); off += buildproto.MaxChunkBytes {
			end := min(off+buildproto.MaxChunkBytes, len(data))
			if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
				Type: buildproto.MsgFileData,
				ID:   p.ID,
				Data: data[off:end],
			}); err != nil {
				_ = conn.Close()
				return nil, err
			}
		}
		if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgFileEnd, ID: p.ID}); err != nil {
			_ = conn.Close()
			return nil, err
		}
		sent = append(sent, ref)
	}
	if br != nil {
		if err := br.Close(); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: p.ID}); err != nil {
		_ = conn.Close()
		return nil, err
	}

	h := &workerAppHandle{
		conn: conn,
		id:   p.ID,
		port: p.Port,
		sent: sent,
		done: make(chan struct{}),
	}
	// Wait for MsgAppReady (streaming any startup logs meanwhile).
	for {
		var m buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &m); err != nil {
			_ = conn.Close()
			if ctx.Err() != nil {
				return nil, fmt.Errorf("starting the app was ended: %w", context.Cause(ctx))
			}
			return nil, errors.New("build worker disconnected before app became ready")
		}
		h.setupRan, h.setupOK, h.synced = m.SetupRan, m.SetupOK, m.Synced
		switch m.Type {
		case buildproto.MsgNeedFull:
			_ = conn.Close()
			return &workerAppHandle{needFull: true}, nil
		case buildproto.MsgOutput:
			if p.OnOutput != nil && len(m.Data) > 0 {
				p.OnOutput(m.Data)
			}
		case buildproto.MsgAppReady:
			if !stopWatch() {
				_ = conn.Close()
				return nil, fmt.Errorf("starting the app was ended: %w", context.Cause(ctx))
			}
			go func() {
				defer close(h.done)
				defer conn.Close()
				for {
					var ev buildproto.WorkerMsg
					if err := buildproto.ReadFrame(conn, &ev); err != nil {
						h.mu.Lock()
						h.exitErr = err
						h.mu.Unlock()
						return
					}
					switch ev.Type {
					case buildproto.MsgOutput:
						if p.OnOutput != nil && len(ev.Data) > 0 {
							p.OnOutput(ev.Data)
						}
					case buildproto.MsgDone, buildproto.MsgError:
						if ev.Error != "" {
							h.mu.Lock()
							h.exitErr = errors.New(ev.Error)
							h.mu.Unlock()
						}
						return
					}
				}
			}()
			return h, nil
		case buildproto.MsgError:
			_ = conn.Close()
			return h, errors.New(m.Error)
		case buildproto.MsgDone:
			_ = conn.Close()
			if m.Error != "" {
				return h, errors.New(m.Error)
			}
			return h, fmt.Errorf("app exited (code %d) before opening port %d", m.ExitCode, p.Port)
		}
	}
}

type workerBrowserConn struct {
	mu     sync.Mutex
	conn   net.Conn
	id     string
	closed bool
}

type workerBrowserOpenParams struct {
	ID        string
	ProjectID string
	WorkKey   string
	Port      int
	URL       string
	Width     int
	Height    int
	Theme     string
	ProxyAddr string
	ProxyUser string
	ProxyPass string
}

func (c *BuildWorkerClient) OpenBrowser(ctx context.Context, p workerBrowserOpenParams) (*workerBrowserConn, buildproto.WorkerMsg, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return nil, buildproto.WorkerMsg{}, err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	req := buildproto.WorkerMsg{
		Type:      buildproto.MsgBrowserOpen,
		Protocol:  buildproto.ProtocolVersion,
		ID:        p.ID,
		ProjectID: p.ProjectID,
		WorkKey:   p.WorkKey,
		Port:      p.Port,
		URL:       p.URL,
		Width:     p.Width,
		Height:    p.Height,
		Theme:     p.Theme,
		ProxyAddr: p.ProxyAddr,
		ProxyUser: p.ProxyUser,
		ProxyPass: p.ProxyPass,
	}
	if err := buildproto.WriteFrame(conn, req); err != nil {
		_ = conn.Close()
		return nil, buildproto.WorkerMsg{}, err
	}
	var resp buildproto.WorkerMsg
	if err := buildproto.ReadFrame(conn, &resp); err != nil {
		_ = conn.Close()
		return nil, buildproto.WorkerMsg{}, err
	}
	_ = conn.SetDeadline(time.Time{})
	if resp.Type == buildproto.MsgError {
		_ = conn.Close()
		return nil, resp, errors.New(resp.Error)
	}
	return &workerBrowserConn{conn: conn, id: p.ID}, resp, nil
}

// bound lets the deadline and the end of ctx reach the socket until the answer is there.
func (bc *workerBrowserConn) bound(ctx context.Context) func() {
	if dl, ok := ctx.Deadline(); ok {
		_ = bc.conn.SetDeadline(dl)
	}
	// Closing is right: without its answer the session cannot be used any more.
	stop := context.AfterFunc(ctx, func() { _ = bc.conn.Close() })
	return func() {
		if stop() {
			_ = bc.conn.SetDeadline(time.Time{})
		} else {
			bc.closed = true
		}
	}
}

// broken ends the session after a failed read or write: a late answer would otherwise
// be taken for the answer to the next call. The caller holds bc.mu.
func (bc *workerBrowserConn) broken(err error) error {
	bc.closed = true
	_ = bc.conn.Close()
	return fmt.Errorf("the browser session ended (%w); call browser_open again", err)
}

func (bc *workerBrowserConn) isClosed() bool {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	return bc.closed
}

func (bc *workerBrowserConn) Call(ctx context.Context, msg buildproto.WorkerMsg) (buildproto.WorkerMsg, error) {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	if bc.closed {
		return buildproto.WorkerMsg{}, errors.New("browser session is closed")
	}
	msg.ID = bc.id
	defer bc.bound(ctx)()
	if err := buildproto.WriteFrame(bc.conn, msg); err != nil {
		return buildproto.WorkerMsg{}, bc.broken(err)
	}
	var resp buildproto.WorkerMsg
	if err := buildproto.ReadFrame(bc.conn, &resp); err != nil {
		return buildproto.WorkerMsg{}, bc.broken(err)
	}
	if resp.Type == buildproto.MsgError {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

func (bc *workerBrowserConn) Look(ctx context.Context, msg buildproto.WorkerMsg) ([]byte, buildproto.WorkerMsg, error) {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	if bc.closed {
		return nil, buildproto.WorkerMsg{}, errors.New("browser session is closed")
	}
	msg.ID = bc.id
	msg.Type = buildproto.MsgBrowserLook
	defer bc.bound(ctx)()
	if err := buildproto.WriteFrame(bc.conn, msg); err != nil {
		return nil, buildproto.WorkerMsg{}, bc.broken(err)
	}
	var img []byte
	for {
		var m buildproto.WorkerMsg
		if err := buildproto.ReadFrame(bc.conn, &m); err != nil {
			return nil, buildproto.WorkerMsg{}, bc.broken(err)
		}
		switch m.Type {
		case buildproto.MsgFileStart:
			img = nil
		case buildproto.MsgFileData:
			if len(img)+len(m.Data) > browser.MaxScreenshotBytes+1024 {
				return nil, buildproto.WorkerMsg{}, bc.broken(errors.New("screenshot exceeds limit"))
			}
			img = append(img, m.Data...)
		case buildproto.MsgFileEnd:
		case buildproto.MsgError:
			return nil, m, errors.New(m.Error)
		case buildproto.MsgDone:
			return img, m, nil
		}
	}
}

func (bc *workerBrowserConn) Close() {
	bc.mu.Lock()
	if bc.closed {
		bc.mu.Unlock()
		return
	}
	bc.closed = true
	conn := bc.conn
	id := bc.id
	bc.mu.Unlock()
	_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgBrowserClose, ID: id})
	_ = conn.Close()
}
