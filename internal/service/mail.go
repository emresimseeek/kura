package service

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/mailer"
	"github.com/emresimseeek/kura/internal/store"
)

const verificationLifetime = 24 * time.Hour

// Each has a subject and a text with the name of the installation and a link.
var mailTexts = map[string]map[string][2]string{
	"en": {
		"reset": {"Reset your %s password", "Open this link within one hour to choose a new password:\n\n%s\n\nIf you did not ask for this, ignore this message.\n"},
		"verify": {"Confirm your email address for %s", "Open this link within 24 hours to confirm that this address is yours:\n\n%s\n\n" +
			"If you did not enter this address, do not open the link and ignore this message.\n"},
		"codes": {"Somebody knows your password for %s", "Your password was entered, followed by many wrong codes from the authenticator app. " +
			"Signing in with this password is stopped for up to a day.\n\nIf this was not you, somebody knows your password. " +
			"Choose a new one, which also works at once:\n\n%s\n"},
		"test": {"Test message from %s", "Email works. This message was sent from the administration page of\n%s\n"},
	},
	"tr": {
		"reset": {"%s parolanı sıfırla", "Yeni bir parola seçmek için bu bağlantıyı bir saat içinde aç:\n\n%s\n\nBunu sen istemediysen bu iletiyi yok say.\n"},
		"verify": {"%s için e-posta adresini doğrula", "Bu adresin sana ait olduğunu doğrulamak için bu bağlantıyı 24 saat içinde aç:\n\n%s\n\n" +
			"Bu adresi sen girmediysen bağlantıyı açma ve bu iletiyi yok say.\n"},
		"codes": {"%s parolanı bilen biri var", "Parolan doğru girildi, ardından doğrulama uygulaması için birçok yanlış kod denendi. " +
			"Bu parolayla giriş en fazla bir gün boyunca durduruldu.\n\nBunu yapan sen değilsen parolanı bilen biri var. " +
			"Yeni bir parola seç, onunla hemen giriş yapabilirsin:\n\n%s\n"},
		"test": {"%s deneme iletisi", "E-posta çalışıyor. Bu ileti şu kurulumun yönetim sayfasından gönderildi:\n%s\n"},
	},
}

var enMonths = [12]string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}
var trMonths = [12]string{"Ocak", "Şubat", "Mart", "Nisan", "Mayıs", "Haziran", "Temmuz", "Ağustos", "Eylül", "Ekim", "Kasım", "Aralık"}

// breakAddresses puts gap after dots, colons and @ signs, so that mail programs do
// not make links of addresses in a text that anybody can write.
func breakAddresses(s, gap string) string {
	var out strings.Builder
	split := false
	for _, r := range s {
		if split && r != ' ' {
			out.WriteString(gap)
		}
		split = strings.ContainsRune(".:@\u3002\uff0e\uff61\uff1a\uff20", r)
		out.WriteRune(r)
	}
	return out.String()
}

// unlinked is for titles, notes and reasons in the HTML part. Nobody sees the
// characters in between, so a version or an address stays readable.
func unlinked(s string) string { return breakAddresses(s, "\u200c") }

// quoted puts a name that anybody can choose into a mail. It is in quotation
// marks that it cannot end itself, and the spaces keep mail programs from making
// a link of an address in it.
func quoted(name string) string {
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune("\"\u201c\u201d\u201e\u201f\u00ab\u00bb\u2033\uff02", r) {
			return '\''
		}
		return r
	}, name)
	return `"` + breakAddresses(name, " ") + `"`
}

func formatExpiry(expiresAt int64, locale string) string {
	if expiresAt == 0 {
		if locale == "tr" {
			return "Bağlantı iki hafta geçerli."
		}
		return "This link works for two weeks."
	}
	t := time.UnixMilli(expiresAt).UTC()
	if locale == "tr" {
		return fmt.Sprintf("Bağlantı %d %s %d%s kadar geçerli.", t.Day(), trMonths[t.Month()-1], t.Year(), turkishYearDative(t.Year()))
	}
	return fmt.Sprintf("This link works until %s %d, %d.", enMonths[t.Month()-1], t.Day(), t.Year())
}

