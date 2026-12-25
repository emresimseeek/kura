package mailer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/textproto"
	"regexp"
	"strings"
	"testing"
)

type session struct {
	commands []string
	data     string
}

// fakeServer accepts one connection and records the dialogue.
func fakeServer(t *testing.T, extensions []string) (string, <-chan session) {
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
	addr, done := fakeServer(t, []string{"AUTH PLAIN"})
	m, err := New("smtp://bob:s%40cret@"+addr, "Kura <kura@example.org>")
	if err != nil {
		t.Fatal(err)
	}
	subject := "Görev güncellendi: " + strings.Repeat("şğ ", 40)
	text := "Merhaba dünya\n.\n" + strings.Repeat("x", 200) + "\n"
	plainMsg := Message{To: "ann@example.net", Subject: subject, Text: text}
	toAddr, err := parseAddress(plainMsg.To)
	if err != nil {
		t.Fatal(err)
	}
	rawPlain, err := m.message(toAddr, plainMsg)
	if err != nil {
		t.Fatal(err)
	}
	checkWireLines(t, string(rawPlain))

	if err := m.Send(context.Background(), plainMsg); err != nil {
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
	if ct := msg.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("content-type = %q", ct)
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

func checkWireLines(t *testing.T, raw string) {
	t.Helper()
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\n' && (i == 0 || raw[i-1] != '\r') {
			t.Fatalf("bare LF at byte %d", i)
		}
		if raw[i] == '\r' && (i+1 >= len(raw) || raw[i+1] != '\n') {
			t.Fatalf("bare CR at byte %d", i)
		}
	}
	for i, line := range strings.Split(raw, "\r\n") {
		if len(line) > 998 {
			t.Errorf("line %d is %d bytes (limit 998)", i+1, len(line))
		}
	}
}

