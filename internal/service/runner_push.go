package service

// A push of a runner goes through the server. git on the runner speaks smart HTTP to
// Kura, which checks which ref is to be changed and streams the rest to GitHub with a
// token of its own. GitHub cannot limit a token to a branch, so none that can write is
// given to a runner.

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

// The kinds of work for which a runner pushes.
const (
	PushJob       = "job"
	PushGitAction = "git-action"
	PushWorktree  = "worktree"
)

const (
	// MaxPushBytes is the most that GitHub takes in one push.
	MaxPushBytes = 2 << 30
	// PushTime is the longest that one push may take, twice what a runner waits.
	PushTime = 10 * time.Minute
	// maxPushCommands bounds what is read before the objects. One update needs some
	// hundred bytes.
	maxPushCommands = 8 << 10
	// maxPushRefs bounds the advertisement, which lists every ref of a repository.
	maxPushRefs = 64 << 20
)

// PushWork names what a runner pushes for. Attempt is that of a job, and Repo the ID of
// the repository of a worktree.
type PushWork struct {
	Kind    string
	ID      string
	Attempt int64
	Repo    string
}

// path is where git pushes to, below the addresses of the runner API.
func (w PushWork) path() string {
	switch w.Kind {
	case PushJob:
		return "/jobs/" + w.ID + "/push/" + strconv.FormatInt(w.Attempt, 10) + "/repo.git"
	case PushGitAction:
		return "/git-actions/" + w.ID + "/push/repo.git"
	}
	return "/worktrees/" + w.ID + "/push/" + w.Repo + "/repo.git"
}

// PushAnswer is what git on the runner gets. The caller closes Body.
type PushAnswer struct {
	ContentType string
	Body        io.ReadCloser
}

var errRunnerOutdated = fail(http.StatusForbidden, "runner_outdated",
	"Kura now passes pushes on itself. Update this runner with kura update and restart it; the commits stay on the runner")

// pushTarget checks everything that a push needs at this moment, and returns the
// repository and the one branch that it may change.
func (s *Service) pushTarget(ctx context.Context, ra RunnerActor, w PushWork) (target jobGitTarget, branch string, err error) {
	switch w.Kind {
	case PushJob:
		target, branch, err = s.runnerJobGit(ctx, ra, w.ID, RunnerGitTokenInput{Attempt: w.Attempt, For: "push"})
	case PushGitAction:
		target, branch, err = s.gitActionGit(ctx, ra, w.ID)
	case PushWorktree:
		if w.Repo == "" {
			return target, "", errWorktreeRepo
		}
		target, branch, err = s.worktreeGit(ctx, ra, w.ID, worktreeRepo{id: w.Repo})
	default:
		return target, "", errNotFound
	}
	if err == nil && (branch == "" || branch == target.DefaultBranch) {
		return target, "", invalid("Branch cannot be empty or the default branch")
	}
	return target, branch, err
}

// pushToken mints a token for the repository of some work. One that can write never
// leaves the server.
func (s *Service) pushToken(ctx context.Context, ra RunnerActor, w PushWork, target jobGitTarget, level string) (github.RepoToken, error) {
	if w.Kind == PushJob {
		// A job waits when the app lacks a permission.
		return s.mintScopedJobToken(ctx, ra, w.ID, w.Attempt, target, map[string]string{"contents": level})
	}
	return s.targetToken(ctx, target, level)
}

// pushThroughServer answers a runner that pushes through the server: where to push,
// and a token that only reads for what it does before.
func (s *Service) pushThroughServer(ctx context.Context, ra RunnerActor, w PushWork, target jobGitTarget) (RunnerGitTokenOutput, error) {
	// Minted and dropped: a refusal of GitHub to write has to show now, before git starts.
	if _, err := s.pushToken(ctx, ra, w, target, "write"); err != nil {
		return RunnerGitTokenOutput{}, err
	}
	tok, err := s.pushToken(ctx, ra, w, target, "read")
	if err != nil {
		return RunnerGitTokenOutput{}, err
	}
	return RunnerGitTokenOutput{Token: tok.Token, ExpiresAt: tok.ExpiresAt.UnixMilli(), PushPath: w.path()}, nil
}

// mayHoldWriteToken allows the token that can write only for work that an older server
// handed out, so that running work is not lost over the update. Such work was handed out
// and has no mark: this server sets one with every hand out, and a runner cannot.
func (s *Service) mayHoldWriteToken(ctx context.Context, w PushWork) error {
	// A job is checked to be handed out before this.
	query := `SELECT COUNT(*) FROM agent_jobs WHERE id = ? AND relay_attempt <> attempt`
	switch w.Kind {
	case PushGitAction:
		query = `SELECT COUNT(*) FROM runner_git_actions a WHERE a.id = ? AND a.state = 'sent'
			AND NOT EXISTS (SELECT 1 FROM runner_git_action_relays r WHERE r.action_id = a.id)`
	case PushWorktree:
		query = `SELECT COUNT(*) FROM runner_worktree_actions a WHERE a.id = ? AND a.state = 'sent'
			AND NOT EXISTS (SELECT 1 FROM runner_worktree_action_relays r WHERE r.action_id = a.id)`
	}
	var older int
	if err := s.DB.Q().Get(ctx, &older, query, w.ID); err != nil {
		return err
	}
	if older == 0 {
		return errRunnerOutdated
	}
	return nil
}

