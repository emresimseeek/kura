package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

// BuildWorkerClient speaks buildproto over the unix socket shared with the builder container.
type BuildWorkerClient struct {
	Socket string
}

// WorkerLimits carries runner-managed disk settings and busy build copies to the builder.
type WorkerLimits struct {
	BuildDiskLimitGB int
	BuildCopyHours   int
	MinFreeGB        int
	HasBusyKeys      bool
	BusyCopies       []buildproto.BuildCopyRef
}

// CleanResult summarizes a builder volume cleanup call.
type CleanResult struct {
	RemovedCopies []buildproto.BuildCopyRef
	DiskUsed      int64
	DiskFree      int64
	DiskTotal     int64
}

// Health verifies the build worker is reachable and speaks the matching protocol version.
func (c *BuildWorkerClient) Health(ctx context.Context, limits WorkerLimits) (buildproto.WorkerMsg, error) {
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
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type:             buildproto.MsgHealth,
		Protocol:         buildproto.ProtocolVersion,
		BuildDiskLimitGB: limits.BuildDiskLimitGB,
		BuildCopyHours:   limits.BuildCopyHours,
		MinFreeGB:        limits.MinFreeGB,
		HasBusyKeys:      limits.HasBusyKeys,
		BusyCopies:       limits.BusyCopies,
	}); err != nil {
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

// Clean asks the build worker to run a volume cleanup immediately.
func (c *BuildWorkerClient) Clean(ctx context.Context, limits WorkerLimits, all bool) (CleanResult, error) {
	var out CleanResult
	if c == nil || c.Socket == "" {
		return out, nil
	}
	var d net.Dialer
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(dialCtx, "unix", c.Socket)
	if err != nil {
		return out, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type:             buildproto.MsgClean,
		CleanAll:         all,
		Protocol:         buildproto.ProtocolVersion,
		BuildDiskLimitGB: limits.BuildDiskLimitGB,
		BuildCopyHours:   limits.BuildCopyHours,
		MinFreeGB:        limits.MinFreeGB,
		HasBusyKeys:      limits.HasBusyKeys,
		BusyCopies:       limits.BusyCopies,
	}); err != nil {
		return out, err
	}
	for {
		var resp buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &resp); err != nil {
			return out, err
		}
		switch resp.Type {
		case buildproto.MsgClean:
			for _, ref := range resp.RemovedCopies {
				if buildproto.ValidateProjectID(ref.ProjectID) == nil && buildproto.ValidateWorkKey(ref.WorkKey) == nil {
					out.RemovedCopies = append(out.RemovedCopies, ref)
				}
			}
		case buildproto.MsgDone:
			out.DiskUsed = resp.DiskUsed
			out.DiskFree = resp.DiskFree
			out.DiskTotal = resp.DiskTotal
			return out, nil
		case buildproto.MsgError:
			return out, errors.New(resp.Error)
		default:
			return out, fmt.Errorf("unexpected clean response %q", resp.Type)
		}
	}
}

