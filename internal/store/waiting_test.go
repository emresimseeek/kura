//go:build unix

package store

import (
	"net"
	"testing"
	"time"
)

func TestWaiting(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	server, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	expect := func(when string, want bool) {
		t.Helper()
		got := make(chan bool, 1)
		go func() { got <- waiting(c) }()
		select {
		case found := <-got:
			if found != want {
				t.Errorf("%s: %v", when, found)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: no answer", when)
		}
	}
	expect("nothing was sent", false)

	// The driver may still be reading a connection that it gave back.
	read := make(chan error)
	go func() {
		_, err := c.Read(make([]byte, 1))
		read <- err
	}()
	time.Sleep(50 * time.Millisecond)
	expect("somebody reads", false)
	if _, err := server.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := <-read; err != nil {
		t.Fatal(err)
	}

	server.Write([]byte("y"))
	time.Sleep(50 * time.Millisecond)
	expect("something was sent", true)
	if _, err := c.Read(make([]byte, 1)); err != nil {
		t.Errorf("looking took it away: %v", err)
	}
	server.Close()
	time.Sleep(50 * time.Millisecond)
	expect("the other side closed", true)
}
