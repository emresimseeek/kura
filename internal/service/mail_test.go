package service

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/mailer"
)

func TestMailTemplates(t *testing.T) {
	const (
		base      = "https://board.example.org"
		untrusted = `<script>alert(1)</script> https://evil.example mail@evil.example`
		expDate   = 1799366400000 // 2027-01-08 00:00:00 UTC
	)
	if got := time.UnixMilli(expDate).UTC().Format("2006-01-02"); got != "2027-01-08" {
		t.Fatalf("unexpected fixture date %s", got)
	}

	cases := []struct {
		name      string
		build     func(lang string) Mail
		wantURL   string
		checkText map[string]string
		noName    bool
	}{
		{
			name: "invitation",
			build: func(lang string) Mail {
				return invitationMail("Kura", "ann@example.net", lang, untrusted, untrusted, base+"/invite/tok", expDate)
			},
			wantURL: base + "/invite/tok",
			checkText: map[string]string{
				"en": "January 8, 2027",
				"tr": "8 Ocak 2027'ye",
			},
			noName: true,
		},
		{
			name: "reset",
			build: func(lang string) Mail {
				return linkMail("Kura", "reset", "ann@example.net", lang, base+"/reset-password?token=x")
			},
			wantURL: base + "/reset-password?token=x",
		},
		{
			name: "verify",
			build: func(lang string) Mail {
				return linkMail("Kura", "verify", "ann@example.net", lang, base+"/verify-email?token=x")
			},
			wantURL: base + "/verify-email?token=x",
		},
		{
			name: "codes",
			build: func(lang string) Mail {
				return linkMail("Kura", "codes", "ann@example.net", lang, base+"/forgot-password")
			},
			wantURL: base + "/forgot-password",
		},
		{
			name: "test",
			build: func(lang string) Mail {
				return linkMail("Kura", "test", "ann@example.net", lang, base+"/settings/admin/system")
			},
			wantURL: base + "/settings/admin/system",
		},
		{
			name: "notify-issue",
			build: func(lang string) Mail {
				return notificationMail("Kura", "ann@example.net", lang, "issue", "KUR-1 "+untrusted, []string{mailReason("assigned", lang)}, base+"/i/1")
			},
			wantURL: base + "/i/1",
		},
		{
			name: "notify-page",
			build: func(lang string) Mail {
				return notificationMail("Kura", "ann@example.net", lang, "page", untrusted, []string{mailReason("commented", lang)}, base+"/p/1")
			},
			wantURL: base + "/p/1",
		},
		{
			name: "notify-project",
			build: func(lang string) Mail {
				return notificationMail("Kura", "ann@example.net", lang, "project", "KUR "+untrusted, []string{mailReason("moved", lang)}, base+"/w/ws/p/KUR")
			},
			wantURL: base + "/w/ws/p/KUR",
		},
		{
			name: "reminder-issue",
			build: func(lang string) Mail {
				return reminderMail("Kura", "ann@example.net", lang, "KUR-2 Title", untrusted, base+"/i/2", true)
			},
			wantURL: base + "/i/2",
		},
		{
			name: "reminder-page",
			build: func(lang string) Mail {
				return reminderMail("Kura", "ann@example.net", lang, "Page "+untrusted, "", base+"/p/2", false)
			},
			wantURL: base + "/p/2",
		},
		{
			name: "backup-failed",
			build: func(lang string) Mail {
				return backupMail("Kura", "ann@example.net", lang, base+"/settings/admin/system", noticeBackupFailed, BackupPlace{Place: placeDisk, Name: "/backups", Problem: troubleFailed, LastError: untrusted})
			},
			wantURL: base + "/settings/admin/system",
		},
		{
			name: "backup-late",
			build: func(lang string) Mail {
				return backupMail("Kura", "ann@example.net", lang, base+"/settings/admin/system", noticeBackupFailed, BackupPlace{Place: placeS3, Name: "team-backups", Problem: troubleLate})
			},
			wantURL: base + "/settings/admin/system",
		},
		{
			name: "backup-damaged",
			build: func(lang string) Mail {
				return backupMail("Kura", "ann@example.net", lang, base+"/settings/admin/system", noticeBackupFailed, BackupPlace{Place: placeDisk, Name: "/backups", Problem: checkDamaged, Check: &BackupCheck{State: checkDamaged, Error: untrusted}})
			},
			wantURL: base + "/settings/admin/system",
		},
		{
			name: "backup-good",
			build: func(lang string) Mail {
				return backupMail("Kura", "ann@example.net", lang, base+"/settings/admin/system", noticeBackupGood, BackupPlace{Place: placeDisk, Name: "/backups"})
			},
			wantURL: base + "/settings/admin/system",
		},
		{
			name: "version",
			build: func(lang string) Mail {
				return versionMail("Kura", "ann@example.net", lang, base+"/settings/admin/system", "2.3.0")
			},
			wantURL: versionURL("2.3.0"),
		},
	}

	for _, tc := range cases {
		for _, lang := range []string{"en", "tr"} {
			t.Run(tc.name+"/"+lang, func(t *testing.T) {
				m := tc.build(lang)
				if m.HTML == nil {
					t.Fatal("HTML content is nil")
				}
				if m.HTML.Lang != lang {
					t.Errorf("lang = %q, want %q", m.HTML.Lang, lang)
				}
				if m.HTML.Heading == "" || m.HTML.ButtonLabel == "" || m.HTML.ButtonURL != tc.wantURL {
					t.Errorf("incomplete content: %+v", m.HTML)
				}
				rendered, err := mailer.Render(*m.HTML)
				if err != nil {
					t.Fatalf("Render: %v", err)
				}
				for label, s := range map[string]string{"subject": m.Subject, "text": m.Text, "html": rendered} {
					if strings.Contains(s, "%s") || strings.Contains(s, "%d") || strings.Contains(s, "%!") {
						t.Errorf("leftover format verb in %s: %s", label, s)
					}
				}
				if strings.Contains(rendered, "<script>") {
					t.Error("unescaped <script> in rendered HTML")
				}
				if strings.Contains(rendered, "evil.example") {
					t.Error("intact evil.example address in rendered HTML")
				}
				if tc.noName && (strings.Contains(m.Subject, "script") || strings.Contains(m.HTML.Heading, "script")) {
					t.Error("untrusted name leaked into invitation subject or heading")
				}
				if want := tc.checkText[lang]; want != "" {
					if !strings.Contains(m.Text, want) || !strings.Contains(m.HTML.Small, want) {
						t.Errorf("missing %q in text=%q small=%q", want, m.Text, m.HTML.Small)
					}
				}
			})
		}
	}
}

