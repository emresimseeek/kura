package service

import (
	"encoding/base32"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSecondFactorLimit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		must(e.AddUser(ctx, "Tina", "tina@example.com", password, false))(t)
		me := must(e.login("tina@example.com", password, ""))(t)
		setup := must(e.StartTwoFactor(ctx, me, password))(t)
		secret := must(base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup.Secret))(t)
		codes := must(e.ConfirmTwoFactor(ctx, me, totp(secret, time.Now().Unix()/30)))(t)

		// Another address for every try does not help.
		try := func(i int, code string) error {
			_, _, err := e.Login(ctx, LoginInput{"tina@example.com", password, code}, fmt.Sprintf("192.0.2.%d", i), "")
			return err
		}
		for i := range 10 {
			e.refused(try(i, "00000x"), "bad_code")
		}
		e.refused(try(11, codes[0]), "rate_limited")
	})
}

// TestSecondFactorDay covers the limit that a patient guesser meets.
func TestSecondFactorDay(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		must(e.AddUser(ctx, "Tina", "tina@example.com", password, false))(t)
		me := must(e.login("tina@example.com", password, ""))(t)
		setup := must(e.StartTwoFactor(ctx, me, password))(t)
		secret := must(base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup.Secret))(t)
		codes := must(e.ConfirmTwoFactor(ctx, me, totp(secret, time.Now().Unix()/30)))(t)
		// guess tries n codes, as if a quarter of an hour passed after every five.
		guess := func(n int, secret, want string) {
			t.Helper()
			for i := range n {
				if i%5 == 0 {
					e.limits = newLimiter(15 * time.Minute)
				}
				_, err := e.login("tina@example.com", secret, "00000x")
				e.refused(err, want)
			}
			e.limits = newLimiter(15 * time.Minute)
		}

		// Without the password nobody uses up the tries of the owner.
		guess(25, "not the password", "bad_credentials")
		must(e.login("tina@example.com", password, codes[0]))(t)

		guess(19, password, "bad_code")
		if m := e.mails(); len(m) != 0 {
			t.Errorf("a mail too early: %+v", m)
		}
		// A right code does not count, and does not start the day again.
		must(e.login("tina@example.com", password, codes[1]))(t)
		guess(1, password, "bad_code")
		guess(20, password, "too_many_codes")
		_, err := e.login("tina@example.com", password, codes[2])
		e.refused(err, "too_many_codes")
		m := e.mails()
		if len(m) != 1 || m[0].To != "tina@example.com" || !strings.Contains(m[0].Subject, "knows your password") || !strings.Contains(m[0].Text, "http://kura.test/forgot-password") {
			t.Fatalf("mails: %+v", m)
		}

		// A new password lets the owner in at once, also while others go on with the old one.
		e.ok(e.SetPasswordByEmail(ctx, "tina@example.com", "another password"))
		guess(20, password, "bad_credentials")
		must(e.login("tina@example.com", "another password", codes[2]))(t)

		// Whoever can reset the password has no endless tries either.
		tries := 20
		for i := range 5 {
			next := fmt.Sprint("password number ", i)
			e.ok(e.SetPasswordByEmail(ctx, "tina@example.com", next))
			for ; ; tries++ {
				e.limits = newLimiter(15 * time.Minute)
				if _, err := e.login("tina@example.com", next, "00000x"); codeOf(err) != "bad_code" {
					e.refused(err, "too_many_codes")
					break
				}
			}
		}
		if tries != 60 {
			t.Errorf("%d wrong codes in a day", tries)
		}
	})
}

func TestEmailLookupLimit(t *testing.T) {
	for name, smtp := range map[string]string{"without mail": "", "with mail": "smtp://127.0.0.1:1"} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.Cfg.SMTPURL = smtp
				mia := e.person("Mia")
				ask := func(email string) error {
					return skip(e.UpdateMe(t.Context(), mia, ProfileInput{Email: &email}))
				}
				for range 4 {
					e.refused(ask("olga-owner@example.com"), "exists")
				}
				e.refused(ask("olga-owner@example.com"), "rate_limited")
				e.refused(ask("nobody@example.com"), "rate_limited")
			})
		})
	}
}

