package service

import (
	"slices"
	"strings"
	"testing"
)

// The approval of a skill holds for what agents are told to read. Whatever an agent does that
// changes it, or which jobs hear of it, ends the approval; a person of the workspace keeps it,
// as with a change of the text.
func TestSkillApprovalEndsWithWhatAnAgentChanges(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.runnerAgent(e.owner, "Writer")
		agent.Scopes = append(slices.Clone(agent.Scopes), ScopeDelete)
		member := e.join("Ben Member", "member")
		wiki, shared := e.space(e.p.ID), e.space("")

		skill := func(title string) string {
			t.Helper()
			pg := must(e.CreatePage(ctx, e.owner, wiki, NewPageInput{Title: title, Body: ptr("steps")}))(t)
			must(e.SetPageSkill(ctx, e.owner, pg.ID, SkillInput{Line: "Use for releases"}))(t)
			return pg.ID
		}
		other := must(e.CreatePage(ctx, e.owner, wiki, NewPageInput{Title: "Other", Body: ptr("other")}))(t)
		approved := func(id string) bool {
			t.Helper()
			return e.count(`SELECT COUNT(*) FROM pages WHERE id = ? AND skill_approved_revision = revision`, id) == 1
		}
		listed := func(id string) bool {
			t.Helper()
			return strings.Contains(must(promptSkillsBlock(ctx, e.DB.Q(), e.p.Project, false))(t), id)
		}
		update := func(a Actor, id string, in PageInput) {
			t.Helper()
			must(e.UpdatePage(ctx, a, id, in))(t)
		}

		changes := []struct {
			name string
			// before is done by the owner, so the approval still holds after it.
			before func(id string)
			change func(a Actor, id string)
		}{
			{"replaced", nil, func(a Actor, id string) { update(a, id, PageInput{ReplacedBy: &other.ID}) }},
			{"no longer replaced", func(id string) { update(e.owner, id, PageInput{ReplacedBy: &other.ID}) },
				func(a Actor, id string) { update(a, id, PageInput{ReplacedBy: ptr("")}) }},
			{"archived", nil, func(a Actor, id string) { update(a, id, PageInput{Archived: ptr(true)}) }},
			{"out of the archive", func(id string) { update(e.owner, id, PageInput{Archived: ptr(true)}) },
				func(a Actor, id string) { update(a, id, PageInput{Archived: ptr(false)}) }},
			{"published again", func(id string) { update(e.owner, id, PageInput{State: ptr("draft")}) },
				func(a Actor, id string) { update(a, id, PageInput{State: ptr("published")}) }},
			{"moved to the shared wiki", nil, func(a Actor, id string) {
				must(e.MovePage(ctx, a, id, MovePageInput{SpaceID: &shared}))(t)
			}},
			{"out of the trash", func(id string) { e.ok(e.DeletePage(ctx, e.owner, id, false)) },
				func(a Actor, id string) { must(e.RestorePage(ctx, a, id, nil))(t) }},
			{"an older version", func(id string) { update(e.owner, id, PageInput{Body: ptr("newer steps")}) },
				func(a Actor, id string) { must(e.RestorePage(ctx, a, id, ptr(int64(1))))(t) }},
			{"another title", nil, func(a Actor, id string) { update(a, id, PageInput{Title: ptr("Do this")}) }},
			{"a file more", nil, func(a Actor, id string) {
				must(e.AddFile(ctx, a, "", id, "also.md", strings.NewReader("more steps")))(t)
			}},
			{"a file less", func(id string) {
				must(e.AddFile(ctx, e.owner, "", id, "checks.md", strings.NewReader("checks")))(t)
			}, func(a Actor, id string) {
				var file string
				e.ok(e.DB.Q().Get(ctx, &file, `SELECT id FROM files WHERE page_id = ?`, id))
				e.ok(e.DeleteFile(ctx, a, file))
			}},
		}
		for _, c := range changes {
			for who, a := range map[string]Actor{"agent": agent, "member": member} {
				id := skill(c.name + " by " + who)
				if c.before != nil {
					c.before(id)
				}
				if !approved(id) {
					t.Fatalf("%s: not approved before", c.name)
				}
				c.change(a, id)
				if keeps := who == "member"; approved(id) != keeps {
					t.Errorf("%s by %s: approved %v", c.name, who, !keeps)
				}
			}
		}

		// A replaced page is not listed, whoever replaced it.
		id := skill("Old way")
		if !listed(id) {
			t.Fatal("an approved skill is not listed")
		}
		update(member, id, PageInput{ReplacedBy: &other.ID})
		if listed(id) || !approved(id) {
			t.Fatalf("replaced page: listed %v, approved %v", listed(id), approved(id))
		}
		// What does not change what is read leaves the approval.
		id = skill("Kept")
		update(agent, id, PageInput{Icon: ptr("book")})
		if !listed(id) {
			t.Fatal("an icon ended the approval")
		}
	})
}
