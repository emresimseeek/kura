// Package program starts the coding agents that a runner works with. Each of them
// is the unmodified program of its maker, with the sign-in that its own command made.
// Nothing here reads the files of a sign-in.
package program

import (
	"context"
	"errors"
	"strings"
	"time"
)

// KuraMCPUnreachableDetail is the user-facing detail when Kura's MCP tools cannot be reached.
const KuraMCPUnreachableDetail = "The Kura tools were not reachable."

// PermissionRefusedTitle is the event title emitted when the runner refuses a permission request.
const PermissionRefusedTitle = "Permission refused"

// IsPermissionRefusal reports whether a failed tool result body indicates a
// refused permission prompt or access denial from the program or runner.
func IsPermissionRefusal(text string) bool {
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, "permission check failed"),
		strings.Contains(low, "user denied permission"),
		strings.Contains(low, "permission denied"),
		strings.Contains(low, "denied permission"),
		strings.Contains(low, "permission has been denied"),
		strings.Contains(low, "permission was denied"),
		strings.Contains(low, "permission rejected"),
		strings.Contains(low, "user rejected permission"),
		strings.Contains(low, "don't have permission"),
		strings.Contains(low, "approval denied"),
		strings.Contains(low, "command declined"),
		strings.Contains(low, "external_directory") && strings.Contains(low, "den"),
		strings.Contains(low, "requested permissions") && strings.Contains(low, "haven't granted"),
		strings.Contains(low, "permission") && strings.Contains(low, "auto-denied"),
		strings.Contains(low, "permission") && strings.Contains(low, "denied"):
		return true
	}
	return false
}

// ErrKuraMCPUnreachable is returned when a program cannot connect to Kura's MCP server.
var ErrKuraMCPUnreachable = errors.New(KuraMCPUnreachableDetail)

// The names of the programs, as agents have them in Kura.
const (
	ClaudeCode  = "claude code"
	Codex       = "codex"
	Antigravity = "antigravity"
	OpenCode    = "opencode"
)

// Program is one that is installed on this machine, or could be.
type Program interface {
	Name() string
	// Check looks for the program and its sign-in. It uses no tokens. A program that is
	// not there is no error but a Status without a Version.
	Check(ctx context.Context) (Status, error)
	// Start begins or resumes a session and sends the first prompt. The session outlives
	// ctx only until ctx is canceled, which ends all its processes.
	Start(ctx context.Context, spec Spec) (Session, error)
}

// Model describes one model advertised by an installed and signed-in program.
type Model struct {
	ID      string   `json:"id"`
	Label   string   `json:"label,omitempty"`
	Efforts []string `json:"efforts,omitempty"`
	Default bool     `json:"default,omitempty"`
}

// Status is what a machine has of a program.
type Status struct {
	Version  string `json:"version"`
	SignedIn bool   `json:"signed_in"`
	// Detail is one line for people, such as the command that signs in. No account name.
	Detail string `json:"detail"`
	// SandboxOK reports whether the OS sandbox needed by this program works here.
	// Nil means the runner did not report a sandbox check.
	SandboxOK *bool `json:"sandbox_ok,omitempty"`
	// SandboxDetail is one sentence explaining a failed sandbox check and how to fix it.
	SandboxDetail string `json:"sandbox_detail,omitempty"`
	// Models lists the models this program offers when signed in. Omitted when unknown.
	Models []Model `json:"models,omitempty"`
}

// Internet levels accepted in Spec.Internet.
const (
	InternetOff  = "off"
	InternetDocs = "docs"
	InternetRead = "read"
	InternetOpen = "open"
)

// MCPServer is an external documentation MCP server configured by the runner owner.
type MCPServer struct {
	Name string
	URL  string
	Key  string
}

// LocalMCPServer describes a local stdio MCP server launched beside Kura.
type LocalMCPServer struct {
	Name    string
	Command string
	Args    []string
	Env     map[string]string
}

