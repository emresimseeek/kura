package program

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	claudeDefaultBin    = "claude"
	claudeCheckTimeout  = 10 * time.Second
	claudeMaxInputBytes = 10 << 20
	claudeMCPServerName = "kura"
	claudeMCPKeyEnvVar  = "KURA_API_KEY"
)

// ClaudeCLI runs the unmodified Claude Code CLI (`claude -p`) with stream-json on stdin and stdout.
//
// Isolation and limits enforced for each session:
//   - `--setting-sources ""` skips user, project, and local settings files (including repo hooks
//     in .claude/settings.json) while keeping the user's own sign-in intact. `--bare` is NOT used
//     because it disables subscription login.
//   - `--strict-mcp-config` with a private 0600 mcp.json ignores .mcp.json, ~/.claude.json, and
//     plugin MCP servers. The Kura key is passed only via KURA_API_KEY and external MCP server
//     keys only via KURA_MCP_KEY_<NAME> env vars, referenced as `${VAR}` in mcp.json, never on
//     argv or in the config file.
//   - `--settings` passes a private 0600 settings.json turning off hooks, claude.ai connectors,
//     auto-memory, and commit/PR/sessionUrl attribution lines, blocking built-in file writes
//     outside the worktree, and enabling the OS sandbox with failIfUnavailable=true.
//   - `--permission-mode acceptEdits`, `--permission-prompts none`, `--disallowedTools
//     AskUserQuestion`, `permissions.allow: ["mcp__kura", ...]` (verified on 2.1.358 to run
//     mutating MCP tools with readOnlyHint=false, destructiveHint=true), and
//     `sandbox.autoAllowBashIfSandboxed=true` allow edits, configured MCP tools, and sandboxed
//     commands without asking a person in the terminal.
//   - Spec.Internet="off" disallows `WebSearch` and `WebFetch`, omits external MCP servers, and
//     keeps `sandbox.network.allowedDomains` restricted to MCPURL without `allowLocalBinding`.
//     "docs" disallows `WebFetch`, allows `WebSearch` and external MCP servers, and keeps the
//     Bash sandbox closed. "read" allows `WebSearch`, `WebFetch`, and external MCP servers
//     while keeping the Bash sandbox closed. "open" also enables `allowLocalBinding` and
//     `allowedDomains: ["*"]`.
//     (`WebSearch` and `WebFetch` must appear in `permissions.allow` so `--permission-prompts
//     none` does not silently deny them.)
//   - `MCP_TIMEOUT=10000` bounds MCP startup; failed servers reported in `system init` emit a
//     notice without stopping the session.
//
// What Claude Code cannot restrict here:
//
//   - Shell commands spawned by Bash may inherit KURA_API_KEY and external MCP key env vars
//     from the claude process env.
//
//   - Local MCP clients, `WebFetch`, and Claude's own internal files run outside the Bash
//     sandbox, so `sandbox.network` cannot block `WebFetch` from reaching localhost, private, or
//     link-local addresses in "read" mode.
//
//   - Managed (enterprise/MDM) settings and hooks still apply; native Windows has no Bash sandbox.
//
//   - Repo instruction files (such as CLAUDE.md) are still read as text.
//
//   - When Spec.Internet is not "open" and MCPURL is localhost/127.0.0.1, Bash may not reach it
//     because `allowLocalBinding` is kept false (Claude's own MCP client runs outside Bash).
//
//   - When Spec.Internet is "open", Claude's Bash sandbox has no documented unrestricted-network
//     switch while keeping filesystem sandboxing on; `allowedDomains: ["*"]` is not a
//     documented wildcard for remote hosts.
//
//   - An unknown or refused `--model` exits 1 with `[claude-code:unrecognized_model]` and
//     `is_error: true` without falling back to another model (verified on 2.1.358).
//
// Agents do not commit; the runner commits after each turn using its own git folder and index.
type ClaudeCLI struct {
	// Binary overrides the executable name or path (defaults to "claude").
	Binary string
	// MaxLineBytes caps a single stdout JSON line (defaults to DefaultMaxLineBytes).
	MaxLineBytes int
	extraEnv     []string
	finishGrace  time.Duration
}

var _ Program = (*ClaudeCLI)(nil)

// Name returns the program name used in Kura.
func (c *ClaudeCLI) Name() string { return ClaudeCode }

func (c *ClaudeCLI) bin() string {
	if c != nil && c.Binary != "" {
		return c.Binary
	}
	return claudeDefaultBin
}

func (c *ClaudeCLI) maxLineBytes() int {
	if c != nil && c.MaxLineBytes > 0 {
		return c.MaxLineBytes
	}
	return DefaultMaxLineBytes
}

const (
	claudeMCPTimeoutMs     = "10000"
	claudeOAuthTokenEnvVar = "CLAUDE_CODE_OAUTH_TOKEN"
)

