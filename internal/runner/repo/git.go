package repo

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	localGitTimeout   = 2 * time.Minute
	networkGitTimeout = 5 * time.Minute
	gcGitTimeout      = 10 * time.Minute
	maxGitOutput      = 512 << 10
)

// credentialScript runs under /bin/sh via git's credential helper interface.
// It checks protocol, host, and repository path and reads the token only from
// the process environment (never from argv, config files, or disk).
const credentialScript = `!f() { [ "$1" = get ] || exit 0; p=""; h=""; path=""; while IFS='=' read -r k v; do case "$k" in protocol) p="$v";; host) h="$v";; path) path="$v";; "") break;; esac; done; [ "$p" = "$KURA_GIT_PROTO" ] && [ "$h" = "$KURA_GIT_HOST" ] && [ "$path" = "$KURA_GIT_PATH" ] && printf 'username=x-access-token\npassword=%s\n' "$KURA_GIT_TOKEN"; }; f`

type gitOpts struct {
	gitDir      string
	workTree    string
	indexFile   string
	dir         string
	stdin       string
	allowHTTPS  bool
	allowHTTP   bool
	allowFile   bool
	credURL     *url.URL
	token       string
	timeout     time.Duration
	emptyHome   string
	lowPriority bool
	extraConfig [][2]string
	extraEnv    []string
}

func (m *Manager) gitRunBytes(ctx context.Context, opts gitOpts, args ...string) ([]byte, string, int, error) {
	timeout := opts.timeout
	if timeout == 0 {
		timeout = localGitTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	gitPath := m.gitPath
	if gitPath == "" {
		var err error
		gitPath, err = exec.LookPath("git")
		if err != nil {
			return nil, "", -1, fmt.Errorf("git not found: %w", err)
		}
	}

	fullArgs := make([]string, 0, len(args)+4)
	if opts.gitDir != "" {
		fullArgs = append(fullArgs, "--git-dir="+opts.gitDir)
	}
	if opts.workTree != "" {
		fullArgs = append(fullArgs, "--work-tree="+opts.workTree)
	}
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, gitPath, fullArgs...)
	if opts.dir != "" {
		cmd.Dir = opts.dir
	}
	if opts.stdin != "" {
		cmd.Stdin = strings.NewReader(opts.stdin)
	}
	configureProc(cmd)
	cmd.Env = buildGitEnv(opts)

	var stdout bytes.Buffer
	stderr := &limitedBuf{limit: maxGitOutput}
	cmd.Stdout = &stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	errStr := redactSecret(stderr.String(), opts.token)
	code := 0
	if err != nil {
		code = -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		if ctx.Err() != nil {
			return stdout.Bytes(), errStr, code, fmt.Errorf("git %s: %w", safeVerb(args), ctx.Err())
		}
	}
	return stdout.Bytes(), errStr, code, err
}

type blobTarget struct {
	oid  string
	mode string
	rel  string
}

