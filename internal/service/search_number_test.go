package service

import (
	"fmt"
	"math"
	"slices"
	"testing"
)

func TestParseSearchKeyAndPrefixRanges(t *testing.T) {
	// splitKey must keep rejecting bare numbers because git, wiki and transfer rely on it.
	for _, ref := range []string{"213", "#213", "21", "#21"} {
		if _, _, ok := splitKey(ref); ok {
			t.Fatalf("splitKey(%q) returned ok=true, want false", ref)
		}
	}

	for _, tc := range []struct {
		raw     string
		project string
		number  int64
		ok      bool
	}{
		{"213", "", 213, true},
		{"#213", "", 213, true},
		{" 213 ", "", 213, true},
		{" #21 ", "", 21, true},
		{"KUR-213", "KUR", 213, true},
		{"kur-21", "KUR", 21, true},
		{"0", "", 0, false},
		{"#0", "", 0, false},
		{"#", "", 0, false},
		{"-213", "", 0, false},
		{"+213", "", 0, false},
		{"##213", "", 0, false},
		{"213a", "", 0, false},
		{"99999999999999999999999", "", 0, false},
		{"#99999999999999999999999", "", 0, false},
		{"A-213", "", 0, false},
		{"# 213", "", 0, false},
	} {
		project, number, ok := parseSearchKey(tc.raw)
		if project != tc.project || number != tc.number || ok != tc.ok {
			t.Errorf("parseSearchKey(%q) = (%q, %d, %v), want (%q, %d, %v)",
				tc.raw, project, number, ok, tc.project, tc.number, tc.ok)
		}
	}

	got21 := numberPrefixRanges(21)
	if len(got21) != 17 || got21[0] != [2]int64{210, 219} || got21[1] != [2]int64{2100, 2199} ||
		got21[16] != [2]int64{2100000000000000000, 2199999999999999999} {
		t.Fatalf("unexpected ranges for 21: %v", got21)
	}
	if got := numberPrefixRanges(math.MaxInt64); len(got) != 0 {
		t.Fatalf("expected no ranges for MaxInt64, got %v", got)
	}
	if got := numberPrefixRanges(math.MaxInt64 / 10); len(got) != 1 || got[0][1] != math.MaxInt64 {
		t.Fatalf("expected single capped range for MaxInt64/10, got %v", got)
	}
}