func turkishYearDative(y int) string {
	switch y % 10 {
	case 1, 3, 4, 5, 8:
		return "'e"
	case 2, 7:
		return "'ye"
	case 6:
		return "'ya"
	case 9:
		return "'a"
	}
	switch (y / 10) % 10 {
	case 1, 3, 4, 6, 9:
		return "'a"
	case 2, 5:
		return "'ye"
	default:
		return "'e"
	}
}

// invitationMail holds names chosen by people the receiver may not know. They
// stay out of the subject and heading, inside a sentence that says so.
func invitationMail(installation, to, locale, inviter, workspace, link string, expiresAt int64) Mail {
	lang := "en"
	if locale == "tr" {
		lang = "tr"
	}
	small := formatExpiry(expiresAt, lang)
	if lang == "tr" {
		sentence := quoted(inviter) + " seni " + installation + " üzerindeki " + quoted(workspace) + " çalışma alanına çağırıyor."
		return Mail{
			To:      to,
			Subject: installation + " üzerinde bir çalışma alanına davet edildin",
			Text: "Bu ileti, " + quoted(inviter) + " adlı kişinin " + installation + " üzerindeki " + quoted(workspace) +
				" çalışma alanına davetidir. Bu adları insanlar kendileri seçer.\n\nKatılmak için bu bağlantıyı aç:\n\n" + link +
				"\n\n" + small + " Böyle bir davet beklemiyorsan bu iletiyi yok say.\n",
			HTML: &mailer.Content{
				Lang:         "tr",
				Installation: installation,
				Heading:      "Çalışma alanına davet edildin",
				Paragraphs:   []string{sentence},
				ButtonLabel:  "Davete katıl",
				ButtonURL:    link,
				Small:        small,
				Closing:      "İnsanlar adları kendileri seçer. Böyle bir davet beklemiyorsan bu iletiyi yok say.",
			},
		}
	}
	sentence := quoted(inviter) + " invited you to the workspace " + quoted(workspace) + " on " + installation + "."
	return Mail{
		To:      to,
		Subject: "You are invited to a workspace on " + installation,
		Text: "This is an invitation from " + quoted(inviter) + " to the workspace " + quoted(workspace) + " on " + installation +
			". People choose these names themselves.\n\nOpen this link to join:\n\n" + link +
			"\n\n" + small + " If you did not expect it, ignore this message.\n",
		HTML: &mailer.Content{
			Lang:         "en",
			Installation: installation,
			Heading:      "You are invited to a workspace",
			Paragraphs:   []string{sentence},
			ButtonLabel:  "Join",
			ButtonURL:    link,
			Small:        small,
			Closing:      "People choose the names themselves. If you did not expect this invitation, ignore this message.",
		},
	}
}

func linkMail(name, kind, to, locale, link string) Mail {
	lang := "en"
	if locale == "tr" {
		lang = "tr"
	}
	t := mailTexts[lang][kind]
	return Mail{
		To:      to,
		Subject: fmt.Sprintf(t[0], name),
		Text:    fmt.Sprintf(t[1], link),
		HTML:    linkContent(name, kind, lang, link),
	}
}

