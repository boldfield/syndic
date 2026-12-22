package tui

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"
)

// commandHandler runs a command. It reports a problem by setting a.refusal.
type commandHandler func(a *App, args []string) tea.Cmd

var commands = map[string]commandHandler{
	"quit":            cmdQuit,
	resumeCommandName: cmdResume,
	"suspend":         cmdSuspend,
	"mode":            cmdMode,
	"auto":            cmdAuto,
	"quick":           cmdQuick,
	"participants":    cmdParticipants,
	"cancel":          cmdCancel,
	"why":             cmdWhy,
	"override":        cmdOverride,
	"release":         cmdRelease,
	"drafts":          cmdDrafts,
	"raw":             cmdRaw,
	"notify":          cmdNotify,
	"mouse":           cmdMouse,
	"help":            cmdHelp,
	"new":             cmdNew,
	"conversations":   cmdConversations,
	"workspaces":      cmdWorkspaces,
	"switch":          cmdSwitch,
	"trim":            cmdTrim,
	"retry":           cmdRetry,
	"rounds":          cmdRounds,
	"budget":          cmdBudget,
	"apply":           cmdApply,
	"discard":         cmdDiscard,
	"name":            cmdNameUnrecognised,
	"hide":            cmdHide,
	"unhide":          cmdUnhide,
	"reload":          cmdReload,
	"sandbox":         cmdSandbox,
}

// commandHelp is one line per command, in the order /help lists them.
var commandHelp = []string{
	"/name [<text>|--clear]    show, set or remove this conversation's name",
	"/hide                     hide this conversation and leave it for a new one",
	"/unhide                   show this conversation again; it stays open",
	"/sandbox [on|off]         sandbox opt-out: show; off asks, then sets; on removes",
	"/new                      start a new conversation; a running turn continues",
	"/conversations            list conversations; other directories dimmed",
	"/workspaces               list workspaces, latest activity first; read-only",
	"/switch <id or name>      open a conversation by id, prefix or name",
	"/trim <turn>              leave the turns before this one out of later history",
	"/retry [<turn>]           submit a turn again, with its candidate",
	"/rounds [n]               show, or set for this process, the revisions per turn",
	"/budget                   tokens reserved, charged and the limit of the turn",
	"/apply                    show the frozen diff, then apply, discard or not now",
	"/discard                  discard the change set; outcomes stay recorded",
	"/mode <preset>            use the preset for the next submit only",
	"/auto on|off              let the selector choose the mode, for this process",
	"/quick <name>|off         select or deselect a quick profile for this process",
	"/participants             show the participants tab",
	"/cancel                   cancel the open turn",
	"/why                      why the current or last turn ended, with the detail",
	"/override <reason>        accept an incomplete turn's candidate, with a reason",
	"/release <pool> [attempt] release held capacity, after a confirmation",
	"/drafts on|off            show or hide the author's unreviewed draft",
	"/raw on|off               show answers unrendered (on) or as Markdown (off)",
	"/notify on|off            ring the terminal on a live terminal event",
	"/mouse on|off             enable or disable mouse input for tabs and drawer",
	"/reload [force]           restart under the roster on disk; force ends a turn",
	"/resume [<what>]          reconnect; or resume a participant, endpoint or scope",
	"/suspend <what> <reason>  suspend <participant>|endpoint <n>; asks first",
	"/quit                     leave; an open turn keeps running",
	"/help                     this list",
}

// flagHelp is one line per flag, in the order /help lists them.
var flagHelp = []string{
	"--new                     start with an empty conversation",
	"--conversation <selector> open a conversation by id, prefix or name",
	"--rounds [n]              revisions allowed per turn, 0 to 5",
	"--auto                    start with the selector choosing the mode",
	"--notify                  ring the terminal on a live terminal event",
	"--mouse                   enable mouse input for tabs and drawer",
}

// HelpFlagLines returns the flag lines /help shows.
func HelpFlagLines() []string { return append([]string(nil), flagHelp...) }

