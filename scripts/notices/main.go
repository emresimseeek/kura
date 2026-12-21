// Command notices writes THIRD_PARTY_NOTICES.md from the Go modules linked
// into the binary and the web app's production dependencies. It fails when a
// license is not permissive or cannot be identified.
//
// Run it from the repository root, after the web dependencies are installed:
//
//	pnpm -C web install --frozen-lockfile
//	go run ./scripts/notices
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// platforms are the release targets. Some modules are linked on only one.
var platforms = []string{
	"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64", "windows/amd64", "windows/arm64",
}

// buildOnly lists entries of "dependencies" in web/package.json that only run
// while the app is built. Nothing of them, or of what they pull in, is shipped.
var buildOnly = map[string]bool{"@tailwindcss/vite": true}

// inventories are files that describe more than what gets linked. The one in
// modernc.org/sqlite also reprints licenses of modules that are never compiled
// (MPL among them); what is linked from it has its own license files here and
// in modernc.org/libc. Check that this still holds when upgrading.
var inventories = map[string]string{"modernc.org/sqlite": "LICENSE-3RD-PARTY.md"}

// allowed are the SPDX identifiers that may be shipped.
var allowed = map[string]bool{
	"0BSD": true, "Apache-2.0": true, "BlueOak-1.0.0": true, "BSD-2-Clause": true,
	"BSD-3-Clause": true, "CC0-1.0": true, "ISC": true, "MIT": true, "MIT-0": true,
	"OFL-1.1":   true, // fonts
	"Unlicense": true, "Zlib": true,
}

type component struct {
	Name, Version, License string
	Texts                  []string
}

func main() {
	pkg := flag.String("pkg", "./cmd/kura", "Go packages that are linked into the binary, space separated")
	web := flag.String("web", "web", "web app folder")
	extra := flag.String("extra", "scripts/notices/extra.md", "notices for copied source code, appended as is")
	out := flag.String("out", "THIRD_PARTY_NOTICES.md", "file to write")
	flag.Parse()

	if err := run(strings.Fields(*pkg), *web, *extra, *out); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

func run(pkgs []string, web, extra, out string) error {
	goParts, goErr := goComponents(pkgs)
	webParts, webErr := webComponents(web)
	if err := errors.Join(goErr, webErr); err != nil {
		return err
	}
	copied, err := os.ReadFile(extra)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.WriteFile(out, []byte(render(goParts, webParts, string(copied))), 0o644); err != nil {
		return err
	}
	fmt.Printf("%s: %d Go components, %d web packages\n", out, len(goParts), len(webParts))
	return nil
}

// goComponents returns the standard library and every module linked into pkgs
// on any release platform.
func goComponents(pkgs []string) ([]component, error) {
	const format = `{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}`
	found := map[string][]string{}
	for _, platform := range platforms {
		goos, goarch, _ := strings.Cut(platform, "/")
		cmd := exec.Command("go", append([]string{"list", "-deps", "-f", format}, pkgs...)...)
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
		cmd.Stderr = os.Stderr
		list, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("go list for %s: %w", platform, err)
		}
		for line := range strings.Lines(string(list)) {
			if f := strings.Split(strings.TrimSpace(line), "|"); len(f) == 3 {
				found[f[0]] = f[1:]
			}
		}
	}

	std, err := standardLibrary()
	if err != nil {
		return nil, err
	}
	parts := []component{std}
	var problems []error
	for _, path := range slices.Sorted(maps.Keys(found)) {
		version, dir := found[path][0], found[path][1]
		texts, err := licenseTexts(dir, inventories[path])
		if err != nil {
			return nil, err
		}
		var ids []string
		for _, text := range texts {
			if id := forbidden(text); id != "" {
				problems = append(problems, fmt.Errorf("%s %s: contains a %s license", path, version, id))
			}
			if id := identify(text); id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			problems = append(problems, fmt.Errorf("%s %s: no recognised permissive license in %s", path, version, dir))
			continue
		}
		slices.Sort(ids)
		parts = append(parts, component{path, version, strings.Join(ids, " AND "), texts})
	}
	return parts, errors.Join(problems...)
}

