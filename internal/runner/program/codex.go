package program

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	codexDefaultBin   = "codex"
	codexCheckTimeout = 10 * time.Second
	codexRPCTimeout   = 30 * time.Second
	codexMCPName      = "kura"
	codexMCPKeyEnvVar = "KURA_API_KEY"
)

// CodexCLI runs the unmodified Codex CLI through `codex app-server --stdio`.
//
// Isolation and limits enforced for each session:
//   - Hooks, memories, apps, and plugins are disabled both via `--disable` flags and in the
//     thread config (`features` and `memories` tables).
//   - Before starting or resuming a thread, `config/read` lists all effective MCP servers
//     (user and trusted-project layers). Every existing server is explicitly overridden with
//     `enabled: false`, `kura` is enabled with `bearer_token_env_var: "KURA_API_KEY"`, and
//     external documentation MCP servers (when Spec.Internet is not "off") are added with
//     `required: false`, `startup_timeout_sec: 10`, and `bearer_token_env_var:
//     "KURA_MCP_KEY_<NAME>"` when keyed, all with `default_tools_approval_mode: "approve"`
//     (verified on 0.180.0 so mutating tools run with approvalPolicy "never" and elicitations
//     declined). Keys are never placed on argv or in config files.
//   - `shell_environment_policy` excludes KURA_API_KEY and external MCP key env vars (and keeps
//     default secret exclusions) so agent shell commands do not receive MCP keys while Codex's
//     own MCP client does.
//   - `approvalPolicy: "never"` prevents terminal prompts; all server-initiated approval,
//     user-input, and elicitation requests fail closed (declined/denied/empty).
//   - `sandbox: "workspace-write"` confines shell writes to Dir (plus temp dirs).
//     Spec.Internet="off" sets `web_search: "disabled"` and `networkAccess: false`;
//     "docs" sets `web_search: "cached"` (index-only, no live page fetch) and
//     `networkAccess: false`; "read" sets `web_search: "live"` and `networkAccess: false`;
//     "open" sets `web_search: "live"` and `networkAccess: true`.
//   - If `thread/start` or `thread/resume` fails while external MCP servers are configured
//     (and not because of auth or model selection), the adapter retries with Kura only and
//     emits a notice step without stopping the job.
//
// What Codex app-server cannot restrict here (verified on 0.180.0):
//
//   - `codex app-server` has no `--ignore-user-config` flag; user-level settings outside the
//     overridden keys (such as provider config or managed requirements.toml) still load.
//
//   - There is no `commit_attribution` config key in 0.180.0 (the `codex_git_commit` feature
//     was removed), so attribution cannot be toggled via config.
//
//   - `workspaceWrite` leaves /tmp and $TMPDIR writable so builds work.
//
//   - Stable `ConfigReadResponse` has no per-host shell allowlist (`network_proxy` is
//     experimental), so Spec.Internet "off" and "read" block all outbound shell traffic
//     (MCP still works). Codex exposes no documented allow/deny host filter for `web_search`
//     to block localhost, private, or link-local addresses in "read" mode.
//
//   - `thread/tokenUsage/updated` reports cumulative thread totals in `tokenUsage.total`
//     (preserved across `thread/resume` in Codex 0.180.0; verified in Codex docs/source, not
//     live signed-in runs) and the latest response in `tokenUsage.last`, without a per-model
//     split or a helper flag. Totals and baselines are tracked per `threadId`. Because forked
//     or resumed child threads can carry non-zero starting totals, the first update of the
//     resumed main thread (after `turn/start`) and of every child thread counts
//     `tokenUsage.last`, falling back to `tokenUsage.total` only when `last` is missing.
//     Deltas are attributed to the thread's active model (`model/rerouted` updates it).
//
//   - An unsupported or unknown `model` fails `turn/completed` with `codexErrorInfo: "modelNotFound"`
//     without falling back to another model (verified on 0.180.0).
//
// Agents do not commit; the runner commits after each turn using its own git folder and index.
type CodexCLI struct {
	// Binary overrides the executable name or path (defaults to "codex").
	Binary string
	// MaxLineBytes caps a single stdout JSON-RPC line (defaults to DefaultMaxLineBytes).
	MaxLineBytes int
	extraEnv     []string
	finishGrace  time.Duration
}

var _ Program = (*CodexCLI)(nil)

// Name returns the program name used in Kura.
func (c *CodexCLI) Name() string { return Codex }

func (c *CodexCLI) bin() string {
	if c != nil && c.Binary != "" {
		return c.Binary
	}
	return codexDefaultBin
}

func (c *CodexCLI) maxLineBytes() int {
	if c != nil && c.MaxLineBytes > 0 {
		return c.MaxLineBytes
	}
	return DefaultMaxLineBytes
}

const codexMCPStartupTimeoutSec = 10

func codexEnv(extra []string, key string, ext []MCPServer, buildMCP *LocalMCPServer) []string {
	groups := [][]string{envFromHost("CODEX_HOME"), extra}
	var keys []string
	if key != "" {
		keys = append(keys, codexMCPKeyEnvVar+"="+key)
	}
	for _, srv := range ext {
		if srv.Key != "" {
			keys = append(keys, mcpEnvVarName(srv.Name)+"="+srv.Key)
		}
	}
	if buildMCP != nil {
		for k, v := range buildMCP.Env {
			keys = append(keys, k+"="+v)
		}
	}
	if len(keys) > 0 {
		groups = append(groups, keys)
	}
	return baseEnv(mergeEnv(groups...))
}