// keyHelp is one line per key, in the order /help lists them.
var keyHelp = []string{
	"Tab, Shift+Tab            switch tabs",
	"Tab (command list open)   complete the selected command",
	"Up, Down (command list)   select a command without editing the input",
	"@ (typed word)            open a list of matching workspace files",
	"Tab (file list open)      attach the selected file as a token",
	"Up, Down (file list)      select a file without editing the input",
	"?                         on an empty input, show or hide a line of keys",
	"Ctrl+O                    open or close the reviews drawer on the chat tab",
	"Up, Down (drawer)         choose the turn; its input line is highlighted",
	"Left, Right (drawer)      choose the round",
	"PgUp, PgDn (drawer)       scroll the drawer",
	"/ (conversation list)     filter the list; letters, n included, edit the filter",
	"Up, Down (conversations)  select a conversation of this directory",
	"Enter (conversations)     switch to the selected conversation",
	"n (conversations)         start a new conversation",
	"h (conversation list)     default or inclusive listing",
	"h (workspaces)            default or inclusive listing, with counts of hidden",
	"x (conversation list)     hide or show the selected conversation",
	"Tab (conversation list)   keys back from the filter",
	"Up, Down                  scroll a tab or this panel; select a participant",
	"PgUp, PgDn                scroll the active tab, or this panel",
	"Home, End (transcript)    go to the first or the last line",
	"Enter                     submit the input, or run the command",
	"Alt+Enter                 insert a newline; a multi-line paste is kept as typed",
	"Ctrl+A, Ctrl+E            move to line start, line end",
	"Ctrl+B, Ctrl+F            back, forward one character",
	"Left, Right               back, forward one character",
	"Alt+B, Alt+F              move back, forward one word",
	"Ctrl+H                    delete the character before the cursor",
	"Alt+D, Alt+Delete         cut the word after the cursor",
	"Alt+Backspace             cut the word before the cursor",
	"Ctrl+T                    transpose the characters around the cursor",
	"Alt+U, Alt+L, Alt+C       upper-case, lower-case, capitalise the word",
	"Ctrl+K, Ctrl+U, Ctrl+W    cut to line end, line start, word back",
	"Ctrl+Y                    paste what was cut; cuts in a row add up",
	"Ctrl+_                    undo the last change to the input",
	"Ctrl+P                    first row: recall the previous submission; else up",
	"Ctrl+N                    last row: recall the next one or the draft; else down",
	"Ctrl+R                    search the history backwards; Enter keeps the match",
	"Ctrl+C                    clear the input; on an empty one, twice to detach",
	"Ctrl+D                    delete under cursor; if empty, twice to detach",
	"Esc                       close this panel, a list or the drawer",
	"y, n                      answer a yes/no question; Esc answers no",
	"Detaching never cancels a turn; only /cancel does.",
}

// isCommand reports whether the input line is a command rather than a prompt.
func isCommand(line string) bool { return strings.HasPrefix(line, "/") }

// dispatch runs the command named by line, which starts with "/".
func dispatch(a *App, line string) tea.Cmd {
	// /name takes its argument from the input as it stands, before any
	// splitting into words.
	if arg, ok := nameArgument(line); ok {
		return cmdName(a, arg)
	}
	name, args := commandWords(line)
	if name == "/switch" {
		return cmdSwitchLine(a, strings.TrimPrefix(line, "/switch"))
	}
	h, ok := commands[strings.TrimPrefix(name, "/")]
	if !ok {
		a.refusal = "unknown command: " + name + " (try /help)"
		return nil
	}
	return h(a, args)
}

// commandWords splits a command line into the command's name, "/" when the
// line has no word, and the words after it. dispatch reads every typed line
// this way, and the participants tab reads each command line it would print
// the same way before printing it (OQ-24).
func commandWords(line string) (name string, args []string) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return "/", nil
	}
	return fields[0], fields[1:]
}

// resumeReading reads a whole line as a typed one is read: isCommand, then
// dispatch (the /name form first, then the words and the command's name),
// then cmdResume and parseResume. ok is true only when the line is a /resume
// that would send a request, and req is that request. It is false for a line
// that is not a command, for any other command, for the bare /resume, which
// reconnects, and for a line that is refused. The participants tab reads
// each command line it would print this way and prints it only when the
// reading is the row's own request (OQ-24).
func resumeReading(line string) (req wire.ResumeRequest, ok bool) {
	if !isCommand(line) {
		return req, false
	}
	if _, isName := nameArgument(line); isName {
		return req, false
	}
	name, args := commandWords(line)
	if strings.TrimPrefix(name, "/") != resumeCommandName || len(args) == 0 {
		return req, false
	}
	req, _, refusal := parseResume(args)
	return req, refusal == ""
}

func cmdQuit(a *App, _ []string) tea.Cmd { return a.quit() }

// resumeCommandName is /resume's name in the command table.
const resumeCommandName = "resume"

// clearCooldownWord is the last word of a /resume that also clears cooldowns.
const clearCooldownWord = "clear-cooldown"

const resumeUsage = "usage: /resume | /resume <participant> [clear-cooldown] | /resume participant <id> [clear-cooldown] | /resume endpoint <name> | /resume scope <name> clear-cooldown"

// endpointClearCooldown answers /resume endpoint <name> clear-cooldown. The
// engine clears cooldowns for a participant, a member or a scope and refuses
// the request for an endpoint (v10 delta, section 3; OQ-20), so nothing is
// sent and the forms that clear are named.
const endpointClearCooldown = "clear-cooldown is accepted with a participant or a scope: /resume <participant> clear-cooldown | /resume scope <name> clear-cooldown"

