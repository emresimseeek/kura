package api

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
)

func TestSearchTotalHeaderAndAccess(t *testing.T) {
	each(t, func(w *world) {
		ctx := w.t.Context()
		p := must(w.s.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("PublicProj"), Key: ptr("PUB")}))(w.t)
		secret := must(w.s.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("SecretProj"), Key: ptr("SEC")}))(w.t)
		must(w.s.UpdateProject(ctx, w.owner, secret.ID, service.ProjectInput{Visibility: ptr("private")}))(w.t)

		var taskType, todo string
		for _, ty := range p.Types {
			if ty.Level == "standard" {
				taskType = ty.ID
				break
			}
		}
		for _, st := range p.Statuses {
			if st.Category == "todo" {
				todo = st.ID
				break
			}
		}
		var secType, secTodo string
		for _, ty := range secret.Types {
			if ty.Level == "standard" {
				secType = ty.ID
				break
			}
		}
		for _, st := range secret.Statuses {
			if st.Category == "todo" {
				secTodo = st.ID
				break
			}
		}

		// Two readable issues + one comment on the first -> X-Total-Count is 2, body is a plain array.
		is1 := must(w.s.CreateIssue(ctx, w.owner, p.ID, service.IssueInput{Title: ptr("Headerprobe one")}))(w.t)
		must(w.s.CreateIssue(ctx, w.owner, p.ID, service.IssueInput{Title: ptr("Headerprobe two")}))(w.t)
		must(w.s.AddComment(ctx, w.owner, is1.ID, "", "Headerprobe comment", ""))(w.t)
		must(w.s.CreateIssue(ctx, w.owner, secret.ID, service.IssueInput{Title: ptr("Headerprobe secret")}))(w.t)

		// Batch insert 1005 secret issues with "bigheader" and 2 readable ones.
		const batch = 400
		if err := w.s.DB.Tx(ctx, func(q *store.Q) error {
			for from := 0; from < 1005; from += batch {
				to := min(from+batch, 1005)
				var ib, sb strings.Builder
				ib.WriteString(`INSERT INTO issues (id, project_id, number, type_id, status_id, title, description, priority, rank, revision, created_at, updated_at) VALUES `)
				sb.WriteString(`INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body, sort_at) VALUES `)
				iArgs := make([]any, 0, (to-from)*12)
				sArgs := make([]any, 0, (to-from)*9)
				for i := from; i < to; i++ {
					if i > from {
						ib.WriteByte(',')
						sb.WriteByte(',')
					}
					id := fmt.Sprintf("bh-%04d", i)
					ib.WriteString(`(?,?,?,?,?,?,?,?,?,?,?,?)`)
					iArgs = append(iArgs, id, secret.ID, 100+i, secType, secTodo, "Bigheader", "", "none", fmt.Sprintf("z%04d", i), 1, 100+i, 100+i)
					sb.WriteString(`(?,?,?,?,?,?,?,?,?)`)
					sArgs = append(sArgs, "issue", id, w.ws, secret.ID, id, nil, "bigheader", "", 100+i)
				}
				if err := q.Exec(ctx, ib.String(), iArgs...); err != nil {
					return err
				}
				if err := q.Exec(ctx, sb.String(), sArgs...); err != nil {
					return err
				}
			}
			for i := range 2 {
				id := fmt.Sprintf("bhpub-%d", i)
				if err := q.Insert(ctx, "issues", "id, project_id, number, type_id, status_id, title, description, priority, rank, revision, created_at, updated_at",
					id, p.ID, 100+i, taskType, todo, "Bigheader public", "", "none", fmt.Sprintf("a%d", i), 1, 50+i, 50+i); err != nil {
					return err
				}
				if err := q.Insert(ctx, "search_documents", "kind, id, workspace_id, project_id, issue_id, page_id, title, body, sort_at",
					"issue", id, w.ws, p.ID, id, nil, "bigheader public", "", 50+i); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			w.t.Fatal(err)
		}

		_, limTok, limErr := w.s.CreateAPIKey(ctx, w.owner, service.APIKeyInput{Name: "Limited", Scopes: []string{"read"}, ProjectIDs: []string{p.ID}})
		must(limTok, limErr)(w.t)
		limitedKey := map[string]string{"Authorization": "Bearer " + limTok}
		_, ownTok, ownErr := w.s.CreateAPIKey(ctx, w.owner, service.APIKeyInput{Name: "OwnerRead", Scopes: []string{"read"}})
		must(ownTok, ownErr)(w.t)
		ownerKey := map[string]string{"Authorization": "Bearer " + ownTok}

		getSearch := func(headers map[string]string, query string) (int, string, []service.SearchHit) {
			req := httptest.NewRequest("GET", prefix+"/workspaces/"+w.ws+"/search?q="+query, nil)
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			w.ServeHTTP(rec, req)
			var hits []service.SearchHit
			if rec.Code == 200 {
				must(0, json.Unmarshal(rec.Body.Bytes(), &hits))(w.t)
			}
			return rec.Code, rec.Header().Get("X-Total-Count"), hits
		}

		code, total, hits := getSearch(limitedKey, "headerprobe")
		if code != 200 || total != "2" || len(hits) != 2 {
			t.Fatalf("limited headerprobe: code=%d total=%q len=%d", code, total, len(hits))
		}
		code, total, hits = getSearch(ownerKey, "headerprobe")
		if code != 200 || total != "3" || len(hits) != 3 {
			t.Fatalf("owner headerprobe: code=%d total=%q len=%d", code, total, len(hits))
		}
		code, total, hits = getSearch(ownerKey, "bigheader")
		if code != 200 || total != "1000+" || len(hits) != 50 {
			t.Fatalf("owner bigheader: code=%d total=%q len=%d", code, total, len(hits))
		}
		code, total, hits = getSearch(limitedKey, "bigheader")
		if code != 200 || total != "2" || len(hits) != 2 {
			t.Fatalf("limited bigheader: code=%d total=%q len=%d", code, total, len(hits))
		}

		// REST search keeps id, issue_id/page_id, key, and project_id even when filtered to one project.
		pg := must(w.s.CreatePage(ctx, w.owner, p.SpaceID, service.NewPageInput{Title: "Restshape", Body: ptr("restshape body")}))(w.t)
		getRaw := func(query string) []map[string]any {
			req := httptest.NewRequest("GET", prefix+"/workspaces/"+w.ws+"/search?"+query, nil)
			req.Header.Set("Authorization", "Bearer "+ownTok)
			rec := httptest.NewRecorder()
			w.ServeHTTP(rec, req)
			if rec.Code != 200 {
				t.Fatalf("REST search %s returned %d: %s", query, rec.Code, rec.Body.String())
			}
			var rows []map[string]any
			must(0, json.Unmarshal(rec.Body.Bytes(), &rows))(w.t)
			return rows
		}
		issueRows := getRaw("q=headerprobe&project_id=" + p.ID + "&kind=issue")
		if len(issueRows) != 2 {
			t.Fatalf("REST issue search got %d rows, want 2", len(issueRows))
		}
		var taskRow map[string]any
		for _, r := range issueRows {
			if r["id"] == is1.ID {
				taskRow = r
			}
		}
		if taskRow == nil || taskRow["issue_id"] != is1.ID || taskRow["key"] != is1.Key || taskRow["project_id"] != p.ID {
			t.Fatalf("REST task hit changed: %v", taskRow)
		}
		commentRows := getRaw("q=headerprobe&project_id=" + p.ID + "&kind=comment")
		if len(commentRows) != 1 || commentRows[0]["id"] == nil || commentRows[0]["issue_id"] != is1.ID || commentRows[0]["key"] != is1.Key || commentRows[0]["project_id"] != p.ID {
			t.Fatalf("REST comment hit changed: %v", commentRows)
		}
		pageRows := getRaw("q=restshape&project_id=" + p.ID + "&kind=page")
		if len(pageRows) != 1 || pageRows[0]["id"] != pg.ID || pageRows[0]["page_id"] != pg.ID || pageRows[0]["project_id"] != p.ID {
			t.Fatalf("REST page hit changed: %v", pageRows)
		}
	})
}