// Check inspects the installed Codex CLI and login status without using tokens.
// Raw login status output is never echoed in Detail to avoid exposing account info.
func (c *CodexCLI) Check(ctx context.Context) (Status, error) {
	if !platformSupported {
		return Status{Detail: ErrUnsupported.Error()}, nil
	}
	path, err := exec.LookPath(c.bin())
	if err != nil {
		return Status{Detail: "codex is not installed"}, nil
	}
	if hint := hiddenNodeManagerHint(Codex, path, os.Getenv("HOME")); hint != "" {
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
	checkCtx, cancel := context.WithTimeout(ctx, codexCheckTimeout)
	defer cancel()

	env := codexEnv(c.extraEnv, "", nil, nil)
	wall := WallSpec{
		Program:   Codex,
		RunnerDir: runnerDirFromContext(ctx),
		Binary:    path,
		CheckOnly: true,
	}
	verOut, _, verCode, verErr := runWallCommand(checkCtx, wall, path, []string{"--version"}, env, 4<<10)
	if verErr != nil && verCode == -1 {
		return Status{}, verErr
	}
	ver := sanitizeLine(strings.TrimPrefix(firstLine(verOut), "codex-cli "), 120)
	if ver == "" {
		ver = "installed"
	}

	_, _, loginCode, loginErr := runWallCommand(checkCtx, wall, path, []string{"login", "status"}, env, 4<<10)
	if checkCtx.Err() != nil {
		return Status{Version: ver}, checkCtx.Err()
	}
	if loginErr == nil && loginCode == 0 {
		return Status{
			Version:  ver,
			SignedIn: true,
			Models:   c.listModels(checkCtx, wall, path, env),
		}, nil
	}
	return Status{Version: ver, SignedIn: false, Detail: "run codex login"}, nil
}

// listModels queries Codex app-server's model/list endpoint without starting a thread or
// spending tokens. Any failure returns nil so sign-in status is unaffected.
func (c *CodexCLI) listModels(ctx context.Context, wall WallSpec, binPath string, env []string) []Model {
	args := []string{
		"app-server", "--stdio",
		"--disable", "hooks",
		"--disable", "memories",
		"--disable", "apps",
		"--disable", "plugins",
		"--disable", "recommended_plugins",
		"--disable", "remote_plugin",
		"--disable", "external_agent_memory_import",
	}
	proc, err := startProcessWithWall(ctx, binPath, args, "", env, &wall)
	if err != nil {
		return nil
	}
	rpc := newRPCClient(proc.Stdin, false, nil, nil)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		err := readLines(proc.Stdout, c.maxLineBytes(), rpc.handleLine)
		rpc.close(err)
	}()
	defer func() {
		rpc.close(errors.New("model list finished"))
		proc.CloseStdin()
		proc.Stop(0)
		select {
		case <-readDone:
		case <-time.After(postKillDrain):
			proc.ReleasePipes()
			<-readDone
		}
		_ = proc.Wait()
	}()

	var initResp json.RawMessage
	if err := rpc.call(ctx, "initialize", map[string]any{
		"clientInfo": map[string]any{
			"name":    "kura-runner",
			"version": "0.1.0",
		},
		"capabilities": map[string]any{
			"experimentalApi": false,
		},
	}, &initResp); err != nil {
		return nil
	}
	if err := rpc.notify("initialized", map[string]any{}); err != nil {
		return nil
	}

	var items []codexModelItem
	cursor := ""
	for range codexModelListMaxPage {
		params := map[string]any{
			"limit":         codexModelListLimit,
			"includeHidden": false,
		}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page struct {
			Data       []codexModelItem `json:"data"`
			NextCursor *string          `json:"nextCursor"`
		}
		if err := rpc.call(ctx, "model/list", params, &page); err != nil {
			break
		}
		items = append(items, page.Data...)
		if len(items) >= maxModels || page.NextCursor == nil || *page.NextCursor == "" || *page.NextCursor == cursor {
			break
		}
		cursor = *page.NextCursor
	}
	return parseCodexModels(items)
}

// Start launches `codex app-server --stdio`, checks sign-in, disables non-Kura MCP servers,
// starts or resumes a thread, and submits spec.Prompt when non-empty.
func (c *CodexCLI) Start(ctx context.Context, spec Spec) (Session, error) {
	if !platformSupported {
		return nil, ErrUnsupported
	}
	if err := validateSpec(spec, false); err != nil {
		return nil, err
	}
	binPath, err := exec.LookPath(c.bin())
	if err != nil {
		return nil, err
	}

	args := []string{
		"app-server", "--stdio",
		"--disable", "hooks",
		"--disable", "memories",
		"--disable", "apps",
		"--disable", "plugins",
		"--disable", "recommended_plugins",
		"--disable", "remote_plugin",
		"--disable", "external_agent_memory_import",
	}
	ext := externalMCPServers(spec)
	env := codexEnv(spec.Env, spec.Key, ext, spec.BuildMCP)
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
	wall := &WallSpec{
		Program:        Codex,
		RunnerDir:      spec.RunnerDir,
		ProjectID:      spec.ProjectID,
		WorkDir:        spec.Dir,
		JobDir:         spec.JobDir,
		BareRepoDir:    spec.BareRepoDir,
		Binary:         binPath,
		ReadOnlyFiles:  roFiles,
		ReadWriteFiles: rwFiles,
	}
	proc, err := startProcessWithWall(ctx, binPath, args, spec.Dir, env, wall)
	if err != nil {
		return nil, err
	}

	s := &codexSession{
		proc:         proc,
		ctx:          ctx,
		spec:         spec,
		extMCP:       ext,
		secrets:      specSecrets(spec),
		maxLineBytes: c.maxLineBytes(),
		finishGrace:  c.finishGrace,
		events:       newEventStream(128),
		readDone:     make(chan struct{}),
		turnChanged:  make(chan struct{}, 1),
		resumed:      spec.Resume != "",
		ownTurns:     make(map[string]bool),
		threadUsage:  make(map[string]codexThreadUsage),
		usageByModel: make(map[usageKey]Usage),
		toolNames:    make(map[string]string),
		toolStarts:   make(map[string]time.Time),
	}
	// Codex app-server omits "jsonrpc": "2.0" on the wire.
	s.rpc = newRPCClient(proc.Stdin, false, s.onNotify, s.onRequest)
	go s.readLoop()

	if err := s.handshake(ctx); err != nil {
		if errors.Is(err, errCodexSignedOut) {
			s.mu.Lock()
			s.signedOutEarly = true
			s.lastErrOutcome = SignedOut
			s.lastErrDetail = "run codex login"
			s.mu.Unlock()
			s.rpc.close(err)
			s.proc.CloseStdin()
			s.proc.Stop(defaultStopGrace)
			return s, nil
		}
		s.Stop(0)
		_ = s.Wait()
		return nil, err
	}
	return s, nil
}

