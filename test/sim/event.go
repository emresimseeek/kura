package main

import (
	"encoding/json"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"os"
)

// EventKind names one step in a simulated team run.
type EventKind string

const (
	EventAssign      EventKind = "assign"
	EventMessage     EventKind = "message"
	EventJobTake     EventKind = "job_take"
	EventJobEnd      EventKind = "job_end"
	EventCommit      EventKind = "commit"
	EventChecksGreen EventKind = "checks_green"
	EventChecksRed   EventKind = "checks_red"
	EventVerdict     EventKind = "verdict"
	EventMerge       EventKind = "merge"
	EventHold        EventKind = "hold"
	EventRelease     EventKind = "release"
	EventReadGit     EventKind = "read_git"
	EventTimePasses  EventKind = "time_passes"
	EventServerCrash EventKind = "server_crash"
	EventRunnerCrash EventKind = "runner_crash"
	EventDupAnswer   EventKind = "dup_answer"
	EventLateAnswer  EventKind = "late_answer"
	EventLimit       EventKind = "limit"
	EventPerson      EventKind = "person"
)

// Config fixes the simulated project layout and generator parameters.
type Config struct {
	Seed       int64  `json:"seed"`
	Dialect    string `json:"dialect,omitempty"`     // "sqlite" (default) or "postgres"
	MergeMode  string `json:"merge_mode,omitempty"`  // "top_agent" or "auto"
	FollowMode string `json:"follow_mode,omitempty"` // "never" or "always"
	Issues     int    `json:"issues,omitempty"`
	Workers    int    `json:"workers,omitempty"`
	Steps      int    `json:"steps,omitempty"`
}

func normalizeConfig(cfg Config) Config {
	rng := mrand.New(mrand.NewPCG(uint64(cfg.Seed)^0xa5a5a5a5a5a5a5a5, uint64(cfg.Seed)+13))
	if cfg.Issues <= 0 {
		cfg.Issues = 3
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 2
	}
	if cfg.Steps <= 0 {
		cfg.Steps = 100
	}
	mergePick := rng.IntN(10)
	followPick := rng.IntN(10)
	if cfg.MergeMode == "" {
		if mergePick < 7 {
			cfg.MergeMode = "top_agent"
		} else {
			cfg.MergeMode = "auto"
		}
	}
	if cfg.FollowMode == "" {
		if followPick < 6 {
			cfg.FollowMode = "never"
		} else {
			cfg.FollowMode = "always"
		}
	}
	return cfg
}

// Event is one flat JSON-serializable simulation step, suitable for replay and
// shortening.
type Event struct {
	Kind    EventKind `json:"kind"`
	Issue   int       `json:"issue,omitempty"`
	Agent   int       `json:"agent,omitempty"`
	From    int       `json:"from,omitempty"` // -1 means owner, >=0 means agent index
	Slot    int       `json:"slot,omitempty"`
	WithPR  bool      `json:"with_pr,omitempty"`
	Outcome string    `json:"outcome,omitempty"`
	Mode    string    `json:"mode,omitempty"`
	Target  string    `json:"target,omitempty"`
	After   int       `json:"after,omitempty"`
	Verdict string    `json:"verdict,omitempty"`
	Minutes int       `json:"minutes,omitempty"`
}

// Scenario pairs a configuration with an explicit list of events.
type Scenario struct {
	Config Config  `json:"config"`
	Events []Event `json:"events"`
}

// Record logs one executed step and its deterministic outcome.
type Record struct {
	Step   int    `json:"step"`
	Event  Event  `json:"event"`
	AtMS   int64  `json:"at_ms"`
	Result string `json:"result"`
	Detail string `json:"detail,omitempty"`
}

type weightedKind struct {
	kind   EventKind
	weight int
}

var eventWeights = []weightedKind{
	{EventJobTake, 24},
	{EventJobEnd, 14},
	{EventChecksGreen, 14},
	{EventChecksRed, 5},
	{EventVerdict, 18},
	{EventMerge, 16},
	{EventHold, 6},
	{EventAssign, 5},
	{EventMessage, 6},
	{EventCommit, 6},
	{EventReadGit, 12},
	{EventTimePasses, 8},
	{EventRelease, 4},
	{EventServerCrash, 4},
	{EventRunnerCrash, 4},
	{EventDupAnswer, 4},
	{EventLateAnswer, 4},
	{EventLimit, 5},
	{EventPerson, 6},
}

var (
	passChoices = []int{1, 5, 10, 15, 60, 360}
	crashTarget = []string{
		"", "job_take", "job_end", "verdict", "merge", "hold",
		"assign", "message", "read_git", "time_passes", "release",
	}
	runnerCrashModes = []string{"hard", "hard_poll", "push_then_crash"}
	limitModes       = []string{
		"runner_limit", "signed_out", "signed_in", "runner_max_jobs",
		"project_at_once", "day_tokens", "month_tokens", "clear_limits",
		"github_limit", "github_fail", "late_pulls",
	}
	personModes = []string{
		"stop_issue", "stop_job", "pause_agent", "resume_agent", "resume_agent_start",
		"pause_runner", "resume_runner", "take_over", "hand_back",
		"close_issue", "reopen_issue", "person_review_ok", "person_review_changes",
	}
)

