package service

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/klauspost/compress/gzip"

	"github.com/emresimseeek/kura/internal/files"
	"github.com/emresimseeek/kura/internal/jira"
	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	jiraMaxFileAttempts    = 3
	jiraMovedFromJiraTitle = "Moved from Jira"
	jiraPageExtID          = "moved_from_jira"
	jiraMaxFileNameRunes   = 255
	jiraHistoryPartReserve = 32
	// jiraFileLease covers one download at its longest and the saving of the file.
	jiraFileLease = jira.FileTimeout + 2*time.Minute
)

var jiraEmailRe = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

type jiraFileRecordData struct {
	IssueID      string `json:"issue_id"`
	IssueKey     string `json:"issue_key"`
	AttachmentID string `json:"attachment_id"`
	Filename     string `json:"filename"`
	Size         int64  `json:"size"`
	MimeType     string `json:"mime_type,omitempty"`
	// Content is stored only for self-hosted Jira, where attachment URLs come from metadata.
	Content    string `json:"content,omitempty"`
	Created    string `json:"created,omitempty"`
	AuthorKey  string `json:"author_key,omitempty"`
	AuthorName string `json:"author_name,omitempty"`
	// NameUnique is true only when no other attachment on the same issue (kept or dropped)
	// shares the same lowercased filename, so placeholder rewriting cannot link the wrong file.
	NameUnique bool   `json:"name_unique,omitempty"`
	RunID      string `json:"run_id"`
	Reason     string `json:"reason,omitempty"`
}

