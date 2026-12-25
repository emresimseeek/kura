package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

// BuildWorkerClient speaks buildproto over the unix socket shared with the builder container.
type BuildWorkerClient struct {
	Socket string
}

// Health verifies the build worker is reachable and speaks the matching protocol version.
func (c *BuildWorkerClient) Health(ctx context.Context) (buildproto.WorkerMsg, error) {
	if c == nil || c.Socket == "" {
		return buildproto.WorkerMsg{}, errors.New("build socket not configured")
	}
	if st, err := os.Lstat(c.Socket); err != nil {
		return buildproto.WorkerMsg{}, err
	} else if st.Mode()&os.ModeSymlink != 0 {
		return buildproto.WorkerMsg{}, errors.New("build socket is a symlink")
	}
	var d net.Dialer
	dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := d.DialContext(dialCtx, "unix", c.Socket)
	if err != nil {
		return buildproto.WorkerMsg{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgHealth, Protocol: buildproto.ProtocolVersion}); err != nil {
		return buildproto.WorkerMsg{}, err
	}
	var resp buildproto.WorkerMsg
	if err := buildproto.ReadFrame(conn, &resp); err != nil {
		return buildproto.WorkerMsg{}, err
	}
	if !resp.OK || resp.Protocol != buildproto.ProtocolVersion {
		return buildproto.WorkerMsg{}, fmt.Errorf("build worker unhealthy or protocol mismatch (%d)", resp.Protocol)
	}
	return resp, nil
}

// Remove deletes a build copy directory on the worker when the runner cleans up its worktree.
func (c *BuildWorkerClient) Remove(ctx context.Context, workKey string) error {
	if c == nil || c.Socket == "" {
		return nil
	}
	if err := buildproto.ValidateWorkKey(workKey); err != nil {
		return err
	}
	var d net.Dialer
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(dialCtx, "unix", c.Socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRemove, WorkKey: workKey}); err != nil {
		return err
	}
	var resp buildproto.WorkerMsg
	if err := buildproto.ReadFrame(conn, &resp); err != nil {
		return err
	}
	if resp.Type == buildproto.MsgError {
		return errors.New(resp.Error)
	}
	return nil
}

// Cancel asks the worker to terminate an active run's process group.
func (c *BuildWorkerClient) Cancel(ctx context.Context, runID string) error {
	if c == nil || c.Socket == "" || runID == "" {
		return nil
	}
	var d net.Dialer
	dialCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := d.DialContext(dialCtx, "unix", c.Socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgCancel, ID: runID}); err != nil {
		return err
	}
	var resp buildproto.WorkerMsg
	_ = buildproto.ReadFrame(conn, &resp)
	return nil
}

type workerRunParams struct {
	ID         string
	WorkKey    string
	RepoName   string
	Command    string
	Env        map[string]string
	TimeoutSec int
	SetupCmd   string
	RunSetup   bool
	FullSync   bool
	ToSend     []syncFileRef
	Deleted    []string
	OnOutput   func([]byte)
}

type syncFileRef struct {
	Path  string
	Entry repo.TreeEntry
}

type workerRunResult struct {
	ExitCode   int
	DurationMS int64
	TimedOut   bool
	Canceled   bool
	SetupRan   bool
	SetupOK    bool
	NeedFull   bool
	SyncedBack int
	SyncErr    string
}

