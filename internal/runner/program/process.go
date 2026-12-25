package program

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/webhook"
)

const (
	// DefaultMaxLineBytes caps a single JSON line read from a program.
	DefaultMaxLineBytes = 16 << 20
	// defaultStderrBytes keeps the tail of stderr for diagnostics without unbounded RAM.
	defaultStderrBytes = 16 << 10
	// defaultBodyBytes caps tool result bodies emitted as events.
	defaultBodyBytes = 16 << 10
	// defaultTitleBytes caps short event titles and detail lines.
	defaultTitleBytes = 240
	// defaultStopGrace is used when a context passed to Start is canceled.
	defaultStopGrace = 5 * time.Second
	// finishExitGrace bounds waiting for a program to exit after Finish closes stdin.
	finishExitGrace = 5 * time.Second
	// postKillDrain bounds waiting for stdout/stderr after SIGKILL and Wait,
	// in case an escaped grandchild (setsid) still holds a pipe open.
	postKillDrain = 500 * time.Millisecond
)

// ErrUnsupported is returned when running agent programs is not supported on this OS.
var ErrUnsupported = errors.New("running agent programs is not supported on this platform")

// ErrLineTooLong is returned when a program writes a line larger than the configured limit.
var ErrLineTooLong = errors.New("program output line exceeds maximum length")

// allowedBaseEnv lists the small baseline environment inherited by every program.
// Runner tokens, git tokens, and unrelated API keys are never inherited.
var allowedBaseEnv = []string{
	"PATH",
	"HOME",
	"LANG",
	"LC_ALL",
	"LC_CTYPE",
	"TERM",
	"TMPDIR",
	"USER",
	"LOGNAME",
}

// baseEnv builds the minimal environment for a child program and overlays extra entries.
// Entries without '=' are ignored; later values win for duplicate keys.
func baseEnv(extra []string) []string {
	return mergeEnv(envFromHost(allowedBaseEnv...), extra)
}

