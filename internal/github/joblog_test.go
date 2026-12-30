package github

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExtractFailureLog_ServiceContainerTail(t *testing.T) {
	steps := []WorkflowJobStep{
		{Name: "Set up job", Status: "completed", Conclusion: "success", Number: 1, StartedAt: "2026-12-25T10:00:00Z", CompletedAt: "2026-12-25T10:00:02Z"},
		{Name: "Run tests", Status: "completed", Conclusion: "failure", Number: 2, StartedAt: "2026-12-25T10:00:03Z", CompletedAt: "2026-12-25T10:00:10Z"},
		{Name: "Stop containers", Status: "completed", Conclusion: "success", Number: 3, StartedAt: "2026-12-25T10:00:11Z", CompletedAt: "2026-12-25T10:00:30Z"},
	}
	var b strings.Builder
	b.WriteString("2026-12-25T10:00:00.1000000Z ##[group]Set up job\n")
	b.WriteString("2026-12-25T10:00:01.0000000Z Starting postgres service\n")
	b.WriteString("2026-12-25T10:00:03.1000000Z ##[group]Run go test ./...\n")
	b.WriteString("2026-12-25T10:00:05.0000000Z === RUN   TestOrderTotal\n")
	b.WriteString("2026-12-25T10:00:05.2000000Z --- FAIL: TestOrderTotal (0.12s)\n")
	b.WriteString("2026-12-25T10:00:05.2000000Z     order_test.go:42: got 10, want 12\n")
	b.WriteString("2026-12-25T10:00:05.5000000Z FAIL\texample.com/app\t0.500s\n")
	b.WriteString("2026-12-25T10:00:10.9000000Z ##[error]Process completed with exit code 1.\n")
	b.WriteString("2026-12-25T10:00:11.1000000Z ##[group]Stop and remove container: postgres\n")
	// More than 16 KB of PostgreSQL service output after the failed step.
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&b, "2026-12-25T10:00:15.0000000Z postgres-1 | LOG: checkpoint complete number=%04d buffers=1024\n", i)
	}
	b.WriteString("2026-12-25T10:00:30.0000000Z Stop and remove container finished\n")

	got := ExtractFailureLog(b.String(), steps, 8*1024)
	if !strings.Contains(got, "=== Failed step: Run tests ===") {
		t.Fatalf("missing failed step header: %q", got)
	}
	if !strings.Contains(got, "--- FAIL: TestOrderTotal") || !strings.Contains(got, "order_test.go:42") {
		t.Fatalf("missing failed test details: %q", got)
	}
	if strings.Contains(got, "checkpoint complete") || strings.Contains(got, "Stop and remove container") {
		t.Fatalf("service container cleanup leaked into output: %q", got)
	}
	if len(got) > 8*1024 || !utf8.ValidString(got) {
		t.Fatalf("invalid size or utf-8: len=%d", len(got))
	}
}

