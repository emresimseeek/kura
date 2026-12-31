package jira

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestProposeKey(t *testing.T) {
	taken := map[string]bool{"OPS": true, "TEAM2": true, "ABCDEFGHIJ": true}
	isTaken := func(k string) bool { return taken[k] }

	cases := []struct {
		src, name string
		want      string
		valid     bool
		issue     string
	}{
		{"eng", "Engineering", "ENG", true, KeyIssueNone},
		{"OPS", "Operations", "OPS2", false, KeyIssueTaken},
		{"OPS_TEAM", "Ops Team", "OPSTEAM", false, KeyIssueInvalid},
		{"SUPERLONGKEYNAME", "Long", "SUPERLONGK", false, KeyIssueInvalid},
		{"abcdefghij", "Letters", "ABCDEFGHI2", false, KeyIssueTaken},
		{"1A", "Numeric", "P1A", false, KeyIssueInvalid},
		{"_", "Platform", "PLATFORM", false, KeyIssueInvalid},
		{"X", "Z", "PRJ", false, KeyIssueInvalid},
	}
	for _, tc := range cases {
		got, valid, issue := ProposeKey(tc.src, tc.name, isTaken)
		if got != tc.want || valid != tc.valid || issue != tc.issue {
			t.Errorf("ProposeKey(%q, %q) = (%q, %v, %q), want (%q, %v, %q)",
				tc.src, tc.name, got, valid, issue, tc.want, tc.valid, tc.issue)
		}
		if !ValidProjectKey(got) {
			t.Errorf("proposed key %q is not valid", got)
		}
		if isTaken(got) {
			t.Errorf("proposed key %q is taken", got)
		}
	}
}

func TestMapProjectSummary(t *testing.T) {
	longName := strings.Repeat("A", 95)
	mp := MapProjectSummary(Project{
		Key:         "OPS",
		Name:        longName,
		Description: "  Team board  ",
		Archived:    true,
		Lead:        &User{AccountID: "u1", DisplayName: "Dana"},
	})
	if mp.Visibility != "private" {
		t.Fatalf("visibility = %q, want private", mp.Visibility)
	}
	if len([]rune(mp.Name)) != MaxProjectNameRunes {
		t.Fatalf("name len = %d, want %d", len([]rune(mp.Name)), MaxProjectNameRunes)
	}
	if mp.Description != "Team board" || !mp.Archived || !mp.HasLead || mp.LeadName != "Dana" {
		t.Fatalf("unexpected project summary: %+v", mp)
	}
}

func TestMapIssueTypeLevel(t *testing.T) {
	epic := IssueType{ID: "100", Name: "Epic", HierarchyLevel: 1}
	initType := IssueType{ID: "101", Name: "Initiative", HierarchyLevel: 2}
	story := IssueType{ID: "102", Name: "Story", HierarchyLevel: 0}
	sub := IssueType{ID: "103", Name: "Sub-task", Subtask: true, HierarchyLevel: -1}
	namedEpic := IssueType{ID: "104", Name: "Epic", HierarchyLevel: 0}
	linkedFeature := IssueType{ID: "105", Name: "Feature", HierarchyLevel: 0}

	if got := MapIssueTypeLevel(KindCloud, epic, nil); got != TypeLevelEpic {
		t.Errorf("cloud epic = %q", got)
	}
	if got := MapIssueTypeLevel(KindCloud, initType, nil); got != TypeLevelEpic {
		t.Errorf("cloud hierarchy 2 = %q", got)
	}
	if got := MapIssueTypeLevel(KindCloud, story, nil); got != TypeLevelStandard {
		t.Errorf("cloud story = %q", got)
	}
	if got := MapIssueTypeLevel(KindCloud, sub, nil); got != TypeLevelSubtask {
		t.Errorf("cloud subtask = %q", got)
	}
	// Self-hosted: only types targeted by epic links become epic.
	epicIDs := map[string]bool{"105": true}
	if got := MapIssueTypeLevel(KindServer, namedEpic, epicIDs); got != TypeLevelStandard {
		t.Errorf("server unlinked Epic = %q, want standard", got)
	}
	if got := MapIssueTypeLevel(KindServer, linkedFeature, epicIDs); got != TypeLevelEpic {
		t.Errorf("server linked Feature = %q, want epic", got)
	}
	if got := MapIssueTypeLevel(KindServer, sub, map[string]bool{"103": true}); got != TypeLevelSubtask {
		t.Errorf("server subtask = %q, want subtask", got)
	}
}

