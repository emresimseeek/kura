package program

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
)

var errOpenCodeOwnHome = errors.New("a job on text from outside does not run with OpenCode, which keeps the sign-in and the transcripts of all jobs in one database; give the agent another program")

const (
	agyDefaultBin      = "agy"
	openCodeDefaultBin = "opencode"
	acpCheckTimeout    = 10 * time.Second
	acpRPCTimeout      = 30 * time.Second
	acpProtocolVersion = 1
	acpMCPServerName   = "kura"
)

// AntigravityCLI runs the unmodified Antigravity CLI through `agy acp`.
//
// Isolation and limits:
//   - Launched with `--stdio --process-per-session --disable-telemetry
//     --include-default-customizations=false --sandbox`.
//   - Kura and enabled external documentation MCP servers are passed only in `session/new` (or
//     resume/load) `mcpServers`: as HTTP when `initialize` advertises `mcpCapabilities.http`,
//     otherwise through the `kura mcp` stdio bridge. Keys are never placed on argv or written
//     to disk.
//   - Permission requests are answered by rule: allowed inside Dir and for Kura (plus
//     configured external MCP servers when Spec.Internet is not "off"); fetch and web search
//     are refused when Spec.Internet is "off"; "docs" allows web search while refusing fetch;
//     "read" and "open" allow both (with fetch URLs to localhost, private, and link-local
//     hosts refused in "read" mode).
//   - If `session/new`, `session/resume`, or `session/load` fails (non-auth) while external MCP
//     servers are present, the adapter retries with Kura only and emits a notice step.
//   - Send while a turn runs sends a concurrent `session/prompt` to steer (now=true).
//
// What Antigravity ACP cannot restrict or was not verified live here (machine signed out):
//   - Whether `--include-default-customizations=false` suppresses ~/.gemini/config/mcp_config.json
//     and <worktree>/.agents/mcp_config.json was not verified live.
//   - `agy acp --help` has no flag for a per-host network allowlist or toggling open network;
//     `--sandbox` is always enabled.
//   - `_meta.antigravity.turnUsage` shape is unverified; only standard ACP per-turn
//     `result.usage` is read (and `session/load` replays are suppressed). Live resumed
//     `agy acp` 1.6.4 usage behavior was not verified while signed out.
//
// Agents do not commit; the runner commits after each turn using its own git folder and index.
type AntigravityCLI struct {
	// Binary overrides the executable name or path (defaults to "agy").
	Binary string
	// MaxLineBytes caps a single stdout JSON-RPC line (defaults to DefaultMaxLineBytes).
	MaxLineBytes int
	extraEnv     []string
	finishGrace  time.Duration
	bridgeBinary string
}

var _ Program = (*AntigravityCLI)(nil)

// Name returns the program name used in Kura.
func (a *AntigravityCLI) Name() string { return Antigravity }

func (a *AntigravityCLI) bin() string {
	if a != nil && a.Binary != "" {
		return a.Binary
	}
	return agyDefaultBin
}

func (a *AntigravityCLI) maxLineBytes() int {
	if a != nil && a.MaxLineBytes > 0 {
		return a.MaxLineBytes
	}
	return DefaultMaxLineBytes
}