// The words of /resume and /suspend (OQ-21). The roster reserves no name, so
// "participant", "endpoint", "scope" and "clear-cooldown" are each a valid id
// of a participant, name of an endpoint or name of a scope. The grammar is
// therefore positional and never consults the roster: the first word after
// the command is read as a target word or as a participant's id by what it
// is, not by what the roster has. A participant whose id is one of the
// target words is named as "participant <id>"; the bare form cannot name it.
const (
	wordParticipant = "participant"
	wordEndpoint    = "endpoint"
	wordScope       = "scope"
)

// isTargetWord reports whether the word begins a named form, "participant
// <id>", "endpoint <name>" or "scope <name>" (OQ-21).
func isTargetWord(w string) bool {
	return w == wordParticipant || w == wordEndpoint || w == wordScope
}

// target reads the words of a /resume or /suspend up to and including its
// target (OQ-21). When the first word is a target word, the next word is the
// name, whatever it is, and kind is that word; otherwise the first word is a
// participant's id and kind is "participant". rest is every word after the
// target. ok is false when there is no first word, or a target word has no
// name after it.
func target(args []string) (kind, name string, rest []string, ok bool) {
	if len(args) == 0 {
		return "", "", nil, false
	}
	if isTargetWord(args[0]) {
		if len(args) < 2 {
			return args[0], "", nil, false
		}
		return args[0], args[1], args[2:], true
	}
	return wordParticipant, args[0], args[1:], true
}

// cmdResume with no argument forces the same reconnect a lost connection
// gets. With arguments it is the operator's resume (v10 delta, section 4):
// a participant's suspended rows, or an endpoint's row, move to trial; with
// clear-cooldown the cooldowns that stop the participant, or every cooldown
// of a named scope, are deleted too, after a confirmation. The reply's rows
// are shown.
func cmdResume(a *App, args []string) tea.Cmd {
	if len(args) == 0 {
		return a.reconnect()
	}
	req, what, refusal := parseResume(args)
	if refusal != "" {
		a.refusal = refusal
		return nil
	}
	return resumeCmd(a, req, what)
}

// parseResume reads a /resume's words as the request and the target it
// names, "participant <id>", "endpoint <name>" or "scope <name>", or as the
// refusal to show. The grammar is positional (OQ-21): the target is read by
// target, and one further word may follow it, only clear-cooldown, which is
// accepted after a participant, required after a scope and refused after an
// endpoint (OQ-20). Every /resume line the participants tab prints is one of
// these forms, and the tab names a participant whose id is a target word as
// "participant <id>", so each line is read as the row it was printed for.
func parseResume(args []string) (req wire.ResumeRequest, what, refusal string) {
	kind, name, rest, ok := target(args)
	if !ok || len(rest) > 1 || len(rest) == 1 && rest[0] != clearCooldownWord {
		return req, "", resumeUsage
	}
	clear := len(rest) == 1
	what = kind + " " + name
	switch kind {
	case wordParticipant:
		req.Participant, req.ClearCooldown = &name, clear
	case wordEndpoint:
		if clear {
			return req, "", endpointClearCooldown
		}
		req.Endpoint = &name
	case wordScope:
		if !clear {
			return req, "", resumeUsage
		}
		req.Scope, req.ClearCooldown = &name, true
	}
	return req, what, ""
}

// resumeCmd sends the resume, after a confirmation when it clears cooldowns,
// and shows the reply's rows. what names the kind of target with its name,
// so the confirmation and the answer say which participant, endpoint or
// scope they are about (OQ-21).
func resumeCmd(a *App, req wire.ResumeRequest, what string) tea.Cmd {
	if a.cl == nil {
		a.refusal = "engine: not connected"
		return nil
	}
	gen, cl := a.gen, a.cl
	send := func(*App) tea.Cmd {
		return func() tea.Msg {
			reply, err := cl.Resume(context.Background(), req)
			if err != nil {
				return commandMsg{gen: gen, err: err}
			}
			return commandMsg{gen: gen, text: resumeText(what, req, reply)}
		}
	}
	if !req.ClearCooldown {
		return send(a)
	}
	ask := "resume " + what + " and clear the cooldowns that stop it?"
	if req.Scope != nil {
		ask = "clear every cooldown of " + what + "?"
	}
	a.ask(&question{
		lines: []string{
			safeLine(ask),
			"A cooldown is the provider's stated wait. Clearing it says the limit is gone;",
			"the next send may be refused again, and the cooldown recorded again.",
			"",
			"Clear the cooldown? (y/n)",
		},
		yes: send,
		no: func(a *App) tea.Cmd {
			a.refusal = "resume cancelled; nothing sent"
			return nil
		},
	})
	return nil
}