var errCodexSignedOut = errors.New("codex is signed out")

func (s *codexSession) handshake(ctx context.Context) error {
	initCtx, cancel := context.WithTimeout(ctx, codexRPCTimeout)
	defer cancel()

	var initResp json.RawMessage
	err := s.rpc.call(initCtx, "initialize", map[string]any{
		"clientInfo": map[string]any{
			"name":    "kura-runner",
			"version": "0.1.0",
		},
		"capabilities": map[string]any{
			"experimentalApi": false,
		},
	}, &initResp)
	if err != nil {
		return fmt.Errorf("codex initialize: %w", err)
	}
	if err := s.rpc.notify("initialized", map[string]any{}); err != nil {
		return fmt.Errorf("codex initialized: %w", err)
	}

	var acct struct {
		RequiresOpenAIAuth bool            `json:"requiresOpenaiAuth"`
		Account            json.RawMessage `json:"account"`
	}
	if err := s.rpc.call(initCtx, "account/read", map[string]any{"refreshToken": false}, &acct); err != nil {
		return fmt.Errorf("codex account/read: %w", err)
	}
	if acct.RequiresOpenAIAuth && (len(acct.Account) == 0 || string(acct.Account) == "null") {
		return errCodexSignedOut
	}

	var cfgResp struct {
		Config struct {
			MCPServers map[string]json.RawMessage `json:"mcp_servers"`
		} `json:"config"`
	}
	if err := s.rpc.call(initCtx, "config/read", map[string]any{
		"cwd":            s.spec.Dir,
		"includeLayers":  false,
		"excludeOrigins": true,
	}, &cfgResp); err != nil {
		return fmt.Errorf("codex config/read: %w", err)
	}

	baseMCPOverride := make(map[string]any, len(cfgResp.Config.MCPServers)+1)
	for name := range cfgResp.Config.MCPServers {
		baseMCPOverride[name] = map[string]any{"enabled": false}
	}
	if s.spec.MCPURL != "" {
		srv := map[string]any{
			"url":                         s.spec.MCPURL,
			"enabled":                     true,
			"required":                    true,
			"default_tools_approval_mode": "approve",
		}
		if s.spec.Key != "" {
			srv["bearer_token_env_var"] = codexMCPKeyEnvVar
		}
		baseMCPOverride[codexMCPName] = srv
	}
	mcpOverride := make(map[string]any, len(baseMCPOverride)+len(s.extMCP))
	for k, v := range baseMCPOverride {
		mcpOverride[k] = v
	}
	excludedEnv := []string{codexMCPKeyEnvVar}
	for _, extSrv := range s.extMCP {
		srv := map[string]any{
			"url":                         extSrv.URL,
			"enabled":                     true,
			"required":                    false,
			"startup_timeout_sec":         codexMCPStartupTimeoutSec,
			"default_tools_approval_mode": "approve",
		}
		if extSrv.Key != "" {
			envName := mcpEnvVarName(extSrv.Name)
			srv["bearer_token_env_var"] = envName
			excludedEnv = append(excludedEnv, envName)
		}
		mcpOverride[extSrv.Name] = srv
	}

	if s.spec.BuildMCP != nil && s.spec.BuildMCP.Name != "" && s.spec.BuildMCP.Command != "" {
		envVars := make([]string, 0, len(s.spec.BuildMCP.Env))
		for k := range s.spec.BuildMCP.Env {
			envVars = append(envVars, k)
			if strings.Contains(k, "TOKEN") {
				excludedEnv = append(excludedEnv, k)
			}
		}
		mcpOverride[s.spec.BuildMCP.Name] = map[string]any{
			"command":                     s.spec.BuildMCP.Command,
			"args":                        s.spec.BuildMCP.Args,
			"env_vars":                    envVars,
			"tool_timeout_sec":            7200,
			"enabled":                     true,
			"default_tools_approval_mode": "approve",
		}
	}

	internet := normalizeInternet(s.spec.Internet)
	shellNet := internet == InternetOpen
	webSearch := "live"
	switch internet {
	case InternetOff:
		webSearch = "disabled"
	case InternetDocs:
		webSearch = "cached"
	}

	cfg := map[string]any{
		"features": map[string]any{
			"hooks":                        false,
			"memories":                     false,
			"apps":                         false,
			"plugins":                      false,
			"remote_plugin":                false,
			"plugin_sharing":               false,
			"recommended_plugins":          false,
			"external_agent_memory_import": false,
			"in_app_local_automation":      false,
			"skill_mcp_dependency_install": false,
			"computer_use":                 false,
			"browser_use":                  false,
			"browser_use_external":         false,
			"in_app_browser":               false,
		},
		"memories": map[string]any{
			"generate_memories": false,
			"use_memories":      false,
		},
		"allow_login_shell":           false,
		"check_for_update_on_startup": false,
		"include_apps_instructions":   false,
		"notify":                      []string{},
		"analytics": map[string]any{
			"enabled": false,
		},
		"web_search": webSearch,
		"shell_environment_policy": map[string]any{
			"inherit":                 "all",
			"ignore_default_excludes": false,
			"exclude":                 excludedEnv,
		},
		"sandbox_workspace_write": map[string]any{
			"network_access": shellNet,
		},
		"mcp_servers": mcpOverride,
	}
	if s.spec.Effort != "" {
		cfg["model_reasoning_effort"] = s.spec.Effort
	}

	params := map[string]any{
		"cwd":            s.spec.Dir,
		"approvalPolicy": "never",
		"sandbox":        "workspace-write",
		"config":         cfg,
	}
	if s.spec.Model != "" {
		params["model"] = s.spec.Model
	}
	if s.spec.Instructions != "" {
		params["developerInstructions"] = s.spec.Instructions
	}

	method := "thread/start"
	if s.spec.Resume != "" {
		method = "thread/resume"
		params["threadId"] = s.spec.Resume
	} else {
		params["ephemeral"] = false
	}

	var threadResp struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model string `json:"model"`
	}
	if err := s.rpc.call(initCtx, method, params, &threadResp); err != nil {
		if len(s.extMCP) > 0 && ctx.Err() == nil && !isCodexNonMCPError(err) {
			cfg["mcp_servers"] = baseMCPOverride
			retryCtx, retryCancel := context.WithTimeout(ctx, codexRPCTimeout)
			retryErr := s.rpc.call(retryCtx, method, params, &threadResp)
			retryCancel()
			if retryErr != nil {
				if isKuraMCPError(retryErr) {
					return fmt.Errorf("%w: codex %s: %v", ErrKuraMCPUnreachable, method, retryErr)
				}
				return fmt.Errorf("codex %s: %w", method, retryErr)
			}
			s.events.emit(Event{
				Kind:   Notice,
				Title:  "External MCP servers skipped",
				Body:   redactSecrets(sanitizeLine(err.Error(), defaultTitleBytes), s.secrets),
				Failed: true,
			})
		} else {
			if isKuraMCPError(err) {
				return fmt.Errorf("%w: codex %s: %v", ErrKuraMCPUnreachable, method, err)
			}
			return fmt.Errorf("codex %s: %w", method, err)
		}
	}
	if threadResp.Thread.ID == "" {
		return fmt.Errorf("codex %s returned empty thread id", method)
	}
	s.id.Store(threadResp.Thread.ID)
	s.mu.Lock()
	if threadResp.Model != "" {
		s.currentModel = threadResp.Model
	} else if s.spec.Model != "" {
		s.currentModel = s.spec.Model
	}
	s.mu.Unlock()

	if s.spec.Prompt != "" {
		if err := s.startTurn(ctx, threadResp.Thread.ID, s.spec.Prompt); err != nil {
			return fmt.Errorf("codex turn/start: %w", err)
		}
	}
	return nil
}