type jiraHistoryAuthor struct {
	AccountID   string `json:"account_id,omitempty"`
	AccountType string `json:"account_type,omitempty"`
	Name        string `json:"name,omitempty"`
	Key         string `json:"key,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Active      bool   `json:"active"`
}

type jiraHistoryLine struct {
	IssueID     string             `json:"issue_id"`
	IssueKey    string             `json:"issue_key"`
	KuraKey     string             `json:"kura_key"`
	ChangelogID string             `json:"changelog_id,omitempty"`
	Created     string             `json:"created,omitempty"`
	Author      *jiraHistoryAuthor `json:"author,omitempty"`
	Items       []jira.ChangeItem  `json:"items"`
}

func isImportDiskFull(err error) bool {
	return errors.Is(err, errNoSpace) || store.IsDiskFull(err)
}

func isTooLargeError(err error) bool {
	if errors.Is(err, files.ErrTooLarge) {
		return true
	}
	status, code, _ := StatusOf(err)
	return status == 413 || code == "too_large"
}

func retryableJiraFileError(err error) bool {
	if err == nil {
		return false
	}
	if jira.KindOf(err) == jira.ErrUnreachable {
		return true
	}
	if e, ok := errors.AsType[*jira.Error](err); ok && e.Kind == jira.ErrBadResponse && e.Status >= 500 {
		return true
	}
	return false
}

func sleepJiraRetry(ctx context.Context, s *Service, attempt int) error {
	d := time.Duration(1<<min(attempt, 4)) * time.Second
	if s.importRetrySleep != nil {
		return s.importRetrySleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func clampJiraFileName(raw, fallbackID string) string {
	name := raw[strings.LastIndexAny(raw, `/\`)+1:]
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(name, ""))
	name = strings.TrimSpace(name)
	if name == "" {
		if fallbackID != "" {
			name = "file-" + fallbackID
		} else {
			name = "file"
		}
	}
	if utf8.RuneCountInString(name) <= jiraMaxFileNameRunes {
		return name
	}
	ext := path.Ext(name)
	if extRunes := utf8.RuneCountInString(ext); ext != "" && extRunes < 32 && extRunes < jiraMaxFileNameRunes-1 {
		stem, _ := jira.ClampRunes(strings.TrimSuffix(name, ext), jiraMaxFileNameRunes-extRunes)
		return stem + ext
	}
	clamped, _ := jira.ClampRunes(name, jiraMaxFileNameRunes)
	return clamped
}

func jiraFileNoteDetail(prefix, name string, size int64, suffix string) string {
	short, _ := jira.ClampRunes(name, jiraNoteDetailMax)
	out := prefix + short + " (" + strconv.FormatInt(size, 10) + " bytes)"
	if suffix != "" {
		out += " " + suffix
	}
	return out
}

func jiraFileProgressCounts(st *jiraRunState) map[string]ImportCount {
	done := st.Counts.FilesImported + st.Counts.FilesExisting + st.Counts.FilesTooLarge + st.Counts.FilesMissing + st.Counts.FilesRefused + st.Counts.FilesFailed
	return map[string]ImportCount{
		"issues": {Done: st.Counts.JiraIssues, Total: max(st.ApproxTotal, st.Counts.JiraIssues)},
		"files":  {Done: done, Total: max(st.Counts.JiraFiles, done)},
	}
}

func (j *jiraImportSource) runImportFilesPhase(
	ctx context.Context,
	client *jira.Client,
	turn *ImportTurn,
	st *jiraRunState,
	stepHook func(string),
) ImportTurnResult {
	projectID := deref(turn.Import.ProjectID)
	batchSize := turn.Service.jiraImportBatchSize()
	maxBytes := turn.Service.Cfg.MaxUploadBytes

	for ctx.Err() == nil && st.Phase == jiraRunPhaseFiles {
		var waiting []importRecordRow
		if err := turn.Service.DB.ReadTx(ctx, func(q *store.Q) error {
			return q.Select(ctx, &waiting, `SELECT `+importRecordColumns+` FROM import_records
				WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND state = ? AND id > ?
				ORDER BY id LIMIT ?`,
				projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordFile, ImportRecordWaiting, st.FilesCursor, batchSize)
		}); err != nil {
			return jiraTurnError(err)
		}

		if len(waiting) == 0 {
			if err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
				st.Phase = jiraRunPhaseOrder
				st.FilesCursor = ""
				ts.SetCounts(jiraFileProgressCounts(st))
				ts.MarkProgress()
				return ts.SetPlace(st)
			}); err != nil {
				return jiraTurnError(err)
			}
			stepHook(jiraRunPhaseFiles)
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}

		for _, rec := range waiting {
			if ctx.Err() != nil {
				return ImportTurnResult{Outcome: ImportOutcomeContinue}
			}
			var data jiraFileRecordData
			_ = json.Unmarshal([]byte(rec.DataRaw), &data)

			// Verify the target issue still exists and is not in the trash.
			var issueDeleted *int64
			var issueCreatedAt int64
			var issueFound bool
			if err := turn.Service.DB.ReadTx(ctx, func(q *store.Q) error {
				var row struct {
					DeletedAt *int64 `db:"deleted_at"`
					CreatedAt int64  `db:"created_at"`
				}
				err := q.Get(ctx, &row, `SELECT deleted_at, created_at FROM issues WHERE id = ? AND project_id = ?`, data.IssueID, projectID)
				if store.NotFound(err) {
					return nil
				}
				if err != nil {
					return err
				}
				issueFound = true
				issueDeleted = row.DeletedAt
				issueCreatedAt = row.CreatedAt
				return nil
			}); err != nil {
				return jiraTurnError(err)
			}
			if !issueFound || issueDeleted != nil {
				if res := j.skipJiraFile(ctx, turn, st, rec, data, "issue_deleted", "file_missing",
					jiraFileNoteDetail("File skipped because issue was deleted: ", data.Filename, data.Size, ""),
					map[string]any{"filename": data.Filename, "attachment_id": data.AttachmentID, "size_bytes": data.Size, "reason": "issue_deleted"}); res.Outcome != ImportOutcomeContinue {
					return res
				}
				continue
			}

			// Enforce upload size limit before checking disk or opening a download request.
			if maxBytes > 0 && data.Size > maxBytes {
				if res := j.skipJiraFile(ctx, turn, st, rec, data, "too_large", "file_too_large",
					jiraFileNoteDetail("File exceeds upload limit: ", data.Filename, data.Size, "limit "+strconv.FormatInt(maxBytes, 10)+" bytes"),
					map[string]any{"filename": data.Filename, "attachment_id": data.AttachmentID, "size_bytes": data.Size, "limit_bytes": maxBytes}); res.Outcome != ImportOutcomeContinue {
					return res
				}
				continue
			}

			check, err := turn.Service.checkDiskSpace()
			if err == nil && check != nil && data.Size > 0 {
				err = check(data.Size)
			}
			if err != nil {
				if isImportDiskFull(err) {
					j.noteImportDiskFull(ctx, turn, data.IssueKey, data.Filename, data.Size)
					return ImportTurnResult{Outcome: ImportOutcomeStop, StopReason: ImportStopNoSpace, Err: err}
				}
				return jiraTurnError(err)
			}

			cleanName := clampJiraFileName(data.Filename, data.AttachmentID)
			att := jira.Attachment{
				ID:       jira.FlexID(data.AttachmentID),
				Filename: data.Filename,
				Size:     data.Size,
				MimeType: data.MimeType,
				Content:  data.Content,
			}

			// A file has its full time even when the turn ends meanwhile: from here
			// on only a stop of the import or of the server ends the work on it.
			var saved File
			var dlBytes int64
			var dlErr error
			var fileCtx context.Context
			for attempt := 0; attempt < jiraMaxFileAttempts; attempt++ {
				fileCtx, err = turn.holdLease(jiraFileLease)
				if err != nil {
					return jiraTurnError(err)
				}
				if attempt > 0 {
					if err := sleepJiraRetry(fileCtx, turn.Service, attempt-1); err != nil {
						return ImportTurnResult{Outcome: ImportOutcomeContinue}
					}
				}
				saved, dlBytes, dlErr = streamAndSaveJiraFile(fileCtx, client, turn.Service, att, cleanName, maxBytes, check)
				if dlErr == nil || !retryableJiraFileError(dlErr) || fileCtx.Err() != nil {
					break
				}
			}

			if dlErr != nil {
				if fileCtx.Err() != nil && (errors.Is(dlErr, context.Canceled) || errors.Is(dlErr, context.DeadlineExceeded)) {
					return ImportTurnResult{Outcome: ImportOutcomeContinue}
				}
				if isImportDiskFull(dlErr) {
					j.noteImportDiskFull(fileCtx, turn, data.IssueKey, data.Filename, max(data.Size, dlBytes))
					return ImportTurnResult{Outcome: ImportOutcomeStop, StopReason: ImportStopNoSpace, Err: dlErr}
				}
				sizeBytes := max(data.Size, dlBytes)
				switch jira.KindOf(dlErr) {
				case jira.ErrWait:
					return jiraTurnError(dlErr)
				case jira.ErrAuth:
					if e, ok := errors.AsType[*jira.Error](dlErr); !ok || e.Status != http.StatusForbidden {
						return jiraTurnError(dlErr)
					}
					// Jira also refuses single files. The token is good while it reads the project.
					if _, err := client.Project(fileCtx, turn.Import.SourceKey); err != nil {
						return jiraTurnError(err)
					}
					if res := j.skipJiraFile(fileCtx, turn, st, rec, data, "refused", "file_refused",
						jiraFileNoteDetail("Jira refused access to the file: ", data.Filename, sizeBytes, ""),
						map[string]any{"filename": data.Filename, "attachment_id": data.AttachmentID, "size_bytes": sizeBytes, "reason": "forbidden"}); res.Outcome != ImportOutcomeContinue {
						return res
					}
				case jira.ErrTooLarge:
					if res := j.skipJiraFile(fileCtx, turn, st, rec, data, "too_large", "file_too_large",
						jiraFileNoteDetail("File exceeds upload limit: ", data.Filename, sizeBytes, "limit "+strconv.FormatInt(maxBytes, 10)+" bytes"),
						map[string]any{"filename": data.Filename, "attachment_id": data.AttachmentID, "size_bytes": sizeBytes, "limit_bytes": maxBytes}); res.Outcome != ImportOutcomeContinue {
						return res
					}
				case jira.ErrNotFound:
					if res := j.skipJiraFile(fileCtx, turn, st, rec, data, "missing", "file_missing",
						jiraFileNoteDetail("File is no longer available in Jira: ", data.Filename, sizeBytes, ""),
						map[string]any{"filename": data.Filename, "attachment_id": data.AttachmentID, "size_bytes": sizeBytes}); res.Outcome != ImportOutcomeContinue {
						return res
					}
				case jira.ErrBlocked:
					if res := j.skipJiraFile(fileCtx, turn, st, rec, data, "refused", "file_refused",
						jiraFileNoteDetail("File download address was refused: ", data.Filename, sizeBytes, ""),
						map[string]any{"filename": data.Filename, "attachment_id": data.AttachmentID, "size_bytes": sizeBytes, "reason": "blocked"}); res.Outcome != ImportOutcomeContinue {
						return res
					}
				case jira.ErrRedirect:
					if res := j.skipJiraFile(fileCtx, turn, st, rec, data, "refused", "file_refused",
						jiraFileNoteDetail("File download redirect was refused: ", data.Filename, sizeBytes, ""),
						map[string]any{"filename": data.Filename, "attachment_id": data.AttachmentID, "size_bytes": sizeBytes, "reason": "redirect"}); res.Outcome != ImportOutcomeContinue {
						return res
					}
				case jira.ErrBadResponse:
					if e, ok := errors.AsType[*jira.Error](dlErr); ok && e.Status >= 500 {
						if res := j.skipJiraFile(fileCtx, turn, st, rec, data, "download_failed", "file_failed",
							jiraFileNoteDetail("File download failed after retries: ", data.Filename, sizeBytes, ""),
							map[string]any{"filename": data.Filename, "attachment_id": data.AttachmentID, "size_bytes": sizeBytes}); res.Outcome != ImportOutcomeContinue {
							return res
						}
					} else {
						if res := j.skipJiraFile(fileCtx, turn, st, rec, data, "refused", "file_refused",
							jiraFileNoteDetail("File download was refused: ", data.Filename, sizeBytes, ""),
							map[string]any{"filename": data.Filename, "attachment_id": data.AttachmentID, "size_bytes": sizeBytes, "reason": "bad_response"}); res.Outcome != ImportOutcomeContinue {
							return res
						}
					}
				case jira.ErrUnreachable:
					if res := j.skipJiraFile(fileCtx, turn, st, rec, data, "download_failed", "file_failed",
						jiraFileNoteDetail("File download failed after retries: ", data.Filename, sizeBytes, ""),
						map[string]any{"filename": data.Filename, "attachment_id": data.AttachmentID, "size_bytes": sizeBytes}); res.Outcome != ImportOutcomeContinue {
						return res
					}
				default:
					if isTooLargeError(dlErr) {
						if res := j.skipJiraFile(fileCtx, turn, st, rec, data, "too_large", "file_too_large",
							jiraFileNoteDetail("File exceeds upload limit: ", data.Filename, sizeBytes, "limit "+strconv.FormatInt(maxBytes, 10)+" bytes"),
							map[string]any{"filename": data.Filename, "attachment_id": data.AttachmentID, "size_bytes": sizeBytes, "limit_bytes": maxBytes}); res.Outcome != ImportOutcomeContinue {
							return res
						}
					} else {
						return jiraTurnError(dlErr)
					}
				}
				continue
			}

			// Commit the file row, resolve import_records, and rewrite unique placeholders in one transaction.
			stored := decodeJiraStored(turn.Import.Mapping)
			if err := turn.Tx(fileCtx, func(q *store.Q, ts *ImportTurnState) error {
				if err := lockProject(fileCtx, q, projectID); err != nil {
					return err
				}
				cur, found, err := ts.LookupRecord(fileCtx, projectID, jiraRecordFile, rec.ExternalID)
				if err != nil {
					return err
				}
				if !found || cur.State != ImportRecordWaiting {
					st.FilesCursor = rec.ID
					return ts.SetPlace(st)
				}
				var proj Project
				if err := q.Get(fileCtx, &proj, `SELECT * FROM projects WHERE id = ?`, projectID); err != nil {
					return err
				}
				role, err := turn.Service.workspaceRole(fileCtx, q, turn.Actor, proj.WorkspaceID, canWrite)
				if err != nil {
					return err
				}
				managed := workspaceLevel(role) == canManage && turn.Actor.Person() == nil
				credit, _, err := buildJiraCredit(fileCtx, q, proj.WorkspaceID, turn.Actor, managed, stored)
				if err != nil {
					return err
				}
				authorID, _, err := credit.resolve(optional(data.AuthorKey), optional(data.AuthorName))
				if err != nil {
					return err
				}
				createdAt, ok := jira.ParseJiraTime(data.Created)
				if !ok {
					if issueCreatedAt > 0 {
						createdAt = issueCreatedAt
					} else {
						createdAt = turn.Clock().UnixMilli()
					}
				}
				saved.WorkspaceID = &proj.WorkspaceID
				saved.IssueID = &data.IssueID
				saved.PageID = nil
				saved.UploadedBy = authorID
				saved.CreatedAt = createdAt
				saved.URL = filesPath + saved.ID

				if err := insertFile(fileCtx, q, saved); err != nil {
					return err
				}
				if err := rewriteIssueTexts(fileCtx, q, proj, data.IssueID, func(text string) string {
					if data.NameUnique && data.Filename != "" {
						text = rewriteJiraFilePlaceholders(text, jira.EscapeFilePlaceholder(data.Filename), saved.Markdown())
					}
					return jira.MapFileLinks(text, func(image bool, label, target string) string {
						switch {
						case target != rec.ExternalID:
							return jira.FileLink(image, label, target)
						case image && saved.Inline():
							return "![" + label + "](" + saved.URL + ")"
						}
						return "[" + label + "](" + saved.URL + ")"
					})
				}); err != nil {
					return err
				}
				if credit.vouched && !st.Vouched {
					st.Vouched = true
					if err := q.Exec(fileCtx, `UPDATE spaces SET vouched = TRUE WHERE project_id = ? AND NOT vouched`, projectID); err != nil {
						return err
					}
				}
				if credit.withheld {
					st.Withheld = true
				}
				if _, err := ts.ResolveRecord(fileCtx, projectID, jiraRecordFile, rec.ExternalID, saved.ID, data); err != nil {
					return err
				}
				st.FilesCursor = rec.ID
				st.Counts.FilesImported++
				ts.SetCounts(jiraFileProgressCounts(st))
				ts.MarkProgress()
				return ts.SetPlace(st)
			}); err != nil {
				return jiraTurnError(err)
			}
			stepHook(jiraRunPhaseFiles)
		}
	}
	return ImportTurnResult{Outcome: ImportOutcomeContinue}
}

func (j *jiraImportSource) skipJiraFile(
	ctx context.Context,
	turn *ImportTurn,
	st *jiraRunState,
	rec importRecordRow,
	data jiraFileRecordData,
	reason, noteReason, detail string,
	noteData map[string]any,
) ImportTurnResult {
	projectID := deref(turn.Import.ProjectID)
	err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
		// Texts of the issue change below.
		if err := lockProject(ctx, q, projectID); err != nil {
			return err
		}
		data.Reason = reason
		raw, err := redactImportJSON(data, turn.Token)
		if err != nil {
			return err
		}
		nowMs := turn.Clock().UnixMilli()
		n, err := q.ExecN(ctx, `UPDATE import_records SET state = ?, data = ?, updated_at = ?
			WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND external_id = ? AND state = ?`,
			ImportRecordSkipped, raw, nowMs, projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordFile, rec.ExternalID, ImportRecordWaiting)
		if err != nil {
			return err
		}
		if n > 0 {
			switch reason {
			case "too_large":
				st.Counts.FilesTooLarge++
			case "missing", "issue_deleted":
				st.Counts.FilesMissing++
			case "refused":
				st.Counts.FilesRefused++
			default:
				st.Counts.FilesFailed++
			}
			st.Counts.SkippedFiles++
			if _, err := ts.AddNote(ctx, noteReason, data.IssueKey, detail, noteData); err != nil {
				return err
			}
			var proj Project
			if err := q.Get(ctx, &proj, `SELECT * FROM projects WHERE id = ?`, projectID); err != nil {
				return err
			}
			if err := rewriteIssueTexts(ctx, q, proj, data.IssueID, func(text string) string {
				return jira.MapFileLinks(text, func(image bool, label, target string) string {
					if target != rec.ExternalID {
						return jira.FileLink(image, label, target)
					}
					return `\[` + label + `\]`
				})
			}); err != nil {
				return err
			}
		}
		st.FilesCursor = rec.ID
		ts.SetCounts(jiraFileProgressCounts(st))
		ts.MarkProgress()
		return ts.SetPlace(st)
	})
	if err != nil {
		return jiraTurnError(err)
	}
	return ImportTurnResult{Outcome: ImportOutcomeContinue}
}

func (j *jiraImportSource) noteImportDiskFull(ctx context.Context, turn *ImportTurn, extID, name string, size int64) {
	// Best-effort note; stop_reason=no_space is still persisted even if the database is also full.
	_ = turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
		detail := "Not enough free disk space on the server to continue importing"
		if name != "" {
			detail = jiraFileNoteDetail("Not enough free disk space to store ", name, size, "")
		}
		_, err := ts.AddNote(ctx, "no_space", extID, detail, map[string]any{"filename": name, "size_bytes": size})
		return err
	})
}

func streamAndSaveJiraFile(
	ctx context.Context,
	client *jira.Client,
	s *Service,
	att jira.Attachment,
	cleanName string,
	maxBytes int64,
	check func(size int64) error,
) (File, int64, error) {
	pr, pw := io.Pipe()
	dlCtx, dlCancel := context.WithCancel(ctx)
	var dlBytes int64
	var dlErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		dlBytes, dlErr = client.DownloadAttachment(dlCtx, att, maxBytes, pw)
		_ = pw.CloseWithError(dlErr)
	}()
	f, saveErr := s.saveFileChecked(ctx, cleanName, pr, check)
	dlCancel()
	_ = pr.CloseWithError(saveErr)
	<-done

	if saveErr != nil && isImportDiskFull(saveErr) {
		return File{}, dlBytes, saveErr
	}
	if jira.KindOf(dlErr) != 0 {
		return File{}, dlBytes, dlErr
	}
	if isTooLargeError(saveErr) {
		return File{}, max(dlBytes, att.Size), &jira.Error{Kind: jira.ErrTooLarge, Message: "attachment exceeded size limit"}
	}
	if dlErr != nil {
		return File{}, dlBytes, dlErr
	}
	if saveErr != nil {
		return File{}, dlBytes, saveErr
	}
	return f, dlBytes, nil
}

// rewriteIssueTexts applies rewrite to the description and the comments of an issue.
func rewriteIssueTexts(ctx context.Context, q *store.Q, proj Project, issueID string, rewrite func(string) string) error {
	var iss struct {
		Title       string `db:"title"`
		Description string `db:"description"`
		DeletedAt   *int64 `db:"deleted_at"`
	}
	if err := q.Get(ctx, &iss, `SELECT title, description, deleted_at FROM issues WHERE id = ?`, issueID); store.NotFound(err) || iss.DeletedAt != nil {
		return nil
	} else if err != nil {
		return err
	}
	if next := rewrite(iss.Description); next != iss.Description && len(next) <= jira.MaxTextBytes {
		checks, checked := refs.Checklist(next)
		if err := q.Exec(ctx, `UPDATE issues SET description = ?, checklist_total = ?, checklist_done = ? WHERE id = ?`, next, checks, checked, issueID); err != nil {
			return err
		}
		if err := indexIssue(ctx, q, proj, Issue{ID: issueID, Title: iss.Title, Description: next}); err != nil {
			return err
		}
	}
	var cms []struct {
		ID   string `db:"id"`
		Body string `db:"body"`
	}
	if err := q.Select(ctx, &cms, `SELECT id, body FROM comments WHERE issue_id = ?`, issueID); err != nil {
		return err
	}
	for _, cm := range cms {
		next := rewrite(cm.Body)
		if next != cm.Body && len(next) <= jira.MaxTextBytes {
			if err := q.Exec(ctx, `UPDATE comments SET body = ? WHERE id = ?`, next, cm.ID); err != nil {
				return err
			}
			if err := indexComment(ctx, q, proj.WorkspaceID, proj.ID, &issueID, nil, cm.ID, next); err != nil {
				return err
			}
		}
	}
	return nil
}

// rewriteJiraFilePlaceholders replaces placeholder with replacement outside
// fenced code blocks and inline code spans, escaping pipes inside table rows.
func rewriteJiraFilePlaceholders(text, placeholder, replacement string) string {
	if text == "" || placeholder == "" || !strings.Contains(text, placeholder) {
		return text
	}
	tableRepl := replacement
	if strings.ContainsRune(replacement, '|') {
		tableRepl = strings.ReplaceAll(replacement, "|", `\|`)
	}
	lines := strings.Split(text, "\n")
	var fenceChar byte
	fenceLen := 0
	changed := false
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if fenceLen == 0 {
			if len(line)-len(trimmed) <= 3 && len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
				n := countLeadingByte(trimmed, trimmed[0])
				if n >= 3 {
					fenceChar = trimmed[0]
					fenceLen = n
					continue
				}
			}
		} else {
			if len(line)-len(trimmed) <= 3 && len(trimmed) >= fenceLen && trimmed[0] == fenceChar {
				n := countLeadingByte(trimmed, fenceChar)
				if n >= fenceLen && strings.TrimSpace(trimmed[n:]) == "" {
					fenceLen = 0
					fenceChar = 0
				}
			}
			continue
		}
		if !strings.Contains(line, placeholder) {
			continue
		}
		repl := replacement
		if strings.HasPrefix(trimmed, "|") {
			repl = tableRepl
		}
		next := replaceOutsideInlineCode(line, placeholder, repl)
		if next != line {
			lines[i] = next
			changed = true
		}
	}
	if !changed {
		return text
	}
	return strings.Join(lines, "\n")
}

func countLeadingByte(s string, b byte) int {
	n := 0
	for n < len(s) && s[n] == b {
		n++
	}
	return n
}

func replaceOutsideInlineCode(line, placeholder, replacement string) string {
	if !strings.ContainsRune(line, '`') {
		return strings.ReplaceAll(line, placeholder, replacement)
	}
	var out strings.Builder
	out.Grow(len(line))
	pos := 0
	changed := false
	for pos < len(line) {
		tick := strings.IndexByte(line[pos:], '`')
		if tick < 0 {
			seg := line[pos:]
			if strings.Contains(seg, placeholder) {
				out.WriteString(strings.ReplaceAll(seg, placeholder, replacement))
				changed = true
			} else {
				out.WriteString(seg)
			}
			break
		}
		if tick > 0 {
			seg := line[pos : pos+tick]
			if strings.Contains(seg, placeholder) {
				out.WriteString(strings.ReplaceAll(seg, placeholder, replacement))
				changed = true
			} else {
				out.WriteString(seg)
			}
		}
		start := pos + tick
		run := countLeadingByte(line[start:], '`')
		// Match closing backtick run of exact same length.
		search := start + run
		closeEnd := -1
		for search < len(line) {
			next := strings.IndexByte(line[search:], '`')
			if next < 0 {
				break
			}
			at := search + next
			n := countLeadingByte(line[at:], '`')
			if n == run {
				closeEnd = at + n
				break
			}
			search = at + n
		}
		if closeEnd < 0 {
			// Unmatched backticks are literal text; only keep the opening run raw.
			out.WriteString(line[start : start+run])
			pos = start + run
			continue
		}
		out.WriteString(line[start:closeEnd])
		pos = closeEnd
	}
	if !changed {
		return line
	}
	return out.String()
}