// rowsText lists the rows a resume or suspend changed as
// "<endpoint>/<model>: <state>", or says none changed.
func rowsText(rows []wire.HealthRowRef) string {
	if len(rows) == 0 {
		return "no rows changed"
	}
	parts := make([]string, len(rows))
	for i, r := range rows {
		parts[i] = r.Endpoint + "/" + r.Model + ": " + r.State
	}
	return strings.Join(parts, ", ")
}

// resumeText is the line a resume reply shows: the target, the rows moved
// and, when asked for, the cooldowns cleared.
func resumeText(what string, req wire.ResumeRequest, reply wire.ResumeReply) string {
	text := "resumed " + what + ": " + rowsText(reply.Rows)
	if req.Scope != nil {
		text = what // a scope has no rows to move
	}
	if req.ClearCooldown {
		noun := "cooldowns"
		if reply.CooldownsCleared == 1 {
			noun = "cooldown"
		}
		text += fmt.Sprintf("; %d %s cleared", reply.CooldownsCleared, noun)
	}
	return safeLine(text)
}

const suspendUsage = "usage: /suspend <participant> <reason> | /suspend participant <id> <reason> | /suspend endpoint <name> <reason>"

// cmdSuspend suspends a participant's member row, or an endpoint's row, with
// the reason, after a confirmation (v10 delta, sections 4 and 10). Until the
// confirmation is answered yes nothing is sent. The reply's rows are shown.
// The target is read as /resume reads it (target; OQ-21), as a participant
// or an endpoint; a scope cannot be suspended. Everything after the target
// is the reason, which may not be empty.
func cmdSuspend(a *App, args []string) tea.Cmd {
	kind, name, rest, ok := target(args)
	if !ok || kind == wordScope || len(rest) == 0 {
		a.refusal = suspendUsage
		return nil
	}
	req := wire.SuspendRequest{Reason: strings.Join(rest, " ")}
	if kind == wordEndpoint {
		req.Endpoint = &name
	} else {
		req.Participant = &name
	}
	what := kind + " " + name
	if a.cl == nil {
		a.refusal = "engine: not connected"
		return nil
	}
	gen, cl := a.gen, a.cl
	a.ask(&question{
		lines: []string{
			safeLine("suspend " + what + "?"),
			"No attempt is dispatched to it, an attempt waiting on it ends, and it is",
			"not checked, until /resume. A request already in flight is not cancelled.",
			safeLine("reason: " + req.Reason),
			"",
			safeLine("Suspend " + what + "? (y/n)"),
		},
		yes: func(*App) tea.Cmd {
			return func() tea.Msg {
				reply, err := cl.Suspend(context.Background(), req)
				if err != nil {
					return commandMsg{gen: gen, err: err}
				}
				return commandMsg{gen: gen, text: safeLine("suspended " + what + ": " + rowsText(reply.Rows))}
			}
		},
		no: func(a *App) tea.Cmd {
			a.refusal = "suspend cancelled; nothing sent"
			return nil
		},
	})
	return nil
}

func cmdHelp(a *App, _ []string) tea.Cmd {
	a.panel = append([]string{"commands:"}, commandHelp...)
	a.panel = append(append(a.panel, "", "flags:"), flagHelp...)
	a.panel = append(append(a.panel, "", "keys:"), keyHelp...)
	return nil
}

func cmdParticipants(a *App, _ []string) tea.Cmd {
	a.tab = tabParticipants
	a.chatFollow.End()
	a.panel = nil
	return nil
}

// knownPresets is the preset list status reports for the current roster.
func knownPresets(s State) []string {
	if s.Status == nil {
		return nil
	}
	out := append([]string(nil), s.Status.Presets...)
	sort.Strings(out)
	return out
}

func cmdMode(a *App, args []string) tea.Cmd {
	if len(args) != 1 {
		a.refusal = "usage: /mode <preset>"
		return nil
	}
	if a.state.Status == nil {
		a.refusal = "engine: not connected"
		return nil
	}
	known := knownPresets(a.state)
	for _, p := range known {
		if p == args[0] {
			a.state.NextPreset = p
			a.refusal = "next submit uses preset " + presetWithReviewer(a.state, p)
			return nil
		}
	}
	// The list separates names with commas, so the one-reviewer words go in
	// parentheses here.
	shown := make([]string, len(known))
	for i, p := range known {
		shown[i] = p
		if dp, ok := deliberatePresetNamed(a.state, p); ok && dp.OneNonAuthorReviewer {
			shown[i] = p + " (" + oneNonAuthorReviewer + ")"
		}
	}
	a.refusal = fmt.Sprintf("unknown preset %q; presets: %s", args[0], strings.Join(shown, ", "))
	return nil
}

