package api

import (
	"bytes"
	"html"
	"regexp"
	"strings"
)

const (
	linkCardImage = "/social.png"
	indexTitle    = "<title>Kura</title>"
)

var (
	issueLink          = regexp.MustCompile(`^/(?:w/[^/]+/issue|i)/([A-Z][A-Z0-9]{1,9}-[1-9][0-9]{0,8})/?$`)
	projectLink        = regexp.MustCompile(`^/w/[^/]+/p/([A-Z][A-Z0-9]{1,9})(/wiki/[^/]+)?(?:/.*)?$`)
	publicReleasesLink = regexp.MustCompile(`^/public/[^/]+/releases(?:/[^/]+)?/?$`)
	publicWikiLink     = regexp.MustCompile(`^/public/spaces/[^/]+(?:/pages/[^/]+)?/?$`)
	plainPath          = regexp.MustCompile(`^[A-Za-z0-9/_-]{1,300}$`)
	pageLink           = regexp.MustCompile(`^/(?:w/[^/]+/wiki|p)/[^/]+/?$`)
)

func isPublicReleaseNotesPath(path string) bool {
	if publicReleasesLink.MatchString(path) {
		return true
	}
	rest, ok := strings.CutPrefix(path, prefix+"/public/projects/")
	if !ok {
		return false
	}
	_, after, ok := strings.Cut(rest, "/")
	return ok && (after == "releases" || strings.HasPrefix(after, "releases/"))
}

func isPublicWikiPath(path string) bool {
	return publicWikiLink.MatchString(path) ||
		strings.HasPrefix(path, prefix+"/public/spaces/") ||
		strings.HasPrefix(path, publicHTMLPagePrefix)
}

// linkCard returns the tags from which chats draw a preview of a link. Whoever
// draws it is not signed in, so the card says only what the address says itself:
// it neither looks into the database nor tells whether the issue or page exists.
func linkCard(baseURL, path string) string {
	title, about, robots := "Kura", "An issue tracker and wiki that people and agents work in together.", ""
	const signIn = "Sign in to Kura to open it."
	if m := issueLink.FindStringSubmatch(path); m != nil {
		title, about = m[1]+" · Kura", "Issue. "+signIn
	} else if publicReleasesLink.MatchString(path) {
		title, about = "Release notes · Kura", "Release notes on Kura."
		robots = `
    <meta name="robots" content="noindex" />`
	} else if publicWikiLink.MatchString(path) {
		title, about = "Wiki · Kura", "Wiki on Kura."
		robots = `
    <meta name="robots" content="noindex" />`
	} else if m := projectLink.FindStringSubmatch(path); m != nil {
		title, about = m[1]+" · Kura", "Project. "+signIn
		if m[2] != "" {
			about = "Wiki page. " + signIn
		}
	} else if pageLink.MatchString(path) {
		title, about = "Wiki page · Kura", signIn
	}
	base := strings.TrimSuffix(baseURL, "/")
	address := ""
	if title != "Kura" && plainPath.MatchString(path) {
		address = `
    <meta property="og:url" content="` + html.EscapeString(base+path) + `" />`
	}
	// Only letters, digits and a hyphen of the path get here, so title and about need no escaping.
	return `<meta name="description" content="` + about + `" />` + robots + `
    <meta property="og:type" content="website" />
    <meta property="og:site_name" content="Kura" />` + address + `
    <meta property="og:title" content="` + title + `" />
    <meta property="og:description" content="` + about + `" />
    <meta property="og:image" content="` + html.EscapeString(base+linkCardImage) + `" />
    <meta property="og:image:type" content="image/png" />
    <meta property="og:image:width" content="1280" />
    <meta property="og:image:height" content="640" />
    <meta property="og:image:alt" content="Kura" />
    <meta name="twitter:card" content="summary_large_image" />`
}

func withLinkCard(index []byte, baseURL, path string) []byte {
	return bytes.Replace(index, []byte(indexTitle), []byte(indexTitle+"\n    "+linkCard(baseURL, path)), 1)
}