// Generate turns cfg.Seed into a self-contained replayable Scenario. It does
// not inspect runtime state, so the resulting event list can be shortened and
// replayed directly.
func Generate(cfg Config) Scenario {
	cfg = normalizeConfig(cfg)
	rng := mrand.New(mrand.NewPCG(uint64(cfg.Seed), uint64(cfg.Seed)*0x9e3779b97f4a7c15+31))

	totalWeight := 0
	for _, w := range eventWeights {
		totalWeight += w.weight
	}
	pickKind := func() EventKind {
		n := rng.IntN(totalWeight)
		for _, w := range eventWeights {
			n -= w.weight
			if n < 0 {
				return w.kind
			}
		}
		return EventJobTake
	}

	agentCount := 1 + cfg.Workers
	events := make([]Event, 0, cfg.Steps)
	// Start by assigning an issue so early random steps have work on the board.
	for i := range cfg.Steps {
		var ev Event
		if i == 0 {
			ev = Event{Kind: EventAssign, Issue: rng.IntN(cfg.Issues), Agent: 1 + rng.IntN(cfg.Workers), From: -1}
			events = append(events, ev)
			continue
		}
		ev.Kind = pickKind()
		switch ev.Kind {
		case EventAssign:
			ev.Issue = rng.IntN(cfg.Issues)
			ev.Agent = rng.IntN(agentCount)
			if rng.IntN(3) == 0 {
				ev.From = 0 // lead reassigns if holding a job on the issue
			} else {
				ev.From = -1
			}
		case EventMessage:
			ev.Issue = rng.IntN(cfg.Issues)
			ev.Agent = rng.IntN(agentCount)
			if rng.IntN(3) == 0 {
				ev.From = -1
			} else {
				ev.From = rng.IntN(agentCount)
			}
		case EventJobTake:
			r := rng.IntN(100)
			switch {
			case r < 10:
				ev.Mode = "lost"
			case r < 18:
				ev.Mode = "drop_ack"
			}
		case EventJobEnd:
			ev.Slot = rng.IntN(8)
			r := rng.IntN(100)
			switch {
			case r < 50:
				ev.WithPR = true
				ev.Outcome = "done"
			case r < 76:
				ev.Outcome = "done"
			case r < 88:
				ev.Outcome = "failed"
			case r < 94:
				ev.Outcome = "time"
			default:
				ev.Outcome = "waiting"
			}
			m := rng.IntN(100)
			switch {
			case m < 10:
				ev.Mode = "delay"
			case m < 18:
				ev.Mode = "lost_reply"
			}
		case EventCommit:
			ev.Slot = rng.IntN(8)
			r := rng.IntN(10)
			switch {
			case r < 6:
				ev.Mode = "work"
			case r < 8:
				ev.Mode = "main"
			default:
				ev.Mode = "merge_main"
			}
		case EventChecksGreen, EventChecksRed:
			ev.Slot = rng.IntN(8)
		case EventVerdict:
			ev.Slot = rng.IntN(8)
			if rng.IntN(100) < 75 {
				ev.Verdict = "ok"
			} else {
				ev.Verdict = "changes"
			}
			m := rng.IntN(100)
			switch {
			case m < 8:
				ev.Mode = "delay"
			case m < 15:
				ev.Mode = "lost_reply"
			}
		case EventMerge:
			ev.Slot = rng.IntN(8)
			m := rng.IntN(100)
			switch {
			case m < 8:
				ev.Mode = "delay"
			case m < 15:
				ev.Mode = "lost_reply"
			}
		case EventHold:
			ev.Slot = rng.IntN(8)
			if rng.IntN(2) == 0 {
				ev.Mode = "release"
			} else {
				ev.Mode = "reason"
			}
		case EventRelease:
		case EventReadGit:
		case EventTimePasses:
			ev.Minutes = passChoices[rng.IntN(len(passChoices))]
		case EventServerCrash:
			ev.Target = crashTarget[rng.IntN(len(crashTarget))]
			ev.After = rng.IntN(4)
			ev.Issue = rng.IntN(cfg.Issues)
			ev.Agent = rng.IntN(agentCount)
			ev.From = rng.IntN(agentCount+1) - 1
			ev.Slot = rng.IntN(8)
			if ev.Target == "job_end" {
				ev.WithPR = rng.IntN(2) == 0
				ev.Outcome = "done"
			}
			if ev.Target == "verdict" {
				if rng.IntN(4) < 3 {
					ev.Verdict = "ok"
				} else {
					ev.Verdict = "changes"
				}
			}
			if ev.Target == "time_passes" {
				ev.Minutes = passChoices[rng.IntN(len(passChoices))]
			}
		case EventRunnerCrash:
			ev.Mode = runnerCrashModes[rng.IntN(len(runnerCrashModes))]
			ev.Slot = rng.IntN(8)
		case EventDupAnswer:
			ev.Slot = rng.IntN(8)
		case EventLateAnswer:
			ev.Slot = rng.IntN(8)
		case EventLimit:
			ev.Mode = limitModes[rng.IntN(len(limitModes))]
			ev.Agent = rng.IntN(agentCount)
			ev.Slot = rng.IntN(8)
			ev.Minutes = passChoices[rng.IntN(len(passChoices))]
		case EventPerson:
			ev.Mode = personModes[rng.IntN(len(personModes))]
			ev.Issue = rng.IntN(cfg.Issues)
			ev.Agent = rng.IntN(agentCount)
			ev.Slot = rng.IntN(8)
		}
		events = append(events, ev)
	}
	return Scenario{Config: cfg, Events: events}
}

// LoadScenario reads a Scenario JSON file (or stdin when path is "-").
func LoadScenario(path string) (Scenario, error) {
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return Scenario{}, err
	}
	var sc Scenario
	if err := json.Unmarshal(data, &sc); err != nil {
		return Scenario{}, fmt.Errorf("parse scenario %s: %w", path, err)
	}
	sc.Config = normalizeConfig(sc.Config)
	return sc, nil
}

// SaveScenario writes a Scenario JSON file (or stdout when path is "-").
func SaveScenario(path string, sc Scenario) error {
	data, err := json.MarshalIndent(sc, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if path == "-" {
		_, err = os.Stdout.Write(data)
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
