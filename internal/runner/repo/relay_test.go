package repo

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const relayToken = "kura_runner_relay_token"

// relayedCommit makes one commit on a job branch, ready to be pushed to a server that
// passes it on to the repository of srv.
func relayedCommit(t *testing.T, srv *gitHTTPServer) (*Manager, PushRequest, string, string) {
	t.Helper()
	ctx := context.Background()
	m := newTestManager(t)
	bare, _ := srv.createRepo(t, "acme/app", "main")
	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/app", CloneURL: srv.url("acme/app"), DefaultBranch: "main",
		Branch: "kura/kur-1", IssueKey: "KUR-1", ReadToken: srv.token,
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "work.txt"), []byte("work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	com, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/app", DefaultBranch: "main", Branch: "kura/kur-1", IssueKey: "KUR-1",
		Message: "work", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	})
	if err != nil || !com.Committed {
		t.Fatalf("CommitTurn: %+v err=%v", com, err)
	}
	return m, PushRequest{
		RepoName: "acme/app", CloneURL: srv.url("acme/app"), DefaultBranch: "main", Branch: "kura/kur-1",
		IssueKey: "KUR-1", BaseOID: prep.BaseOID, PushToken: srv.token,
	}, bare, com.HeadOID
}

// A push that does not get through to the server is sent again, a refused one is not.
func TestPushThroughServerThatIsAway(t *testing.T) {
	t.Parallel()
	const tries = 3
	for name, tc := range map[string]struct {
		// relay answers the request, or leaves it to the repository by returning false.
		relay   func(w http.ResponseWriter, r *http.Request, n int, git http.HandlerFunc) bool
		again   int
		arrives bool
	}{
		"the server is away for two requests": {
			relay: func(w http.ResponseWriter, _ *http.Request, n int, _ http.HandlerFunc) bool {
				if n <= 2 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return true
				}
				return false
			},
			again: 2, arrives: true,
		},
		"the answer is lost after the commit arrived": {
			relay: func(_ http.ResponseWriter, r *http.Request, n int, git http.HandlerFunc) bool {
				if n == 2 && r.Method == http.MethodPost {
					git(httptest.NewRecorder(), r)
					panic(http.ErrAbortHandler)
				}
				return false
			},
			again: 1, arrives: true,
		},
		"an earlier push is still running": {
			relay: func(w http.ResponseWriter, r *http.Request, n int, _ http.HandlerFunc) bool {
				if n != 2 || r.Method != http.MethodPost {
					return false
				}
				pkt := func(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }
				report := pkt("unpack ok\n") + pkt("ng refs/heads/kura/kur-1 "+pushStillRunning+"\n") + "0000"
				w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
				_, _ = w.Write([]byte(pkt("\x01"+report) + "0000"))
				return true
			},
			again: 1, arrives: true,
		},
		"the server refuses": {
			relay: func(w http.ResponseWriter, _ *http.Request, _ int, _ http.HandlerFunc) bool {
				w.WriteHeader(http.StatusForbidden)
				return true
			},
		},
		"the server stays away": {
			relay: func(w http.ResponseWriter, _ *http.Request, _ int, _ http.HandlerFunc) bool {
				w.WriteHeader(http.StatusBadGateway)
				return true
			},
			again: tries - 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := newGitHTTPServer(t, "read_token")
			m, req, bare, head := relayedCommit(t, srv)
			passed := newGitHTTPServer(t, relayToken)
			passed.root = srv.root
			requests := 0
			relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// git asks once without signing in.
				if _, _, signed := r.BasicAuth(); signed {
					requests++
					if tc.relay(w, r, requests, passed.serveHTTP) {
						return
					}
				}
				passed.serveHTTP(w, r)
			}))
			t.Cleanup(relay.Close)

			again := 0
			req.Through = PushAccess{URL: relay.URL + "/acme/app.git", Token: relayToken, Again: func(context.Context) error {
				if again == tries-1 {
					return errors.New("no try left")
				}
				again++
				return nil
			}}
			_, err := m.Push(context.Background(), req)
			if tc.arrives != (err == nil) || again != tc.again {
				t.Fatalf("tried again %d times, want %d: %v", again, tc.again, err)
			}
			if !tc.arrives {
				if !errors.Is(err, ErrPushRejected) {
					t.Fatalf("expected a rejected push, got %v", err)
				}
				return
			}
			if got := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/kur-1")); got != head {
				t.Fatalf("the repository has %s, want %s", got, head)
			}
		})
	}
}

// git trusts for the push to the server what the runner's client trusts, and for the
// repository itself only what the system does.
func TestPushTrustsTheAuthorityOfTheRunner(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, certificate []byte){
		"SSL_CERT_FILE": func(t *testing.T, certificate []byte) {
			file := filepath.Join(t.TempDir(), "own.pem")
			if err := os.WriteFile(file, certificate, 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SSL_CERT_FILE", file)
			t.Setenv("SSL_CERT_DIR", "")
		},
		// The client reads every file of the directory, whatever its name.
		"SSL_CERT_DIR": func(t *testing.T, certificate []byte) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "own.pem"), certificate, 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SSL_CERT_FILE", "")
			t.Setenv("SSL_CERT_DIR", dir)
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newGitHTTPServer(t, "read_token")
			m, req, bare, head := relayedCommit(t, srv)
			passed := newGitHTTPServer(t, relayToken)
			passed.root = srv.root
			relay := httptest.NewTLSServer(http.HandlerFunc(passed.serveHTTP))
			t.Cleanup(relay.Close)
			set(t, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: relay.Certificate().Raw}))

			elsewhere := req
			elsewhere.CloneURL, elsewhere.PushToken = relay.URL+"/acme/app.git", relayToken
			if _, err := m.Push(context.Background(), elsewhere); err == nil {
				t.Fatal("the authority of the runner was trusted for the repository itself")
			}

			req.Through = PushAccess{URL: relay.URL + "/acme/app.git", Token: relayToken}
			if _, err := m.Push(context.Background(), req); err != nil {
				t.Fatalf("push to the server: %v", err)
			}
			if got := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/kur-1")); got != head {
				t.Fatalf("the repository has %s, want %s", got, head)
			}
		})
	}
}