func linkContent(installation, kind, lang, link string) *mailer.Content {
	c := &mailer.Content{Lang: lang, Installation: installation, ButtonURL: link}
	switch lang + ":" + kind {
	case "en:reset":
		c.Heading = "Reset your password"
		c.Paragraphs = []string{"Choose a new password for " + installation + "."}
		c.ButtonLabel = "Choose a new password"
		c.Small = "This link works for one hour."
		c.Closing = "If you did not ask for this, ignore this message."
	case "tr:reset":
		c.Heading = "Parolanı sıfırla"
		c.Paragraphs = []string{installation + " için yeni bir parola seç."}
		c.ButtonLabel = "Yeni parola seç"
		c.Small = "Bu bağlantı bir saat geçerli."
		c.Closing = "Bunu sen istemediysen bu iletiyi yok say."
	case "en:verify":
		c.Heading = "Confirm your email address"
		c.Paragraphs = []string{"Confirm that this email address is yours for " + installation + "."}
		c.ButtonLabel = "Confirm address"
		c.Small = "This link works for 24 hours."
		c.Closing = "If you did not enter this address, do not open the link and ignore this message."
	case "tr:verify":
		c.Heading = "E-posta adresini doğrula"
		c.Paragraphs = []string{installation + " için bu e-posta adresinin sana ait olduğunu doğrula."}
		c.ButtonLabel = "Adresi doğrula"
		c.Small = "Bu bağlantı 24 saat geçerli."
		c.Closing = "Bu adresi sen girmediysen bağlantıyı açma ve bu iletiyi yok say."
	case "en:codes":
		c.Heading = "Somebody knows your password"
		c.Paragraphs = []string{
			"Your password for " + installation + " was entered, followed by many wrong codes from the authenticator app.",
			"Signing in with this password is stopped for up to a day. If this was not you, choose a new one, which also works at once.",
		}
		c.ButtonLabel = "Choose a new password"
	case "tr:codes":
		c.Heading = "Parolanı bilen biri var"
		c.Paragraphs = []string{
			installation + " parolan doğru girildi, ardından doğrulama uygulaması için birçok yanlış kod denendi.",
			"Bu parolayla giriş en fazla bir gün boyunca durduruldu. Bunu yapan sen değilsen hemen çalışan yeni bir parola seç.",
		}
		c.ButtonLabel = "Yeni parola seç"
	case "en:test":
		c.Heading = "Email works"
		c.Paragraphs = []string{"This test message was sent from the administration page of " + installation + "."}
		c.ButtonLabel = "Open the administration"
	case "tr:test":
		c.Heading = "E-posta çalışıyor"
		c.Paragraphs = []string{"Bu deneme iletisi " + installation + " yönetim sayfasından gönderildi."}
		c.ButtonLabel = "Yönetimi aç"
	default:
		return nil
	}
	return c
}

func (s *Service) mailLink(ctx context.Context, q *store.Q, kind, to, locale, link string) error {
	set, err := s.settings(ctx, q)
	if err != nil {
		return err
	}
	return s.enqueue(ctx, q, "mail", linkMail(set.title(), kind, to, locale, link))
}

// mailVerification sends a link that proves the address belongs to u. It does
// nothing when the server sends no email, or sent this person or address several
// already.
func (s *Service) mailVerification(ctx context.Context, q *store.Q, u User, email string) error {
	if s.Cfg.SMTPURL == "" {
		return nil
	}
	if _, err := s.limits.take(limit{"verify:" + u.ID, 5}, limit{"verify-to:" + mailbox(email), 5}); err != nil {
		return nil
	}
	token := randomToken("")
	if err := q.Insert(ctx, "email_verifications", "token_hash, user_id, email, expires_at",
		hashToken(token), u.ID, email, store.Now()+verificationLifetime.Milliseconds()); err != nil {
		return err
	}
	return s.mailLink(ctx, q, "verify", email, u.Locale, s.Cfg.BaseURL+"/verify-email?token="+url.QueryEscape(token))
}

// sendMail talks to the mail server and returns when it took the message.
func (s *Service) sendMail(ctx context.Context, m Mail) error {
	from := s.Cfg.SMTPFrom
	if from == "" {
		from = defaultSender(s.Cfg.SMTPURL, s.Cfg.BaseURL)
	}
	out, err := mailer.New(s.Cfg.SMTPURL, from)
	if err != nil {
		return err
	}
	var html string
	if m.HTML != nil && m.HTML.Heading != "" {
		if html, err = mailer.Render(*m.HTML); err != nil {
			return err
		}
	}
	// Names and titles can contain line breaks, which no subject may.
	return out.Send(ctx, mailer.Message{
		To:      m.To,
		Subject: strings.Join(strings.Fields(m.Subject), " "),
		Text:    m.Text,
		HTML:    html,
	})
}

// defaultSender is the account at the mail server when that is an address, and
// otherwise one at the host of the web address.
func defaultSender(smtpURL, baseURL string) string {
	if u, err := url.Parse(smtpURL); err == nil && strings.Contains(u.User.Username(), "@") {
		return u.User.Username()
	}
	host := "localhost"
	if u, err := url.Parse(baseURL); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	return "kura@" + host
}