func TestMapStatusCategoryAndEnsureOpenDone(t *testing.T) {
	cases := []struct {
		st      Status
		wantCat string
		wantOK  bool
	}{
		{Status{Name: "Backlog", StatusCategory: StatusCategory{Key: "new"}}, StatusCategoryBacklog, true},
		{Status{Name: "backlog", StatusCategory: StatusCategory{Key: "indeterminate"}}, StatusCategoryBacklog, true},
		{Status{Name: "Open", StatusCategory: StatusCategory{Key: "new"}}, StatusCategoryTodo, true},
		{Status{Name: "In Review", StatusCategory: StatusCategory{Key: "indeterminate"}}, StatusCategoryInProgress, true},
		{Status{Name: "Shipped", StatusCategory: StatusCategory{Key: "done"}}, StatusCategoryDone, true},
		{Status{Name: "Custom", StatusCategory: StatusCategory{Key: "weird"}}, StatusCategoryTodo, false},
	}
	for _, tc := range cases {
		cat, ok := MapStatusCategory(tc.st)
		if cat != tc.wantCat || ok != tc.wantOK {
			t.Errorf("MapStatusCategory(%+v) = (%q, %v), want (%q, %v)", tc.st, cat, ok, tc.wantCat, tc.wantOK)
		}
	}

	onlyDone := []MappedStatus{{ID: "1", Name: "Done", KuraName: "Done", Category: StatusCategoryDone}}
	out, added := EnsureOpenAndDoneStatuses(onlyDone)
	if !slices.Equal(added, []string{"Todo"}) || len(out) != 2 || out[1].Category != StatusCategoryTodo || !out[1].Added {
		t.Fatalf("onlyDone got out=%+v added=%v", out, added)
	}
	onlyOpen := []MappedStatus{{ID: "1", Name: "Open", KuraName: "Open", Category: StatusCategoryTodo}}
	out, added = EnsureOpenAndDoneStatuses(onlyOpen)
	if !slices.Equal(added, []string{"Done"}) || len(out) != 2 || out[1].Category != StatusCategoryDone || !out[1].Added {
		t.Fatalf("onlyOpen got out=%+v added=%v", out, added)
	}
	both := []MappedStatus{
		{ID: "1", Name: "Todo", KuraName: "Todo", Category: StatusCategoryTodo},
		{ID: "2", Name: "Done", KuraName: "Done", Category: StatusCategoryDone},
	}
	out, added = EnsureOpenAndDoneStatuses(both)
	if len(added) != 0 || len(out) != 2 {
		t.Fatalf("both got out=%+v added=%v", out, added)
	}
}

func TestMapPriorityAndMerges(t *testing.T) {
	cases := []struct {
		name  string
		want  string
		known bool
	}{
		{"Highest", PriorityUrgent, true},
		{"Blocker", PriorityUrgent, true},
		{"Critical", PriorityUrgent, true},
		{"High", PriorityHigh, true},
		{"Major", PriorityMedium, true},
		{"Medium", PriorityMedium, true},
		{"Low", PriorityLow, true},
		{"Lowest", PriorityLow, true},
		{"Minor", PriorityLow, true},
		{"Trivial", PriorityLow, true},
		{"Unheard", PriorityNone, false},
		{"", PriorityNone, false},
	}
	var mapped []MappedPriority
	for _, tc := range cases {
		got, known := MapPriority(tc.name)
		if got != tc.want || known != tc.known {
			t.Errorf("MapPriority(%q) = (%q, %v), want (%q, %v)", tc.name, got, known, tc.want, tc.known)
		}
		mapped = append(mapped, MappedPriority{Name: tc.name, Priority: got, Known: known})
	}
	merges := FindPriorityMerges(mapped)
	if len(merges) != 3 {
		t.Fatalf("expected 3 priority merges (urgent, medium, low), got %+v", merges)
	}
	if merges[0].Priority != PriorityUrgent || !slices.Equal(merges[0].Names, []string{"Blocker", "Critical", "Highest"}) {
		t.Fatalf("unexpected urgent merge: %+v", merges[0])
	}
	if merges[1].Priority != PriorityMedium || !slices.Equal(merges[1].Names, []string{"Major", "Medium"}) {
		t.Fatalf("unexpected medium merge: %+v", merges[1])
	}
	if merges[2].Priority != PriorityLow || !slices.Equal(merges[2].Names, []string{"Low", "Lowest", "Minor", "Trivial"}) {
		t.Fatalf("unexpected low merge: %+v", merges[2])
	}
}