func cmdQuick(a *App, args []string) tea.Cmd {
	if len(args) != 1 {
		a.refusal = "usage: /quick <name>|off"
		return nil
	}
	name := args[0]
	if name != "off" {
		if a.state.Status == nil {
			a.refusal = "engine: not connected"
			return nil
		}
		names := make([]string, 0, len(a.state.Status.QuickProfiles))
		for _, qp := range a.state.Status.QuickProfiles {
			names = append(names, qp.Name)
		}
		sort.Strings(names)
		if !slices.Contains(names, name) {
			a.refusal = fmt.Sprintf("unknown quick profile %q; profiles: %s", name, strings.Join(names, ", "))
			return nil
		}
	}
	a.quickSelection.Override = &name
	a.updateQuickProfileState()
	if name == "off" {
		a.refusal = "quick profile off for this process"
	} else {
		a.refusal = "quick profile " + name + " selected for this process"
	}
	return nil
}

func cmdDrafts(a *App, args []string) tea.Cmd {
	if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
		a.refusal = "usage: /drafts on|off"
		return nil
	}
	a.SetDraftsEnabled(args[0] == "on")
	a.refusal = "drafts " + args[0]
	return nil
}

func cmdRaw(a *App, args []string) tea.Cmd {
	if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
		a.refusal = "usage: /raw on|off"
		return nil
	}
	a.rawMode = args[0] == "on"
	a.refusal = "raw " + args[0]
	return nil
}

func cmdNotify(a *App, args []string) tea.Cmd {
	if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
		a.refusal = "usage: /notify on|off"
		return nil
	}
	a.notify = args[0] == "on"
	a.refusal = "notify " + args[0]
	return nil
}

func cmdMouse(a *App, args []string) tea.Cmd {
	if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
		a.refusal = "usage: /mouse on|off"
		return nil
	}
	if args[0] == "on" {
		if !a.mouseAllowed() || a.plainMode() {
			a.mouseEnabled = false
			a.refusal = "mouse: not available in plain mode"
			return nil
		}
		a.mouseEnabled = true
		a.refusal = "mouse on"
		return tea.EnableMouseCellMotion
	}
	a.mouseEnabled = false
	a.refusal = "mouse off"
	return tea.DisableMouse
}

// commandMsg is the outcome of a command that sent a request: the line to
// show on success, or the engine's refusal.
type commandMsg struct {
	gen  int
	text string
	err  error
}

func (a *App) onCommand(msg commandMsg) (tea.Model, tea.Cmd) {
	if msg.gen != a.gen {
		return a, nil
	}
	line := msg.text
	if msg.err != nil {
		line = formatRefusal(msg.err)
	}
	a.say(line)
	return a, nil
}

// say shows a command's one-line outcome. A line wider than the screen, as an
// engine refusal with many members can be, is shown whole in the panel and
// its first word stays on the message line; while a question owns the panel
// it is only clipped.
func (a *App) say(line string) {
	if a.question != nil || runewidth.StringWidth(line) <= a.width {
		a.refusal = line
		return
	}
	a.panel = []string{line}
	a.refusal = strings.TrimSuffix(strings.Fields(line)[0], ":")
}

// cmdApply opens the apply form: nothing is written until the human has the
// frozen diff on screen and chooses Apply.
func cmdApply(a *App, _ []string) tea.Cmd {
	if a.refuseWhileLoading() {
		return nil
	}
	return a.openApplyForm()
}

// refuseWhileLoading refuses /apply and /discard off the changes tab during a
// first load, when the turn they would name is not on screen (v6 addendum 8,
// section 2). It comes before every other refusal those commands make.
func (a *App) refuseWhileLoading() bool {
	if a.tab == tabChanges || !a.firstLoadInProgress() {
		return false
	}
	a.refusal = "the conversation is loading; nothing sent"
	return true
}

// cmdDiscard discards the change set of the turn on screen. It writes nothing
// and keeps every path's outcome.
func cmdDiscard(a *App, _ []string) tea.Cmd {
	if a.refuseWhileLoading() {
		return nil
	}
	turn := a.commandTurn()
	ti, ok := a.state.Turns[turn]
	switch {
	case !ok || turn == "" || (ti.ChangeSet == nil && len(ti.Effects) == 0):
		a.refusal = "no change set to discard; nothing sent"
		return nil
	case a.cl == nil:
		a.refusal = "engine: not connected"
		return nil
	case ti.ChangeSet != nil && !a.settled(turn):
		a.say(notSettledLine(ti.ChangeSet.ID))
		return a.touchRecord(turn)
	case ti.ChangeSet != nil && !discardable(ti):
		a.say(notAdmittedLine(ti.ChangeSet.ID, ti.ChangeSet.State, true))
		return nil
	case !discardable(ti):
		a.refusal = nothingToDiscard(ti)
		return nil
	}
	return a.sendApply(turn, changeSetID(ti), true)
}