// Remove deletes a build copy directory on the worker when the runner cleans up its worktree.
func (c *BuildWorkerClient) Remove(ctx context.Context, projectID, workKey string) error {
	if c == nil || c.Socket == "" {
		return nil
	}
	if err := buildproto.ValidateProjectID(projectID); err != nil {
		return err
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
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRemove, ProjectID: projectID, WorkKey: workKey}); err != nil {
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

// RemoveHome deletes an own build home with all in it.
func (c *BuildWorkerClient) RemoveHome(ctx context.Context, homeID string) error {
	if c == nil || c.Socket == "" {
		return nil
	}
	var d net.Dialer
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(dialCtx, "unix", c.Socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	// Toolchains and module caches take longer to delete than one copy.
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRemoveHome, ProjectID: homeID}); err != nil {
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

// ListCopies returns all build copies currently present on the build worker.
func (c *BuildWorkerClient) ListCopies(ctx context.Context) ([]buildproto.BuildCopyRef, error) {
	copies, _, err := c.List(ctx)
	return copies, err
}

// List returns the build copies and the own homes on the build worker.
func (c *BuildWorkerClient) List(ctx context.Context) (copies []buildproto.BuildCopyRef, homes []string, err error) {
	if c == nil || c.Socket == "" {
		return nil, nil, nil
	}
	var d net.Dialer
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(dialCtx, "unix", c.Socket)
	if err != nil {
		return nil, nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgList}); err != nil {
		return nil, nil, err
	}
	var out []buildproto.BuildCopyRef
	for {
		var resp buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &resp); err != nil {
			return nil, nil, err
		}
		switch resp.Type {
		case buildproto.MsgList:
			homes = append(homes, resp.Homes...)
			for _, ref := range resp.Copies {
				if buildproto.ValidateProjectID(ref.ProjectID) == nil && buildproto.ValidateWorkKey(ref.WorkKey) == nil {
					out = append(out, ref)
				}
			}
		case buildproto.MsgDone:
			return out, homes, nil
		case buildproto.MsgError:
			return nil, nil, errors.New(resp.Error)
		default:
			return nil, nil, fmt.Errorf("unexpected list response %q", resp.Type)
		}
	}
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
	ID           string
	ProjectID    string
	WorkKey      string
	RepoName     string
	Command      string
	Env          map[string]string
	TimeoutSec   int
	SetupCmd     string
	RunSetup     bool
	FullSync     bool
	IsolateCopy  bool
	SkipSyncBack bool
	ProxyURL     string
	Limits       WorkerLimits
	ToSend       []syncFileRef
	Deleted      []string
	PreEntries   map[string]repo.TreeEntry
	OnOutput     func([]byte)
	OnWait       func(string)
}

type syncFileRef struct {
	Path  string
	Entry repo.TreeEntry
}

type workerRunResult struct {
	ExitCode       int
	DurationMS     int64
	TimedOut       bool
	Canceled       bool
	SetupRan       bool
	SetupOK        bool
	NeedFull       bool
	SyncedBack     int
	SyncErr        string
	SentFiles      []syncFileRef
	SentDeletes    []string
	AppliedFiles   map[string]repo.TreeEntry
	AppliedDeletes []string
	DroppedBack    []string
	Conflicts      []string
}