// envFromHost returns KEY=VALUE entries from the current environment for the named keys.
func envFromHost(names ...string) []string {
	var out []string
	for _, k := range names {
		if v, ok := os.LookupEnv(k); ok {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// mergeEnv combines environment slices, deduplicating by key (last value wins).
func mergeEnv(groups ...[]string) []string {
	idx := make(map[string]int)
	var out []string
	for _, g := range groups {
		for _, kv := range g {
			k, _, ok := strings.Cut(kv, "=")
			if !ok || k == "" {
				continue
			}
			if i, exists := idx[k]; exists {
				out[i] = kv
				continue
			}
			idx[k] = len(out)
			out = append(out, kv)
		}
	}
	return out
}

// Process manages one subprocess in its own process group (and outer bwrap PID
// namespace on Linux when launched through startProcessWithWall) with bounded pipes.
type Process struct {
	Stdin  *os.File
	Stdout *os.File
	Stderr *tailBuffer

	cmd    *exec.Cmd
	stderr *os.File
	pid    int

	walled   bool
	infoDone chan struct{}
	initPID  int // guarded by mu; namespace init PID reported by bwrap --info-fd

	exited   chan struct{}
	waitErr  error
	exitCode int
	reaping  bool
	reaped   bool
	waitOnce sync.Once

	mu         sync.Mutex
	stopOnce   sync.Once
	stopping   bool
	preDesc    []procEntry
	stopCancel context.CancelFunc
	stderrDone chan struct{}
	closeOnce  sync.Once
}

// StartProcess launches name with args in dir and env inside a new process group.
// Canceling ctx stops the whole process group with defaultStopGrace.
func StartProcess(ctx context.Context, name string, args []string, dir string, env []string) (*Process, error) {
	return startProcessCore(ctx, name, args, dir, env, nil)
}

// startProcessWithWall launches name inside the outer bubblewrap wall on Linux.
// On non-Linux platforms it behaves like StartProcess.
func startProcessWithWall(ctx context.Context, name string, args []string, dir string, env []string, wall *WallSpec) (*Process, error) {
	if wall != nil && wallEnabled() {
		w := *wall
		w.Env = env
		if w.WorkDir == "" && !w.CheckOnly {
			w.WorkDir = dir
		}
		return startProcessCore(ctx, name, args, dir, env, &w)
	}
	return startProcessCore(ctx, name, args, dir, env, nil)
}

func startProcessCore(ctx context.Context, name string, args []string, dir string, env []string, wall *WallSpec) (*Process, error) {
	if !platformSupported {
		return nil, ErrUnsupported
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var (
		execName    string
		execArgs    []string
		execDir     string
		execEnv     []string
		infoR       *os.File
		infoW       *os.File
		walled      bool
		wallCleanup func()
	)
	if wall != nil && wallEnabled() {
		bwrapPath, err := exec.LookPath("bwrap")
		if err != nil {
			return nil, errors.New("bubblewrap (bwrap) is required on Linux; install bwrap to run agent programs")
		}
		wallCfg, wallEnv, cleanup, err := prepareWallWithCleanup(*wall, name, args)
		if err != nil {
			return nil, err
		}
		wallCleanup = cleanup
		if wall.CheckOnly && dir != "" && wallCfg.Chdir == "" {
			wallCfg.Chdir = dir
		}
		infoR, infoW, err = os.Pipe()
		if err != nil {
			if wallCleanup != nil {
				wallCleanup()
			}
			return nil, err
		}
		wallCfg.InfoFD = 3
		execName = bwrapPath
		execArgs = BuildWallArgs(wallCfg)
		execDir = ""
		execEnv = wallEnv
		walled = true
	} else {
		execName = name
		execArgs = args
		execDir = dir
		execEnv = env
	}

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		closeFiles(infoR, infoW)
		if wallCleanup != nil {
			wallCleanup()
		}
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		closeFiles(infoR, infoW, stdinR, stdinW)
		if wallCleanup != nil {
			wallCleanup()
		}
		return nil, err
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		closeFiles(infoR, infoW, stdinR, stdinW, stdoutR, stdoutW)
		if wallCleanup != nil {
			wallCleanup()
		}
		return nil, err
	}

	cmd := exec.Command(execName, execArgs...)
	cmd.Dir = execDir
	cmd.Env = execEnv
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	if infoW != nil {
		cmd.ExtraFiles = []*os.File{infoW}
	}
	configureCmd(cmd)

	err = cmd.Start()
	// Close child ends in the parent regardless of Start outcome.
	closeFiles(stdinR, stdoutW, stderrW, infoW)
	if err != nil {
		closeFiles(infoR, stdinW, stdoutR, stderrR)
		if wallCleanup != nil {
			wallCleanup()
		}
		return nil, err
	}

	watchCtx, watchCancel := context.WithCancel(context.Background())
	p := &Process{
		Stdin:      stdinW,
		Stdout:     stdoutR,
		Stderr:     newTailBuffer(defaultStderrBytes),
		cmd:        cmd,
		stderr:     stderrR,
		pid:        cmd.Process.Pid,
		walled:     walled,
		exited:     make(chan struct{}),
		stderrDone: make(chan struct{}),
		stopCancel: watchCancel,
	}
	if infoR != nil {
		p.infoDone = make(chan struct{})
		go func() {
			defer close(p.infoDone)
			defer infoR.Close()
			childPID := readBwrapChildPID(infoR)
			if childPID > 0 {
				p.mu.Lock()
				p.initPID = childPID
				p.mu.Unlock()
			}
		}()
	}

	go func() {
		defer close(p.stderrDone)
		_, _ = io.Copy(p.Stderr, p.stderr)
		p.stderr.Close()
	}()

	go func() {
		// Wait without reaping so the kernel cannot reuse pid/pgid while we kill
		// any remaining children in the group (both on Stop and after normal exit).
		waitLeaderExit(p.pid)
		p.mu.Lock()
		if !p.reaping && !p.reaped {
			killTree(p.pid, p.preDesc)
			p.reaping = true
		}
		p.mu.Unlock()

		err := cmd.Wait()
		code := 0
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		p.mu.Lock()
		p.reaped = true
		p.waitErr = err
		p.exitCode = code
		p.mu.Unlock()
		if wallCleanup != nil {
			wallCleanup()
		}
		watchCancel()
		close(p.exited)
	}()

	// Stop the whole process group when the caller cancels ctx.
	go func() {
		select {
		case <-ctx.Done():
			p.Stop(defaultStopGrace)
		case <-watchCtx.Done():
		}
	}()

	return p, nil
}

func closeFiles(files ...*os.File) {
	for _, f := range files {
		if f != nil {
			_ = f.Close()
		}
	}
}

// Exited is closed once the leader process has been reaped.
func (p *Process) Exited() <-chan struct{} { return p.exited }

// ExitCode returns the exit code after Wait returns.
func (p *Process) ExitCode() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exitCode
}

// Stopping reports whether Stop has been requested.
func (p *Process) Stopping() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopping
}

// CloseStdin closes the child's stdin pipe safely (idempotent).
func (p *Process) CloseStdin() {
	p.closeOnce.Do(func() {
		_ = p.Stdin.Close()
	})
}

// Stop asks the entire process group (or the program inside the outer bwrap PID
// namespace on Linux) to exit, waits grace, then kills the group and any captured tree.
// If grace <= 0, the group is killed immediately. Even when the leader exits on SIGTERM,
// the exit goroutine kills the rest of the process group/tree before closing Exited.
func (p *Process) Stop(grace time.Duration) {
	p.stopOnce.Do(func() {
		p.mu.Lock()
		p.stopping = true
		canSignal := !p.reaping && !p.reaped
		if canSignal && !p.walled {
			// Hold p.mu so waitLeaderExit cannot reap p.pid or run killTree with an empty snapshot.
			p.preDesc = captureDescendants(p.pid)
		}
		p.mu.Unlock()

		p.CloseStdin()
		if !canSignal {
			return
		}

		if grace > 0 {
			timer := time.NewTimer(grace)
			if p.walled && p.infoDone != nil {
				// Wait for bwrap --info-fd so SIGTERM reaches the real program
				// inside the PID namespace rather than killing bwrap immediately.
				select {
				case <-p.infoDone:
				case <-p.exited:
					timer.Stop()
					return
				case <-timer.C:
					p.mu.Lock()
					if !p.reaping && !p.reaped {
						killTree(p.pid, p.preDesc)
					}
					p.mu.Unlock()
					return
				}
			}
			p.mu.Lock()
			initPID := p.initPID
			stillAlive := !p.reaping && !p.reaped
			if stillAlive {
				if p.walled {
					if !signalWallChildren(p.pid, initPID) {
						_ = signalGroup(p.pid, false)
					}
				} else {
					_ = signalGroup(p.pid, false)
				}
			}
			p.mu.Unlock()
			if !stillAlive {
				timer.Stop()
				return
			}
			select {
			case <-p.exited:
				timer.Stop()
				return
			case <-timer.C:
			}
		}

		// Hold p.mu across killTree so it cannot race past cmd.Wait() reaping p.pid.
		p.mu.Lock()
		if !p.reaping && !p.reaped {
			killTree(p.pid, p.preDesc)
		}
		p.mu.Unlock()
	})
}

// ReleasePipes closes stdout and stderr read ends if an escaped process (setsid) keeps them open.
func (p *Process) ReleasePipes() {
	_ = p.Stdout.Close()
	_ = p.stderr.Close()
}

// Wait waits for the leader process and bounds draining stderr on every exit,
// so a process that left the group (setsid) and still holds stderr cannot hang Wait.
func (p *Process) Wait() error {
	p.waitOnce.Do(func() {
		<-p.exited
		timer := time.NewTimer(postKillDrain)
		select {
		case <-p.stderrDone:
			timer.Stop()
		case <-timer.C:
			_ = p.stderr.Close()
			<-p.stderrDone
		}
		_ = p.Stdout.Close()
		p.CloseStdin()
	})
	return p.waitErr
}

// waitCloseAfterFinish waits for readDone after Finish closes stdin.
// If the program does not exit within grace, it calls beforeStop (so callers mark
// finishKilled before Stop triggers Wait), stops the process group, and drains
// stdout with a bounded wait, returning killed=true so callers keep Done instead of Stopped.
func waitCloseAfterFinish(ctx context.Context, proc *Process, readDone <-chan struct{}, grace time.Duration, beforeStop func()) (bool, error) {
	if grace <= 0 {
		grace = finishExitGrace
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-readDone:
		return false, nil
	case <-timer.C:
		if beforeStop != nil {
			beforeStop()
		}
		proc.Stop(grace)
		<-proc.Exited()
		drain := time.NewTimer(postKillDrain)
		select {
		case <-readDone:
			drain.Stop()
		case <-drain.C:
			proc.ReleasePipes()
			<-readDone
		}
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// runCommand runs a short helper command (such as --version or auth status) in its own
// process group with bounded output.
func runCommand(ctx context.Context, name string, args []string, env []string, maxOut int) (stdout, stderr string, exitCode int, err error) {
	return runCommandCore(ctx, name, args, env, maxOut, nil)
}

// runWallCommand runs a short helper command inside the outer bubblewrap wall on Linux.
func runWallCommand(ctx context.Context, wall WallSpec, name string, args []string, env []string, maxOut int) (stdout, stderr string, exitCode int, err error) {
	return runCommandCore(ctx, name, args, env, maxOut, &wall)
}

func runCommandCore(ctx context.Context, name string, args []string, env []string, maxOut int, wall *WallSpec) (stdout, stderr string, exitCode int, err error) {
	if !platformSupported {
		return "", "", -1, ErrUnsupported
	}
	p, err := startProcessWithWall(ctx, name, args, "", env, wall)
	if err != nil {
		return "", "", -1, err
	}
	p.CloseStdin()

	outBuf := newTailBuffer(maxOut)
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		_, _ = io.Copy(outBuf, p.Stdout)
	}()

	select {
	case <-p.Exited():
	case <-ctx.Done():
		p.Stop(0)
		<-p.Exited()
	}
	timer := time.NewTimer(postKillDrain)
	select {
	case <-outDone:
		timer.Stop()
	case <-timer.C:
		p.ReleasePipes()
		<-outDone
	}
	waitErr := p.Wait()
	return outBuf.String(), p.Stderr.String(), p.ExitCode(), waitErr
}

// readLines calls fn for each non-empty line in r, up to maxBytes per line.
// Unlike bufio.Scanner, it handles lines larger than 64 KiB cleanly without unbounded memory.
// A trailing line without '\n' is delivered on EOF.
func readLines(r io.Reader, maxBytes int, fn func(line []byte) error) error {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxLineBytes
	}
	br := bufio.NewReaderSize(r, min(64<<10, maxBytes))
	var long []byte
	for {
		part, err := br.ReadSlice('\n')
		if len(part) > 0 {
			if len(long)+len(part) > maxBytes {
				return fmt.Errorf("%w (limit %d bytes)", ErrLineTooLong, maxBytes)
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				long = append(long, part...)
				continue
			}
			line := part
			if len(long) > 0 {
				long = append(long, part...)
				line = long
				long = nil
			}
			line = trimLineEnd(line)
			if len(bytes.TrimSpace(line)) > 0 {
				if cbErr := fn(line); cbErr != nil {
					return cbErr
				}
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(long) > 0 {
				line := trimLineEnd(long)
				if len(bytes.TrimSpace(line)) > 0 {
					if cbErr := fn(line); cbErr != nil {
						return cbErr
					}
				}
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func trimLineEnd(b []byte) []byte {
	b = bytes.TrimSuffix(b, []byte{'\n'})
	b = bytes.TrimSuffix(b, []byte{'\r'})
	return b
}

// tailBuffer stores at most the last max bytes written to it.
type tailBuffer struct {
	mu   sync.Mutex
	max  int
	data []byte
}

func newTailBuffer(max int) *tailBuffer {
	if max <= 0 {
		max = defaultStderrBytes
	}
	return &tailBuffer{max: max}
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if n >= b.max {
		b.data = append(b.data[:0], p[n-b.max:]...)
		return n, nil
	}
	over := len(b.data) + n - b.max
	if over > 0 {
		copy(b.data, b.data[over:])
		b.data = b.data[:len(b.data)-over]
	}
	b.data = append(b.data, p...)
	return n, nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.data)
}

func validateSpec(spec Spec, needJobDir bool) error {
	if spec.Dir == "" {
		return errors.New("worktree directory is required")
	}
	if !filepath.IsAbs(spec.Dir) {
		return errors.New("worktree directory must be absolute")
	}
	if needJobDir {
		if spec.JobDir == "" {
			return errors.New("job directory is required")
		}
		if !filepath.IsAbs(spec.JobDir) {
			return errors.New("job directory must be absolute")
		}
	}
	return nil
}

// writeFilePrivate writes data to path with mode 0600, tightening mode if the file exists.
func writeFilePrivate(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// eventStream owns a session's Events channel so emit, stop, and close cannot
// race on send-after-close or deadlock when the consumer stops draining.
type eventStream struct {
	ch        chan Event
	abort     chan struct{}
	abortOnce sync.Once
	mu        sync.RWMutex
	closed    bool
}

func newEventStream(size int) *eventStream {
	return &eventStream{
		ch:    make(chan Event, size),
		abort: make(chan struct{}),
	}
}

func (e *eventStream) events() <-chan Event { return e.ch }

func (e *eventStream) emit(ev Event) bool {
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return false
	}
	select {
	case <-e.abort:
		return false
	default:
	}
	select {
	case e.ch <- ev:
		return true
	case <-e.abort:
		return false
	}
}

// stop unblocks waiting emitters without waiting on emitters or close.
func (e *eventStream) stop() {
	e.abortOnce.Do(func() { close(e.abort) })
}

// close stops waiting emitters, waits for in-flight emits to leave, and closes ch once.
func (e *eventStream) close() {
	e.stop()
	e.mu.Lock()
	if !e.closed {
		e.closed = true
		close(e.ch)
	}
	e.mu.Unlock()
}

func sanitizeLine(s string, maxBytes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if maxBytes <= 0 {
		maxBytes = defaultTitleBytes
	}
	return truncateBytes(s, maxBytes)
}

func truncateBytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// formatToolInput encodes a tool call's input as compact JSON (dropping empty/null values),
// redacts known secrets, and truncates to defaultBodyBytes.
func formatToolInput(raw json.RawMessage, secrets []string) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return ""
	}
	var buf bytes.Buffer
	s := string(trimmed)
	if json.Compact(&buf, trimmed) == nil {
		s = buf.String()
	}
	return truncateBytes(redactSecrets(s, secrets), defaultBodyBytes)
}

func redactSecret(s, secret string) string {
	if secret == "" || s == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "[redacted]")
}

func redactSecrets(s string, secrets []string) string {
	if s == "" || len(secrets) == 0 {
		return s
	}
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[redacted]")
		}
	}
	return s
}

