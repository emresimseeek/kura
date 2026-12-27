package buildworker

import (
	"strings"
	"testing"
)

func TestTmpNoexecHint(t *testing.T) {
	const tmpDir = "/work/projects/p1/tmp/run-abc"
	cases := []struct {
		name     string
		noexec   bool
		exitCode int
		output   string
		wantHint bool
	}{
		{"shell exit 126", true, 126, "/bin/sh: 1: /tmp/probe: Permission denied", true},
		{"start of line /tmp path", true, 126, "/tmp/probe: Permission denied", true},
		{"go fork/exec", true, 1, "fork/exec /tmp/go-build123/b001/exe/pkg.test: permission denied", true},
		{"execve error", true, 1, "execve /tmp/bin: Permission denied", true},
		{"quoted execve error", true, 1, `execve("/tmp/bin"): Permission denied`, true},
		{"tmp not noexec", false, 126, "/bin/sh: 1: /tmp/probe: Permission denied", false},
		{"success exit", true, 0, "/bin/sh: 1: /tmp/probe: Permission denied", false},
		{"non-tmp path", true, 126, "/bin/sh: 1: /work/bin/x: Permission denied", false},
		{"TMPDIR path without exec bit", true, 126, "/bin/sh: 1: " + tmpDir + "/x: Permission denied", false},
		{"relative tmp path", true, 126, "/bin/sh: 1: ./tmp/x: Permission denied", false},
		{"unrelated earlier /tmp line", true, 126, "copied /tmp/foo\n/bin/sh: 1: ./script.sh: Permission denied", false},
		{"unrelated earlier fork/exec line", true, 1, "fork/exec failed earlier\ncat: /tmp/secret: Permission denied", false},
		{"read permission denied", true, 1, "cat: /tmp/secret: Permission denied", false},
	}
	for _, tc := range cases {
		got := tmpNoexecHint(tc.noexec, tc.exitCode, tc.output, tmpDir)
		if tc.wantHint && (!strings.Contains(got, tmpDir) || !strings.Contains(got, "noexec")) {
			t.Errorf("%s: expected hint naming %s, got %q", tc.name, tmpDir, got)
		}
		if !tc.wantHint && got != "" {
			t.Errorf("%s: expected no hint, got %q", tc.name, got)
		}
	}
}