func (c *BuildWorkerClient) RunBuild(ctx context.Context, rm *repo.Manager, p workerRunParams) (workerRunResult, error) {
	var res workerRunResult
	if err := buildproto.ValidateProjectID(p.ProjectID); err != nil {
		return res, err
	}
	if err := buildproto.ValidateWorkKey(p.WorkKey); err != nil {
		return res, err
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return res, err
	}
	defer conn.Close()

	var writeMu sync.Mutex
	writeFrame := func(m buildproto.WorkerMsg) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return buildproto.WriteFrame(conn, m)
	}

	// Forward ctx cancellation to the worker out-of-band on the same connection.
	doneWatch := make(chan struct{})
	defer close(doneWatch)
	go func() {
		select {
		case <-ctx.Done():
			// A worker that waits or cleans does not hear the cancel; do not wait for it.
			_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
			_ = writeFrame(buildproto.WorkerMsg{Type: buildproto.MsgCancel, ID: p.ID})
		case <-doneWatch:
		}
	}()

	if err := writeFrame(buildproto.WorkerMsg{
		Type:             buildproto.MsgRun,
		Protocol:         buildproto.ProtocolVersion,
		ID:               p.ID,
		ProjectID:        p.ProjectID,
		WorkKey:          p.WorkKey,
		Command:          p.Command,
		Env:              p.Env,
		TimeoutSec:       p.TimeoutSec,
		SetupCmd:         p.SetupCmd,
		RunSetup:         p.RunSetup,
		FullSync:         p.FullSync,
		IsolateCopy:      p.IsolateCopy,
		ProxyURL:         p.ProxyURL,
		BuildDiskLimitGB: p.Limits.BuildDiskLimitGB,
		BuildCopyHours:   p.Limits.BuildCopyHours,
		MinFreeGB:        p.Limits.MinFreeGB,
		HasBusyKeys:      p.Limits.HasBusyKeys,
		BusyCopies:       p.Limits.BusyCopies,
	}); err != nil {
		return res, err
	}

	// Read worker frames concurrently while streaming files so MsgStatus, MsgNeedFull,
	// and MsgError arrive even when WriteFrame blocks on a full socket buffer.
	type incomingFile struct {
		entry buildproto.FileEntry
		data  []byte
	}
	type readOutcome struct {
		res       workerRunResult
		backFiles []incomingFile
		backDel   []string
		done      bool
		needFull  bool
		err       error
		readErr   error
	}

	var stopOnce sync.Once
	stopSend := make(chan struct{})
	stopSending := func() {
		stopOnce.Do(func() {
			close(stopSend)
			_ = conn.SetWriteDeadline(time.Now())
		})
	}
	isSendStopped := func() bool {
		select {
		case <-stopSend:
			return true
		default:
			return false
		}
	}

	readDone := make(chan readOutcome, 1)
	go func() {
		var (
			out       readOutcome
			cur       *incomingFile
			backBytes int64
			lastWait  string
		)
		setWait := func(reason string) {
			if p.OnWait != nil && reason != lastWait {
				lastWait = reason
				p.OnWait(reason)
			}
		}
		defer func() {
			stopSending()
			readDone <- out
		}()
		for {
			var m buildproto.WorkerMsg
			if err := buildproto.ReadFrame(conn, &m); err != nil {
				if errors.Is(err, io.EOF) {
					out.readErr = errors.New("build worker disconnected unexpectedly")
				} else {
					out.readErr = err
				}
				return
			}
			switch m.Type {
			case buildproto.MsgStatus:
				setWait(m.WaitReason)
			case buildproto.MsgNeedFull:
				setWait("")
				out.needFull = true
				return
			case buildproto.MsgOutput:
				setWait("")
				if p.OnOutput != nil && len(m.Data) > 0 {
					p.OnOutput(m.Data)
				}
			case buildproto.MsgSyncStart:
				// Begin receiving files changed during the build.
			case buildproto.MsgFileStart:
				if m.File == nil {
					continue
				}
				if len(out.backFiles) >= buildproto.MaxSyncOutFiles {
					out.res.SyncErr = "build changed more files than sync limit"
					cur = nil
					continue
				}
				ent := *m.File
				if !buildproto.IsSafeRelPath(ent.Path) {
					out.res.SyncErr = "build worker returned an unsafe path"
					cur = nil
					continue
				}
				if ent.Mode == "120000" {
					if err := buildproto.ValidateSymlinkTarget(ent.Path, ent.Target); err != nil {
						out.res.SyncErr = "build worker returned an escaping symlink"
						cur = nil
						continue
					}
					out.backFiles = append(out.backFiles, incomingFile{entry: ent})
					cur = nil
					continue
				}
				if ent.Mode != "100644" && ent.Mode != "100755" || ent.Size < 0 || ent.Size > buildproto.MaxSyncOutFileBytes {
					out.res.SyncErr = "build worker returned an oversized or invalid file"
					cur = nil
					continue
				}
				cur = &incomingFile{entry: ent, data: make([]byte, 0, min(ent.Size, buildproto.MaxChunkBytes))}
			case buildproto.MsgFileData:
				if cur == nil {
					continue
				}
				if len(m.Data) > buildproto.MaxChunkBytes {
					out.readErr = errors.New("build worker sent oversized chunk")
					return
				}
				backBytes += int64(len(m.Data))
				if int64(len(cur.data))+int64(len(m.Data)) > buildproto.MaxSyncOutFileBytes || backBytes > buildproto.MaxSyncOutTotal {
					out.res.SyncErr = "build output files exceed sync size limit"
					cur = nil
					continue
				}
				cur.data = append(cur.data, m.Data...)
			case buildproto.MsgFileEnd:
				if cur != nil {
					out.backFiles = append(out.backFiles, *cur)
					cur = nil
				}
			case buildproto.MsgSyncDelete:
				for _, rel := range m.Deleted {
					if len(out.backDel) >= buildproto.MaxDeletedFiles {
						break
					}
					if buildproto.IsSafeRelPath(rel) {
						out.backDel = append(out.backDel, rel)
					}
				}
			case buildproto.MsgError:
				setWait("")
				out.err = errors.New(m.Error)
				return
			case buildproto.MsgDone:
				setWait("")
				out.res.ExitCode = m.ExitCode
				out.res.DurationMS = m.DurationMS
				out.res.TimedOut = m.TimedOut
				out.res.Canceled = m.Canceled
				out.res.SetupRan = m.SetupRan
				out.res.SetupOK = m.SetupOK
				out.done = true
				return
			}
		}
	}()

	// Stream deletions and changed/added files from runner's bare repository.
	var (
		writeErr error
		localErr error
		stopped  bool
	)
	sendFrame := func(m buildproto.WorkerMsg) bool {
		if isSendStopped() {
			stopped = true
			return false
		}
		if err := writeFrame(m); err != nil {
			if isSendStopped() {
				stopped = true
			} else {
				writeErr = err
			}
			return false
		}
		return true
	}

	for i := 0; i < len(p.Deleted); i += 100 {
		end := min(i+100, len(p.Deleted))
		chunk := p.Deleted[i:end]
		if !sendFrame(buildproto.WorkerMsg{
			Type:    buildproto.MsgSyncDelete,
			ID:      p.ID,
			Deleted: chunk,
		}) {
			break
		}
		res.SentDeletes = append(res.SentDeletes, chunk...)
	}
	var br *repo.BlobReader
	if len(p.ToSend) > 0 && !stopped && writeErr == nil {
		br, localErr = rm.OpenBlobReader(ctx, p.RepoName)
		if localErr == nil {
			defer br.Close()
		}
	}
	var totalBytes int64
	if !stopped && writeErr == nil && localErr == nil {
	sendLoop:
		for _, ref := range p.ToSend {
			if isSendStopped() {
				stopped = true
				break
			}
			data, err := br.Read(ref.Entry.OID, buildproto.MaxSyncInFileBytes)
			if err != nil {
				if isSendStopped() {
					stopped = true
				} else {
					localErr = err
				}
				break
			}
			if ref.Entry.Mode == "120000" {
				target := string(data)
				if err := buildproto.ValidateSymlinkTarget(ref.Path, target); err != nil {
					continue
				}
				if !sendFrame(buildproto.WorkerMsg{
					Type: buildproto.MsgFileStart,
					ID:   p.ID,
					File: &buildproto.FileEntry{Path: ref.Path, Mode: "120000", Target: target},
				}) {
					break
				}
				res.SentFiles = append(res.SentFiles, ref)
				continue
			}
			totalBytes += int64(len(data))
			if totalBytes > buildproto.MaxSyncInTotal {
				localErr = errors.New("worktree exceeds build sync size limit")
				break
			}
			if !sendFrame(buildproto.WorkerMsg{
				Type: buildproto.MsgFileStart,
				ID:   p.ID,
				File: &buildproto.FileEntry{Path: ref.Path, Mode: ref.Entry.Mode, Size: int64(len(data))},
			}) {
				break
			}
			for off := 0; off < len(data); off += buildproto.MaxChunkBytes {
				end := min(off+buildproto.MaxChunkBytes, len(data))
				if !sendFrame(buildproto.WorkerMsg{
					Type: buildproto.MsgFileData,
					ID:   p.ID,
					Data: data[off:end],
				}) {
					break sendLoop
				}
			}
			if !sendFrame(buildproto.WorkerMsg{Type: buildproto.MsgFileEnd, ID: p.ID}) {
				break
			}
			res.SentFiles = append(res.SentFiles, ref)
		}
	}
	if br != nil {
		if err := br.Close(); err != nil && localErr == nil && writeErr == nil && !stopped {
			localErr = err
		}
	}
	if localErr == nil && writeErr == nil && !stopped {
		sendFrame(buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: p.ID})
	}

	if localErr != nil {
		if !isSendStopped() {
			_ = conn.Close()
		}
		out := <-readDone
		if out.needFull {
			res.NeedFull = true
			return res, nil
		}
		if out.err != nil {
			return res, out.err
		}
		return res, localErr
	}
	if writeErr != nil {
		if !isSendStopped() {
			_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		}
		out := <-readDone
		if out.needFull {
			res.NeedFull = true
			return res, nil
		}
		if out.err != nil {
			return res, out.err
		}
		if isSendStopped() && out.readErr != nil {
			return res, out.readErr
		}
		return res, writeErr
	}

	out := <-readDone
	if out.needFull {
		res.NeedFull = true
		return res, nil
	}
	if out.err != nil {
		return res, out.err
	}
	if out.readErr != nil {
		return res, out.readErr
	}
	res.ExitCode = out.res.ExitCode
	res.DurationMS = out.res.DurationMS
	res.TimedOut = out.res.TimedOut
	res.Canceled = out.res.Canceled
	res.SetupRan = out.res.SetupRan
	res.SetupOK = out.res.SetupOK
	res.SyncErr = out.res.SyncErr
	backFiles := out.backFiles
	backDel := out.backDel

	if !res.Canceled && !p.SkipSyncBack && (len(backFiles) > 0 || len(backDel) > 0) {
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
		_, nowEntries, err := rm.SnapshotWorktree(ctx, p.RepoName, p.WorkKey)
		if err != nil {
			res.SyncErr = "could not compare worktree before syncing back: " + err.Error()
			return res, nil
		}
		res.AppliedFiles = make(map[string]repo.TreeEntry, len(backFiles))
		for _, f := range backFiles {
			rel := f.entry.Path
			if ignored[rel] {
				continue
			}
			preEnt, preExists := p.PreEntries[rel]
			nowEnt, nowExists := nowEntries[rel]
			if (preExists && (!nowExists || nowEnt != preEnt)) || (!preExists && nowExists) {
				res.Conflicts = append(res.Conflicts, rel)
				res.DroppedBack = append(res.DroppedBack, rel)
				continue
			}
			if err := rm.WriteBuildFile(p.WorkKey, f.entry, f.data); err != nil {
				res.SyncErr = err.Error()
				res.DroppedBack = append(res.DroppedBack, rel)
				continue
			}
			var hashInput []byte
			if f.entry.Mode == "120000" {
				hashInput = []byte(f.entry.Target)
			} else {
				hashInput = f.data
			}
			oid, hErr := rm.HashBlob(p.RepoName, hashInput)
			if hErr != nil {
				res.SyncErr = hErr.Error()
				res.DroppedBack = append(res.DroppedBack, rel)
				continue
			}
			res.AppliedFiles[rel] = repo.TreeEntry{Mode: f.entry.Mode, OID: oid}
			res.SyncedBack++
		}
		for _, rel := range backDel {
			if ignored[rel] {
				continue
			}
			preEnt, preExists := p.PreEntries[rel]
			nowEnt, nowExists := nowEntries[rel]
			if !preExists {
				if nowExists {
					res.Conflicts = append(res.Conflicts, rel)
					res.DroppedBack = append(res.DroppedBack, rel)
				} else {
					res.AppliedDeletes = append(res.AppliedDeletes, rel)
				}
				continue
			}
			if nowExists && nowEnt != preEnt {
				res.Conflicts = append(res.Conflicts, rel)
				res.DroppedBack = append(res.DroppedBack, rel)
				continue
			}
			if nowExists {
				if err := rm.DeleteBuildPath(p.WorkKey, rel); err != nil {
					res.SyncErr = err.Error()
					res.DroppedBack = append(res.DroppedBack, rel)
					continue
				}
			}
			res.AppliedDeletes = append(res.AppliedDeletes, rel)
		}
	}
	return res, nil
}

// earlyReply reads the answer of a worker that stopped to listen before all files
// were sent: it wants a full sync, or it refused the build and says why.
func earlyReply(conn net.Conn, res *workerRunResult, err *error) bool {
	_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	defer func() { _ = conn.SetReadDeadline(time.Time{}) }()
	for range 16 {
		var m buildproto.WorkerMsg
		if buildproto.ReadFrame(conn, &m) != nil {
			return false
		}
		switch m.Type {
		case buildproto.MsgStatus:
			continue
		case buildproto.MsgNeedFull:
			res.NeedFull = true
			return true
		case buildproto.MsgError:
			if m.Error != "" {
				*err = errors.New(m.Error)
			}
			return false
		default:
			return false
		}
	}
	return false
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