func (c *BuildWorkerClient) RunBuild(ctx context.Context, rm *repo.Manager, p workerRunParams) (workerRunResult, error) {
	var res workerRunResult
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return res, err
	}
	defer conn.Close()

	// Forward ctx cancellation to the worker out-of-band on the same connection.
	doneWatch := make(chan struct{})
	defer close(doneWatch)
	go func() {
		select {
		case <-ctx.Done():
			_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgCancel, ID: p.ID})
		case <-doneWatch:
		}
	}()

	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         p.ID,
		WorkKey:    p.WorkKey,
		Command:    p.Command,
		Env:        p.Env,
		TimeoutSec: p.TimeoutSec,
		SetupCmd:   p.SetupCmd,
		RunSetup:   p.RunSetup,
		FullSync:   p.FullSync,
	}); err != nil {
		return res, err
	}

	// Stream deletions and changed/added files from runner's bare repository.
	for i := 0; i < len(p.Deleted); i += 100 {
		end := min(i+100, len(p.Deleted))
		if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
			Type:    buildproto.MsgSyncDelete,
			ID:      p.ID,
			Deleted: p.Deleted[i:end],
		}); err != nil {
			return res, err
		}
	}
	var totalBytes int64
	for _, ref := range p.ToSend {
		data, err := rm.ReadBlob(ctx, p.RepoName, ref.Entry.OID, buildproto.MaxSyncInFileBytes)
		if err != nil {
			return res, err
		}
		if ref.Entry.Mode == "120000" {
			target := string(data)
			if err := buildproto.ValidateSymlinkTarget(ref.Path, target); err != nil {
				continue
			}
			if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
				Type: buildproto.MsgFileStart,
				ID:   p.ID,
				File: &buildproto.FileEntry{Path: ref.Path, Mode: "120000", Target: target},
			}); err != nil {
				return res, err
			}
			continue
		}
		totalBytes += int64(len(data))
		if totalBytes > buildproto.MaxSyncInTotal {
			return res, errors.New("worktree exceeds build sync size limit")
		}
		if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
			Type: buildproto.MsgFileStart,
			ID:   p.ID,
			File: &buildproto.FileEntry{Path: ref.Path, Mode: ref.Entry.Mode, Size: int64(len(data))},
		}); err != nil {
			return res, err
		}
		for off := 0; off < len(data); off += buildproto.MaxChunkBytes {
			end := min(off+buildproto.MaxChunkBytes, len(data))
			if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
				Type: buildproto.MsgFileData,
				ID:   p.ID,
				Data: data[off:end],
			}); err != nil {
				return res, err
			}
		}
		if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgFileEnd, ID: p.ID}); err != nil {
			return res, err
		}
	}
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: p.ID}); err != nil {
		return res, err
	}

	// Read streamed output, changed files back, and completion frame.
	type incomingFile struct {
		entry buildproto.FileEntry
		data  []byte
	}
	var (
		cur       *incomingFile
		backFiles []incomingFile
		backDel   []string
		backBytes int64
	)
	for {
		var m buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &m); err != nil {
			if errors.Is(err, io.EOF) {
				return res, errors.New("build worker disconnected unexpectedly")
			}
			return res, err
		}
		switch m.Type {
		case buildproto.MsgNeedFull:
			res.NeedFull = true
			return res, nil
		case buildproto.MsgOutput:
			if p.OnOutput != nil && len(m.Data) > 0 {
				p.OnOutput(m.Data)
			}
		case buildproto.MsgSyncStart:
			// Begin receiving files changed during the build.
		case buildproto.MsgFileStart:
			if m.File == nil {
				continue
			}
			if len(backFiles) >= buildproto.MaxSyncOutFiles {
				res.SyncErr = "build changed more files than sync limit"
				cur = nil
				continue
			}
			ent := *m.File
			if !buildproto.IsSafeRelPath(ent.Path) {
				res.SyncErr = "build worker returned an unsafe path"
				cur = nil
				continue
			}
			if ent.Mode == "120000" {
				if err := buildproto.ValidateSymlinkTarget(ent.Path, ent.Target); err != nil {
					res.SyncErr = "build worker returned an escaping symlink"
					cur = nil
					continue
				}
				backFiles = append(backFiles, incomingFile{entry: ent})
				cur = nil
				continue
			}
			if ent.Mode != "100644" && ent.Mode != "100755" || ent.Size < 0 || ent.Size > buildproto.MaxSyncOutFileBytes {
				res.SyncErr = "build worker returned an oversized or invalid file"
				cur = nil
				continue
			}
			cur = &incomingFile{entry: ent, data: make([]byte, 0, min(ent.Size, buildproto.MaxChunkBytes))}
		case buildproto.MsgFileData:
			if cur == nil {
				continue
			}
			if len(m.Data) > buildproto.MaxChunkBytes {
				return res, errors.New("build worker sent oversized chunk")
			}
			backBytes += int64(len(m.Data))
			if int64(len(cur.data))+int64(len(m.Data)) > buildproto.MaxSyncOutFileBytes || backBytes > buildproto.MaxSyncOutTotal {
				res.SyncErr = "build output files exceed sync size limit"
				cur = nil
				continue
			}
			cur.data = append(cur.data, m.Data...)
		case buildproto.MsgFileEnd:
			if cur != nil {
				backFiles = append(backFiles, *cur)
				cur = nil
			}
		case buildproto.MsgSyncDelete:
			for _, rel := range m.Deleted {
				if len(backDel) >= buildproto.MaxDeletedFiles {
					break
				}
				if buildproto.IsSafeRelPath(rel) {
					backDel = append(backDel, rel)
				}
			}
		case buildproto.MsgError:
			return res, errors.New(m.Error)
		case buildproto.MsgDone:
			res.ExitCode = m.ExitCode
			res.DurationMS = m.DurationMS
			res.TimedOut = m.TimedOut
			res.Canceled = m.Canceled
			res.SetupRan = m.SetupRan
			res.SetupOK = m.SetupOK
			goto applyBack
		}
	}

applyBack:
	if !res.Canceled && (len(backFiles) > 0 || len(backDel) > 0) {
		paths := make([]string, 0, len(backFiles)+len(backDel))
		for _, f := range backFiles {
			paths = append(paths, f.entry.Path)
		}
		paths = append(paths, backDel...)
		ignored, err := rm.CheckIgnored(ctx, p.RepoName, p.WorkKey, paths)
		if err != nil {
			res.SyncErr = "could not check .gitignore for synced files: " + err.Error()
			return res, nil
		}
		for _, f := range backFiles {
			if ignored[f.entry.Path] {
				continue
			}
			if err := rm.WriteBuildFile(p.WorkKey, f.entry, f.data); err != nil {
				res.SyncErr = err.Error()
				continue
			}
			res.SyncedBack++
		}
		for _, rel := range backDel {
			if ignored[rel] {
				continue
			}
			if err := rm.DeleteBuildPath(p.WorkKey, rel); err != nil {
				res.SyncErr = err.Error()
			}
		}
	}
	return res, nil
}

// ReportBuilds posts build state transitions to POST /api/v1/runner/builds.
func (c *Client) ReportBuilds(ctx context.Context, builds []BuildReport) error {
	if len(builds) == 0 {
		return nil
	}
	return c.post(ctx, "/builds", true, callTimeout, struct {
		Builds []BuildReport `json:"builds"`
	}{Builds: builds}, nil)
}
