//go:build unix

package store

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// On a local socket the other side sees at once what was sent.
func TestWaiting(t *testing.T) {
	dir, err := os.MkdirTemp("", "kura") // short enough for the address of a socket
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.Dial("unix", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	server, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if waiting(c) {
		t.Error("something waits though nothing was sent")
	}
	if _, err := server.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if !waiting(c) {
		t.Error("what was sent does not wait")
	}
	if _, err := c.Read(make([]byte, 1)); err != nil {
		t.Errorf("looking took it away: %v", err)
	}
	server.Close()
	if !waiting(c) {
		t.Error("the end of the connection was not seen")
	}
}
