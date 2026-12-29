package service

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

var filterFieldPrefixes = []string{"field.", "field_from.", "field_to.", "field_empty."}

var (
	filterQueryKeys  map[string]bool
	filterKeyAliases map[string]string
	filterValidKeys  string
)

func init() {
	filterQueryKeys = map[string]bool{
		"view":     true,
		"group_by": true,
	}
	filterKeyAliases = map[string]string{}
	rt := reflect.TypeFor[IssueFilter]()
	for i := range rt.NumField() {
		tag := rt.Field(i).Tag.Get("query")
		if tag == "" || tag == "limit" || tag == "offset" {
			continue
		}
		filterQueryKeys[tag] = true
		if base, ok := strings.CutSuffix(tag, "_id"); ok {
			filterKeyAliases[base] = tag
		}
	}
	keys := slices.Sorted(maps.Keys(filterQueryKeys))
	aliases := slices.Sorted(maps.Keys(filterKeyAliases))
	filterValidKeys = strings.Join(keys, ", ") + ", field.<id>, field_from.<id>, field_to.<id>, field_empty.<id> (aliases: " + strings.Join(aliases, ", ") + ")"
}

func isFilterFieldKey(k string) bool {
	for _, prefix := range filterFieldPrefixes {
		if rest, ok := strings.CutPrefix(k, prefix); ok && rest != "" {
			return true
		}
	}
	return false
}

func splitFilterTerms(field, raw string) (not bool, refs []string, err error) {
	parts := splitValues(raw)
	refs = make([]string, 0, len(parts))
	for i, v := range parts {
		if i == 0 {
			v, not = strings.CutPrefix(v, "!")
		} else if strings.HasPrefix(v, "!") {
			return false, nil, invalid("Put ! only on the first value of " + QuoteName(field))
		}
		v = strings.TrimSpace(v)
		if v == "" {
			return false, nil, invalid(QuoteName(field) + " has an empty value")
		}
		refs = append(refs, v)
	}
	return not, refs, nil
}

func joinFilterTerms(not bool, ids []string) string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, strings.ReplaceAll(id, ",", `\,`))
	}
	if len(out) == 0 {
		return ""
	}
	joined := strings.Join(out, ",")
	if not {
		return "!" + joined
	}
	return joined
}

func nearFilterName(what, name, ref string) bool {
	if what == "release" {
		return SameVersion(name, ref)
	}
	short := func(s string) string {
		return strings.ToLower(strings.NewReplacer(" ", "", "-", "", "_", "").Replace(s))
	}
	return short(ref) != "" && short(name) == short(ref)
}

func formatFilterChoices(known []string) string {
	if len(known) == 0 {
		return "none"
	}
	shown := known[:min(len(known), 50)]
	quoted := make([]string, len(shown))
	for i, n := range shown {
		quoted[i] = QuoteName(n)
	}
	return strings.Join(quoted, ", ")
}

