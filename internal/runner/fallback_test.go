package runner

import (
	"strings"
	"testing"
	"time"
)

func TestTextJoinerRecentMessagesBoundedAndSurvivesTakeTurnText(t *testing.T) {
	red := newRedactor("kura_runner_secret_token_123456")
	tj := newTextJoiner(red, time.Second, func() time.Time { return time.Unix(100, 0) })

	tj.Add("assistant", "first turn summary with kura_runner_secret_token_123456", time.Unix(100, 0), false)
	_ = tj.TakeTurnText()

	long := strings.Repeat("a", maxLastMessagesBytes+200)
	tj.Add("assistant", long, time.Unix(101, 0), false)

	got := tj.RecentMessages()
	if len(got) > maxLastMessagesBytes {
		t.Fatalf("RecentMessages len=%d exceeds %d", len(got), maxLastMessagesBytes)
	}
	if strings.Contains(got, "kura_runner_secret_token_123456") {
		t.Fatalf("secret leaked in RecentMessages")
	}

	// Short follow-up keeps prior text tail when under 4 KB.
	tj2 := newTextJoiner(red, time.Second, func() time.Time { return time.Unix(100, 0) })
	tj2.Add("assistant", "step one done", time.Unix(100, 0), false)
	_ = tj2.TakeTurnText()
	tj2.Add("assistant", "hit limit", time.Unix(101, 0), false)
	got2 := tj2.RecentMessages()
	if !strings.Contains(got2, "step one done") || !strings.Contains(got2, "hit limit") {
		t.Fatalf("expected both turns preserved across TakeTurnText, got %q", got2)
	}
}