// --- Change history archive & "Moved from Jira" wiki page ---

func scrubJiraHistoryEmails(s string) string {
	if !strings.ContainsRune(s, '@') {
		return s
	}
	return jiraEmailRe.ReplaceAllString(s, "[removed]")
}

func sanitizeJiraHistoryAuthor(u *jira.User) *jiraHistoryAuthor {
	if u == nil {
		return nil
	}
	return &jiraHistoryAuthor{
		AccountID:   scrubJiraHistoryEmails(u.AccountID),
		AccountType: u.AccountType,
		Name:        scrubJiraHistoryEmails(u.Name),
		Key:         scrubJiraHistoryEmails(u.Key),
		DisplayName: scrubJiraHistoryEmails(u.DisplayName),
		Active:      u.Active,
	}
}

func sanitizeJiraChangeItems(items []jira.ChangeItem) []jira.ChangeItem {
	if len(items) == 0 {
		return []jira.ChangeItem{}
	}
	out := make([]jira.ChangeItem, len(items))
	for i, it := range items {
		out[i] = jira.ChangeItem{
			Field:      it.Field,
			FieldID:    it.FieldID,
			FieldType:  it.FieldType,
			From:       scrubJiraHistoryEmails(it.From),
			FromString: scrubJiraHistoryEmails(it.FromString),
			To:         scrubJiraHistoryEmails(it.To),
			ToString:   scrubJiraHistoryEmails(it.ToString),
		}
	}
	return out
}