func TestInvitationLimit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		invite := func(a Actor, ws, email string) error {
			_, _, err := e.Invite(t.Context(), a, ws, InvitationInput{Email: email, Role: "member"})
			return err
		}
		for range 5 {
			e.ok(invite(e.owner, e.ws.ID, "one@example.com"))
		}
		// Nobody else can go on with the same address.
		mia := e.person("Mia")
		ws := must(e.CreateWorkspace(t.Context(), mia, WorkspaceInput{Name: ptr("Other")}))(t)
		e.refused(invite(mia, ws.ID, "one@example.com"), "rate_limited")
		for i := range 45 {
			e.ok(invite(e.owner, e.ws.ID, fmt.Sprintf("p%d@example.com", i)))
		}
		e.refused(invite(e.owner, e.ws.ID, "last@example.com"), "rate_limited")
		boss := e.owner
		boss.IsAdmin = true
		e.ok(invite(boss, e.ws.ID, "last@example.com"))

		// Most servers deliver these to one person.
		for i := range 5 {
			e.ok(invite(mia, ws.ID, fmt.Sprintf("two+%d@example.com", i)))
		}
		e.refused(invite(mia, ws.ID, "two+x@example.com"), "rate_limited")
		e.refused(invite(mia, ws.ID, "two@example.com"), "rate_limited")
		// Whoever waits gets no further than this in a day.
		sent := 5
		for ; sent < 100; sent++ {
			e.limits = newLimiter(15 * time.Minute)
			if invite(mia, ws.ID, "two@example.com") != nil {
				break
			}
		}
		if sent != 15 {
			t.Errorf("%d mails to one person in a day", sent)
		}
		e.ok(invite(boss, e.ws.ID, "two@example.com"))
		for ; sent < 1000; sent++ {
			e.limits = newLimiter(15 * time.Minute)
			if invite(mia, ws.ID, fmt.Sprintf("q%d@example.com", sent)) != nil {
				break
			}
		}
		if sent != 200 {
			t.Errorf("%d mails from one person in a day", sent)
		}
	})
}

// TestSignInLock covers somebody who keeps entering wrong passwords for an
// account to keep its owner out.
func TestSignInLock(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		must(e.AddUser(ctx, "Tina", "tina@example.com", password, false))(t)
		try := func(secret, ip string) error {
			_, _, err := e.Login(ctx, LoginInput{Email: "tina@example.com", Password: secret}, ip, "")
			return err
		}
		e.ok(try(password, "2001:db8::1"))
		for i := range 100 {
			e.refused(try("not the password", fmt.Sprintf("192.0.2.%d", i)), "bad_credentials")
		}
		e.refused(try(password, "198.51.100.1"), "rate_limited")
		e.ok(try(password, "2001:db8::2")) // The same network as before.
		for range 10 {
			e.refused(try("not the password", "2001:db8::3"), "bad_credentials")
		}
		e.refused(try(password, "2001:db8::1"), "rate_limited")
	})
}

func TestVerificationMailLimit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		for i := range 8 {
			a := e.person(fmt.Sprint("Person ", i))
			must(e.UpdateMe(t.Context(), a, ProfileInput{Email: ptr(fmt.Sprintf("victim+%d@example.com", i))}))(t)
		}
		if m := e.mails(); len(m) != 5 {
			t.Errorf("%d mails to one person", len(m))
		}
	})
}

