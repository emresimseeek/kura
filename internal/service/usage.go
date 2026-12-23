package service

// What the runs of agents used, as their programs counted it. No model is asked for
// these numbers, and nothing in Kura is decided by them.

// Tokens are the four numbers that every program can be brought to.
type Tokens struct {
	Input      int64 `db:"input" json:"input" doc:"New input, without what came from the cache or went into it"`
	CacheWrite int64 `db:"cache_write" json:"cache_write"`
	CacheRead  int64 `db:"cache_read" json:"cache_read"`
	Output     int64 `db:"output" json:"output" doc:"With what the model thought"`
}

type UsageLine struct {
	Model  string `db:"model" json:"model"`
	Helper bool   `db:"helper" json:"helper" doc:"Used by helpers that the agent started"`
	Tokens
}

// RunUsage is what one run used, all of its sessions together.
type RunUsage struct {
	Total int64 `json:"tokens" doc:"All but what was read from the cache"`
	Tokens
	Lines  []UsageLine `json:"lines"`
	Shared int         `json:"shared" doc:"On how many issues its sessions worked. With more than one, the tokens are split by which one that was at the time"`
}

// UsageInput is the report of a program about one of its sessions. Every line has the
// sum so far, so a report that comes twice or late changes nothing.
type UsageInput struct {
	Session string     `json:"session" doc:"SHA-256 of the program and its session, in hex"`
	Runs    []RunLines `json:"runs"`
}

type RunLines struct {
	ID    string      `json:"id"`
	Lines []UsageLine `json:"lines"`
}

type UsageSaved struct {
	Saved   int      `json:"saved" doc:"How many runs were saved"`
	Refused []string `json:"refused" doc:"Runs that are not of this key, not known, or ended more than 30 days ago"`
}

// UsageReport adds up the runs that began in the weeks of the flow report.
type UsageReport struct {
	Runs     int         `json:"runs"`
	Reported int         `json:"reported" doc:"How many of them have numbers"`
	Weeks    []UsageWeek `json:"weeks"`
	// Each of these is a way to split the same sum, the most tokens first.
	Models   []UsageShare `json:"models"`
	Agents   []UsageShare `json:"agents"`
	Epics    []UsageShare `json:"epics,omitempty" doc:"Only for a project"`
	Projects []UsageShare `json:"projects,omitempty" doc:"Only for a workspace"`
}

type UsageWeek struct {
	Start string `json:"start" doc:"Its first day, YYYY-MM-DD"`
	Runs  int    `json:"runs"`
	Tokens
}

type UsageShare struct {
	ID   *string `json:"id" doc:"Null for a model, for issues without an epic, and for agents that are gone"`
	Name string  `json:"name"`
	Runs int     `json:"runs"`
	Tokens
}
