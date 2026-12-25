package store

import (
	"regexp"
	"strings"
	"testing"
)

func TestCheckDump(t *testing.T) {
	const version = "0001_core"
	tables, err := tablesUpTo(SQLite, version)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, x := range tables {
		out.WriteString(`{"table":"` + x.name + `","columns":["id","sha256"]}` + "\n")
		if x.name == "files" {
			out.WriteString(`["1","aa"]` + "\n" + `["2","bb"]` + "\n" + `["3","aa"]` + "\n")
		}
	}
	whole, last := out.String(), tables[len(tables)-1].name
	got, err := CheckDump(strings.NewReader(whole), SQLite, version)
	if err != nil || got.Rows["files"] != 3 || got.Rows["users"] != 0 || len(got.Rows) != len(tables) || len(got.Files) != 2 || !got.Files["bb"] {
		t.Errorf("a whole dump: %+v, %v", got, err)
	}
	for name, dump := range map[string]string{
		"empty":         "",
		"cut":           strings.Replace(whole, `["3","aa"]`, `["3","a`, 1),
		"short row":     strings.Replace(whole, `["3","aa"]`, `["3"]`, 1),
		"without last":  whole[:strings.LastIndex(whole, `{"table":"`+last)],
		"twice":         whole + `{"table":"` + last + `","columns":["id"]}`,
		"unknown":       whole + `{"table":"nobody","columns":["id"]}`,
		"rows at first": `["1"]` + whole,
	} {
		if got, err := CheckDump(strings.NewReader(dump), SQLite, version); err == nil {
			t.Errorf("%s was accepted: %+v", name, got)
		}
	}
}

// A backup is loaded in the order in which the tables were made, so a column that
// points at a younger table has to wait with its check until the end.
func TestReferencesToYoungerTablesWait(t *testing.T) {
	all, err := migrationsFor(SQLite)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := tablesUpTo(SQLite, all[len(all)-1].version)
	if err != nil {
		t.Fatal(err)
	}
	place := map[string]int{}
	for i, x := range tables {
		place[x.name] = i
	}
	added := regexp.MustCompile(`(?m)^ALTER TABLE (\w+) ADD COLUMN (\w+) .*REFERENCES (\w+) .*;`)
	for _, m := range all {
		for _, f := range added.FindAllStringSubmatch(m.sql, -1) {
			if place[f[3]] > place[f[1]] && !strings.Contains(f[0], "DEFERRABLE INITIALLY DEFERRED") {
				t.Errorf("%s: %s.%s points at the younger table %s and must be DEFERRABLE INITIALLY DEFERRED", m.version, f[1], f[2], f[3])
			}
		}
	}
}