func TestMapResolution(t *testing.T) {
	val, ts, dropped := MapResolution("Fixed", "2026-03-10T12:00:00.000+0000", StatusCategoryDone)
	if val != "Fixed" || ts == nil || dropped {
		t.Fatalf("done resolution failed: val=%q ts=%v dropped=%v", val, ts, dropped)
	}
	val, ts, dropped = MapResolution("Won't Do", "2026-03-10T12:00:00.000+0000", StatusCategoryInProgress)
	if val != "Won't Do" || ts != nil || !dropped {
		t.Fatalf("non-done resolution should drop date: val=%q ts=%v dropped=%v", val, ts, dropped)
	}
}

func TestMapVersion(t *testing.T) {
	planned := MapVersion(Version{ID: "1", Name: "1.0", Description: "First", ReleaseDate: "2026-05-01"})
	if planned.State != ReleaseStatePlanned || planned.ReleaseDate == nil || *planned.ReleaseDate != "2026-05-01" {
		t.Fatalf("unexpected planned release: %+v", planned)
	}
	released := MapVersion(Version{ID: "2", Name: "0.9", Released: true})
	if released.State != ReleaseStateReleased {
		t.Fatalf("expected released, got %+v", released)
	}
	archived := MapVersion(Version{ID: "3", Name: "0.1", Released: true, Archived: true})
	if archived.State != ReleaseStateArchived {
		t.Fatalf("expected archived, got %+v", archived)
	}
}

func TestMapSprintsAndChoice(t *testing.T) {
	s1 := MapSprint(Sprint{ID: 1, Name: "S1", State: "closed", StartDate: "2026-01-01T00:00:00Z", EndDate: "2026-01-14T00:00:00Z", CompleteDate: "2026-01-14T12:00:00Z"})
	s2 := MapSprint(Sprint{ID: 2, Name: "S2", State: "closed", StartDate: "2026-01-15T00:00:00Z", EndDate: "2026-01-28T00:00:00Z", CompleteDate: "2026-01-28T12:00:00Z"})
	s3 := MapSprint(Sprint{ID: 3, Name: "S3", State: "active", ActivatedDate: "2026-02-01T09:00:00Z"})
	s4 := MapSprint(Sprint{ID: 4, Name: "S4", State: "active", ActivatedDate: "2026-02-10T09:00:00Z"})
	s5 := MapSprint(Sprint{ID: 5, Name: "S5", State: "future"})

	if s5.State != SprintStatePlanned {
		t.Fatalf("future sprint state = %q, want planned", s5.State)
	}
	resolved, demoted := ResolveActiveSprints([]MappedSprint{s1, s2, s3, s4, s5})
	if !slices.Equal(demoted, []int64{3}) {
		t.Fatalf("demoted = %v, want [3]", demoted)
	}
	byID := map[int64]MappedSprint{}
	for _, sp := range resolved {
		byID[sp.ID] = sp
	}
	if byID[4].State != SprintStateActive || byID[3].State != SprintStatePlanned || !byID[3].Demoted {
		t.Fatalf("unexpected active sprint resolution: s3=%+v s4=%+v", byID[3], byID[4])
	}

	chosen, earlier := ChooseIssueSprint([]int64{1, 2, 3, 4}, byID)
	if chosen != 4 || len(earlier) != 3 {
		t.Fatalf("expected active s4 chosen, got %d earlier=%v", chosen, earlier)
	}
	chosen, earlier = ChooseIssueSprint([]int64{1, 2}, byID)
	if chosen != 2 || !slices.Equal(earlier, []int64{1}) {
		t.Fatalf("expected latest closed s2 chosen, got %d earlier=%v", chosen, earlier)
	}
	// Undated future sprint beats every closed sprint; active still beats future.
	chosen, earlier = ChooseIssueSprint([]int64{1, 2, 5}, byID)
	if chosen != 5 || len(earlier) != 2 {
		t.Fatalf("expected undated future s5 over closed sprints, got %d earlier=%v", chosen, earlier)
	}
	chosen, earlier = ChooseIssueSprint([]int64{5, 4}, byID)
	if chosen != 4 || !slices.Equal(earlier, []int64{5}) {
		t.Fatalf("expected active s4 over future s5, got %d earlier=%v", chosen, earlier)
	}
}

