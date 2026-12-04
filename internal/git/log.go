package git

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// CodeNotFound is the tool error for a path argument that a protected pattern matches (v14
// section 3, "Protected paths"), as for read_file.
const CodeNotFound Code = "not_found"

// Bounds of git_log's max_count (v14 section 3).
const (
	DefaultLogCount = 20
	MaxLogCount     = 100
)

// logRecordFormat is the output format of one commit of a log: a NUL, then the id, the parents'
// ids, the author's name, the author's address, the author date in strict ISO form, the message's
// trailer block as git finds it, verbatim, and the raw message, each field preceded by a NUL. A
// commit message cannot hold a NUL, so the NUL begins every field without ambiguity. The committer
// is not asked for.
const logRecordFormat = "%x00%H%x00%P%x00%an%x00%ae%x00%aI%x00%(trailers)%x00%B"

// logRecordFields is the number of fields of logRecordFormat.
const logRecordFields = 7

// LogCommit is one commit of a log.
type LogCommit struct {
	// trailers is the message's trailer block, as git printed it.
	trailers string

	ID      string
	Parents []string
	// AuthorName is the author's name.
	AuthorName string
	// AuthorEmail is the author's address; empty unless LogOptions.Emails.
	AuthorEmail string
	// AuthorDate is the author date, as ISO 8601.
	AuthorDate string
	// Message is the message, with the address of every trailer line removed unless
	// LogOptions.Emails.
	Message string
}

// LogOptions are the arguments of git_log that the engine resolves before git runs.
type LogOptions struct {
	// Path limits the log to commits that touch it, a literal path under the workspace root; empty
	// is no limit.
	Path string
	// MaxCount is the most commits returned; 0 is DefaultLogCount, and at most MaxLogCount.
	MaxCount int
	// Emails is git.log_emails: the author's address, and messages whole.
	Emails bool
	// Protected reports whether a path, relative to the workspace root, matches a protected
	// pattern; nil protects none.
	Protected func(path string) bool
}

// LogResult is the commits of a log, newest first.
type LogResult struct {
	Commits []LogCommit
	// OmittedPaths is the number of distinct protected paths that the commits examined touched and
	// that were left out of the reckoning of the paths they touched. It is for the line that ends a
	// result that left paths out.
	OmittedPaths int
}

// Log lists, newest first, the commits reachable from the resolved commit id (v14 section 3,
// "git_log"), with the rule of "Addresses". With a Path, a commit counts as touching it by the
// paths it changed under it that no protected pattern matches; a path argument that one matches is
// not_found.
func (r *Runner) Log(ctx context.Context, id string, opts LogOptions, timeout time.Duration) (LogResult, error) {
	if !objectIDPattern.MatchString(id) {
		return LogResult{}, fmt.Errorf("%w: %q is not a resolved commit id", ErrArgument, id)
	}
	count := opts.MaxCount
	if count == 0 {
		count = DefaultLogCount
	}
	if count < 0 || count > MaxLogCount {
		return LogResult{}, fmt.Errorf("%w: max_count must be between 1 and %d", ErrArgument, MaxLogCount)
	}
	var path string
	if opts.Path != "" {
		var err error
		if path, err = NormalizePath(opts.Path); err != nil {
			return LogResult{}, err
		}
		if opts.Protected != nil && path != "." && opts.Protected(path) {
			return LogResult{}, &refusal{code: CodeNotFound, msg: fmt.Sprintf("%s does not exist", path)}
		}
	}
	filter := path != "" && opts.Protected != nil
	omitted := map[string]bool{}
	var result LogResult
	batch := count
	if filter {
		batch = MaxLogCount
	}
	for skip := 0; len(result.Commits) < count; skip += batch {
		if err := ctx.Err(); err != nil {
			return LogResult{}, err
		}
		commits, err := r.logBatch(ctx, id, path, skip, batch, timeout)
		if err != nil {
			return LogResult{}, err
		}
		for _, c := range commits {
			if filter {
				keep, err := r.touchesUnprotected(ctx, c.ID, path, opts.Protected, omitted, timeout)
				if err != nil {
					return LogResult{}, err
				}
				if !keep {
					continue
				}
			}
			if !opts.Emails {
				c.AuthorEmail = ""
				c.Message = RedactTrailerAddresses(c.Message, c.trailers)
			}
			c.trailers = ""
			result.Commits = append(result.Commits, c)
			if len(result.Commits) == count {
				break
			}
		}
		if len(commits) < batch {
			break
		}
	}
	result.OmittedPaths = len(omitted)
	return result, nil
}

// logBatch is one run of git log: at most n commits after the first skip.
func (r *Runner) logBatch(ctx context.Context, id, path string, skip, n int, timeout time.Duration) ([]LogCommit, error) {
	c := Command{
		Name: "log",
		Options: []Option{
			{Name: "--max-count", Value: strconv.Itoa(n)},
			{Name: "--skip", Value: strconv.Itoa(skip)},
			{Name: "--format", Value: logRecordFormat},
		},
		Revisions:     []string{id},
		trailerConfig: true,
	}
	if path != "" {
		c.Operands = []string{path}
	}
	stdout, ok, stderr, err := r.out(ctx, c, timeout)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("git: log failed: %s", strings.TrimSpace(stderr))
	}
	return parseLogRecords(stdout)
}

