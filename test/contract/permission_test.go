package contract

import "strings"

// persona is one kind of caller in the permission matrix.
type persona string

const (
	signedOut    persona = "signed out"
	outsider     persona = "outsider" // signed in, admin of another workspace only
	viewer       persona = "viewer"
	member       persona = "member"
	lead         persona = "project lead" // workspace member with the project role "lead"
	wsAdmin      persona = "workspace admin"
	owner        persona = "owner"                         // workspace owner, not an instance administrator
	admin        persona = "administrator"                 // instance administrator who set up the server and owns the workspace
	limitedHere  persona = "member limited to the project" // sees nothing else of the workspace
	limitedThere persona = "member limited to another project"

	readKey     persona = "read-only key"                   // owner's key with the scope read
	noDeleteKey persona = "key without delete"              // owner's key with read and write
	hereKey     persona = "key limited to the project"      // owner's key with all scopes
	otherKey    persona = "key limited to another project"  // owner's key with all scopes
	adminKey    persona = "administrator's key, all scopes" // shows that keys work and that administration refuses them
	agentKey    persona = "agent"                           // agent of the administrator, project member, read and write
	weakAgent   persona = "agent of a viewer"               // project member itself, but its owner is a viewer
)

var personas = []persona{signedOut, outsider, viewer, member, lead, wsAdmin, owner, admin, limitedHere, limitedThere,
	readKey, noDeleteKey, hereKey, otherKey, adminKey, agentKey, weakAgent}

func (p persona) isKey() bool {
	switch p {
	case readKey, noDeleteKey, hereKey, otherKey, adminKey, agentKey, weakAgent:
		return true
	}
	return false
}

func (p persona) mayDelete() bool {
	return !p.isKey() || p == hereKey || p == otherKey || p == adminKey
}

// writes says whether the caller can write in the shared private project.
func (p persona) writes() bool {
	switch p {
	case signedOut, outsider, viewer, limitedThere, readKey, otherKey, weakAgent:
		return false
	}
	return true
}

// limited callers see only some projects of the workspace.
func (p persona) limited() bool {
	return p == limitedHere || p == limitedThere || p == hereKey || p == otherKey
}

// outcome is a set of acceptable results. More than one is right only where a
// request is refused for two reasons and the document does not say which comes
// first.
type outcome int

const (
	allowed         outcome = 1 << iota // the documented success status
	unauthenticated                     // 401
	forbidden                           // 403
	sessionRequired                     // 403, because the caller is a key
	notFound                            // 404
)

var outcomes = []struct {
	o      outcome
	status int
	code   string
}{{allowed, 200, "success"}, {unauthenticated, 401, "unauthenticated"}, {forbidden, 403, "forbidden"},
	{sessionRequired, 403, "session_required"}, {notFound, 404, "not_found"}}

func (o outcome) String() string {
	var out []string
	for _, n := range outcomes {
		if o&n.o != 0 {
			out = append(out, n.code)
		}
	}
	return strings.Join(out, " or ")
}

// outcomeOf names what an answer means, 0 for anything that is not in the table.
func outcomeOf(status int, code string) outcome {
	if status < 300 {
		return allowed
	}
	for _, n := range outcomes[1:] {
		if n.status == status && n.code == code {
			return n.o
		}
	}
	return 0
}

// area says what the target of an endpoint belongs to.
type area int

const (
	open           area = iota // no session needed
	account                    // the caller's own data
	workspace                  // a workspace
	shared                     // something of a workspace outside of its projects, such as a template
	project                    // a private project
	administration             // the whole instance
)

// level is what a caller needs in that area.
type level int

const (
	read   level = iota // every member, viewers too
	write               // members
	manage              // project leads, workspace admins and owners
	own                 // workspace owners
)

// expect is the permission matrix, taken from "Access" in docs/api.md.
func expect(e endpoint, p persona) outcome {
	if want, ok := e.except[p]; ok {
		return want
	}
	if e.area == open {
		return allowed
	}
	if p == signedOut {
		return unauthenticated
	}

	// What a key may do depends on its scopes, and some things on having none.
	scope := allowed
	if (e.method != "GET" || e.level == manage) && p == readKey || e.method == "DELETE" && !e.noScope && !p.mayDelete() {
		scope = forbidden
	}
	needsSession := e.session || e.level >= manage && !e.keyManages || e.area == administration || e.area == account && !e.keys
	if p.isKey() && needsSession {
		if scope == forbidden {
			scope |= sessionRequired
		} else {
			scope = sessionRequired
		}
	}
	// also is what a refusal for another reason may say for a key as well.
	also := outcome(0)
	if p.isKey() && needsSession {
		also = sessionRequired
	}

	var has level
	switch e.area {
	case administration:
		if p == admin || p == adminKey {
			return scope
		}
		return forbidden | also
	case account:
		return scope
	case workspace, shared:
		if p == outsider || e.area == shared && p.limited() {
			return notFound | also
		}
		has = levelIn(p, false)
	case project:
		if p == outsider || p == otherKey || p == limitedThere {
			return notFound | also
		}
		has = levelIn(p, true)
	}
	if has < e.level {
		return forbidden | also
	}
	return scope
}

func levelIn(p persona, inProject bool) level {
	switch {
	case p.limited() && !inProject, p == viewer, p == weakAgent:
		return read
	case p == member, p == agentKey, p == limitedHere:
		return write
	case p == lead:
		if inProject {
			return manage
		}
		return write
	case p == wsAdmin:
		return manage
	}
	if inProject {
		return manage
	}
	return own
}

// except builds the exceptions of one endpoint from the general rules.
func except(o outcome, who ...persona) map[persona]outcome {
	m := map[persona]outcome{}
	for _, p := range who {
		m[p] = o
	}
	return m
}

func also(m map[persona]outcome, o outcome, who ...persona) map[persona]outcome {
	for p, v := range except(o, who...) {
		m[p] = v
	}
	return m
}