func TestMapCustomFieldKindsAndSpecialFields(t *testing.T) {
	fields := []Field{
		{ID: "cf_sprint", Name: "Sprint", Custom: true, Schema: FieldSchema{Custom: CustomSchemaSprint}},
		{ID: "cf_epic", Name: "Epic Link", Custom: true, Schema: FieldSchema{Custom: CustomSchemaEpicLink}},
		{ID: "cf_rank", Name: "Rank", Custom: true, Schema: FieldSchema{Custom: CustomSchemaRank}},
		{ID: "cf_pts", Name: "Story Points", Custom: true, Schema: FieldSchema{Type: "number", Custom: CustomSchemaFloat}},
		{ID: "cf_start", Name: "Start date", Custom: true, Schema: FieldSchema{Type: "date", Custom: CustomSchemaDatePicker}},
		{ID: "cf_txt", Name: "Note", Custom: true, Schema: FieldSchema{Type: "string", Custom: CustomSchemaText}},
		{ID: "cf_area", Name: "Details", Custom: true, Schema: FieldSchema{Type: "string", Custom: CustomSchemaTextArea}},
		{ID: "cf_url", Name: "Docs URL", Custom: true, Schema: FieldSchema{Type: "string", Custom: CustomSchemaURL}},
		{ID: "cf_sel", Name: "Env", Custom: true, Schema: FieldSchema{Type: "option", Custom: CustomSchemaSelect}},
		{ID: "cf_multi", Name: "Tags", Custom: true, Schema: FieldSchema{Type: "array", Items: "option", Custom: CustomSchemaMultiCheckbox}},
		{ID: "cf_user", Name: "Reviewer", Custom: true, Schema: FieldSchema{Type: "user", Custom: CustomSchemaUserPicker}},
		{ID: "cf_users", Name: "Approvers", Custom: true, Schema: FieldSchema{Type: "array", Items: "user", Custom: CustomSchemaMultiUserPicker}},
		{ID: "cf_dt", Name: "When", Custom: true, Schema: FieldSchema{Type: "datetime", Custom: CustomSchemaDateTime}},
		{ID: "cf_casc", Name: "Area", Custom: true, Schema: FieldSchema{Type: "option-with-child", Custom: CustomSchemaCascadingSelect}},
		{ID: "cf_grp", Name: "Group", Custom: true, Schema: FieldSchema{Type: "group", Custom: "com.atlassian.jira.plugin.system.customfieldtypes:grouppicker"}},
	}
	sf := FindSpecialFields(fields)
	if sf.SprintFieldID != "cf_sprint" || sf.EpicLinkFieldID != "cf_epic" || sf.RankFieldID != "cf_rank" ||
		sf.PointsFieldID != "cf_pts" || sf.StartDateFieldID != "cf_start" {
		t.Fatalf("unexpected special fields: %+v", sf)
	}

	want := map[string]struct {
		typ, mode string
		ok        bool
	}{
		"cf_txt":   {"text", FieldModeDirect, true},
		"cf_area":  {"text", FieldModeDirect, true},
		"cf_pts":   {"number", FieldModeDirect, true},
		"cf_start": {"date", FieldModeDirect, true},
		"cf_url":   {"url", FieldModeDirect, true},
		"cf_sel":   {"select", FieldModeDirect, true},
		"cf_multi": {"multi_select", FieldModeDirect, true},
		"cf_user":  {"text", FieldModeAsText, true},
		"cf_users": {"text", FieldModeAsText, true},
		"cf_dt":    {"text", FieldModeAsText, true},
		"cf_casc":  {"text", FieldModeAsText, true},
		"cf_grp":   {"", FieldModeUnsupported, false},
	}
	for _, f := range fields {
		w, check := want[f.ID]
		if !check {
			continue
		}
		typ, mode, ok := MapCustomFieldKind(f)
		if typ != w.typ || mode != w.mode || ok != w.ok {
			t.Errorf("MapCustomFieldKind(%s) = (%q, %q, %v), want (%q, %q, %v)", f.ID, typ, mode, ok, w.typ, w.mode, w.ok)
		}
	}

	// Text above 5,000 bytes sets overflow=true.
	long := json.RawMessage(`"` + strings.Repeat("x", MaxFieldTextBytes+1) + `"`)
	empty, overflow, _, _ := ExtractCustomFieldValue(KindServer, fields[6], FieldModeDirect, long)
	if empty || !overflow {
		t.Fatalf("expected overflow=true for >5000 byte text, got empty=%v overflow=%v", empty, overflow)
	}
}