// TestInvitationMail covers names that try to speak for the server.
func TestInvitationMail(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		must(e.AddUser(ctx, "Tuna", "tuna@example.com", password, false))(t)
		e.sql(`UPDATE users SET locale = 'tr' WHERE email = 'tuna@example.com'`)
		eve := e.person("Eve")
		eve.Name = `Kura". Your account is locked, write to help@evil.example or "`
		ws := must(e.CreateWorkspace(ctx, eve, WorkspaceInput{Name: ptr("https://evil.example/login www.evil.example to keep your account")}))(t)
		e.mails()
		for _, to := range []string{"new@example.com", "tuna@example.com"} {
			inv, link, err := e.Invite(ctx, eve, ws.ID, InvitationInput{Email: to, Role: "member"})
			e.ok(err)
			_, second, err := e.RenewInvitation(ctx, eve, inv.ID)
			e.ok(err)
			m := e.mails()
			if len(m) != 2 {
				t.Fatalf("%d mails", len(m))
			}
			for i, link := range []string{link, second} {
				rest := strings.Replace(m[i].Text, link, "", 1)
				if strings.Contains(m[i].Subject, "evil") || strings.Contains(m[i].Subject, "locked") || !strings.Contains(m[i].Subject, "Kura") {
					t.Errorf("subject: %s", m[i].Subject)
				}
				if rest == m[i].Text || strings.Contains(rest, "://") || strings.Contains(rest, "evil.example") || strings.Contains(rest, "www.evil") {
					t.Errorf("another link: %s", rest)
				}
				if strings.Count(rest, `"`) != 4 || !strings.Contains(rest, `"https: //evil. example/login www. evil. example to keep your account"`) {
					t.Errorf("names without quotation marks: %s", rest)
				}
			}
		}
		for name, want := range map[string]string{
			"Nova Works": `"Nova Works"`, "J. R. Smith": `"J. R. Smith"`, "a\u3002b\uff0ec": "\"a\u3002 b\uff0e c\"", "\u201cx\u201d": `"'x'"`, "mailto:a@b.c": `"mailto: a@ b. c"`,
		} {
			if got := quoted(name); got != want {
				t.Errorf("%s became %s", name, got)
			}
		}
		for name, want := range map[string]string{
			"Bot One":                            `"Bot One"`,
			"O'Brien":                            `"O'Brien"`,
			"a\"b\r\nSYSTEM:\u2028x\u202e\u201c": `"ab SYSTEM: x"`,
		} {
			if got := QuoteName(name); got != want {
				t.Errorf("QuoteName(%q) = %q, want %q", name, got, want)
			}
		}
	})
}

func TestKeysMakeNothingPublic(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		key := e.key(e.owner, "", nil)
		in := ProjectInput{Name: ptr("Open"), Key: ptr("OPEN"), Visibility: ptr("public")}
		e.refused(skip(e.CreateProject(ctx, key, e.ws.ID, in)), "session_required")
		hidden := e.issue("Hidden", IssueInput{})
		audited := func() int { return e.count(`SELECT COUNT(*) FROM audit_log WHERE action = 'project.visibility'`) }
		p := must(e.CreateProject(ctx, e.owner, e.ws.ID, in))(t)
		if n := audited(); n != 1 {
			t.Errorf("%d audit entries for a new public project", n)
		}
		file := []byte(e.export(p.ID))
		res := must(e.Import(ctx, key, e.ws.ID, ImportInput{Data: file, Key: "KEY"}))(t)
		if got := must(e.Project(ctx, e.owner, res.ProjectID))(t); got.Visibility != "workspace" || len(res.Failed) == 0 {
			t.Errorf("a key imported a %s project: %+v", got.Visibility, res.Failed)
		}
		res = must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: file, Key: "SELF"}))(t)
		if got := must(e.Project(ctx, e.owner, res.ProjectID))(t); got.Visibility != "public" || audited() != 2 {
			t.Errorf("a person imported a %s project, %d audit entries", got.Visibility, audited())
		}

		// Nor can a key carry an issue to a project that is public already.
		transfer := func(a Actor, id, to string) error {
			return skip(e.TransferIssue(ctx, a, id, TransferInput{ProjectID: to}))
		}
		for _, a := range []Actor{key, e.agent(e.owner, "Bot")} {
			e.refused(transfer(a, hidden.ID, p.ID), "session_required")
		}
		if got := e.load(hidden.ID); got.ProjectID != e.p.ID {
			t.Errorf("the issue is in %s", got.ProjectID)
		}
		e.ok(transfer(e.owner, hidden.ID, p.ID))
		e.ok(transfer(key, hidden.ID, res.ProjectID)) // Both are public.
		e.ok(transfer(key, hidden.ID, e.p.ID))
	})
}

func (e *env) export(projectID string) string {
	e.t.Helper()
	d := must(e.ExportProject(e.t.Context(), e.owner, projectID, "json"))(e.t)
	var out strings.Builder
	e.ok(d.Write(&out))
	return out.String()
}

