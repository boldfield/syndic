package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
)

// ToolCallInfo is one tool call of a turn: who made it, what it was, and how
// it ended. The TUI only reads these records; nothing here runs a tool.
type ToolCallInfo struct {
	ID          string
	TurnID      string
	AttemptID   string
	Participant string
	Name        string
	Class       string
	ArgsSHA256  string
	// Target is the path, url, query or pattern the call named, once its
	// arguments are loaded.
	Target string
	// Status is the result's status; empty while the call has no result.
	Status string
	// Referee is the referee's verdict on the call, "allow" or "deny", or empty.
	Referee  string
	ResultID string
	// ByteLen and ErrorCode describe the result: its size, or why it failed.
	ByteLen   int64
	ErrorCode string
	Seq       int64
	// CanaryPublic is set when the result's event says check 1 passed the call
	// by the public set (v27 delta, section 6).
	CanaryPublic bool

	// The command of a bash call and how it ended (v7 delta, section 8). Exit
	// is set once exec_result arrives; Abandoned names the cause of an
	// exec_abandoned or exec_containment_unverified outcome.
	HasExit      bool
	ExitCode     int
	Signal       int
	TimedOut     bool
	Truncated    bool
	NoCapture    bool
	OutputSHA256 string
	Abandoned    string
	// Output is the kept output, once its content is loaded.
	Output       string
	OutputLoaded bool

	// Server and Tool are the MCP tool the call stands for, from the
	// resolved record of an mcp_call (v13 delta, section 5) or the server and
	// tool of an MCP call event. ByIndex marks a call made through mcp_call.
	Server  string
	Tool    string
	ByIndex bool
	// ResultSHA256 is the content ref of the result; Definition is the loaded
	// result of an mcp_describe, the definition it returned.
	ResultSHA256     string
	Definition       string
	DefinitionLoaded bool
}

// The payloads of the journaled tool events, with the field names the journal
// writes (internal/journal/tools.go).
type toolCallBody struct {
	CallID      string `json:"call_id"`
	AttemptID   string `json:"attempt_id"`
	Participant string `json:"participant"`
	Name        string `json:"name"`
	Class       string `json:"class"`
	ArgsSHA256  string `json:"args_sha256"`
}

type toolResultBody struct {
	ResultID  string `json:"result_id"`
	CallID    string `json:"call_id"`
	Status    string `json:"status"`
	ByteLen   int64  `json:"byte_len"`
	ErrorCode string `json:"error_code"`
	SHA256    string `json:"sha256"`

	CanaryPublic bool `json:"canary_public"`
}

// toolResolvedBody is the payload of tool_call_resolved.
type toolResolvedBody struct {
	CallID  string `json:"call_id"`
	Server  string `json:"server"`
	Tool    string `json:"tool"`
	ByIndex bool   `json:"by_index"`
}

type execResultBody struct {
	CallID          string `json:"call_id"`
	ExitCode        int    `json:"exit_code"`
	Signal          *int   `json:"signal"`
	TimedOut        bool   `json:"timed_out"`
	Truncated       bool   `json:"truncated"`
	CaptureComplete bool   `json:"capture_complete"`
	OutputSHA256    string `json:"output_sha256"`
}

type execOutcomeBody struct {
	CallID string `json:"call_id"`
	Cause  string `json:"cause"`
}

type refereeBody struct {
	CallID    string `json:"call_id"`
	AttemptID string `json:"attempt_id"`
	Verdict   string `json:"verdict"`  // web_referee_decision
	Decision  string `json:"decision"` // referee_decision
}

// mcpBody is the payload of the four MCP call events; each carries the fields
// of its own kind (internal/journal/mcp.go).
type mcpBody struct {
	CallID      string `json:"call_id"`
	AttemptID   string `json:"attempt_id"`
	Participant string `json:"participant"`
	Server      string `json:"server"`
	Tool        string `json:"tool"`
	ArgsSHA     string `json:"args_sha256"`
	Referee     string `json:"referee_decision"`
	SHA256      string `json:"sha256"`
	ByteLen     int64  `json:"byte_len"`
	Cause       string `json:"cause"`
}

type verdictEvidenceBody struct {
	VerdictID   string   `json:"verdict_id"`
	AttemptID   string   `json:"attempt_id"`
	Participant string   `json:"participant"`
	ResultIDs   []string `json:"result_ids"`
}

// applyEvidence folds one tool, referee or verdict-evidence event into the
// state. Live frames and replayed evidence pages take this one path, keyed by
// call, result and verdict ids, so seeing an event twice changes nothing. turnID
// names the turn when the caller knows it; tool events do not carry it.
func applyEvidence(s State, turnID string, seq int64, kind string, body json.RawMessage) State {
	calls := copyMap(s.ToolCalls)
	results := copyMap(s.ResultCall)
	turnOf := func(attemptID string) string {
		if t := s.Attempts[attemptID].TurnID; t != "" {
			return t
		}
		if turnID != "" {
			return turnID
		}
		if s.StreamTurn != "" {
			return s.StreamTurn
		}
		return s.CurrentTurn
	}
	switch kind {
	case wire.EventKindToolCallAccepted:
		var b toolCallBody
		if json.Unmarshal(body, &b) != nil || b.CallID == "" {
			return s
		}
		c := calls[b.CallID]
		c.ID, c.AttemptID, c.Participant = b.CallID, b.AttemptID, b.Participant
		c.Name, c.Class, c.ArgsSHA256 = b.Name, b.Class, b.ArgsSHA256
		c.TurnID = turnOf(b.AttemptID)
		if c.Seq == 0 || seq < c.Seq {
			c.Seq = seq
		}
		calls[b.CallID] = c
	case wire.EventKindToolResult:
		var b toolResultBody
		if json.Unmarshal(body, &b) != nil || b.CallID == "" {
			return s
		}
		c := calls[b.CallID]
		c.ID, c.Status, c.ResultID = b.CallID, b.Status, b.ResultID
		c.ByteLen, c.ErrorCode = b.ByteLen, b.ErrorCode
		c.CanaryPublic = b.CanaryPublic
		c.ResultSHA256 = b.SHA256
		if c.TurnID == "" {
			c.TurnID = turnOf(c.AttemptID)
		}
		calls[b.CallID] = c
		if b.ResultID != "" {
			results[b.ResultID] = b.CallID
		}
	case wire.EventKindToolCallResolved:
		var b toolResolvedBody
		if json.Unmarshal(body, &b) != nil || b.CallID == "" || b.Server == "" || b.Tool == "" {
			return s
		}
		c := calls[b.CallID]
		c.ID, c.Server, c.Tool, c.ByIndex = b.CallID, b.Server, b.Tool, b.ByIndex
		if c.TurnID == "" {
			c.TurnID = turnOf(c.AttemptID)
		}
		calls[b.CallID] = c
	case wire.EventKindExecResult:
		var b execResultBody
		if json.Unmarshal(body, &b) != nil || b.CallID == "" {
			return s
		}
		c := calls[b.CallID]
		c.ID, c.HasExit, c.ExitCode, c.TimedOut = b.CallID, true, b.ExitCode, b.TimedOut
		c.Signal = 0
		if b.Signal != nil {
			c.Signal = *b.Signal
		}
		c.Truncated, c.NoCapture, c.OutputSHA256 = b.Truncated, !b.CaptureComplete, b.OutputSHA256
		if c.TurnID == "" {
			c.TurnID = turnOf(c.AttemptID)
		}
		calls[b.CallID] = c
	case wire.EventKindExecAbandoned, wire.EventKindExecContainmentUnverified:
		var b execOutcomeBody
		if json.Unmarshal(body, &b) != nil || b.CallID == "" {
			return s
		}
		c := calls[b.CallID]
		c.ID = b.CallID
		cause := b.Cause
		if kind == wire.EventKindExecContainmentUnverified {
			cause = "containment unverified: " + cause
		} else {
			cause = "abandoned: " + cause
		}
		if c.Abandoned == "" || kind == wire.EventKindExecAbandoned {
			c.Abandoned = cause
		}
		if c.TurnID == "" {
			c.TurnID = turnOf(c.AttemptID)
		}
		calls[b.CallID] = c
	case wire.EventKindWebRefereeDecision, wire.EventKindRefereeDecision:
		var b refereeBody
		if json.Unmarshal(body, &b) != nil || b.CallID == "" {
			return s
		}
		c := calls[b.CallID]
		c.ID, c.Referee = b.CallID, b.Verdict
		if b.Verdict == "" {
			c.Referee = b.Decision
		}
		if c.AttemptID == "" {
			c.AttemptID = b.AttemptID
		}
		if c.TurnID == "" {
			c.TurnID = turnOf(c.AttemptID)
		}
		calls[b.CallID] = c
	case wire.EventKindMCPCall, wire.EventKindMCPResult, wire.EventKindMCPError, wire.EventKindMCPAbandoned:
		var b mcpBody
		if json.Unmarshal(body, &b) != nil || b.CallID == "" {
			return s
		}
		c := calls[b.CallID]
		c.ID, c.Class = b.CallID, "mcp"
		if b.Server != "" || b.Tool != "" {
			c.Name = b.Server + "." + b.Tool
			c.Server, c.Tool = b.Server, b.Tool
		}
		if b.Referee != "" {
			c.Referee = b.Referee
		}
		switch kind {
		case wire.EventKindMCPCall:
			c.AttemptID, c.ArgsSHA256 = b.AttemptID, b.ArgsSHA
			c.Participant = b.Participant
			if c.Seq == 0 || seq < c.Seq {
				c.Seq = seq
			}
		case wire.EventKindMCPResult:
			c.Status, c.ByteLen = "ok", b.ByteLen
		case wire.EventKindMCPError:
			c.Status, c.ByteLen = "error", b.ByteLen
		case wire.EventKindMCPAbandoned:
			c.Abandoned = "abandoned: " + b.Cause
		}
		if c.TurnID == "" {
			c.TurnID = turnOf(c.AttemptID)
		}
		calls[b.CallID] = c
	case wire.EventKindVerdictEvidence:
		var b verdictEvidenceBody
		if json.Unmarshal(body, &b) != nil || b.VerdictID == "" {
			return s
		}
		verdicts := copyMap(s.Verdicts)
		v := verdicts[b.VerdictID]
		v.ID, v.Participant = b.VerdictID, b.Participant
		if v.AttemptID == "" {
			v.AttemptID = b.AttemptID
		}
		v.ResultIDs = append([]string(nil), b.ResultIDs...)
		verdicts[b.VerdictID] = v
		s.Verdicts = verdicts
		return s
	default:
		return s
	}
	s.ToolCalls, s.ResultCall = calls, results
	return s
}