// streamBlobsToFiles streams requested git blobs straight into temporary files and
// renames them atomically inside wtRoot, keeping memory constant regardless of file
// count or size and preventing symlink escapes outside the working copy.
func (m *Manager) streamBlobsToFiles(ctx context.Context, gitDir string, wtRoot *os.Root, targets []blobTarget) error {
	if len(targets) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, localGitTimeout)
	defer cancel()

	gitPath := m.gitPath
	if gitPath == "" {
		var err error
		gitPath, err = exec.LookPath("git")
		if err != nil {
			return fmt.Errorf("git not found: %w", err)
		}
	}

	cmd := exec.CommandContext(ctx, gitPath, "--git-dir="+gitDir, "cat-file", "--batch")
	configureProc(cmd)
	cmd.Env = buildGitEnv(gitOpts{gitDir: gitDir, emptyHome: m.emptyHome})

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	stderr := &limitedBuf{limit: maxGitOutput}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return err
	}

	writeErrCh := make(chan error, 1)
	go func() {
		var wErr error
		for _, t := range targets {
			if ctx.Err() != nil {
				wErr = ctx.Err()
				break
			}
			if _, err := io.WriteString(stdin, t.oid+"\n"); err != nil {
				wErr = err
				break
			}
		}
		_ = stdin.Close()
		writeErrCh <- wErr
	}()

	r := bufio.NewReaderSize(stdout, 32<<10)
	var streamErr error
	for _, t := range targets {
		hdr, err := r.ReadString('\n')
		if err != nil {
			streamErr = fmt.Errorf("git cat-file header for %s: %w", t.oid, err)
			break
		}
		fields := strings.Fields(hdr)
		if len(fields) < 3 || fields[1] == "missing" {
			streamErr = fmt.Errorf("git object %s missing", t.oid)
			break
		}
		sz, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || sz < 0 {
			streamErr = fmt.Errorf("invalid object size for %s", t.oid)
			break
		}
		if err := ensureDirNoSymlinkRoot(wtRoot, path.Dir(t.rel)); err != nil {
			streamErr = err
			break
		}
		if st, err := wtRoot.Lstat(t.rel); err == nil {
			if st.Mode()&os.ModeSymlink != 0 {
				if err := removeInRoot(wtRoot, t.rel); err != nil {
					streamErr = err
					break
				}
			} else if st.IsDir() {
				if err := removeTreeNoFollow(wtRoot, t.rel); err != nil {
					streamErr = err
					break
				}
			}
		}
		if t.mode == "120000" {
			if sz > 64<<10 {
				streamErr = fmt.Errorf("symlink target too large for %s", t.oid)
				break
			}
			data := make([]byte, sz)
			if _, err := io.ReadFull(r, data); err != nil {
				streamErr = err
				break
			}
			if err := removeInRoot(wtRoot, t.rel); err != nil && !errors.Is(err, os.ErrNotExist) {
				streamErr = err
				break
			}
			if err := wtRoot.Symlink(string(data), t.rel); err != nil {
				streamErr = err
				break
			}
		} else {
			mode := os.FileMode(0o644)
			if t.mode == "100755" {
				mode = 0o755
			}
			if err := writeStreamAtomicInRoot(wtRoot, t.rel, r, sz, mode); err != nil {
				streamErr = err
				break
			}
		}
		if b, err := r.ReadByte(); err != nil || b != '\n' {
			streamErr = fmt.Errorf("git cat-file terminator for %s", t.oid)
			break
		}
	}

	if streamErr != nil {
		cancel()
	}
	wErr := <-writeErrCh
	waitErr := cmd.Wait()
	if streamErr != nil {
		return streamErr
	}
	if waitErr != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("git cat-file: %w", ctx.Err())
		}
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("git cat-file: %w: %s", waitErr, msg)
		}
		return fmt.Errorf("git cat-file: %w", waitErr)
	}
	return wErr
}

type limitedBuf struct {
	buf   bytes.Buffer
	limit int
}

func (l *limitedBuf) Write(p []byte) (int, error) {
	n := len(p)
	if rem := l.limit - l.buf.Len(); rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}
		l.buf.Write(p)
	}
	return n, nil
}

func (l *limitedBuf) String() string { return l.buf.String() }

