package refs

import "testing"

func TestStripRunnerPaths(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		in         string
		workDirs   []string
		runnerDirs []string
		want       string
	}{
		{
			name: "bare file URL with runner work folder",
			in:   "Changed file:///data/runner/work/KUR-192-c2064f3e5774/internal/x.go.",
			want: "Changed internal/x.go.",
		},
		{
			name: "bare file URL with line range fragment",
			in:   "See file:///data/runner/work/KUR-192-c2064f3e5774/internal/x.go#L10-L20, please.",
			want: "See internal/x.go:10-20, please.",
		},
		{
			name: "markdown link with matching basename",
			in:   "Updated [x.go](file:///data/runner/work/KUR-192-c2064f3e5774/internal/x.go#L42).",
			want: "Updated internal/x.go:42.",
		},
		{
			name: "markdown link with backtick basename",
			in:   "Updated [`x.go`](file:///data/runner/work/KUR-192-c2064f3e5774/internal/x.go#L42).",
			want: "Updated `internal/x.go:42`.",
		},
		{
			name: "markdown link with descriptive label",
			in:   "Fixed [the handler](file:///data/runner/work/KUR-192-c2064f3e5774/internal/x.go#L12).",
			want: "Fixed the handler (internal/x.go:12).",
		},
		{
			name: "markdown link with arbitrary file URL outside work folder",
			in:   "Saw [config](file:///data/runner/runner.json) and [note](file:///tmp/scratch.txt).",
			want: "Saw config and note.",
		},
		{
			name: "markdown link whose label is also a file URL",
			in:   "[file:///data/runner/work/KUR-12/internal/a.go](file:///data/runner/work/KUR-12/internal/a.go)",
			want: "internal/a.go",
		},
		{
			name: "bare filesystem path under /data/runner/work",
			in:   "Error in /data/runner/work/KUR-192-c2064f3e5774/internal/runner/job.go:2008: nil",
			want: "Error in internal/runner/job.go:2008: nil",
		},
		{
			name: "bare filesystem path under home work folder with key and id",
			in:   "Edited /home/alice/work/KUR-12-abcdef123456/web/src/app.tsx",
			want: "Edited web/src/app.tsx",
		},
		{
			name: "bare runner private path stripped to basename",
			in:   "Read /data/runner/jobs/job-1/mcp.json and file:///data/runner/runner.json.",
			want: "Read mcp.json and runner.json.",
		},
		{
			name:       "explicit custom workDir and runnerDir",
			in:         "Changed /tmp/custom/wt/pkg/a.go:9 and file:///tmp/custom/wt/pkg/b.go#L3 and /tmp/custom/run/jobs/j1/x.log",
			workDirs:   []string{"/tmp/custom/wt"},
			runnerDirs: []string{"/tmp/custom/run"},
			want:       "Changed pkg/a.go:9 and pkg/b.go:3 and x.log",
		},
		{
			name:     "windows path under workDir",
			in:       `Changed file:///C:/Users/alice/work/KUR-1-0123456789ab/pkg/a.go and C:\Users\alice\work\KUR-1-0123456789ab\pkg\b.go`,
			workDirs: []string{`C:\Users\alice\work\KUR-1-0123456789ab`},
			want:     "Changed pkg/a.go and pkg/b.go",
		},
		{
			name: "https links and relative paths untouched",
			in:   "See https://github.com/acme/app/pull/2 and internal/x.go:12 and `file:///etc/passwd`.",
			want: "See https://github.com/acme/app/pull/2 and internal/x.go:12 and `file:///etc/passwd`.",
		},
		{
			name: "backticked file URL under work folder converted",
			in:   "Check `file:///data/runner/work/KUR-192-c2064f3e5774/internal/x.go`",
			want: "Check `internal/x.go`",
		},
		{
			name: "ellipsis placeholder left safe",
			in:   "Removed file:///data/runner/work/...",
			want: "Removed file:///data/runner/work/...",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := StripRunnerPathsWith(tc.in, tc.workDirs, tc.runnerDirs)
			if got != tc.want {
				t.Fatalf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}