func TestSearchByNumberOrderAndPaging(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		other := e.project("Other", "OTH")
		setNum := func(id string, num, createdAt int64) {
			e.sql(`UPDATE issues SET number = ?, created_at = ? WHERE id = ?`, num, createdAt, id)
		}
		makeIssue := func(projectID, title, desc string, num, createdAt int64) IssueDetail {
			is := must(e.CreateIssue(ctx, e.owner, projectID, IssueInput{Title: ptr(title), Description: ptr(desc)}))(t)
			setNum(is.ID, num, createdAt)
			return is
		}

		// Two projects share 21 and 213; NOVA also has 12 prefix matches for 21 so the cap of 10 applies.
		n21 := makeIssue(e.p.ID, "Nova twenty one", "mentions 21 in body", 21, 100)
		o21 := makeIssue(other.ID, "Other twenty one", "mentions 21 in other", 21, 200)
		n213 := makeIssue(e.p.ID, "Nova two thirteen", "mentions 213 in body", 213, 300)
		o213 := makeIssue(other.ID, "Other two thirteen", "", 213, 400)
		var novaPrefix []IssueDetail
		for i := range 12 {
			novaPrefix = append(novaPrefix, makeIssue(e.p.ID, fmt.Sprintf("Nova prefix %d", i), "", int64(2100+i), int64(500+i)))
		}
		// Text hits for 21 in both projects plus a comment on n21.
		t1 := makeIssue(e.p.ID, "Text hit 21 alpha", "", 901, 700)
		t2 := makeIssue(e.p.ID, "Text hit 21 beta", "", 902, 701)
		must(e.AddComment(ctx, e.owner, n21.ID, "", "Comment citing 21", ""))(t)
		must(e.AddComment(ctx, e.owner, o21.ID, "", "Other comment citing 21", ""))(t)
		otherText := makeIssue(other.ID, "Other text hit 21", "", 903, 702)
		_ = t1
		_ = t2
		_ = otherText

		// Exact 213, #213 and NOVA-213 return NOVA-213 first and once, with no passage on the key hit.
		for _, q := range []string{"213", "#213"} {
			hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: q}))(t)
			if len(hits) != 2 || hits[0].ID != o213.ID || hits[1].ID != n213.ID || hits[0].Passage != nil || hits[1].Passage != nil {
				t.Fatalf("search %q: got %+v, want [OTH-213, NOVA-213]", q, hits)
			}
			// Preferring NOVA puts NOVA-213 ahead of newer OTH-213.
			pref := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: q, ProjectID: e.p.ID, PreferProjectID: e.p.ID}))(t)
			if len(pref) != 2 || pref[0].ID != n213.ID || pref[1].ID != o213.ID {
				t.Fatalf("search %q preferring NOVA: got %+v", q, pref)
			}
		}
		byKey := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "NOVA-213"}))(t)
		if len(byKey) != 1 || byKey[0].ID != n213.ID || byKey[0].Passage != nil {
			t.Fatalf("search NOVA-213: got %+v", byKey)
		}

		// With project_id alone, other projects stay excluded.
		strict := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "213", ProjectID: e.p.ID}))(t)
		if len(strict) != 1 || strict[0].ID != n213.ID {
			t.Fatalf("strict project search 213: got %+v", strict)
		}

		// With prefer_project_id and project_id set to NOVA, query "21" returns:
		// exact [n21, o21], then 10 newest NOVA prefix hits (novaPrefix[11]..novaPrefix[2]),
		// then NOVA text hits only (t1, t2, and n213 which was past the 10-hit prefix cap so it
		// appears once via its description). The comment on n21 is folded into n21 (already a key
		// hit) and must not appear again; other project's text never leaks.
		full := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "21", ProjectID: e.p.ID, PreferProjectID: e.p.ID}, 50, 0))(t)
		wantKeyIDs := []string{n21.ID, o21.ID}
		for i := len(novaPrefix) - 1; i >= 2; i-- {
			wantKeyIDs = append(wantKeyIDs, novaPrefix[i].ID)
		}
		if len(full.Items) != 15 || full.Total != 15 || full.HasMore {
			t.Fatalf("full search 21: len=%d total=%d more=%v", len(full.Items), full.Total, full.HasMore)
		}
		for i, id := range wantKeyIDs {
			if full.Items[i].ID != id {
				t.Fatalf("slot %d: got %s (%s), want %s", i, full.Items[i].Key, full.Items[i].ID, id)
			}
		}
		seen := map[string]bool{}
		for _, h := range full.Items {
			key := h.Kind + ":" + h.ID
			if seen[key] {
				t.Fatalf("duplicate hit %s", key)
			}
			seen[key] = true
			if h.Kind == "issue" && h.ID == n21.ID && h.Passage != nil {
				t.Fatalf("key hit n21 had passage: %+v", h.Passage)
			}
			if h.ID == otherText.ID || (h.Kind == "comment" && deref(h.ProjectID) == other.ID) {
				t.Fatalf("text hit leaked from non-selected project: %+v", h)
			}
		}

		// Paging across key hits and text hits must never skip or repeat an item.
		var paged []SearchHit
		for offset := 0; ; offset += 3 {
			page := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "21", ProjectID: e.p.ID, PreferProjectID: e.p.ID}, 3, offset))(t)
			if page.Total != full.Total {
				t.Fatalf("offset %d: total=%d, want %d", offset, page.Total, full.Total)
			}
			wantMore := offset+len(page.Items) < full.Total
			if page.HasMore != wantMore {
				t.Fatalf("offset %d: has_more=%v, want %v (len=%d total=%d)", offset, page.HasMore, wantMore, len(page.Items), page.Total)
			}
			paged = append(paged, page.Items...)
			if !page.HasMore {
				break
			}
		}
		if len(paged) != len(full.Items) {
			t.Fatalf("paged len=%d, want %d", len(paged), len(full.Items))
		}
		for i := range full.Items {
			if paged[i].Kind != full.Items[i].Kind || paged[i].ID != full.Items[i].ID {
				t.Fatalf("paged[%d]=%s:%s, want %s:%s", i, paged[i].Kind, paged[i].ID, full.Items[i].Kind, full.Items[i].ID)
			}
		}

		// Offset strictly past the end returns empty with exact Total.
		beyond := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "21", ProjectID: e.p.ID, PreferProjectID: e.p.ID}, 3, 99))(t)
		if len(beyond.Items) != 0 || beyond.HasMore || beyond.Total != full.Total {
			t.Fatalf("beyond end: len=%d more=%v total=%d", len(beyond.Items), beyond.HasMore, beyond.Total)
		}

		// Page completely filled by key hits with no text hits still sets HasMore and exact Total.
		onlyKeys := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "213", ProjectID: e.p.ID, PreferProjectID: e.p.ID}, 1, 0))(t)
		if len(onlyKeys.Items) != 1 || onlyKeys.Items[0].ID != n213.ID || !onlyKeys.HasMore || onlyKeys.Total != 2 {
			t.Fatalf("onlyKeys page 1: %+v", onlyKeys)
		}
		onlyKeys2 := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "213", ProjectID: e.p.ID, PreferProjectID: e.p.ID}, 1, 1))(t)
		if len(onlyKeys2.Items) != 1 || onlyKeys2.Items[0].ID != o213.ID || onlyKeys2.HasMore || onlyKeys2.Total != 2 {
			t.Fatalf("onlyKeys page 2: %+v", onlyKeys2)
		}

		// Kind=page skips issue number hits.
		if pageOnly := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "213", Kind: "page"}))(t); len(pageOnly) != 0 {
			t.Fatalf("kind=page returned hits for 213: %+v", pageOnly)
		}
	})
}

