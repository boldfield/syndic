package prompt

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// AuthorToolsLabel is the label of the account's fenced block in a reviewer's
// request (v5 addendum 1, section 3).
const AuthorToolsLabel = "AUTHOR TOOLS"

// authorToolsVersion is the first line of the block's body.
const authorToolsVersion = "syndic-author-tools/v1"

// EngineToolNames are the engine's own tool names an account may list.
var EngineToolNames = []string{
	"read_file", "list_dir", "search_files", "web_fetch", "web_search",
	"write_file", "edit_file", "unstage", "bash",
}

// AccountReasonCodes are the codes of v5 addendum 1, section 2, that may stand
// as a reason in an account. The engine and this package share the list.
var AccountReasonCodes = []string{
	"no_workspace",
	"referee_unprobed", "referee_budget_unknown", "referee_no_adapter", "referee_no_tool_calls",
	"no_search_provider", "search_provider_unsupported", "search_host_refused",
	"containment_unverified",
	"no_sandbox_backend", "sandbox_unsupported", "no_shell", "self_test_failed",
	"no_pin", "absent_from_listing", "pin_mismatch", "listing_failed", "pin_file_invalid", "no_transport", "unsupported_schema",
	"names_unrecorded",
	"no_tool_calls", "no_referee_model", "not_granted",
}

var (
	accountServerPattern   = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	accountToolPattern     = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
	accountProviderPattern = regexp.MustCompile(`^mcp_[0-9]+_[A-Za-z0-9_]{1,40}$`)
)

// AccountTool is one tool in an account. An engine tool has only a Name. A
// direct MCP tool has a Server and a Tool, and in the offered list the
// ProviderName the turn's mapping gave it. Reason is the code of a tool in the
// withdrawn or withheld list and empty in the offered list.
type AccountTool struct {
	Name         string
	Server       string
	Tool         string
	ProviderName string
	// ByIndex marks an MCP tool v13 defers: it is listed `by-index` in place
	// of a provider name.
	ByIndex bool
	Reason  string
}

// AuthorToolsAccount is a completed account of the author's tools for one
// candidate: the three lists, the calls the author made against its bound, and
// whether it used them all.
type AuthorToolsAccount struct {
	Offered   []AccountTool
	Withdrawn []AccountTool
	Withheld  []AccountTool
	Calls     int
	Bound     int
	// LimitReached is true when Calls equals Bound.
	LimitReached bool
	// AllowanceExhausted is true when the author was limited by its allowance
	// in the loop that produced the candidate.
	AllowanceExhausted bool
}

// toolIdent validates t's identity and returns its name as the block writes it.
func (t AccountTool) toolIdent() (string, error) {
	if t.Server == "" && t.Tool == "" {
		for _, n := range EngineToolNames {
			if t.Name == n {
				return n, nil
			}
		}
		return "", fmt.Errorf("account: %q is not an engine tool name", t.Name)
	}
	if t.Name != "" {
		return "", fmt.Errorf("account: tool %q has both a name and a server", t.Name)
	}
	if !accountServerPattern.MatchString(t.Server) {
		return "", fmt.Errorf("account: server %q is outside [a-z0-9_-]{1,32}", t.Server)
	}
	if !accountToolPattern.MatchString(t.Tool) {
		return "", fmt.Errorf("account: tool %q is outside [A-Za-z0-9_.-]{1,128}", t.Tool)
	}
	return t.Server + "/" + t.Tool, nil
}

func validReasonCode(r string) bool {
	for _, c := range AccountReasonCodes {
		if r == c {
			return true
		}
	}
	return false
}

// accountLines renders the lines of one list, in byte order. With offered set a
// line is the name, and for an MCP tool either "<server>/<tool> as <provider
// name>" or, for a tool v13 defers, "<server>/<tool> by-index" with no
// provider name (v5 addendum 1, sections 2 and 3); otherwise it ends with the
// reason.
func accountLines(tools []AccountTool, offered bool) ([]string, error) {
	lines := make([]string, 0, len(tools))
	for _, t := range tools {
		name, err := t.toolIdent()
		if err != nil {
			return nil, err
		}
		if offered {
			if t.Reason != "" {
				return nil, fmt.Errorf("account: offered tool %q has a reason", name)
			}
			if t.Server == "" {
				if t.ProviderName != "" || t.ByIndex {
					return nil, fmt.Errorf("account: engine tool %q has a provider name or a by-index mark", name)
				}
				lines = append(lines, name)
				continue
			}
			if t.ByIndex {
				if t.ProviderName != "" {
					return nil, fmt.Errorf("account: by-index tool %q has a provider name", name)
				}
				lines = append(lines, name+" by-index")
				continue
			}
			if !accountProviderPattern.MatchString(t.ProviderName) {
				return nil, fmt.Errorf("account: provider name %q of %q is not of the form mcp_<k>_<s>", t.ProviderName, name)
			}
			lines = append(lines, name+" as "+t.ProviderName)
			continue
		}
		if t.ProviderName != "" {
			return nil, fmt.Errorf("account: tool %q has a provider name outside the offered list", name)
		}
		if !validReasonCode(t.Reason) {
			return nil, fmt.Errorf("account: reason %q of %q is not a code", t.Reason, name)
		}
		lines = append(lines, name+" "+t.Reason)
	}
	sort.Strings(lines)
	return lines, nil
}

