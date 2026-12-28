package program

import "testing"

func TestUsageSnapshot(t *testing.T) {
	cs := &claudeSession{
		accumulatedUsage: map[usageKey]Usage{{model: "c-main"}: {Model: "c-main", Input: 10, CacheWrite: 5, CacheRead: 100, Output: 4}},
		pendingAssistant: map[string]Usage{"m1": {Model: "c-main", Input: 2, Output: 3}},
	}
	cu := cs.UsageSnapshot()
	if len(cu) != 1 || cu[0].Input != 12 || cu[0].CacheWrite != 5 || cu[0].CacheRead != 100 || cu[0].Output != 7 {
		t.Fatalf("unexpected claude UsageSnapshot: %+v", cu)
	}

	xs := &codexSession{
		usageByModel: map[usageKey]Usage{{model: "x-main"}: {Model: "x-main", Input: 20, CacheRead: 80, Output: 9}},
	}
	xu := xs.UsageSnapshot()
	if len(xu) != 1 || xu[0].Input != 20 || xu[0].Output != 9 {
		t.Fatalf("unexpected codex UsageSnapshot: %+v", xu)
	}

	as := &acpSession{
		usageByModel: map[usageKey]Usage{{model: "a-main"}: {Model: "a-main", Input: 7, Output: 3}},
	}
	au := as.UsageSnapshot()
	if len(au) != 1 || au[0].Input != 7 || au[0].Output != 3 {
		t.Fatalf("unexpected acp UsageSnapshot: %+v", au)
	}
}