func cmdCancel(a *App, _ []string) tea.Cmd {
	if a.state.CurrentTurn == "" {
		a.refusal = "no open turn; nothing sent"
		return nil
	}
	if a.cl == nil {
		a.refusal = "engine: not connected"
		return nil
	}
	gen, cl, turn := a.gen, a.cl, a.state.CurrentTurn
	return func() tea.Msg {
		if err := cl.Cancel(context.Background(), turn); err != nil {
			return commandMsg{gen: gen, err: err}
		}
		return commandMsg{gen: gen, text: "cancel sent for turn " + turn}
	}
}

func cmdOverride(a *App, args []string) tea.Cmd {
	reason := strings.Join(args, " ")
	turn := answerTurn(a.state)
	if turn == "" {
		a.refusal = "no turn to override; nothing sent"
		return nil
	}
	if a.cl == nil {
		a.refusal = "engine: not connected"
		return nil
	}

	// If a reason is provided on the command line, send directly
	if reason != "" {
		gen, cl := a.gen, a.cl
		return func() tea.Msg {
			if err := cl.Override(context.Background(), turn, reason); err != nil {
				return commandMsg{gen: gen, err: err}
			}
			return commandMsg{gen: gen, text: "turn " + turn + " overridden: " + reason}
		}
	}

	// No reason provided; open form
	p := &overridePrompt{turn: turn}
	return openReasonForm(a, []string{
		"override turn " + turn + "?",
		"Type a reason for the override and press enter; an empty reason requires esc to cancel.",
	}, p)
}

// approvalPrompt is a quick profile selection waiting for yes or no; the panel shows what it does.
type approvalPrompt struct {
	filePath         string
	profileName      string
	fileSHA256       string
	definitionSHA256 string
}

func cmdRelease(a *App, args []string) tea.Cmd {
	if len(args) < 1 || len(args) > 2 {
		a.refusal = "usage: /release <pool> [attempt_id]"
		return nil
	}
	if a.cl == nil {
		a.refusal = "engine: not connected"
		return nil
	}
	p := &releasePrompt{pool: args[0]}
	target := "pool " + p.pool
	if len(args) == 2 {
		p.attemptID = args[1]
		target += ", attempt " + p.attemptID
	}
	return openReasonForm(a, []string{
		"release held capacity on " + target + "?",
		"The server may still be computing the held request, and the next",
		"dispatch to this pool may overlap it.",
		"Type a reason and press enter to release; an empty reason requires esc to cancel.",
	}, p)
}

// cancelConfirm drops a pending confirmation without sending anything, then
// opens any question that waited behind it.
func (a *App) cancelConfirm(why string) {
	a.confirm = nil
	a.reasonForm = nil
	a.panel = nil
	a.setPrompt(defaultPrompt)
	a.clearInput()
	a.discardUndo()
	a.refusal = why
	a.nextQuestion()
}

// confirmEnter answers the pending confirmation with the entered reason.
func (a *App) confirmEnter() tea.Cmd {
	// The Huh form validates its own field; the single-line fallback is
	// checked here.
	var reason string
	if a.reasonForm != nil && a.reasonForm.useHuh {
		reason = a.reasonForm.Reason()
	} else {
		reason = strings.TrimSpace(a.input.Value())
		if reason == "" {
			a.refusal = "reason required"
			a.clearInput()
			a.discardUndo()
			return nil
		}
	}
	confirm := a.confirm
	if a.cl == nil {
		a.cancelConfirm("engine: not connected")
		return nil
	}
	a.cancelConfirm("")
	gen, cl := a.gen, a.cl

	switch p := confirm.(type) {
	case *overridePrompt:
		return func() tea.Msg {
			if err := cl.Override(context.Background(), p.turn, reason); err != nil {
				return commandMsg{gen: gen, err: err}
			}
			return commandMsg{gen: gen, text: "turn " + p.turn + " overridden: " + reason}
		}
	case *releasePrompt:
		req := wire.ReleaseRequest{Pool: p.pool, Reason: reason}
		if p.attemptID != "" {
			req.AttemptID = &p.attemptID
		}
		return func() tea.Msg {
			reply, err := cl.Release(context.Background(), req)
			if err != nil {
				return commandMsg{gen: gen, err: err}
			}
			return commandMsg{gen: gen, text: fmt.Sprintf("released on pool %s: %s", req.Pool, strings.Join(reply.Released, ", "))}
		}
	}
	return nil
}

