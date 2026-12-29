package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRepoChangesValid(t *testing.T) {
	dir := filepath.Join("..", "..", "changes")
	if _, _, err := loadDir(dir); err != nil {
		t.Fatalf("changes/ is invalid: %v", err)
	}
}

func TestReleaseOrdersSectionsTakesOverUnreleasedAndDeletesFiles(t *testing.T) {
	tmp := t.TempDir()
	changesDir := filepath.Join(tmp, "changes")
	if err := os.Mkdir(changesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(changesDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a-sec.md", "### Security\n\n- Tighten upload validation.\n")
	write("b-rem.md", "### Removed\n\nDrop deprecated flag.\n")
	write("c-fix.md", "### Fixed\n\n* Keep manual links\n  on save.\n")
	write("d-chg.md", "### Changed\n\n- Shorter replies.\n")
	write("e-add.md", "### Added\n\n- Export as CSV.\n\n### When you update\n\n- Run the new script once.\n")
	write("f-fix.md", "### fixed\r\n\r\n- Second fix.\r\n")

	changelogPath := filepath.Join(tmp, "CHANGELOG.md")
	initial := `# Changelog

## [Unreleased]

**When you update:**

- Existing migration note.

### Fixed

- Existing fix under Unreleased.

## [2.5.9] - 2026-12-29

### Fixed

- Older fix.

[2.5.9]: https://github.com/emresimseeek/kura/releases/tag/v2.5.9
`
	if err := os.WriteFile(changelogPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	fixedNow := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	if err := run([]string{"release", "--dir", changesDir, "--changelog", changelogPath, "v2.5.10"}, &out, &errOut, fixedNow); err != nil {
		t.Fatalf("release failed: %v", err)
	}

	gotBytes, err := os.ReadFile(changelogPath)
	if err != nil {
		t.Fatal(err)
	}
	want := `# Changelog

## [Unreleased]

## [2.5.10] - 2026-12-30

**When you update:**

- Existing migration note.
- Run the new script once.

### Added

- Export as CSV.

### Changed

- Shorter replies.

### Fixed

- Existing fix under Unreleased.
- Keep manual links
  on save.
- Second fix.

### Removed

- Drop deprecated flag.

### Security

- Tighten upload validation.

## [2.5.9] - 2026-12-29

### Fixed

- Older fix.

[2.5.10]: https://github.com/emresimseeek/kura/releases/tag/v2.5.10
[2.5.9]: https://github.com/emresimseeek/kura/releases/tag/v2.5.9
`
	if string(gotBytes) != want {
		t.Fatalf("CHANGELOG.md mismatch:\n--- got ---\n%s\n--- want ---\n%s", string(gotBytes), want)
	}
	if _, err := os.Stat(changesDir); !os.IsNotExist(err) {
		t.Fatalf("expected empty changes dir to be removed, stat err = %v", err)
	}
}

func TestReleaseTakesOverUnreleasedWithoutChangesDir(t *testing.T) {
	tmp := t.TempDir()
	changesDir := filepath.Join(tmp, "changes")
	changelogPath := filepath.Join(tmp, "CHANGELOG.md")
	initial := "# Changelog\n\n## [Unreleased]\n\n### Added\n\n- Kept line.\n\n## [2.5.8] - 2026-12-29\n\n### Fixed\n\n- Old.\n\n[2.5.8]: https://github.com/emresimseeek/kura/releases/tag/v2.5.8\n"
	if err := os.WriteFile(changelogPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if err := run([]string{"release", "--date", "2026-12-31", "--dir", changesDir, "--changelog", changelogPath, "2.5.9"}, &out, &errOut, time.Now()); err != nil {
		t.Fatalf("release failed: %v", err)
	}
	got, err := os.ReadFile(changelogPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "## [2.5.9] - 2026-12-31\n\n### Added\n\n- Kept line.\n\n## [2.5.8] - 2026-12-29") {
		t.Fatalf("unexpected changelog:\n%s", string(got))
	}
	if !strings.Contains(string(got), "[2.5.9]: https://github.com/emresimseeek/kura/releases/tag/v2.5.9\n[2.5.8]:") {
		t.Fatalf("missing release link:\n%s", string(got))
	}
}

func TestCheckAndReleaseRefusalsLeaveFilesUntouched(t *testing.T) {
	cases := []struct {
		name      string
		files     map[string]string
		dirs      []string
		changelog string
		args      []string
		wantErr   string
	}{
		{
			name:    "unknown section",
			files:   map[string]string{"bad.md": "### Deprecated\n\n- Old feature.\n"},
			wantErr: "unknown section",
		},
		{
			name:    "h2 heading",
			files:   map[string]string{"bad.md": "## [2.5.9]\n\n- Wrong level.\n"},
			wantErr: "invalid heading",
		},
		{
			name:    "release link line",
			files:   map[string]string{"bad.md": "### Fixed\n\n- Ok.\n\n[2.5.9]: https://example.test/v2.5.9\n"},
			wantErr: "release link line",
		},
		{
			name:    "text before heading",
			files:   map[string]string{"bad.md": "Orphan note.\n\n### Fixed\n\n- Ok.\n"},
			wantErr: "text before section heading",
		},
		{
			name:    "empty file",
			files:   map[string]string{"bad.md": "  \n\t\n"},
			wantErr: "no text",
		},
		{
			name:    "comment only",
			files:   map[string]string{"bad.md": "<!-- nothing yet -->\n"},
			wantErr: "no text",
		},
		{
			name:    "section without text",
			files:   map[string]string{"bad.md": "### Fixed\n\n   \n"},
			wantErr: "has no text",
		},
		{
			name:    "bare bullet without text",
			files:   map[string]string{"bad.md": "### Fixed\n\n-\n"},
			wantErr: "has no text",
		},
		{
			name:    "non-markdown file",
			files:   map[string]string{"note.txt": "### Fixed\n\n- Text.\n"},
			wantErr: "expected a .md file",
		},
		{
			name:    "subdirectory",
			dirs:    []string{"nested"},
			wantErr: "subdirectories are not allowed",
		},
		{
			name:    "empty release",
			args:    []string{"release", "2.5.9"},
			wantErr: "no changes found",
		},
		{
			name:    "invalid version",
			files:   map[string]string{"ok.md": "### Fixed\n\n- Fix.\n"},
			args:    []string{"release", "2.5"},
			wantErr: "invalid version",
		},
		{
			name:    "invalid date",
			files:   map[string]string{"ok.md": "### Fixed\n\n- Fix.\n"},
			args:    []string{"release", "--date", "29-12-2026", "2.5.9"},
			wantErr: "invalid date",
		},
		{
			name:      "duplicate version",
			files:     map[string]string{"ok.md": "### Fixed\n\n- Fix.\n"},
			changelog: "# Changelog\n\n## [Unreleased]\n\n## [2.5.9] - 2026-12-29\n\n### Fixed\n\n- Old.\n",
			args:      []string{"release", "2.5.9"},
			wantErr:   "already has a section for 2.5.9",
		},
		{
			name:      "missing unreleased",
			files:     map[string]string{"ok.md": "### Fixed\n\n- Fix.\n"},
			changelog: "# Changelog\n\n## [2.5.8] - 2026-12-29\n",
			args:      []string{"release", "2.5.9"},
			wantErr:   "missing ## [Unreleased]",
		},
		{
			name:      "orphan text under unreleased",
			changelog: "# Changelog\n\n## [Unreleased]\n\n- Missing heading.\n\n## [2.5.8] - 2026-12-29\n",
			args:      []string{"release", "2.5.9"},
			wantErr:   "text before section heading",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			changesDir := filepath.Join(tmp, "changes")
			if err := os.Mkdir(changesDir, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, d := range tc.dirs {
				if err := os.Mkdir(filepath.Join(changesDir, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for name, content := range tc.files {
				if err := os.WriteFile(filepath.Join(changesDir, name), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			changelogPath := filepath.Join(tmp, "CHANGELOG.md")
			initial := tc.changelog
			if initial == "" {
				initial = "# Changelog\n\n## [Unreleased]\n\n## [2.5.8] - 2026-12-29\n\n### Fixed\n\n- Old.\n"
			}
			if err := os.WriteFile(changelogPath, []byte(initial), 0o644); err != nil {
				t.Fatal(err)
			}

			var args []string
			if len(tc.args) == 0 {
				args = []string{"check", "--dir", changesDir}
			} else {
				args = append([]string{tc.args[0], "--dir", changesDir, "--changelog", changelogPath}, tc.args[1:]...)
			}
			var out, errOut bytes.Buffer
			err := run(args, &out, &errOut, time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
			got, readErr := os.ReadFile(changelogPath)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(got) != initial {
				t.Fatalf("CHANGELOG.md was modified on refused command:\n%s", string(got))
			}
			for name := range tc.files {
				if _, statErr := os.Stat(filepath.Join(changesDir, name)); statErr != nil {
					t.Fatalf("fragment %s was removed on refused command: %v", name, statErr)
				}
			}
		})
	}
}
