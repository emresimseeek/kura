package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestCheckBackup(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.fill()
		must(e.AddFile(ctx, e.owner, "NOVA-1", "", "notes.txt", strings.NewReader("attached")))(t)
		target := filepath.Join(t.TempDir(), "kura.tar.gz")
		must(e.Backup(ctx, target))(t)
		raw := must(os.ReadFile(target))(t)
		check := func(r io.Reader) BackupCheck {
			t.Helper()
			return e.checkArchive(ctx, "kura.tar.gz", func(context.Context) (io.ReadCloser, error) { return io.NopCloser(r), nil })
		}

		c := must(e.CheckBackup(ctx, target))(t)
		if c.State != checkGood || c.Error != "" || c.OtherKey || int(c.Files) != e.blobs() ||
			int(c.Issues) != e.count(`SELECT COUNT(*) FROM issues`) || int(c.Pages) != e.count(`SELECT COUNT(*) FROM pages`) {
			t.Errorf("a whole backup: %+v", c)
		}
		var skipped []string
		if e.DB.Dialect == store.Postgres {
			skipped = []string{skippedLoad}
		}
		if !slices.Equal(c.Skipped, skipped) {
			t.Errorf("not checked: %v", c.Skipped)
		}

		flipped := bytes.Clone(raw)
		// In the checksum of the content: some bits of packed data can change without changing the content.
		flipped[len(flipped)-8] ^= 1
		for name, r := range map[string]io.Reader{
			"cut":        bytes.NewReader(raw[:len(raw)-20]),
			"flipped":    bytes.NewReader(flipped),
			"not an one": strings.NewReader("hello"),
		} {
			if c := check(r); c.State != checkDamaged || c.Error == "" {
				t.Errorf("%s: %+v", name, c)
			}
		}
		// A storage that breaks off says nothing about the archive.
		broken := io.MultiReader(bytes.NewReader(raw[:len(raw)/2]), iotest.ErrReader(errors.New("connection reset")))
		if c := check(broken); c.State != checkUnchecked || !strings.Contains(c.Error, "connection reset") {
			t.Errorf("broken off: %+v", c)
		}

		// A file that the database lists and the storage has lost.
		var sha string
		e.ok(e.DB.Q().Get(ctx, &sha, `SELECT MIN(sha256) FROM files`))
		e.ok(filepath.WalkDir(e.Cfg.DataDir, func(path string, _ fs.DirEntry, err error) error {
			if err == nil && filepath.Base(path) == sha {
				return os.Remove(path)
			}
			return err
		}))
		must(e.Backup(ctx, target))(t)
		if c := must(e.CheckBackup(ctx, target))(t); c.State != checkDamaged || !strings.Contains(c.Error, "lacks 1 of") {
			t.Errorf("with a lost file: %+v", c)
		}
		if left, _ := filepath.Glob(filepath.Join(e.Cfg.DataDir, backupTemp+"*")); len(left) > 0 {
			t.Errorf("the checks left %v behind", left)
		}
	})
}

func TestBackupTrouble(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	ago := func(hours int) int64 { return now.Add(-time.Duration(hours) * time.Hour).UnixMilli() }
	at := func(hours int) time.Time { return time.UnixMilli(ago(hours)) }
	check := func(state, archive string, hours int) checkState {
		return checkState{BackupCheck: BackupCheck{State: state, Archive: archive, CheckedAt: ago(hours)}}
	}
	for name, x := range map[string]struct {
		b       backupState
		c       checkState
		started time.Time
		problem string
		good    bool
	}{
		"good":                       {backupState{SuccessAt: ago(9), Archive: "b"}, check(checkGood, "b", 8), at(100), "", true},
		"failed":                     {backupState{SuccessAt: ago(9), Archive: "b", Error: "full"}, check(checkGood, "b", 8), at(100), troubleFailed, false},
		"failed before the first":    {backupState{Error: "full"}, checkState{}, at(1), troubleFailed, false},
		"late":                       {backupState{SuccessAt: ago(37), Archive: "b"}, check(checkGood, "b", 36), at(1), troubleLate, false},
		"just in time":               {backupState{SuccessAt: ago(36), Archive: "b"}, check(checkGood, "b", 35), at(1), "", true},
		"damaged":                    {backupState{SuccessAt: ago(9), Archive: "b"}, check(checkDamaged, "b", 8), at(100), checkDamaged, false},
		"not checked":                {backupState{SuccessAt: ago(9), Archive: "b"}, check(checkUnchecked, "b", 8), at(100), checkUnchecked, false},
		"checked long ago":           {backupState{SuccessAt: ago(9), Archive: "b"}, check(checkGood, "a", 37), at(100), checkUnchecked, false},
		"being checked":              {backupState{SuccessAt: ago(1), Archive: "b"}, check(checkGood, "a", 25), at(100), "", false},
		"first one after the update": {backupState{SuccessAt: ago(9)}, checkState{}, at(1), "", false},
		"never checked":              {backupState{SuccessAt: ago(9)}, checkState{}, at(37), checkUnchecked, false},
		"set up a moment ago":        {backupState{}, checkState{}, at(1), "", false},
		"never made":                 {backupState{}, checkState{}, at(37), troubleLate, false},
	} {
		if problem, good := trouble(x.b, x.c, now, x.started); problem != x.problem || good != x.good {
			t.Errorf("%s: got %q and %v", name, problem, good)
		}
	}
}

