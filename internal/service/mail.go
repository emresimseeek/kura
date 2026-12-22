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

// quoted puts a name that anybody can choose into a mail. It is in quotation
// marks that it cannot end itself, and the spaces keep mail programs from making
// a link of an address in it.
func quoted(name string) string {
	var out strings.Builder
	out.WriteByte('"')
	split := false
	for _, r := range name {
		if split && r != ' ' {
			out.WriteByte(' ')
		}
		split = strings.ContainsRune(".:@\u3002\uff0e\uff61\uff1a\uff20", r)
		if strings.ContainsRune("\"\u201c\u201d\u201e\u201f\u00ab\u00bb\u2033\uff02", r) {
			r = '\''
		}
		out.WriteRune(r)
	}
	out.WriteByte('"')
	return out.String()
}

// invitationMail holds names chosen by people the receiver may not know. They
// stay out of the subject and inside a sentence that says so.
func invitationMail(installation, to, locale, inviter, workspace, link string) Mail {
	m := Mail{To: to, Subject: "You are invited to a workspace on " + installation,
		Text: "This is an invitation from " + quoted(inviter) + " to the workspace " + quoted(workspace) + " on " + installation +
			". People choose these names themselves.\n\nOpen this link to join:\n\n" + link +
			"\n\nIt works for two weeks. If you did not expect it, ignore this message.\n"}
	if locale == "tr" {
		m.Subject = installation + " üzerinde bir çalışma alanına davet edildin"
		m.Text = "Bu ileti, " + quoted(inviter) + " adlı kişinin " + installation + " üzerindeki " + quoted(workspace) +
			" çalışma alanına davetidir. Bu adları insanlar kendileri seçer.\n\nKatılmak için bu bağlantıyı aç:\n\n" + link +
			"\n\nBağlantı iki hafta geçerli. Böyle bir davet beklemiyorsan bu iletiyi yok say.\n"
	}
	return m
}

func linkMail(name, kind, to, locale, link string) Mail {
	texts, ok := mailTexts[locale]
	if !ok {
		texts = mailTexts["en"]
	}
	t := texts[kind]
	return Mail{To: to, Subject: fmt.Sprintf(t[0], name), Text: fmt.Sprintf(t[1], link)}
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
	// Names and titles can contain line breaks, which no subject may.
	return out.Send(ctx, m.To, strings.Join(strings.Fields(m.Subject), " "), m.Text)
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
