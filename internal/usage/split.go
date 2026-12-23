package usage

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/emresimseeek/kura/internal/service"
)

// Every answer of the model counts for the run that Kura named last before it, until that run
// ends. Then the one named before it goes on, if there is one. The sum is exact, and the split
// is by the order in the record.

// session is what the record of a program says about one session.
type session struct {
	id string
	// records are its own and those of its helpers.
	records []*record
}

// record is one file of answers, in its order.
type record struct {
	events []event
	helper bool
	// within is the record of whoever started a helper, and began when that was. The helper
	// works for the run that stood then.
	within *record
	began  time.Time
}

// event is an answer of the model, or what a tool of Kura said about runs.
type event struct {
	at     time.Time
	answer *service.UsageLine
	said   *said
}

// run is what the answer of a tool says about the run of a task.
type run struct {
	ID    string
	Ended bool
}

type said struct {
	runs []run
	// asked is true when the task was only read. That names a run only where none stands,
	// such as in a session that goes on with the work of the day before. But it can tell that
	// one has ended, because somebody took the task back.
	asked bool
}

// standing are the runs that were named and have not ended, the last named one at the end.
type standing []string

func (s standing) now() string {
	if len(s) == 0 {
		return ""
	}
	return s[len(s)-1]
}

func (s standing) after(what said) standing {
	// A change of many tasks at once does not move the work to another one of them.
	now := s.now()
	runs := slices.Clone(what.runs)
	slices.SortStableFunc(runs, func(a, b run) int {
		return boolInt(a.ID == now) - boolInt(b.ID == now)
	})
	for _, r := range runs {
		if what.asked && !r.Ended && len(s) > 0 {
			continue
		}
		s = slices.DeleteFunc(slices.Clone(s), func(id string) bool { return id == r.ID })
		if !r.Ended {
			s = append(s, r.ID)
		}
	}
	return s
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// start are the runs that stood when the record began.
func (r *record) start() standing {
	if r.within == nil {
		return nil
	}
	s := r.within.start()
	for _, e := range r.within.events {
		if e.said != nil && !e.at.After(r.began) {
			s = s.after(*e.said)
		}
	}
	return s
}

func (s session) split() Report {
	type key struct {
		run, model string
		helper     bool
	}
	sums := map[key]*service.Tokens{}
	var order []key
	for _, r := range s.records {
		runs := r.start()
		for _, e := range r.events {
			if e.said != nil {
				runs = runs.after(*e.said)
			}
			if e.answer == nil {
				continue
			}
			k := key{runs.now(), modelName(e.answer.Model), r.helper}
			if sums[k] == nil {
				sums[k], order = &service.Tokens{}, append(order, k)
			}
			t := sums[k]
			t.Input += e.answer.Input
			t.CacheWrite += e.answer.CacheWrite
			t.CacheRead += e.answer.CacheRead
			t.Output += e.answer.Output
		}
	}
	var out Report
	for _, k := range order {
		if *sums[k] == (service.Tokens{}) {
			continue
		}
		line := service.UsageLine{Model: k.model, Helper: k.helper, Tokens: *sums[k]}
		if k.run == "" {
			out.Loose = append(out.Loose, line)
			continue
		}
		i := slices.IndexFunc(out.Runs, func(r service.RunLines) bool { return r.ID == k.run })
		if i < 0 {
			i, out.Runs = len(out.Runs), append(out.Runs, service.RunLines{ID: k.run})
		}
		out.Runs[i].Lines = append(out.Runs[i].Lines, line)
	}
	return out
}

// modelName is the name of a model as Kura takes it. Some are addresses that have the account
// in them, or files, and of these only the last part is a name.
func modelName(v string) string {
	if strings.HasPrefix(v, "arn:") || strings.HasPrefix(v, "/") || strings.HasPrefix(v, "~") || strings.HasPrefix(v, ".") ||
		strings.Contains(v, `\`) || strings.Contains(v, ":/") || strings.Contains(v, "//") {
		v = strings.TrimRight(v, `/\`)
		v = v[strings.LastIndexAny(v, `/\`)+1:]
	}
	r := []rune(strings.Join(strings.Fields(v), " "))
	return string(r[:min(len(r), 80)])
}

// taskTool matches the tools of Kura that answer with tasks, however the program writes the
// name of the server before them.
var taskTool = regexp.MustCompile(`(?:^|[^a-z])[a-z]+(?:_[a-z]+)*_tasks?(?:_[a-z]+)*$`)

func isTaskTool(name string) bool { return taskTool.MatchString(name) }

// heard is what the answer of a tool says about runs, or nil. It is JSON whose first field is
// run, or tasks with a run in each, see docs/api.md, "Tokens of runs". The same words anywhere
// else were written by somebody and mean nothing. A long answer can be cut off behind them.
func heard(tool, answer string) *said {
	if !isTaskTool(tool) {
		return nil
	}
	d := json.NewDecoder(strings.NewReader(answer))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	first, err := d.Token()
	if err != nil {
		return nil
	}
	type given struct {
		ID    string `json:"id"`
		Ended *bool  `json:"ended"`
	}
	var all []given
	switch first {
	case "run":
		var one given
		if d.Decode(&one) != nil {
			return nil
		}
		all = []given{one}
	case "tasks":
		var tasks []struct {
			Run given `json:"run"`
		}
		if d.Decode(&tasks) != nil {
			return nil
		}
		for _, t := range tasks {
			all = append(all, t.Run)
		}
	}
	out := &said{asked: strings.HasSuffix(tool, "get_task")}
	for _, g := range all {
		if id, err := uuid.Parse(g.ID); err == nil && g.Ended != nil && id.String() == g.ID {
			out.runs = append(out.runs, run{g.ID, *g.Ended})
		}
	}
	if len(out.runs) == 0 {
		return nil
	}
	return out
}
