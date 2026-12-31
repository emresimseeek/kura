package api

// git of a runner calls these, below the addresses of the runner API: the smart HTTP
// protocol, for pushing only. internal/service/runner_push.go says what passes.

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

var pushAddress = regexp.MustCompile(`^` + prefix + `/runner/(jobs/[^/]+/push/[0-9]+|git-actions/[^/]+/push|worktrees/[^/]+/push/[^/]+)/repo\.git/(info/refs|git-receive-pack)$`)

func isPush(path string) bool { return pushAddress.MatchString(path) }

// authenticatePush finds the runner of a call of git, which signs in with Basic: the
// password is the runner token.
func (srv *Server) authenticatePush(next http.Handler, w http.ResponseWriter, r *http.Request) {
	ask := func() { w.Header().Set("WWW-Authenticate", `Basic realm="Kura"`) }
	_, token, ok := r.BasicAuth()
	if !ok {
		ask()
		writeError(w, http.StatusUnauthorized, "unauthenticated", "Sign in with the runner token as the password")
		return
	}
	x := exchangeOf(r.Context())
	ra, err := srv.s.RunnerActor(r.Context(), token, x.ip)
	if err != nil {
		if status, _, _ := service.StatusOf(err); status == http.StatusUnauthorized {
			ask()
		}
		srv.writeFailure(w, err)
		return
	}
	x.runner = ra
	x.actor = service.Actor{Via: "runner", IP: x.ip}
	r.Body = http.MaxBytesReader(w, r.Body, service.MaxPushBytes)
	next.ServeHTTP(w, r)
}

func registerRunnerPush(r *router) {
	for _, work := range []struct{ kind, path, name string }{
		{service.PushJob, "/runner/jobs/{id}/push/{attempt}/repo.git", "a job"},
		{service.PushGitAction, "/runner/git-actions/{id}/push/repo.git", "a git action"},
		{service.PushWorktree, "/runner/worktrees/{id}/push/{repo}/repo.git", "a worktree action"},
	} {
		of := func(req *http.Request) service.PushWork {
			// An attempt that is no number is that of no job.
			attempt, _ := strconv.ParseInt(req.PathValue("attempt"), 10, 64)
			return service.PushWork{Kind: work.kind, ID: req.PathValue("id"), Attempt: attempt, Repo: req.PathValue("repo")}
		}
		raw(r, http.MethodGet, work.path+"/info/refs", "Start the push of "+work.name, func(w http.ResponseWriter, req *http.Request, _ service.Actor) error {
			return r.pushRefs(w, req, of(req))
		})
		raw(r, http.MethodPost, work.path+"/git-receive-pack", "Pass on the push of "+work.name, func(w http.ResponseWriter, req *http.Request, _ service.Actor) error {
			return r.receivePush(w, req, of(req))
		})
	}
}

func (r *router) pushRefs(w http.ResponseWriter, req *http.Request, work service.PushWork) error {
	if req.URL.Query().Get("service") != "git-receive-pack" {
		return &service.Error{Status: http.StatusForbidden, Code: "forbidden", Message: "Only pushing goes through Kura"}
	}
	ctx, cancel := context.WithTimeout(req.Context(), service.PushTime)
	defer cancel()
	answer, err := r.s.RunnerPushRefs(ctx, RunnerOf(ctx), work, req.Header.Get("Git-Protocol"))
	if known, ok := errors.AsType[*service.Error](err); ok {
		// git shows a plain text to the person who reads the log of the runner.
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(known.Status)
		_, _ = io.WriteString(w, known.Message+"\n")
		return nil
	}
	if err != nil {
		return err
	}
	defer answer.Body.Close()
	sendGit(w, answer.ContentType, answer.Body)
	return nil
}

func (r *router) receivePush(w http.ResponseWriter, req *http.Request, work service.PushWork) error {
	if req.Header.Get("Content-Type") != "application/x-git-receive-pack-request" {
		return &service.Error{Status: http.StatusUnsupportedMediaType, Code: "invalid", Message: "Send the message of git-receive-pack"}
	}
	end := time.Now().Add(service.PushTime)
	answerControl := http.NewResponseController(w)
	// GitHub may answer before it has the whole message, which is still read then. Both
	// calls fail only for a writer without a connection, as in tests.
	_ = answerControl.EnableFullDuplex()
	_ = answerControl.SetReadDeadline(end)
	ctx, cancel := context.WithDeadline(req.Context(), end)
	defer cancel()

	body, length := io.Reader(req.Body), req.ContentLength
	switch req.Header.Get("Content-Encoding") {
	case "":
	case "gzip":
		// What is checked is what is passed on, so both get the unpacked bytes.
		unpacked, err := gzip.NewReader(req.Body)
		if err != nil {
			return &service.Error{Status: http.StatusBadRequest, Code: "invalid", Message: "The push did not arrive"}
		}
		body, length = http.MaxBytesReader(w, unpacked, service.MaxPushBytes), -1
	default:
		return &service.Error{Status: http.StatusUnsupportedMediaType, Code: "invalid", Message: "Send the message plain or with gzip"}
	}
	answer, err := r.s.RunnerPush(ctx, RunnerOf(ctx), work, req.Header.Get("Git-Protocol"), body, length)
	if err != nil {
		return err
	}
	defer answer.Body.Close()
	sendGit(w, answer.ContentType, answer.Body)
	return nil
}

// sendGit streams an answer to git as it comes, so that progress shows.
func sendGit(w http.ResponseWriter, contentType string, body io.Reader) {
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	control := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = control.Flush()
		}
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			// The answer broke off. It must not look complete to git.
			panic(http.ErrAbortHandler)
		}
	}
}