// callTarget is targetOf for the call named name: an mcp_describe names the
// tool it describes as server/tool.
func callTarget(name string, args []byte) string {
	if name != tools.NameMCPDescribe {
		return targetOf(args)
	}
	var m struct {
		Server string `json:"server"`
		Tool   string `json:"tool"`
	}
	if json.Unmarshal(args, &m) != nil || m.Server == "" || m.Tool == "" {
		return ""
	}
	return m.Server + "/" + m.Tool
}

// targetOf is the first of the arguments a tool call names its subject by.
func targetOf(args []byte) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(args, &m) != nil {
		return ""
	}
	for _, k := range []string{"path", "url", "query", "pattern", "command", "effect_id"} {
		var v string
		if raw, ok := m[k]; ok && json.Unmarshal(raw, &v) == nil && v != "" {
			return v
		}
	}
	return ""
}

// fillTargets sets the target of every call whose arguments are in the cache.
func fillTargets(s State, cc *ContentCache) State {
	if cc == nil {
		return s
	}
	var calls map[string]ToolCallInfo
	for id, c := range s.ToolCalls {
		changed := false
		if c.Target == "" && c.ArgsSHA256 != "" {
			if it := cc.Get(wire.ContentRef(c.ArgsSHA256)); it.Ready && it.Err == nil {
				if t := callTarget(c.Name, []byte(it.Data)); t != "" {
					c.Target, changed = t, true
				}
			}
		}
		if c.Name == tools.NameMCPDescribe && !c.DefinitionLoaded && c.ResultSHA256 != "" {
			if it := cc.Get(wire.ContentRef(c.ResultSHA256)); it.Ready && it.Err == nil {
				c.Definition, c.DefinitionLoaded, changed = it.Data, true, true
			}
		}
		if !c.OutputLoaded && c.OutputSHA256 != "" {
			if it := cc.Get(wire.ContentRef(c.OutputSHA256)); it.Ready && it.Err == nil {
				c.Output, c.OutputLoaded, changed = it.Data, true, true
			}
		}
		if changed {
			if calls == nil {
				calls = copyMap(s.ToolCalls)
			}
			calls[id] = c
		}
	}
	if calls != nil {
		s.ToolCalls = calls
	}
	return s
}

// toolArgRefs are the content refs of the arguments of the turn's tool calls
// that still have no target.
func toolArgRefs(s State, turnID string) []string {
	var refs []string
	for _, c := range sortedCalls(s, turnID) {
		if c.Target == "" && c.ArgsSHA256 != "" && c.Class != "mcp" {
			refs = append(refs, wire.ContentRef(c.ArgsSHA256))
		}
		if !c.OutputLoaded && c.OutputSHA256 != "" {
			refs = append(refs, wire.ContentRef(c.OutputSHA256))
		}
		if c.Name == tools.NameMCPDescribe && !c.DefinitionLoaded && c.ResultSHA256 != "" {
			refs = append(refs, wire.ContentRef(c.ResultSHA256))
		}
	}
	return refs
}

// sortedCalls are the turn's tool calls in journal order.
func sortedCalls(s State, turnID string) []ToolCallInfo {
	var out []ToolCallInfo
	for _, c := range s.ToolCalls {
		if c.TurnID == turnID {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Seq != out[j].Seq {
			return out[i].Seq < out[j].Seq
		}
		return out[i].ID < out[j].ID
	})
	return markByIndexEvents(out)
}

// markByIndexEvents marks the MCP call events that a call by index sent. The
// call's event is its own record, with an id of its own, so it is placed by
// the call that resolved to it: the first later event of the same attempt for
// the same server and tool that no earlier call took. calls are in journal
// order, and a step runs its calls in order.
func markByIndexEvents(calls []ToolCallInfo) []ToolCallInfo {
	var taken map[int]bool
	for i, c := range calls {
		if !c.ByIndex || c.Class == "mcp" {
			continue
		}
		for j := i + 1; j < len(calls); j++ {
			e := calls[j]
			if e.Class != "mcp" || e.ByIndex || taken[j] || e.AttemptID != c.AttemptID || e.Server != c.Server || e.Tool != c.Tool {
				continue
			}
			if taken == nil {
				taken = map[int]bool{}
			}
			taken[j] = true
			calls[j].ByIndex = true
			break
		}
	}
	return calls
}

// roleOf names who made the call: author, or reviewer 1, reviewer 2 in the
// order the turn's reviewers began.
func roleOf(s State, c ToolCallInfo) string {
	ti := s.Turns[c.TurnID]
	who := c.Participant
	if who == "" {
		who = s.Attempts[c.AttemptID].Participant
	}
	phase := s.Attempts[c.AttemptID].Phase
	if phase == "author" || (phase == "" && who != "" && who == ti.Author) {
		return "author"
	}
	if i := slices.Index(ti.Reviewers, who); i >= 0 {
		return fmt.Sprintf("reviewer %d", i+1)
	}
	if who == "" {
		return "tool"
	}
	return who
}

// toolLine is one tool call as one line: role, name, target, status, and the
// referee's refusal when it fired. The transcript also shows an allow; the
// chat's progress line names only a deny.
func toolLine(s State, c ToolCallInfo, showAllow bool) string {
	return safeLine(toolText(s, c, showAllow))
}