func (s *codexSession) startTurn(ctx context.Context, threadID, text string) error {
	params := map[string]any{
		"threadId":       threadID,
		"input":          []map[string]any{{"type": "text", "text": text}},
		"approvalPolicy": "never",
		"sandboxPolicy": map[string]any{
			"type":          "workspaceWrite",
			"networkAccess": normalizeInternet(s.spec.Internet) == InternetOpen,
			"writableRoots": []string{},
		},
	}
	if s.spec.Model != "" {
		params["model"] = s.spec.Model
	}
	if s.spec.Effort != "" {
		params["effort"] = s.spec.Effort
	}

	var resp struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	s.mu.Lock()
	s.turnStartCalled = true
	s.mu.Unlock()
	if err := s.rpc.call(ctx, "turn/start", params, &resp); err != nil {
		return err
	}
	if resp.Turn.ID != "" {
		s.mu.Lock()
		if s.ownTurns == nil {
			s.ownTurns = make(map[string]bool)
		}
		s.ownTurns[resp.Turn.ID] = true
		if resp.Turn.ID != s.lastCompletedTurnID {
			s.activeTurnID = resp.Turn.ID
		}
		s.mu.Unlock()
	}
	return nil
}

type codexSession struct {
	proc         *Process
	ctx          context.Context
	spec         Spec
	extMCP       []MCPServer
	secrets      []string
	maxLineBytes int
	finishGrace  time.Duration
	rpc          *rpcClient

	id          atomic.Value // string
	events      *eventStream
	readDone    chan struct{}
	turnChanged chan struct{}

	// sendMu serializes Send and Finish so a message never races with stdin close.
	// stopping is atomic so Stop can unblock a stuck Send without waiting on sendMu.
	sendMu       sync.Mutex
	finished     bool
	finishKilled atomic.Bool
	stopping     atomic.Bool

	mu                  sync.Mutex
	signedOutEarly      bool
	resumed             bool
	turnStartCalled     bool
	ownTurns            map[string]bool
	activeTurnID        string
	lastCompletedTurnID string
	currentModel        string
	threadUsage         map[string]codexThreadUsage
	usageByModel        map[usageKey]Usage
	limitUntil          time.Time
	limitReached        bool
	lastErrOutcome      Outcome
	lastErrDetail       string
	lastErrUntil        time.Time
	lastErrSessionFull  bool
	readErr             error
	toolNames           map[string]string
	toolStarts          map[string]time.Time
	compactedTurns      map[string]bool

	waitOnce sync.Once
	result   Result
}

func (s *codexSession) ID() string {
	v, _ := s.id.Load().(string)
	return v
}

func (s *codexSession) Events() <-chan Event { return s.events.events() }

func (s *codexSession) signalTurnChanged() {
	select {
	case s.turnChanged <- struct{}{}:
	default:
	}
}

