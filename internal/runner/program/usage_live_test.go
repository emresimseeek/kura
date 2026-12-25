package program

import "testing"

func TestCurrentUsageSnapshots(t *testing.T) {
	cs := &claudeSession{
		lastModelUsage:   map[usageKey]Usage{{model: "c-main"}: {Model: "c-main", Input: 10, CacheWrite: 5, CacheRead: 100, Output: 4}},
		pendingAssistant: map[string]Usage{"m1": {Model: "c-main", Input: 2, Output: 3}},
	}
	cu := cs.CurrentUsage()
	if len(cu) != 1 || cu[0].Input != 12 || cu[0].CacheWrite != 5 || cu[0].CacheRead != 100 || cu[0].Output != 7 {
		t.Fatalf("unexpected claude CurrentUsage: %+v", cu)
	}

	xs := &codexSession{
		hasUsage:   true,
		totalUsage: Usage{Model: "x-main", Input: 20, CacheRead: 80, Output: 9},
	}
	xu := xs.CurrentUsage()
	if len(xu) != 1 || xu[0].Input != 20 || xu[0].Output != 9 {
		t.Fatalf("unexpected codex CurrentUsage: %+v", xu)
	}

	as := &acpSession{
		usageByModel: map[usageKey]Usage{{model: "a-main"}: {Model: "a-main", Input: 7, Output: 3}},
	}
	au := as.CurrentUsage()
	if len(au) != 1 || au[0].Input != 7 || au[0].Output != 3 {
		t.Fatalf("unexpected acp CurrentUsage: %+v", au)
	}
}