func TestSearchByNumberRightsAndFormerKeys(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		secret := e.project("Secret", "SEC")
		archived := e.project("Archived", "ARC")
		setNum := func(id string, num, createdAt int64) {
			e.sql(`UPDATE issues SET number = ?, created_at = ? WHERE id = ?`, num, createdAt, id)
		}
		makeIssue := func(projectID, title string, num, createdAt int64) IssueDetail {
			is := must(e.CreateIssue(ctx, e.owner, projectID, IssueInput{Title: ptr(title)}))(t)
			setNum(is.ID, num, createdAt)
			return is
		}

		visible := makeIssue(e.p.ID, "Visible 213", 213, 100)
		visiblePrefix := makeIssue(e.p.ID, "Visible 2130", 2130, 101)
		trashed := makeIssue(e.p.ID, "Trashed 2131", 2131, 900)
		e.ok(e.DeleteIssue(ctx, e.owner, trashed.ID, false))

		hidden := makeIssue(secret.ID, "Secret 213", 213, 1000)
		// Create 12 newer hidden prefix issues so a naive pre-filter LIMIT 10 would crowd out visiblePrefix.
		for i := range 12 {
			makeIssue(secret.ID, fmt.Sprintf("Secret prefix %d", i), int64(21300+i), int64(2000+i))
		}
		arcIssue := makeIssue(archived.ID, "Archived 213", 213, 1500)
		must(e.UpdateProject(ctx, e.owner, archived.ID, ProjectInput{Archived: ptr(true)}))(t)

		// Limited member cannot see secret or archived issues, and unreadable prefer_project_id returns not_found.
		limited := e.join("Lina Limited", "member", e.p.ID)
		hits := must(e.Search(ctx, limited, e.ws.ID, SearchInput{Q: "213", ProjectID: e.p.ID, PreferProjectID: e.p.ID}))(t)
		gotIDs := make([]string, len(hits))
		for i, h := range hits {
			gotIDs[i] = h.ID
		}
		if !slices.Equal(gotIDs, []string{visible.ID, visiblePrefix.ID}) {
			t.Fatalf("limited search 213 got %v, want [%s %s]", gotIDs, visible.ID, visiblePrefix.ID)
		}
		for _, h := range hits {
			if h.ID == hidden.ID || h.ID == trashed.ID || h.ID == arcIssue.ID {
				t.Fatalf("search leaked disallowed issue %+v", h)
			}
		}
		e.refused(func() error {
			_, err := e.Search(ctx, limited, e.ws.ID, SearchInput{Q: "213", PreferProjectID: secret.ID})
			return err
		}(), "not_found")

		// Explicitly selecting an archived project the caller may read still finds its number.
		arcHits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "213", ProjectID: archived.ID}))(t)
		if len(arcHits) != 1 || arcHits[0].ID != arcIssue.ID {
			t.Fatalf("archived search 213 got %+v", arcHits)
		}

		// Outside-confined runner job must not see unrelated issue 213.
		f := e.runnerSetup("Box", worksForOwner)
		src := must(e.CreateErrorSource(ctx, e.owner, e.p.ID, ErrorSourceInput{Name: ptr("Prod")}))(t)
		ev := must(e.ReceiveError(ctx, src.Token, "198.51.100.55", []byte(`{"title":"Crash","body":"boom"}`)))(t)
		must(e.AcceptOutsideIssue(ctx, e.owner, ev.ID))(t)
		must(e.UpdateIssue(ctx, e.owner, ev.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		polled := f.poll("inst-1", nil, 1)
		if len(polled.Jobs) != 1 {
			t.Fatalf("expected 1 job, got %d", len(polled.Jobs))
		}
		rj := polled.Jobs[0]
		f.poll("inst-1", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 1)
		jobKey := must(f.KeyActor(ctx, rj.Key, "mcp", ""))(t)
		if leaked := must(e.Search(ctx, jobKey, e.ws.ID, SearchInput{Q: "213"}))(t); len(leaked) != 0 {
			t.Fatalf("outside job leaked issue by number: %+v", leaked)
		}

		// Current number matches come before former numbers of moved issues, even when the moved issue is newer.
		other := e.project("Other", "OTH")
		other213 := makeIssue(other.ID, "Other issue moved", 213, 500)
		movedIntoNova := must(e.TransferIssue(ctx, e.owner, other213.ID, TransferInput{ProjectID: e.p.ID}))(t)
		both := e.join("Ben Both", "member", e.p.ID, other.ID)
		for _, q := range []string{"213", "#213"} {
			for _, in := range []SearchInput{
				{Q: q},
				{Q: q, ProjectID: e.p.ID, PreferProjectID: e.p.ID},
			} {
				orderHits := must(e.Search(ctx, both, e.ws.ID, in))(t)
				orderIDs := make([]string, len(orderHits))
				for i, h := range orderHits {
					orderIDs[i] = h.ID
				}
				if !slices.Equal(orderIDs, []string{visible.ID, movedIntoNova.ID, visiblePrefix.ID}) {
					t.Fatalf("current-before-former (%+v) got %v, want [%s %s %s]", in, orderIDs, visible.ID, movedIntoNova.ID, visiblePrefix.ID)
				}
			}
		}
		for _, tc := range []struct {
			in   SearchInput
			want []string
		}{
			{SearchInput{Q: "213"}, []string{hidden.ID, visible.ID, movedIntoNova.ID}},
			{SearchInput{Q: "213", ProjectID: e.p.ID, PreferProjectID: e.p.ID}, []string{visible.ID, hidden.ID, movedIntoNova.ID}},
		} {
			orderHits := must(e.Search(ctx, e.owner, e.ws.ID, tc.in))(t)
			orderIDs := make([]string, len(orderHits))
			seen := map[string]bool{}
			for i, h := range orderHits {
				if seen[h.ID] {
					t.Fatalf("owner current-before-former (%+v) duplicated %s in %v", tc.in, h.ID, orderIDs)
				}
				seen[h.ID] = true
				orderIDs[i] = h.ID
			}
			if len(orderIDs) < len(tc.want) || !slices.Equal(orderIDs[:len(tc.want)], tc.want) {
				t.Fatalf("owner current-before-former (%+v) got %v, want prefix %v", tc.in, orderIDs, tc.want)
			}
		}

		// Former key of moved issue and renamed project.
		dest := e.project("Dest", "DST")
		moved := must(e.TransferIssue(ctx, e.owner, visible.ID, TransferInput{ProjectID: dest.ID}))(t)
		movedHits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "NOVA-213"}))(t)
		if len(movedHits) != 2 || movedHits[0].ID != moved.ID || movedHits[0].Key != moved.Key || movedHits[1].ID != visiblePrefix.ID {
			t.Fatalf("former moved key NOVA-213 got %+v, want [%s, %s]", movedHits, moved.Key, visiblePrefix.Key)
		}
		movedInDest := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "NOVA-213", ProjectID: dest.ID}))(t)
		if len(movedInDest) != 1 || movedInDest[0].ID != moved.ID || movedInDest[0].Key != moved.Key {
			t.Fatalf("former moved key NOVA-213 with project_id=DST got %+v, want [%s]", movedInDest, moved.Key)
		}
		bareMoved := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "213"}))(t)
		if len(bareMoved) < 1 || !slices.ContainsFunc(bareMoved, func(h SearchHit) bool { return h.ID == moved.ID }) {
			t.Fatalf("bare 213 did not find moved issue %s: %+v", moved.ID, bareMoved)
		}
		// Limited member who can read NOVA but not DST must not see the moved issue (only NOVA-2130 matches the prefix).
		leaked := must(e.Search(ctx, limited, e.ws.ID, SearchInput{Q: "NOVA-213"}))(t)
		if len(leaked) != 1 || leaked[0].ID != visiblePrefix.ID {
			t.Fatalf("limited member search NOVA-213 got %+v, want only [%s]", leaked, visiblePrefix.Key)
		}
		// Limited member who can read DST but not NOVA must not resolve NOVA's key.
		destOnly := e.join("Dana Dest", "member", dest.ID)
		if noKey := must(e.Search(ctx, destOnly, e.ws.ID, SearchInput{Q: "NOVA-213", ProjectID: dest.ID}))(t); len(noKey) != 0 {
			t.Fatalf("dest-only member resolved unreadable former key NOVA-213: %+v", noKey)
		}
		// Archiving the former project still finds the moved issue in unarchived DST via its former key.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Archived: ptr(true)}))(t)
		for _, in := range []SearchInput{
			{Q: "NOVA-213"},
			{Q: "NOVA-213", ProjectID: dest.ID, PreferProjectID: dest.ID},
		} {
			arcFormerHits := must(e.Search(ctx, e.owner, e.ws.ID, in))(t)
			if len(arcFormerHits) != 1 || arcFormerHits[0].ID != moved.ID || arcFormerHits[0].Key != moved.Key {
				t.Fatalf("former moved key with archived NOVA (%+v) got %+v, want [%s]", in, arcFormerHits, moved.Key)
			}
		}

		// Renamed project key still matches exact and prefix searches.
		must(e.UpdateProject(ctx, e.owner, dest.ID, ProjectInput{Key: ptr("DSX")}))(t)
		makeIssue(dest.ID, "Dest 21", 21, 500)
		makeIssue(dest.ID, "Dest 210", 210, 501)
		renamedHits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "DST-21"}))(t)
		if len(renamedHits) != 2 || renamedHits[0].Key != "DSX-21" || renamedHits[1].Key != "DSX-210" {
			t.Fatalf("renamed project prefix DST-21 got %+v", renamedHits)
		}
	})
}

