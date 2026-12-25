package service

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportProjectStreamsAcrossBatches(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		const total = exportBatchSize + 15
		var firstID string
		for i := range total {
			title := fmt.Sprintf("Issue %03d", i+1)
			is := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{
				Title: &title,
			}))(t)
			if i == 0 {
				firstID = is.ID
			}
		}
		must(e.AddComment(ctx, e.owner, firstID, "", "issue comment", ""))(t)
		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Note", Body: ptr("body")}))(t)
		must(e.AddComment(ctx, e.owner, "", page.ID, "page comment", ""))(t)

		filesDir := filepath.Join(e.Cfg.DataDir, "files")
		var rawJSON bytes.Buffer
		e.ok(must(e.ExportProject(ctx, e.owner, e.p.ID, "json"))(t).Write(&rawJSON))
		var got dump
		if err := json.Unmarshal(rawJSON.Bytes(), &got); err != nil {
			t.Fatalf("invalid json export: %v", err)
		}
		if len(got.Issues) != total {
			t.Fatalf("exported %d issues, want %d", len(got.Issues), total)
		}
		if len(got.Comments) != 2 {
			t.Fatalf("exported %d comments, want 2", len(got.Comments))
		}
		for i, is := range got.Issues {
			if i > 0 && is.Number <= got.Issues[i-1].Number {
				t.Fatalf("issues out of order at %d: %d after %d", i, is.Number, got.Issues[i-1].Number)
			}
		}
		if got.Issues[0].ID != firstID {
			t.Fatalf("first issue = %s, want %s", got.Issues[0].ID, firstID)
		}
		if len(got.People) == 0 {
			t.Fatal("expected people list to contain reporter")
		}
		assertNoTempFiles(t, filesDir)

		var rawCSV bytes.Buffer
		e.ok(must(e.ExportProject(ctx, e.owner, e.p.ID, "csv"))(t).Write(&rawCSV))
		rows, err := csv.NewReader(&rawCSV).ReadAll()
		if err != nil {
			t.Fatalf("invalid csv export: %v", err)
		}
		if len(rows) != total+1 {
			t.Fatalf("csv rows = %d, want %d (header + issues)", len(rows), total+1)
		}
		if got := e.DB.Stats().InUse; got != 0 {
			t.Fatalf("DB InUse=%d after exports, want 0", got)
		}
		assertNoTempFiles(t, filesDir)

		// A cancelled context aborts the export and removes its temporary file.
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := e.ExportProjectFile(cctx, e.owner, e.p.ID, "json", true); err == nil {
			t.Fatal("expected error for cancelled export")
		}
		if got := e.DB.Stats().InUse; got != 0 {
			t.Fatalf("DB InUse=%d after cancelled export, want 0", got)
		}
		assertNoTempFiles(t, filesDir)
	})
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "tmp-") {
			t.Fatalf("leftover temp file in %s: %s", dir, e.Name())
		}
	}
}