// toolText is toolLine before escaping.
func toolText(s State, c ToolCallInfo, showAllow bool) string {
	status := c.Status
	if status == "" {
		status = "running"
	}
	name := c.Name
	switch {
	case c.ByIndex:
		name = c.Server + "/" + c.Tool + " by index"
	case c.Name == tools.NameMCPDescribe:
		name = "describe"
	}
	parts := []string{roleOf(s, c), name}
	if c.Target != "" {
		parts = append(parts, c.Target)
	}
	switch c.Class {
	case "exec":
		parts = append(parts, execOutcome(c, status))
	case "mcp":
		if c.Abandoned != "" {
			status = c.Abandoned
		}
		parts = append(parts, withErrorCode(c, status))
	default:
		parts = append(parts, withErrorCode(c, status))
	}
	line := strings.Join(parts, " ")
	if c.Referee == "deny" || (showAllow && c.Referee != "") || ((c.Class == "exec" || c.Class == "mcp") && c.Referee != "") {
		line += " · referee: " + c.Referee
	}
	if c.CanaryPublic {
		line += " · canary: public"
	}
	return line
}

// maxErrorCodeBytes bounds the error code a tool line shows.
const maxErrorCodeBytes = 40

// withErrorCode is status followed by the call's error code, cut to
// maxErrorCodeBytes on a character boundary; status alone when there is none.
// An abandoned call is drawn as its status, as before.
func withErrorCode(c ToolCallInfo, status string) string {
	if c.ErrorCode == "" || c.Abandoned != "" {
		return status
	}
	code := boundedErrorCode(c.ErrorCode)
	if code == "" {
		return status
	}
	return status + " " + code
}

// boundedErrorCode is code cut to maxErrorCodeBytes on a character boundary.
func boundedErrorCode(code string) string {
	if len(code) <= maxErrorCodeBytes {
		return code
	}
	cut := maxErrorCodeBytes
	for cut > 0 && !utf8.RuneStart(code[cut]) {
		cut--
	}
	if cut == 0 {
		cut = maxErrorCodeBytes
	}
	return code[:cut]
}

// execOutcome is how a bash call ended: the exit status, a signal, timed_out,
// the tool error, or why it delivered no result. status is the call's result
// status, "running" while it has none.
func execOutcome(c ToolCallInfo, status string) string {
	switch {
	case c.HasExit:
		out := fmt.Sprintf("exit %d", c.ExitCode)
		if c.Signal != 0 {
			out += fmt.Sprintf(" signal %d", c.Signal)
		}
		if c.TimedOut {
			out += " timed_out"
		}
		if c.Truncated {
			out += " truncated"
		}
		if c.NoCapture {
			out += " capture incomplete"
		}
		return out
	case c.Abandoned != "":
		return c.Abandoned
	case c.ErrorCode != "":
		return status + " " + boundedErrorCode(c.ErrorCode)
	case c.Referee == "deny" && c.Status == "":
		return "denied"
	}
	return status
}

// describeLines is the definition an mcp_describe returned, through safe
// text, indented under its call; nothing until the content is loaded. It is
// server-authored text.
func describeLines(c ToolCallInfo, width int) []string {
	if c.Name != tools.NameMCPDescribe || !c.DefinitionLoaded || c.Definition == "" {
		return nil
	}
	return SafeTextWithPrefix(c.Definition, width)
}

// execOutputLines is the full output of a finished command, through safe
// text, indented under its call; nothing until the content is loaded.
func execOutputLines(c ToolCallInfo, width int) []string {
	if c.Class != "exec" || !c.OutputLoaded || c.Output == "" {
		return nil
	}
	return SafeTextWithPrefix(c.Output, width)
}

// toolEntryTexts are the tool entries of a turn in this frame, one text per
// call that draws a line, in sortedCalls' order.
func toolEntryTexts(s State, turnID string) []string {
	var texts []string
	provider := providerCallLines(s, turnID)
	for _, c := range sortedCalls(s, turnID) {
		text := toolLine(s, c, false)
		if line, ok := provider[c.ID]; ok {
			if line == "" {
				continue // a read call its mcp_call line shows, or a staging removed again
			}
			text = line
		}
		texts = append(texts, text)
	}
	return texts
}

// toolProgressLines are the lines the chat's progress line is followed by
// while the turn runs: one per tool call.
// A positive width wraps each line to it, so the decision and outcome that
// follow a long command stay visible.
func toolProgressLines(s State, turnID string, width int) []string {
	var lines []string
	for _, text := range toolEntryTexts(s, turnID) {
		lines = append(lines, wrapProgress(text, width)...)
	}
	return lines
}

// maxRunningToolEntries is how many tool entries a running turn draws in the
// chat: the last eight, whatever the terminal's height.
const maxRunningToolEntries = 8

// cappedToolProgressLines are toolProgressLines for the chat's running-turn
// item: only the last eight entries, and above them, when there are more, one
// dim row that says how many are not drawn.
func cappedToolProgressLines(s State, turnID string, width int, plainMode bool) []string {
	texts := toolEntryTexts(s, turnID)
	var lines []string
	if hidden := len(texts) - maxRunningToolEntries; hidden > 0 {
		texts = texts[hidden:]
		row := fmt.Sprintf("%d earlier tool calls not shown", hidden)
		if hidden == 1 {
			row = "1 earlier tool call not shown"
		}
		row = contentPrefix + row
		if width > 0 {
			row = ansi.Truncate(row, width, "")
		}
		if !plainMode {
			row = earlierToolCallsStyle.Render(row)
		}
		lines = append(lines, row)
	}
	for _, text := range texts {
		lines = append(lines, wrapProgress(text, width)...)
	}
	return lines
}

var earlierToolCallsStyle = lipgloss.NewStyle().Foreground(colourDim)

// verdictCalls are the calls whose results a verdict received, in the order
// the verdict lists them.
func verdictCalls(s State, v VerdictInfo) []ToolCallInfo {
	var out []ToolCallInfo
	for _, rid := range v.ResultIDs {
		if c, ok := s.ToolCalls[s.ResultCall[rid]]; ok {
			out = append(out, c)
		}
	}
	return out
}

// resultText is one tool result as one line, before escaping: status, size or
// error, and id.
func resultText(c ToolCallInfo) string {
	line := "result " + c.Status
	switch {
	case c.ErrorCode != "":
		line += " " + c.ErrorCode
	case c.ByteLen > 0:
		line += fmt.Sprintf(" %d bytes", c.ByteLen)
	}
	if c.ResultID != "" {
		line += " (" + c.ResultID + ")"
	}
	return line
}

// attemptToolLines are the lines the transcript shows under an attempt. A
// reviewer's calls and their results sit under the verdict that received them;
// any other call sits under the attempt that made it. Each is wrapped to width.
func attemptToolLines(s State, turnID, attemptID string, width int) []string {
	var lines []string
	// A call line is escaped first, so a newline in a command stays inside
	// its line as \x0a, as in the progress line.
	add := func(text string) { lines = append(lines, SafeTextWithPrefix(safeLine(text), width)...) }
	reported := map[string]bool{}
	for _, v := range s.Verdicts {
		for _, c := range verdictCalls(s, v) {
			reported[c.ID] = true
		}
	}
	for _, c := range sortedCalls(s, turnID) {
		if c.AttemptID == attemptID && !reported[c.ID] {
			add(toolText(s, c, true))
			lines = append(lines, execOutputLines(c, width)...)
			lines = append(lines, describeLines(c, width)...)
		}
	}
	for _, v := range s.Verdicts {
		if v.AttemptID != attemptID || len(v.ResultIDs) == 0 {
			continue
		}
		add(fmt.Sprintf("lookups before this verdict: %d", len(v.ResultIDs)))
		calls := verdictCalls(s, v)
		sort.SliceStable(calls, func(i, j int) bool { return calls[i].Seq < calls[j].Seq })
		for _, c := range calls {
			add(toolText(s, c, true))
			add("  " + resultText(c))
			lines = append(lines, execOutputLines(c, width)...)
			lines = append(lines, describeLines(c, width)...)
		}
	}
	return lines
}

// lookupCount is how many tool results the turn's reviewers received before
// giving their verdicts. A reviewer's verdict evidence is cumulative across
// revision rounds, so a result named by several verdicts counts once.
func lookupCount(s State, turnID string) int {
	seen := map[string]bool{}
	for _, v := range s.Verdicts {
		if s.Attempts[v.AttemptID].TurnID == turnID {
			for _, id := range v.ResultIDs {
				// A describe returns the tool's definition: it is no lookup.
				// One the caller was not offered, or that was malformed, got
				// only an answer of the step's own and is an ordinary call.
				c := s.ToolCalls[s.ResultCall[id]]
				if c.Name == tools.NameMCPDescribe && c.ErrorCode != "not_offered" && c.ErrorCode != "malformed_call" {
					continue
				}
				seen[id] = true
			}
		}
	}
	return len(seen)
}