// question is a yes/no prompt: its panel shows what is asked, and it owns
// the keyboard until it is answered. Only one is open at a time; one asked
// while another, or a /release confirmation, is open waits behind it.
type question struct {
	lines    []string
	yes, no  func(*App) tea.Cmd // esc answers no
	approval *approvalPrompt    // set when the question is a quick profile approval
	refused  *submission        // set when it asks whether to resend a submit refused as provisional
	conn     *client.Client     // set when the question is of the connection it was asked on: it is withdrawn when that connection ends (sandbox_command.go)
}

// ask opens the question, or queues it behind the one the user is answering.
func (a *App) ask(q *question) {
	if a.question != nil || a.confirm != nil {
		a.questions = append(a.questions, q)
		return
	}
	a.cancelSearch()
	a.question = q
	a.panel, a.panelRow = q.lines, 0
	a.setPrompt(yesNoPrompt)
	a.refusal = ""
}

// answer closes the open question, runs the chosen answer, then opens the
// next question waiting. The input line keeps what the user had typed.
func (a *App) answer(yes bool) tea.Cmd {
	q := a.question
	a.closeQuestion("")
	var cmd tea.Cmd
	if yes {
		cmd = q.yes(a)
	} else {
		cmd = q.no(a)
	}
	a.nextQuestion()
	return cmd
}

// closeQuestion takes the open question down without answering it.
func (a *App) closeQuestion(why string) {
	a.question = nil
	a.panel = nil
	a.setPrompt(defaultPrompt)
	a.refusal = why
}

// nextQuestion opens the first question waiting, if nothing else is open.
func (a *App) nextQuestion() {
	if a.question != nil || a.confirm != nil || len(a.questions) == 0 {
		return
	}
	q := a.questions[0]
	a.questions = a.questions[1:]
	why := a.refusal
	a.ask(q)
	a.refusal = why // what the last answer did stays visible
}

// pendingApproval is the quick profile approval open or waiting, if any.
func (a *App) pendingApproval() *approvalPrompt {
	if a.question != nil && a.question.approval != nil {
		return a.question.approval
	}
	for _, q := range a.questions {
		if q.approval != nil {
			return q.approval
		}
	}
	return nil
}

// cancelApproval drops a pending approval, open or waiting, without approving.
func (a *App) cancelApproval() {
	a.questions = slices.DeleteFunc(a.questions, func(q *question) bool { return q.approval != nil })
	if a.question != nil && a.question.approval != nil {
		a.closeQuestion("")
		a.nextQuestion()
	}
}

// approvalYes records the approval and puts the selection into effect.
func approvalYes(ap *approvalPrompt) func(*App) tea.Cmd {
	return func(a *App) tea.Cmd {
		qs := a.quickSelection
		err := qs.approve(ap.definitionSHA256)
		if err != nil {
			qs.declined[qs.stateKey(ap.definitionSHA256)] = true // do not ask again for what cannot be saved
		}
		a.updateQuickProfileState()
		if err != nil {
			a.refusal = fmt.Sprintf("quick: cannot save approval: %v", err)
		} else {
			a.refusal = fmt.Sprintf("quick profile %s approved for this project", ap.profileName)
		}
		return nil
	}
}

// approvalNo leaves the selection unapproved; it is not asked again in this process for this state.
func approvalNo(ap *approvalPrompt) func(*App) tea.Cmd {
	return func(a *App) tea.Cmd {
		a.refusal = "quick profile not approved; it will not be sent"
		a.quickSelection.declined[a.quickSelection.stateKey(ap.definitionSHA256)] = true
		return nil
	}
}

// whyMsg carries the turn record /why asked for.
type whyMsg struct {
	gen  int
	id   string
	turn *wire.TurnReply
	err  error
}

func cmdWhy(a *App, _ []string) tea.Cmd {
	id := answerTurn(a.state)
	if id == "" {
		a.refusal = "no turn yet"
		return nil
	}
	// Whether the turn has ended is read from the engine's turn record, not
	// from local state: the turn_state event and an earlier turn reply can
	// arrive in either order.
	if a.cl == nil {
		a.refusal = "engine: not connected"
		return nil
	}
	gen, cl := a.gen, a.cl
	return func() tea.Msg { return whyFetch(gen, cl, id) }
}

func whyFetch(gen int, cl *client.Client, id string) tea.Msg {
	tr, err := cl.Turn(context.Background(), id)
	if err != nil {
		return whyMsg{gen: gen, id: id, err: err}
	}
	return whyMsg{gen: gen, id: id, turn: &tr}
}

