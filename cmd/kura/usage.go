package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/update"
	"github.com/emresimseeek/kura/internal/usage"
)

// usageTime is all that a report may take, reading included.
const usageTime = 10 * time.Second

// usageCommand tells Kura what the runs of a session used. Programs call it at the end of a
// turn, and it must never disturb them: whatever goes wrong is one line on errs, and nothing
// more. Standard output stays empty, because some programs read it.
func usageCommand(ctx context.Context, args []string, in io.Reader, out, errs io.Writer) {
	ctx, cancel := context.WithTimeout(ctx, usageTime)
	defer cancel()
	type result struct {
		text string
		err  error
	}
	// Reading can hang where nobody closes standard input.
	done := make(chan result, 1)
	go func() {
		text, err := reportUsage(ctx, args, in)
		done <- result{text, err}
	}()
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		r.err = ctx.Err()
	}
	if errors.Is(r.err, context.DeadlineExceeded) {
		r.err = fmt.Errorf("not ready after %d seconds", int(usageTime.Seconds()))
	}
	if r.err != nil {
		fmt.Fprintln(errs, "kura usage: "+strings.Join(strings.Fields(r.err.Error()), " "))
		return
	}
	fmt.Fprint(out, r.text)
}

// reportUsage sends a report, or returns it as a text with --dry-run.
func reportUsage(ctx context.Context, args []string, in io.Reader) (string, error) {
	dry := slices.Contains(args, "--dry-run")
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--dry-run" })
	if len(args) == 0 {
		return "", fmt.Errorf("use kura usage PROGRAM [--dry-run] with one of %s", strings.Join(usage.Programs(), ", "))
	}
	program, session := args[0], ""
	switch {
	case usage.NeedsSession(program) && len(args) == 2:
		session = args[1]
	case usage.NeedsSession(program):
		return "", fmt.Errorf("use kura usage %s SESSION with the export of the session on standard input", program)
	case len(args) != 1:
		return "", fmt.Errorf("use kura usage %s, without %q", program, args[1])
	}
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		return "", errors.New("standard input is empty. This is a command for the hooks of a program, see docs/agents.md")
	}
	report, err := usage.Read(ctx, program, in, session)
	if err != nil {
		return "", err
	}
	if dry {
		return usageTable(report), nil
	}
	address, key := os.Getenv("KURA_URL"), os.Getenv("KURA_API_KEY")
	update.ConfirmRunning("", versionName(), "")
	if address != "" {
		update.MaybeSpawnAutoUpdate(update.AutoCheckOptions{
			RunningVersion: versionName(),
			ServerURL:      address,
		})
	}
	if len(report.Runs) == 0 {
		return "", nil
	}
	if address == "" || key == "" {
		return "", errors.New("set KURA_URL to the address of your Kura and KURA_API_KEY to the key that the program uses")
	}
	sent, err := usage.Send(ctx, address, key, versionName(), report)
	if err == nil && sent.Refused > 0 {
		err = fmt.Errorf("Kura did not take %d of %d runs. A key can report only what began with it, until 30 days after its end", sent.Refused, len(report.Runs))
	}
	return "", err
}

func usageTable(r usage.Report) string {
	var out strings.Builder
	fmt.Fprintf(&out, "Session %s\n\n", r.Session)
	if len(r.Runs)+len(r.Loose) == 0 {
		out.WriteString("No tokens yet.\n")
		return out.String()
	}
	w := tabwriter.NewWriter(&out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "RUN\tMODEL\tNEW INPUT\tCACHE WRITE\tCACHE READ\tOUTPUT")
	rows := func(name string, lines []service.UsageLine) {
		for _, l := range lines {
			model := l.Model
			if l.Helper {
				model += " (helpers)"
			}
			fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%d\t%d\n", name, model, l.Input, l.CacheWrite, l.CacheRead, l.Output)
		}
	}
	for _, run := range r.Runs {
		rows(run.ID, run.Lines)
	}
	rows("none, not sent", r.Loose)
	w.Flush()
	return out.String()
}