func TestSendHTML(t *testing.T) {
	htmlBody, err := Render(Content{
		Lang:         "tr",
		Installation: "Kura",
		Heading:      "Çalışma alanına davet edildin",
		Paragraphs:   []string{`"<script>alert(1)</script>" seni "Nova" çalışma alanına çağırıyor.`},
		Quote:        "Not: <img src=x onerror=alert(1)>",
		ButtonLabel:  "Davete katıl",
		ButtonURL:    "https://board.example.org/invite/abc123",
		Small:        "Bağlantı 8 Ocak 2027'ye kadar geçerli.",
		Closing:      "Böyle bir davet beklemiyorsan bu iletiyi yok say.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(htmlBody, "<script>") || strings.Contains(htmlBody, "<img src=x") {
		t.Fatalf("unescaped markup in HTML: %s", htmlBody)
	}
	if !strings.Contains(htmlBody, `lang="tr"`) {
		t.Error("missing lang=tr")
	}

	addr, done := fakeServer(t, nil)
	m, err := New("smtp://"+addr, "Kura <kura@example.org>")
	if err != nil {
		t.Fatal(err)
	}
	plain := "Düz metin gövdesi\n"
	htmlMsg := Message{
		To:      "ann@example.net",
		Subject: "Kura üzerinde davet",
		Text:    plain,
		HTML:    htmlBody,
	}
	toAddr, err := parseAddress(htmlMsg.To)
	if err != nil {
		t.Fatal(err)
	}
	rawHTML, err := m.message(toAddr, htmlMsg)
	if err != nil {
		t.Fatal(err)
	}
	checkWireLines(t, string(rawHTML))

	if err := m.Send(context.Background(), htmlMsg); err != nil {
		t.Fatal(err)
	}
	<-done

	msg, err := mail.ReadMessage(bytes.NewReader(rawHTML))
	if err != nil {
		t.Fatal(err)
	}
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/alternative" || params["boundary"] == "" {
		t.Fatalf("outer content-type = %q, %v", msg.Header.Get("Content-Type"), err)
	}
	altReader := multipart.NewReader(msg.Body, params["boundary"])

	textPart, err := altReader.NextRawPart()
	if err != nil {
		t.Fatalf("missing text part: %v", err)
	}
	if mt, _, _ := mime.ParseMediaType(textPart.Header.Get("Content-Type")); mt != "text/plain" {
		t.Errorf("first part = %q, want text/plain", mt)
	}
	if te := textPart.Header.Get("Content-Transfer-Encoding"); te != "quoted-printable" {
		t.Errorf("text encoding = %q", te)
	}
	gotText, err := io.ReadAll(quotedprintable.NewReader(textPart))
	if err != nil || strings.TrimRight(strings.ReplaceAll(string(gotText), "\r\n", "\n"), "\n") != strings.TrimRight(plain, "\n") {
		t.Errorf("text body = %q, %v", gotText, err)
	}

	relPart, err := altReader.NextRawPart()
	if err != nil {
		t.Fatalf("missing related part: %v", err)
	}
	relMT, relParams, err := mime.ParseMediaType(relPart.Header.Get("Content-Type"))
	if err != nil || relMT != "multipart/related" || relParams["boundary"] == "" || relParams["type"] != "text/html" {
		t.Fatalf("related content-type = %q, %v", relPart.Header.Get("Content-Type"), err)
	}
	if relParams["boundary"] == params["boundary"] {
		t.Error("alternative and related boundaries must differ")
	}

	relReader := multipart.NewReader(relPart, relParams["boundary"])
	htmlPart, err := relReader.NextRawPart()
	if err != nil {
		t.Fatalf("missing html part: %v", err)
	}
	if mt, _, _ := mime.ParseMediaType(htmlPart.Header.Get("Content-Type")); mt != "text/html" {
		t.Errorf("html part = %q", mt)
	}
	if te := htmlPart.Header.Get("Content-Transfer-Encoding"); te != "quoted-printable" {
		t.Errorf("html encoding = %q", te)
	}
	gotHTML, err := io.ReadAll(quotedprintable.NewReader(htmlPart))
	if err != nil {
		t.Fatal(err)
	}

	cids := map[string][]byte{}
	for {
		p, err := relReader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if mt, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type")); mt != "image/png" {
			t.Errorf("image part = %q", mt)
		}
		if te := p.Header.Get("Content-Transfer-Encoding"); te != "base64" {
			t.Errorf("image encoding = %q", te)
		}
		if disp := p.Header.Get("Content-Disposition"); !strings.HasPrefix(disp, "inline") {
			t.Errorf("disposition = %q", disp)
		}
		raw, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, p))
		if err != nil {
			t.Fatal(err)
		}
		cid := strings.Trim(p.Header.Get("Content-ID"), "<>")
		cids[cid] = raw
	}
	if !bytes.Equal(cids[LogoCID], logoPNG) || !bytes.Equal(cids[LogoDarkCID], logoDarkPNG) {
		t.Error("inline logo bytes do not match embedded assets")
	}
	refs := regexp.MustCompile(`cid:([^"' >]+)`).FindAllStringSubmatch(string(gotHTML), -1)
	if len(refs) < 2 {
		t.Fatalf("expected cid refs in HTML, got %v", refs)
	}
	for _, ref := range refs {
		if _, ok := cids[ref[1]]; !ok {
			t.Errorf("HTML references missing Content-ID %q", ref[1])
		}
	}
	if _, err := altReader.NextRawPart(); err != io.EOF {
		t.Errorf("unexpected extra alternative part: %v", err)
	}
}

func TestRenderRejectsUnsafeURL(t *testing.T) {
	for _, raw := range []string{"javascript:alert(1)", "data:text/html,hi", "ftp://example.org/a", "/relative"} {
		if _, err := Render(Content{Heading: "Hi", ButtonLabel: "Open", ButtonURL: raw}); err == nil {
			t.Errorf("Render accepted %q", raw)
		}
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
		{"\"Alice\r\nBcc: c@example.org\" <b@example.org>", "hi"},
		{"b@example.org", "hi\rthere"},
		{"b@example.org", "hi\nBcc: c@example.org"},
	} {
		if err := m.Send(context.Background(), Message{To: tt.to, Subject: tt.subject, Text: "x"}); err == nil || !strings.Contains(err.Error(), "line break") {
			t.Errorf("Send(%q, %q) = %v", tt.to, tt.subject, err)
		}
	}
}

func TestSendRequiresStartTLS(t *testing.T) {
	addr, done := fakeServer(t, nil)
	m, err := New("smtp://"+addr, "a@example.org")
	if err != nil {
		t.Fatal(err)
	}
	// The IPv4-mapped form reaches the fake server but is not an exempt host name.
	m.host = "::ffff:127.0.0.1"
	err = m.Send(context.Background(), Message{To: "b@example.org", Subject: "hi", Text: "x"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("err = %v", err)
	}
	for _, c := range (<-done).commands {
		if strings.HasPrefix(c, "MAIL") {
			t.Fatal("mail sent without TLS")
		}
	}
}