// markGitActionRelayed and markWorktreeActionRelayed go before an action is sent for the
// first time. One that an older server sent stays without a mark.
func markGitActionRelayed(ctx context.Context, q *store.Q, id string) error {
	return q.Exec(ctx, `INSERT INTO runner_git_action_relays (action_id)
		SELECT id FROM runner_git_actions WHERE id = ? AND state = 'queued' ON CONFLICT DO NOTHING`, id)
}

func markWorktreeActionRelayed(ctx context.Context, q *store.Q, id string) error {
	return q.Exec(ctx, `INSERT INTO runner_worktree_action_relays (action_id)
		SELECT id FROM runner_worktree_actions WHERE id = ? AND state = 'queued' ON CONFLICT DO NOTHING`, id)
}

// RunnerPushRefs is the first request of a push: which refs does the repository have.
func (s *Service) RunnerPushRefs(ctx context.Context, ra RunnerActor, w PushWork, protocol string) (PushAnswer, error) {
	target, _, err := s.pushTarget(ctx, ra, w)
	if err != nil {
		return PushAnswer{}, err
	}
	tok, err := s.pushToken(ctx, ra, w, target, "write")
	if err != nil {
		return PushAnswer{}, err
	}
	res, err := s.github().PushRefs(ctx, target.RepoName, tok.Token, gitProtocol(protocol))
	if err != nil {
		return PushAnswer{}, gitProblem(err)
	}
	return gitAnswer(res, "application/x-git-receive-pack-advertisement", maxPushRefs)
}