func (a *App) onWhy(msg whyMsg) (tea.Model, tea.Cmd) {
	if msg.gen != a.gen {
		return a, nil
	}
	if a.question != nil {
		return a, nil // the open question owns the panel
	}
	if msg.err != nil {
		a.refusal = "why: " + formatRefusal(msg.err)
		return a, nil
	}
	if !isTerminalState(msg.turn.State) {
		a.panel = append([]string{"turn " + msg.id + " is still running", "state: " + msg.turn.State}, safeLines(selectionLines(msg.turn.Selection))...)
		return a, nil
	}
	a.panel = whyLines(msg.id, msg.turn, a.state.LastBudgetNotice, toolResultsOf(a.state, msg.id))
	return a, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func figure(n *int64) string {
	if n == nil {
		return "-"
	}
	return fmt.Sprint(*n)
}

// whyLines says why a finished turn ended, from its record: the terminal
// reason verbatim, and the gate, parser, reviewer or budget detail behind it.
func whyLines(id string, tr *wire.TurnReply, notice *BudgetNotice, tools turnToolResults) []string {
	lines := whyLinesRaw(id, tr, notice, tools)
	for i, l := range lines {
		lines[i] = safeLine(l)
	}
	return lines
}

func whyLinesRaw(id string, tr *wire.TurnReply, notice *BudgetNotice, tools turnToolResults) []string {
	reason := deref(tr.TerminalReason)
	lines := []string{fmt.Sprintf("turn %s: %s", id, tr.State), "reason: " + reason}
	lines = append(lines, selectionLines(tr.Selection)...)

	participantOf := map[string]string{}
	for _, at := range tr.Attempts {
		participantOf[at.ID] = at.Participant
	}
	reasons := func(p string) {
		for _, v := range tr.Verdicts {
			if participantOf[v.AttemptID] == p && v.Reason != "" {
				lines = append(lines, "reviewer reason ("+p+"): "+v.Reason)
			}
		}
	}
	classes := func(p string) string {
		var out []string
		for _, v := range tr.Verdicts {
			if participantOf[v.AttemptID] == p {
				out = append(out, v.ValidationStatus)
			}
		}
		return strings.Join(out, ", ")
	}
	lastAttempt := func(p string) *wire.AttemptRecord {
		var last *wire.AttemptRecord
		for i := range tr.Attempts {
			if tr.Attempts[i].Participant == p {
				last = &tr.Attempts[i]
			}
		}
		return last
	}
	failed := func(p, rest string) {
		if gate, ok := strings.CutPrefix(rest, "gate:"); ok {
			lines = append(lines, "gate error ("+p+"): "+gate)
		}
		if at := lastAttempt(p); at != nil {
			lines = append(lines, fmt.Sprintf("attempt %s (%s %s): status %s, transport %s", at.ID, p, at.Phase, at.Status, at.TransportStatus))
		}
		if c := classes(p); c != "" {
			lines = append(lines, "parser classification ("+p+"): "+c)
		}
	}

	switch {
	case strings.HasPrefix(reason, "author_failed:"):
		failed("author", strings.TrimPrefix(reason, "author_failed:"))
	case strings.HasPrefix(reason, "reviewer_failed:"):
		if p, rest, ok := strings.Cut(strings.TrimPrefix(reason, "reviewer_failed:"), ":"); ok {
			failed(p, rest)
		}
	case strings.HasPrefix(reason, "malformed_twice:"), strings.HasPrefix(reason, "revision_request:"):
		_, p, _ := strings.Cut(reason, ":")
		lines = append(lines, "parser classification ("+p+"): "+classes(p))
		reasons(p)
	case strings.HasPrefix(reason, "block:"):
		for _, b := range tr.OpenBlocks {
			lines = append(lines, fmt.Sprintf("block %s [%s]", b.ID, b.Severity), "  evidence: "+b.Evidence, "  remedy: "+b.Remedy)
		}
		for _, v := range tr.Verdicts {
			if v.Reason != "" {
				lines = append(lines, "reviewer reason ("+participantOf[v.AttemptID]+"): "+v.Reason)
			}
		}
	case strings.HasPrefix(reason, "budget:"):
		name := reason
		if notice != nil && notice.TurnID == id {
			name = notice.Kind
			line := "budget " + name
			if notice.Participant != nil {
				line += " (" + *notice.Participant + ")"
			}
			line += ": "
			if notice.Admitted != nil {
				line += fmt.Sprintf("admission %d, ", *notice.Admitted)
			}
			if notice.Estimated != nil {
				line += fmt.Sprintf("estimated %d, ", *notice.Estimated)
			}
			lines = append(lines, line+fmt.Sprintf("limit %d", notice.Limit))
		} else {
			lines = append(lines, "budget "+name)
		}
		if text := budgetExplanation(id, reason, notice, &tr.Budget, tools); text != "" {
			lines = append(lines, text)
		}
		b := tr.Budget
		lines = append(lines, fmt.Sprintf("tokens: reserved %s, charged %s, limit %s (projected %s)", figure(b.Reserved), figure(b.Charged), figure(b.Limit), figure(b.Projected)))
	}
	return lines
}