func pickFilterItem[T any](what, ref string, items []T, keys func(T) (id string, names []string)) (string, error) {
	trimmed := strings.TrimSpace(ref)
	var found []string
	var known []string
	for _, item := range items {
		id, names := keys(item)
		if id == trimmed {
			return id, nil
		}
		if slices.ContainsFunc(names, func(n string) bool { return n != "" && strings.EqualFold(n, trimmed) }) {
			found = append(found, id)
		}
		if len(names) > 0 && names[0] != "" && !slices.Contains(known, names[0]) {
			known = append(known, names[0])
		}
	}
	if len(found) == 0 {
		for _, item := range items {
			id, names := keys(item)
			if slices.ContainsFunc(names, func(n string) bool { return nearFilterName(what, n, trimmed) }) {
				found = append(found, id)
			}
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		available := formatFilterChoices(known)
		return "", invalid("There is no " + what + " " + QuoteName(trimmed) + ". Available: " + available)
	default:
		ids := strings.Join(found, ", ")
		return "", invalid("Several match the " + what + " " + QuoteName(trimmed) + ". Use an ID: " + ids)
	}
}

func matchFilterItems[T any](what, ref string, projects []Project, items func(Project) []T, keys func(T) (id string, names []string)) ([]string, error) {
	trimmed := strings.TrimSpace(ref)
	var out []string
	var known []string
	var all []T
	for _, p := range projects {
		for _, item := range items(p) {
			id, names := keys(item)
			if id == trimmed {
				return []string{id}, nil
			}
			all = append(all, item)
			if slices.ContainsFunc(names, func(n string) bool { return n != "" && strings.EqualFold(n, trimmed) }) {
				out = append(out, id)
			}
			if len(names) > 0 && names[0] != "" && !slices.Contains(known, names[0]) {
				known = append(known, names[0])
			}
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	for _, item := range all {
		id, names := keys(item)
		if slices.ContainsFunc(names, func(n string) bool { return nearFilterName(what, n, trimmed) }) {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		available := formatFilterChoices(known)
		return nil, invalid("There is no " + what + " " + QuoteName(trimmed) + ". Available: " + available)
	}
	return out, nil
}

func filterPersonMatches(m Member, trimmed, normRef string) bool {
	display := PersonName(m.User.Kind, m.User.Name, m.User.OwnerName)
	return SameEmail(deref(m.User.Email), trimmed) ||
		(m.User.Name != "" && strings.EqualFold(m.User.Name, trimmed)) ||
		(m.User.Kind == "agent" && deref(m.User.OwnerName) != "" && NormalizePersonRef(display) == normRef)
}

func scopeProjectIDs(projects []Project) []string {
	ids := make([]string, len(projects))
	for i, p := range projects {
		ids[i] = p.ID
	}
	return ids
}

func resolveFilterPerson(ref string, members []Member) (id, available string, err error) {
	trimmed := strings.TrimSpace(ref)
	normRef := NormalizePersonRef(trimmed)
	var found []Member
	var known []string
	for _, m := range members {
		if m.User.ID == trimmed {
			return m.User.ID, "", nil
		}
		display := PersonName(m.User.Kind, m.User.Name, m.User.OwnerName)
		if filterPersonMatches(m, trimmed, normRef) {
			found = append(found, m)
		}
		if display != "" && !slices.Contains(known, display) {
			known = append(known, display)
		}
	}
	switch len(found) {
	case 1:
		return found[0].User.ID, "", nil
	case 0:
		return "", formatFilterChoices(known), nil
	default:
		items := make([]string, len(found))
		for i, m := range found {
			display := PersonName(m.User.Kind, m.User.Name, m.User.OwnerName)
			items[i] = QuoteName(display) + " (" + m.User.ID + ")"
		}
		choices := strings.Join(items, ", ")
		return "", "", invalid("Several match the person " + QuoteName(trimmed) + ": " + choices)
	}
}

func (s *Service) normalizeFilterQuery(ctx context.Context, q *store.Q, a Actor, workspaceID string, filterProjectID *string, raw map[string]string) (map[string]string, error) {
	if len(raw) == 0 {
		return map[string]string{}, nil
	}
	out := make(map[string]string, len(raw))
	seenFrom := make(map[string]string, len(raw))
	for _, k := range slices.Sorted(maps.Keys(raw)) {
		v := raw[k]
		if isFilterFieldKey(k) {
			out[k] = v
			continue
		}
		canonical := k
		if target, ok := filterKeyAliases[k]; ok {
			canonical = target
		} else if !filterQueryKeys[k] {
			return nil, invalid("Unknown filter key " + QuoteName(k) + ". Valid: " + filterValidKeys)
		}
		if prev := seenFrom[canonical]; prev != "" {
			alias, canon := k, canonical
			if prev != canonical {
				alias = prev
			}
			return nil, invalid("Use either " + QuoteName(alias) + " or " + QuoteName(canon) + ", not both")
		}
		seenFrom[canonical] = k
		out[canonical] = v
	}

	for _, choice := range []struct {
		field   string
		allowed []string
	}{
		{"category", []string{"backlog", "todo", "in_progress", "done"}},
		{"priority", []string{"none", "low", "medium", "high", "urgent"}},
		{"agent_state", slices.Concat(agentStates, []string{"none"})},
	} {
		if out[choice.field] == "" {
			continue
		}
		not, refs, err := splitFilterTerms(choice.field, out[choice.field])
		if err != nil {
			return nil, err
		}
		valid := strings.Join(choice.allowed, ", ")
		vals := make([]string, len(refs))
		for i, ref := range refs {
			v := strings.ToLower(ref)
			if !slices.Contains(choice.allowed, v) {
				return nil, invalid("Unknown " + choice.field + " " + QuoteName(ref) + ". Valid: " + valid)
			}
			vals[i] = v
		}
		out[choice.field] = joinFilterTerms(not, vals)
	}

	for _, field := range []string{"updated_since", "activity_since"} {
		if out[field] != "" {
			ms, err := parseFilterSince(field, out[field])
			if err != nil {
				return nil, err
			}
			out[field] = ms
		}
	}

	if out["ready"] != "" {
		v := strings.ToLower(strings.TrimSpace(out["ready"]))
		if v != "true" && v != "false" {
			return nil, invalid("ready is true or false")
		}
		out["ready"] = v
	}

	for _, single := range []struct {
		field   string
		allowed []string
	}{
		{"archived", []string{"true", "false"}},
		{"deleted", []string{"true", "false"}},
		{"blocked", []string{"true", "false"}},
		{"due_date", []string{"none", "any"}},
		{"start_date", []string{"none", "any"}},
		{"standard", []string{"incomplete", "complete"}},
		{"sort", []string{"rank", "created", "updated", "due", "priority", "title", "number"}},
		{"order", []string{"asc", "desc"}},
	} {
		if out[single.field] == "" {
			continue
		}
		trimmed := strings.TrimSpace(out[single.field])
		v := strings.ToLower(trimmed)
		if !slices.Contains(single.allowed, v) {
			valid := strings.Join(single.allowed, ", ")
			return nil, invalid("Unknown " + single.field + " " + QuoteName(trimmed) + ". Valid: " + valid)
		}
		out[single.field] = v
	}

	for _, field := range []string{"due_from", "due_to", "start_from", "start_to", "created_from", "created_to", "finished_from", "finished_to"} {
		if out[field] == "" {
			continue
		}
		trimmed := strings.TrimSpace(out[field])
		if err := date(field, trimmed); err != nil {
			return nil, err
		}
		out[field] = trimmed
	}

	needProjects := out["project_id"] != "" || out["status_id"] != "" || out["type_id"] != "" || out["sprint_id"] != "" || out["release_id"] != ""
	var (
		allProjects   []Project
		scopeProjects []Project
		singleProject string
	)
	if needProjects {
		pf := filter{args: []any{a.UserID}}
		pf.add("p.workspace_id = ?", workspaceID)
		var err error
		if allProjects, err = s.loadProjects(ctx, q, a, pf, false, ""); err != nil {
			return nil, err
		}
		var projNot bool
		var resolvedProjectIDs []string
		if out["project_id"] != "" {
			not, refs, err := splitFilterTerms("project_id", out["project_id"])
			if err != nil {
				return nil, err
			}
			projNot = not
			resolvedProjectIDs = make([]string, len(refs))
			for i, ref := range refs {
				id, err := pickFilterItem("project", ref, allProjects, func(p Project) (string, []string) { return p.ID, []string{p.Key, p.Name} })
				if err != nil {
					return nil, err
				}
				resolvedProjectIDs[i] = id
			}
			out["project_id"] = joinFilterTerms(not, resolvedProjectIDs)
		}
		switch {
		case filterProjectID != nil:
			singleProject = *filterProjectID
			for _, p := range allProjects {
				if p.ID == *filterProjectID {
					scopeProjects = []Project{p}
					break
				}
			}
		case len(resolvedProjectIDs) > 0 && !projNot:
			for _, p := range allProjects {
				if slices.Contains(resolvedProjectIDs, p.ID) {
					scopeProjects = append(scopeProjects, p)
				}
			}
			if len(resolvedProjectIDs) == 1 {
				singleProject = resolvedProjectIDs[0]
			}
		case len(resolvedProjectIDs) > 0 && projNot:
			for _, p := range allProjects {
				if !slices.Contains(resolvedProjectIDs, p.ID) {
					scopeProjects = append(scopeProjects, p)
				}
			}
		default:
			scopeProjects = allProjects
		}
	}

	if out["status_id"] != "" {
		not, refs, err := splitFilterTerms("status_id", out["status_id"])
		if err != nil {
			return nil, err
		}
		var ids []string
		for _, ref := range refs {
			matched, err := matchFilterItems("status", ref, scopeProjects, func(p Project) []Status { return p.Statuses }, func(st Status) (string, []string) { return st.ID, []string{st.Name, st.Slug} })
			if err != nil {
				return nil, err
			}
			ids = append(ids, matched...)
		}
		out["status_id"] = joinFilterTerms(not, ids)
	}

	if out["type_id"] != "" {
		not, refs, err := splitFilterTerms("type_id", out["type_id"])
		if err != nil {
			return nil, err
		}
		var ids []string
		for _, ref := range refs {
			matched, err := matchFilterItems("type", ref, scopeProjects, func(p Project) []IssueType { return p.Types }, func(t IssueType) (string, []string) { return t.ID, []string{t.Name} })
			if err != nil {
				return nil, err
			}
			ids = append(ids, matched...)
		}
		out["type_id"] = joinFilterTerms(not, ids)
	}

	var members []Member
	membersLoaded := false
	for _, field := range []string{"assignee_id", "reporter_id"} {
		if out[field] == "" {
			continue
		}
		not, refs, err := splitFilterTerms(field, out[field])
		if err != nil {
			return nil, err
		}
		ids := make([]string, len(refs))
		for i, ref := range refs {
			if strings.EqualFold(ref, "me") || strings.EqualFold(ref, "none") {
				ids[i] = strings.ToLower(ref)
				continue
			}
			if !membersLoaded {
				me, err := s.membership(ctx, q, a, workspaceID)
				if err != nil {
					return nil, err
				}
				loaded, err := loadMembers(ctx, q, workspaceID, "")
				if err != nil {
					return nil, err
				}
				if me.Limited || a.limited() {
					known, err := s.colleagues(ctx, q, a, workspaceID)
					if err != nil {
						return nil, err
					}
					loaded = slices.DeleteFunc(loaded, func(m Member) bool { return !known[m.User.ID] })
				}
				for j := range loaded {
					me.hideEmail(a, &loaded[j].User)
				}
				members = loaded
				membersLoaded = true
			}
			id, available, err := resolveFilterPerson(ref, members)
			if err != nil {
				return nil, err
			}
			if id == "" {
				trimmed := strings.TrimSpace(ref)
				names, err := s.peopleNames(ctx, q, a, workspaceID, []string{trimmed})
				if err != nil {
					return nil, err
				}
				if _, ok := names[trimmed]; !ok {
					return nil, invalid("There is no person " + QuoteName(trimmed) + ". Available: " + available)
				}
				id = trimmed
			}
			ids[i] = id
		}
		out[field] = joinFilterTerms(not, ids)
	}

	if out["label_id"] != "" {
		not, refs, err := splitFilterTerms("label_id", out["label_id"])
		if err != nil {
			return nil, err
		}
		var labels []struct {
			ID   string `db:"id"`
			Name string `db:"name"`
		}
		if err := q.Select(ctx, &labels, `SELECT id, name FROM labels WHERE workspace_id = ? ORDER BY LOWER(name), id`, workspaceID); err != nil {
			return nil, err
		}
		ids := make([]string, len(refs))
		for i, ref := range refs {
			id, err := pickFilterItem("label", ref, labels, func(l struct {
				ID   string `db:"id"`
				Name string `db:"name"`
			}) (string, []string) {
				return l.ID, []string{l.Name}
			})
			if err != nil {
				return nil, err
			}
			ids[i] = id
		}
		out["label_id"] = joinFilterTerms(not, ids)
	}

	if out["sprint_id"] != "" {
		not, refs, err := splitFilterTerms("sprint_id", out["sprint_id"])
		if err != nil {
			return nil, err
		}
		var sprints []struct {
			ID   string `db:"id"`
			Name string `db:"name"`
		}
		var scopeSprintIDs map[string]bool
		sprintsLoaded := false
		ids := make([]string, len(refs))
		for i, ref := range refs {
			if strings.EqualFold(ref, "active") || strings.EqualFold(ref, "none") {
				ids[i] = strings.ToLower(ref)
				continue
			}
			if singleProject == "" {
				if !sprintsLoaded {
					var pf filter
					pf.in("project_id", scopeProjectIDs(scopeProjects))
					var found []string
					if err := q.Select(ctx, &found, `SELECT id FROM sprints WHERE `+pf.String(), pf.args...); err != nil {
						return nil, err
					}
					scopeSprintIDs = make(map[string]bool, len(found))
					for _, id := range found {
						scopeSprintIDs[id] = true
					}
					sprintsLoaded = true
				}
				if trimmed := strings.TrimSpace(ref); scopeSprintIDs[trimmed] {
					ids[i] = trimmed
					continue
				}
				return nil, invalid("Say which project the sprint is in")
			}
			if !sprintsLoaded {
				if err := q.Select(ctx, &sprints, `SELECT id, name FROM sprints WHERE project_id = ? ORDER BY rank, id`, singleProject); err != nil {
					return nil, err
				}
				sprintsLoaded = true
			}
			id, err := pickFilterItem("sprint", ref, sprints, func(sp struct {
				ID   string `db:"id"`
				Name string `db:"name"`
			}) (string, []string) {
				return sp.ID, []string{sp.Name}
			})
			if err != nil {
				return nil, err
			}
			ids[i] = id
		}
		out["sprint_id"] = joinFilterTerms(not, ids)
	}

	if out["release_id"] != "" {
		not, refs, err := splitFilterTerms("release_id", out["release_id"])
		if err != nil {
			return nil, err
		}
		var releases []struct {
			ID   string `db:"id"`
			Name string `db:"name"`
		}
		var scopeReleaseIDs map[string]bool
		releasesLoaded := false
		ids := make([]string, len(refs))
		for i, ref := range refs {
			if strings.EqualFold(ref, "none") {
				ids[i] = "none"
				continue
			}
			if singleProject == "" {
				if !releasesLoaded {
					var pf filter
					pf.in("project_id", scopeProjectIDs(scopeProjects))
					var found []string
					if err := q.Select(ctx, &found, `SELECT id FROM releases WHERE `+pf.String(), pf.args...); err != nil {
						return nil, err
					}
					scopeReleaseIDs = make(map[string]bool, len(found))
					for _, id := range found {
						scopeReleaseIDs[id] = true
					}
					releasesLoaded = true
				}
				if trimmed := strings.TrimSpace(ref); scopeReleaseIDs[trimmed] {
					ids[i] = trimmed
					continue
				}
				return nil, invalid("Say which project the release is in")
			}
			if !releasesLoaded {
				if err := q.Select(ctx, &releases, `SELECT id, name FROM releases WHERE project_id = ? ORDER BY rank, id`, singleProject); err != nil {
					return nil, err
				}
				releasesLoaded = true
			}
			id, err := pickFilterItem("release", ref, releases, func(r struct {
				ID   string `db:"id"`
				Name string `db:"name"`
			}) (string, []string) {
				return r.ID, []string{r.Name}
			})
			if err != nil {
				return nil, err
			}
			ids[i] = id
		}
		out["release_id"] = joinFilterTerms(not, ids)
	}

	if out["parent_id"] != "" {
		not, refs, err := splitFilterTerms("parent_id", out["parent_id"])
		if err != nil {
			return nil, err
		}
		var visible []string
		visibleLoaded := false
		ids := make([]string, len(refs))
		for i, ref := range refs {
			if strings.EqualFold(ref, "none") {
				ids[i] = "none"
				continue
			}
			if !visibleLoaded {
				var err error
				if visible, err = s.visibleProjects(ctx, q, a, workspaceID); err != nil {
					return nil, err
				}
				visibleLoaded = true
			}
			id, err := s.resolveFilterParent(ctx, q, a, visible, ref)
			if err != nil {
				return nil, err
			}
			ids[i] = id
		}
		out["parent_id"] = joinFilterTerms(not, ids)
	}

	return out, nil
}

func parseFilterSince(field, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if ms, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		if ms > 0 {
			return strconv.FormatInt(ms, 10), nil
		}
	} else if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		if ms := t.UnixMilli(); ms > 0 {
			return strconv.FormatInt(ms, 10), nil
		}
	}
	return "", invalid(field + " must be a time like 2026-01-31T14:00:00Z or positive Unix milliseconds")
}

func (s *Service) resolveFilterParent(ctx context.Context, q *store.Q, a Actor, visible []string, ref string) (string, error) {
	if len(visible) == 0 {
		return "", invalid("There is no parent task " + QuoteName(ref))
	}
	base := filter{}
	base.in("project_id", visible)
	base.add("deleted_at IS NULL")
	if err := s.outsideIssueFilter(ctx, q, a, &base, "id"); err != nil {
		return "", err
	}
	byID := filter{parts: slices.Clone(base.parts), args: slices.Clone(base.args)}
	byID.add("id = ?", ref)
	var id string
	if err := q.Get(ctx, &id, `SELECT id FROM issues WHERE `+byID.String(), byID.args...); err == nil {
		return id, nil
	} else if !store.NotFound(err) {
		return "", err
	}
	keyIDs, err := issuesByKey(ctx, q, visible, []string{ref})
	if err != nil {
		return "", err
	}
	if len(keyIDs) == 0 {
		return "", invalid("There is no parent task " + QuoteName(ref))
	}
	byKey := filter{parts: slices.Clone(base.parts), args: slices.Clone(base.args)}
	byKey.in("id", keyIDs)
	var found []string
	if err := q.Select(ctx, &found, `SELECT id FROM issues WHERE `+byKey.String()+` ORDER BY id`, byKey.args...); err != nil {
		return "", err
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return "", invalid("There is no parent task " + QuoteName(ref))
	default:
		ids := strings.Join(found, ", ")
		return "", invalid("Several match the parent task " + QuoteName(ref) + ". Use an ID: " + ids)
	}
}