// RunnerPush passes on a push after it checked that it changes only the branch of this
// work. A refused push is answered the way git reads it, after the rest of the message
// was taken, and nothing of it reaches GitHub.
func (s *Service) RunnerPush(ctx context.Context, ra RunnerActor, w PushWork, protocol string, body io.Reader, length int64) (PushAnswer, error) {
	head, err := readPushHead(body)
	if err != nil {
		return PushAnswer{}, err
	}
	refuse := func(reason error) (PushAnswer, error) {
		var known *Error
		if !errors.As(reason, &known) || !head.reports() {
			return PushAnswer{}, reason
		}
		s.Log.Info("refused a push", "runner", ra.RunnerID, "kind", w.Kind, "work", w.ID, "reason", known.Message)
		// git reads the answer only after it has sent everything. When that fails the
		// runner is gone, and there is nobody to tell.
		_, _ = io.Copy(io.Discard, body)
		return head.refusal(known.Message), nil
	}
	target, branch, err := s.pushTarget(ctx, ra, w)
	if err != nil {
		return refuse(err)
	}
	// Before it sends a large push, git asks with a message that holds no update whether
	// it may.
	if len(head.commands) == 0 {
		return PushAnswer{ContentType: pushResultType, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	if err := head.allowed(branch); err != nil {
		return refuse(err)
	}
	key := w.Kind + "/" + w.ID
	if _, busy := s.pushing.LoadOrStore(key, true); busy {
		return refuse(fail(http.StatusConflict, "push_running", "Another push for this work is still running. Try again when it has ended"))
	}
	done := func() { s.pushing.Delete(key) }
	tok, err := s.pushToken(ctx, ra, w, target, "write")
	if err != nil {
		done()
		return refuse(err)
	}
	res, err := s.github().Push(ctx, target.RepoName, tok.Token, gitProtocol(protocol), io.MultiReader(bytes.NewReader(head.raw), body), length)
	if err != nil {
		done()
		return PushAnswer{}, gitProblem(err)
	}
	answer, err := gitAnswer(res, pushResultType, maxPushRefs)
	if err != nil {
		done()
		return PushAnswer{}, err
	}
	answer.Body = &closing{ReadCloser: answer.Body, then: done}
	return answer, nil
}

const pushResultType = "application/x-git-receive-pack-result"

type closing struct {
	io.ReadCloser
	then func()
}

func (c *closing) Close() error {
	defer c.then()
	return c.ReadCloser.Close()
}

// gitProtocol keeps the header by which git names the protocol it speaks.
func gitProtocol(v string) string {
	if oneOf(v, "version=0", "version=1", "version=2") {
		return v
	}
	return ""
}

// gitAnswer hands on the answer of GitHub, up to limit bytes.
func gitAnswer(res *http.Response, contentType string, limit int64) (PushAnswer, error) {
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != contentType {
		defer res.Body.Close()
		// The status says what failed. The words only help, so a short read is fine.
		said, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		words := stripControlAndBidi(strings.Join(strings.Fields(strings.ToValidUTF8(string(said), "")), " "))
		// A runner repeats a push that failed with 502 or 503, so a refusal is neither.
		if res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != http.StatusTooManyRequests {
			return PushAnswer{}, fail(http.StatusConflict, "git_refused", fmt.Sprintf("GitHub refused the push with status %d. %s", res.StatusCode, words))
		}
		return PushAnswer{}, fail(http.StatusBadGateway, "git_down", fmt.Sprintf("GitHub did not take the push, status %d. %s", res.StatusCode, words))
	}
	return PushAnswer{ContentType: contentType, Body: struct {
		io.Reader
		io.Closer
	}{io.LimitReader(res.Body, limit), res.Body}}, nil
}

// pushHead is what stands before the objects of a push.
type pushHead struct {
	// raw holds the bytes as they came, to be passed on unchanged.
	raw          []byte
	commands     []pushCommand
	capabilities []string
}

type pushCommand struct{ from, to, ref string }

var errPushMessage = invalid("This is not a push that Kura passes on: it takes the update of one branch, without shallow or signed push lines")

// readPushHead reads the commands of git-receive-pack up to the flush packet. Anything
// but the update of a ref is refused.
func readPushHead(r io.Reader) (pushHead, error) {
	var head pushHead
	read := func(n int) ([]byte, error) {
		if len(head.raw)+n > maxPushCommands {
			return nil, invalid("A push may change one branch only")
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(r, b); err != nil {
			return nil, invalid("The push did not arrive")
		}
		head.raw = append(head.raw, b...)
		return b, nil
	}
	for {
		size, err := read(4)
		if err != nil {
			return head, err
		}
		var n [2]byte
		if _, err := hex.Decode(n[:], size); err != nil {
			return head, errPushMessage
		}
		length := int(n[0])<<8 | int(n[1])
		if length == 0 {
			return head, nil
		}
		if length <= 4 {
			return head, errPushMessage
		}
		payload, err := read(length - 4)
		if err != nil {
			return head, err
		}
		// Read as git-receive-pack reads it: without one newline at the end of the packet.
		text := strings.TrimSuffix(string(payload), "\n")
		// The first command carries what git wants of the server after a zero byte.
		if len(head.commands) == 0 {
			var caps string
			text, caps, _ = strings.Cut(text, "\x00")
			head.capabilities = strings.Fields(caps)
		}
		parts := strings.Split(text, " ")
		if len(parts) != 3 || !isObjectName(parts[0]) || !isObjectName(parts[1]) || len(parts[0]) != len(parts[1]) ||
			parts[2] == "" || strings.ContainsRune(parts[2], 0) {
			return head, errPushMessage
		}
		head.commands = append(head.commands, pushCommand{parts[0], parts[1], parts[2]})
	}
}

func isObjectName(s string) bool {
	return (len(s) == 40 || len(s) == 64) && strings.Trim(s, "0123456789abcdef") == ""
}

// allowed checks that the push does nothing but move branch.
func (h pushHead) allowed(branch string) error {
	if len(h.commands) != 1 {
		return invalid("A push may change one branch only")
	}
	c := h.commands[0]
	if c.ref != "refs/heads/"+branch {
		return fail(http.StatusForbidden, "forbidden", "Only the branch "+branch+" of this work may be pushed")
	}
	if strings.Trim(c.to, "0") == "" {
		return fail(http.StatusForbidden, "forbidden", "Deleting a branch is not passed on")
	}
	// git takes the name of a capability with or without a value.
	if slices.ContainsFunc(h.capabilities, func(c string) bool { name, _, _ := strings.Cut(c, "="); return name == "push-options" }) {
		return invalid("Push options are not passed on")
	}
	return nil
}

// reports tells whether git asked to hear what became of each ref.
func (h pushHead) reports() bool {
	return len(h.commands) > 0 && (slices.Contains(h.capabilities, "report-status") || slices.Contains(h.capabilities, "report-status-v2"))
}

// refusal is the report of git-receive-pack that refuses every ref, which git shows as
// "remote rejected" with the reason.
func (h pushHead) refusal(reason string) PushAnswer {
	pkt := func(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }
	reason = strings.Join(strings.Fields(reason), " ")
	report := pkt("unpack ok\n")
	for _, c := range h.commands {
		report += pkt("ng " + c.ref + " " + reason + "\n")
	}
	report += "0000"
	// With a side band the report travels in its first channel, in pieces that the
	// smaller of the two bands can carry.
	if slices.Contains(h.capabilities, "side-band-64k") || slices.Contains(h.capabilities, "side-band") {
		var banded strings.Builder
		for len(report) > 0 {
			n := min(len(report), 995)
			banded.WriteString(pkt("\x01" + report[:n]))
			report = report[n:]
		}
		report = banded.String() + "0000"
	}
	return PushAnswer{ContentType: pushResultType, Body: io.NopCloser(strings.NewReader(report))}
}