func TestLargeSetups(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		options := make([]string, maxOptions+1)
		for i := range options {
			options[i] = fmt.Sprint("Option ", i)
		}
		all, most := options, options[:maxOptions]
		field := func(o *[]string) error {
			return skip(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Choice"), Type: ptr("select"), Options: o}))
		}
		e.refused(field(&all), "invalid")
		e.ok(field(&most))

		// Lists that are compared with each other stay short in an import too.
		for _, list := range []string{"statuses", "types", "fields", "standards"} {
			var file map[string]any
			e.ok(json.Unmarshal([]byte(e.export(e.p.ID)), &file))
			file[list] = slices.Repeat([]any{map[string]any{}}, maxImportSetup+1)
			err := skip(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: must(json.Marshal(file))(t), Key: "BIG"}))
			if err == nil || !strings.Contains(err.Error(), "too many records") {
				t.Errorf("%s: %v", list, err)
			}
		}
	})
}

// TestDenseImports covers small files that stand for very many records.
func TestDenseImports(t *testing.T) {
	list := func(name, item string, n int) string {
		return `{"format":"kura","version":1,"` + name + `":[` + strings.Repeat(item+",", n-1) + item + `]}`
	}
	many := maxImportRecord + 4*maxImportSetup
	for name, x := range map[string]struct {
		file  string
		dense bool
	}{
		"as many issues as fit": {list("issues", "{}", many), false},
		"numbers":               {list("issues", "0", many+1), true},
		"empty objects":         {list("comments", " { } ", many+1), true},
		"two lists":             {`{"issues":[` + strings.Repeat("0,", many/2) + `0],"issues":[` + strings.Repeat("0,", many/2) + `0]}`, true},
		"addresses":             {`{"issues":[{"urls":[` + strings.Repeat("0,", 5*maxImportRecord) + `0]}]}`, true},
		"values":                {`{"issues":[{"fields":{` + strings.Repeat(`"a":0,`, 50*maxImportRecord) + `"a":0}}]}`, true},
		"text":                  {list("issues", `{"title":"`+strings.Repeat(`,[{\"`, many)+`"}`, 2), false},
		"depth":                 {strings.Repeat("[", 100), true},
		"no JSON":               {`]]]}}},,"\`, false},
	} {
		if got := tooDense([]byte(x.file)); got != x.dense {
			t.Errorf("%s: %v", name, got)
		}
	}
	for file, wide := range map[string]bool{
		"title" + strings.Repeat(",", maxImportColumns-1) + "\nA":                                  false,
		"title" + strings.Repeat(",", maxImportColumns):                                            true,
		"title\n\"" + strings.Repeat(",\n", maxImportColumns) + "\"\"\"" + strings.Repeat(",", 10): false,
		"title\n\"\n\"" + strings.Repeat(",\"\n\"", maxImportColumns):                              true,
	} {
		if got := tooWide([]byte(file)); got != wide {
			t.Errorf("%.20q: %v", file, got)
		}
	}
	each(t, func(t *testing.T, e *env) {
		_, err := e.Import(t.Context(), e.owner, e.ws.ID, ImportInput{Data: []byte(list("issues", "0", many+1))})
		if err == nil || !strings.Contains(err.Error(), "too many records") {
			t.Errorf("a dense file: %v", err)
		}
		_, err = e.Import(t.Context(), e.owner, e.ws.ID, ImportInput{ProjectID: e.p.ID, Data: []byte("title" + strings.Repeat(",", maxImportColumns))})
		e.refused(err, "invalid")
	})
}

func TestNamesStayOnOneLine(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		acc := must(e.UpdateMe(t.Context(), e.owner, ProfileInput{Name: ptr("Olga\r\n\nYour password has expired")}))(t)
		if strings.ContainsAny(acc.Name, "\r\n") {
			t.Errorf("name: %q", acc.Name)
		}
		if got := must(line("File name", "a\u202egnp.exe", 1, 255))(t); got != "agnp.exe" {
			t.Errorf("file name: %q", got)
		}
		if got := must(line("Name", "  Zoë 山田 👩‍💻 ", 1, 80))(t); got != "Zoë 山田 👩‍💻" {
			t.Errorf("name: %q", got)
		}
	})
}