func specSecrets(spec Spec) []string {
	var out []string
	if spec.Key != "" {
		out = append(out, spec.Key)
	}
	for _, srv := range spec.MCPServers {
		if srv.Key != "" && !slices.Contains(out, srv.Key) {
			out = append(out, srv.Key)
		}
	}
	if spec.BuildMCP != nil {
		if tok := spec.BuildMCP.Env["KURA_BUILD_JOB_TOKEN"]; tok != "" && !slices.Contains(out, tok) {
			out = append(out, tok)
		}
	}
	return out
}

func normalizeInternet(v string) string {
	switch v {
	case InternetDocs:
		return InternetDocs
	case InternetRead:
		return InternetRead
	case InternetOpen:
		return InternetOpen
	default:
		// Empty or unrecognized values fail closed.
		return InternetOff
	}
}

var externalMCPNameRe = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

func validExternalMCPName(name string) bool {
	return name != "kura" && externalMCPNameRe.MatchString(name)
}

func mcpEnvVarName(name string) string {
	return "KURA_MCP_KEY_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
}

func externalMCPServers(spec Spec) []MCPServer {
	if normalizeInternet(spec.Internet) == InternetOff || len(spec.MCPServers) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(spec.MCPServers))
	var out []MCPServer
	for _, srv := range spec.MCPServers {
		if !validExternalMCPName(srv.Name) || seen[srv.Name] {
			continue
		}
		u, err := url.Parse(srv.URL)
		if err != nil || u.Scheme != "https" {
			continue
		}
		if webhook.CheckURL(srv.URL, false) != nil {
			continue
		}
		seen[srv.Name] = true
		out = append(out, srv)
	}
	return out
}

