package github

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
)

// Headers of a message.
const (
	EventHeader     = "X-GitHub-Event"
	SignatureHeader = "X-Hub-Signature-256"
)

// MaxMessage is the largest message that is accepted. GitHub sends up to 25 MB, but
// a larger one only means that a look finds the same a little later.
const MaxMessage = 5 << 20

// Sign returns the signature of a message.
func Sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// Signed checks the signature of a message, over its bytes as they came. Nothing in
// a message may be read before. It always takes the same time, and without a secret
// nothing is right.
func Signed(secret string, body []byte, signature string) bool {
	same := hmac.Equal([]byte(Sign(secret, body)), []byte(signature))
	return same && secret != ""
}

// PRCommentMessage carries metadata from pull_request_review,
// pull_request_review_comment, or pull-request issue_comment webhooks.
type PRCommentMessage struct {
	PRNumber    int64
	AuthorID    int64
	AuthorLogin string
	AuthorBot   bool
	ReviewID    int64
	CommentID   int64
	State       string
	Body        string
	Path        string
	Line        int
	URL         string
}

// Message is what a message says that Kura listens to. It is news to look at, never
// the truth: messages get lost, come twice and in any order.
type Message struct {
	Event, Action string
	// Installation is where the app read this. 0 for a message about no installation.
	Installation int64
	// Repo is the repository, or 0.
	Repo int64
	// Issue is the number of the issue that the events issues and issue_comment are about,
	// or 0. One that was deleted or moved is in no list, so it has to be asked for.
	Issue int64
	// Release is set for the event release. Its text counts only for a draft that the
	// lists of GitHub do not show.
	Release *Release
	// PRComment is set for pull_request_review, pull_request_review_comment, and
	// issue_comment events belonging to a pull request.
	PRComment *PRCommentMessage
}

// Wanted tells whether a message is worth reading. The two about installations come
// to every app without asking.
func Wanted(event string) bool {
	return slices.Contains(Events, event) || event == "installation" || event == "installation_repositories"
}

// AboutAccount tells whether the message is about the app itself, not a repository.
func (m Message) AboutAccount() bool { return strings.HasPrefix(m.Event, "installation") }

// ParseMessage reads a message whose signature was checked.
func ParseMessage(event string, body []byte) (Message, error) {
	type userJSON struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	}
	var in struct {
		Action       string `json:"action"`
		Installation *struct {
			ID int64 `json:"id"`
		} `json:"installation"`
		Repository *struct {
			ID int64 `json:"id"`
		} `json:"repository"`
		Release *Release `json:"release"`
		Issue   *struct {
			Number int64     `json:"number"`
			Pull   *struct{} `json:"pull_request"`
		} `json:"issue"`
		PullRequest *struct {
			Number int64 `json:"number"`
		} `json:"pull_request"`
		Review *struct {
			ID    int64     `json:"id"`
			State string    `json:"state"`
			Body  string    `json:"body"`
			URL   string    `json:"html_url"`
			User  *userJSON `json:"user"`
		} `json:"review"`
		Comment *struct {
			ID           int64     `json:"id"`
			ReviewID     int64     `json:"pull_request_review_id"`
			Body         string    `json:"body"`
			Path         string    `json:"path"`
			Line         *int      `json:"line"`
			OriginalLine *int      `json:"original_line"`
			URL          string    `json:"html_url"`
			User         *userJSON `json:"user"`
		} `json:"comment"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return Message{}, &Error{Kind: Refused, Message: "the message cannot be read"}
	}
	out := Message{Event: event, Action: in.Action}
	if in.Installation != nil {
		out.Installation = in.Installation.ID
	}
	if in.Repository != nil {
		out.Repo = in.Repository.ID
	}
	if event == "release" {
		out.Release = in.Release
	}
	if (event == "issues" || event == "issue_comment") && in.Issue != nil && in.Issue.Pull == nil {
		out.Issue = in.Issue.Number
	}
	fillAuthor := func(dst *PRCommentMessage, u *userJSON) {
		if u == nil {
			return
		}
		dst.AuthorID = u.ID
		dst.AuthorLogin = u.Login
		dst.AuthorBot = strings.EqualFold(u.Type, "Bot") || strings.HasSuffix(strings.ToLower(u.Login), "[bot]")
	}
	switch event {
	case "pull_request_review":
		if in.Action == "submitted" && in.PullRequest != nil && in.Review != nil && in.PullRequest.Number > 0 {
			m := &PRCommentMessage{
				PRNumber: in.PullRequest.Number,
				ReviewID: in.Review.ID,
				State:    strings.ToLower(strings.TrimSpace(in.Review.State)),
				Body:     in.Review.Body,
				URL:      in.Review.URL,
			}
			fillAuthor(m, in.Review.User)
			out.PRComment = m
		}
	case "pull_request_review_comment":
		if in.Action == "created" && in.PullRequest != nil && in.Comment != nil && in.PullRequest.Number > 0 {
			ln := 0
			if in.Comment.Line != nil && *in.Comment.Line > 0 {
				ln = *in.Comment.Line
			} else if in.Comment.OriginalLine != nil && *in.Comment.OriginalLine > 0 {
				ln = *in.Comment.OriginalLine
			}
			m := &PRCommentMessage{
				PRNumber:  in.PullRequest.Number,
				ReviewID:  in.Comment.ReviewID,
				CommentID: in.Comment.ID,
				Body:      in.Comment.Body,
				Path:      in.Comment.Path,
				Line:      ln,
				URL:       in.Comment.URL,
			}
			fillAuthor(m, in.Comment.User)
			out.PRComment = m
		}
	case "issue_comment":
		if in.Action == "created" && in.Issue != nil && in.Issue.Pull != nil && in.Comment != nil && in.Issue.Number > 0 {
			m := &PRCommentMessage{
				PRNumber:  in.Issue.Number,
				CommentID: in.Comment.ID,
				Body:      in.Comment.Body,
				URL:       in.Comment.URL,
			}
			fillAuthor(m, in.Comment.User)
			out.PRComment = m
		}
	}
	return out, nil
}