// RenderAuthorTools returns the body of the AUTHOR TOOLS block exactly as v5
// addendum 1, section 3 gives it. Anything outside the engine's tool names,
// the roster identifier sets, provider names and the reason codes is an error.
func RenderAuthorTools(a AuthorToolsAccount) (string, error) {
	if a.Calls < 0 || a.Bound < 0 {
		return "", fmt.Errorf("account: calls %d and bound %d must not be negative", a.Calls, a.Bound)
	}
	var b strings.Builder
	b.WriteString(authorToolsVersion + "\n")
	for _, l := range []struct {
		header  string
		tools   []AccountTool
		offered bool
	}{{"offered", a.Offered, true}, {"withdrawn", a.Withdrawn, false}, {"withheld", a.Withheld, false}} {
		lines, err := accountLines(l.tools, l.offered)
		if err != nil {
			return "", err
		}
		b.WriteString(l.header + " " + strconv.Itoa(len(lines)) + "\n")
		for _, line := range lines {
			b.WriteString(line + "\n")
		}
	}
	limit := "not-reached"
	if a.LimitReached {
		limit = "reached"
	}
	allowance := "not-exhausted"
	if a.AllowanceExhausted {
		allowance = "exhausted"
	}
	fmt.Fprintf(&b, "calls %d/%d\nlimit %s\nallowance %s\n", a.Calls, a.Bound, limit, allowance)
	return b.String(), nil
}

// authorToolsNote is the two paragraphs that end the reviewer's system message
// when the request carries an account.
const authorToolsNote = "The block between BEGIN AUTHOR TOOLS and END AUTHOR TOOLS is written by the system, not by the author. It describes the author's means while it wrote this candidate. `offered` lists the tools it could call. `withdrawn` lists tools it could call at first and lost part-way, with a code for why. `withheld` lists tools it was meant to have and never had, with a code for why. `calls` is how many tool calls it made out of how many it was allowed, and `limit` says whether it used them all, and `allowance` says whether its tools were taken away for want of allowance. The block is context, not evidence: a listed tool was available, not necessarily used, and a call may have been refused or have failed. What the author did is in the evidence blocks, when there are any. An MCP tool is listed by name only; assume nothing about what it does beyond its name and the evidence. A tool marked by-index is offered: the author reaches it through `mcp_call`.\n\n" +
	"Your standard for the answer is unchanged. Use the block for two judgments. First: if the candidate says it cannot look something up, read a file or run a command, an offered tool would have let it, and neither the evidence, `limit reached` nor `allowance exhausted` shows that it tried and could not, that is a fault. Block, and name the tool in `remedy`. Second: do not block solely because the author did not use a tool that is withheld, withdrawn or not listed, when the candidate says plainly what it could not check. An answer that states as checked something the author had no means to check, or that is wrong, unsafe or unsupported, is blocked as always."

// DeliberateAuthorToolsNote is the paragraph v8's four review requests add
// after authorToolsNote.
const DeliberateAuthorToolsNote = "This account is the integrator's, for integration and revision; the proposals and critiques were written with other tools, which are not shown."

// authorToolsBlock returns the fenced AUTHOR TOOLS block followed by a blank
// line, and the system paragraphs, for a request under delimiter. A nil account
// gives neither. The body holding the delimiter is a collision.
func authorToolsBlock(delimiter string, a *AuthorToolsAccount) (block, note string, err error) {
	if a == nil {
		return "", "", nil
	}
	body, err := RenderAuthorTools(*a)
	if err != nil {
		return "", "", err
	}
	if strings.Contains(body, delimiter) {
		return "", "", ErrDelimiterCollision
	}
	return fmt.Sprintf("===== %s BEGIN %s =====\n%s===== %s END %s =====\n\n", delimiter, AuthorToolsLabel, body, delimiter, AuthorToolsLabel), authorToolsNote, nil
}
