package service

import (
	"context"
	"io"
	"strings"
	"unicode"

	"github.com/emresimseeek/kura/internal/store"
)

const maxPublicReadsPerMinute = 120

// PublicReleaseProject identifies a project whose released versions' notes are
// readable without sign-in.
type PublicReleaseProject struct {
	ID          string `db:"id" json:"id"`
	WorkspaceID string `db:"workspace_id" json:"-"`
	Key         string `db:"key" json:"key"`
	Name        string `db:"name" json:"name"`
	Icon        string `db:"icon" json:"icon"`
}

// PublicRelease is one released version as seen by a visitor without sign-in.
// Issues in the release are never included, and Notes is filtered for visitors.
type PublicRelease struct {
	ID          string  `db:"id" json:"id"`
	Name        string  `db:"name" json:"name"`
	ReleaseDate *string `db:"release_date" json:"release_date"`
	ReleasedAt  *int64  `db:"released_at" json:"released_at"`
	Notes       string  `db:"notes" json:"notes"`
	MarkdownURL string  `db:"-" json:"markdown_url"`
}

// PublicReleaseList is returned by GET /public/projects/{id}/releases.
type PublicReleaseList struct {
	Project PublicReleaseProject `json:"project"`
	Items   []PublicRelease      `json:"items"`
}

// PublicReleaseDetail is returned by GET /public/projects/{id}/releases/{release}.
type PublicReleaseDetail struct {
	PublicRelease
	Project PublicReleaseProject `json:"project"`
}

func fillProjectPublicReleaseNotes(ctx context.Context, q *store.Q, at map[string]*Project, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	var rows []struct {
		ProjectID string `db:"project_id"`
		Enabled   bool   `db:"enabled"`
	}
	if err := q.SelectIn(ctx, &rows, `SELECT project_id, enabled FROM project_public_release_notes WHERE project_id IN (?)`, ids); err != nil {
		return err
	}
	for _, r := range rows {
		if p := at[r.ProjectID]; p != nil {
			p.PublicReleaseNotes = r.Enabled
		}
	}
	return nil
}

func setProjectPublicReleaseNotes(ctx context.Context, q *store.Q, projectID string, enabled bool, nowMs int64) error {
	return q.Exec(ctx, `INSERT INTO project_public_release_notes (project_id, enabled, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (project_id) DO UPDATE SET enabled = excluded.enabled, updated_at = excluded.updated_at`,
		projectID, enabled, nowMs)
}

func (s *Service) takePublicReadLimit(ip string) error {
	_, err := s.publicLimits.takeAt(s.clock(), limit{key: "public:" + addressKey(ip), max: maxPublicReadsPerMinute})
	return err
}

func publicReleaseNotesProject(ctx context.Context, q *store.Q, projectID string) (PublicReleaseProject, error) {
	var p PublicReleaseProject
	err := q.Get(ctx, &p, `SELECT p.id, p.workspace_id, p.key, p.name, p.icon
		FROM projects p
		JOIN project_public_release_notes pprn ON pprn.project_id = p.id
		WHERE p.id = ? AND p.archived_at IS NULL AND pprn.enabled = TRUE`, projectID)
	return p, orNotFound(err)
}

func publicReleaseMarkdownURL(projectID, releaseID string) string {
	return "/api/v1/public/projects/" + projectID + "/releases/" + releaseID + "/markdown"
}

func (s *Service) publicReleaseForVisitor(ctx context.Context, q *store.Q, p PublicReleaseProject, r *Release) (PublicRelease, error) {
	notes, err := s.filterTextForVisitor(ctx, q, r.Notes, visitorResolver{workspaceID: p.WorkspaceID})
	if err != nil {
		return PublicRelease{}, err
	}
	return PublicRelease{
		ID:          r.ID,
		Name:        r.Name,
		ReleaseDate: r.ReleaseDate,
		ReleasedAt:  r.ReleasedAt,
		Notes:       notes,
		MarkdownURL: publicReleaseMarkdownURL(p.ID, r.ID),
	}, nil
}