// evidenceMsg carries every evidence item of a turn, read page by page.
type evidenceMsg struct {
	gen   int
	turn  string
	items []wire.EvidenceItem
	err   error
}

// evidenceCmd reads the turn's stored tool, referee and change-set events. It
// only reads: a reattached TUI rebuilds progress from it and runs nothing.
func evidenceCmd(ctx context.Context, gen int, cl *client.Client, turnID string) tea.Cmd {
	return func() tea.Msg {
		var items []wire.EvidenceItem
		cursor := ""
		for {
			reply, err := cl.Evidence(ctx, turnID, cursor, transcriptPageSize)
			if err != nil {
				return evidenceMsg{gen: gen, turn: turnID, err: err}
			}
			items = append(items, reply.Items...)
			if reply.NextCursor == nil || *reply.NextCursor == "" {
				return evidenceMsg{gen: gen, turn: turnID, items: items}
			}
			cursor = *reply.NextCursor
		}
	}
}

// foldEvidence applies a page of evidence items.
func foldEvidence(s State, turnID string, items []wire.EvidenceItem) State {
	for _, it := range items {
		s = applyEvidence(s, turnID, it.Seq, it.Kind, it.Data)
	}
	return s
}

// changeSetEvent reports whether the event kind belongs to a change set's or an
// effect set's lifecycle: freezing, applying, recovering or discarding.
func changeSetEvent(kind string) bool {
	switch kind {
	case wire.EventKindChangeSetFrozen, wire.EventKindApplyStarted, wire.EventKindApplyFile,
		wire.EventKindApplyFinished, wire.EventKindApplyRecovered, wire.EventKindChangeSetDiscarded,
		wire.EventKindEffectSetCreated, wire.EventKindEffectSkipped, wire.EventKindEffectDispatch,
		wire.EventKindEffectOutcome, wire.EventKindEffectAcknowledged, wire.EventKindEffectSetDiscarded:
		return true
	}
	return false
}

// baseCheck is the live classification of a change set's paths against the
// workspace: pending (at its base), done (at its new content) or conflict.
type baseCheck struct {
	changeSet string
	state     string
	paths     map[string]string
	err       string
	done      bool
}

// baseCheckMsg carries a finished base check.
type baseCheckMsg struct {
	turn  string
	seq   int
	check baseCheck
}

// baseCheckCmd classifies every path of the change set from the live
// workspace, as the engine does before an apply. It writes nothing.
func baseCheckCmd(workspace, turnID string, seq int, cs wire.ChangeSetRecord) tea.Cmd {
	return func() tea.Msg {
		return baseCheckMsg{turn: turnID, seq: seq, check: classifyPaths(workspace, cs)}
	}
}

func classifyPaths(workspace string, cs wire.ChangeSetRecord) baseCheck {
	bc := baseCheck{changeSet: cs.ID, state: cs.State, paths: map[string]string{}, done: true}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		bc.err = "workspace not readable"
		return bc
	}
	defer func() { _ = root.Close() }()
	for _, p := range cs.Paths {
		bc.paths[p.Path] = classifyPath(root, p)
	}
	return bc
}

func classifyPath(root *os.Root, p wire.ChangeSetPathRecord) string {
	// The engine opens every component with O_NOFOLLOW, so a symlink anywhere
	// on the path, or a non-regular leaf, blocks the apply.
	parts := strings.Split(p.Path, "/")
	for i := range parts {
		st, err := root.Lstat(strings.Join(parts[:i+1], "/"))
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil || st.Mode()&fs.ModeSymlink != 0 || (i < len(parts)-1 && !st.IsDir()) {
			return "conflict"
		}
		// A special file at the leaf blocks an open; the engine calls it a conflict.
		if i == len(parts)-1 && !st.Mode().IsRegular() {
			return "conflict"
		}
	}
	f, err := root.Open(p.Path)
	if errors.Is(err, fs.ErrNotExist) {
		if p.BaseSHA256 == "" || p.BaseSHA256 == "absent" {
			return "pending"
		}
		return "conflict"
	}
	if err != nil {
		return "conflict"
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "conflict"
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "conflict"
	}
	sum := hex.EncodeToString(h.Sum(nil))
	switch sum {
	case p.NewSHA256:
		return "done"
	case p.BaseSHA256:
		return "pending"
	}
	return "conflict"
}

// baseCheckLine is the base check's result in one line.
func baseCheckLine(cs wire.ChangeSetRecord, bc *baseCheck) string {
	if bc == nil || !bc.done || bc.changeSet != cs.ID {
		return "base check: checking the workspace…"
	}
	if bc.err != "" {
		return "base check: " + bc.err
	}
	var pending, done, conflict []string
	for _, p := range cs.Paths {
		switch bc.paths[p.Path] {
		case "pending":
			pending = append(pending, p.Path)
		case "done":
			done = append(done, p.Path)
		default:
			conflict = append(conflict, p.Path)
		}
	}
	switch {
	case len(conflict) > 0:
		return "base check: base changed: " + strings.Join(conflict, ", ")
	case len(pending) == 0:
		return "base check: every path is at its new content"
	case len(done) > 0:
		return fmt.Sprintf("base check: %d at base, %d at new content", len(pending), len(done))
	}
	return "base check: every path is at its base"
}

// outcomeText is a path's own outcome as the changes tab shows it. A path that
// was never applied reads "not applied" once the change set is discarded; an
// applied or conflicting one keeps its outcome, since a discard rewrites none.
func outcomeText(csState, outcome string) string {
	if outcome == "pending" && csState == "discarded" {
		return "not applied"
	}
	return outcome
}

// changesInput is what the changes tab needs beyond State.
type changesInput struct {
	content *ContentCache
	check   *baseCheck
	// width wraps every row of the tab and of the apply form, diffs included;
	// 0 leaves each line on one row.
	width int
	// colour colours the rows of a diff; the apply form and the plain
	// terminal leave it off.
	colour bool
	// unsettled stands in for the change set's state while its record is not
	// settled: "refreshing…" or "state unknown"; empty once it is.
	unsettled string
	// where is how far the apply form says where each effect of a local
	// server goes.
	where effectWhere
}

// changesRefs are the content refs the tab shows diffs from.
func changesRefs(cs *wire.ChangeSetRecord) []string {
	if cs == nil {
		return nil
	}
	var refs []string
	for _, p := range cs.Paths {
		if p.BaseRef != nil {
			refs = append(refs, *p.BaseRef)
		}
		refs = append(refs, p.NewRef)
	}
	return refs
}

// changeEntry is one entry of the changes tab's list: the change set of one
// turn of the scope (v6 addendum 3, section 2). A turn with an effect set and
// no change set is an entry too, by the interim reading of OQ-16.
type changeEntry struct {
	turn     string
	selected bool
	expanded bool
	// in is what the entry is drawn from: its base check and unsettled word,
	// and the content, width and colour every entry shares.
	in changesInput
}

// The marks of a title line and of a continuation row, and the indentation of
// every other row of an entry.
const (
	entryIndent   = "    "
	entryMarkRows = "↳ "
	minListWidth  = 12 // the indentation, a continuation mark and one unit of six cells
)

// listWidth is the width the list's rows are laid out for: the terminal's,
// or twelve cells when it is narrower; 0 leaves every line on one row.
func listWidth(width int) int {
	if width <= 0 {
		return 0
	}
	return max(width, minListWidth)
}

// changesListLines draws the changes tab: one entry per change set, in the
// order given (newest first), one blank row between entries.
func changesListLines(s State, entries []changeEntry) []string {
	var out []string
	for i, e := range entries {
		if i > 0 {
			out = append(out, "")
		}
		out = append(out, entryLines(s, e)...)
	}
	return out
}