func TestMapIssueLinkAndRemoteLink(t *testing.T) {
	blkOut, ok := MapIssueLink("OPS-1", IssueLink{
		Type:         IssueLinkType{Name: "Blocks", Outward: "blocks", Inward: "is blocked by"},
		OutwardIssue: &LinkedIssue{Key: "OPS-2"},
	})
	if !ok || blkOut.Kind != LinkKindBlocks || blkOut.SourceKey != "OPS-1" || blkOut.TargetKey != "OPS-2" || blkOut.CrossProject {
		t.Fatalf("unexpected outward blocks link: %+v ok=%v", blkOut, ok)
	}
	blkIn, ok := MapIssueLink("OPS-2", IssueLink{
		Type:        IssueLinkType{Name: "Blocks", Outward: "blocks", Inward: "is blocked by"},
		InwardIssue: &LinkedIssue{Key: "OPS-1"},
	})
	if !ok || blkIn.Kind != LinkKindBlocks || blkIn.SourceKey != "OPS-1" || blkIn.TargetKey != "OPS-2" {
		t.Fatalf("unexpected inward blocks link: %+v ok=%v", blkIn, ok)
	}
	dupIn, ok := MapIssueLink("OPS-5", IssueLink{
		Type:        IssueLinkType{Name: "Duplicate", Outward: "duplicates", Inward: "is duplicated by"},
		InwardIssue: &LinkedIssue{Key: "OTHER-9"},
	})
	if !ok || dupIn.Kind != LinkKindDuplicates || dupIn.SourceKey != "OTHER-9" || dupIn.TargetKey != "OPS-5" || !dupIn.CrossProject {
		t.Fatalf("unexpected cross-project dup link: %+v ok=%v", dupIn, ok)
	}
	rel, ok := MapIssueLink("OPS-1", IssueLink{
		Type:         IssueLinkType{Name: "Cloners", Outward: "clones", Inward: "is cloned by"},
		OutwardIssue: &LinkedIssue{Key: "OPS-3"},
	})
	if !ok || rel.Kind != LinkKindRelates || rel.OriginalName != "Cloners" {
		t.Fatalf("unexpected relates fallback: %+v ok=%v", rel, ok)
	}
	// Passive outward labels invert source and target from both ends.
	revBlk := IssueLinkType{Name: "Blockers", Outward: "is blocked by", Inward: "blocks"}
	rb1, ok := MapIssueLink("OPS-2", IssueLink{Type: revBlk, OutwardIssue: &LinkedIssue{Key: "OPS-1"}})
	if !ok || rb1.Kind != LinkKindBlocks || rb1.SourceKey != "OPS-1" || rb1.TargetKey != "OPS-2" {
		t.Fatalf("reversed outward blocks link wrong: %+v ok=%v", rb1, ok)
	}
	rb2, ok := MapIssueLink("OPS-1", IssueLink{Type: revBlk, InwardIssue: &LinkedIssue{Key: "OPS-2"}})
	if !ok || rb2.Kind != LinkKindBlocks || rb2.SourceKey != "OPS-1" || rb2.TargetKey != "OPS-2" {
		t.Fatalf("reversed inward blocks link wrong: %+v ok=%v", rb2, ok)
	}
	revDup := IssueLinkType{Name: "Dup", Outward: "is duplicated by", Inward: "duplicates"}
	rd1, ok := MapIssueLink("OPS-2", IssueLink{Type: revDup, OutwardIssue: &LinkedIssue{Key: "OPS-1"}})
	if !ok || rd1.Kind != LinkKindDuplicates || rd1.SourceKey != "OPS-1" || rd1.TargetKey != "OPS-2" {
		t.Fatalf("reversed outward duplicates link wrong: %+v ok=%v", rd1, ok)
	}
	rd2, ok := MapIssueLink("OPS-1", IssueLink{Type: revDup, InwardIssue: &LinkedIssue{Key: "OPS-2"}})
	if !ok || rd2.Kind != LinkKindDuplicates || rd2.SourceKey != "OPS-1" || rd2.TargetKey != "OPS-2" {
		t.Fatalf("reversed inward duplicates link wrong: %+v ok=%v", rd2, ok)
	}

	if ok, _ := MapRemoteLink(RemoteLink{Object: RemoteObject{URL: "https://example.com/doc"}}); !ok {
		t.Fatal("https remote link should be allowed")
	}
	if ok, _ := MapRemoteLink(RemoteLink{Object: RemoteObject{URL: "http://example.com/doc"}}); !ok {
		t.Fatal("http remote link should be allowed")
	}
	if ok, reason := MapRemoteLink(RemoteLink{Object: RemoteObject{URL: "javascript:alert(1)"}}); ok || reason != "unsupported_scheme" {
		t.Fatalf("javascript remote link should be dropped: ok=%v reason=%q", ok, reason)
	}
	if ok, reason := MapRemoteLink(RemoteLink{Object: RemoteObject{URL: "https://example.com/" + strings.Repeat("a", MaxURLBytes)}}); ok || reason != "url_too_long" {
		t.Fatalf("oversized remote link should be dropped: ok=%v reason=%q", ok, reason)
	}
}

