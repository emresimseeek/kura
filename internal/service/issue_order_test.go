package service

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

type orderFixture struct {
	Projects []struct {
		ID   string `json:"id"`
		Key  string `json:"key"`
		Rank string `json:"rank"`
	} `json:"projects"`
	Issues []struct {
		ID        string  `json:"id"`
		ProjectID string  `json:"project_id"`
		Rank      string  `json:"rank"`
		Number    int64   `json:"number"`
		Priority  string  `json:"priority"`
		DueDate   *string `json:"due_date"`
		CreatedAt int64   `json:"created_at"`
		UpdatedAt int64   `json:"updated_at"`
		Title     string  `json:"title"`
	} `json:"issues"`
	Cases []struct {
		Name     string   `json:"name"`
		Sort     string   `json:"sort"`
		Order    string   `json:"order"`
		Expected []string `json:"expected"`
	} `json:"cases"`
}

func TestIssueOrderFixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/issue-order.json")
	if err != nil {
		t.Fatal(err)
	}
	var fix orderFixture
	if err := json.Unmarshal(raw, &fix); err != nil {
		t.Fatal(err)
	}
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		// Create projects and keep fixture ID ordering (p1 < p2) for rank tie-breaks.
		created := make([]ProjectDetail, len(fix.Projects))
		for i, p := range fix.Projects {
			created[i] = e.project(p.Key, p.Key)
		}
		slices.SortFunc(created, func(a, b ProjectDetail) int {
			if a.ID < b.ID {
				return -1
			}
			if a.ID > b.ID {
				return 1
			}
			return 0
		})
		projectIDs := make(map[string]string, len(fix.Projects))
		for i, p := range fix.Projects {
			projectIDs[p.ID] = created[i].ID
			e.sql(`UPDATE projects SET rank = ? WHERE id = ?`, p.Rank, created[i].ID)
		}
		// Group created issue IDs per project and sort them so fixture ID order holds.
		byProject := make(map[string][]string, len(fix.Projects))
		for _, is := range fix.Issues {
			pid := projectIDs[is.ProjectID]
			title := is.Title
			made := must(e.CreateIssue(ctx, e.owner, pid, IssueInput{Title: &title}))(t)
			byProject[is.ProjectID] = append(byProject[is.ProjectID], made.ID)
		}
		for pid := range byProject {
			slices.Sort(byProject[pid])
		}
		used := make(map[string]int, len(fix.Projects))
		aliasByID := make(map[string]string, len(fix.Issues))
		for i, is := range fix.Issues {
			idx := used[is.ProjectID]
			used[is.ProjectID] = idx + 1
			realID := byProject[is.ProjectID][idx]
			aliasByID[realID] = is.ID
			e.sql(`UPDATE issues SET number = ? WHERE id = ?`, -(i + 1), realID)
		}
		used = make(map[string]int, len(fix.Projects))
		for _, is := range fix.Issues {
			idx := used[is.ProjectID]
			used[is.ProjectID] = idx + 1
			realID := byProject[is.ProjectID][idx]
			e.sql(`UPDATE issues SET rank = ?, number = ?, priority = ?, due_date = ?, created_at = ?, updated_at = ?, title = ? WHERE id = ?`,
				is.Rank, is.Number, is.Priority, is.DueDate, is.CreatedAt, is.UpdatedAt, is.Title, realID)
		}
		filterProjects := make([]string, 0, len(projectIDs))
		for _, id := range projectIDs {
			filterProjects = append(filterProjects, id)
		}
		for _, tc := range fix.Cases {
			list := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{
				ProjectID: filterProjects,
				Sort:      tc.Sort,
				Order:     tc.Order,
			}))(t)
			got := make([]string, len(list.Items))
			for i, item := range list.Items {
				got[i] = aliasByID[item.ID]
			}
			if !slices.Equal(got, tc.Expected) {
				t.Errorf("%s (sort=%q order=%q): got %v, want %v", tc.Name, tc.Sort, tc.Order, got, tc.Expected)
			}
		}
	})
}