func TestBackupNotices(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.BackupDir, e.Cfg.SMTPURL = "/backups", "smtp://mail.test"
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		admin, other := e.owner, e.person("Mia Member")
		admin.IsAdmin = true
		inbox := func(a Actor, in NotificationQuery) NotificationList {
			t.Helper()
			return must(e.Notifications(ctx, a, in))(t)
		}
		mails := func() int { return e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'mail'`) }
		// Each state holds for two rounds, and only the first one tells.
		step := func(at int64, failed error, state string, notices, unread, sent int) {
			t.Helper()
			_ = e.saveBackupState(ctx, placeDisk, "a", at, failed)
			e.ok(saveSetting(ctx, e.DB.Q(), "backup_check_disk", toJSON(checkState{Name: "/backups",
				BackupCheck: BackupCheck{Archive: "a", CheckedAt: store.Now(), State: state, Error: "why"}})))
			for range 2 {
				e.ok(e.WatchBackups(ctx))
			}
			if got := inbox(admin, NotificationQuery{}); len(got.Items) != notices || got.Unread != unread || mails() != sent {
				t.Fatalf("%d notices, %d unread and %d mails instead of %d, %d and %d", len(got.Items), got.Unread, mails(), notices, unread, sent)
			}
		}
		step(store.Now(), nil, checkGood, 0, 0, 0)
		step(0, errors.New("disk full"), checkGood, 1, 1, 1)
		// Another fault is no news while the first one is known.
		step(store.Now(), nil, checkDamaged, 1, 1, 1)
		step(store.Now(), nil, checkGood, 2, 2, 2)

		got := inbox(admin, NotificationQuery{}).Items
		if got[0].Event.Kind != noticeBackupGood || got[1].Event.Kind != noticeBackupFailed || got[1].Details["error"] != "disk full" ||
			got[1].Details["problem"] != troubleFailed || got[1].Details["name"] != "/backups" || got[1].Title == "" {
			t.Errorf("the notices are %+v", got)
		}
		if rest := inbox(admin, NotificationQuery{Before: got[0].ID, Limit: 1}).Items; len(rest) != 1 || rest[0].ID != got[1].ID {
			t.Errorf("before the newest are %+v", rest)
		}
		for name, list := range map[string]NotificationList{
			"somebody else":  inbox(other, NotificationQuery{}),
			"a key":          inbox(e.key(admin, "", nil), NotificationQuery{}),
			"one workspace":  inbox(admin, NotificationQuery{WorkspaceID: e.ws.ID}),
			"no longer such": inbox(e.owner, NotificationQuery{}),
		} {
			if len(list.Items) != 0 || list.Unread != 0 {
				t.Errorf("%s sees %+v", name, list)
			}
		}
		if list := inbox(admin, NotificationQuery{Kind: []string{"assigned"}}); len(list.Items) != 0 {
			t.Errorf("among what was assigned is %+v", list.Items)
		}
		e.ok(e.MarkNotifications(ctx, admin, []string{got[0].ID}, false, true))
		if list := inbox(admin, NotificationQuery{Unread: true}); list.Unread != 1 || len(list.Items) != 1 || list.Items[0].ID != got[1].ID {
			t.Errorf("unread are %+v", list)
		}
		e.ok(e.DeleteNotifications(ctx, other, nil, false, true))
		e.ok(e.DeleteNotifications(ctx, admin, nil, true, false))
		if list := inbox(admin, NotificationQuery{}); len(list.Items) != 1 || list.Items[0].ID != got[1].ID {
			t.Errorf("after deleting the read ones there are %+v", list)
		}
	})
}
