package runner

import (
	"context"
	"runtime"
	"testing"
)

func TestBrowserConfigAndSlotQueue(t *testing.T) {
	t.Setenv("KURA_BROWSERS", "")
	var cfg Config
	if got := cfg.maxBrowsers(); got != 2 {
		t.Fatalf("expected default maxBrowsers 2, got %d", got)
	}
	zero := 0
	cfg.Browsers = &zero
	if got := cfg.maxBrowsers(); got != 0 {
		t.Fatalf("expected config maxBrowsers 0, got %d", got)
	}
	t.Setenv("KURA_BROWSERS", "0")
	cfg.Browsers = nil
	if got := cfg.maxBrowsers(); got != 0 {
		t.Fatalf("expected env KURA_BROWSERS=0, got %d", got)
	}
	t.Setenv("KURA_BROWSERS", "99")
	if got := cfg.maxBrowsers(); got != 8 {
		t.Fatalf("expected clamped maxBrowsers 8, got %d", got)
	}

	bm := newTestBuildManager(t, 1)
	bm.ready = true
	bm.browserReady = true
	bm.maxBrowsers = 2
	job := Job{
		ID:      "j1",
		Reason:  "assigned",
		Repo:    &JobRepo{Name: "r"},
		Project: JobProject{Build: true, Browser: true},
	}
	if !bm.browserEnabled(job) {
		t.Fatal("expected browser enabled")
	}
	job.Reason = "review"
	if bm.browserEnabled(job) {
		t.Fatal("expected browser disabled for review jobs")
	}
	job.Reason = "assigned"
	bm.browserReady = false
	if bm.browserEnabled(job) {
		t.Fatal("expected browser disabled when builder lacks Chromium")
	}
	bm.browserReady = true
	bm.maxBrowsers = 0
	if bm.browserEnabled(job) {
		t.Fatal("expected browser disabled when KURA_BROWSERS=0")
	}

	// Slot cap: 2 active slots succeed immediately; 3rd waits until one releases.
	bm.maxBrowsers = 2
	if err := bm.acquireBrowserSlot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := bm.acquireBrowserSlot(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := bm.acquireBrowserSlot(waitCtx); err == nil {
		t.Fatal("expected 3rd slot wait to respect canceled context")
	}
	acquired := make(chan error, 1)
	go func() {
		acquired <- bm.acquireBrowserSlot(t.Context())
	}()
	// Wait until the waiter goroutine is queued.
	for {
		bm.mu.Lock()
		n := len(bm.browserWait)
		bm.mu.Unlock()
		if n == 1 {
			break
		}
		runtime.Gosched()
	}
	bm.releaseBrowserSlot()
	if err := <-acquired; err != nil {
		t.Fatalf("expected waiter to acquire slot after release: %v", err)
	}
	bm.releaseBrowserSlot()
	bm.releaseBrowserSlot()
}

func TestBrowserShowRejectsBadShots(t *testing.T) {
	bm := newTestBuildManager(t, 1)
	bm.ready = true
	bm.browserReady = true
	bm.maxBrowsers = 2
	reg := &buildJobReg{
		job: Job{
			ID:      "j1",
			Reason:  "assigned",
			Repo:    &JobRepo{Name: "r"},
			Project: JobProject{ID: "p1", Key: "P", Build: true, Browser: true},
		},
		jobDir: t.TempDir(),
	}
	if resp := bm.browserShowForJob(reg, nil, "hi"); resp.OK {
		t.Fatal("expected empty shots rejected")
	}
	if resp := bm.browserShowForJob(reg, []string{"s1", "s2", "s3"}, "hi"); resp.OK {
		t.Fatal("expected >2 shots rejected")
	}
	if resp := bm.browserShowForJob(reg, []string{"../secret"}, "hi"); resp.OK {
		t.Fatal("expected unknown/traversal shot_id rejected")
	}
	if resp := bm.browserOpenForJob(reg, "http://127.0.0.1:3000/", 1280, 800, "light"); resp.OK {
		t.Fatal("expected browser_open refused when no app is running")
	}
	reg.app = &jobAppState{port: 3000}
	if resp := bm.browserOpenForJob(reg, "file:///etc/passwd", 1280, 800, "light"); resp.OK {
		t.Fatal("expected file: refused")
	}
	if resp := bm.browserOpenForJob(reg, "http://127.0.0.1:9222/", 1280, 800, "light"); resp.OK {
		t.Fatal("expected wrong port refused")
	}
}