// Check inspects the installed agy binary and sign-in status without using tokens.
func (a *AntigravityCLI) Check(ctx context.Context) (Status, error) {
	if !platformSupported {
		return Status{Detail: ErrUnsupported.Error()}, nil
	}
	path, err := exec.LookPath(a.bin())
	if err != nil {
		return Status{Detail: "agy is not installed"}, nil
	}
	if hint := hiddenNodeManagerHint(Antigravity, path, os.Getenv("HOME")); hint != "" {
		return Status{Detail: hint}, nil
	}
	if wallEnabled() {
		probe, ok := probeFromContext(ctx)
		if !ok {
			probe = CheckSandbox(ctx)
		}
		if !probe.OK {
			return Status{Version: "installed", Detail: "sandbox unavailable"}, nil
		}
	}
	checkCtx, cancel := context.WithTimeout(ctx, acpCheckTimeout)
	defer cancel()

	env := baseEnv(mergeEnv(a.extraEnv, []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"}))
	wall := WallSpec{
		Program:   Antigravity,
		RunnerDir: runnerDirFromContext(ctx),
		Binary:    path,
		CheckOnly: true,
	}
	verOut, _, verCode, verErr := runWallCommand(checkCtx, wall, path, []string{"--version"}, env, 4<<10)
	if verErr != nil && verCode == -1 {
		return Status{}, verErr
	}
	ver := sanitizeLine(firstLine(verOut), 120)
	if ver == "" {
		ver = "installed"
	}

	_, _, loginCode, loginErr := runWallCommand(checkCtx, wall, path, []string{"login", "--status"}, env, 4<<10)
	if checkCtx.Err() != nil {
		return Status{Version: ver}, checkCtx.Err()
	}
	if loginErr == nil && loginCode == 0 {
		var models []Model
		if out, _, code, err := runWallCommand(checkCtx, wall, path, []string{"models"}, env, modelListMaxBytes); err == nil && code == 0 {
			models = parseAgyModels(out)
		}
		return Status{Version: ver, SignedIn: true, Models: models}, nil
	}
	return Status{Version: ver, SignedIn: false, Detail: "run agy login"}, nil
}

// Start launches `agy acp` and sends spec.Prompt when non-empty.
func (a *AntigravityCLI) Start(ctx context.Context, spec Spec) (Session, error) {
	return startACP(ctx, spec, acpConfig{
		name:         Antigravity,
		binary:       a.bin(),
		maxLineBytes: a.maxLineBytes(),
		finishGrace:  a.finishGrace,
		args: []string{
			"acp",
			"--stdio",
			"--process-per-session",
			"--disable-telemetry",
			"--include-default-customizations=false",
			"--sandbox",
		},
		env:          baseEnv(mergeEnv(spec.Env, []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"})),
		steer:        true,
		bridgeBinary: a.bridgeBinary,
		buildWaitSec: "120", // Return before Antigravity's 180s MCP tool timeout.
	})
}

// OpenCodeCLI runs the unmodified OpenCode CLI through `opencode acp`.
//
// Isolation and limits:
//   - `OPENCODE_DISABLE_PROJECT_CONFIG=1` skips repo opencode.json, opencode.jsonc, and .opencode/.
//   - Before starting `opencode acp`, `opencode debug config --standalone` discovers existing
//     user MCP server names; every one is disabled via in-memory `OPENCODE_CONFIG_CONTENT`
//     (verified on v2.6.7: `opencode mcp list --standalone` reports no configured servers).
//   - Kura and enabled external documentation MCP servers are passed only in `session/new` (or
//     resume/load) `mcpServers`: as HTTP when `initialize` advertises `mcpCapabilities.http`,
//     otherwise through the `kura mcp` stdio bridge (v2.6.7 does not expand `{env:VAR}` there,
//     so headers travel on stdin or bridge env, never on argv or in a file). Mutating Kura
//     tools run without prompting (verified on v2.6.7).
//   - `OPENCODE_CONFIG_CONTENT` sets `external_directory: deny`; when Spec.Internet is "off" it
//     also sets `webfetch: deny`, `websearch: deny`, and `"websearch": false`; when "docs" it
//     sets `webfetch: deny` while keeping websearch enabled.
//   - If `session/new`, `session/resume`, or `session/load` fails (non-auth) while external MCP
//     servers are present, the adapter retries with Kura only and emits a notice step.
//   - Send while a turn runs queues messages in FIFO order and returns now=false; any items
//     still queued when Finish, Stop, or an error ends the session are returned in Result.Undelivered.
//
// What OpenCode ACP cannot restrict here:
//   - OpenCode has no inner OS sandbox for shell (`execute`) commands: on Linux the runner
//     wraps OpenCode in an outer bubblewrap wall hiding the runner folder, other programs'
//     sign-in files, other projects' sessions (except shared opencode.db), and host secrets,
//     while the container isolates commands and outbound network.
//   - OpenCode cannot enforce localhost/private/link-local blocks inside `webfetch` beyond ACP
//     permission prompts (DNS rebinding and redirects are not filtered).
//   - OpenCode ACP advertises no system-prompt field on `session/new`, so Spec.Instructions is
//     prepended to the initial prompt when starting a new session.
//   - OpenCode's own `usage_update` reports context occupancy, not cumulative tokens; only
//     standard ACP `result.usage` from `session/prompt` is counted. In v2.6.7 docs, that
//     usage sums only the prompt's model calls in this session (not earlier resumed turns)
//     and excludes child sessions; `session/load` replays are suppressed.
//
// Agents do not commit; the runner commits after each turn using its own git folder and index.
type OpenCodeCLI struct {
	// Binary overrides the executable name or path (defaults to "opencode").
	Binary string
	// MaxLineBytes caps a single stdout JSON-RPC line (defaults to DefaultMaxLineBytes).
	MaxLineBytes int
	extraEnv     []string
	finishGrace  time.Duration
	bridgeBinary string
}

var _ Program = (*OpenCodeCLI)(nil)

// Name returns the program name used in Kura.
func (o *OpenCodeCLI) Name() string { return OpenCode }

func (o *OpenCodeCLI) bin() string {
	if o != nil && o.Binary != "" {
		return o.Binary
	}
	return openCodeDefaultBin
}

func (o *OpenCodeCLI) maxLineBytes() int {
	if o != nil && o.MaxLineBytes > 0 {
		return o.MaxLineBytes
	}
	return DefaultMaxLineBytes
}

func openCodeEnv(extra []string) []string {
	xdg := envFromHost("XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME")
	return baseEnv(mergeEnv(xdg, extra, []string{"OPENCODE_DISABLE_PROJECT_CONFIG=1", "OPENCODE_DISABLE_AUTOUPDATE=1"}))
}

// Check inspects the installed OpenCode binary and sign-in status without using tokens.
// Uses --standalone so it does not collide with an existing background service port.
func (o *OpenCodeCLI) Check(ctx context.Context) (Status, error) {
	if !platformSupported {
		return Status{Detail: ErrUnsupported.Error()}, nil
	}
	path, err := exec.LookPath(o.bin())
	if err != nil {
		return Status{Detail: "opencode is not installed"}, nil
	}
	if hint := hiddenNodeManagerHint(OpenCode, path, os.Getenv("HOME")); hint != "" {
		return Status{Detail: hint}, nil
	}
	if wallEnabled() {
		probe, ok := probeFromContext(ctx)
		if !ok {
			probe = CheckSandbox(ctx)
		}
		if !probe.OK {
			return Status{Version: "installed", Detail: "sandbox unavailable"}, nil
		}
	}
	checkCtx, cancel := context.WithTimeout(ctx, acpCheckTimeout)
	defer cancel()

	env := openCodeEnv(o.extraEnv)
	wall := WallSpec{
		Program:   OpenCode,
		RunnerDir: runnerDirFromContext(ctx),
		Binary:    path,
		CheckOnly: true,
	}
	verOut, _, verCode, verErr := runWallCommand(checkCtx, wall, path, []string{"--version"}, env, 4<<10)
	if verErr != nil && verCode == -1 {
		return Status{}, verErr
	}
	ver := sanitizeLine(firstLine(verOut), 120)
	if ver == "" {
		ver = "installed"
	}

	authOut, _, authCode, authErr := runWallCommand(checkCtx, wall, path, []string{"auth", "list", "--standalone"}, env, 16<<10)
	if checkCtx.Err() != nil {
		return Status{Version: ver}, checkCtx.Err()
	}
	trimmed := strings.TrimSpace(authOut)
	if authErr == nil && authCode == 0 && trimmed != "" && !strings.Contains(strings.ToLower(trimmed), "no authenticated") {
		var models []Model
		if out, _, code, err := runWallCommand(checkCtx, wall, path, []string{"models", "--standalone"}, env, modelListMaxBytes); err == nil && code == 0 {
			models = parseOpenCodeModels(out)
		}
		return Status{Version: ver, SignedIn: true, Models: models}, nil
	}
	return Status{Version: ver, SignedIn: false, Detail: "run opencode auth login"}, nil
}

// Start disables existing user MCP servers via OPENCODE_CONFIG_CONTENT, launches `opencode acp`,
// and sends spec.Prompt when non-empty.
func (o *OpenCodeCLI) Start(ctx context.Context, spec Spec) (Session, error) {
	// The server hands no such job to OpenCode. The runner holds to that itself.
	if buildproto.IsOwnHomeID(spec.ProjectID) {
		return nil, errOpenCodeOwnHome
	}
	if !platformSupported {
		return nil, ErrUnsupported
	}
	if err := validateSpec(spec, false); err != nil {
		return nil, err
	}
	binPath, err := exec.LookPath(o.bin())
	if err != nil {
		return nil, err
	}

	base := openCodeEnv(spec.Env)
	content, err := buildOpenCodeConfigContent(ctx, binPath, base, spec.Internet, spec.RunnerDir, spec.ProjectID, spec.JobDir)
	if err != nil {
		return nil, err
	}
	env := mergeEnv(base, []string{"OPENCODE_CONFIG_CONTENT=" + content})
	return startACP(ctx, spec, acpConfig{
		name:         OpenCode,
		binary:       binPath,
		maxLineBytes: o.maxLineBytes(),
		finishGrace:  o.finishGrace,
		args:         []string{"acp"},
		env:          env,
		steer:        false,
		bridgeBinary: o.bridgeBinary,
		buildWaitSec: "20", // Return before OpenCode's 30s default MCP tool timeout.
	})
}

func buildOpenCodeConfigContent(ctx context.Context, binPath string, env []string, internet, runnerDir, projectID, jobDir string) (string, error) {
	cfgCtx, cancel := context.WithTimeout(ctx, acpCheckTimeout)
	defer cancel()
	args := []string{"debug", "config", "--standalone"}
	wall := WallSpec{
		Program:   OpenCode,
		RunnerDir: runnerDir,
		ProjectID: projectID,
		JobDir:    jobDir,
		Binary:    binPath,
		CheckOnly: true,
	}
	out, stderr, code, err := runWallCommand(cfgCtx, wall, binPath, args, env, 2<<20)
	if err != nil || code != 0 {
		detail := firstLine(stderr)
		if detail == "" && err != nil {
			detail = err.Error()
		}
		return "", fmt.Errorf("opencode debug config failed: %s", sanitizeLine(detail, 160))
	}
	var docs []struct {
		Info struct {
			MCP struct {
				Servers map[string]json.RawMessage `json:"servers"`
			} `json:"mcp"`
		} `json:"info"`
	}
	if err := json.Unmarshal([]byte(out), &docs); err != nil {
		return "", fmt.Errorf("parse opencode debug config: %w", err)
	}
	disabled := map[string]any{}
	for _, d := range docs {
		for name := range d.Info.MCP.Servers {
			disabled[name] = map[string]any{"disabled": true}
		}
	}
	perms := []map[string]any{
		{"action": "external_directory", "resource": "*", "effect": "deny"},
	}
	cfg := map[string]any{
		"permissions": perms,
	}
	switch normalizeInternet(internet) {
	case InternetOff:
		perms = append(perms,
			map[string]any{"action": "webfetch", "resource": "*", "effect": "deny"},
			map[string]any{"action": "websearch", "resource": "*", "effect": "deny"},
		)
		cfg["permissions"] = perms
		cfg["websearch"] = false
	case InternetDocs:
		perms = append(perms,
			map[string]any{"action": "webfetch", "resource": "*", "effect": "deny"},
		)
		cfg["permissions"] = perms
	}
	if len(disabled) > 0 {
		cfg["mcp"] = map[string]any{"servers": disabled}
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

type acpConfig struct {
	name         string
	binary       string
	args         []string
	env          []string
	maxLineBytes int
	finishGrace  time.Duration
	steer        bool
	bridgeBinary string
	buildWaitSec string
}

func startACP(ctx context.Context, spec Spec, cfg acpConfig) (Session, error) {
	if !platformSupported {
		return nil, ErrUnsupported
	}
	if err := validateSpec(spec, false); err != nil {
		return nil, err
	}
	binPath, err := exec.LookPath(cfg.binary)
	if err != nil {
		return nil, err
	}
	roFiles := slices.Clone(spec.ReadOnlyFiles)
	rwFiles := slices.Clone(spec.ReadWriteFiles)
	if spec.BuildMCP != nil {
		if spec.BuildMCP.Command != "" {
			roFiles = appendUnique(roFiles, spec.BuildMCP.Command)
		}
		if sock := spec.BuildMCP.Env["KURA_BUILD_JOB_SOCKET"]; sock != "" {
			rwFiles = appendUnique(rwFiles, sock)
		}
	}
	if cfg.bridgeBinary != "" {
		roFiles = appendUnique(roFiles, cfg.bridgeBinary)
	} else if exe, exeErr := os.Executable(); exeErr == nil {
		roFiles = appendUnique(roFiles, exe)
	}
	wall := &WallSpec{
		Program:        cfg.name,
		RunnerDir:      spec.RunnerDir,
		ProjectID:      spec.ProjectID,
		WorkDir:        spec.Dir,
		JobDir:         spec.JobDir,
		BareRepoDir:    spec.BareRepoDir,
		Binary:         binPath,
		ReadOnlyFiles:  roFiles,
		ReadWriteFiles: rwFiles,
	}
	proc, err := startProcessWithWall(ctx, binPath, cfg.args, spec.Dir, cfg.env, wall)
	if err != nil {
		return nil, err
	}

	s := &acpSession{
		cfg:          cfg,
		proc:         proc,
		ctx:          ctx,
		spec:         spec,
		internet:     normalizeInternet(spec.Internet),
		extMCP:       externalMCPServers(spec),
		secrets:      specSecrets(spec),
		maxLineBytes: cfg.maxLineBytes,
		workDir:      resolveCanonicalDir(spec.Dir),
		events:       newEventStream(128),
		readDone:     make(chan struct{}),
		turnChanged:  make(chan struct{}, 1),
		toolNames:    make(map[string]string),
		toolStarts:   make(map[string]time.Time),
		toolCalls:    make(map[string]acpToolCall),
		usageByModel: make(map[usageKey]Usage),
	}
	s.rpc = newRPCClient(proc.Stdin, true, s.onNotify, s.onRequest)
	go s.readLoop()

	if err := s.handshake(ctx); err != nil {
		s.Stop(0)
		_ = s.Wait()
		return nil, err
	}
	return s, nil
}

type acpConfigOption struct {
	ID           string `json:"id"`
	Category     string `json:"category"`
	CurrentValue string `json:"currentValue"`
}

type acpSession struct {
	cfg           acpConfig
	proc          *Process
	ctx           context.Context
	spec          Spec
	internet      string
	extMCP        []MCPServer
	secrets       []string
	allowedExtMCP map[string]bool
	maxLineBytes  int
	workDir       string
	rpc           *rpcClient

	id              atomic.Value // string
	suppressUpdates atomic.Bool
	events          *eventStream
	readDone        chan struct{}
	turnChanged     chan struct{}
	promptsWG       sync.WaitGroup

	// sendMu serializes activePrompts, queue, and finished.
	// stopping is atomic so Stop never blocks on sendMu.
	sendMu        sync.Mutex
	finished      bool
	finishKilled  atomic.Bool
	stopping      atomic.Bool
	activePrompts int
	queue         []string

	mu                 sync.Mutex
	signedOutEarly     bool
	currentModel       string
	usageByModel       map[usageKey]Usage
	lastErrOutcome     Outcome
	lastErrDetail      string
	lastErrUntil       time.Time
	lastErrSessionFull bool
	readErr            error
	toolNames          map[string]string
	toolStarts         map[string]time.Time
	toolCalls          map[string]acpToolCall

	waitOnce sync.Once
	result   Result
}

func (s *acpSession) ID() string {
	v, _ := s.id.Load().(string)
	return v
}

func (s *acpSession) Events() <-chan Event { return s.events.events() }

func (s *acpSession) signalTurnChanged() {
	select {
	case s.turnChanged <- struct{}{}:
	default:
	}
}

func (s *acpSession) handshake(ctx context.Context) error {
	initCtx, cancel := context.WithTimeout(ctx, acpRPCTimeout)
	defer cancel()

	var initResp struct {
		AgentCapabilities struct {
			LoadSession     bool `json:"loadSession"`
			MCPCapabilities struct {
				HTTP bool `json:"http"`
				SSE  bool `json:"sse"`
			} `json:"mcpCapabilities"`
			SessionCapabilities struct {
				Resume json.RawMessage `json:"resume"`
			} `json:"sessionCapabilities"`
			Meta struct {
				Antigravity struct {
					SystemPrompt struct {
						Append bool `json:"append"`
					} `json:"systemPrompt"`
				} `json:"antigravity"`
			} `json:"_meta"`
		} `json:"agentCapabilities"`
	}
	err := s.rpc.call(initCtx, "initialize", map[string]any{
		"protocolVersion": acpProtocolVersion,
		"clientInfo": map[string]any{
			"name":    "kura-runner",
			"version": "0.1.0",
		},
		"clientCapabilities": map[string]any{
			"fs": map[string]any{
				"readTextFile":  false,
				"writeTextFile": false,
			},
			"terminal": false,
		},
	}, &initResp)
	if err != nil {
		return fmt.Errorf("%s initialize: %w", s.cfg.name, err)
	}

	useHTTP := initResp.AgentCapabilities.MCPCapabilities.HTTP
	bridgeBin := s.cfg.bridgeBinary
	if !useHTTP && bridgeBin == "" {
		if exe, exeErr := os.Executable(); exeErr == nil {
			bridgeBin = exe
		}
	}
	baseMCP := buildACPMCPServers(s.spec, nil, useHTTP, bridgeBin, s.cfg.buildWaitSec)
	allMCP := buildACPMCPServers(s.spec, s.extMCP, useHTTP, bridgeBin, s.cfg.buildWaitSec)
	if !useHTTP && bridgeBin == "" && s.spec.MCPURL != "" {
		return fmt.Errorf("%s does not support HTTP MCP and runner executable could not be resolved for stdio bridge", s.cfg.name)
	}
	allowedExt := make(map[string]bool, len(s.extMCP))
	for _, srv := range s.extMCP {
		allowedExt[srv.Name] = true
	}
	s.mu.Lock()
	s.allowedExtMCP = allowedExt
	s.mu.Unlock()

	hasSysAppend := initResp.AgentCapabilities.Meta.Antigravity.SystemPrompt.Append
	params := map[string]any{
		"cwd":        s.spec.Dir,
		"mcpServers": allMCP,
	}
	if s.spec.Instructions != "" && hasSysAppend {
		params["_meta"] = map[string]any{
			"antigravity": map[string]any{
				"systemPrompt": map[string]any{"append": s.spec.Instructions},
			},
		}
	}

	method := "session/new"
	if s.spec.Resume != "" {
		switch {
		case len(initResp.AgentCapabilities.SessionCapabilities.Resume) > 0:
			method = "session/resume"
		case initResp.AgentCapabilities.LoadSession:
			method = "session/load"
			s.suppressUpdates.Store(true)
			defer s.suppressUpdates.Store(false)
		default:
			return fmt.Errorf("%s does not support resuming sessions", s.cfg.name)
		}
		params["sessionId"] = s.spec.Resume
	}

	var sessResp struct {
		SessionID     string            `json:"sessionId"`
		ConfigOptions []acpConfigOption `json:"configOptions"`
	}
	if err := s.rpc.call(initCtx, method, params, &sessResp); err != nil {
		if classifyACPError(err) == SignedOut {
			s.mu.Lock()
			s.signedOutEarly = true
			s.lastErrOutcome = SignedOut
			s.lastErrDetail = authDetail(s.cfg.name)
			s.mu.Unlock()
			s.rpc.close(err)
			s.proc.Stop(defaultStopGrace)
			return nil
		}
		if len(s.extMCP) > 0 && ctx.Err() == nil {
			params["mcpServers"] = baseMCP
			retryCtx, retryCancel := context.WithTimeout(ctx, acpRPCTimeout)
			retryErr := s.rpc.call(retryCtx, method, params, &sessResp)
			retryCancel()
			if retryErr != nil {
				if classifyACPError(retryErr) == SignedOut {
					s.mu.Lock()
					s.signedOutEarly = true
					s.lastErrOutcome = SignedOut
					s.lastErrDetail = authDetail(s.cfg.name)
					s.mu.Unlock()
					s.rpc.close(retryErr)
					s.proc.Stop(defaultStopGrace)
					return nil
				}
				if isKuraMCPError(retryErr) {
					return fmt.Errorf("%w: %s %s: %v", ErrKuraMCPUnreachable, s.cfg.name, method, retryErr)
				}
				return fmt.Errorf("%s %s: %w", s.cfg.name, method, retryErr)
			}
			s.mu.Lock()
			s.allowedExtMCP = nil
			s.mu.Unlock()
			s.events.emit(Event{
				Kind:   Notice,
				Title:  "External MCP servers skipped",
				Body:   redactSecrets(sanitizeLine(err.Error(), defaultTitleBytes), s.secrets),
				Failed: true,
			})
		} else {
			if isKuraMCPError(err) {
				return fmt.Errorf("%w: %s %s: %v", ErrKuraMCPUnreachable, s.cfg.name, method, err)
			}
			return fmt.Errorf("%s %s: %w", s.cfg.name, method, err)
		}
	}
	s.suppressUpdates.Store(false)

	sid := sessResp.SessionID
	if sid == "" {
		sid = s.spec.Resume
	}
	if sid == "" {
		return fmt.Errorf("%s %s returned empty session id", s.cfg.name, method)
	}
	s.id.Store(sid)

	if err := s.applyConfigOptions(initCtx, sid, sessResp.ConfigOptions); err != nil {
		return err
	}

	if s.spec.Prompt != "" {
		first := s.spec.Prompt
		if s.spec.Instructions != "" && !hasSysAppend && s.spec.Resume == "" {
			first = s.spec.Instructions + "\n\n" + first
		}
		s.sendMu.Lock()
		err := s.launchPromptLocked(sid, first, nil)
		s.sendMu.Unlock()
		if err != nil {
			return fmt.Errorf("%s session/prompt: %w", s.cfg.name, err)
		}
	}
	return nil
}

func buildACPMCPServers(spec Spec, ext []MCPServer, useHTTP bool, bridgeBin, buildWaitSec string) []map[string]any {
	out := []map[string]any{}
	add := func(name, endpoint, key string) {
		if useHTTP {
			srv := map[string]any{
				"type": "http",
				"name": name,
				"url":  endpoint,
			}
			if key != "" {
				srv["headers"] = []map[string]string{
					{"name": "Authorization", "value": "Bearer " + key},
				}
			}
			out = append(out, srv)
			return
		}
		if bridgeBin == "" {
			return
		}
		env := []map[string]string{
			{"name": "KURA_MCP_URL", "value": endpoint},
		}
		if key != "" {
			env = append(env, map[string]string{"name": "KURA_API_KEY", "value": key})
		}
		out = append(out, map[string]any{
			"name":    name,
			"command": bridgeBin,
			"args":    []string{"mcp"},
			"env":     env,
		})
	}
	if spec.MCPURL != "" {
		add(acpMCPServerName, spec.MCPURL, spec.Key)
	}
	for _, srv := range ext {
		add(srv.Name, srv.URL, srv.Key)
	}
	if spec.BuildMCP != nil && spec.BuildMCP.Name != "" && spec.BuildMCP.Command != "" {
		env := make([]map[string]string, 0, len(spec.BuildMCP.Env)+1)
		hasWait := false
		for k, v := range spec.BuildMCP.Env {
			if k == "KURA_BUILD_WAIT_SEC" {
				hasWait = true
			}
			env = append(env, map[string]string{"name": k, "value": v})
		}
		if !hasWait && buildWaitSec != "" {
			env = append(env, map[string]string{"name": "KURA_BUILD_WAIT_SEC", "value": buildWaitSec})
		}
		out = append(out, map[string]any{
			"name":    spec.BuildMCP.Name,
			"command": spec.BuildMCP.Command,
			"args":    spec.BuildMCP.Args,
			"env":     env,
		})
	}
	return out
}

func (s *acpSession) applyConfigOptions(ctx context.Context, sid string, opts []acpConfigOption) error {
	var modelID, effortID string
	for _, opt := range opts {
		switch {
		case opt.Category == "model" || opt.ID == "model":
			modelID = opt.ID
			if opt.CurrentValue != "" {
				s.mu.Lock()
				s.currentModel = opt.CurrentValue
				s.mu.Unlock()
			}
		case opt.Category == "thought_level" || opt.ID == "thought_level" || opt.ID == "effort":
			effortID = opt.ID
		}
	}
	if s.spec.Model != "" {
		var err error
		if modelID != "" {
			err = s.rpc.call(ctx, "session/set_config_option", map[string]any{
				"sessionId": sid,
				"configId":  modelID,
				"value":     s.spec.Model,
			}, nil)
		} else {
			err = s.rpc.call(ctx, "session/set_model", map[string]any{
				"sessionId": sid,
				"modelId":   s.spec.Model,
			}, nil)
		}
		if err != nil {
			return fmt.Errorf("%s rejected model %q: %w", s.cfg.name, s.spec.Model, err)
		}
		s.mu.Lock()
		s.currentModel = s.spec.Model
		s.mu.Unlock()
	}
	if s.spec.Effort != "" {
		if effortID == "" {
			s.events.emit(Event{
				Kind:  Notice,
				Title: "effort not supported",
				Body:  fmt.Sprintf("%s has no effort option for %q", s.cfg.name, s.spec.Effort),
			})
		} else if err := s.rpc.call(ctx, "session/set_config_option", map[string]any{
			"sessionId": sid,
			"configId":  effortID,
			"value":     s.spec.Effort,
		}, nil); err != nil {
			s.events.emit(Event{
				Kind:  Notice,
				Title: "effort not accepted",
				Body:  fmt.Sprintf("%s rejected effort %q: %s", s.cfg.name, s.spec.Effort, redactSecrets(sanitizeLine(err.Error(), defaultTitleBytes), s.secrets)),
			})
		}
	}
	return nil
}

func (s *acpSession) Send(ctx context.Context, text string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	s.sendMu.Lock()
	if s.finished || s.stopping.Load() {
		s.sendMu.Unlock()
		return false, errors.New("session is closing")
	}
	sid := s.ID()
	if sid == "" {
		s.sendMu.Unlock()
		return false, errors.New("session not started")
	}
	if s.activePrompts > 0 {
		if s.cfg.steer {
			err := s.launchPromptLocked(sid, text, nil)
			s.sendMu.Unlock()
			if err != nil {
				return false, err
			}
			return true, nil
		}
		// OpenCode accepts one active prompt per session; preserve FIFO order until
		// the active turn ends, or report any remaining items in Result.Undelivered.
		s.queue = append(s.queue, text)
		s.sendMu.Unlock()
		return false, nil
	}
	ready := make(chan struct{})
	if err := s.launchPromptLocked(sid, text, ready); err != nil {
		s.sendMu.Unlock()
		return false, err
	}
	s.sendMu.Unlock()
	s.events.emit(Event{
		Kind: InputRead,
		Body: redactSecrets(text, s.secrets),
		At:   time.Now(),
	})
	close(ready)
	return false, nil
}

func (s *acpSession) launchPromptLocked(sid, text string, inputReady <-chan struct{}) error {
	_, ch, err := s.rpc.sendRequest("session/prompt", map[string]any{
		"sessionId": sid,
		"prompt":    []map[string]any{{"type": "text", "text": text}},
	})
	if err != nil {
		return err
	}
	s.activePrompts++
	s.promptsWG.Add(1)
	go s.awaitPrompt(sid, ch, inputReady)
	return nil
}

type acpPromptResponse struct {
	StopReason string `json:"stopReason"`
	Usage      *struct {
		InputTokens       int64 `json:"inputTokens"`
		OutputTokens      int64 `json:"outputTokens"`
		CachedReadTokens  int64 `json:"cachedReadTokens"`
		CachedWriteTokens int64 `json:"cachedWriteTokens"`
		ThoughtTokens     int64 `json:"thoughtTokens"`
	} `json:"usage"`
}

func (s *acpSession) awaitPrompt(sid string, ch <-chan rpcResult, inputReady <-chan struct{}) {
	defer s.promptsWG.Done()
	res := <-ch
	if inputReady != nil {
		<-inputReady
	}
	now := time.Now()
	failed := false
	detail := ""
	var turnErrOutcome Outcome
	var turnErrSessionFull bool

	if res.err != nil {
		failed = true
		turnErrOutcome = classifyACPError(res.err)
		turnErrSessionFull = isACPSessionFull(res.err)
		detail = redactSecrets(sanitizeLine(res.err.Error(), defaultTitleBytes), s.secrets)
	} else {
		var pr acpPromptResponse
		if len(res.result) > 0 && json.Unmarshal(res.result, &pr) == nil {
			if pr.Usage != nil {
				s.mu.Lock()
				model := s.currentModel
				k := usageKey{model: model}
				u := s.usageByModel[k]
				u.Model = model
				// OpenCode's inputTokens excludes cachedReadTokens, and outputTokens excludes thoughtTokens.
				u.Input += pr.Usage.InputTokens
				u.CacheRead += pr.Usage.CachedReadTokens
				u.CacheWrite += pr.Usage.CachedWriteTokens
				u.Output += pr.Usage.OutputTokens + pr.Usage.ThoughtTokens
				s.usageByModel[k] = u
				s.mu.Unlock()
			}
			switch pr.StopReason {
			case "cancelled":
				failed = true
				turnErrOutcome = Stopped
				detail = "cancelled"
			case "auth_required":
				failed = true
				turnErrOutcome = SignedOut
				detail = authDetail(s.cfg.name)
			case "refusal":
				failed = true
				turnErrOutcome = Failed
				detail = "model refused request"
			}
		}
	}

	s.sendMu.Lock()
	s.activePrompts--
	remainingActive := s.activePrompts
	var launchedText string
	var nextReady chan struct{}
	if remainingActive == 0 && !s.finished && !s.stopping.Load() && !failed && len(s.queue) > 0 {
		next := s.queue[0]
		s.queue = s.queue[1:]
		ready := make(chan struct{})
		if err := s.launchPromptLocked(sid, next, ready); err != nil {
			// Failed to write the popped item: put it back at the front so Undelivered reports it.
			s.queue = append([]string{next}, s.queue...)
			s.mu.Lock()
			if s.lastErrOutcome == "" {
				s.lastErrOutcome = Failed
				s.lastErrDetail = redactSecrets(sanitizeLine(err.Error(), defaultTitleBytes), s.secrets)
			}
			s.mu.Unlock()
		} else {
			launchedText = next
			nextReady = ready
		}
		remainingActive = s.activePrompts
	}
	s.sendMu.Unlock()

	if nextReady != nil {
		if launchedText != "" {
			s.events.emit(Event{
				Kind: InputRead,
				Body: redactSecrets(launchedText, s.secrets),
				At:   now,
			})
		}
		close(nextReady)
	}

	s.mu.Lock()
	if failed {
		if turnErrOutcome != "" && s.lastErrOutcome == "" {
			s.lastErrOutcome = turnErrOutcome
			s.lastErrDetail = detail
			s.lastErrSessionFull = turnErrSessionFull
		}
	} else if remainingActive == 0 {
		// Clear an earlier failed turn once a subsequent turn finishes cleanly.
		s.lastErrOutcome = ""
		s.lastErrDetail = ""
		s.lastErrUntil = time.Time{}
		s.lastErrSessionFull = false
	}
	s.mu.Unlock()

	if remainingActive == 0 || failed {
		s.signalTurnChanged()
		s.events.emit(Event{
			Kind:   Turn,
			Body:   detail,
			At:     now,
			Failed: failed,
			More:   remainingActive > 0,
		})
	}
}

func (s *acpSession) Finish(ctx context.Context) error {
	s.sendMu.Lock()
	s.finished = true
	s.sendMu.Unlock()

	for {
		s.sendMu.Lock()
		active := s.activePrompts > 0
		s.sendMu.Unlock()
		if !active {
			break
		}
		select {
		case <-s.turnChanged:
		case <-s.readDone:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	s.proc.CloseStdin()
	_, err := waitCloseAfterFinish(ctx, s.proc, s.readDone, s.cfg.finishGrace, func() {
		if !s.stopping.Load() {
			s.finishKilled.Store(true)
		}
	})
	return err
}

func (s *acpSession) Stop(grace time.Duration) {
	alreadyStopping := s.stopping.Swap(true)
	s.events.stop()
	if alreadyStopping {
		s.proc.Stop(grace)
		return
	}
	if sid := s.ID(); sid != "" && grace > 0 {
		_ = s.rpc.notify("session/cancel", map[string]any{"sessionId": sid})
	}
	s.proc.Stop(grace)
}

// UsageSnapshot returns the cumulative token totals reported so far across completed turns.
func (s *acpSession) UsageSnapshot() []Usage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return usageSlice(s.usageByModel)
}

func (s *acpSession) Wait() Result {
	s.waitOnce.Do(func() {
		<-s.proc.Exited()
		timer := time.NewTimer(postKillDrain)
		select {
		case <-s.readDone:
			timer.Stop()
		case <-timer.C:
			s.proc.ReleasePipes()
			<-s.readDone
		}
		s.promptsWG.Wait()
		waitErr := s.proc.Wait()
		s.result = s.buildResult(waitErr)
	})
	return s.result
}

func (s *acpSession) readLoop() {
	defer close(s.readDone)
	defer s.events.close()
	err := readLines(s.proc.Stdout, s.maxLineBytes, s.rpc.handleLine)
	if err == nil {
		err = fmt.Errorf("%s acp exited", s.cfg.name)
	}
	s.rpc.close(err)
	// Prevent new prompt goroutines from starting, then wait for active awaitPrompt
	// goroutines so final prompt events and results are recorded before closing.
	s.sendMu.Lock()
	s.finished = true
	s.sendMu.Unlock()
	s.promptsWG.Wait()
	if errors.Is(err, ErrLineTooLong) {
		s.mu.Lock()
		s.readErr = err
		s.mu.Unlock()
		s.events.emit(Event{
			Kind:   Problem,
			Title:  "output limit exceeded",
			Body:   err.Error(),
			Failed: true,
		})
		s.proc.Stop(0)
	}
}

func (s *acpSession) onNotify(method string, params json.RawMessage) {
	if method != "session/update" || s.suppressUpdates.Load() {
		return
	}
	var n struct {
		Update struct {
			SessionUpdate string          `json:"sessionUpdate"`
			ToolCallID    string          `json:"toolCallId"`
			Title         string          `json:"title"`
			Name          string          `json:"name"`
			Kind          string          `json:"kind"`
			Status        string          `json:"status"`
			Locations     []acpLocation   `json:"locations"`
			Content       json.RawMessage `json:"content"`
			RawInput      json.RawMessage `json:"rawInput"`
			RawOutput     json.RawMessage `json:"rawOutput"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &n) != nil {
		return
	}
	now := time.Now()
	u := n.Update
	switch u.SessionUpdate {
	case "compaction_update":
		if u.Status == "completed" {
			s.events.emit(Event{
				Kind:  Notice,
				Title: "Context compacted",
				At:    now,
			})
		}
	case "agent_message_chunk":
		var block struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(u.Content, &block) == nil && block.Text != "" {
			s.events.emit(Event{
				Kind: Text,
				Body: redactSecrets(block.Text, s.secrets),
				At:   now,
				Part: true,
			})
		}
	case "tool_call":
		title := u.Title
		if title == "" {
			title = u.Name
		}
		title = redactSecrets(sanitizeLine(title, defaultTitleBytes), s.secrets)
		s.mu.Lock()
		if u.ToolCallID != "" {
			s.toolNames[u.ToolCallID] = title
			s.toolStarts[u.ToolCallID] = now
			if s.toolCalls == nil {
				s.toolCalls = make(map[string]acpToolCall)
			}
			s.toolCalls[u.ToolCallID] = acpToolCall{
				ToolCallID: u.ToolCallID,
				Title:      u.Title,
				Name:       u.Name,
				Kind:       u.Kind,
				Locations:  slices.Clone(u.Locations),
				RawInput:   slices.Clone(u.RawInput),
			}
		}
		s.mu.Unlock()
		s.events.emit(Event{
			Kind:  Tool,
			Ref:   u.ToolCallID,
			Title: title,
			Body:  formatToolInput(u.RawInput, s.secrets),
			At:    now,
		})
	case "tool_call_update":
		if u.Status != "completed" && u.Status != "failed" {
			if u.ToolCallID != "" {
				s.mu.Lock()
				if s.toolCalls == nil {
					s.toolCalls = make(map[string]acpToolCall)
				}
				s.toolCalls[u.ToolCallID] = mergeACPToolCall(s.toolCalls[u.ToolCallID], acpToolCall{
					ToolCallID: u.ToolCallID,
					Title:      u.Title,
					Name:       u.Name,
					Kind:       u.Kind,
					Locations:  slices.Clone(u.Locations),
					RawInput:   slices.Clone(u.RawInput),
				})
				s.mu.Unlock()
			}
			return
		}
		var title string
		var took time.Duration
		s.mu.Lock()
		if u.ToolCallID != "" {
			title = s.toolNames[u.ToolCallID]
			if started, ok := s.toolStarts[u.ToolCallID]; ok {
				took = now.Sub(started)
				delete(s.toolStarts, u.ToolCallID)
			}
			delete(s.toolNames, u.ToolCallID)
			delete(s.toolCalls, u.ToolCallID)
		}
		s.mu.Unlock()
		if title == "" {
			title = redactSecrets(sanitizeLine(u.Title, defaultTitleBytes), s.secrets)
		}
		body := acpToolBody(u.Content, u.RawOutput)
		body = truncateBytes(redactSecrets(body, s.secrets), defaultBodyBytes)
		s.events.emit(Event{
			Kind:   ToolResult,
			Ref:    u.ToolCallID,
			Title:  title,
			Body:   body,
			At:     now,
			Took:   took,
			Failed: u.Status == "failed",
		})
	}
}

func acpToolBody(content, rawOutput json.RawMessage) string {
	var blocks []struct {
		Content struct {
			Text string `json:"text"`
		} `json:"content"`
		Text string `json:"text"`
	}
	if len(content) > 0 && json.Unmarshal(content, &blocks) == nil {
		var sb strings.Builder
		for _, b := range blocks {
			if b.Content.Text != "" {
				sb.WriteString(b.Content.Text)
			} else if b.Text != "" {
				sb.WriteString(b.Text)
			}
		}
		if sb.Len() > 0 {
			return sb.String()
		}
	}
	if len(rawOutput) > 0 && string(rawOutput) != "null" {
		var s string
		if json.Unmarshal(rawOutput, &s) == nil {
			return s
		}
		return string(rawOutput)
	}
	return ""
}

type acpPermissionOption struct {
	OptionID string `json:"optionId"`
	Kind     string `json:"kind"`
}

type acpLocation = struct {
	Path string `json:"path"`
}

type acpToolCall struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title"`
	Name       string          `json:"name"`
	Kind       string          `json:"kind"`
	Locations  []acpLocation   `json:"locations"`
	RawInput   json.RawMessage `json:"rawInput"`
}

func mergeACPToolCall(base, update acpToolCall) acpToolCall {
	out := base
	if update.ToolCallID != "" {
		out.ToolCallID = update.ToolCallID
	}
	if update.Title != "" {
		out.Title = update.Title
	}
	if update.Name != "" {
		out.Name = update.Name
	}
	if update.Kind != "" {
		out.Kind = update.Kind
	}
	if len(update.Locations) > 0 {
		out.Locations = slices.Clone(update.Locations)
	}
	if len(update.RawInput) > 0 && string(update.RawInput) != "null" {
		out.RawInput = slices.Clone(update.RawInput)
	}
	return out
}

func (s *acpSession) onRequest(id json.RawMessage, method string, params json.RawMessage) {
	if method != "session/request_permission" {
		_ = s.rpc.replyError(id, -32601, "unsupported in headless runner")
		return
	}
	if s.stopping.Load() {
		_ = s.rpc.reply(id, map[string]any{"outcome": map[string]any{"outcome": "cancelled"}})
		return
	}
	var req struct {
		ToolCall acpToolCall           `json:"toolCall"`
		Options  []acpPermissionOption `json:"options"`
	}
	if json.Unmarshal(params, &req) != nil {
		_ = s.rpc.reply(id, map[string]any{"outcome": map[string]any{"outcome": "cancelled"}})
		return
	}
	s.mu.Lock()
	extMCP := s.allowedExtMCP
	tc := req.ToolCall
	if tc.ToolCallID != "" {
		if base, ok := s.toolCalls[tc.ToolCallID]; ok {
			tc = mergeACPToolCall(base, tc)
		}
	}
	s.mu.Unlock()
	allow := allowACPPermission(s.workDir, s.internet, extMCP, tc)
	if !allow {
		s.events.emit(Event{
			Kind:   Notice,
			Title:  PermissionRefusedTitle,
			Body:   redactSecrets(sanitizeLine(permissionRefusalSummary(tc), defaultTitleBytes), s.secrets),
			At:     time.Now(),
			Failed: true,
		})
	}
	if optID, ok := pickPermissionOption(req.Options, allow); ok {
		_ = s.rpc.reply(id, map[string]any{
			"outcome": map[string]any{
				"outcome":  "selected",
				"optionId": optID,
			},
		})
		return
	}
	_ = s.rpc.reply(id, map[string]any{"outcome": map[string]any{"outcome": "cancelled"}})
}

func permissionRefusalSummary(tc acpToolCall) string {
	label := tc.Name
	if label == "" {
		label = tc.Title
	}
	if label == "" {
		label = tc.Kind
	}
	if label == "" {
		label = "tool"
	}
	paths := acpToolPaths(tc, nil)
	if len(paths) > 0 {
		return label + ": " + paths[0]
	}
	return label
}

func acpToolPaths(tc acpToolCall, raw map[string]any) []string {
	if raw == nil && len(tc.RawInput) > 0 {
		_ = json.Unmarshal(tc.RawInput, &raw)
	}
	paths := make([]string, 0, len(tc.Locations)+2)
	for _, loc := range tc.Locations {
		if loc.Path != "" {
			paths = append(paths, loc.Path)
		}
	}
	for k, val := range raw {
		if !isACPPathKey(k) {
			continue
		}
		if v, ok := val.(string); ok && v != "" {
			paths = append(paths, v)
		}
	}
	return paths
}

func isACPPathKey(key string) bool {
	switch strings.ToLower(key) {
	case "path", "file_path", "filepath", "oldpath", "newpath", "target", "cwd", "workdir":
		return true
	default:
		return false
	}
}

func pickPermissionOption(opts []acpPermissionOption, allow bool) (string, bool) {
	prefs := []string{"reject_once", "reject_always"}
	if allow {
		prefs = []string{"allow_once", "allow_always"}
	}
	for _, want := range prefs {
		for _, opt := range opts {
			if opt.Kind == want && opt.OptionID != "" {
				return opt.OptionID, true
			}
		}
	}
	return "", false
}

// allowACPPermission enforces worktree, internet, and MCP tool rules without asking a person.
// It fails closed on unknown kinds, missing paths for file operations, and symlink escapes.
func allowACPPermission(workDir, internet string, extMCP map[string]bool, tc acpToolCall) bool {
	var raw map[string]any
	if len(tc.RawInput) > 0 {
		_ = json.Unmarshal(tc.RawInput, &raw)
	}
	paths := acpToolPaths(tc, raw)
	if isAllowedMCPTool(tc, len(paths) > 0, acpMCPServerName) {
		return true
	}
	if internet != InternetOff {
		for name := range extMCP {
			if isAllowedMCPTool(tc, len(paths) > 0, name) {
				return true
			}
		}
	}
	nameLow := strings.ToLower(tc.Name)
	titleLow := strings.ToLower(tc.Title)
	isFetch := tc.Kind == "fetch" || isFetchToolName(nameLow) || isFetchToolName(titleLow)
	isWebSearch := isSearchToolName(nameLow) || isSearchToolName(titleLow)
	if isFetch || isWebSearch {
		switch internet {
		case InternetOff:
			return false
		case InternetDocs:
			return !isFetch
		case InternetRead:
			if isFetch {
				for _, key := range []string{"url", "uri", "href", "target"} {
					if v, ok := raw[key].(string); ok && v != "" && isBlockedFetchURL(v) {
						return false
					}
				}
			}
		}
		return true
	}
	if tc.Kind == "think" || tc.Kind == "switch_mode" {
		return true
	}

	for _, p := range paths {
		if !isInsideWorkDir(workDir, p) {
			return false
		}
	}

	switch tc.Kind {
	case "read", "edit", "delete", "move":
		return len(paths) > 0
	case "search", "execute":
		return true
	default:
		return false
	}
}

// isAllowedMCPTool matches only structured MCP tool calls for serverName so file or shell
// tools cannot spoof it via a path title or rawInput.server.
// Observed on OpenCode v2.6.7: MCP calls run via codemode as name="execute", title="execute",
// kind="other", locations=[] (direct MCP calls use the server prefix such as kura_*).
// Antigravity could not be observed live while signed out.
func isAllowedMCPTool(tc acpToolCall, hasPath bool, serverName string) bool {
	if serverName == "" || (tc.Kind != "" && tc.Kind != "other") || hasPath {
		return false
	}
	label := tc.Name
	if label == "" {
		label = tc.Title
	}
	low := strings.ToLower(strings.TrimSpace(label))
	s := strings.ToLower(serverName)
	for _, prefix := range []string{s + ":", s + "/", s + "__", s + "_", "mcp__" + s + "__"} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	return false
}

func isFetchToolName(low string) bool {
	switch low {
	case "webfetch", "web_fetch", "web_fetch_url", "fetch_url", "fetch", "fetch_webpage",
		"read_url_content", "read_url", "open_browser_url", "open_url":
		return true
	default:
		return false
	}
}

func isSearchToolName(low string) bool {
	return low == "websearch" || low == "web_search" || low == "search_web" || low == "google_search"
}

func resolveCanonicalDir(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

func isInsideWorkDir(workDir, target string) bool {
	if workDir == "" || target == "" || strings.ContainsRune(target, '\x00') {
		return false
	}
	p := target
	if len(p) >= 5 && strings.EqualFold(p[:5], "file:") {
		u, err := url.Parse(p)
		if err != nil || !strings.EqualFold(u.Scheme, "file") || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" ||
			(u.Host != "" && !strings.EqualFold(u.Host, "localhost")) || u.Path == "" {
			return false
		}
		p = u.Path
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(workDir, p)
	}
	p = filepath.Clean(p)
	real := resolveWithExistingParent(p)
	if real == workDir {
		return true
	}
	sep := string(filepath.Separator)
	base := strings.TrimSuffix(workDir, sep)
	return strings.HasPrefix(real, base+sep)
}

func resolveWithExistingParent(p string) string {
	cur := p
	var tail []string
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return filepath.Clean(p)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(p)
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func classifyACPError(err error) Outcome {
	if err == nil {
		return Failed
	}
	var re *rpcError
	if errors.As(err, &re) {
		msg := strings.ToLower(re.Message + " " + string(re.Data))
		if strings.Contains(msg, "auth_required") {
			return SignedOut
		}
		return classifyText(msg)
	}
	return classifyText(err.Error())
}

func isACPSessionFull(err error) bool {
	if err == nil {
		return false
	}
	var re *rpcError
	if errors.As(err, &re) {
		return isSessionFullText(re.Message + " " + string(re.Data))
	}
	return isSessionFullText(err.Error())
}

func authDetail(name string) string {
	if name == Antigravity {
		return "run agy login"
	}
	return "run opencode auth login"
}

func (s *acpSession) buildResult(waitErr error) Result {
	stopping := s.stopping.Load()

	s.sendMu.Lock()
	var undelivered []string
	if len(s.queue) > 0 {
		undelivered = make([]string, len(s.queue))
		copy(undelivered, s.queue)
		s.queue = nil
	}
	s.sendMu.Unlock()

	s.mu.Lock()
	usage := usageSlice(s.usageByModel)
	signedOutEarly := s.signedOutEarly
	lastOutcome := s.lastErrOutcome
	lastDetail := s.lastErrDetail
	lastUntil := s.lastErrUntil
	lastSessionFull := s.lastErrSessionFull
	readErr := s.readErr
	s.mu.Unlock()

	res := Result{
		Usage:       usage,
		Undelivered: undelivered,
	}
	if stopping || s.ctx.Err() != nil {
		res.Outcome = Stopped
		res.Detail = "stopped"
		return res
	}
	if signedOutEarly {
		res.Outcome = SignedOut
		res.Detail = lastDetail
		return res
	}
	if readErr != nil {
		res.Outcome = Failed
		res.Detail = redactSecrets(sanitizeLine(readErr.Error(), defaultTitleBytes), s.secrets)
		return res
	}
	if s.proc.Stopping() && !s.finishKilled.Load() {
		res.Outcome = Stopped
		res.Detail = "stopped"
		return res
	}
	if lastOutcome != "" {
		res.Outcome = lastOutcome
		res.Detail = lastDetail
		res.Until = lastUntil
		res.SessionFull = lastSessionFull
		return res
	}
	if waitErr != nil && !s.finishKilled.Load() {
		stderr := s.proc.Stderr.String()
		outcome := classifyText(stderr)
		res.Outcome = outcome
		res.SessionFull = isSessionFullText(stderr)
		detail := firstLine(stderr)
		if detail == "" {
			detail = waitErr.Error()
		}
		res.Detail = redactSecrets(sanitizeLine(detail, defaultTitleBytes), s.secrets)
		return res
	}
	res.Outcome = Done
	return res
}