func standardLibrary() (component, error) {
	env, err := exec.Command("go", "env", "GOROOT", "GOVERSION").Output()
	if err != nil {
		return component{}, fmt.Errorf("go env: %w", err)
	}
	f := strings.Split(strings.TrimSpace(string(env)), "\n")
	if len(f) != 2 {
		return component{}, fmt.Errorf("go env: unexpected output %q", env)
	}
	// Some package managers keep LICENSE one level above GOROOT.
	for _, dir := range []string{f[0], filepath.Dir(f[0])} {
		raw, err := os.ReadFile(filepath.Join(dir, "LICENSE"))
		if err == nil && identify(string(raw)) != "" {
			return component{"Go standard library", f[1], identify(string(raw)), []string{clean(raw)}}, nil
		}
	}
	return component{}, fmt.Errorf("license of the Go standard library not found near %s", f[0])
}

type manifest struct {
	Name         string
	Version      string
	License      any
	Dependencies map[string]string
	Optional     map[string]string `json:"optionalDependencies"`
	Peers        map[string]string `json:"peerDependencies"`
	PeerMeta     map[string]struct {
		Optional bool
	} `json:"peerDependenciesMeta"`
}

func readManifest(dir string) (m manifest, err error) {
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("%s/package.json: %w", dir, err)
	}
	return m, nil
}

// resolve finds an installed package the way Node.js does.
func resolve(from, name string) (string, bool) {
	for dir := from; ; dir = filepath.Dir(dir) {
		candidate := filepath.Join(dir, "node_modules", name)
		if _, err := os.Stat(filepath.Join(candidate, "package.json")); err == nil {
			real, err := filepath.EvalSymlinks(candidate)
			return real, err == nil
		}
		if dir == filepath.Dir(dir) {
			return "", false
		}
	}
}

// removed are packages that web/pnpm-workspace.yaml takes out of what needs
// them, because of their license. If one is installed after all, it is checked
// like every other.
var removed = map[string]bool{"elkjs": true}

