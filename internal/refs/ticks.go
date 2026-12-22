package refs

import "strings"

// OnlyBoxesDiffer reports whether two texts are the same but for checkboxes
// that were ticked or cleared. The web app has the same rule in ticks.ts, and
// testdata/ticks.json holds both to it.
func OnlyBoxesDiffer(before, after string) bool {
	if before == after || len(before) != len(after) {
		return false
	}
	old, now := strings.SplitAfter(before, "\n"), strings.SplitAfter(after, "\n")
	if len(old) != len(now) {
		return false
	}
	changed := 0
	for i, line := range old {
		if line == now[i] {
			continue
		}
		at := boxIn(line)
		if at < 0 || boxIn(now[i]) != at || line[:at] != now[i][:at] || line[at+1:] != now[i][at+1:] {
			return false
		}
		old[i] = line[:at-1] + "( )" + line[at+2:]
		changed++
	}
	// What looks like a box in a code block does not count as one.
	all, _ := Checklist(before)
	left, _ := Checklist(strings.Join(old, ""))
	return all-left == changed
}

// boxIn returns where the sign of the checkbox stands that begins a line, or -1.
func boxIn(line string) int {
	quoted := len(quoteRe.FindString(line))
	if m := checkRe.FindStringSubmatchIndex(line[quoted:]); m != nil {
		return quoted + m[2]
	}
	return -1
}