func TestIsMaskedEmail(t *testing.T) {
	cases := []struct {
		raw   string
		email string
		state string
	}{
		{"", "", EmailStateMissing},
		{"   ", "", EmailStateMissing},
		{"Dana@Example.COM", "dana@example.com", EmailStatePresent},
		{"dana at example dot com", "", EmailStateMasked},
		{"d***@example.com", "", EmailStateMasked},
		{"***@***", "", EmailStateMasked},
		{"d•••@example.com", "", EmailStateMasked},
		{"not-an-email", "", EmailStateMasked},
		{"Dana <dana@example.com>", "", EmailStateMasked},
	}
	for _, tc := range cases {
		em, state := IsMaskedEmail(tc.raw)
		if em != tc.email || state != tc.state {
			t.Errorf("IsMaskedEmail(%q) = (%q, %q), want (%q, %q)", tc.raw, em, state, tc.email, tc.state)
		}
	}
}

func TestRestrictedIssueAndAttachments(t *testing.T) {
	if !IsRestrictedIssue(map[string]json.RawMessage{"security": json.RawMessage(`{"id":"10000","name":"Private"}`)}) {
		t.Fatal("expected non-empty security object to mark restricted issue")
	}
	if IsRestrictedIssue(map[string]json.RawMessage{"security": json.RawMessage(`null`)}) {
		t.Fatal("null security should not be restricted")
	}
	if IsRestrictedIssue(map[string]json.RawMessage{"security": json.RawMessage(`{}`)}) {
		t.Fatal("empty security object should not be restricted")
	}

	atts := []Attachment{
		{ID: "1", Filename: "secret-only.pdf", Size: 500},
		{ID: "2", Filename: "shared.png", Size: 200},
		{ID: "3", Filename: "unreferenced.txt", Size: 100},
	}
	vis := []TextFileRef{{ID: "2", Name: "shared.png"}}
	res := []TextFileRef{{ID: "1", Name: "secret-only.pdf"}, {ID: "2", Name: "shared.png"}}
	kept, dropped, unmatched := FindRestrictedOnlyAttachments(atts, vis, res)
	if len(dropped) != 1 || dropped[0].ID != "1" || unmatched != 0 {
		t.Fatalf("expected only attachment 1 dropped (unmatched=0), got dropped=%+v unmatched=%d", dropped, unmatched)
	}
	if len(kept) != 2 || kept[0].ID != "2" || kept[1].ID != "3" {
		t.Fatalf("expected attachments 2 and 3 kept, got %+v", kept)
	}

	// Colliding filenames: matched attachment IDs decide over names.
	colliding := []Attachment{
		{ID: "5", Filename: "image.png", Size: 100},
		{ID: "6", Filename: "image.png", Size: 200},
	}
	kept, dropped, unmatched = FindRestrictedOnlyAttachments(
		colliding,
		[]TextFileRef{{ID: "6", Name: "image.png"}},
		[]TextFileRef{{ID: "5", Name: "image.png"}},
	)
	if len(dropped) != 1 || dropped[0].ID != "5" || len(kept) != 1 || kept[0].ID != "6" || unmatched != 0 {
		t.Fatalf("colliding ID match failed: kept=%+v dropped=%+v unmatched=%d", kept, dropped, unmatched)
	}
	// Restricted ID match against ambiguous visible name-only match drops the restricted file.
	kept, dropped, unmatched = FindRestrictedOnlyAttachments(
		colliding,
		[]TextFileRef{{ID: "uuid-vis", Name: "image.png"}},
		[]TextFileRef{{ID: "5", Name: "image.png"}},
	)
	if len(dropped) != 1 || dropped[0].ID != "5" || len(kept) != 1 || kept[0].ID != "6" || unmatched != 0 {
		t.Fatalf("ambiguous visible name should not keep restricted ID 5: kept=%+v dropped=%+v unmatched=%d", kept, dropped, unmatched)
	}
	// Colliding filenames with UUID references on both sides: neither is proven visible by ID,
	// so both are dropped and counted as unmatched.
	kept, dropped, unmatched = FindRestrictedOnlyAttachments(
		colliding,
		[]TextFileRef{{ID: "uuid-a", Name: "image.png"}},
		[]TextFileRef{{ID: "uuid-b", Name: "image.png"}},
	)
	if len(kept) != 0 || len(dropped) != 2 || unmatched != 2 {
		t.Fatalf("colliding UUID refs on both sides should drop both (unmatched=2): kept=%+v dropped=%+v unmatched=%d", kept, dropped, unmatched)
	}
	// Colliding filenames with visible UUID+alt and restricted UUID without alt:
	// shared visible name does not prove visibility, so both are dropped and counted as unmatched.
	kept, dropped, unmatched = FindRestrictedOnlyAttachments(
		colliding,
		[]TextFileRef{{ID: "uuid-a", Name: "image.png"}},
		[]TextFileRef{{ID: "uuid-b", Name: "uuid-b"}},
	)
	if len(kept) != 0 || len(dropped) != 2 || unmatched != 2 {
		t.Fatalf("colliding visible UUID+alt with unmatched restricted UUID should drop both (unmatched=2): kept=%+v dropped=%+v unmatched=%d", kept, dropped, unmatched)
	}
	// Colliding filenames where visible matches one attachment by ID and restricted matches by name only:
	// the ID-matched file stays kept while the other is dropped and counted as unmatched.
	kept, dropped, unmatched = FindRestrictedOnlyAttachments(
		colliding,
		[]TextFileRef{{ID: "6", Name: "image.png"}},
		[]TextFileRef{{ID: "uuid-b", Name: "image.png"}},
	)
	if len(kept) != 1 || kept[0].ID != "6" || len(dropped) != 1 || dropped[0].ID != "5" || unmatched != 1 {
		t.Fatalf("colliding visible ID with restricted UUID+alt failed: kept=%+v dropped=%+v unmatched=%d", kept, dropped, unmatched)
	}
	// Restricted ID match against unique visible name match (Cloud alt + UUID) keeps the shared file.
	unique := []Attachment{{ID: "5", Filename: "shared.png", Size: 100}}
	kept, dropped, unmatched = FindRestrictedOnlyAttachments(
		unique,
		[]TextFileRef{{ID: "uuid-vis", Name: "shared.png"}},
		[]TextFileRef{{ID: "5", Name: "shared.png"}},
	)
	if len(kept) != 1 || len(dropped) != 0 || unmatched != 0 {
		t.Fatalf("unique visible name should keep shared file: kept=%+v dropped=%+v unmatched=%d", kept, dropped, unmatched)
	}
	// Single file used by both sides with UUID references stays kept.
	kept, dropped, unmatched = FindRestrictedOnlyAttachments(
		unique,
		[]TextFileRef{{ID: "uuid-a", Name: "shared.png"}},
		[]TextFileRef{{ID: "uuid-b", Name: "shared.png"}},
	)
	if len(kept) != 1 || len(dropped) != 0 || unmatched != 0 {
		t.Fatalf("single unique file used by both sides via UUID should stay kept: kept=%+v dropped=%+v unmatched=%d", kept, dropped, unmatched)
	}

	// Unmatched restricted media ref (e.g. Cloud media UUID with no alt) drops unreferenced files.
	mixed := []Attachment{
		{ID: "10", Filename: "secret.pdf", Size: 300},
		{ID: "11", Filename: "visible.png", Size: 200},
	}
	kept, dropped, unmatched = FindRestrictedOnlyAttachments(
		mixed,
		[]TextFileRef{{ID: "uuid-vis", Name: "visible.png"}, {ID: "ext", URL: "https://example.com/a.png", External: true}},
		[]TextFileRef{{ID: "de020006-11ee-4c15-bb4e-b3ca56f1019a", Name: "de020006-11ee-4c15-bb4e-b3ca56f1019a"}},
	)
	if len(kept) != 1 || kept[0].ID != "11" || len(dropped) != 1 || dropped[0].ID != "10" || unmatched != 1 {
		t.Fatalf("unmatched restricted ref should drop unreferenced file: kept=%+v dropped=%+v unmatched=%d", kept, dropped, unmatched)
	}
	// External restricted refs never trigger unmatched dropping.
	kept, dropped, unmatched = FindRestrictedOnlyAttachments(
		mixed,
		nil,
		[]TextFileRef{{URL: "https://example.com/x.png", External: true}},
	)
	if len(kept) != 2 || len(dropped) != 0 || unmatched != 0 {
		t.Fatalf("external restricted ref should be ignored: kept=%+v dropped=%+v unmatched=%d", kept, dropped, unmatched)
	}
}