func claudeEnv(extra []string, key string, ext []MCPServer, buildMCP *LocalMCPServer) []string {
	parts := append(envFromHost("CLAUDE_CONFIG_DIR", claudeOAuthTokenEnvVar),
		"ENABLE_CLAUDEAI_MCP_SERVERS=false",
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",
		"DISABLE_AUTOUPDATER=1",
		"MCP_TIMEOUT="+claudeMCPTimeoutMs,
	)
	groups := [][]string{parts, extra}
	var keys []string
	if key != "" {
		keys = append(keys, claudeMCPKeyEnvVar+"="+key)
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

func claudeSecrets(spec Spec, extra []string) []string {
	out := specSecrets(spec)
	add := func(v string) {
		if len(v) >= 8 && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	add(os.Getenv(claudeOAuthTokenEnvVar))
	for _, kv := range extra {
		if k, v, ok := strings.Cut(kv, "="); ok && k == claudeOAuthTokenEnvVar {
			add(v)
		}
	}
	for _, kv := range spec.Env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == claudeOAuthTokenEnvVar {
			add(v)
		}
	}
	return out
}

// Check inspects the installed Claude Code binary and sign-in status without using tokens.
// Account names, emails, and organization details are never returned.
func (c *ClaudeCLI) Check(ctx context.Context) (Status, error) {
	if !platformSupported {
		return Status{Detail: ErrUnsupported.Error()}, nil
	}
	path, err := exec.LookPath(c.bin())
	if err != nil {
		return Status{Detail: "claude is not installed"}, nil
	}
	if hint := hiddenNodeManagerHint(ClaudeCode, path, os.Getenv("HOME")); hint != "" {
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
	checkCtx, cancel := context.WithTimeout(ctx, claudeCheckTimeout)
	defer cancel()

	env := claudeEnv(c.extraEnv, "", nil, nil)
	wall := WallSpec{
		Program:   ClaudeCode,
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

	authOut, _, _, authErr := runWallCommand(checkCtx, wall, path, []string{"auth", "status", "--json"}, env, 16<<10)
	if checkCtx.Err() != nil {
		return Status{Version: ver}, checkCtx.Err()
	}
	var auth struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if json.Unmarshal([]byte(authOut), &auth) == nil && (auth.LoggedIn || (auth.AuthMethod != "" && auth.AuthMethod != "none")) {
		return Status{
			Version:  ver,
			SignedIn: true,
			Models:   c.listModels(checkCtx, wall, path, env),
		}, nil
	}
	if authErr != nil && authOut == "" {
		return Status{Version: ver, SignedIn: false, Detail: "run claude auth login"}, nil
	}
	return Status{Version: ver, SignedIn: false, Detail: "run claude auth login"}, nil
}

// listModels queries Claude Code's stream-json initialize control handshake without sending
// a prompt or spending tokens. Any failure returns nil so sign-in status is unaffected.
func (c *ClaudeCLI) listModels(ctx context.Context, wall WallSpec, binPath string, env []string) []Model {
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--setting-sources", "",
		"--strict-mcp-config",
		"--mcp-config", `{"mcpServers":{}}`,
		"--permission-prompts", "none",
		"--disable-slash-commands",
	}
	proc, err := startProcessWithWall(ctx, binPath, args, "", env, &wall)
	if err != nil {
		return nil
	}

	rawCh := make(chan json.RawMessage, 1)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		lines := 0
		errStop := errors.New("done")
		_ = readLines(proc.Stdout, claudeInitMaxBytes, func(line []byte) error {
			lines++
			var msg struct {
				Type     string `json:"type"`
				Response struct {
					Subtype   string `json:"subtype"`
					RequestID string `json:"request_id"`
					Response  struct {
						Models json.RawMessage `json:"models"`
					} `json:"response"`
				} `json:"response"`
			}
			if json.Unmarshal(line, &msg) == nil && msg.Type == "control_response" && msg.Response.RequestID == "models" {
				if msg.Response.Subtype == "success" {
					rawCh <- msg.Response.Response.Models
				}
				return errStop
			}
			if lines >= claudeInitMaxLines {
				return errStop
			}
			return nil
		})
	}()

	defer func() {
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

	req := `{"type":"control_request","request_id":"models","request":{"subtype":"initialize"}}` + "\n"
	if _, err := proc.Stdin.Write([]byte(req)); err != nil {
		return nil
	}
	select {
	case raw := <-rawCh:
		return parseClaudeModels(raw)
	case <-readDone:
		select {
		case raw := <-rawCh:
			return parseClaudeModels(raw)
		default:
			return nil
		}
	case <-ctx.Done():
		return nil
	}
}

// Start launches Claude Code in stream-json mode and sends spec.Prompt when non-empty.
func (c *ClaudeCLI) Start(ctx context.Context, spec Spec) (Session, error) {
	if !platformSupported {
		return nil, ErrUnsupported
	}
	if err := validateSpec(spec, true); err != nil {
		return nil, err
	}
	binPath, err := exec.LookPath(c.bin())
	if err != nil {
		return nil, err
	}

	internet := normalizeInternet(spec.Internet)
	ext := externalMCPServers(spec)
	mcpPath, settingsPath, instrPath, err := writeClaudeFiles(spec, internet, ext)
	if err != nil {
		return nil, err
	}

	disallowed := "AskUserQuestion"
	switch internet {
	case InternetOff:
		disallowed += ",WebSearch,WebFetch"
	case InternetDocs:
		disallowed += ",WebFetch"
	}
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--replay-user-messages",
		"--setting-sources", "",
		"--settings", settingsPath,
		"--strict-mcp-config",
		"--mcp-config", mcpPath,
		"--permission-mode", "acceptEdits",
		"--permission-prompts", "none",
		"--disallowedTools", disallowed,
		"--disable-slash-commands",
	}
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	if spec.Effort != "" {
		args = append(args, "--effort", spec.Effort)
	}
	if spec.Resume != "" {
		args = append(args, "--resume", spec.Resume)
	}
	if instrPath != "" {
		args = append(args, "--append-system-prompt-file", instrPath)
	}

	env := claudeEnv(spec.Env, spec.Key, ext, spec.BuildMCP)
	roFiles := slices.Clone(spec.ReadOnlyFiles)
	roFiles = appendUnique(roFiles, mcpPath, settingsPath, instrPath)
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
		Program:        ClaudeCode,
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

	mcpNames := make(map[string]bool, len(ext)+2)
	if spec.MCPURL != "" {
		mcpNames[claudeMCPServerName] = true
	}
	for _, srv := range ext {
		mcpNames[srv.Name] = true
	}
	if spec.BuildMCP != nil && spec.BuildMCP.Name != "" {
		mcpNames[spec.BuildMCP.Name] = true
	}

	lastModelUsage := make(map[usageKey]Usage)
	hasModelBaseline := false
	if spec.Resume != "" {
		for _, u := range spec.ResumeModelUsage {
			if u.Model == "" || !usageNonZero(u) {
				continue
			}
			k := usageKey{model: u.Model}
			cur := lastModelUsage[k]
			cur.Model = u.Model
			cur.Input += u.Input
			cur.CacheWrite += u.CacheWrite
			cur.CacheRead += u.CacheRead
			cur.Output += u.Output
			lastModelUsage[k] = cur
			hasModelBaseline = true
		}
	}

	s := &claudeSession{
		proc:             proc,
		ctx:              ctx,
		secrets:          claudeSecrets(spec, c.extraEnv),
		mcpNames:         mcpNames,
		mcpWarned:        make(map[string]bool),
		events:           newEventStream(128),
		readDone:         make(chan struct{}),
		maxLineBytes:     c.maxLineBytes(),
		finishGrace:      c.finishGrace,
		resumed:          spec.Resume != "",
		hasModelBaseline: hasModelBaseline,
		defaultModel:     spec.Model,
		toolNames:        make(map[string]string),
		toolStarts:       make(map[string]time.Time),
		lastModelUsage:   lastModelUsage,
		accumulatedUsage: make(map[usageKey]Usage),
		pendingAssistant: make(map[string]Usage),
		prompt:           spec.Prompt,
	}

	go s.readLoop()

	if spec.Prompt != "" {
		if _, err := s.Send(ctx, spec.Prompt); err != nil {
			s.Stop(0)
			_ = s.Wait()
			return nil, fmt.Errorf("send initial prompt: %w", err)
		}
	}
	return s, nil
}

func writeClaudeFiles(spec Spec, internet string, ext []MCPServer) (mcpPath, settingsPath, instrPath string, err error) {
	servers := map[string]any{}
	allow := []string{}
	if spec.MCPURL != "" {
		srv := map[string]any{
			"type": "http",
			"url":  spec.MCPURL,
		}
		if spec.Key != "" {
			srv["headers"] = map[string]string{
				"Authorization": "Bearer ${" + claudeMCPKeyEnvVar + "}",
			}
		}
		servers[claudeMCPServerName] = srv
		allow = append(allow, "mcp__"+claudeMCPServerName)
	}
	for _, extSrv := range ext {
		entry := map[string]any{
			"type": "http",
			"url":  extSrv.URL,
		}
		if extSrv.Key != "" {
			entry["headers"] = map[string]string{
				"Authorization": "Bearer ${" + mcpEnvVarName(extSrv.Name) + "}",
			}
		}
		servers[extSrv.Name] = entry
		allow = append(allow, "mcp__"+extSrv.Name)
	}
	if spec.BuildMCP != nil && spec.BuildMCP.Name != "" && spec.BuildMCP.Command != "" {
		envMap := map[string]string{}
		for k := range spec.BuildMCP.Env {
			envMap[k] = "${" + k + "}"
		}
		servers[spec.BuildMCP.Name] = map[string]any{
			"type":    "stdio",
			"command": spec.BuildMCP.Command,
			"args":    spec.BuildMCP.Args,
			"env":     envMap,
			"timeout": 7200000, // 2 hours in ms; overrides MCP_TOOL_TIMEOUT for the runner server only.
		}
		allow = append(allow, "mcp__"+spec.BuildMCP.Name)
	}
	// Explicitly allow web tools matching the project level; otherwise
	// --permission-prompts none denies them automatically.
	switch internet {
	case InternetDocs:
		allow = append(allow, "WebSearch")
	case InternetRead, InternetOpen:
		allow = append(allow, "WebSearch", "WebFetch")
	}
	mcpData, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		return "", "", "", err
	}
	mcpPath = filepath.Join(spec.JobDir, "mcp.json")
	if err := writeFilePrivate(mcpPath, mcpData); err != nil {
		return "", "", "", err
	}
	settingsPath = filepath.Join(spec.JobDir, "settings.json")
	if spec.Instructions != "" {
		instrPath = filepath.Join(spec.JobDir, "instructions.txt")
		if err := writeFilePrivate(instrPath, []byte(spec.Instructions)); err != nil {
			return "", "", "", err
		}
	}

	home := envValue(spec.Env, "HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	envForDeny := claudeEnv(spec.Env, "", nil, nil)
	extraAllow := []string{mcpPath, settingsPath}
	if instrPath != "" {
		extraAllow = append(extraAllow, instrPath)
	}
	if spec.BuildMCP != nil {
		if sock := spec.BuildMCP.Env["KURA_BUILD_JOB_SOCKET"]; sock != "" {
			extraAllow = append(extraAllow, sock)
		}
	}
	denyRead, allowRead, permDeny := claudeDenyConfig(spec, home, envForDeny, extraAllow)

	perms := map[string]any{
		"blockWritesOutsideWorkingDirectories": true,
	}
	if len(allow) > 0 {
		perms["allow"] = allow
	}
	if len(permDeny) > 0 {
		perms["deny"] = permDeny
	}
	netCfg := map[string]any{}
	if internet == InternetOpen {
		netCfg["allowLocalBinding"] = true
		netCfg["allowedDomains"] = []string{"*"}
	} else {
		domains := []string{}
		if h := mcpHost(spec.MCPURL); h != "" {
			domains = append(domains, h)
		}
		netCfg["allowedDomains"] = domains
	}
	sandboxCfg := map[string]any{
		"enabled":                  true,
		"failIfUnavailable":        true,
		"autoAllowBashIfSandboxed": true,
		"network":                  netCfg,
	}
	if len(denyRead) > 0 || len(allowRead) > 0 {
		fsCfg := map[string]any{}
		if len(denyRead) > 0 {
			fsCfg["denyRead"] = denyRead
		}
		if len(allowRead) > 0 {
			fsCfg["allowRead"] = allowRead
		}
		sandboxCfg["filesystem"] = fsCfg
	}
	settings := map[string]any{
		"disableAllHooks":           true,
		"disableClaudeAiConnectors": true,
		"autoMemoryEnabled":         false,
		"attribution": map[string]any{
			"commit":     "",
			"pr":         "",
			"sessionUrl": false,
		},
		"permissions": perms,
		"sandbox":     sandboxCfg,
	}
	settingsData, err := json.Marshal(settings)
	if err != nil {
		return "", "", "", err
	}
	if err := writeFilePrivate(settingsPath, settingsData); err != nil {
		return "", "", "", err
	}
	return mcpPath, settingsPath, instrPath, nil
}

type claudeSession struct {
	proc         *Process
	ctx          context.Context
	secrets      []string
	mcpNames     map[string]bool
	maxLineBytes int
	finishGrace  time.Duration

	id       atomic.Value // string
	events   *eventStream
	readDone chan struct{}

	// sendMu serializes writing user messages and closing stdin on Finish,
	// so Send never races with EOF or loses a message queued at the end of a turn.
	sendMu       sync.Mutex
	finished     bool
	finishKilled atomic.Bool
	stopping     atomic.Bool

	mu                 sync.Mutex
	seenResult         bool
	limitRejected      bool
	limitUntil         time.Time
	lastErrOutcome     Outcome
	lastErrDetail      string
	lastErrUntil       time.Time
	lastErrSessionFull bool
	kuraMCPFailed      bool
	mcpWarned          map[string]bool
	readErr            error
	toolNames          map[string]string
	toolStarts         map[string]time.Time
	resumed            bool
	hasModelBaseline   bool
	defaultModel       string
	lastMainModel      string
	lastModelUsage     map[usageKey]Usage
	accumulatedUsage   map[usageKey]Usage
	pendingAssistant   map[string]Usage
	prompt             string

	waitOnce sync.Once
	result   Result
}

func (s *claudeSession) ID() string {
	v, _ := s.id.Load().(string)
	return v
}

func (s *claudeSession) setID(id string) {
	if id != "" {
		s.id.Store(id)
	}
}

func (s *claudeSession) Events() <-chan Event { return s.events.events() }

func (s *claudeSession) Send(ctx context.Context, text string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	payload := struct {
		Type    string `json:"type"`
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
	}{
		Type: "user",
	}
	payload.Message.Role = "user"
	payload.Message.Content = text
	line, err := json.Marshal(payload)
	if err != nil {
		return false, err
	}
	line = append(line, '\n')
	if len(line) > claudeMaxInputBytes {
		return false, fmt.Errorf("message exceeds claude stdin limit of %d bytes", claudeMaxInputBytes)
	}

	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if s.finished || s.stopping.Load() {
		return false, errors.New("session is closing")
	}
	select {
	case <-s.proc.Exited():
		return false, errors.New("program has exited")
	default:
	}
	if _, err := s.proc.Stdin.Write(line); err != nil {
		return false, err
	}
	// Claude queues stream-json user messages until tool calls finish or the turn ends.
	// Because stdin remains open until Finish, a message written at the end of a turn
	// starts the next turn and is not lost. Returning now=false avoids claiming mid-turn steering.
	return false, nil
}

func (s *claudeSession) Finish(ctx context.Context) error {
	s.sendMu.Lock()
	s.finished = true
	s.proc.CloseStdin()
	s.sendMu.Unlock()

	_, err := waitCloseAfterFinish(ctx, s.proc, s.readDone, s.finishGrace, func() {
		if !s.stopping.Load() {
			s.finishKilled.Store(true)
		}
	})
	return err
}

func (s *claudeSession) Stop(grace time.Duration) {
	s.stopping.Store(true)
	s.events.stop()
	s.proc.Stop(grace)
}

func (s *claudeSession) Wait() Result {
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

func (s *claudeSession) readLoop() {
	defer close(s.readDone)
	defer s.events.close()
	err := readLines(s.proc.Stdout, s.maxLineBytes, s.handleLine)
	if err != nil {
		s.mu.Lock()
		s.readErr = err
		s.mu.Unlock()
		if errors.Is(err, ErrLineTooLong) {
			s.events.emit(Event{
				Kind:   Problem,
				Title:  "output limit exceeded",
				Body:   err.Error(),
				Failed: true,
			})
			s.proc.Stop(0)
		}
	}
}

type claudeStreamLine struct {
	Type            string          `json:"type"`
	Subtype         string          `json:"subtype"`
	SessionID       string          `json:"session_id"`
	IsReplay        bool            `json:"isReplay"`
	ParentToolUseID *string         `json:"parent_tool_use_id"`
	Message         json.RawMessage `json:"message"`
	MCPServers      []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"mcp_servers"`
	RateLimitInfo *struct {
		Status   string `json:"status"`
		ResetsAt int64  `json:"resetsAt"`
	} `json:"rate_limit_info"`
	IsError    bool                    `json:"is_error"`
	Result     string                  `json:"result"`
	Error      string                  `json:"error"`
	Errors     []string                `json:"errors"`
	Usage      *claudeTokenU           `json:"usage"`
	ModelUsage map[string]claudeModelU `json:"modelUsage"`
}

type claudeTokenU struct {
	InputTokens              int64 `json:"input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
}

type claudeModelU struct {
	InputTokens              int64 `json:"inputTokens"`
	CacheCreationInputTokens int64 `json:"cacheCreationInputTokens"`
	CacheReadInputTokens     int64 `json:"cacheReadInputTokens"`
	OutputTokens             int64 `json:"outputTokens"`
}

type claudeMsg struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
	Usage   claudeTokenU    `json:"usage"`
}

type claudeContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func (s *claudeSession) handleLine(line []byte) error {
	var ev claudeStreamLine
	if err := json.Unmarshal(line, &ev); err != nil {
		return nil
	}
	now := time.Now()
	s.setID(ev.SessionID)

	switch ev.Type {
	case "system":
		if ev.Subtype == "compact_boundary" {
			s.events.emit(Event{
				Kind:  Notice,
				Title: "Context compacted",
				At:    now,
			})
			return nil
		}
		if ev.Subtype == "init" && len(s.mcpNames) > 0 {
			for _, srv := range ev.MCPServers {
				if s.mcpNames[srv.Name] && srv.Status == "failed" {
					s.mu.Lock()
					warn := !s.mcpWarned[srv.Name]
					s.mcpWarned[srv.Name] = true
					s.mu.Unlock()
					if warn {
						s.events.emit(Event{
							Kind:   Notice,
							Title:  "MCP server " + sanitizeLine(srv.Name, 40) + " failed to connect",
							At:     now,
							Failed: true,
						})
						if srv.Name == claudeMCPServerName {
							s.mu.Lock()
							s.kuraMCPFailed = true
							s.mu.Unlock()
							s.proc.Stop(defaultStopGrace)
							return nil
						}
					}
				}
			}
		}

	case "assistant":
		s.handleAssistant(ev, now)

	case "user":
		if ev.IsReplay {
			s.handleReplay(ev.Message, now)
			return nil
		}
		s.handleUser(ev.Message, now)

	case "rate_limit_event":
		if ev.RateLimitInfo == nil {
			return nil
		}
		switch ev.RateLimitInfo.Status {
		case "rejected":
			var until time.Time
			if ev.RateLimitInfo.ResetsAt > 0 {
				until = time.Unix(ev.RateLimitInfo.ResetsAt, 0)
			}
			s.mu.Lock()
			s.limitRejected = true
			s.limitUntil = until
			s.mu.Unlock()
			s.events.emit(Event{
				Kind:   Notice,
				Title:  "account limit reached",
				At:     now,
				Failed: true,
			})
		case "allowed":
			s.mu.Lock()
			s.limitRejected = false
			s.limitUntil = time.Time{}
			s.mu.Unlock()
		}

	case "result":
		s.handleResult(ev, now)

	case "error":
		msg := ev.Error
		if msg == "" {
			msg = ev.Result
		}
		if msg == "" && len(ev.Errors) > 0 {
			msg = strings.Join(ev.Errors, "; ")
		}
		detail := redactSecrets(sanitizeLine(msg, defaultTitleBytes), s.secrets)
		outcome := classifyText(msg)
		s.mu.Lock()
		if s.limitRejected && outcome == Failed {
			outcome = Limit
		}
		s.lastErrOutcome = outcome
		s.lastErrDetail = detail
		s.lastErrSessionFull = isSessionFullText(msg)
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
	}
	return nil
}

func (s *claudeSession) handleAssistant(ev claudeStreamLine, now time.Time) {
	var msg claudeMsg
	if len(ev.Message) == 0 || json.Unmarshal(ev.Message, &msg) != nil {
		return
	}
	helper := ev.ParentToolUseID != nil && *ev.ParentToolUseID != ""
	if msg.Model != "" && msg.Model != "<synthetic>" && msg.ID != "" {
		s.mu.Lock()
		if !helper {
			s.lastMainModel = msg.Model
		}
		prev := s.pendingAssistant[msg.ID]
		s.pendingAssistant[msg.ID] = Usage{
			Model:      msg.Model,
			Helper:     helper || prev.Helper,
			Input:      max(prev.Input, msg.Usage.InputTokens),
			CacheWrite: max(prev.CacheWrite, msg.Usage.CacheCreationInputTokens),
			CacheRead:  max(prev.CacheRead, msg.Usage.CacheReadInputTokens),
			Output:     max(prev.Output, msg.Usage.OutputTokens),
		}
		s.mu.Unlock()
	}

	for _, b := range decodeClaudeBlocks(msg.Content) {
		switch b.Type {
		case "text":
			if b.Text != "" {
				s.events.emit(Event{
					Kind: Text,
					Body: redactSecrets(b.Text, s.secrets),
					At:   now,
				})
			}
		case "tool_use":
			title := redactSecrets(claudeToolTitle(b.Name, b.Input), s.secrets)
			body := formatToolInput(b.Input, s.secrets)
			s.mu.Lock()
			if b.ID != "" {
				s.toolNames[b.ID] = title
				s.toolStarts[b.ID] = now
			}
			s.mu.Unlock()
			s.events.emit(Event{
				Kind:  Tool,
				Ref:   b.ID,
				Title: title,
				Body:  body,
				At:    now,
			})
		}
	}
}

func (s *claudeSession) handleReplay(raw json.RawMessage, now time.Time) {
	// A session that goes on can begin with something else, such as a command that ended meanwhile,
	// and then reads the prompt together with the messages that came right after it.
	text := strings.TrimPrefix(claudeReplayText(raw), s.prompt)
	if strings.TrimSpace(text) == "" {
		return
	}
	s.events.emit(Event{
		Kind: InputRead,
		Body: redactSecrets(text, s.secrets),
		At:   now,
	})
}

func claudeReplayText(raw json.RawMessage) string {
	var msg claudeMsg
	if len(raw) == 0 || json.Unmarshal(raw, &msg) != nil || len(msg.Content) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(msg.Content, &s) == nil {
		return s
	}
	var b strings.Builder
	for _, blk := range decodeClaudeBlocks(msg.Content) {
		if blk.Type == "text" {
			b.WriteString(blk.Text)
		}
	}
	return b.String()
}

func (s *claudeSession) handleUser(raw json.RawMessage, now time.Time) {
	var msg claudeMsg
	if len(raw) == 0 || json.Unmarshal(raw, &msg) != nil {
		return
	}
	for _, b := range decodeClaudeBlocks(msg.Content) {
		if b.Type != "tool_result" {
			continue
		}
		var title string
		var took time.Duration
		s.mu.Lock()
		if b.ToolUseID != "" {
			title = s.toolNames[b.ToolUseID]
			if started, ok := s.toolStarts[b.ToolUseID]; ok {
				took = now.Sub(started)
				delete(s.toolStarts, b.ToolUseID)
			}
			delete(s.toolNames, b.ToolUseID)
		}
		s.mu.Unlock()
		body := claudeResultText(b.Content)
		body = truncateBytes(redactSecrets(body, s.secrets), defaultBodyBytes)
		s.events.emit(Event{
			Kind:   ToolResult,
			Ref:    b.ToolUseID,
			Title:  title,
			Body:   body,
			At:     now,
			Took:   took,
			Failed: b.IsError,
		})
	}
}

func (s *claudeSession) handleResult(ev claudeStreamLine, now time.Time) {
	isErr := ev.IsError || (ev.Subtype != "" && ev.Subtype != "success")
	msg := ev.Result
	if msg == "" && ev.Error != "" {
		msg = ev.Error
	}
	if msg == "" && len(ev.Errors) > 0 {
		msg = strings.Join(ev.Errors, "; ")
	}
	detail := redactSecrets(sanitizeLine(msg, defaultTitleBytes), s.secrets)

	s.mu.Lock()
	s.seenResult = true
	s.recordResultUsageLocked(ev)
	if isErr {
		outcome := classifyClaudeError(ev.Error, msg, s.limitRejected)
		s.lastErrOutcome = outcome
		s.lastErrDetail = detail
		s.lastErrSessionFull = isSessionFullText(ev.Error + " " + msg)
		if outcome == Limit {
			s.lastErrUntil = s.limitUntil
		} else {
			s.lastErrUntil = time.Time{}
		}
	} else {
		s.lastErrOutcome = ""
		s.lastErrDetail = ""
		s.lastErrUntil = time.Time{}
		s.lastErrSessionFull = false
		s.limitRejected = false
		s.limitUntil = time.Time{}
	}
	s.mu.Unlock()

	s.events.emit(Event{
		Kind:   Turn,
		Body:   truncateBytes(redactSecrets(msg, s.secrets), defaultBodyBytes),
		At:     now,
		Failed: isErr,
	})
}

func classifyClaudeError(errCode, msg string, limitRejected bool) Outcome {
	switch errCode {
	case "authentication_failed", "unauthorized":
		return SignedOut
	case "rate_limit", "rate_limit_error", "rate_limit_exceeded", "usage_limit_exceeded":
		return Limit
	}
	if limitRejected {
		return Limit
	}
	return classifyText(errCode + " " + msg)
}

// recordResultUsageLocked adds only this process's turn tokens to accumulatedUsage.
// Verified against Claude Code 2.1.358 documentation (Agent SDK cost-tracking docs; live
// signed-in calls were not run): since v2.1.277, result.modelUsage carries cumulative
// totals across turns plus totals restored from the transcript when --resume is passed,
// whereas result.usage covers only this turn's main loop (with final output_tokens rather
// than the message_start placeholder on assistant messages, but excluding subagents and
// internal calls such as compaction).
//
// Therefore:
//   - When the runner supplies a saved modelUsage baseline (Spec.ResumeModelUsage),
//     or on a fresh process's first result, or on all later turns of any process,
//     usage comes from modelUsage deltas against lastModelUsage. This captures the
//     main loop, subagents (including text/thinking-only responses not streamed),
//     internal calls, and real output_tokens. Subagent rows stay under helper=true
//     so live snapshots never double-count against a helper=false row on the server
//     (which keeps the maximum per (attempt, model, helper)).
//   - Fallback when resuming with no saved baseline yet (for example the first
//     resumed job after upgrading or on another runner): the first non-empty
//     modelUsage only sets the baseline for later turns, and turn 1 counts
//     result.usage (main loop) plus streamed subagent assistant messages
//     (helper=true). Because Claude Code omits foreground subagent text/thinking
//     blocks by default and assistant messages carry message_start output_tokens
//     placeholders, the cost-tracking docs warn that subagent usage is not
//     recoverable from assistant messages; that single fallback turn can undercount
//     subagents until modelUsage establishes the baseline.
func (s *claudeSession) recordResultUsageLocked(ev claudeStreamLine) {
	if len(ev.ModelUsage) == 0 {
		return
	}
	next := make(map[usageKey]Usage, len(ev.ModelUsage))
	allZero := true
	for model, u := range ev.ModelUsage {
		if model == "" {
			continue
		}
		val := Usage{
			Model:      model,
			Input:      u.InputTokens,
			CacheWrite: u.CacheCreationInputTokens,
			CacheRead:  u.CacheReadInputTokens,
			Output:     u.OutputTokens,
		}
		if usageNonZero(val) {
			allZero = false
		}
		next[usageKey{model: model}] = val
	}
	if allZero {
		return
	}
	if s.accumulatedUsage == nil {
		s.accumulatedUsage = make(map[usageKey]Usage)
	}

	pendingMain := make(map[string]Usage)
	pendingHelper := make(map[string]Usage)
	for _, u := range s.pendingAssistant {
		if !usageNonZero(u) || u.Model == "" {
			continue
		}
		if u.Helper {
			cur := pendingHelper[u.Model]
			cur.Model = u.Model
			cur.Helper = true
			cur.Input += u.Input
			cur.CacheWrite += u.CacheWrite
			cur.CacheRead += u.CacheRead
			cur.Output += u.Output
			pendingHelper[u.Model] = cur
		} else {
			cur := pendingMain[u.Model]
			cur.Model = u.Model
			cur.Input += u.Input
			cur.CacheWrite += u.CacheWrite
			cur.CacheRead += u.CacheRead
			cur.Output += u.Output
			pendingMain[u.Model] = cur
		}
	}

	var resUsage Usage
	if ev.Usage != nil {
		resUsage = Usage{
			Input:      ev.Usage.InputTokens,
			CacheWrite: ev.Usage.CacheCreationInputTokens,
			CacheRead:  ev.Usage.CacheReadInputTokens,
			Output:     ev.Usage.OutputTokens,
		}
	}
	hasResUsage := ev.Usage != nil && usageNonZero(resUsage)

	mainEst := make(map[string]Usage, len(pendingMain))
	switch {
	case len(pendingMain) == 1:
		for m, pm := range pendingMain {
			if hasResUsage {
				mainEst[m] = maxUsage(pm, resUsage)
			} else {
				mainEst[m] = pm
			}
		}
	case len(pendingMain) > 1:
		var sum Usage
		for m, pm := range pendingMain {
			mainEst[m] = pm
			sum.Input += pm.Input
			sum.CacheWrite += pm.CacheWrite
			sum.CacheRead += pm.CacheRead
			sum.Output += pm.Output
		}
		if hasResUsage {
			target := s.lastMainModel
			if _, ok := mainEst[target]; !ok {
				for m := range mainEst {
					if target == "" || m < target {
						target = m
					}
				}
			}
			cur := mainEst[target]
			cur.Input += max(0, resUsage.Input-sum.Input)
			cur.CacheWrite += max(0, resUsage.CacheWrite-sum.CacheWrite)
			cur.CacheRead += max(0, resUsage.CacheRead-sum.CacheRead)
			cur.Output += max(0, resUsage.Output-sum.Output)
			mainEst[target] = cur
		}
	case hasResUsage:
		target := s.lastMainModel
		if target == "" {
			target = s.defaultModel
		}
		if target == "" {
			for k := range next {
				if target == "" || k.model < target {
					target = k.model
				}
			}
		}
		if target != "" {
			mainEst[target] = resUsage
		}
	}

	if s.resumed && !s.hasModelBaseline {
		for m, u := range mainEst {
			addUsageTo(s.accumulatedUsage, usageKey{model: m, helper: false}, u)
		}
		for m, u := range pendingHelper {
			addUsageTo(s.accumulatedUsage, usageKey{model: m, helper: true}, u)
		}
		s.lastModelUsage = next
		s.hasModelBaseline = true
		clear(s.pendingAssistant)
		return
	}

	models := make([]usageKey, 0, len(next))
	for k := range next {
		models = append(models, k)
	}
	slices.SortFunc(models, func(a, b usageKey) int { return strings.Compare(a.model, b.model) })

	for _, k := range models {
		cur := next[k]
		prev, hadPrev := s.lastModelUsage[k]
		var delta Usage
		if !hadPrev || cur.Input < prev.Input || cur.CacheWrite < prev.CacheWrite || cur.CacheRead < prev.CacheRead || cur.Output < prev.Output {
			// New model in this process, or counter reset (for example after /clear).
			delta = cur
		} else {
			delta = subUsage(cur, prev)
		}
		if !usageNonZero(delta) {
			continue
		}
		m := cur.Model
		pm, hasPM := pendingMain[m]
		_, hasPH := pendingHelper[m]
		_, seenMain := s.accumulatedUsage[usageKey{model: m, helper: false}]
		_, seenHelper := s.accumulatedUsage[usageKey{model: m, helper: true}]
		switch {
		case hasPM && hasPH:
			est := maxUsage(pm, mainEst[m])
			mainPart := minUsage(delta, est)
			helperPart := subUsage(delta, mainPart)
			addUsageTo(s.accumulatedUsage, usageKey{model: m, helper: false}, mainPart)
			addUsageTo(s.accumulatedUsage, usageKey{model: m, helper: true}, helperPart)
		case hasPM && !hasPH:
			addUsageTo(s.accumulatedUsage, usageKey{model: m, helper: false}, delta)
		case !hasPM && hasPH:
			addUsageTo(s.accumulatedUsage, usageKey{model: m, helper: true}, delta)
		case seenHelper && !seenMain:
			addUsageTo(s.accumulatedUsage, usageKey{model: m, helper: true}, delta)
		case seenMain:
			addUsageTo(s.accumulatedUsage, usageKey{model: m, helper: false}, delta)
		case len(pendingMain) > 0:
			// Unseen model while another model ran the main loop (subagent or compaction).
			addUsageTo(s.accumulatedUsage, usageKey{model: m, helper: true}, delta)
		default:
			addUsageTo(s.accumulatedUsage, usageKey{model: m, helper: false}, delta)
		}
	}

	s.lastModelUsage = next
	s.hasModelBaseline = true
	clear(s.pendingAssistant)
}

func usageNonZero(u Usage) bool {
	return u.Input > 0 || u.CacheWrite > 0 || u.CacheRead > 0 || u.Output > 0
}

func minUsage(a, b Usage) Usage {
	return Usage{
		Input:      min(a.Input, b.Input),
		CacheWrite: min(a.CacheWrite, b.CacheWrite),
		CacheRead:  min(a.CacheRead, b.CacheRead),
		Output:     min(a.Output, b.Output),
	}
}

func maxUsage(a, b Usage) Usage {
	return Usage{
		Input:      max(a.Input, b.Input),
		CacheWrite: max(a.CacheWrite, b.CacheWrite),
		CacheRead:  max(a.CacheRead, b.CacheRead),
		Output:     max(a.Output, b.Output),
	}
}

func subUsage(a, b Usage) Usage {
	return Usage{
		Input:      max(0, a.Input-b.Input),
		CacheWrite: max(0, a.CacheWrite-b.CacheWrite),
		CacheRead:  max(0, a.CacheRead-b.CacheRead),
		Output:     max(0, a.Output-b.Output),
	}
}

func addUsageTo(dst map[usageKey]Usage, k usageKey, u Usage) {
	if !usageNonZero(u) {
		return
	}
	cur := dst[k]
	cur.Model = k.model
	cur.Helper = k.helper
	cur.Input += u.Input
	cur.CacheWrite += u.CacheWrite
	cur.CacheRead += u.CacheRead
	cur.Output += u.Output
	dst[k] = cur
}

// UsageSnapshot returns the cumulative token totals used by this process so far.
func (s *claudeSession) UsageSnapshot() []Usage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usageLocked()
}

// LastModelUsage returns the latest cumulative per-model totals reported by
// result.modelUsage so the runner can persist them as the baseline for resume.
func (s *claudeSession) LastModelUsage() []Usage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasModelBaseline || len(s.lastModelUsage) == 0 {
		return nil
	}
	return usageSlice(s.lastModelUsage)
}