// entryLines is one entry's rows: its title line and description line, and
// when it is expanded the hashes line, the base check line and each path with
// its outcome and diff.
func entryLines(s State, e changeEntry) []string {
	out, _ := entryRows(s, e)
	return out
}

// entryRows is entryLines with the part of the entry each row is drawn for:
// the title line, the description, the hashes line, the base check, one path
// (from the blank row above it to the end of its diff), the effect set's state
// or one effect's lines down to its arguments or from its state on.
func entryRows(s State, e changeEntry) ([]string, []string) {
	ti := s.Turns[e.turn]
	width := listWidth(e.in.width)
	out := []string{titleLine(ti, e, width)}
	parts := []string{partTitle}
	part := ""
	// mark names the rows added since it was last called.
	mark := func() {
		for len(parts) < len(out) {
			parts = append(parts, part)
		}
	}
	// Every other row is indented by four and wrapped to the width less four.
	in := e.in
	in.width = max(width-len(entryIndent), 0)
	row := func(lines ...string) {
		for _, l := range lines {
			if l == "" {
				out = append(out, "")
				continue
			}
			for _, r := range markedRows(l, in.width) {
				out = append(out, entryIndent+r)
			}
		}
	}
	indented := func(rows []string) {
		for _, r := range rows {
			out = append(out, entryIndent+r)
		}
	}
	part = "description"
	row(descriptionLine(e.turn, ti, e.in.unsettled))
	mark()
	if !e.expanded {
		return out, parts
	}
	if cs := ti.ChangeSet; cs != nil {
		part = "hashes"
		row(safeLine("changes " + shortHash(cs.ChangesHash) + " · snapshot " + shortHash(cs.SnapshotHash)))
		mark()
		if applicable(cs.State) {
			part = "base check"
			row(safeLine(baseCheckLine(*cs, in.check)))
			mark()
		}
		for i, p := range cs.Paths {
			part = fmt.Sprintf("path %d %s", i, p.Path)
			row("", safeLine(fmt.Sprintf("%s (%s): %s", p.Path, p.Op, outcomeText(cs.State, p.Outcome))))
			indented(pathDiffLines(p, in.content, in))
			mark()
		}
	}
	// The effect set under the change set (v9 delta, section 10), each of its
	// lines a row of the entry; content is split at its own line breaks.
	unwrapped := in
	unwrapped.width = 0
	for _, ep := range effectsSectionParts(s, ti, unwrapped) {
		part = ep.name
		row(ep.lines...)
		mark()
	}
	return out, parts
}

// partTitle is the part of an entry that is its title line.
const partTitle = "title"

// titleLine is an entry's first row: the selection mark in column 0, the
// expansion mark in column 1, a space, then the title from column 3, cut to
// the width with … as its last cell. The selected entry's line is drawn in the
// selection style.
func titleLine(ti TurnInfo, e changeEntry, width int) string {
	mark := " "
	if e.selected {
		mark = "→"
	}
	fold := "▸"
	if e.expanded {
		fold = "▾"
	}
	line := mark + fold + " " + cutTitle(entryTitleTokens(ti, e.in.content), width-3)
	if e.selected && e.in.colour {
		line = selectionStyle.Render(line)
	}
	return line
}

// entryTitleTokens is the title's units: the first line of the turn's input
// as safe text, without the spaces at its ends, or the words the TUI writes
// itself while that input is loading, failed, not recorded or empty.
func entryTitleTokens(ti TurnInfo, cc *ContentCache) []safeToken {
	own := func(text string) []safeToken { return safeTokens([]byte(text)) }
	if ti.InputRef == "" {
		return own("(input not recorded)")
	}
	if cc == nil {
		return own("(input loading…)")
	}
	it := cc.Get(ti.InputRef)
	switch {
	case !it.Ready:
		return own("(input loading…)")
	case it.Err != nil:
		return own("(input unavailable)")
	}
	first, _, _ := strings.Cut(it.Data, "\n")
	first = strings.Trim(first, " ")
	if first == "" {
		return own("(no text)")
	}
	return safeTokens([]byte(first))
}

// cutTitle is the units laid out on one row of room cells: whole when they
// fit, otherwise cut so that the last cell is …, a unit that would straddle
// the cut dropped whole. room 0 or less is no limit.
func cutTitle(toks []safeToken, room int) string {
	total := 0
	for _, t := range toks {
		total += t.width
	}
	var b strings.Builder
	if room <= 0 || total <= room {
		for _, t := range toks {
			b.WriteString(t.text)
		}
		return b.String()
	}
	used := 0
	for _, t := range toks {
		if used+t.width > room-1 {
			break
		}
		b.WriteString(t.text)
		used += t.width
	}
	return b.String() + "…"
}

// descriptionLine is an entry's second line: the turn's id, the state, the
// number of paths, how many of them were applied where that says something,
// and whether the turn applied under human override. While the record is
// not settled, word stands in for the state and no count is given.
func descriptionLine(turn string, ti TurnInfo, word string) string {
	id := turn[:min(8, len(turn))]
	cs := ti.ChangeSet
	if cs == nil {
		// An effect set alone (OQ-16): its state and how many effects it holds.
		state := ti.EffectsState
		if word != "" {
			state = word
		}
		return safeLine(fmt.Sprintf("turn %s · effects %s · %s", id, state, plural(len(ti.Effects), "effect")))
	}
	applied := 0
	for _, p := range cs.Paths {
		if p.Outcome == "applied" {
			applied++
		}
	}
	state := cs.State
	if word != "" {
		state = word
	}
	line := fmt.Sprintf("turn %s · %s · %s", id, state, plural(len(cs.Paths), "path"))
	if word == "" && (cs.State == "applied" || cs.State == "partial" || cs.State == "conflict" || (cs.State == "discarded" && applied > 0)) {
		line += fmt.Sprintf(" · %d of %d applied", applied, len(cs.Paths))
	}
	if ti.State == "overridden" && applied > 0 {
		line += " · applied under human override"
	}
	return safeLine(line)
}

// plural is n with its noun: "1 path", "2 paths".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func shortHash(hash string) string { return hash[:min(12, len(hash))] }

// pathDiffLines is the path's staged change as a unified diff from the stored
// base, or why the diff is not shown yet, as rows laid out for in.width.
func pathDiffLines(p wire.ChangeSetPathRecord, cc *ContentCache, in changesInput) []string {
	if cc == nil {
		return markedRows("(diff not loaded)", in.width)
	}
	var base string
	if p.BaseRef != nil {
		it := cc.Get(*p.BaseRef)
		if !it.Ready {
			return markedRows("(diff loading…)", in.width)
		}
		if it.Err != nil {
			return markedRows(safeLine("(diff unavailable: "+it.Err.Error()+")"), in.width)
		}
		base = it.Data
	}
	it := cc.Get(p.NewRef)
	if !it.Ready {
		return markedRows("(diff loading…)", in.width)
	}
	if it.Err != nil {
		return markedRows(safeLine("(diff unavailable: "+it.Err.Error()+")"), in.width)
	}
	if !utf8.ValidString(base) || !utf8.ValidString(it.Data) || strings.IndexByte(base+it.Data, 0) >= 0 {
		return markedRows(fmt.Sprintf("binary content, not shown: base %s, new %s, %d bytes", shortHash(p.BaseSHA256), shortHash(p.NewSHA256), p.NewLen), in.width)
	}
	from := "a/" + p.Path
	if p.BaseRef == nil {
		from = "/dev/null"
	}
	var out []string
	for _, l := range unifiedDiff(from, "b/"+p.Path, base, it.Data) {
		out = append(out, diffRows(l, in)...)
	}
	return out
}

// diffContext is the lines of context around a change, and maxDiffCells bounds
// the work of matching the two sides line by line.
const (
	diffContext  = 3
	maxDiffCells = 4_000_000
)

type diffEdit struct {
	op   byte   // ' ', '-', '+'
	text string // the line with its newline, if it has one
}

// unifiedDiffLines is a unified diff of old against new.
func unifiedDiffLines(from, to, old, new string) []string {
	var out []string
	for _, l := range unifiedDiff(from, to, old, new) {
		out = append(out, l.text)
	}
	return out
}

// diffKind says what a diff line is, as the diff's own generator knew it, so
// a file's text can never pass for a header.
type diffKind int

