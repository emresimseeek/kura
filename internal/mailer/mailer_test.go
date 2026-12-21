package mailer

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

type session struct {
	commands []string
	data     string
}

// fakeServer accepts one connection and records the dialogue.
func fakeServer(t *testing.T, extensions []string, silent bool) (string, <-chan session) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	done := make(chan session, 1)
	go func() {
		var s session
		defer func() { done <- s }()
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if silent {
			_, _ = io.Copy(io.Discard, conn)
			return
		}
		r := textproto.NewReader(bufio.NewReader(conn))
		reply := func(line string) { _, _ = io.WriteString(conn, line+"\r\n") }
		reply("220 fake")
		for {
			line, err := r.ReadLine()
			if err != nil {
				return
			}
			s.commands = append(s.commands, line)
			switch verb, _, _ := strings.Cut(line, " "); verb {
			case "EHLO":
				for _, e := range extensions {
					reply("250-" + e)
				}
				reply("250 OK")
			case "AUTH":
				reply("235 OK")
			case "DATA":
				reply("354 go")
				b, err := r.ReadDotBytes()
				if err != nil {
					return
				}
				s.data = string(b)
				reply("250 OK")
			case "QUIT":
				reply("221 bye")
				return
			default:
				reply("250 OK")
			}
		}
	}()
	return l.Addr().String(), done
}

func TestSend(t *testing.T) {
	addr, done := fakeServer(t, []string{"AUTH PLAIN"}, false)
	m, err := New("smtp://bob:s%40cret@"+addr, "Kura <kura@example.org>")
	if err != nil {
		t.Fatal(err)
	}
	subject := "Görev güncellendi: " + strings.Repeat("şğ ", 40)
	text := "Merhaba dünya\n.\n" + strings.Repeat("x", 200) + "\n"
	if err := m.Send(context.Background(), "ann@example.net", subject, text); err != nil {
		t.Fatal(err)
	}
	s := <-done

	want := "AUTH PLAIN " + base64.StdEncoding.EncodeToString([]byte("\x00bob\x00s@cret"))
	all := strings.Join(s.commands, "\n")
	for _, c := range []string{want, "MAIL FROM:<kura@example.org>", "RCPT TO:<ann@example.net>"} {
		if !strings.Contains(all, c) {
			t.Errorf("missing command %q in %q", c, all)
		}
	}
	msg, err := mail.ReadMessage(strings.NewReader(s.data))
	if err != nil {
		t.Fatal(err)
	}
	got, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || got != subject {
		t.Errorf("subject = %q, %v", got, err)
	}
	if _, err := msg.Header.Date(); err != nil {
		t.Errorf("date: %v", err)
	}
	if id := msg.Header.Get("Message-ID"); !strings.HasSuffix(id, "@example.org>") {
		t.Errorf("message id = %q", id)
	}
	if e := msg.Header.Get("Content-Transfer-Encoding"); e != "quoted-printable" {
		t.Errorf("encoding = %q", e)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if err != nil || strings.TrimRight(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n") != strings.TrimRight(text, "\n") {
		t.Errorf("body = %q, %v", body, err)
	}
}

func TestNew(t *testing.T) {
	tests := []struct {
		url, from, port string
		implicit, ok    bool
	}{
		{"smtp://u:p@mail.example.org", "a@example.org", "587", false, true},
		{"smtps://u:p@mail.example.org", "a@example.org", "465", true, true},
		{"smtp://mail.example.org:25", "a@example.org", "25", false, true},
		{"http://mail.example.org", "a@example.org", "", false, false},
		{"smtp://", "a@example.org", "", false, false},
		{"smtp://mail.example.org", "a@example.org\r\nBcc: x@y.z", "", false, false},
		{"smtp://mail.example.org", "nobody", "", false, false},
	}
	for _, tt := range tests {
		m, err := New(tt.url, tt.from)
		if (err == nil) != tt.ok {
			t.Errorf("New(%q, %q) error = %v", tt.url, tt.from, err)
			continue
		}
		if tt.ok && (m.port != tt.port || m.implicit != tt.implicit) {
			t.Errorf("New(%q) = port %s implicit %v", tt.url, m.port, m.implicit)
		}
	}
}

func TestSendRejectsLineBreaks(t *testing.T) {
	m, err := New("smtp://127.0.0.1:1", "a@example.org")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ to, subject string }{
		{"b@example.org\r\nBcc: c@example.org", "hi"},
		{"b@example.org\n", "hi"},
		{"b@example.org", "hi\rthere"},
		{"b@example.org", "hi\nBcc: c@example.org"},
	} {
		if err := m.Send(context.Background(), tt.to, tt.subject, "x"); err == nil || !strings.Contains(err.Error(), "line break") {
			t.Errorf("Send(%q, %q) = %v", tt.to, tt.subject, err)
		}
	}
}

func TestSendRequiresStartTLS(t *testing.T) {
	addr, done := fakeServer(t, nil, false)
	m, err := New("smtp://"+addr, "a@example.org")
	if err != nil {
		t.Fatal(err)
	}
	// The IPv4-mapped form reaches the fake server but is not an exempt host name.
	m.host = "::ffff:127.0.0.1"
	err = m.Send(context.Background(), "b@example.org", "hi", "x")
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("err = %v", err)
	}
	for _, c := range (<-done).commands {
		if strings.HasPrefix(c, "MAIL") {
			t.Fatal("mail sent without TLS")
		}
	}
}

func TestSendDeadline(t *testing.T) {
	addr, _ := fakeServer(t, nil, true)
	m, err := New("smtp://"+addr, "a@example.org")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := m.Send(ctx, "b@example.org", "hi", "x"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}