func TestIssuesFilterByExactNumber(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		other := e.project("Other", "OTH")
		secret := e.project("Secret", "SEC")
		setNum := func(id string, num int64) {
			e.sql(`UPDATE issues SET number = ? WHERE id = ?`, num, id)
		}
		i21 := e.issue("Issue 21", IssueInput{})
		i210 := e.issue("Issue two ten", IssueInput{})
		i213 := e.issue("Issue two thirteen", IssueInput{})
		s213 := must(e.CreateIssue(ctx, e.owner, secret.ID, IssueInput{Title: ptr("Secret 213")}))(t)
		setNum(i21.ID, 21)
		setNum(i210.ID, 210)
		setNum(i213.ID, 213)
		setNum(s213.ID, 213)

		// Exact 213 and #213 find i213 only (and s213 is excluded for limited member).
		limited := e.join("Lina Limited", "member", e.p.ID)
		for _, q := range []string{"213", "#213", "NOVA-213"} {
			list := must(e.Issues(ctx, limited, e.ws.ID, IssueFilter{Q: q}))(t)
			if len(list.Items) != 1 || list.Items[0].ID != i213.ID {
				t.Fatalf("filter q=%q: got %+v, want [%s]", q, list.Items, i213.ID)
			}
		}

		// Bare 21 matches exact 21, never prefix 210/213.
		exactOnly := must(e.Issues(ctx, limited, e.ws.ID, IssueFilter{Q: "21"}))(t)
		if len(exactOnly.Items) != 1 || exactOnly.Items[0].ID != i21.ID {
			t.Fatalf("filter q=21: got %+v, want [%s]", exactOnly.Items, i21.ID)
		}

		// Moved issue is still found by its former number when destination is readable.
		moved := must(e.TransferIssue(ctx, e.owner, i213.ID, TransferInput{ProjectID: other.ID}))(t)
		byFormer := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{Q: "213"}))(t)
		if !slices.ContainsFunc(byFormer.Items, func(is Issue) bool { return is.ID == moved.ID }) {
			t.Fatalf("former number 213 not found in Issues filter: %+v", byFormer.Items)
		}

		// Key parameter still rejects bare numbers.
		if byBareKey := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{Key: []string{"213"}}))(t); len(byBareKey.Items) != 0 {
			t.Fatalf("key=[213] unexpectedly matched %+v", byBareKey.Items)
		}
	})
}