// isBlockedFetchURL reports whether raw targets localhost or a loopback/private/link-local/reserved IP.
func isBlockedFetchURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return webhook.IsBlockedIP(ip)
	}
	return false
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

func mcpHost(rawURL string) string {
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func usageSlice(totals map[usageKey]Usage) []Usage {
	if len(totals) == 0 {
		return nil
	}
	out := make([]Usage, 0, len(totals))
	for _, u := range totals {
		if u.Input == 0 && u.CacheWrite == 0 && u.CacheRead == 0 && u.Output == 0 {
			continue
		}
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b Usage) int {
		if c := strings.Compare(a.Model, b.Model); c != 0 {
			return c
		}
		switch {
		case a.Helper == b.Helper:
			return 0
		case !a.Helper:
			return -1
		default:
			return 1
		}
	})
	if len(out) == 0 {
		return nil
	}
	return out
}

type usageKey struct {
	model  string
	helper bool
}

// classifyText maps explicit error text to SignedOut or Limit when structured codes are absent.
// It stays conservative so generic failures and numbers like "1429 tests" remain Failed.
// Call this only on errors from the program itself, never on tool output.
func classifyText(msg string) Outcome {
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "not logged in"),
		strings.Contains(low, "please run /login"),
		strings.Contains(low, "authentication_failed"),
		strings.Contains(low, "invalid api key"),
		strings.Contains(low, "login required"),
		strings.Contains(low, "not authenticated"),
		strings.Contains(low, "401 unauthorized"),
		strings.Contains(low, "status 401"),
		strings.Contains(low, "http 401"):
		return SignedOut
	case strings.Contains(low, "usage limit"),
		strings.Contains(low, "rate limit"),
		strings.Contains(low, "rate_limit"),
		strings.Contains(low, "rate_limit_error"),
		strings.Contains(low, "quota exceeded"),
		strings.Contains(low, "limit reached"),
		strings.Contains(low, "hit your limit"),
		strings.Contains(low, "credits depleted"),
		strings.Contains(low, "spend limit"),
		strings.Contains(low, "resource_exhausted"),
		strings.Contains(low, "resource exhausted"),
		strings.Contains(low, "freeusagelimiterror"),
		strings.Contains(low, "gousagelimiterror"),
		strings.Contains(low, "status 429"),
		strings.Contains(low, "http 429"),
		strings.Contains(low, "429 too many"):
		return Limit
	default:
		return Failed
	}
}

// isSessionFullText reports whether a program error message or code indicates
// the session exceeded the model's context window. Call only on program errors,
// never on tool output.
func isSessionFullText(msg string) bool {
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "prompt is too long"),
		strings.Contains(low, "prompt_too_long"),
		strings.Contains(low, "context_length_exceeded"),
		strings.Contains(low, "context_window_exceeded"),
		strings.Contains(low, "context window exceeded"),
		strings.Contains(low, "contextwindowexceeded"),
		strings.Contains(low, "maximum context length"),
		strings.Contains(low, "input is too long"),
		strings.Contains(low, "input token count exceeds"),
		strings.Contains(low, "exceeds the maximum number of tokens"),
		strings.Contains(low, "exceeds the context window"):
		return true
	default:
		return false
	}
}
