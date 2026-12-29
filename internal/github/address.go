package github

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var (
	ownerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,99}$`)
	repoName  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	// CommitID is the ID of a commit, whole or shortened.
	CommitID = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	lostTag  = regexp.MustCompile(`^untagged-[0-9a-f]{10,40}$`)
)

// SplitName takes the name of a repository apart. It refuses everything that could
// lead to another address.
func SplitName(repo string) (owner, name string, ok bool) {
	owner, name, ok = strings.Cut(repo, "/")
	return owner, name, ok && ownerName.MatchString(owner) && repoName.MatchString(name) && name != "." && name != ".."
}

// Address is what an address of a pull request or commit names.
type Address struct {
	Repo string
	// Either Pull or SHA is set.
	Pull int64
	SHA  string
}

// Names tells whether the address is that of a pull request, or of a commit whose ID
// it can have in a short form.
func (a Address) Names(repo string, pull *int64, sha *string) bool {
	switch {
	case !strings.EqualFold(a.Repo, repo):
		return false
	case pull != nil:
		return a.Pull == *pull
	}
	return a.SHA != "" && sha != nil && strings.HasPrefix(*sha, a.SHA)
}

// ParseAddress reads the address of a pull request, any page of it, or of a commit.
// A commit on the page of a pull request means that pull request.
func ParseAddress(raw string) (Address, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return Address{}, false
	}
	host := strings.ToLower(u.Host)
	switch u.Scheme {
	case "https":
		host = strings.TrimSuffix(host, ":443")
	case "http":
		host = strings.TrimSuffix(host, ":80")
	}
	if host != "github.com" && host != "www.github.com" {
		return Address{}, false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 4 {
		return Address{}, false
	}
	out := Address{Repo: parts[0] + "/" + parts[1]}
	if _, _, ok := SplitName(out.Repo); !ok {
		return Address{}, false
	}
	switch parts[2] {
	case "pull":
		n, err := strconv.ParseInt(parts[3], 10, 32)
		if err != nil || n < 1 {
			return Address{}, false
		}
		out.Pull = n
	case "commit":
		if out.SHA = strings.ToLower(parts[3]); !CommitID.MatchString(out.SHA) {
			return Address{}, false
		}
	default:
		return Address{}, false
	}
	return out, true
}

// RepoURL is the page of a repository.
func RepoURL(repo string) string { return Web + "/" + repo }

// AppURL is the page of an app, from where its owner can remove it.
func AppURL(slug string) string { return Web + "/apps/" + url.PathEscape(slug) }

// BotEmail returns the GitHub noreply commit email for an app's bot user account.
// userID is the user ID of "<slug>[bot]", not the app ID.
func BotEmail(userID int64, slug string) string {
	if userID <= 0 || slug == "" {
		return ""
	}
	return strconv.FormatInt(userID, 10) + "+" + slug + "[bot]@users.noreply.github.com"
}

// TagURL is the page of a tag, with its release when it has one.
func TagURL(repo, tag string) string { return RepoURL(repo) + "/releases/tag/" + url.PathEscape(tag) }

// CompareURL shows what head has and base has not. Without a base it shows the
// commits up to head.
func CompareURL(repo, base, head string) string {
	if base == "" {
		return RepoURL(repo) + "/commits/" + url.PathEscape(head)
	}
	return RepoURL(repo) + "/compare/" + url.PathEscape(base) + "..." + url.PathEscape(head)
}

// maxForm is how long the address of a form may get. Servers refuse longer ones.
const maxForm = 6000

// ReleaseForm is what the form for a new release starts with.
type ReleaseForm struct {
	Tag, Title, Target, Notes string
	Prerelease                bool
}

// URL opens the form at GitHub. whole is false when the notes were too long for an
// address and were left out.
func (f ReleaseForm) URL(repo string) (address string, whole bool) {
	q := url.Values{"tag": {f.Tag}}
	if f.Title != "" {
		q.Set("title", f.Title)
	}
	if f.Target != "" {
		q.Set("target", f.Target)
	}
	if f.Prerelease {
		q.Set("prerelease", "1")
	}
	short := RepoURL(repo) + "/releases/new?" + q.Encode()
	if f.Notes == "" {
		return short, true
	}
	q.Set("body", f.Notes)
	if address = RepoURL(repo) + "/releases/new?" + q.Encode(); len(address) > maxForm {
		return short, false
	}
	return address, true
}