func (m *Manager) gitRun(ctx context.Context, opts gitOpts, args ...string) (string, string, error) {
	timeout := opts.timeout
	if timeout == 0 {
		timeout = localGitTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	gitPath := m.gitPath
	if gitPath == "" {
		var err error
		gitPath, err = exec.LookPath("git")
		if err != nil {
			return "", "", fmt.Errorf("git not found: %w", err)
		}
	}

	fullArgs := make([]string, 0, len(args)+4)
	if opts.gitDir != "" {
		fullArgs = append(fullArgs, "--git-dir="+opts.gitDir)
	}
	if opts.workTree != "" {
		fullArgs = append(fullArgs, "--work-tree="+opts.workTree)
	}
	fullArgs = append(fullArgs, args...)

	cmd := buildGitCommand(ctx, gitPath, opts.lowPriority, fullArgs)
	if opts.dir != "" {
		cmd.Dir = opts.dir
	}
	if opts.stdin != "" {
		cmd.Stdin = strings.NewReader(opts.stdin)
	}
	configureProc(cmd)
	cmd.Env = buildGitEnv(opts)

	stdout := &limitedBuf{limit: maxGitOutput}
	stderr := &limitedBuf{limit: maxGitOutput}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	outStr := redactSecret(stdout.String(), opts.token)
	errStr := redactSecret(stderr.String(), opts.token)
	if err != nil {
		msg := strings.TrimSpace(errStr)
		if msg == "" {
			msg = strings.TrimSpace(outStr)
		}
		if ctx.Err() != nil {
			return outStr, errStr, fmt.Errorf("git %s: %w", safeVerb(args), ctx.Err())
		}
		if msg != "" {
			return outStr, errStr, fmt.Errorf("git %s: %w: %s", safeVerb(args), err, msg)
		}
		return outStr, errStr, fmt.Errorf("git %s: %w", safeVerb(args), err)
	}
	return outStr, errStr, nil
}

func buildGitCommand(ctx context.Context, gitPath string, lowPriority bool, args []string) *exec.Cmd {
	if lowPriority && runtime.GOOS != "windows" {
		if nicePath, err := exec.LookPath("nice"); err == nil {
			niceArgs := make([]string, 0, len(args)+3)
			niceArgs = append(niceArgs, "-n", "19", gitPath)
			niceArgs = append(niceArgs, args...)
			return exec.CommandContext(ctx, nicePath, niceArgs...)
		}
	}
	return exec.CommandContext(ctx, gitPath, args...)
}

func buildGitEnv(opts gitOpts) []string {
	env := []string{
		"PATH=" + safePath(os.Getenv("PATH")),
		"HOME=" + opts.emptyHome,
		"XDG_CONFIG_HOME=" + opts.emptyHome,
		"LC_ALL=C",
		"TMPDIR=" + os.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + nullDevice,
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
		"SSH_ASKPASS_REQUIRE=never",
		"GIT_PAGER=cat",
	}

	// Command-scope config via GIT_CONFIG_COUNT overrides repository config
	// and is inherited by child processes such as git-upload-pack.
	configs := [][2]string{
		{"core.hooksPath", nullDevice},
		{"core.fsmonitor", "false"},
		{"core.attributesFile", nullDevice},
		{"core.excludesFile", nullDevice},
		{"core.protectHFS", "true"},
		{"core.protectNTFS", "true"},
		{"core.autocrlf", "false"},
		{"core.longpaths", "true"},
		{"core.pager", "cat"},
		{"core.editor", "true"},
		{"core.askPass", ""},
		{"core.sshCommand", "false"},
		{"core.gitProxy", ""},
		{"core.alternateRefsCommand", "true"},
		{"uploadpack.packObjectsHook", ""},
		{"diff.external", ""},
		{"submodule.recurse", "false"},
		{"fetch.recurseSubmodules", "false"},
		{"push.recurseSubmodules", "no"},
		{"push.followTags", "false"},
		{"push.default", "nothing"},
		{"gc.auto", "0"},
		{"maintenance.auto", "false"},
		{"transfer.fsckObjects", "true"},
		{"fetch.fsckObjects", "true"},
		{"receive.fsckObjects", "true"},
		{"http.followRedirects", "false"},
		{"http.extraHeader", ""},
		{"safe.bareRepository", "explicit"},
		{"remote.origin.uploadpack", "git-upload-pack"},
		{"remote.origin.receivepack", "git-receive-pack"},
		{"branch.autosetuprebase", "never"},
		{"credential.helper", ""},
		{"credential.useHttpPath", "true"},
		{"protocol.allow", "never"},
	}
	if opts.allowHTTPS {
		configs = append(configs, [2]string{"protocol.https.allow", "always"})
	}
	if opts.allowHTTP {
		configs = append(configs, [2]string{"protocol.http.allow", "always"})
	}
	if opts.allowFile {
		configs = append(configs, [2]string{"protocol.file.allow", "user"})
		env = append(env, "GIT_PROTOCOL_FROM_USER=1")
	} else {
		configs = append(configs, [2]string{"protocol.file.allow", "never"})
		env = append(env, "GIT_PROTOCOL_FROM_USER=0")
	}
	if opts.indexFile != "" {
		env = append(env, "GIT_INDEX_FILE="+opts.indexFile)
	}
	if opts.credURL != nil && opts.token != "" {
		credKey := "credential." + opts.credURL.String() + ".helper"
		configs = append(configs, [2]string{credKey, credentialScript})
		env = append(env,
			"KURA_GIT_PROTO="+opts.credURL.Scheme,
			"KURA_GIT_HOST="+opts.credURL.Host,
			"KURA_GIT_PATH="+strings.TrimPrefix(opts.credURL.EscapedPath(), "/"),
			"KURA_GIT_TOKEN="+opts.token,
		)
	}
	env = append(env, opts.extraEnv...)
	configs = append(configs, opts.extraConfig...)

	env = append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(len(configs)))
	for i, kv := range configs {
		n := strconv.Itoa(i)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+kv[0], "GIT_CONFIG_VALUE_"+n+"="+kv[1])
	}
	return env
}