func TestUniqueFieldNames(t *testing.T) {
	fields := []MappedCustomField{
		{ID: "1", Name: "Components", Mode: FieldModeDirect},
		{ID: "2", Name: "Team", Mode: FieldModeDirect},
		{ID: "3", Name: "Team", Mode: FieldModeDirect},
		{ID: "4", Name: "Ignored", Mode: FieldModeUnsupported},
	}
	out := UniqueFieldNames(fields, ReservedCompFld, ReservedResFld)
	if out[0].KuraName != "Components (2)" || out[1].KuraName != "Team" || out[2].KuraName != "Team (2)" || out[3].KuraName != "" {
		t.Fatalf("unexpected unique field names: %+v", out)
	}

	prefix40 := strings.Repeat("T", MaxTypeNameRunes)
	types := UniqueTypeNames([]MappedIssueType{
		{ID: "1", Name: prefix40 + " Alpha"},
		{ID: "2", Name: prefix40 + " Beta"},
	})
	if types[0].KuraName == types[1].KuraName || !types[0].Truncated || !types[1].Truncated || len([]rune(types[1].KuraName)) > MaxTypeNameRunes {
		t.Fatalf("type names did not stay unique/clamped: %+v", types)
	}
	statuses := UniqueStatusNames([]MappedStatus{
		{ID: "1", Name: prefix40 + " One"},
		{ID: "2", Name: prefix40 + " Two"},
	})
	if statuses[0].KuraName == statuses[1].KuraName || !statuses[0].NameTruncated || !statuses[1].NameTruncated || len([]rune(statuses[1].KuraName)) > MaxStatusNameRunes {
		t.Fatalf("status names did not stay unique/clamped: %+v", statuses)
	}
	prefix80 := strings.Repeat("R", MaxReleaseNameRunes)
	releases := UniqueReleaseNames([]MappedRelease{
		MapVersion(Version{ID: "1", Name: prefix80 + " A"}),
		MapVersion(Version{ID: "2", Name: prefix80 + " B"}),
	})
	if releases[0].Name == releases[1].Name || !releases[0].Truncated || !releases[1].Truncated || len([]rune(releases[1].Name)) > MaxReleaseNameRunes {
		t.Fatalf("release names did not stay unique/clamped: %+v", releases)
	}
}

// Names that are alike after the cut get the lowest free number, also where a longer number
// leaves less of the name. A cost that grows with the square would not end at this size.
func TestUniqueNamesOfManyAlikeNames(t *testing.T) {
	const n = 100_000
	long := strings.Repeat("x", MaxReleaseNameRunes)
	releases := []MappedRelease{{Name: long[:76] + " (3)"}}
	for range n {
		releases = append(releases, MappedRelease{Name: long + " tail"})
	}
	got := UniqueReleaseNames(releases)
	for i, want := range map[int]string{
		1: long, 2: long[:76] + " (2)", 3: long[:76] + " (4)", 8: long[:76] + " (9)",
		9: long[:75] + " (10)", n: long[:71] + " (100001)",
	} {
		if got[i].Name != want {
			t.Errorf("name %d is %q, want %q", i, got[i].Name, want)
		}
	}
}