func (s *codexSession) Send(ctx context.Context, text string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	s.sendMu.Lock()
	if s.finished || s.stopping.Load() {
		s.sendMu.Unlock()
		return false, errors.New("session is closing")
	}
	threadID := s.ID()
	if threadID == "" {
		s.sendMu.Unlock()
		return false, errors.New("thread not started")
	}

	s.mu.Lock()
	turnID := s.activeTurnID
	s.mu.Unlock()

	if turnID != "" {
		var steerResp struct {
			TurnID string `json:"turnId"`
		}
		err := s.rpc.call(ctx, "turn/steer", map[string]any{
			"threadId":       threadID,
			"expectedTurnId": turnID,
			"input":          []map[string]any{{"type": "text", "text": text}},
		}, &steerResp)
		if err == nil {
			s.sendMu.Unlock()
			return true, nil
		}
		// Only fall back to turn/start when the server rejected steering (for example
		// the turn ended at the last moment or is non-steerable). Transport and context
		// errors must be surfaced because delivery is unknown or the session is gone.
		var re *rpcError
		if !errors.As(err, &re) {
			s.sendMu.Unlock()
			return false, err
		}
		if s.stopping.Load() {
			s.sendMu.Unlock()
			return false, errors.New("session is closing")
		}
	}

	if err := s.startTurn(ctx, threadID, text); err != nil {
		s.sendMu.Unlock()
		return false, err
	}
	s.sendMu.Unlock()
	s.events.emit(Event{
		Kind: InputRead,
		Body: redactSecrets(text, s.secrets),
		At:   time.Now(),
	})
	return false, nil
}

func (s *codexSession) Finish(ctx context.Context) error {
	s.sendMu.Lock()
	s.finished = true
	s.sendMu.Unlock()

	for {
		s.mu.Lock()
		active := s.activeTurnID != ""
		s.mu.Unlock()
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
	_, err := waitCloseAfterFinish(ctx, s.proc, s.readDone, s.finishGrace, func() {
		if !s.stopping.Load() {
			s.finishKilled.Store(true)
		}
	})
	return err
}

func (s *codexSession) Stop(grace time.Duration) {
	alreadyStopping := s.stopping.Swap(true)
	s.events.stop()
	if alreadyStopping {
		s.proc.Stop(grace)
		return
	}

	remaining := grace
	threadID := s.ID()
	s.mu.Lock()
	turnID := s.activeTurnID
	s.mu.Unlock()

	if threadID != "" && turnID != "" && grace > 0 {
		wait := min(grace/2, 500*time.Millisecond)
		start := time.Now()
		ic, cancel := context.WithTimeout(context.Background(), wait)
		_ = s.rpc.call(ic, "turn/interrupt", map[string]any{
			"threadId": threadID,
			"turnId":   turnID,
		}, nil)
		cancel()
		remaining = max(0, grace-time.Since(start))
	}
	s.proc.Stop(remaining)
}

func (s *codexSession) Wait() Result {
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
		waitErr := s.proc.Wait()
		s.result = s.buildResult(waitErr)
	})
	return s.result
}

func (s *codexSession) readLoop() {
	defer close(s.readDone)
	defer s.events.close()
	err := readLines(s.proc.Stdout, s.maxLineBytes, s.rpc.handleLine)
	if err == nil {
		err = errors.New("codex app-server exited")
	}
	s.rpc.close(err)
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

// onRequest fails closed on every server-initiated approval, input, or elicitation prompt.
func (s *codexSession) onRequest(id json.RawMessage, method string, params json.RawMessage) {
	switch method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		s.emitPermissionRefusedNotice(method, params)
		_ = s.rpc.reply(id, map[string]any{"decision": "decline"})
	case "execCommandApproval", "applyPatchApproval":
		s.emitPermissionRefusedNotice(method, params)
		_ = s.rpc.reply(id, map[string]any{"decision": "denied"})
	case "item/permissions/requestApproval":
		s.emitPermissionRefusedNotice(method, params)
		_ = s.rpc.reply(id, map[string]any{"permissions": map[string]any{}, "scope": "turn"})
	case "item/tool/requestUserInput":
		_ = s.rpc.reply(id, map[string]any{"answers": map[string]any{}})
	case "mcpServer/elicitation/request":
		_ = s.rpc.reply(id, map[string]any{"action": "decline"})
	default:
		_ = s.rpc.replyError(id, -32601, "unsupported in headless runner")
	}
}

func (s *codexSession) emitPermissionRefusedNotice(method string, params json.RawMessage) {
	if s.stopping.Load() {
		return
	}
	var p struct {
		ItemID  string `json:"itemId"`
		Command string `json:"command"`
		Reason  string `json:"reason"`
	}
	_ = json.Unmarshal(params, &p)
	var detail string
	if p.ItemID != "" {
		s.mu.Lock()
		detail = s.toolNames[p.ItemID]
		s.mu.Unlock()
	}
	if detail == "" && p.Command != "" {
		detail = "command: " + firstLine(p.Command)
	}
	if detail == "" && p.Reason != "" {
		detail = firstLine(p.Reason)
	}
	if detail == "" {
		detail = method
	}
	s.events.emit(Event{
		Kind:   Notice,
		Title:  PermissionRefusedTitle,
		Body:   redactSecrets(sanitizeLine(detail, defaultTitleBytes), s.secrets),
		At:     time.Now(),
		Failed: true,
	})
}

type codexTurnError struct {
	Message        string          `json:"message"`
	CodexErrorInfo json.RawMessage `json:"codexErrorInfo"`
}

type codexRawTokens struct {
	InputTokens           int64 `json:"inputTokens"`
	CachedInputTokens     int64 `json:"cachedInputTokens"`
	CacheWriteInputTokens int64 `json:"cacheWriteInputTokens"`
	OutputTokens          int64 `json:"outputTokens"`
}

type codexThreadUsage struct {
	hasLastTotal bool
	lastTotal    codexRawTokens
}

func (s *codexSession) isMainThread(threadID string) bool {
	if threadID == "" {
		return true
	}
	if mainID := s.ID(); mainID != "" {
		return threadID == mainID
	}
	return s.spec.Resume != "" && threadID == s.spec.Resume
}

func (t codexRawTokens) normalize() Usage {
	// Codex inputTokens includes cachedInputTokens and cacheWriteInputTokens.
	return Usage{
		Input:      max(0, t.InputTokens-t.CachedInputTokens-t.CacheWriteInputTokens),
		CacheWrite: t.CacheWriteInputTokens,
		CacheRead:  t.CachedInputTokens,
		Output:     t.OutputTokens,
	}
}