func safeHistoryFileKey(sourceKey string) string {
	var b strings.Builder
	for _, r := range sourceKey {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-_")
	if s == "" {
		return "project"
	}
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

func jiraHistoryPartName(sourceKey string, part int) string {
	return fmt.Sprintf("jira-history-%s-part-%03d.jsonl.gz", safeHistoryFileKey(sourceKey), part)
}

func gzipWorstAdded(rawLen int) int64 {
	return int64(rawLen) + int64(rawLen/1024) + 64
}

type boundedDiskWriter struct {
	w     io.Writer
	n     int64
	check func(size int64) error
}

func (c *boundedDiskWriter) Write(p []byte) (int, error) {
	if c.check != nil {
		if err := c.check(c.n + int64(len(p))); err != nil {
			return 0, err
		}
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

type jiraHistoryPartWriter struct {
	s            *Service
	sourceKey    string
	maxPartBytes int64
	partLimit    int64
	nextPart     int
	check        func(size int64) error

	held      *files.Held
	cw        *boundedDiskWriter
	gz        *gzip.Writer
	partLines int
	pending   int64

	saved        []savedHistoryPart
	totalChanges int64
	skippedLines int64
}

type savedHistoryPart struct {
	partNum int
	file    File
	lines   int
}

func newJiraHistoryPartWriter(s *Service, sourceKey string, startPart int, maxPartBytes int64, check func(size int64) error) *jiraHistoryPartWriter {
	if maxPartBytes <= 0 {
		maxPartBytes = 25 << 20
	}
	limit := maxPartBytes - 1
	if limit < 64 {
		limit = maxPartBytes
	}
	return &jiraHistoryPartWriter{
		s:            s,
		sourceKey:    sourceKey,
		maxPartBytes: maxPartBytes,
		partLimit:    limit,
		nextPart:     startPart,
		check:        check,
	}
}

func (w *jiraHistoryPartWriter) open() error {
	if w.held != nil {
		return nil
	}
	if w.check != nil {
		if err := w.check(0); err != nil {
			return err
		}
	}
	held, err := w.s.Files.HoldWrite(func(io.Writer) error { return nil })
	if err != nil {
		return err
	}
	w.held = held
	w.cw = &boundedDiskWriter{w: held.File, check: w.check}
	w.gz = gzip.NewWriter(w.cw)
	w.partLines = 0
	w.pending = 0
	return nil
}

func (w *jiraHistoryPartWriter) abort() {
	if w.gz != nil {
		_ = w.gz.Close()
		w.gz = nil
	}
	if w.held != nil {
		_ = w.held.Close()
		w.held = nil
	}
	w.cw = nil
	w.partLines = 0
	w.pending = 0
}

func (w *jiraHistoryPartWriter) flushPart(ctx context.Context) error {
	if w.held == nil {
		return nil
	}
	if w.partLines == 0 {
		w.abort()
		return nil
	}
	lines := w.partLines
	gzErr := w.gz.Close()
	w.gz = nil
	held := w.held
	w.held = nil
	cw := w.cw
	w.cw = nil
	w.partLines = 0
	w.pending = 0
	defer held.Close()

	if gzErr != nil {
		return gzErr
	}
	if cw.n > w.maxPartBytes {
		return files.ErrTooLarge
	}
	if _, err := held.Seek(0, io.SeekStart); err != nil {
		return err
	}
	w.nextPart++
	partNum := w.nextPart
	name := jiraHistoryPartName(w.sourceKey, partNum)
	f, err := w.s.saveFileChecked(ctx, name, held, w.check)
	if err != nil {
		return err
	}
	w.saved = append(w.saved, savedHistoryPart{partNum: partNum, file: f, lines: lines})
	return nil
}

func (w *jiraHistoryPartWriter) writeLine(ctx context.Context, line jiraHistoryLine) (bool, error) {
	raw, err := json.Marshal(line)
	if err != nil {
		return false, err
	}
	raw = append(raw, '\n')
	if err := w.open(); err != nil {
		return false, err
	}
	worst := gzipWorstAdded(len(raw))
	if w.cw.n+w.pending+worst+jiraHistoryPartReserve > w.partLimit {
		if err := w.gz.Flush(); err != nil {
			return false, err
		}
		w.pending = 0
		if w.cw.n+worst+jiraHistoryPartReserve > w.partLimit && w.partLines > 0 {
			if err := w.flushPart(ctx); err != nil {
				return false, err
			}
			if err := w.open(); err != nil {
				return false, err
			}
		}
	}
	if w.partLines == 0 && worst+jiraHistoryPartReserve > w.partLimit {
		// Check whether this single line actually fits once compressed alone.
		var probe bytes.Buffer
		pgz := gzip.NewWriter(&probe)
		_, _ = pgz.Write(raw)
		if err := pgz.Close(); err != nil || int64(probe.Len()) > w.maxPartBytes {
			w.skippedLines++
			return false, nil
		}
		if _, err := w.gz.Write(raw); err != nil {
			return false, err
		}
		w.partLines = 1
		w.totalChanges++
		if err := w.flushPart(ctx); err != nil {
			return false, err
		}
		return true, nil
	}
	if _, err := w.gz.Write(raw); err != nil {
		return false, err
	}
	w.partLines++
	w.pending += int64(len(raw))
	w.totalChanges++
	return true, nil
}

func (j *jiraImportSource) runImportHistoryPhase(
	ctx context.Context,
	client *jira.Client,
	turn *ImportTurn,
	st *jiraRunState,
	stored jiraStoredMapping,
	stepHook func(string),
) ImportTurnResult {
	if !stored.Mapping.IncludeHistory {
		if err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
			st.Counts.HistorySkipped = true
			st.Phase = jiraRunPhaseReport
			st.HistoryCursor = ""
			ts.MarkProgress()
			return ts.SetPlace(st)
		}); err != nil {
			return jiraTurnError(err)
		}
		stepHook(jiraRunPhaseHistory)
		return ImportTurnResult{Outcome: ImportOutcomeContinue}
	}

	projectID := deref(turn.Import.ProjectID)
	batchSize := turn.Service.jiraImportBatchSize()
	if j.kind == jira.KindCloud {
		if turn.Service.importBatchSize == 0 {
			batchSize = jira.MaxBulkIssues
		} else {
			batchSize = min(batchSize, jira.MaxBulkIssues)
		}
	}

	type issueRef struct {
		recID       string
		extID       string
		reqRef      string
		jiraKey     string
		kuraKey     string
		hiddenFiles bool
	}
	var filter *jiraHistoryFilter

	for ctx.Err() == nil && st.Phase == jiraRunPhaseHistory {
		size := batchSize
		if st.HistoryBatch > 0 {
			size = min(st.HistoryBatch, batchSize)
		}
		var rows []importRecordRow
		if err := turn.Service.DB.ReadTx(ctx, func(q *store.Q) error {
			return q.Select(ctx, &rows, `SELECT `+importRecordColumns+` FROM import_records
				WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND state = ? AND local_id IS NOT NULL AND id > ?
				ORDER BY id LIMIT ?`,
				projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordIssue, ImportRecordDone, st.HistoryCursor, size)
		}); err != nil {
			return jiraTurnError(err)
		}

		if len(rows) == 0 {
			if err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
				st.Phase = jiraRunPhaseReport
				st.HistoryCursor = ""
				ts.MarkProgress()
				return ts.SetPlace(st)
			}); err != nil {
				return jiraTurnError(err)
			}
			stepHook(jiraRunPhaseHistory)
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}

		var batch []issueRef
		lastCursor := st.HistoryCursor
		for _, r := range rows {
			lastCursor = r.ID
			var d jiraIssueRecordData
			_ = json.Unmarshal([]byte(r.DataRaw), &d)
			if d.RunID != turn.Import.ID || deref(r.LocalID) == "" {
				continue
			}
			reqRef := r.ExternalID
			if strings.HasPrefix(reqRef, "key:") {
				reqRef = d.Key
			}
			batch = append(batch, issueRef{
				recID:       r.ID,
				extID:       r.ExternalID,
				reqRef:      reqRef,
				jiraKey:     d.Key,
				kuraKey:     d.KuraKey,
				hiddenFiles: len(d.HiddenFileIDs) > 0,
			})
		}

		if len(batch) == 0 {
			if err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
				st.HistoryCursor = lastCursor
				ts.MarkProgress()
				return ts.SetPlace(st)
			}); err != nil {
				return jiraTurnError(err)
			}
			continue
		}

		if filter == nil {
			if err := turn.Service.DB.ReadTx(ctx, func(q *store.Q) error {
				var err error
				filter, err = loadJiraHistoryFilter(ctx, q, projectID, turn.Import.Source, turn.Import.SourceSite)
				return err
			}); err != nil {
				return jiraTurnError(err)
			}
		}

		check, err := turn.Service.checkDiskSpace()
		if err != nil {
			if isImportDiskFull(err) {
				j.noteImportDiskFull(ctx, turn, turn.Import.SourceKey, "", 0)
				return ImportTurnResult{Outcome: ImportOutcomeStop, StopReason: ImportStopNoSpace, Err: err}
			}
			return jiraTurnError(err)
		}

		startPart := st.HistoryPart
		if startPart == 0 {
			if err := turn.Service.DB.ReadTx(ctx, func(q *store.Q) error {
				var existing int
				if err := q.Get(ctx, &existing, `SELECT COUNT(*) FROM import_records WHERE project_id = ? AND source = ? AND site = ? AND kind = ? AND state = ?`,
					projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordHistory, ImportRecordDone); err != nil {
					return err
				}
				startPart = existing
				return nil
			}); err != nil {
				return jiraTurnError(err)
			}
		}

		hw := newJiraHistoryPartWriter(turn.Service, turn.Import.SourceKey, startPart, turn.Service.Cfg.MaxUploadBytes, check)
		var truncatedKeys, missingKeys []string
		var itemsLeftOut, entriesLeftOut int64
		var writeErr error
		shrink := false

		// The names of restricted files are not stored, so ask for them again
		// where an issue has some: an old text in the history may name one.
		hiddenNames := map[string][]string{}
		for _, it := range batch {
			if !it.hiddenFiles || ctx.Err() != nil {
				continue
			}
			iss, err := client.Issue(ctx, it.reqRef, []string{"attachment"}, nil)
			if err != nil {
				if jira.KindOf(err) == jira.ErrNotFound {
					continue
				}
				writeErr = err
				break
			}
			var atts []jira.Attachment
			decodeField(iss.Fields, "attachment", &atts)
			for _, a := range atts {
				if !filter.files[strings.TrimSpace(string(a.ID))] {
					hiddenNames[it.extID] = append(hiddenNames[it.extID], a.Filename)
				}
			}
		}

		writeChanges := func(meta issueRef, changes []jira.Changelog) error {
			names := append(filter.unseenFileNames(changes), hiddenNames[meta.extID]...)
			for _, ch := range changes {
				items, leftOut := filter.items(ch.Items, names)
				itemsLeftOut += int64(leftOut)
				if len(items) == 0 && leftOut > 0 {
					entriesLeftOut++
					continue
				}
				if _, err := hw.writeLine(ctx, jiraHistoryLine{
					IssueID:     meta.extID,
					IssueKey:    meta.jiraKey,
					KuraKey:     meta.kuraKey,
					ChangelogID: ch.ID,
					Created:     ch.Created,
					Author:      sanitizeJiraHistoryAuthor(ch.Author),
					Items:       sanitizeJiraChangeItems(items),
				}); err != nil {
					return err
				}
			}
			return nil
		}

		if j.kind == jira.KindCloud {
			allowedByID := make(map[string]issueRef, len(batch))
			allowedByKey := make(map[string]issueRef, len(batch))
			reqIDs := make([]string, 0, len(batch))
			for _, it := range batch {
				reqIDs = append(reqIDs, it.reqRef)
				allowedByID[it.extID] = it
				allowedByID[it.reqRef] = it
				allowedByKey[strings.ToUpper(it.jiraKey)] = it
			}
			seenTok := map[string]bool{}
			tok := ""
			for ctx.Err() == nil && writeErr == nil {
				page, err := client.BulkChangelogs(ctx, reqIDs, jira.MaxBulkIssues, tok)
				if err != nil {
					switch {
					case jira.KindOf(err) != jira.ErrNotFound:
						writeErr = err
					case len(batch) > 1:
						// One issue that is gone fails the request for all of them.
						shrink = true
					default:
						missingKeys = append(missingKeys, batch[0].jiraKey)
					}
					break
				}
				for _, icl := range page.IssueChangeLogs {
					meta, ok := allowedByID[icl.IssueID]
					if !ok {
						meta, ok = allowedByKey[strings.ToUpper(icl.IssueID)]
					}
					if !ok {
						// Never store history for any issue not in the imported (non-restricted) set.
						continue
					}
					if err := writeChanges(meta, icl.ChangeHistories); err != nil {
						writeErr = err
						break
					}
				}
				if writeErr != nil || page.NextPageToken == "" || seenTok[page.NextPageToken] {
					break
				}
				seenTok[page.NextPageToken] = true
				tok = page.NextPageToken
			}
		} else {
			for _, meta := range batch {
				if ctx.Err() != nil || writeErr != nil {
					break
				}
				page, err := client.IssueChangelog(ctx, meta.jiraKey, 0, 100)
				if err != nil {
					if jira.KindOf(err) == jira.ErrNotFound {
						missingKeys = append(missingKeys, meta.jiraKey)
						continue
					}
					writeErr = err
					break
				}
				if page.Total > len(page.Histories) {
					truncatedKeys = append(truncatedKeys, meta.jiraKey)
				}
				writeErr = writeChanges(meta, page.Histories)
			}
		}

		if shrink && writeErr == nil {
			// Read a smaller batch from the same place; nothing of this one is kept.
			hw.abort()
			if err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
				st.HistoryBatch = max(1, len(rows)/2)
				return ts.SetPlace(st)
			}); err != nil {
				return jiraTurnError(err)
			}
			continue
		}

		if writeErr == nil && ctx.Err() == nil {
			writeErr = hw.flushPart(ctx)
		}
		hw.abort()

		if writeErr != nil {
			if ctx.Err() != nil && (errors.Is(writeErr, context.Canceled) || errors.Is(writeErr, context.DeadlineExceeded)) {
				return ImportTurnResult{Outcome: ImportOutcomeContinue}
			}
			if isImportDiskFull(writeErr) {
				j.noteImportDiskFull(ctx, turn, turn.Import.SourceKey, "", 0)
				return ImportTurnResult{Outcome: ImportOutcomeStop, StopReason: ImportStopNoSpace, Err: writeErr}
			}
			return jiraTurnError(writeErr)
		}
		if ctx.Err() != nil {
			return ImportTurnResult{Outcome: ImportOutcomeContinue}
		}

		if err := turn.Tx(ctx, func(q *store.Q, ts *ImportTurnState) error {
			if err := lockProject(ctx, q, projectID); err != nil {
				return err
			}
			nowMs := turn.Clock().UnixMilli()
			if len(hw.saved) > 0 {
				var proj Project
				if err := q.Get(ctx, &proj, `SELECT * FROM projects WHERE id = ?`, projectID); err != nil {
					return err
				}
				sp, pageID, err := ensureMovedFromJiraPage(ctx, q, ts, turn, proj, st, nowMs)
				if err != nil {
					return err
				}
				_ = sp
				for _, part := range hw.saved {
					f := part.file
					f.WorkspaceID = &proj.WorkspaceID
					f.IssueID = nil
					f.PageID = &pageID
					f.UploadedBy = optional(turn.Actor.UserID)
					f.CreatedAt = nowMs
					if err := insertFile(ctx, q, f); err != nil {
						return err
					}
					partExtID := turn.Import.ID + ":part:" + strconv.Itoa(part.partNum)
					if _, err := ts.PutRecord(ctx, ImportRecordInput{
						ProjectID:  projectID,
						Kind:       jiraRecordHistory,
						ExternalID: partExtID,
						LocalID:    f.ID,
						State:      ImportRecordDone,
						Data:       map[string]any{"part": part.partNum, "lines": part.lines, "name": f.Name, "size_bytes": f.Size},
					}); err != nil {
						return err
					}
				}
				st.HistoryPart = hw.nextPart
				st.Counts.HistoryParts += int64(len(hw.saved))
			}
			st.Counts.HistoryItemsLeftOut += itemsLeftOut
			st.Counts.HistoryEntriesLeftOut += entriesLeftOut
			st.Counts.HistoryIssuesMissing += int64(len(missingKeys))
			for _, k := range missingKeys {
				if _, err := ts.AddNote(ctx, "history_missing", k, "Jira no longer returns the change history of this issue", nil); err != nil {
					return err
				}
			}
			// Grow back after a batch that had to shrink.
			if st.HistoryBatch > 0 {
				st.HistoryBatch *= 2
				if st.HistoryBatch >= batchSize {
					st.HistoryBatch = 0
				}
			}
			st.Counts.HistoryChanges += hw.totalChanges
			st.Counts.HistoryLinesSkipped += hw.skippedLines
			if hw.skippedLines > 0 {
				if _, err := ts.AddNote(ctx, "history_line_too_large", turn.Import.SourceKey,
					strconv.FormatInt(hw.skippedLines, 10)+" history line(s) exceeded the upload limit and were left out", nil); err != nil {
					return err
				}
			}
			for _, tk := range truncatedKeys {
				if _, err := ts.AddNote(ctx, "history_truncated", tk, "Jira returned only part of this issue's change history", nil); err != nil {
					return err
				}
			}
			st.HistoryCursor = lastCursor
			ts.MarkProgress()
			return ts.SetPlace(st)
		}); err != nil {
			return jiraTurnError(err)
		}
		stepHook(jiraRunPhaseHistory)
	}
	return ImportTurnResult{Outcome: ImportOutcomeContinue}
}