const (
	diffContextKind diffKind = iota
	diffAddKind
	diffRemoveKind
	diffHeaderKind // the two file lines and every hunk header
	diffNoteKind   // the "\ No newline at end of file" line
)

type diffLine struct {
	kind diffKind
	text string
}

// unifiedDiff is unifiedDiffLines with each line's kind.
func unifiedDiff(from, to, old, new string) []diffLine {
	out := []diffLine{{diffHeaderKind, "--- " + from}, {diffHeaderKind, "+++ " + to}}
	script := editScript(diffSplit(old), diffSplit(new))
	n := len(script)
	// aPos[i] and bPos[i] are the line numbers script[i] has in each file.
	aPos, bPos := make([]int, n+1), make([]int, n+1)
	aPos[0], bPos[0] = 1, 1
	for i, e := range script {
		aPos[i+1], bPos[i+1] = aPos[i], bPos[i]
		if e.op != '+' {
			aPos[i+1]++
		}
		if e.op != '-' {
			bPos[i+1]++
		}
	}
	for i := 0; i < n; {
		if script[i].op == ' ' {
			i++
			continue
		}
		start := max(i-diffContext, 0)
		// The hunk runs over changes and over gaps of context no longer than
		// two contexts, then takes one context after the last change.
		j, end := i, i
		for {
			for j < n && script[j].op != ' ' {
				j++
			}
			k := j
			for k < n && script[k].op == ' ' {
				k++
			}
			if k == n || k-j > 2*diffContext {
				end = min(j+diffContext, n)
				break
			}
			j = k
		}
		out = append(out, diffLine{diffHeaderKind, fmt.Sprintf("@@ -%s +%s @@",
			hunkRange(aPos[start], aPos[end]-aPos[start]), hunkRange(bPos[start], bPos[end]-bPos[start]))})
		for _, e := range script[start:end] {
			kind := diffContextKind
			switch e.op {
			case '+':
				kind = diffAddKind
			case '-':
				kind = diffRemoveKind
			}
			out = append(out, diffLine{kind, string(e.op) + strings.TrimSuffix(e.text, "\n")})
			if !strings.HasSuffix(e.text, "\n") {
				out = append(out, diffLine{diffNoteKind, `\ No newline at end of file`})
			}
		}
		i = end
	}
	return out
}

func hunkRange(start, n int) string {
	if n == 1 {
		return fmt.Sprint(start)
	}
	if n == 0 {
		start--
	}
	return fmt.Sprintf("%d,%d", start, n)
}

// diffSplit is s's lines, each with its newline kept, so a file's last line
// matches the other side's only when both end the same way: a line without a
// newline is always its file's last, and its marker lands on the right side.
func diffSplit(s string) []string {
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// editScript is the line edits turning a into b: the common ends trimmed, the
// middle matched by longest common subsequence.
func editScript(a, b []string) []diffEdit {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var out []diffEdit
	for _, l := range a[:pre] {
		out = append(out, diffEdit{' ', l})
	}
	out = append(out, middleEdits(a[pre:len(a)-suf], b[pre:len(b)-suf])...)
	for _, l := range a[len(a)-suf:] {
		out = append(out, diffEdit{' ', l})
	}
	return out
}

func middleEdits(a, b []string) []diffEdit {
	var out []diffEdit
	if len(a) == 0 || len(b) == 0 || (len(a)+1)*(len(b)+1) > maxDiffCells {
		for _, l := range a {
			out = append(out, diffEdit{'-', l})
		}
		for _, l := range b {
			out = append(out, diffEdit{'+', l})
		}
		return out
	}
	w := len(b) + 1
	lcs := make([]int32, (len(a)+1)*w)
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
			} else {
				lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			out = append(out, diffEdit{' ', a[i]})
			i++
			j++
		case lcs[(i+1)*w+j] >= lcs[i*w+j+1]:
			out = append(out, diffEdit{'-', a[i]})
			i++
		default:
			out = append(out, diffEdit{'+', b[j]})
			j++
		}
	}
	for ; i < len(a); i++ {
		out = append(out, diffEdit{'-', a[i]})
	}
	for ; j < len(b); j++ {
		out = append(out, diffEdit{'+', b[j]})
	}
	return out
}

// applyForm is the /apply choice form: it is bound to one turn and one change
// set, and stands in for the tab with the frozen diff, the path list and the
// three choices. Apply and Discard act only on the change set the form was
// opened for, and only while the state still shows it as the turn's.
//
// With colour the choice is a Huh select that owns the keyboard, so nothing
// is sent before Enter selects a choice; otherwise it is the one-line question
// answered by a, d or n.
type applyForm struct {
	turn      string
	changeSet string              // "" for a turn with effects and no change set
	huhForm   *huh.Form           // nil in plain mode
	choice    string              // the Huh selection, Not now until one is made
	sel       *huh.Select[string] // the select, whose hovered option is the highlight
	order     []string            // the choices in the form's order
	notice    string              // what the last refused choice said, kept on the form
	own       []bool              // which panel lines are the TUI's own rows, drawn as they are
}

// changeSetID is the id of the turn's change set, or "" when it has none.
func changeSetID(ti TurnInfo) string {
	if ti.ChangeSet == nil {
		return ""
	}
	return ti.ChangeSet.ID
}

// applicable reports whether the change set can still take an apply.
func applicable(state string) bool {
	return state == "appliable" || state == "partial" || state == "conflict"
}

// pathEffect is what an apply will do to one path, from the live base check
// and the change set's state. A first apply (appliable) writes only when every
// path is at its base, so a path at its new content refuses it like a changed
// base does. A retry of a partial or conflict change set skips done paths,
// writes pending ones and leaves conflicting ones as they are, reported.
func pathEffect(p wire.ChangeSetPathRecord, bc *baseCheck, cs wire.ChangeSetRecord) string {
	if bc == nil || !bc.done || bc.changeSet != cs.ID || bc.err != "" {
		return "not yet checked against the workspace"
	}
	first := cs.State == "appliable"
	switch bc.paths[p.Path] {
	case "pending":
		return "will be written"
	case "done":
		if first {
			return "already at its new content, base changed, apply refused"
		}
		return "already at its new content, skipped"
	}
	if first {
		return "base changed, apply refused"
	}
	return "base changed, not written, reported as a conflict"
}

// diffsReady reports whether every path's frozen diff is rendered from loaded
// text content, so that nothing is applied that the human has not been shown.
// A diff that failed to load or is binary is not shown, so it is not ready.
func diffsReady(cs wire.ChangeSetRecord, cc *ContentCache) bool {
	if cc == nil {
		return false
	}
	for _, p := range cs.Paths {
		if !pathDiffShown(p, cc) {
			return false
		}
	}
	return true
}

// pathDiffShown reports whether the path's base and new content both loaded
// without error and are text, so that its unified diff is on screen.
func pathDiffShown(p wire.ChangeSetPathRecord, cc *ContentCache) bool {
	refs := []string{p.NewRef}
	if p.BaseRef != nil {
		refs = append(refs, *p.BaseRef)
	}
	var all string
	for _, r := range refs {
		it := cc.Get(r)
		if !it.Ready || it.Err != nil {
			return false
		}
		all += it.Data
	}
	return utf8.ValidString(all) && strings.IndexByte(all, 0) < 0
}

// applyBlock is why Apply cannot be chosen yet, or "" when it can: the change
// set must still take an apply, its diffs must be on screen and the base check
// must have finished. A first apply also needs every path at its base, as the
// engine refuses it with base_changed otherwise; a partial or conflict retry
// writes its pending paths whatever the others are, so it is not held back.
//
// A turn with an effect set and no change set, or one whose change set is
// already applied, is held back only by the effect set: it must be appliable,
// resumable or stopped.
func applyBlock(ti TurnInfo, in changesInput) string {
	cs := ti.ChangeSet
	hasEffects := len(ti.Effects) > 0
	switch {
	case cs == nil && !hasEffects:
		return "no change set"
	case ti.State != "approved" && ti.State != "overridden":
		return "turn is " + ti.State + ", not approved or overridden"
	case hasEffects && (cs == nil || cs.State == "applied"):
		if !effectSetOpen(ti.EffectsState) {
			return "effect set is " + ti.EffectsState
		}
		return ""
	case !applicable(cs.State):
		return "change set is " + cs.State
	case !diffsReady(*cs, in.content):
		return "the diff is not fully shown: still loading, unavailable or binary"
	case in.check == nil || !in.check.done || in.check.changeSet != cs.ID:
		return "the base check is still running"
	case in.check.err != "":
		return in.check.err
	}
	if cs.State != "appliable" {
		return ""
	}
	var changed []string
	for _, p := range cs.Paths {
		if in.check.paths[p.Path] != "pending" {
			changed = append(changed, p.Path)
		}
	}
	if len(changed) > 0 {
		return "base changed: " + strings.Join(changed, ", ")
	}
	return ""
}