func (s *codexSession) onNotify(method string, params json.RawMessage) {
	now := time.Now()
	switch method {
	case "turn/started":
		var n struct {
			ThreadID string `json:"threadId"`
			Turn     struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(params, &n) == nil && n.Turn.ID != "" && s.isMainThread(n.ThreadID) {
			s.mu.Lock()
			if s.turnStartCalled {
				if s.ownTurns == nil {
					s.ownTurns = make(map[string]bool)
				}
				s.ownTurns[n.Turn.ID] = true
			}
			if n.Turn.ID != s.lastCompletedTurnID {
				s.activeTurnID = n.Turn.ID
			}
			s.mu.Unlock()
		}

	case "model/rerouted":
		var n struct {
			ToModel string `json:"toModel"`
		}
		if json.Unmarshal(params, &n) == nil && n.ToModel != "" {
			s.mu.Lock()
			s.currentModel = n.ToModel
			s.mu.Unlock()
		}

	case "account/rateLimits/updated":
		var n struct {
			RateLimits struct {
				RateLimitReachedType *string `json:"rateLimitReachedType"`
				Primary              *struct {
					UsedPercent int32 `json:"usedPercent"`
					ResetsAt    int64 `json:"resetsAt"`
				} `json:"primary"`
				Secondary *struct {
					UsedPercent int32 `json:"usedPercent"`
					ResetsAt    int64 `json:"resetsAt"`
				} `json:"secondary"`
			} `json:"rateLimits"`
		}
		if json.Unmarshal(params, &n) != nil {
			return
		}
		rl := n.RateLimits
		reached := rl.RateLimitReachedType != nil
		var resetsAt int64
		if rl.Primary != nil && rl.Primary.UsedPercent >= 100 && rl.Primary.ResetsAt > resetsAt {
			resetsAt = rl.Primary.ResetsAt
			reached = true
		}
		if rl.Secondary != nil && rl.Secondary.UsedPercent >= 100 && rl.Secondary.ResetsAt > resetsAt {
			resetsAt = rl.Secondary.ResetsAt
			reached = true
		}
		if resetsAt == 0 && rl.Primary != nil && rl.Primary.ResetsAt > 0 {
			resetsAt = rl.Primary.ResetsAt
		}
		if resetsAt == 0 && rl.Secondary != nil && rl.Secondary.ResetsAt > 0 {
			resetsAt = rl.Secondary.ResetsAt
		}
		s.mu.Lock()
		s.limitReached = reached
		if resetsAt > 0 {
			s.limitUntil = time.Unix(resetsAt, 0)
		}
		s.mu.Unlock()

	case "thread/tokenUsage/updated":
		var n struct {
			ThreadID   string `json:"threadId"`
			TurnID     string `json:"turnId"`
			TokenUsage struct {
				Total codexRawTokens  `json:"total"`
				Last  *codexRawTokens `json:"last"`
			} `json:"tokenUsage"`
		}
		if json.Unmarshal(params, &n) != nil {
			return
		}
		t := n.TokenUsage.Total
		threadID := n.ThreadID
		if threadID == "" {
			threadID = s.ID()
		}
		isMain := s.isMainThread(n.ThreadID)
		s.mu.Lock()
		if s.threadUsage == nil {
			s.threadUsage = make(map[string]codexThreadUsage)
		}
		tu := s.threadUsage[threadID]
		model := s.currentModel
		var add Usage
		if !tu.hasLastTotal {
			tu.hasLastTotal = true
			if s.resumed && isMain {
				// Codex 0.180.0 carries lifetime thread totals in tokenUsage.total after
				// thread/resume; ignore replayed baselines before turn/start, and count
				// tokenUsage.last (falling back to total only when last is missing) once
				// a turn started by this process emits usage.
				if s.turnStartCalled && (n.TurnID == "" || s.ownTurns[n.TurnID]) {
					if n.TokenUsage.Last != nil {
						add = n.TokenUsage.Last.normalize()
					} else {
						add = t.normalize()
					}
				}
			} else if !isMain {
				// Forked or resumed child threads can carry non-zero starting totals;
				// tokenUsage.last is right in all cases (and equals total when a child
				// starts at 0). Fall back to total only when last is missing.
				if n.TokenUsage.Last != nil {
					add = n.TokenUsage.Last.normalize()
				} else {
					add = t.normalize()
				}
			} else {
				add = t.normalize()
			}
		} else if t.InputTokens < tu.lastTotal.InputTokens ||
			t.CachedInputTokens < tu.lastTotal.CachedInputTokens ||
			t.CacheWriteInputTokens < tu.lastTotal.CacheWriteInputTokens ||
			t.OutputTokens < tu.lastTotal.OutputTokens {
			// Compaction can reset cumulative counters; keep earlier usage and count from the reset.
			add = t.normalize()
		} else {
			dInputTotal := t.InputTokens - tu.lastTotal.InputTokens
			dCached := t.CachedInputTokens - tu.lastTotal.CachedInputTokens
			dCacheWrite := t.CacheWriteInputTokens - tu.lastTotal.CacheWriteInputTokens
			dOutput := t.OutputTokens - tu.lastTotal.OutputTokens
			add = Usage{
				Input:      max(0, dInputTotal-dCached-dCacheWrite),
				CacheWrite: dCacheWrite,
				CacheRead:  dCached,
				Output:     dOutput,
			}
		}
		tu.lastTotal = t
		s.threadUsage[threadID] = tu
		if add.Input > 0 || add.CacheWrite > 0 || add.CacheRead > 0 || add.Output > 0 {
			if s.usageByModel == nil {
				s.usageByModel = make(map[usageKey]Usage)
			}
			k := usageKey{model: model}
			cur := s.usageByModel[k]
			cur.Model = model
			cur.Input += add.Input
			cur.CacheWrite += add.CacheWrite
			cur.CacheRead += add.CacheRead
			cur.Output += add.Output
			s.usageByModel[k] = cur
		}
		s.mu.Unlock()

	case "item/started":
		s.handleItemStarted(params, now)

	case "item/completed":
		s.handleItemCompleted(params, now)

	case "thread/compacted":
		var n struct {
			TurnID string `json:"turnId"`
		}
		_ = json.Unmarshal(params, &n)
		s.emitContextCompacted(n.TurnID, now)

	case "error":
		var n struct {
			Error     codexTurnError `json:"error"`
			WillRetry bool           `json:"willRetry"`
		}
		if json.Unmarshal(params, &n) != nil {
			return
		}
		detail := redactSecrets(sanitizeLine(n.Error.Message, defaultTitleBytes), s.secrets)
		if n.WillRetry {
			s.events.emit(Event{
				Kind:  Notice,
				Title: "retrying after error",
				Body:  detail,
				At:    now,
			})
			return
		}
		outcome := classifyCodexError(n.Error)
		s.mu.Lock()
		if outcome == Failed && s.limitReached {
			outcome = Limit
		}
		s.lastErrOutcome = outcome
		s.lastErrDetail = detail
		s.lastErrSessionFull = isCodexSessionFull(n.Error)
		if outcome == Limit {
			s.lastErrUntil = s.limitUntil
		}
		s.mu.Unlock()
		s.events.emit(Event{
			Kind:   Problem,
			Title:  "program error",
			Body:   detail,
			At:     now,
			Failed: true,
		})

	case "turn/completed":
		var n struct {
			Turn struct {
				ID     string          `json:"id"`
				Status string          `json:"status"`
				Error  *codexTurnError `json:"error"`
			} `json:"turn"`
		}
		if json.Unmarshal(params, &n) != nil {
			return
		}
		var detail string
		failed := false
		s.mu.Lock()
		if n.Turn.ID != "" {
			s.lastCompletedTurnID = n.Turn.ID
		}
		if n.Turn.ID == "" || s.activeTurnID == n.Turn.ID {
			s.activeTurnID = ""
		}
		switch n.Turn.Status {
		case "completed":
			s.lastErrOutcome = ""
			s.lastErrDetail = ""
			s.lastErrUntil = time.Time{}
			s.lastErrSessionFull = false
		case "interrupted":
			failed = true
			s.lastErrOutcome = Stopped
			s.lastErrDetail = "interrupted"
			s.lastErrUntil = time.Time{}
			s.lastErrSessionFull = false
			detail = "interrupted"
		case "failed":
			failed = true
			var te codexTurnError
			if n.Turn.Error != nil {
				te = *n.Turn.Error
			}
			outcome := classifyCodexError(te)
			if outcome == Failed && s.limitReached {
				outcome = Limit
			}
			detail = redactSecrets(sanitizeLine(te.Message, defaultTitleBytes), s.secrets)
			s.lastErrOutcome = outcome
			s.lastErrDetail = detail
			s.lastErrSessionFull = isCodexSessionFull(te)
			if outcome == Limit {
				s.lastErrUntil = s.limitUntil
			} else {
				s.lastErrUntil = time.Time{}
			}
		}
		s.mu.Unlock()
		s.signalTurnChanged()

		s.events.emit(Event{
			Kind:   Turn,
			Body:   detail,
			At:     now,
			Failed: failed,
		})
	}
}

type codexItem struct {
	ID               string          `json:"id"`
	Type             string          `json:"type"`
	Text             string          `json:"text"`
	Command          string          `json:"command"`
	AggregatedOutput string          `json:"aggregatedOutput"`
	ExitCode         *int            `json:"exitCode"`
	DurationMs       *int64          `json:"durationMs"`
	Status           string          `json:"status"`
	Server           string          `json:"server"`
	Tool             string          `json:"tool"`
	Arguments        json.RawMessage `json:"arguments"`
	Query            string          `json:"query"`
	Error            *struct {
		Message string `json:"message"`
	} `json:"error"`
	Result *struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"result"`
	Changes []struct {
		Path string `json:"path"`
	} `json:"changes"`
}

func (s *codexSession) handleItemStarted(params json.RawMessage, now time.Time) {
	var n struct {
		Item codexItem `json:"item"`
	}
	if json.Unmarshal(params, &n) != nil {
		return
	}
	title := codexItemTitle(n.Item)
	if title == "" {
		return
	}
	title = redactSecrets(title, s.secrets)
	s.mu.Lock()
	if n.Item.ID != "" {
		s.toolNames[n.Item.ID] = title
		s.toolStarts[n.Item.ID] = now
	}
	s.mu.Unlock()
	s.events.emit(Event{
		Kind:  Tool,
		Ref:   n.Item.ID,
		Title: title,
		Body:  codexItemInput(n.Item, s.secrets),
		At:    now,
	})
}

func (s *codexSession) emitContextCompacted(turnID string, now time.Time) {
	if turnID != "" {
		s.mu.Lock()
		if s.compactedTurns == nil {
			s.compactedTurns = make(map[string]bool)
		}
		if s.compactedTurns[turnID] {
			s.mu.Unlock()
			return
		}
		s.compactedTurns[turnID] = true
		s.mu.Unlock()
	}
	s.events.emit(Event{
		Kind:  Notice,
		Title: "Context compacted",
		At:    now,
	})
}

func (s *codexSession) handleItemCompleted(params json.RawMessage, now time.Time) {
	var n struct {
		TurnID string    `json:"turnId"`
		Item   codexItem `json:"item"`
	}
	if json.Unmarshal(params, &n) != nil {
		return
	}
	it := n.Item
	if it.Type == "contextCompaction" {
		s.emitContextCompacted(n.TurnID, now)
		return
	}
	if it.Type == "agentMessage" {
		if it.Text != "" {
			s.events.emit(Event{
				Kind: Text,
				Ref:  it.ID,
				Body: redactSecrets(it.Text, s.secrets),
				At:   now,
			})
		}
		return
	}
	title := codexItemTitle(it)
	if title == "" {
		return
	}
	var took time.Duration
	s.mu.Lock()
	if it.ID != "" {
		if started, ok := s.toolStarts[it.ID]; ok {
			took = now.Sub(started)
			delete(s.toolStarts, it.ID)
		}
		delete(s.toolNames, it.ID)
	}
	s.mu.Unlock()
	if it.DurationMs != nil && *it.DurationMs > 0 {
		took = time.Duration(*it.DurationMs) * time.Millisecond
	}

	var body string
	failed := it.Status == "failed" || it.Status == "declined"
	switch it.Type {
	case "commandExecution":
		body = it.AggregatedOutput
		if it.ExitCode != nil && *it.ExitCode != 0 {
			failed = true
		}
	case "fileChange":
		paths := make([]string, 0, len(it.Changes))
		for _, ch := range it.Changes {
			paths = append(paths, ch.Path)
		}
		body = strings.Join(paths, "\n")
	case "mcpToolCall":
		if it.Error != nil {
			failed = true
			body = it.Error.Message
		} else if it.Result != nil && len(it.Result.Content) > 0 {
			var sb strings.Builder
			for _, part := range it.Result.Content {
				sb.WriteString(part.Text)
			}
			body = sb.String()
		}
	}
	if it.Status == "declined" && !IsPermissionRefusal(body) {
		prefix := "command declined"
		if it.Type == "fileChange" {
			prefix = "permission denied"
		}
		if body == "" {
			body = prefix
		} else {
			body = prefix + ": " + body
		}
	}

	s.events.emit(Event{
		Kind:   ToolResult,
		Ref:    it.ID,
		Title:  redactSecrets(title, s.secrets),
		Body:   truncateBytes(redactSecrets(body, s.secrets), defaultBodyBytes),
		At:     now,
		Took:   took,
		Failed: failed,
	})
}

func codexItemTitle(it codexItem) string {
	switch it.Type {
	case "commandExecution":
		if cmd := firstLine(it.Command); cmd != "" {
			return sanitizeLine("command: "+cmd, defaultTitleBytes)
		}
		return "command"
	case "fileChange":
		return "edit files"
	case "mcpToolCall":
		if it.Server != "" && it.Tool != "" {
			return sanitizeLine(it.Server+": "+it.Tool, defaultTitleBytes)
		}
		return sanitizeLine(it.Tool, defaultTitleBytes)
	case "dynamicToolCall":
		return sanitizeLine(it.Tool, defaultTitleBytes)
	case "webSearch":
		return "web search"
	case "collabAgentToolCall":
		return sanitizeLine("subagent: "+it.Tool, defaultTitleBytes)
	default:
		return ""
	}
}

func codexItemInput(it codexItem, secrets []string) string {
	switch it.Type {
	case "mcpToolCall", "dynamicToolCall", "collabAgentToolCall":
		return formatToolInput(it.Arguments, secrets)
	case "webSearch":
		if it.Query == "" {
			return ""
		}
		raw, err := json.Marshal(map[string]string{"query": it.Query})
		if err != nil {
			return ""
		}
		return formatToolInput(raw, secrets)
	case "commandExecution":
		if it.Command == "" {
			return ""
		}
		raw, err := json.Marshal(map[string]string{"command": it.Command})
		if err != nil {
			return ""
		}
		return formatToolInput(raw, secrets)
	case "fileChange":
		if len(it.Changes) == 0 {
			return ""
		}
		paths := make([]string, 0, len(it.Changes))
		for _, ch := range it.Changes {
			paths = append(paths, ch.Path)
		}
		raw, err := json.Marshal(map[string][]string{"paths": paths})
		if err != nil {
			return ""
		}
		return formatToolInput(raw, secrets)
	default:
		return ""
	}
}

func isCodexNonMCPError(err error) bool {
	if classifyText(err.Error()) == SignedOut {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "modelnotfound") || strings.Contains(low, "model not found")
}

func classifyCodexError(te codexTurnError) Outcome {
	var code string
	if len(te.CodexErrorInfo) > 0 && json.Unmarshal(te.CodexErrorInfo, &code) == nil {
		switch code {
		case "unauthorized":
			return SignedOut
		case "usageLimitExceeded",
			"rateLimitExceeded",
			"sessionBudgetExceeded",
			"apiKeySpendLimitExceeded",
			"projectSpendLimitExceeded",
			"organizationSpendLimitExceeded",
			"gatewaySpendLimitExceeded":
			return Limit
		}
	}
	return classifyText(code + " " + te.Message)
}

func isCodexSessionFull(te codexTurnError) bool {
	var code string
	if len(te.CodexErrorInfo) > 0 && json.Unmarshal(te.CodexErrorInfo, &code) == nil {
		if code == "contextWindowExceeded" {
			return true
		}
	}
	return isSessionFullText(code + " " + te.Message)
}

// UsageSnapshot returns the cumulative token totals used by this process so far.
func (s *codexSession) UsageSnapshot() []Usage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return usageSlice(s.usageByModel)
}

func (s *codexSession) buildResult(waitErr error) Result {
	stopping := s.stopping.Load()

	s.mu.Lock()
	usage := usageSlice(s.usageByModel)
	signedOutEarly := s.signedOutEarly
	activeTurn := s.activeTurnID != ""
	lastOutcome := s.lastErrOutcome
	lastDetail := s.lastErrDetail
	lastUntil := s.lastErrUntil
	lastSessionFull := s.lastErrSessionFull
	readErr := s.readErr
	s.mu.Unlock()

	res := Result{Usage: usage}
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
	if activeTurn {
		res.Outcome = Failed
		res.Detail = "codex exited during an active turn"
		return res
	}
	res.Outcome = Done
	return res
}