// trailerOverrides are the captured values by which git finds a message's trailer block for
// %(trailers): the comment character or string and every trailer.* value, from every scope, in
// the order git read them. The operation's file holds none of them, so without them a value set in
// the system or user configuration would be lost and git would find a different block, or none, in
// the message the operator's git sees. Passed again in the same order, the last one read is still
// the one in effect. A key written without a value is left out: git refuses it for these keys.
//
// Every trailer.<token>.* variable is passed, not only key: git makes a configured trailer of a
// token that any of key, command, cmd, where, ifExists or ifMissing names, and one configured
// trailer among the lines is what lets a paragraph that is mostly prose be the block. A command or
// cmd is only stored by the log process: git runs it only to add a trailer, which no read does.
func (c *Captured) trailerOverrides() [][2]string {
	var out [][2]string
	for _, e := range c.Entries {
		if e.HasValue && trailerKey(e.Key) {
			out = append(out, [2]string{e.Key, e.Value})
		}
	}
	return out
}

// trailerKey reports whether a key is one by which git finds a trailer block: core.commentChar,
// core.commentString, or any key of the trailer section.
func trailerKey(key string) bool {
	section, sub, variable := splitRuleKey(strings.ToLower(key))
	switch section {
	case "core":
		return sub == "" && (variable == "commentchar" || variable == "commentstring")
	case "trailer":
		return true
	}
	return false
}

// parseLogRecords reads the output of logRecordFormat.
func parseLogRecords(stdout string) ([]LogCommit, error) {
	if stdout == "" {
		return nil, nil
	}
	fields := strings.Split(stdout, "\x00")
	if fields[0] != "" || (len(fields)-1)%logRecordFields != 0 {
		return nil, fmt.Errorf("git: unexpected log output")
	}
	fields = fields[1:]
	var out []LogCommit
	for ; len(fields) > 0; fields = fields[logRecordFields:] {
		if !objectIDPattern.MatchString(fields[0]) {
			return nil, fmt.Errorf("git: unexpected commit id %q in the log", fields[0])
		}
		parents := strings.Fields(fields[1])
		for _, p := range parents {
			if !objectIDPattern.MatchString(p) {
				return nil, fmt.Errorf("git: unexpected parent id %q in the log", p)
			}
		}
		out = append(out, LogCommit{
			ID: fields[0], Parents: parents, AuthorName: fields[2], AuthorEmail: fields[3], AuthorDate: fields[4],
			trailers: fields[5], Message: strings.TrimRight(fields[6], "\n"),
		})
	}
	return out, nil
}

// touchesUnprotected reports whether the commit changed a path under path that no protected
// pattern matches, and records in omitted each protected path it changed. A merge is listed against
// each parent (-m), so a merge that took a different protected change from each side is dropped;
// one that lists no path stays, as git's path-limited log listed it.
func (r *Runner) touchesUnprotected(ctx context.Context, id, path string, protected func(string) bool, omitted map[string]bool, timeout time.Duration) (bool, error) {
	stdout, ok, stderr, err := r.out(ctx, Command{
		Name:      "diff-tree",
		Flags:     []string{"--no-commit-id", "--name-only", "--root", "--no-renames", "--relative", "-m", "-r", "-z"},
		Revisions: []string{id},
		Operands:  []string{path},
	}, timeout)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, fmt.Errorf("git: listing the paths of %s failed: %s", id, strings.TrimSpace(stderr))
	}
	names := strings.Split(strings.TrimSuffix(stdout, "\x00"), "\x00")
	if len(names) == 1 && names[0] == "" {
		return true, nil
	}
	keep := false
	for _, n := range names {
		if protected(n) {
			omitted[n] = true
		} else {
			keep = true
		}
	}
	return keep, nil
}

// trailerAddressPattern is the form `<token>: <name> <address>`: the token, the name, and an
// address in angle brackets that ends the line, before any carriage return.
var trailerAddressPattern = regexp.MustCompile(`^([A-Za-z0-9-]+[ \t]*:[ \t]*)(.*?)[ \t]*<[^<>\s]*@[^<>\s]*>[ \t]*(\r?)$`)

// RedactTrailerAddresses removes, from each line of the message's trailer block that has the form
// `<token>: <name> <address>`, the address, and changes nothing else (v14 section 3,
// "Addresses"). The trailer block is the one git found, as %(trailers) printed it verbatim: git
// finds it by its own rule, with the comment character the configuration sets and the comments and
// conflict list at the end of a message left out, so this does not reproduce the rule. It is the
// last place in the message where the block's lines stand whole, since what follows the block is
// only lines git ignores.
func RedactTrailerAddresses(message, block string) string {
	block = strings.TrimRight(block, "\n")
	if block == "" {
		return message
	}
	start := -1
	for end := len(message); end >= 0; {
		i := strings.LastIndex(message[:end], block)
		if i < 0 {
			break
		}
		after := i + len(block)
		if (i == 0 || message[i-1] == '\n') && (after == len(message) || message[after] == '\n') {
			start = i
			break
		}
		end = i + len(block) - 1
	}
	if start < 0 {
		return message
	}
	lines := strings.Split(block, "\n")
	for i, l := range lines {
		if m := trailerAddressPattern.FindStringSubmatch(l); m != nil {
			lines[i] = strings.TrimRight(m[1]+m[2], " \t") + m[3]
		}
	}
	return message[:start] + strings.Join(lines, "\n") + message[start+len(block):]
}
