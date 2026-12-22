package mcp

import (
	"github.com/emresimseeek/kura/internal/service"
)

// fromGitHub marks texts of GitHub. They can have words of strangers whose work was
// accepted.
const fromGitHub = "github"

// change is a pull request, or a commit that came without one.
type change struct {
	From     string `json:"from"`
	Number   int64  `json:"number,omitempty"`
	Commit   string `json:"commit,omitempty"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	State    string `json:"state"`
	Build    string `json:"build,omitempty"`
	BuildURL string `json:"build_url,omitempty"`
}

func changeView(c service.Change) change {
	v := change{From: fromGitHub, Number: deref(c.Number), Title: shortTitle(c.Title), URL: c.URL, State: c.State, Build: deref(c.BuildState)}
	if sha := deref(c.SHA); sha != "" {
		v.Commit = sha[:min(len(sha), 12)]
	}
	if v.Build == "failed" {
		v.BuildURL = deref(c.BuildURL)
	}
	return v
}

// shortTitle keeps long titles from filling an answer.
func shortTitle(title string) string {
	const most = 200
	if letters := []rune(title); len(letters) > most {
		return string(letters[:most-1]) + "…"
	}
	return title
}