// applyFormWithOwn renders the form: the candidate and change set identity, the
// workspace, the choices, each path with its operation and what happens to it,
// then the frozen diff of every path.
//
// It also says which of the lines are the TUI's own
// rows: the diffs, laid out for the form's width, which the panel draws as
// they are, without wrapping them again, escaping their styles or removing
// the spaces at their ends.
func applyFormWithOwn(s State, turnID string, candidateID, workspace string, in changesInput, huhForm bool) ([]string, []bool) {
	ti := s.Turns[turnID]
	cs := ti.ChangeSet
	if cs == nil && len(ti.Effects) == 0 {
		return []string{"apply: turn " + turnID + " has no change set"}, []bool{false}
	}
	cand := "candidate " + orDash(candidateID)
	if ti.CandidateHash != nil {
		cand += " · hash " + shortHash(*ti.CandidateHash)
	}
	title := "Apply the effects of turn " + turnID + "?"
	if cs != nil {
		title = "Apply change set " + cs.ID + " of turn " + turnID + "?"
	}
	lines := []string{title, cand}
	if line := reducedReviewLine(ti); line != "" {
		lines = append(lines, safeLine(line))
	}
	if cs != nil {
		state := cs.State
		if in.unsettled != "" {
			state = in.unsettled
		}
		lines = append(lines, "change set "+cs.ID+" · changes "+shortHash(cs.ChangesHash)+" · snapshot "+shortHash(cs.SnapshotHash)+" · state "+state)
	}
	lines = append(lines, "workspace "+safeLine(workspace))
	choices, noApply := "[a] Apply   [d] Discard   [n] Not now (esc)", "[d] Discard   [n] Not now (esc)"
	if huhForm {
		choices = "Choose Apply, Discard or Not now below: ↑/↓ then enter; esc is Not now"
		noApply = choices
	}
	if _, _, stopped := stoppingEffect(ti); stopped {
		choices = "[c] Continue with the next   [d] Discard the rest   [n] Not now (esc)"
		if huhForm {
			choices = "Choose Continue with the next, Discard the rest or Not now below: ↑/↓ then enter; esc is Not now"
		}
		lines = append(lines, choices)
	} else if why := applyBlock(ti, in); why != "" {
		lines = append(lines, "Apply is not available: "+why, noApply)
	} else {
		lines = append(lines, choices)
	}
	own := make([]bool, len(lines))
	if cs != nil {
		lines = append(lines, "", baseCheckLine(*cs, in.check))
		for _, p := range cs.Paths {
			lines = append(lines, safeLine(fmt.Sprintf("  %s (%s): ", p.Path, p.Op))+pathEffect(p, in.check, *cs))
		}
		own = make([]bool, len(lines))
		for _, p := range cs.Paths {
			lines = append(lines, "", fmt.Sprintf("%s (%s)", p.Path, p.Op))
			own = append(own, false, false)
			rows := pathDiffLines(p, in.content, in)
			lines = append(lines, rows...)
			for range rows {
				own = append(own, true)
			}
		}
	}
	lines = append(lines, effectsFormLines(s, ti, in)...)
	for len(own) < len(lines) {
		own = append(own, false)
	}
	return lines, own
}

// changeResultText is a change set's state and each path's own outcome after
// an apply or a discard, so a discard after a partial apply still names the
// files that were changed and the ones that were not.
func changeResultText(verb, turnID, changeSetID string, state string, paths []wire.ChangePath) string {
	parts := make([]string, 0, len(paths))
	for _, p := range paths {
		parts = append(parts, p.Path+" "+outcomeText(state, p.Outcome))
	}
	text := fmt.Sprintf("%s change set %s of turn %s: %s", verb, changeSetID, turnID, state)
	if len(parts) > 0 {
		text += " (" + strings.Join(parts, "; ") + ")"
	}
	return text
}

// applyResultText is changeResultText for a turn that may have an effect set too:
// the change set's line when there is one, then the effect set's.
func applyResultText(verb, turnID, changeSetID, state string, paths []wire.ChangePath, effectsState string, effects []wire.EffectResult) string {
	var text string
	if changeSetID != "" {
		text = changeResultText(verb, turnID, changeSetID, state, paths)
	} else {
		text = fmt.Sprintf("%s the effects of turn %s", verb, turnID)
	}
	if fx := effectsResultText(effectsState, effects); fx != "" {
		text += " · " + fx
	}
	return text
}

// openApplyForm opens the form for the turn on screen, refusing when there
// is nothing to apply.
func (a *App) openApplyForm() tea.Cmd {
	turn := a.commandTurn()
	ti, ok := a.state.Turns[turn]
	switch {
	case !ok || turn == "":
		a.refusal = "no turn to apply; nothing sent"
		return nil
	case ti.ChangeSet == nil && len(ti.Effects) == 0:
		a.refusal = "turn " + turn + " has no change set; nothing sent"
		return nil
	case a.cl == nil:
		a.refusal = "engine: not connected"
		return nil
	case ti.ChangeSet != nil && !a.settled(turn):
		a.say(notSettledLine(ti.ChangeSet.ID))
		return a.touchRecord(turn)
	case ti.ChangeSet == nil && !a.settled(turn):
		// The question of an effect-only turn rests on its record too.
		a.say(effectsNotSettledLine(turn))
		return a.touchRecord(turn)
	case ti.ChangeSet != nil && !admitsCommand(ti, false):
		a.say(notAdmittedLine(ti.ChangeSet.ID, ti.ChangeSet.State, false))
		return nil
	case ti.ChangeSet == nil && !effectSetOpen(ti.EffectsState):
		a.refusal = "effect set is " + ti.EffectsState + "; nothing to apply"
		return nil
	}
	a.cancelSearch()
	a.applyForm = &applyForm{turn: turn, changeSet: changeSetID(ti)}
	a.refusal = ""
	a.panelRow = 0
	var start tea.Cmd
	if a.plainMode() {
		if _, _, stopped := stoppingEffect(ti); stopped {
			a.setPrompt(stoppedPrompt)
		} else {
			a.setPrompt(applyPrompt)
		}
	} else {
		_, _, stopped := stoppingEffect(ti)
		start = a.applyForm.newHuhForm(stopped)
	}
	a.refreshApplyForm()
	var where tea.Cmd
	if a.whereStale(turn) {
		where = a.touchWhere(turn)
	}
	return tea.Batch(start, a.fetchEvidenceContent(), a.checkBase(turn), where)
}

// workspaceDir is the workspace the engine applies in.
func (a *App) workspaceDir() string {
	if a.workDir != "" {
		return a.workDir
	}
	wd, _ := os.Getwd()
	return wd
}

// refreshApplyForm redraws the form from the current state, which moves as
// diffs load and the base check finishes. A form whose change set is gone says
// so and offers only Not now.
func (a *App) refreshApplyForm() {
	f := a.applyForm
	if f == nil {
		return
	}
	ti := a.state.Turns[f.turn]
	if changeSetID(ti) != f.changeSet {
		a.panel = []string{"The change set this form was opened for is no longer the turn's.", "[n] Not now (esc); run /apply again."}
		f.own = nil
		return
	}
	// The form is the turn's and change set's it was opened for, whichever turn
	// is on screen. When its change set settles where apply is not admitted, it closes.
	if ti.ChangeSet != nil && a.settled(f.turn) && !admitsCommand(ti, false) {
		a.closeApplyForm(notAdmittedLine(ti.ChangeSet.ID, ti.ChangeSet.State, false))
		return
	}
	in := changesInput{content: a.content, check: a.baseChecks[f.turn], width: a.width, colour: !a.plainMode(), unsettled: a.changeSetWord(f.turn), where: a.effectWhereOf(f.turn)}
	a.panel, f.own = applyFormWithOwn(a.state, f.turn, a.candidateIDByTurn[f.turn], a.workspaceDir(), in, f.huhForm != nil)
	if f.notice != "" {
		notice := wrapSafeRow(f.notice, a.width)
		a.panel = append(notice, a.panel...)
		f.own = append(make([]bool, len(notice)), f.own...)
	}
}