func ensureProjectSpace(ctx context.Context, q *store.Q, proj Project, nowMs int64) (Space, error) {
	var sp Space
	err := q.Get(ctx, &sp, `SELECT * FROM spaces WHERE project_id = ? ORDER BY created_at, id LIMIT 1`, proj.ID)
	if err == nil {
		return sp, nil
	}
	if !store.NotFound(err) {
		return Space{}, err
	}
	sp = Space{
		ID:          store.NewID(),
		WorkspaceID: proj.WorkspaceID,
		ProjectID:   &proj.ID,
		Name:        proj.Name,
		CreatedAt:   nowMs,
		UpdatedAt:   nowMs,
	}
	if err := q.Insert(ctx, "spaces", "id, workspace_id, project_id, name, created_at, updated_at",
		sp.ID, sp.WorkspaceID, sp.ProjectID, sp.Name, nowMs, nowMs); err != nil {
		return Space{}, err
	}
	return sp, nil
}

func ensureMovedFromJiraPage(ctx context.Context, q *store.Q, ts *ImportTurnState, turn *ImportTurn, proj Project, st *jiraRunState, nowMs int64) (Space, string, error) {
	sp, err := ensureProjectSpace(ctx, q, proj, nowMs)
	if err != nil {
		return Space{}, "", err
	}
	checkPage := func(pid string) (bool, error) {
		if pid == "" {
			return false, nil
		}
		var deletedAt *int64
		err := q.Get(ctx, &deletedAt, `SELECT deleted_at FROM pages WHERE id = ? AND space_id = ?`, pid, sp.ID)
		if store.NotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return deletedAt == nil, nil
	}
	if ok, err := checkPage(st.HistoryPageID); err != nil {
		return Space{}, "", err
	} else if ok {
		return sp, st.HistoryPageID, nil
	}
	rec, found, err := ts.LookupRecord(ctx, proj.ID, jiraRecordPage, jiraPageExtID)
	if err != nil {
		return Space{}, "", err
	}
	if found && deref(rec.LocalID) != "" {
		if ok, err := checkPage(*rec.LocalID); err != nil {
			return Space{}, "", err
		} else if ok {
			st.HistoryPageID = *rec.LocalID
			return sp, *rec.LocalID, nil
		}
	}
	rank, err := nextRank(ctx, q, "pages", "space_id = ? AND parent_id IS NULL", sp.ID)
	if err != nil {
		return Space{}, "", err
	}
	p := Page{
		PageNode: PageNode{
			ID:       store.NewID(),
			SpaceID:  sp.ID,
			Title:    jiraMovedFromJiraTitle,
			State:    "published",
			Kind:     pageKindMarkdown,
			Rank:     rank,
			Revision: 1,
		},
		Body:      "# " + jiraMovedFromJiraTitle + "\n",
		CreatedBy: optional(turn.Actor.UserID),
		UpdatedBy: optional(turn.Actor.UserID),
		CreatedAt: nowMs,
	}
	p.UpdatedAt = nowMs
	if err := q.Insert(ctx, "pages", "id, space_id, parent_id, title, icon, body, state, template_id, standard_missing, created_by, updated_by, rank, revision, created_at, updated_at",
		p.ID, p.SpaceID, nil, p.Title, "", p.Body, p.State, nil, p.StandardMissing, p.CreatedBy, p.UpdatedBy, p.Rank, p.Revision, nowMs, nowMs); err != nil {
		return Space{}, "", err
	}
	if err := insertRevision(ctx, q, turn.Actor, p, "Imported from Jira", nowMs); err != nil {
		return Space{}, "", err
	}
	if err := indexPage(ctx, q, sp, p); err != nil {
		return Space{}, "", err
	}
	// Quiet event only: no notifications, webhooks, automations, or agents.
	if _, err := insertEvent(ctx, q, turn.Actor, pageEvent(sp, p.ID, "page.created")); err != nil {
		return Space{}, "", err
	}
	if found {
		if err := updateImportRecordLocal(ctx, q, proj.ID, turn.Import.Source, turn.Import.SourceSite, jiraRecordPage, jiraPageExtID, p.ID, nowMs); err != nil {
			return Space{}, "", err
		}
	} else if _, err := ts.PutRecord(ctx, ImportRecordInput{ProjectID: proj.ID, Kind: jiraRecordPage, ExternalID: jiraPageExtID, LocalID: p.ID}); err != nil {
		return Space{}, "", err
	}
	st.HistoryPageID = p.ID
	return sp, p.ID, nil
}

