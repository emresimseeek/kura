package mailer

import (
	"bytes"
	_ "embed"
	"errors"
	"html/template"
	"net/url"
	"strings"
)

const (
	// LogoCID and LogoDarkCID identify the inline PNG logos referenced by template.html.
	LogoCID     = "logo@kura"
	LogoDarkCID = "logo-dark@kura"
)

var (
	//go:embed template.html
	templateSource string
	//go:embed assets/logo.png
	logoPNG []byte
	//go:embed assets/logo-dark.png
	logoDarkPNG []byte

	mailTemplate = template.Must(template.New("mail").Parse(templateSource))
)

// Content holds the parts of an HTML message rendered with the embedded template.
type Content struct {
	Lang         string   `json:"lang,omitempty"`
	Installation string   `json:"installation,omitempty"`
	Heading      string   `json:"heading,omitempty"`
	Paragraphs   []string `json:"paragraphs,omitempty"`
	Quote        string   `json:"quote,omitempty"`
	ButtonLabel  string   `json:"button_label,omitempty"`
	ButtonURL    string   `json:"button_url,omitempty"`
	Small        string   `json:"small,omitempty"`
	Closing      string   `json:"closing,omitempty"`
}

type templateParagraph struct {
	Text   string
	Bottom int
}

type templateData struct {
	Lang           string
	Preview        string
	Heading        string
	Paragraphs     []templateParagraph
	Quote          string
	QuoteBottom    int
	HasButton      bool
	ButtonLabel    string
	ButtonURL      string
	ButtonTop      int
	ButtonBottom   int
	Small          string
	FallbackPrefix string
	Closing        string
}

// Render builds the HTML body for c. A non-empty ButtonURL must use http or https.
func Render(c Content) (string, error) {
	if c.ButtonURL != "" && !isSafeURL(c.ButtonURL) {
		return "", errors.New("button URL must use http or https")
	}
	lang, fallback := "en", "If the button does not open:"
	if c.Lang == "tr" {
		lang, fallback = "tr", "Buton açılmazsa:"
	}
	hasQuote := c.Quote != ""
	hasButton := c.ButtonURL != "" && c.ButtonLabel != ""
	hasSmall := c.Small != ""

	var paragraphs []templateParagraph
	for _, p := range c.Paragraphs {
		if strings.TrimSpace(p) == "" {
			continue
		}
		paragraphs = append(paragraphs, templateParagraph{Text: p, Bottom: 12})
	}
	if n := len(paragraphs); n > 0 {
		switch {
		case hasQuote || hasButton || hasSmall:
			paragraphs[n-1].Bottom = 20
		default:
			paragraphs[n-1].Bottom = 0
		}
	}

	preview := c.Heading
	if len(paragraphs) > 0 {
		preview = paragraphs[0].Text
	}
	quoteBottom := 0
	if hasButton || hasSmall {
		quoteBottom = 20
	}
	buttonTop := 0
	if len(paragraphs) > 0 && !hasQuote {
		buttonTop = 4
	}
	buttonBottom := 0
	if hasSmall {
		buttonBottom = 16
	}

	data := templateData{
		Lang:           lang,
		Preview:        preview,
		Heading:        c.Heading,
		Paragraphs:     paragraphs,
		Quote:          c.Quote,
		QuoteBottom:    quoteBottom,
		HasButton:      hasButton,
		ButtonLabel:    c.ButtonLabel,
		ButtonURL:      c.ButtonURL,
		ButtonTop:      buttonTop,
		ButtonBottom:   buttonBottom,
		Small:          c.Small,
		FallbackPrefix: fallback,
		Closing:        c.Closing,
	}
	var b bytes.Buffer
	if err := mailTemplate.Execute(&b, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

func isSafeURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
