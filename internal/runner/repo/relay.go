package repo

// A push that the Kura server passes on goes to an address of its own: git needs the
// certificates that the runner trusts there, and the server can be away for a moment.

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// runPush runs the git push of args from pushDir to to. When through names the server,
// git trusts there what the runner's own client trusts, and a push that did not get
// through is sent again as long as through allows it. git says that nothing is to do
// when an earlier try did arrive.
func (m *Manager) runPush(ctx context.Context, pushDir string, to *url.URL, allowHTTP bool, token string, through PushAccess, args ...string) (string, string, error) {
	opts := gitOpts{
		gitDir:     pushDir,
		allowHTTPS: true,
		allowHTTP:  allowHTTP,
		credURL:    to,
		token:      token,
		timeout:    networkGitTimeout,
		emptyHome:  m.emptyHome,
	}
	if through.URL != "" {
		bundle, err := ownAuthorities(pushDir)
		if err != nil {
			return "", "", err
		}
		if bundle != "" {
			// For this address only: GitHub keeps the certificates of the system.
			opts.extraConfig = [][2]string{{"http." + to.String() + ".sslCAInfo", bundle}}
		}
	}
	for {
		out, errOut, err := m.gitRun(ctx, opts, args...)
		if err == nil || ctx.Err() != nil || through.URL == "" || through.Again == nil || !brokeOff(out, errOut) {
			return out, errOut, err
		}
		if through.Again(ctx) != nil {
			return out, errOut, err
		}
	}
}

// pushStillRunning is how the server refuses a push while it still waits for an earlier
// one of the same work, as after a connection that broke.
const pushStillRunning = "Another push for this work is still running"

// brokeOffSigns are what git says when a push did not get through to the server: the
// connection failed or broke, or what stands there answered that the server is away.
var brokeOffSigns = []string{
	"returned error: 502", "returned error: 503", "returned error: 504",
	"HTTP 502", "HTTP 503", "HTTP 504",
	"Failed to connect", "Couldn't connect", "Connection refused", "Connection reset",
	"Connection timed out", "Empty reply from server", "Recv failure", "Send failure",
	"curl 18 ", "curl 52 ", "curl 55 ", "curl 56 ", "curl 92 ",
	"the remote end hung up unexpectedly", "unexpected disconnect",
}

// overtakenSigns are what the repository says when the ref is no longer as it was at the
// start: git's HTTP library sends a message again by itself when a connection dies, and
// then finds what the first one did. Another try tells that apart from a refusal.
var overtakenSigns = []string{"cannot lock ref", "reference already exists"}

// brokeOff tells a push that did not get through from one that was refused.
func brokeOff(out, errOut string) bool {
	said := out + "\n" + errOut
	if strings.Contains(said, pushStillRunning) || slices.ContainsFunc(overtakenSigns, func(sign string) bool { return strings.Contains(said, sign) }) {
		return true
	}
	if strings.Contains(said, "[remote rejected]") || strings.Contains(said, "[rejected]") {
		return false
	}
	for _, sign := range brokeOffSigns {
		if strings.Contains(said, sign) {
			return true
		}
	}
	return false
}

// maxAuthorityBytes bounds the certificates that are copied for git, many times what a
// system holds.
const maxAuthorityBytes = 8 << 20

// systemBundles are where the certificates of a system lie, as Go looks for them.
var systemBundles = []string{
	"/etc/ssl/certs/ca-certificates.crt",
	"/etc/pki/tls/certs/ca-bundle.crt",
	"/etc/ssl/ca-bundle.pem",
	"/etc/pki/tls/cacert.pem",
	"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
	"/etc/ssl/cert.pem",
}

// ownAuthorities writes what the runner's client trusts because of SSL_CERT_FILE and
// SSL_CERT_DIR into one file in dir, and returns its path. It returns "" when neither is
// set. git reads no directory of certificates as Go does, so one file holds them all.
func ownAuthorities(dir string) (string, error) {
	file, dirs := os.Getenv("SSL_CERT_FILE"), os.Getenv("SSL_CERT_DIR")
	if file == "" && dirs == "" {
		return "", nil
	}
	var (
		bundle []byte
		failed error
	)
	add := func(path string) bool {
		f, err := os.Open(path)
		if err == nil {
			var data []byte
			data, err = io.ReadAll(io.LimitReader(f, maxAuthorityBytes))
			_ = f.Close()
			for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
				if block.Type == "CERTIFICATE" && len(bundle) < maxAuthorityBytes {
					bundle = append(bundle, pem.EncodeToMemory(block)...)
				}
			}
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = err
		}
		return err == nil
	}
	if file != "" {
		add(file)
	} else {
		for _, path := range systemBundles {
			if add(path) {
				break
			}
		}
	}
	for _, d := range filepath.SplitList(dirs) {
		entries, err := os.ReadDir(d)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = err
		}
		for _, e := range entries {
			if !e.IsDir() {
				add(filepath.Join(d, e.Name()))
			}
		}
	}
	if len(bundle) == 0 {
		// Like the client, what cannot be read is left out as long as something can.
		if failed != nil {
			return "", fmt.Errorf("cannot read the certificates of SSL_CERT_FILE or SSL_CERT_DIR: %w", failed)
		}
		return "", nil
	}
	path := filepath.Join(dir, "authorities.pem")
	return path, os.WriteFile(path, bundle, 0o600)
}
