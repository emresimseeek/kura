package service

import "strings"

// A link of Markdown whose address is on this server, as the public board takes it out: "[", a
// label that can hold brackets in pairs one deep, "](", blanks, "<" or not, the address up to
// the next ")". It is read by hand: a pattern would read the whole rest of a text again for each
// link behind a bracket that is never closed.

type linkHere struct {
	picture bool     // it begins with "!"
	under   []string // the address is below one of these, or anywhere when there is none
	with    func(label string) string
}

// replaceLinksHere replaces the links of md that rule describes, from left to right, in time
// that grows with the length of md.
func replaceLinksHere(md, base string, rule linkHere) string {
	if !strings.Contains(md, "](") {
		return md
	}
	n := len(md)
	// ends[i] is the "]" that closes a label that reaches i, or -1.
	ends := make([]int32, n+1)
	ends[n] = -1
	bracket := -1 // the next "[" or "]" behind i
	// space[i] is the first byte from i on that is no blank, paren[i] the next ")".
	space, paren := make([]int32, n+1), make([]int32, n+1)
	space[n], paren[n] = int32(n), -1
	for i := n - 1; i >= 0; i-- {
		space[i], paren[i] = int32(i), paren[i+1]
		switch c := md[i]; c {
		case ' ', '\t', '\n', '\f', '\r':
			space[i] = space[i+1]
		case ')':
			paren[i] = int32(i)
		}
		switch md[i] {
		case ']':
			ends[i] = int32(i)
		case '\\':
			ends[i] = -1
			if i+1 < n && md[i+1] != '\n' {
				ends[i] = ends[min(i+2, n)]
			}
		case '[':
			ends[i] = -1
			if bracket >= 0 && md[bracket] == ']' {
				ends[i] = ends[bracket+1]
			}
		default:
			ends[i] = ends[i+1]
		}
		if md[i] == '[' || md[i] == ']' {
			bracket = i
		}
	}
	// match returns where the label and the whole link end that begin with the "[" at open.
	match := func(open int) (label, end int, ok bool) {
		label = int(ends[open+1])
		if label < 0 || label+1 >= n || md[label+1] != '(' {
			return 0, 0, false
		}
		i := int(space[label+2])
		if i < n && md[i] == '<' {
			i++
		}
		if base != "" && strings.HasPrefix(md[i:], base) && strings.HasPrefix(md[i+len(base):], "/") {
			i += len(base)
		}
		if i >= n || md[i] != '/' {
			return 0, 0, false
		}
		i++
		if len(rule.under) > 0 {
			under := ""
			for _, u := range rule.under {
				if strings.HasPrefix(md[i:], u) {
					under = u
					break
				}
			}
			if under == "" {
				return 0, 0, false
			}
			i += len(under)
		}
		if paren[i] < 0 {
			return 0, 0, false
		}
		return label, int(paren[i]) + 1, true
	}
	var out strings.Builder
	done := 0
	for i := 0; i < n; {
		open := i
		if rule.picture {
			if md[i] != '!' {
				i++
				continue
			}
			open++
		}
		if open < n && md[open] == '[' {
			if label, end, ok := match(open); ok {
				out.WriteString(md[done:i])
				out.WriteString(rule.with(md[open+1 : label]))
				done, i = end, end
				continue
			}
		}
		i++
	}
	if done == 0 {
		return md
	}
	out.WriteString(md[done:])
	return out.String()
}
