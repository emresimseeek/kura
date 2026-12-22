package live

import (
	"slices"
	"testing"
	"time"
)

func everyone(string) bool { return true }

// got returns the kinds that wait for s.
func got(s *Subscriber) []string {
	kinds := []string{}
	for {
		select {
		case m := <-s.C:
			kinds = append(kinds, m.Kind)
		default:
			return kinds
		}
	}
}

func TestSubscribeTellsWhatWasPublishedWhileThePageLoaded(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	h := NewHub()
	h.now = func() time.Time { return now }
	h.Publish(Message{Kind: "too early"}, everyone)
	now = now.Add(5 * time.Second)
	h.Publish(Message{Kind: "first"}, everyone)
	h.Publish(Message{Kind: "secret"}, func(id string) bool { return id == "other" })
	now = now.Add(time.Second)
	h.Publish(Message{Kind: "second"}, everyone)

	for _, c := range []struct {
		back time.Duration
		want []string
	}{
		{0, []string{}},
		{2 * time.Second, []string{"first", "second"}},
		{time.Minute, []string{"too early", "first", "second"}},
	} {
		if kinds := got(h.Subscribe("me", c.back)); !slices.Equal(kinds, c.want) {
			t.Errorf("back %v: got %v, want %v", c.back, kinds, c.want)
		}
	}

	// The oldest are forgotten with the next message, so only a shorter time is complete.
	now = now.Add(keepFor)
	h.Publish(Message{Kind: "third"}, everyone)
	if kinds := got(h.Subscribe("me", time.Minute)); !slices.Equal(kinds, []string{Missed}) {
		t.Errorf("after some were forgotten: got %v", kinds)
	}
	if kinds := got(h.Subscribe("me", keepFor)); !slices.Equal(kinds, []string{"second", "third"}) {
		t.Errorf("with all still there: got %v", kinds)
	}
}

func TestSubscribeSaysThatTooMuchHasChanged(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	h := NewHub()
	h.now = func() time.Time { return now }
	for range keepMost + 1 {
		h.Publish(Message{Kind: "issue.updated"}, everyone)
	}
	if kinds := got(h.Subscribe("me", time.Minute)); !slices.Equal(kinds, []string{Missed}) {
		t.Errorf("got %v", kinds)
	}
	if len(h.recent) != keepMost {
		t.Errorf("%d messages are kept", len(h.recent))
	}
}

func TestSubscribeLimit(t *testing.T) {
	h := NewHub()
	first := h.Subscribe("me", 0)
	for range MaxPerUser - 1 {
		h.Subscribe("me", 0)
	}
	if h.Subscribe("me", 0) != nil {
		t.Error("one connection too many was accepted")
	}
	if h.Subscribe("other", 0) == nil {
		t.Error("somebody else was refused")
	}
	h.Unsubscribe(first)
	if h.Subscribe("me", 0) == nil {
		t.Error("a closed one did not make room")
	}
}
