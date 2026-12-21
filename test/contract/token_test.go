package contract

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"html"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// tokenIn takes the secret out of a link that Kura hands out. The document
// does not say where in the link it is: a query value named token, invite or
// code wins, else the last path segment.
func tokenIn(link string) string {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil {
		return ""
	}
	for _, name := range []string{"token", "invite", "code"} {
		if v := u.Query().Get(name); v != "" {
			return v
		}
	}
	path := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), ".ics")
	return path[strings.LastIndex(path, "/")+1:]
}

// totp is the six-digit code of RFC 6238 with SHA-1 and 30 second steps.
func totp(secret string, at time.Time) (string, error) {
	secret = strings.ToUpper(strings.NewReplacer(" ", "", "=", "").Replace(secret))
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		return "", fmt.Errorf("the secret is not base32: %w", err)
	}
	mac := hmac.New(sha1.New, key)
	binary.Write(mac, binary.BigEndian, uint64(at.Unix()/30))
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 15
	n := binary.BigEndian.Uint32(sum[offset:]) & 0x7fffffff
	return fmt.Sprintf("%06d", n%1_000_000), nil
}

var webLink = regexp.MustCompile(`https?://[^\s"'<>]+`)

// linkIn returns the first link in a raw mail whose text contains mark.
func linkIn(raw, mark string) string {
	m, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		return ""
	}
	return linkInPart(m.Header.Get("Content-Type"), m.Header.Get("Content-Transfer-Encoding"), m.Body, mark)
}

func linkInPart(contentType, encoding string, body io.Reader, mark string) string {
	kind, attrs, _ := mime.ParseMediaType(contentType)
	if strings.HasPrefix(kind, "multipart/") {
		for r := multipart.NewReader(body, attrs["boundary"]); ; {
			part, err := r.NextRawPart()
			if err != nil {
				return ""
			}
			if link := linkInPart(part.Header.Get("Content-Type"), part.Header.Get("Content-Transfer-Encoding"), part, mark); link != "" {
				return link
			}
		}
	}
	switch strings.ToLower(encoding) {
	case "quoted-printable":
		body = quotedprintable.NewReader(body)
	case "base64":
		body = base64.NewDecoder(base64.StdEncoding, body)
	}
	text, _ := io.ReadAll(body)
	for _, link := range webLink.FindAllString(html.UnescapeString(string(text)), -1) {
		if strings.Contains(link, mark) {
			return strings.TrimRight(link, ".,)")
		}
	}
	return ""
}
