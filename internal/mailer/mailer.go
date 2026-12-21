// Package mailer sends plain-text mail through an SMTP server.
package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/url"
	"slices"
	"strings"
	"time"
)

const timeout = 30 * time.Second

// Mailer sends messages from one sender through one server.
type Mailer struct {
	host, port string
	implicit   bool // TLS from the first byte (smtps)
	user, pass string
	from       *mail.Address
	tls        *tls.Config
}

// New parses smtp://user:pass@host:587 or smtps://user:pass@host:465.
func New(rawURL, from string) (*Mailer, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		// The parse error would repeat the URL, password included.
		return nil, errors.New("invalid SMTP URL")
	}
	m := &Mailer{host: u.Hostname(), port: u.Port()}
	switch u.Scheme {
	case "smtp":
		if m.port == "" {
			m.port = "587"
		}
	case "smtps":
		m.implicit = true
		if m.port == "" {
			m.port = "465"
		}
	default:
		return nil, errors.New("SMTP URL must start with smtp:// or smtps://")
	}
	if m.host == "" {
		return nil, errors.New("SMTP URL has no host")
	}
	if u.User != nil {
		m.user = u.User.Username()
		m.pass, _ = u.User.Password()
	}
	if m.from, err = parseAddress(from); err != nil {
		return nil, fmt.Errorf("sender: %w", err)
	}
	m.tls = &tls.Config{ServerName: m.host, MinVersion: tls.VersionTLS12}
	return m, nil
}

func parseAddress(s string) (*mail.Address, error) {
	if strings.ContainsAny(s, "\r\n") {
		return nil, errors.New("address contains a line break")
	}
	a, err := mail.ParseAddress(s)
	if err != nil {
		return nil, fmt.Errorf("invalid address: %w", err)
	}
	// The address goes unquoted into SMTP commands, where these characters
	// would end it early or name a second mailbox.
	if strings.ContainsAny(a.Address, " \t<>\"\\") || strings.Count(a.Address, "@") != 1 {
		return nil, errors.New("address contains characters that are not supported")
	}
	return a, nil
}

func (m *Mailer) local() bool {
	return m.host == "localhost" || m.host == "127.0.0.1" || m.host == "::1"
}

// Send delivers one message. Without a context deadline it gives up after 30 s.
func (m *Mailer) Send(ctx context.Context, to, subject, text string) (err error) {
	rcpt, err := parseAddress(to)
	if err != nil {
		return fmt.Errorf("recipient: %w", err)
	}
	if strings.ContainsAny(subject, "\r\n") {
		return errors.New("subject contains a line break")
	}
	msg, err := m.message(rcpt, subject, text)
	if err != nil {
		return err
	}

	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	defer func() {
		if err != nil && ctx.Err() != nil {
			err = fmt.Errorf("send mail: %w", ctx.Err())
		}
	}()

	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(m.host, m.port))
	if err != nil {
		return fmt.Errorf("connect to mail server: %w", err)
	}
	defer raw.Close()
	// Closing the connection unblocks any pending read or write.
	defer context.AfterFunc(ctx, func() { _ = raw.Close() })()

	conn := raw
	if m.implicit {
		conn = tls.Client(raw, m.tls)
	}
	c, err := smtp.NewClient(conn, m.host)
	if err != nil {
		return fmt.Errorf("greet mail server: %w", err)
	}
	if !m.implicit {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(m.tls); err != nil {
				return fmt.Errorf("start TLS: %w", err)
			}
		} else if !m.local() {
			return errors.New("mail server does not offer STARTTLS")
		}
	}
	if m.user != "" {
		if err := c.Auth(smtp.PlainAuth("", m.user, m.pass, m.host)); err != nil {
			return fmt.Errorf("authenticate: %w", err)
		}
	}
	if err := c.Mail(m.from.Address); err != nil {
		return fmt.Errorf("set sender: %w", err)
	}
	if err := c.Rcpt(rcpt.Address); err != nil {
		return fmt.Errorf("set recipient: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("start message: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("write message: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("finish message: %w", err)
	}
	// The message is accepted; a failing QUIT must not cause a resend.
	_ = c.Quit()
	return nil
}

func (m *Mailer) message(to *mail.Address, subject, text string) ([]byte, error) {
	_, domain, _ := strings.Cut(m.from.Address, "@")
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", m.from)
	fmt.Fprintf(&b, "To: %s\r\n", to)
	fmt.Fprintf(&b, "Subject: %s\r\n", encodeSubject(subject))
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s@%s>\r\n", strings.ToLower(rand.Text()), domain)
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
	w := quotedprintable.NewWriter(&b)
	if _, err := w.Write([]byte(text)); err != nil {
		return nil, fmt.Errorf("encode body: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("encode body: %w", err)
	}
	return b.Bytes(), nil
}

// encodeSubject returns s as is when it is short plain text, and otherwise as
// encoded words of at most 75 characters folded onto separate header lines.
func encodeSubject(s string) string {
	encoded := mime.QEncoding.Encode("utf-8", s)
	if encoded == s && (len(s) > 60 || strings.Contains(s, "=?")) {
		// Encode leaves ASCII alone, but the line may be too long for a mail
		// server, or the reader may take the text for an encoded word.
		var words []string
		for chunk := range slices.Chunk([]byte(s), 39) {
			words = append(words, "=?utf-8?b?"+base64.StdEncoding.EncodeToString(chunk)+"?=")
		}
		return strings.Join(words, "\r\n ")
	}
	return strings.ReplaceAll(encoded, "?= =?", "?=\r\n =?")
}