func TestTurkishYearDative(t *testing.T) {
	want := map[int]string{
		2000: "'e", 2020: "'ye", 2021: "'e", 2022: "'ye", 2023: "'e", 2024: "'e", 2025: "'e",
		2026: "'ya", 2027: "'ye", 2028: "'e", 2029: "'a", 2030: "'a", 2040: "'a",
		2050: "'ye", 2060: "'a", 2070: "'e", 2080: "'e", 2090: "'a", 2100: "'e",
	}
	for year, suf := range want {
		if got := turkishYearDative(year); got != suf {
			t.Errorf("turkishYearDative(%d) = %q, want %q", year, got, suf)
		}
	}
}

func TestOldQueuedMailSendsPlainText(t *testing.T) {
	raw := []byte(`{"to":"ann@example.net","subject":"Old mail","text":"Plain only.\n"}`)
	var m Mail
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.HTML != nil {
		t.Fatalf("expected nil HTML, got %+v", m.HTML)
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	dataCh := make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			dataCh <- ""
			return
		}
		defer conn.Close()
		r := textproto.NewReader(bufio.NewReader(conn))
		reply := func(line string) { _, _ = io.WriteString(conn, line+"\r\n") }
		reply("220 fake")
		var data string
		for {
			line, err := r.ReadLine()
			if err != nil {
				break
			}
			switch verb, _, _ := strings.Cut(line, " "); verb {
			case "DATA":
				reply("354 go")
				b, _ := r.ReadDotBytes()
				data = string(b)
				reply("250 OK")
			case "QUIT":
				reply("221 bye")
				dataCh <- data
				return
			default:
				reply("250 OK")
			}
		}
		dataCh <- data
	}()

	s := &Service{Cfg: config.Config{SMTPURL: "smtp://" + l.Addr().String(), BaseURL: "https://board.example.org"}}
	if err := s.sendMail(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(strings.NewReader(<-dataCh))
	if err != nil {
		t.Fatal(err)
	}
	if ct := msg.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/plain; charset=utf-8", ct)
	}
}
