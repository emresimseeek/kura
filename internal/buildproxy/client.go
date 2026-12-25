package buildproxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
)

// Client talks to kura build-proxy over its private unix control socket.
type Client struct {
	Socket string
}

// RegisterRequest registers one build session on the proxy.
type RegisterRequest struct {
	ID       string
	User     string
	Pass     string
	AllowAll bool
	Hosts    []string
	TTLSec   int
}

// NewCredentials generates random per-build proxy credentials.
func NewCredentials() (user, pass string, err error) {
	var ub [16]byte
	var pb [24]byte
	if _, err := rand.Read(ub[:]); err != nil {
		return "", "", err
	}
	if _, err := rand.Read(pb[:]); err != nil {
		return "", "", err
	}
	return hex.EncodeToString(ub[:]), hex.EncodeToString(pb[:]), nil
}

// ProxyURL builds the per-build HTTP proxy URL placed in the build environment.
func ProxyURL(addr, user, pass string) string {
	return "http://" + user + ":" + pass + "@" + strings.TrimSpace(addr)
}

func (c *Client) call(ctx context.Context, msg ControlMsg) (ControlMsg, error) {
	var resp ControlMsg
	if c == nil || c.Socket == "" {
		return resp, errors.New("build proxy socket not configured")
	}
	if st, err := os.Lstat(c.Socket); err != nil {
		return resp, err
	} else if st.Mode()&os.ModeSymlink != 0 {
		return resp, errors.New("build proxy socket is a symlink")
	}
	var d net.Dialer
	dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := d.DialContext(dialCtx, "unix", c.Socket)
	if err != nil {
		return resp, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if err := buildproto.WriteFrame(conn, msg); err != nil {
		return resp, err
	}
	if err := buildproto.ReadFrame(conn, &resp); err != nil {
		return resp, err
	}
	if !resp.OK {
		if resp.Error != "" {
			return resp, errors.New(resp.Error)
		}
		return resp, errors.New("build proxy refused request")
	}
	return resp, nil
}

// Health verifies the proxy control socket answers with the matching protocol version.
func (c *Client) Health(ctx context.Context) error {
	resp, err := c.call(ctx, ControlMsg{Type: msgHealth, Protocol: ControlProtocol})
	if err != nil {
		return err
	}
	if resp.Protocol != ControlProtocol {
		return fmt.Errorf("build proxy protocol mismatch (%d)", resp.Protocol)
	}
	return nil
}

// Register creates a per-build allowlist session on the proxy.
func (c *Client) Register(ctx context.Context, req RegisterRequest) error {
	_, err := c.call(ctx, ControlMsg{
		Type:     msgRegister,
		Protocol: ControlProtocol,
		ID:       req.ID,
		User:     req.User,
		Pass:     req.Pass,
		AllowAll: req.AllowAll,
		Hosts:    req.Hosts,
		TTLSec:   req.TTLSec,
	})
	return err
}

// Unregister ends a build session, closes active tunnels, and returns refused hosts.
func (c *Client) Unregister(ctx context.Context, id string) ([]string, error) {
	resp, err := c.call(ctx, ControlMsg{
		Type:     msgUnregister,
		Protocol: ControlProtocol,
		ID:       id,
	})
	if err != nil {
		return nil, err
	}
	return resp.Blocked, nil
}