// PublicReleases lists the released versions of a project whose public release
// notes switch is on. Planned and archived versions are omitted.
func (s *Service) PublicReleases(ctx context.Context, ip, projectID string) (PublicReleaseList, error) {
	out := PublicReleaseList{Items: []PublicRelease{}}
	if err := s.takePublicReadLimit(ip); err != nil {
		return out, err
	}
	q := s.DB.Q()
	p, err := publicReleaseNotesProject(ctx, q, projectID)
	if err != nil {
		return out, err
	}
	var rows []Release
	if err := q.Select(ctx, &rows, `SELECT id, name, release_date, released_at, notes
		FROM releases
		WHERE project_id = ? AND state = 'released'
		ORDER BY CASE WHEN release_date IS NULL THEN 1 ELSE 0 END, release_date DESC, COALESCE(released_at, 0) DESC, rank, id`, projectID); err != nil {
		return out, err
	}
	out.Project = p
	out.Items = make([]PublicRelease, len(rows))
	for i := range rows {
		item, err := s.publicReleaseForVisitor(ctx, q, p, &rows[i])
		if err != nil {
			return out, err
		}
		out.Items[i] = item
	}
	return out, nil
}

func (s *Service) loadPublicRelease(ctx context.Context, ip, projectID, releaseID string) (PublicReleaseDetail, error) {
	if err := s.takePublicReadLimit(ip); err != nil {
		return PublicReleaseDetail{}, err
	}
	q := s.DB.Q()
	p, err := publicReleaseNotesProject(ctx, q, projectID)
	if err != nil {
		return PublicReleaseDetail{}, err
	}
	var r Release
	if err := q.Get(ctx, &r, `SELECT id, name, release_date, released_at, notes
		FROM releases
		WHERE id = ? AND project_id = ? AND state = 'released'`, releaseID, projectID); err != nil {
		return PublicReleaseDetail{}, orNotFound(err)
	}
	pub, err := s.publicReleaseForVisitor(ctx, q, p, &r)
	if err != nil {
		return PublicReleaseDetail{}, err
	}
	return PublicReleaseDetail{PublicRelease: pub, Project: p}, nil
}

// PublicRelease returns one released version of a project whose public release
// notes switch is on. Planned and archived versions answer 404.
func (s *Service) PublicRelease(ctx context.Context, ip, projectID, releaseID string) (PublicReleaseDetail, error) {
	return s.loadPublicRelease(ctx, ip, projectID, releaseID)
}

// PublicReleaseMarkdown renders one released version as plain Markdown using the
// same visitor filter as PublicRelease.
func (s *Service) PublicReleaseMarkdown(ctx context.Context, ip, projectID, releaseID string) (Download, error) {
	d, err := s.loadPublicRelease(ctx, ip, projectID, releaseID)
	if err != nil {
		return Download{}, err
	}
	md := formatPublicReleaseMarkdown(d.PublicRelease)
	return Download{
		Name: safeReleaseMarkdownName(d.Name),
		Type: "text/markdown; charset=utf-8",
		Write: func(w io.Writer) error {
			_, err := io.WriteString(w, md)
			return err
		},
	}, nil
}

func formatPublicReleaseMarkdown(r PublicRelease) string {
	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(r.Name)
	b.WriteByte('\n')
	if r.ReleaseDate != nil && *r.ReleaseDate != "" {
		b.WriteByte('\n')
		b.WriteString(*r.ReleaseDate)
		b.WriteByte('\n')
	}
	if strings.TrimSpace(r.Notes) != "" {
		b.WriteByte('\n')
		b.WriteString(r.Notes)
		if !strings.HasSuffix(r.Notes, "\n") {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func safeReleaseMarkdownName(name string) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-' || r == '_' {
			return r
		}
		if r == ' ' {
			return '-'
		}
		return -1
	}, strings.TrimSpace(name))
	clean = strings.Trim(clean, ".-")
	if clean == "" {
		clean = "release"
	}
	if len(clean) > 80 {
		clean = clean[:80]
	}
	return clean + ".md"
}