// webComponents walks the installed production dependencies of the web app.
func webComponents(web string) ([]component, error) {
	root, err := filepath.Abs(web)
	if err != nil {
		return nil, err
	}
	app, err := readManifest(root)
	if err != nil {
		return nil, err
	}

	found := map[string]component{}
	seen := map[string]bool{}
	var problems []error
	var visit func(from, name string, optional bool)
	visit = func(from, name string, optional bool) {
		dir, ok := resolve(from, name)
		if !ok {
			// Optional packages for other platforms are not installed.
			if !optional && !removed[name] {
				problems = append(problems, fmt.Errorf("%s is not installed; run pnpm -C web install --frozen-lockfile", name))
			}
			return
		}
		if seen[dir] {
			return
		}
		seen[dir] = true
		m, err := readManifest(dir)
		if err != nil {
			problems = append(problems, err)
			return
		}
		texts, err := licenseTexts(dir, "")
		if err != nil {
			problems = append(problems, err)
			return
		}
		id, _ := m.License.(string)
		if id == "" && len(texts) == 1 {
			id = identify(texts[0])
		}
		if !permitted(id) {
			problems = append(problems, fmt.Errorf("%s %s: license %q is not permissive", m.Name, m.Version, id))
		}
		if strings.Contains(id, " OR ") && permitted(id) {
			// Kura takes the permissive one of the choices, so the others do not apply.
			texts = slices.DeleteFunc(texts, func(text string) bool { return forbidden(text) != "" })
		}
		for _, text := range texts {
			if bad := forbidden(text); bad != "" {
				problems = append(problems, fmt.Errorf("%s %s: contains a %s license", m.Name, m.Version, bad))
			}
		}
		found[m.Name+"@"+m.Version] = component{m.Name, m.Version, id, texts}

		for dep := range m.Dependencies {
			_, alsoOptional := m.Optional[dep]
			visit(dir, dep, alsoOptional)
		}
		for dep := range m.Optional {
			visit(dir, dep, true)
		}
		for dep := range m.Peers {
			if !m.PeerMeta[dep].Optional {
				visit(dir, dep, false)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(app.Dependencies)) {
		if !buildOnly[name] {
			visit(root, name, false)
		}
	}

	var parts []component
	for _, key := range slices.Sorted(maps.Keys(found)) {
		parts = append(parts, found[key])
	}
	slices.SortFunc(problems, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	return parts, errors.Join(problems...)
}

// permitted evaluates a simple SPDX expression: one identifier, or several
// joined by only OR or only AND. Anything more complex is refused.
func permitted(expression string) bool {
	e := strings.Trim(expression, "()")
	if strings.ContainsAny(e, "()") {
		return false
	}
	if choices := strings.Split(e, " OR "); len(choices) > 1 {
		return slices.ContainsFunc(choices, func(id string) bool { return allowed[id] })
	}
	for _, id := range strings.Split(e, " AND ") {
		if !allowed[id] {
			return false
		}
	}
	return true
}

var licenseFile = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|patents|unlicense|ofl)([._-].*)?$`)

// licenseTexts reads the license and notice files at the top of dir, except
// the one named skip.
func licenseTexts(dir, skip string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var texts []string
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if e.IsDir() || e.Name() == skip || !licenseFile.MatchString(e.Name()) || ext == ".go" || ext == ".js" || ext == ".ts" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		texts = append(texts, clean(raw))
	}
	return texts, nil
}

func clean(raw []byte) string {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t")
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

// identify names the permissive license a text grants, or returns "".
func identify(text string) string {
	t := strings.Join(strings.Fields(text), " ")
	has := func(s string) bool { return strings.Contains(t, s) }
	switch {
	case has("Apache License") && has("Version 2.0"):
		return "Apache-2.0"
	case has("Permission is hereby granted, free of charge"):
		return "MIT"
	case has("Redistribution and use in source and binary forms"):
		if has("Neither the name") || has("may not be used to endorse") {
			return "BSD-3-Clause"
		}
		return "BSD-2-Clause"
	case has("Permission to use, copy, modify, and/or distribute this software"),
		has("Permission to use, copy, modify, and distribute this software"):
		return "ISC"
	case has("This is free and unencumbered software released into the public domain"):
		return "Unlicense"
	}
	return ""
}

var copyleft = []struct {
	id      string
	pattern *regexp.Regexp
}{
	{"GPL, LGPL or AGPL", regexp.MustCompile(`GNU (LESSER |LIBRARY |AFFERO )?GENERAL PUBLIC LICENSE\s+Version`)},
	{"MPL", regexp.MustCompile(`Mozilla Public License,? [Vv]ersion \d`)},
	{"EPL", regexp.MustCompile(`Eclipse Public License - v`)},
	{"CDDL", regexp.MustCompile(`COMMON DEVELOPMENT AND DISTRIBUTION LICENSE`)},
	{"SSPL", regexp.MustCompile(`Server Side Public License`)},
	{"BUSL", regexp.MustCompile(`Business Source License`)},
	{"Commons Clause", regexp.MustCompile(`Commons Clause`)},
}

func forbidden(text string) string {
	for _, c := range copyleft {
		if c.pattern.MatchString(text) {
			return c.id
		}
	}
	return ""
}

func render(goParts, webParts []component, copied string) string {
	var b strings.Builder
	b.WriteString(`# Third-Party Notices

Kura is released under the [MIT License](LICENSE). The binary and the web app
inside it contain the third-party software listed here, each under its own
license.

This file is generated by ` + "`go run ./scripts/notices`" + `. Do not edit it by hand.
`)
	// Identical texts are printed once, under every component that uses them.
	var texts []string
	users := map[string][]string{}
	for _, section := range []struct {
		title string
		parts []component
	}{{"Go", goParts}, {"Web app", webParts}} {
		fmt.Fprintf(&b, "\n## %s\n\n| Component | Version | License |\n| --- | --- | --- |\n", section.title)
		for _, c := range section.parts {
			fmt.Fprintf(&b, "| `%s` | %s | %s |\n", c.Name, c.Version, c.License)
			for _, text := range c.Texts {
				if users[text] == nil {
					texts = append(texts, text)
				}
				users[text] = append(users[text], c.Name+" "+c.Version)
			}
			if len(c.Texts) == 0 {
				fmt.Fprintf(os.Stderr, "notices: warning: %s %s ships no license file; listed by name only\n", c.Name, c.Version)
			}
		}
	}
	if copied = strings.TrimSpace(copied); copied != "" {
		b.WriteString("\n" + copied + "\n")
	}
	b.WriteString("\n## License texts\n")
	for _, text := range texts {
		fence := "```"
		for strings.Contains(text, fence) {
			fence += "`"
		}
		fmt.Fprintf(&b, "\n### %s\n\n%stext\n%s\n%s\n", strings.Join(users[text], ", "), fence, text, fence)
	}
	return b.String()
}
