package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/engine"
)

// checkArgs are the resolved arguments of `syndicd -check`.
type checkArgs struct {
	rosterPath  string
	journalPath string
	secretsDir  string
	// deadline bounds the backend support probe in all; zero is none.
	deadline time.Duration
	// tmpDir, when set, is where the probe's temporary files are made, so a
	// caller that killed the check can find and remove them.
	tmpDir string
}

// runCheck is `syndicd -check` (v12 delta, section 2): the acceptance phase of
// a start, with no lock, no endpoint, no server and no self-test. Standard
// output holds the report and nothing else; exit status 0 accepted, 1 refused,
// 2 any other failure.
func runCheck(a checkArgs, stdout, stderr io.Writer) int {
	if a.tmpDir != "" {
		info, err := os.Stat(a.tmpDir)
		if err != nil || !info.IsDir() {
			_, _ = fmt.Fprintf(stderr, "check: temporary directory %s is not a directory\n", a.tmpDir)
			return 2
		}
		if old, had := os.LookupEnv("TMPDIR"); had {
			defer func() { _ = os.Setenv("TMPDIR", old) }()
		} else {
			defer func() { _ = os.Unsetenv("TMPDIR") }()
		}
		if err := os.Setenv("TMPDIR", a.tmpDir); err != nil {
			_, _ = fmt.Fprintf(stderr, "check: %v\n", err)
			return 2
		}
	}
	execOpts, err := execOptions("")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "check: exec options: %v\n", err)
		return 2
	}
	ctx := context.Background()
	if a.deadline > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, a.deadline)
		defer cancel()
	}
	sum, err := engine.CheckRoster(engine.CheckOptions{
		RosterPath:  a.rosterPath,
		JournalPath: a.journalPath,
		Exec:        execOpts,
		NewAdapter:  daemonAdapter(a.secretsDir),
		Context:     ctx,
	})
	if err != nil {
		refusals := engine.RefusalLines(err)
		if refusals == nil {
			_, _ = fmt.Fprintf(stderr, "check: %v\n", err)
			return 2
		}
		lines := engine.CheckRefusalLines(refusals)
		var b strings.Builder
		b.WriteString(engine.CheckHeader + "\n")
		fmt.Fprintf(&b, "refused %d\n", len(lines))
		for _, l := range lines {
			b.WriteString(l + "\n")
		}
		_, _ = io.WriteString(stdout, b.String())
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "%s\nok %s\n", engine.CheckHeader, sum)
	return 0
}