// closeApplyForm takes the form down without sending anything.
func (a *App) closeApplyForm(why string) {
	a.applyForm = nil
	a.panel, a.panelRow = nil, 0
	a.setPrompt(defaultPrompt)
	a.refusal = ""
	if why != "" {
		a.say(why)
	}
}

// applyDoneMsg is the engine's reply or refusal to an apply or discard this
// App sent. Whatever it says, the turn's record is read again: the engine's
// answer is only a text, and the record is what the tabs show.
type applyDoneMsg struct {
	gen       int
	turn      string
	changeSet string
	discard   bool
	text      string
	err       error
}

// sendApply sends apply or discard for the turn and reports the change set's
// state and each path's outcome.
func (a *App) sendApply(turn, changeSet string, discard bool) tea.Cmd {
	return a.sendApplyAfter(turn, changeSet, discard, "")
}

// sendApplyAfter is sendApply for an apply that acknowledges the stopping
// effect of a stopped set first: continueAfter names it.
func (a *App) sendApplyAfter(turn, changeSet string, discard bool, continueAfter string) tea.Cmd {
	gen, cl := a.gen, a.cl
	// Sending is a moment of the change set: it is unsettled from now until the
	// command completes and the read that follows lands.
	a.commandStarted(turn, changeSet)
	if discard {
		a.discardStarted(turn, changeSet)
	}
	send := func() tea.Msg {
		done := applyDoneMsg{gen: gen, turn: turn, changeSet: changeSet, discard: discard}
		if discard {
			r, err := cl.Discard(context.Background(), turn)
			if err != nil {
				done.err = err
				return done
			}
			done.text = applyResultText("discarded", turn, changeSet, r.State, r.Paths, r.EffectsState, nil)
			return done
		}
		r, err := cl.ApplyAfter(context.Background(), turn, continueAfter)
		if err != nil {
			done.err = err
			return done
		}
		done.text = applyResultText("applied", turn, changeSet, r.State, r.Paths, r.EffectsState, r.Effects)
		return done
	}
	return tea.Batch(send, a.beginRead(turn))
}

// onApplyDone shows what the engine answered and reads the turn's record
// again, so the changes tab and the apply form show the engine's state and not
// the copy held from before. A refusal is shown as the engine gave it; if the
// state the record then settles in does not admit the command, the sentence
// for that state is shown in its place.
func (a *App) onApplyDone(msg applyDoneMsg) (tea.Model, tea.Cmd) {
	if msg.gen != a.gen {
		return a, nil
	}
	a.commandFinished(msg.turn, msg.changeSet)
	if msg.discard {
		a.discardFinished(msg.turn, msg.changeSet)
	}
	line := msg.text
	if msg.err != nil {
		line = formatRefusal(msg.err)
		if msg.changeSet != "" {
			a.refused = append(a.refused, refusedCommand{turn: msg.turn, changeSet: msg.changeSet, discard: msg.discard})
		}
	}
	a.say(line)
	if a.cl == nil {
		return a, nil
	}
	return a, a.beginRead(msg.turn)
}

// The colours of a diff are the style table's rows "diff add" and "diff
// remove": the approve and block text colours on their own backgrounds, as
// light and dark pairs; headers are dim. The + and - stay, so no meaning rests
// on colour.
var (
	diffAddStyle = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "#116329", Dark: "#7fd88f"}).
			Background(lipgloss.AdaptiveColor{Light: "#dafbe1", Dark: "#14261a"})
	diffRemoveStyle = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "#a40e26", Dark: "#f07178"}).
			Background(lipgloss.AdaptiveColor{Light: "#ffebe9", Dark: "#2a171b"})
	diffDimStyle = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "#59636e", Dark: "#8b93a1"})
	// selectionStyle is the style table's row "selection": a background only.
	selectionStyle = lipgloss.NewStyle().
			Background(lipgloss.AdaptiveColor{Light: "#e3e8f0", Dark: "#1e2433"})
)

// diffRows draws one diff line as rows no wider than in.width. A line of
// added, removed or context text repeats its first character at the start of
// each continuation row, so such a row cannot read as context; a header or
// the no-newline marker continues on rows marked ↳, so it cannot read as a
// diff line. With colour on every row of an added, removed, header or marker
// line is styled on its own and closed.
func diffRows(l diffLine, in changesInput) []string {
	toks := diffLineTokens(l.text)
	var rows []string
	switch l.kind {
	case diffContextKind, diffAddKind, diffRemoveKind:
		lead := toks[0].text
		rows = wrapTokens(toks[1:], rowRoom(in.width-1))
		for i, r := range rows {
			rows[i] = lead + r
		}
	default:
		rows = markedTokenRows(toks, in.width)
	}
	if !in.colour || l.kind == diffContextKind {
		return rows
	}
	style := diffDimStyle
	switch l.kind {
	case diffAddKind:
		style = diffAddStyle
	case diffRemoveKind:
		style = diffRemoveStyle
	}
	for i, r := range rows {
		rows[i] = style.Render(r)
	}
	return rows
}

// markedRows wraps one already-safe line to the width, never splitting the
// visible replacement of an escape: the first row holds the width, and each
// continuation row begins with ↳ and a space and holds the width less two.
// Width 0 leaves the line on one row.
func markedRows(line string, width int) []string {
	return markedTokenRows(safeRowTokens(line), width)
}

// markedTokenRows is markedRows for units already split.
func markedTokenRows(toks []safeToken, width int) []string {
	if width <= 0 {
		return wrapTokens(toks, rowRoom(0))
	}
	first := rowRoom(width)
	var cur []safeToken
	used := 0
	i := 0
	for ; i < len(toks); i++ {
		if used > 0 && used+toks[i].width > first {
			break
		}
		cur = append(cur, toks[i])
		used += toks[i].width
	}
	rows := wrapTokens(cur, first)
	if i < len(toks) {
		for _, r := range wrapTokens(toks[i:], rowRoom(width-2)) {
			rows = append(rows, entryMarkRows+r)
		}
	}
	return rows
}

// safeRowTokens splits an already-safe line into its units, a visible
// replacement being one unit.
func safeRowTokens(line string) []safeToken {
	var toks []safeToken
	for len(line) > 0 {
		if m := visibleEscape.FindString(line); m != "" {
			toks = append(toks, safeToken{text: m, width: len(m)})
			line = line[len(m):]
			continue
		}
		r, size := utf8.DecodeRuneInString(line)
		toks = append(toks, safeToken{text: line[:size], width: max(runewidth.RuneWidth(r), 0)})
		line = line[size:]
	}
	return toks
}

// wrapSafeRow wraps one already-safe line to the width, never splitting the
// visible replacement of an escape.
func wrapSafeRow(line string, width int) []string {
	return wrapTokens(safeRowTokens(line), rowRoom(width))
}

// visibleEscape is how safe text writes an escaped byte or character, at the
// start of the string.
var visibleEscape = regexp.MustCompile(`^(\\x[0-9a-f]{2}|\\u[0-9a-f]{4})`)

// diffLineTokens is the line's tokens with a line feed written as its escape.
func diffLineTokens(text string) []safeToken {
	toks := safeTokens([]byte(text))
	for i, t := range toks {
		if t.nl {
			toks[i] = safeToken{text: "\\x0a", width: 4}
		}
	}
	return toks
}

// rowRoom is the cells a row may hold: no limit for width 0, and never less
// than the widest escape, so a narrow terminal still makes progress.
func rowRoom(width int) int {
	if width <= 0 {
		return math.MaxInt / 2
	}
	return max(width, 6)
}