func (s *claudeSession) usageLocked() []Usage {
	totals := make(map[usageKey]Usage, len(s.accumulatedUsage)+len(s.pendingAssistant))
	for k, v := range s.accumulatedUsage {
		totals[k] = v
	}
	for _, u := range s.pendingAssistant {
		k := usageKey{model: u.Model, helper: u.Helper}
		addUsageTo(totals, k, u)
	}
	return usageSlice(totals)
}

func (s *claudeSession) buildResult(waitErr error) Result {
	stopping := s.stopping.Load()

	s.mu.Lock()
	usage := s.usageLocked()
	seenResult := s.seenResult
	limitRejected := s.limitRejected
	limitUntil := s.limitUntil
	lastOutcome := s.lastErrOutcome
	lastDetail := s.lastErrDetail
	lastUntil := s.lastErrUntil
	lastSessionFull := s.lastErrSessionFull
	kuraMCPFailed := s.kuraMCPFailed
	readErr := s.readErr
	s.mu.Unlock()

	res := Result{Usage: usage}

	if kuraMCPFailed {
		res.Outcome = Failed
		res.Detail = KuraMCPUnreachableDetail
		return res
	}

	if stopping || s.ctx.Err() != nil {
		res.Outcome = Stopped
		res.Detail = "stopped"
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
		if limitRejected && outcome == Failed {
			outcome = Limit
		}
		res.Outcome = outcome
		res.SessionFull = isSessionFullText(stderr)
		if outcome == Limit {
			res.Until = limitUntil
		}
		detail := firstLine(stderr)
		if detail == "" {
			detail = waitErr.Error()
		}
		res.Detail = redactSecrets(sanitizeLine(detail, defaultTitleBytes), s.secrets)
		return res
	}
	if !seenResult {
		res.Outcome = Failed
		res.Detail = "claude exited without a turn result"
		return res
	}
	res.Outcome = Done
	return res
}

func decodeClaudeBlocks(raw json.RawMessage) []claudeContentBlock {
	if len(raw) == 0 {
		return nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return []claudeContentBlock{{Type: "text", Text: text}}
	}
	var blocks []claudeContentBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	return blocks
}

func claudeResultText(raw json.RawMessage) string {
	var sb strings.Builder
	for _, b := range decodeClaudeBlocks(raw) {
		if b.Type == "text" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

func claudeToolTitle(name string, rawInput json.RawMessage) string {
	var in struct {
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
		Command  string `json:"command"`
		Pattern  string `json:"pattern"`
	}
	_ = json.Unmarshal(rawInput, &in)
	target := firstLine(in.FilePath)
	if target == "" {
		target = firstLine(in.Path)
	}
	if target == "" {
		target = firstLine(in.Command)
	}
	if target == "" {
		target = firstLine(in.Pattern)
	}
	if target == "" {
		return sanitizeLine(name, defaultTitleBytes)
	}
	return sanitizeLine(name+": "+target, defaultTitleBytes)
}
