package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

const defaultMaxShrinkRuns = 200

// What a reason names that differs between two runs of the same fault.
var (
	reasonSince  = regexp.MustCompile(`since [0-9]+: `)
	reasonIDs    = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f-]{27}|[0-9a-f]{40}`)
	reasonNumber = regexp.MustCompile(`[0-9]+`)
)

// reasonShape is a reason without its times, ids and counts.
func reasonShape(reason string) string {
	s := reasonIDs.ReplaceAllString(reasonSince.ReplaceAllString(reason, ""), "ID")
	return strings.ReplaceAll(reasonNumber.ReplaceAllString(s, "N"), "messages waiting", "message waiting")
}

// Shrink reduces a failing scenario to a minimal sequence of events that still
// reproduces the same violation: the rule (targetRule, or that of origRes when empty)
// and, when the rule is that of origRes, the reason apart from times, ids and counts.
func Shrink(ctx context.Context, orig Scenario, origRes RunResult, targetRule string, runFn func(context.Context, Scenario) (RunResult, error)) (RunResult, int, error) {
	if origRes.Violation == nil {
		return origRes, 0, nil
	}
	wantRule := targetRule
	if wantRule == "" {
		wantRule = origRes.Violation.Rule
	}
	wantReason := ""
	if wantRule == origRes.Violation.Rule {
		wantReason = reasonShape(origRes.Violation.Reason)
	}

	bestRes := origRes
	bestEvents := make([]Event, len(orig.Events))
	copy(bestEvents, orig.Events)
	if limit := origRes.Violation.Step + 1; limit > 0 && limit < len(bestEvents) {
		bestEvents = bestEvents[:limit]
	}

	attempts := 0
	tryCand := func(cand []Event) (bool, error) {
		if attempts >= defaultMaxShrinkRuns {
			return false, nil
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		attempts++
		sc := Scenario{
			Config: orig.Config,
			Events: cand,
		}
		sc.Config.Steps = len(cand)
		res, err := runFn(ctx, sc)
		if err != nil {
			return false, err
		}
		if res.Violation != nil && res.Violation.Rule == wantRule &&
			(wantReason == "" || reasonShape(res.Violation.Reason) == wantReason) {
			keep := res.Violation.Step + 1
			if keep > 0 && keep < len(cand) {
				cand = slicesCopy(cand[:keep])
				sc.Events = cand
				sc.Config.Steps = len(cand)
				res.Scenario = sc
			}
			bestEvents = cand
			bestRes = res
			return true, nil
		}
		return false, nil
	}

	// Phase 1: ddmin contiguous chunk removal.
	n := 2
	for len(bestEvents) > 1 && attempts < defaultMaxShrinkRuns {
		chunkSize := (len(bestEvents) + n - 1) / n
		removed := false
		for start := 0; start < len(bestEvents) && attempts < defaultMaxShrinkRuns; start += chunkSize {
			end := min(start+chunkSize, len(bestEvents))
			if end-start == len(bestEvents) {
				continue
			}
			cand := make([]Event, 0, len(bestEvents)-(end-start))
			cand = append(cand, bestEvents[:start]...)
			cand = append(cand, bestEvents[end:]...)
			ok, err := tryCand(cand)
			if err != nil {
				return bestRes, attempts, err
			}
			if ok {
				removed = true
				n = max(n-1, 2)
				break
			}
		}
		if !removed {
			if n >= len(bestEvents) {
				break
			}
			n = min(len(bestEvents), n*2)
		}
	}

	// Phase 2: backward single-event removal until fixed point.
	changed := true
	for changed && len(bestEvents) > 1 && attempts < defaultMaxShrinkRuns {
		changed = false
		for i := len(bestEvents) - 1; i >= 0 && len(bestEvents) > 1 && attempts < defaultMaxShrinkRuns; i-- {
			cand := make([]Event, 0, len(bestEvents)-1)
			cand = append(cand, bestEvents[:i]...)
			cand = append(cand, bestEvents[i+1:]...)
			ok, err := tryCand(cand)
			if err != nil {
				return bestRes, attempts, err
			}
			if ok {
				changed = true
				break
			}
		}
	}

	// Phase 3: simplify individual event fields where smaller values still fail.
	for i := 0; i < len(bestEvents) && attempts < defaultMaxShrinkRuns; i++ {
		ev := bestEvents[i]
		if ev.Kind == EventTimePasses && ev.Minutes > 1 {
			for _, m := range simplerMinutes(ev.Minutes) {
				cand := slicesCopy(bestEvents)
				cand[i].Minutes = m
				ok, err := tryCand(cand)
				if err != nil {
					return bestRes, attempts, err
				}
				if ok {
					break
				}
			}
		}
		ev = bestEvents[i]
		if ev.Kind == EventServerCrash && ev.After > 0 {
			for a := 0; a < ev.After; a++ {
				cand := slicesCopy(bestEvents)
				cand[i].After = a
				ok, err := tryCand(cand)
				if err != nil {
					return bestRes, attempts, err
				}
				if ok {
					break
				}
			}
		}
		ev = bestEvents[i]
		if ev.Kind == EventJobEnd && ev.WithPR {
			cand := slicesCopy(bestEvents)
			cand[i].WithPR = false
			if _, err := tryCand(cand); err != nil {
				return bestRes, attempts, err
			}
		}
		ev = bestEvents[i]
		if ev.Kind == EventJobEnd && ev.Outcome != "" && ev.Outcome != "done" {
			cand := slicesCopy(bestEvents)
			cand[i].Outcome = "done"
			if _, err := tryCand(cand); err != nil {
				return bestRes, attempts, err
			}
		}
		ev = bestEvents[i]
		if ev.Slot > 0 {
			cand := slicesCopy(bestEvents)
			cand[i].Slot = 0
			if _, err := tryCand(cand); err != nil {
				return bestRes, attempts, err
			}
		}
	}

	bestSC := Scenario{
		Config: orig.Config,
		Events: bestEvents,
	}
	bestSC.Config.Steps = len(bestEvents)
	bestRes.Scenario = bestSC
	return bestRes, attempts, nil
}

func slicesCopy(in []Event) []Event {
	out := make([]Event, len(in))
	copy(out, in)
	return out
}

func simplerMinutes(cur int) []int {
	candidates := []int{1, 5, 15, 30, 31, 60}
	out := make([]int, 0, len(candidates))
	for _, m := range candidates {
		if m < cur {
			out = append(out, m)
		}
	}
	return out
}

var eventKindConst = map[EventKind]string{
	EventAssign:      "EventAssign",
	EventMessage:     "EventMessage",
	EventJobTake:     "EventJobTake",
	EventJobEnd:      "EventJobEnd",
	EventCommit:      "EventCommit",
	EventChecksGreen: "EventChecksGreen",
	EventChecksRed:   "EventChecksRed",
	EventVerdict:     "EventVerdict",
	EventMerge:       "EventMerge",
	EventHold:        "EventHold",
	EventRelease:     "EventRelease",
	EventReadGit:     "EventReadGit",
	EventTimePasses:  "EventTimePasses",
	EventServerCrash: "EventServerCrash",
	EventRunnerCrash: "EventRunnerCrash",
	EventDupAnswer:   "EventDupAnswer",
	EventLateAnswer:  "EventLateAnswer",
	EventLimit:       "EventLimit",
	EventPerson:      "EventPerson",
}

// FormatGoTest prints a shortened scenario as a standalone Go test snippet for
// test/sim/sim_test.go.
func FormatGoTest(sc Scenario, v *Violation) string {
	var b strings.Builder
	fmt.Fprintf(&b, "func TestSimReplaySeed%d(t *testing.T) {\n", sc.Config.Seed)
	if v != nil {
		fmt.Fprintf(&b, "\t// Reproduces: %s\n", strings.ReplaceAll(v.Error(), "\n", " "))
	}
	fmt.Fprintf(&b, "\tsc := Scenario{\n")
	fmt.Fprintf(&b, "\t\tConfig: Config{")
	var cfgParts []string
	cfgParts = append(cfgParts, fmt.Sprintf("Seed: %d", sc.Config.Seed))
	if sc.Config.Dialect != "" {
		cfgParts = append(cfgParts, fmt.Sprintf("Dialect: %q", sc.Config.Dialect))
	}
	if sc.Config.MergeMode != "" {
		cfgParts = append(cfgParts, fmt.Sprintf("MergeMode: %q", sc.Config.MergeMode))
	}
	if sc.Config.FollowMode != "" {
		cfgParts = append(cfgParts, fmt.Sprintf("FollowMode: %q", sc.Config.FollowMode))
	}
	cfgParts = append(cfgParts,
		fmt.Sprintf("Issues: %d", sc.Config.Issues),
		fmt.Sprintf("Workers: %d", sc.Config.Workers),
		fmt.Sprintf("Steps: %d", len(sc.Events)),
	)
	b.WriteString(strings.Join(cfgParts, ", "))
	b.WriteString("},\n")
	b.WriteString("\t\tEvents: []Event{\n")
	for _, ev := range sc.Events {
		b.WriteString("\t\t\t")
		b.WriteString(formatEventLiteral(ev))
		b.WriteString(",\n")
	}
	b.WriteString("\t\t},\n")
	b.WriteString("\t}\n")
	b.WriteString("\tres, err := RunScenario(t.Context(), sc)\n")
	b.WriteString("\tif err != nil {\n")
	b.WriteString("\t\tt.Fatal(err)\n")
	b.WriteString("\t}\n")
	b.WriteString("\tif res.Violation != nil {\n")
	b.WriteString("\t\tt.Fatalf(\"unexpected violation: %v\", res.Violation)\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n")
	return b.String()
}

func formatEventLiteral(ev Event) string {
	kind := eventKindConst[ev.Kind]
	if kind == "" {
		kind = fmt.Sprintf("EventKind(%q)", string(ev.Kind))
	}
	parts := []string{"Kind: " + kind}
	if ev.Issue != 0 {
		parts = append(parts, fmt.Sprintf("Issue: %d", ev.Issue))
	}
	if ev.Agent != 0 {
		parts = append(parts, fmt.Sprintf("Agent: %d", ev.Agent))
	}
	if ev.From != 0 {
		parts = append(parts, fmt.Sprintf("From: %d", ev.From))
	}
	if ev.Slot != 0 {
		parts = append(parts, fmt.Sprintf("Slot: %d", ev.Slot))
	}
	if ev.WithPR {
		parts = append(parts, "WithPR: true")
	}
	if ev.Outcome != "" {
		parts = append(parts, fmt.Sprintf("Outcome: %q", ev.Outcome))
	}
	if ev.Mode != "" {
		parts = append(parts, fmt.Sprintf("Mode: %q", ev.Mode))
	}
	if ev.Target != "" {
		parts = append(parts, fmt.Sprintf("Target: %q", ev.Target))
	}
	if ev.After != 0 {
		parts = append(parts, fmt.Sprintf("After: %d", ev.After))
	}
	if ev.Verdict != "" {
		parts = append(parts, fmt.Sprintf("Verdict: %q", ev.Verdict))
	}
	if ev.Minutes != 0 {
		parts = append(parts, fmt.Sprintf("Minutes: %d", ev.Minutes))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}