func TestExtractFailureLog_EdgeCases(t *testing.T) {
	t.Run("error at beginning of long step", func(t *testing.T) {
		steps := []WorkflowJobStep{
			{Name: "Build", Status: "completed", Conclusion: "failure", Number: 1, StartedAt: "2026-12-25T10:00:00Z", CompletedAt: "2026-12-25T10:05:00Z"},
		}
		var b strings.Builder
		b.WriteString("2026-12-25T10:00:01.000Z panic: nil pointer dereference\n")
		b.WriteString("2026-12-25T10:00:01.100Z main.go:17 boom\n")
		for i := 0; i < 600; i++ {
			fmt.Fprintf(&b, "2026-12-25T10:02:00.000Z trailing line %04d padding padding padding padding\n", i)
		}
		b.WriteString("2026-12-25T10:05:00.100Z ##[error]Process completed with exit code 2.\n")

		got := ExtractFailureLog(b.String(), steps, 2048)
		if !strings.Contains(got, "panic: nil pointer dereference") {
			t.Fatalf("lost error at start of long step: %q", got)
		}
		if !strings.Contains(got, "exit code 2") {
			t.Fatalf("lost end of failed step: %q", got)
		}
		if len(got) > 2048 || !utf8.ValidString(got) {
			t.Fatalf("invalid size or utf-8: len=%d", len(got))
		}
	})

	t.Run("two failed steps", func(t *testing.T) {
		steps := []WorkflowJobStep{
			{Name: "Lint", Status: "completed", Conclusion: "failure", Number: 1, StartedAt: "2026-12-25T10:00:00Z", CompletedAt: "2026-12-25T10:00:05Z"},
			{Name: "Test", Status: "completed", Conclusion: "failure", Number: 2, StartedAt: "2026-12-25T10:00:06Z", CompletedAt: "2026-12-25T10:00:10Z"},
		}
		raw := strings.Join([]string{
			"2026-12-25T10:00:01.000Z error: unused variable x",
			"2026-12-25T10:00:07.000Z --- FAIL: TestSave (0.01s)",
		}, "\n")
		got := ExtractFailureLog(raw, steps, 4096)
		if !strings.Contains(got, "Lint") || !strings.Contains(got, "unused variable x") {
			t.Fatalf("missing first failed step: %q", got)
		}
		if !strings.Contains(got, "Test") || !strings.Contains(got, "TestSave") {
			t.Fatalf("missing second failed step: %q", got)
		}
	})

	t.Run("log without timestamps falls back to tail", func(t *testing.T) {
		steps := []WorkflowJobStep{
			{Name: "Test", Status: "completed", Conclusion: "failure", Number: 1, StartedAt: "2026-12-25T10:00:00Z", CompletedAt: "2026-12-25T10:00:10Z"},
		}
		raw := strings.Repeat("old-line\n", 100) + "TAIL-MARKER"
		got := ExtractFailureLog(raw, steps, 64)
		if !strings.Contains(got, "TAIL-MARKER") || len(got) > 64 {
			t.Fatalf("unexpected fallback tail: %q", got)
		}
	})

	t.Run("ansi colors stripped before matching", func(t *testing.T) {
		steps := []WorkflowJobStep{
			{Name: "Test", Status: "completed", Conclusion: "failure", Number: 1, StartedAt: "2026-12-25T10:00:00Z", CompletedAt: "2026-12-25T10:00:10Z"},
		}
		raw := "2026-12-25T10:00:02.000Z \x1b[31m--- FAIL:\x1b[0m TestColor (0.02s)\n" + strings.Repeat("2026-12-25T10:00:03.000Z ok line\n", 200)
		got := ExtractFailureLog(raw, steps, 512)
		if strings.Contains(got, "\x1b[") || !strings.Contains(got, "--- FAIL: TestColor") {
			t.Fatalf("colored failure not matched/cleaned: %q", got)
		}
	})

	t.Run("utf-8 boundary safety", func(t *testing.T) {
		steps := []WorkflowJobStep{
			{Name: "Test", Status: "completed", Conclusion: "failure", Number: 1, StartedAt: "2026-12-25T10:00:00Z", CompletedAt: "2026-12-25T10:00:10Z"},
		}
		raw := "2026-12-25T10:00:01.000Z error: " + strings.Repeat("ş", 200)
		got := ExtractFailureLog(raw, steps, 65)
		if len(got) > 65 || !utf8.ValidString(got) {
			t.Fatalf("cut mid-rune: len=%d valid=%v", len(got), utf8.ValidString(got))
		}
	})

	t.Run("stream stays bounded over 512KB", func(t *testing.T) {
		steps := []WorkflowJobStep{
			{Name: "Test", Status: "completed", Conclusion: "failure", Number: 1, StartedAt: "2026-12-25T10:00:00Z", CompletedAt: "2026-12-25T10:10:00Z"},
		}
		var b strings.Builder
		b.WriteString("2026-12-25T10:00:01.000Z --- FAIL: TestFirstInHugeLog (0.01s)\n")
		line := "2026-12-25T10:01:00.000Z " + strings.Repeat("x", 200) + "\n"
		for i := 0; i < 4000; i++ {
			b.WriteString(line)
		}
		b.WriteString("2026-12-25T10:09:59.000Z ##[error]final failure line\n")
		got := ExtractFailureLog(b.String(), steps, 4096)
		if !strings.Contains(got, "TestFirstInHugeLog") || !strings.Contains(got, "final failure line") {
			t.Fatalf("missing start error or tail in huge log: len=%d", len(got))
		}
		if len(got) > 4096 || !utf8.ValidString(got) {
			t.Fatalf("invalid huge log output: len=%d", len(got))
		}
	})

	t.Run("scrubs token and private key across cuts", func(t *testing.T) {
		token := "gh" + "s_" + strings.Repeat("Z9y8", 9)
		signed := "https://blob.example.test/out?sig=supersecretvalue"
		keyLine := "MIIEowIBAAKCAQEAsecretkeymaterial0123456789ABCDEF"
		scrub := func(s string) string {
			s = strings.ReplaceAll(s, token, "[redacted]")
			if strings.Contains(s, "sig=supersecretvalue") {
				s = strings.ReplaceAll(s, signed, "[redacted-url]")
			}
			return s
		}
		// Tail fallback cut lands after secret prefixes.
		rawTail := "prefix " + token + " mid " + signed + " " + strings.Repeat("end-", 10)
		gotTail, cut := ExtractFailureLogWithScrub(rawTail, nil, 48, scrub)
		if !cut {
			t.Fatalf("expected tail fallback truncated=true, got false")
		}
		for _, leaked := range []string{"Z9y8", "supersecretvalue"} {
			if strings.Contains(gotTail, leaked) {
				t.Fatalf("tail fallback leaked %q in %q", leaked, gotTail)
			}
		}

		// Multi-line private key block whose END line is missing (or cut off).
		steps := []WorkflowJobStep{
			{Name: "Deploy", Status: "completed", Conclusion: "failure", Number: 1, StartedAt: "2026-12-25T10:00:00Z", CompletedAt: "2026-12-25T10:00:10Z"},
		}
		rawKey := strings.Join([]string{
			"2026-12-25T10:00:01.000Z starting deploy",
			"2026-12-25T10:00:02.000Z " + "-----BEGIN RSA " + "PRIVATE KEY-----",
			"2026-12-25T10:00:02.100Z " + keyLine,
			"2026-12-25T10:00:02.200Z --- FAIL: TestAfterKeyShouldBeHiddenWithoutEnd",
		}, "\n")
		gotKey, _ := ExtractFailureLogWithScrub(rawKey, steps, 1024, scrub)
		if strings.Contains(gotKey, keyLine) || strings.Contains(gotKey, "BEGIN RSA PRIVATE KEY") {
			t.Fatalf("private key leaked across missing END line:\n%s", gotKey)
		}
		if !strings.Contains(gotKey, "[redacted]") {
			t.Fatalf("expected [redacted] marker for key block:\n%s", gotKey)
		}
	})

	t.Run("reports truncation for long lines and omitted middle lines", func(t *testing.T) {
		steps := []WorkflowJobStep{
			{Name: "Test", Status: "completed", Conclusion: "failure", Number: 1, StartedAt: "2026-12-25T10:00:00Z", CompletedAt: "2026-12-25T10:00:30Z"},
		}
		// Short complete step is not truncated.
		short := "2026-12-25T10:00:01.000Z --- FAIL: TestSmall (0.01s)\n2026-12-25T10:00:02.000Z FAIL\n"
		if _, cut := ExtractFailureLogWithScrub(short, steps, 4096, nil); cut {
			t.Fatal("complete short step must report truncated=false")
		}
		// Long line stops render well below maxBytes-128.
		longLine := "2026-12-25T10:00:05.000Z " + strings.Repeat("a", 300)
		rawLong := "2026-12-25T10:00:01.000Z --- FAIL: TestLong (0.01s)\n" + longLine + "\n" + "2026-12-25T10:00:10.000Z end line\n"
		gotLong, cutLong := ExtractFailureLogWithScrub(rawLong, steps, 320, nil)
		if !cutLong {
			t.Fatalf("expected truncated=true when long line dropped (len=%d/320):\n%s", len(gotLong), gotLong)
		}
		// Lines omitted between error lines and end of step report truncated=true.
		var mid strings.Builder
		mid.WriteString("2026-12-25T10:00:01.000Z --- FAIL: TestMid (0.01s)\n")
		for i := range 30 {
			fmt.Fprintf(&mid, "2026-12-25T10:00:10.000Z middle line %02d\n", i)
		}
		mid.WriteString("2026-12-25T10:00:25.000Z done\n")
		_, cutMid := ExtractFailureLogWithScrub(mid.String(), steps, 512, nil)
		if !cutMid {
			t.Fatal("expected truncated=true when middle lines omitted")
		}
	})
}
