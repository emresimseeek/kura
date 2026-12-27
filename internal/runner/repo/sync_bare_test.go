package repo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func newHookedGitHTTPServer(t *testing.T, token string, onInfoRefs func(reqNum int32, bare string)) (*httptest.Server, string, *atomic.Int32) {
	t.Helper()
	root := t.TempDir()
	bare := filepath.Join(root, "acme", "app.git")
	if err := os.MkdirAll(filepath.Dir(bare), 0o700); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, "", "init", "--bare", "--initial-branch=main", bare)
	seed := t.TempDir()
	runPlainGit(t, "", "init", "--initial-branch=main", seed)
	runPlainGit(t, seed, "config", "user.name", "Seed")
	runPlainGit(t, seed, "config", "user.email", "seed@example.test")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "README.md")
	runPlainGit(t, seed, "commit", "-m", "initial")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")
	runPlainGit(t, seed, "checkout", "-b", "kura/kur-9")
	if err := os.WriteFile(filepath.Join(seed, "work.txt"), []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "work.txt")
	runPlainGit(t, seed, "commit", "-m", "work")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-9")

	var infoRefsCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "x-access-token" || pass != token {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			http.Error(w, "auth required", http.StatusUnauthorized)
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case strings.HasSuffix(p, ".git/info/refs"):
			n := infoRefsCount.Add(1)
			if onInfoRefs != nil {
				onInfoRefs(n, bare)
			}
			service := r.URL.Query().Get("service")
			sub := strings.TrimPrefix(service, "git-")
			out, err := exec.CommandContext(r.Context(), "git", sub, "--stateless-rpc", "--advertise-refs", bare).Output()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
			header := "# service=" + service + "\n"
			fmt.Fprintf(w, "%04x%s0000", len(header)+4, header)
			_, _ = w.Write(out)
		case strings.HasSuffix(p, ".git/git-upload-pack"):
			cmd := exec.CommandContext(r.Context(), "git", "upload-pack", "--stateless-rpc", bare)
			cmd.Stdin = r.Body
			var out, errBuf bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &errBuf
			if err := cmd.Run(); err != nil {
				http.Error(w, errBuf.String(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
			_, _ = w.Write(out.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, bare, &infoRefsCount
}

func TestSyncBareRelistsWhenBranchDeletedBetweenListAndFetch(t *testing.T) {
	t.Parallel()
	const tok = "secret_sync_tok_123"
	ctx := context.Background()

	t.Run("job_branch_deleted", func(t *testing.T) {
		t.Parallel()
		srv, bare, count := newHookedGitHTTPServer(t, tok, func(n int32, b string) {
			// Request 1 is ls-remote (sees kura/kur-9); request 2 is fetch after deletion.
			if n == 2 {
				runPlainGit(t, b, "update-ref", "-d", "refs/heads/kura/kur-9")
			}
		})
		mainOID := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))
		m := newTestManager(t)

		prep, err := m.Prepare(ctx, PrepareRequest{
			RepoName:      "acme/app",
			CloneURL:      srv.URL + "/acme/app.git",
			DefaultBranch: "main",
			Branch:        "kura/kur-9",
			IssueKey:      "KUR-9",
			ReadToken:     tok,
		})
		if err != nil {
			t.Fatalf("Prepare should relist and succeed when job branch vanished, got: %v", err)
		}
		if prep.RemoteOID != "" || !prep.RemoteBranchDisappeared || prep.BaseOID != mainOID {
			t.Fatalf("unexpected Prepare result: %+v (want RemoteOID=\"\" RemoteBranchDisappeared=true BaseOID=%s)", prep, mainOID)
		}
		if got := count.Load(); got != 4 {
			t.Fatalf("expected 4 info/refs calls (list, failed fetch, relist, fetch default), got %d", got)
		}
	})

	t.Run("default_branch_deleted", func(t *testing.T) {
		t.Parallel()
		srv, _, count := newHookedGitHTTPServer(t, tok, func(n int32, b string) {
			if n == 2 {
				runPlainGit(t, b, "update-ref", "-d", "refs/heads/kura/kur-9")
				runPlainGit(t, b, "update-ref", "-d", "refs/heads/main")
			}
		})
		m := newTestManager(t)

		_, err := m.Prepare(ctx, PrepareRequest{
			RepoName:      "acme/app",
			CloneURL:      srv.URL + "/acme/app.git",
			DefaultBranch: "main",
			Branch:        "kura/kur-9",
			IssueKey:      "KUR-9",
			ReadToken:     tok,
		})
		if err == nil {
			t.Fatal("expected error when default branch disappeared")
		}
		if errors.Is(err, ErrRemoteUnreachable) {
			t.Fatalf("expected missing default branch error, not ErrRemoteUnreachable: %v", err)
		}
		if !strings.Contains(err.Error(), `default branch "main" not found on remote`) {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := count.Load(); got != 3 {
			t.Fatalf("expected 3 info/refs calls (list, failed fetch, relist), got %d", got)
		}
	})

	t.Run("relist_still_lists_job_branch", func(t *testing.T) {
		t.Parallel()
		var savedJobOID string
		srv, _, count := newHookedGitHTTPServer(t, tok, func(n int32, b string) {
			switch n {
			case 2:
				// Omit kura/kur-9 only during fetch #1 so git fetch fails with couldn't find remote ref.
				savedJobOID = strings.TrimSpace(runPlainGit(t, b, "rev-parse", "refs/heads/kura/kur-9"))
				runPlainGit(t, b, "update-ref", "-d", "refs/heads/kura/kur-9")
			case 3:
				// Restore before relist so syncBare sees it still listed and stops after one relist.
				runPlainGit(t, b, "update-ref", "refs/heads/kura/kur-9", savedJobOID)
			}
		})
		m := newTestManager(t)

		_, err := m.Prepare(ctx, PrepareRequest{
			RepoName:      "acme/app",
			CloneURL:      srv.URL + "/acme/app.git",
			DefaultBranch: "main",
			Branch:        "kura/kur-9",
			IssueKey:      "KUR-9",
			ReadToken:     tok,
		})
		if !errors.Is(err, ErrRemoteUnreachable) {
			t.Fatalf("expected ErrRemoteUnreachable when job branch still appears on relist, got %v", err)
		}
		if got := count.Load(); got != 3 {
			t.Fatalf("expected 3 info/refs calls (single relist, no second fetch), got %d", got)
		}
	})
}