func safePath(p string) string {
	var out []string
	for _, entry := range filepath.SplitList(p) {
		if entry != "" && filepath.IsAbs(entry) {
			out = append(out, entry)
		}
	}
	return strings.Join(out, string(filepath.ListSeparator))
}

func redactSecret(s, secret string) string {
	if secret == "" || s == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "[redacted]")
}

func safeVerb(args []string) string {
	if len(args) == 0 {
		return "cmd"
	}
	return args[0]
}

// isHexOID reports whether s is a valid 40- or 64-character lowercase hex object ID.
func isHexOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (m *Manager) revParseCommit(ctx context.Context, gitDir, ref string) (string, bool, error) {
	out, _, err := m.gitRun(ctx, gitOpts{
		gitDir:    gitDir,
		emptyHome: m.emptyHome,
	}, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		// git rev-parse --quiet exits 1 when the ref does not exist.
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return "", false, nil
		}
		return "", false, err
	}
	oid := strings.TrimSpace(out)
	if !isHexOID(oid) {
		return "", false, fmt.Errorf("unexpected commit id for %s", ref)
	}
	return oid, true, nil
}

func (m *Manager) isAncestor(ctx context.Context, gitDir, ancestor, descendant string) (bool, error) {
	_, _, err := m.gitRun(ctx, gitOpts{
		gitDir:    gitDir,
		emptyHome: m.emptyHome,
	}, "merge-base", "--is-ancestor", ancestor, descendant)
	if err == nil {
		return true, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

func (m *Manager) lsRemoteHead(ctx context.Context, syncDir string, u *url.URL, allowHTTP bool, token, ref string) (string, bool, error) {
	out, _, err := m.gitRun(ctx, gitOpts{
		gitDir:     syncDir,
		allowHTTPS: true,
		allowHTTP:  allowHTTP,
		credURL:    u,
		token:      token,
		timeout:    networkGitTimeout,
		emptyHome:  m.emptyHome,
	}, "ls-remote", "--heads", "--", u.String(), ref)
	if err != nil {
		return "", false, err
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == ref && isHexOID(fields[0]) {
			return fields[0], true, nil
		}
	}
	return "", false, nil
}

func (m *Manager) lsRemoteHeads(ctx context.Context, syncDir string, u *url.URL, allowHTTP bool, token string, refs ...string) (map[string]string, error) {
	args := append([]string{"ls-remote", "--heads", "--", u.String()}, refs...)
	out, _, err := m.gitRun(ctx, gitOpts{
		gitDir:     syncDir,
		allowHTTPS: true,
		allowHTTP:  allowHTTP,
		credURL:    u,
		token:      token,
		timeout:    networkGitTimeout,
		emptyHome:  m.emptyHome,
	}, args...)
	if err != nil {
		return nil, err
	}
	res := make(map[string]string, len(refs))
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && isHexOID(fields[0]) {
			res[fields[1]] = fields[0]
		}
	}
	return res, nil
}

func (m *Manager) lsRemoteRefs(ctx context.Context, syncDir string, u *url.URL, allowHTTP bool, token string, refs ...string) (map[string]string, error) {
	args := append([]string{"ls-remote", "--", u.String()}, refs...)
	out, _, err := m.gitRun(ctx, gitOpts{
		gitDir:     syncDir,
		allowHTTPS: true,
		allowHTTP:  allowHTTP,
		credURL:    u,
		token:      token,
		timeout:    networkGitTimeout,
		emptyHome:  m.emptyHome,
	}, args...)
	if err != nil {
		return nil, err
	}
	res := make(map[string]string, len(refs))
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && isHexOID(fields[0]) {
			res[fields[1]] = fields[0]
		}
	}
	return res, nil
}
