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
)

// Config fixes the simulated project layout and generator parameters.
type Config struct {
	Seed       int64  `json:"seed"`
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
// later shortening.
type Event struct {
	Kind    EventKind `json:"kind"`
	Issue   int       `json:"issue,omitempty"`
	Agent   int       `json:"agent,omitempty"`
	From    int       `json:"from,omitempty"` // -1 means owner, >=0 means agent index
	Slot    int       `json:"slot,omitempty"`
	WithPR  bool      `json:"with_pr,omitempty"`
	Outcome string    `json:"outcome,omitempty"`
	Mode    string    `json:"mode,omitempty"`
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
	{EventMessage, 5},
	{EventCommit, 6},
	{EventReadGit, 12},
	{EventTimePasses, 8},
	{EventRelease, 4},
}

var passChoices = []int{1, 5, 10, 15, 60, 360}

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
			if rng.IntN(2) == 0 {
				ev.From = -1
			} else {
				ev.From = rng.IntN(agentCount)
			}
		case EventJobTake:
		case EventJobEnd:
			ev.Slot = rng.IntN(8)
			if rng.IntN(100) < 55 {
				ev.WithPR = true
				ev.Outcome = "done"
			} else if rng.IntN(100) < 85 {
				ev.Outcome = "done"
			} else {
				ev.Outcome = "failed"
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
		case EventMerge:
			ev.Slot = rng.IntN(8)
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