// Spec is what a session is started with.
type Spec struct {
	// Dir is the worktree, and JobDir a private folder for config files of this job.
	Dir, JobDir string
	// RunnerDir is KURA_RUNNER_DIR, covered by the outer bwrap wall on Linux and
	// deny rules where supported.
	RunnerDir string
	// ProjectID scopes per-project session folders under RunnerDir/state/sessions.
	ProjectID string
	// BareRepoDir, if non-empty, is the single bare repository bound read-only back
	// into RunnerDir on Linux (only when the worktree borrows objects from it).
	BareRepoDir string
	// ReadOnlyFiles lists extra files under RunnerDir or temp dirs bound read-only
	// into the outer bwrap wall on Linux.
	ReadOnlyFiles []string
	// ReadWriteFiles lists extra files or sockets under RunnerDir or temp dirs bound
	// read-write into the outer bwrap wall on Linux.
	ReadWriteFiles []string
	// Model and Effort are left to the program when empty.
	Model, Effort string
	// Resume is the session to go on with, or empty.
	Resume string
	// Instructions stay the same for every turn, Prompt is the first one.
	Instructions, Prompt string
	// MCPURL is Kura, and Key the key for it.
	MCPURL, Key string
	// Env is added to the small environment that every program gets.
	Env []string
	// Internet controls outbound access: "off" blocks web search, URL fetch, external MCP
	// servers, and shell network; "docs" enables web search and MCPServers while blocking
	// URL fetch and shell network; "read" also enables URL fetch while keeping the shell
	// sandbox closed where supported; "open" also opens the shell.
	// Empty or unknown values fail closed to "off".
	Internet string
	// MCPServers are optional external HTTPS MCP servers enabled when Internet is not "off".
	MCPServers []MCPServer
	// BuildMCP is the optional local stdio "runner" MCP server when builds are enabled and a worker is connected.
	BuildMCP *LocalMCPServer
}

// Session is a running program. Its methods can be called from several goroutines.
type Session interface {
	// ID is what Resume takes. It is empty until the program has said it.
	ID() string
	// Events is closed after the last one, when the program is gone.
	Events() <-chan Event
	// Send gives the agent a message. now reports whether it reaches the running turn;
	// otherwise the program reads it when that turn is over.
	Send(ctx context.Context, text string) (now bool, err error)
	// Finish lets the running turn end and then ends the program.
	Finish(ctx context.Context) error
	// Stop asks the program to end, and ends all its processes when it does not.
	Stop(grace time.Duration)
	// Wait returns once all processes are gone.
	Wait() Result
}

// UsageReporter is optionally implemented by sessions that can snapshot cumulative
// token usage while running (for example, to enforce token limits and measure a closing turn's delta).
type UsageReporter interface {
	UsageSnapshot() []Usage
}

// The kinds of events.
const (
	Text = "text"
	// Tool is the start of a call and ToolResult its end, with the same Ref.
	Tool       = "tool"
	ToolResult = "result"
	// Turn is the end of a turn. The program now waits for the next message.
	Turn      = "turn"
	InputRead = "input_read"
	Notice    = "status"
	Problem   = "error"
)

// Event is something that people see while it happens.
type Event struct {
	Kind string
	Ref  string
	// Title is short, such as the name of a tool and what it works on.
	Title string
	Body  string
	At    time.Time
	// Took is known at the end of a call.
	Took time.Duration
	// Failed marks a call or a turn that went wrong.
	Failed bool
	// More is true on a Turn event when the program already has another prompt queued or active.
	More bool
	// Part is true when a Text event is only a chunk of a message still being generated
	// (such as ACP message chunks or stream deltas); false for a complete message.
	Part bool
}

// Outcome is why a session ended.
type Outcome string

// The outcomes that the server knows, too.
const (
	Done      Outcome = "done"
	Failed    Outcome = "failed"
	SignedOut Outcome = "signed_out"
	// Limit means that the account has nothing left for now.
	Limit   Outcome = "limit"
	Stopped Outcome = "stopped"
)

// Result is what a session came to.
type Result struct {
	Outcome Outcome
	// Detail is one line for people.
	Detail string
	// Until is when the account can go on, if the program told that.
	Until time.Time
	// Usage has the sums of the whole session, by model.
	Usage []Usage
	// Undelivered lists messages accepted by Send (now=false) that were never sent
	// to the program before the session ended, in order.
	Undelivered []string
	// SessionFull is true when the program failed because the session exceeded its context window.
	SessionFull bool
}

// Usage has four token counts that exclude each other.
type Usage struct {
	Model      string `json:"model"`
	Helper     bool   `json:"helper"`
	Input      int64  `json:"input"`
	CacheWrite int64  `json:"cache_write"`
	CacheRead  int64  `json:"cache_read"`
	Output     int64  `json:"output"`
}