func updateMovedFromJiraPage(ctx context.Context, q *store.Q, ts *ImportTurnState, turn *ImportTurn, st *jiraRunState, rep JiraImportReport, includeHistory bool, nowMs int64) (string, error) {
	projectID := deref(turn.Import.ProjectID)
	if projectID == "" {
		return "", nil
	}
	var proj Project
	if err := q.Get(ctx, &proj, `SELECT * FROM projects WHERE id = ?`, projectID); err != nil {
		return "", err
	}
	sp, pageID, err := ensureMovedFromJiraPage(ctx, q, ts, turn, proj, st, nowMs)
	if err != nil {
		return "", err
	}
	var partRows []struct {
		ID       string `db:"id"`
		Name     string `db:"name"`
		MimeType string `db:"mime_type"`
		Size     int64  `db:"size"`
		DataRaw  string `db:"data"`
	}
	if err := q.Select(ctx, &partRows, `SELECT f.id, f.name, f.mime_type, f.size, r.data
		FROM import_records r
		JOIN files f ON f.id = r.local_id
		WHERE r.project_id = ? AND r.source = ? AND r.site = ? AND r.kind = ? AND r.state = ? AND f.page_id = ?`,
		projectID, turn.Import.Source, turn.Import.SourceSite, jiraRecordHistory, ImportRecordDone, pageID); err != nil {
		return "", err
	}
	type partView struct {
		partNum int
		lines   int
		file    File
	}
	parts := make([]partView, 0, len(partRows))
	for _, pr := range partRows {
		var meta struct {
			Part  int `json:"part"`
			Lines int `json:"lines"`
		}
		_ = json.Unmarshal([]byte(pr.DataRaw), &meta)
		parts = append(parts, partView{
			partNum: meta.Part,
			lines:   meta.Lines,
			file:    File{ID: pr.ID, Name: pr.Name, MimeType: pr.MimeType, Size: pr.Size, URL: filesPath + pr.ID},
		})
	}
	slices.SortFunc(parts, func(a, b partView) int {
		if c := cmp.Compare(a.partNum, b.partNum); c != 0 {
			return c
		}
		return cmp.Compare(a.file.Name, b.file.Name)
	})

	// Wiki page holds counts only: never restricted issue keys or email addresses.
	var b strings.Builder
	b.WriteString("# " + jiraMovedFromJiraTitle + "\n\n")
	if rep.SecondRun {
		fmt.Fprintf(&b, "Imported updates from Jira project `%s` into `%s`.\n\n", rep.SourceKey, rep.TargetKey)
	} else {
		fmt.Fprintf(&b, "Imported from Jira project `%s` into `%s`.\n\n", rep.SourceKey, rep.TargetKey)
	}
	b.WriteString("## Counts\n\n")
	b.WriteString("| Kind | Jira | Imported | Existing | Skipped |\n")
	b.WriteString("| --- | ---: | ---: | ---: | ---: |\n")
	for _, row := range rep.Rows {
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d |\n", row.Kind, row.JiraCount, row.ImportedCount, row.ExistingCount, row.SkippedCount)
	}

	var countNotes []string
	addCountNote := func(label string, n int64) {
		if n > 0 {
			countNotes = append(countNotes, fmt.Sprintf("- %s: %d", label, n))
		}
	}
	c := st.Counts
	addCountNote("Restricted issues left out", c.RestrictedIssues)
	addCountNote("Restricted comments left out", c.RestrictedComments)
	addCountNote("Restricted work logs left out", c.RestrictedWorklogs)
	addCountNote("Restricted-only files left out", c.RestrictedFiles)
	addCountNote("Files left out due to unmatched restricted references", c.UnmatchedResFiles)
	addCountNote("Files over the upload limit", c.FilesTooLarge)
	addCountNote("Files no longer available in Jira", c.FilesMissing)
	addCountNote("Files refused", c.FilesRefused)
	addCountNote("Files failed after retries", c.FilesFailed)
	addCountNote("Watchers counted only", c.Watchers)
	addCountNote("Votes counted only", c.Votes)
	addCountNote("History items left out", c.HistoryItemsLeftOut)
	addCountNote("Issues whose change history Jira no longer returns", c.HistoryIssuesMissing)
	if len(countNotes) > 0 {
		b.WriteString("\n## Left out and notes\n\n")
		b.WriteString("Keys of left-out issues appear only in the import report.\n\n")
		b.WriteString(strings.Join(countNotes, "\n"))
		b.WriteByte('\n')
	}

	b.WriteString("\n## History\n\n")
	switch {
	case len(parts) > 0:
		totalLines := int64(0)
		for _, part := range parts {
			totalLines += int64(part.lines)
		}
		fmt.Fprintf(&b, "%d change(s) saved in %d compressed JSON Lines part(s) (without email addresses and without left-out issues):\n\n", totalLines, len(parts))
		for _, part := range parts {
			fmt.Fprintf(&b, "- %s (%d bytes, %d change(s))\n", part.file.Markdown(), part.file.Size, part.lines)
		}
		if c.HistoryLinesSkipped > 0 {
			fmt.Fprintf(&b, "\n%d oversized history line(s) exceeded the upload limit and were left out.\n", c.HistoryLinesSkipped)
		}
	case !includeHistory:
		b.WriteString("Change history was switched off for this import.\n")
	default:
		b.WriteString("No change history entries were found for the imported issues.\n")
	}

	body := b.String()
	if len(body) > jira.MaxTextBytes {
		body = truncateUTF8String(body, jira.MaxTextBytes)
	}

	var row struct {
		ID       string `db:"id"`
		Title    string `db:"title"`
		Body     string `db:"body"`
		Revision int64  `db:"revision"`
	}
	if err := q.Get(ctx, &row, `SELECT id, title, body, revision FROM pages WHERE id = ?`, pageID); err != nil {
		return "", err
	}
	if row.Body != body {
		cur := Page{
			PageNode: PageNode{
				ID:       row.ID,
				SpaceID:  sp.ID,
				Title:    row.Title,
				Kind:     pageKindMarkdown,
				Revision: row.Revision + 1,
			},
			Body:      body,
			UpdatedBy: optional(turn.Actor.UserID),
		}
		cur.UpdatedAt = nowMs
		if err := q.Exec(ctx, `UPDATE pages SET body = ?, revision = ?, updated_by = ?, updated_at = ? WHERE id = ?`,
			cur.Body, cur.Revision, cur.UpdatedBy, cur.UpdatedAt, cur.ID); err != nil {
			return "", err
		}
		if err := insertRevision(ctx, q, turn.Actor, cur, "Updated Jira import summary", nowMs); err != nil {
			return "", err
		}
		if err := indexPage(ctx, q, sp, cur); err != nil {
			return "", err
		}
		if _, err := insertEvent(ctx, q, turn.Actor, pageEvent(sp, cur.ID, "page.updated")); err != nil {
			return "", err
		}
	}
	return pageID, nil
}
