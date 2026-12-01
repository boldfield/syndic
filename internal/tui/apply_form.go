package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
)

// applyPrompt is the input prompt while the apply form waits for its choice.
const applyPrompt = "apply> "

// applyForm is the state of the /apply form, binding the choice to the turn
// opened for, and only while the state still shows it as the turn's.
type applyForm struct {
	turn      string
	changeSet string
	huhForm   *huh.Form // colour-mode form
	useHuh    bool      // true if using huh form
	choice    string    // "apply", "discard", "not_now"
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
func applyBlock(ti TurnInfo, in changesInput) string {
	cs := ti.ChangeSet
	switch {
	case cs == nil:
		return "no change set"
	case ti.State != "approved" && ti.State != "overridden":
		return "turn is " + ti.State + ", not approved or overridden"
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

// applyFormLines renders the form: the candidate and change set identity, the
// workspace, the choices, each path with its operation and what happens to it,
// then the frozen diff of every path.
func applyFormLines(s State, turnID string, candidateID, workspace string, in changesInput) []string {
	ti := s.Turns[turnID]
	cs := ti.ChangeSet
	if cs == nil {
		return []string{"apply: turn " + turnID + " has no change set"}
	}
	cand := "candidate " + orDash(candidateID)
	if ti.CandidateHash != nil {
		cand += " · hash " + shortHash(*ti.CandidateHash)
	}
	lines := []string{
		"Apply change set " + cs.ID + " of turn " + turnID + "?",
		cand,
		"change set " + cs.ID + " · changes " + shortHash(cs.ChangesHash) + " · snapshot " + shortHash(cs.SnapshotHash) + " · state " + cs.State,
		"workspace " + workspace,
	}
	if why := applyBlock(ti, in); why != "" {
		lines = append(lines, "Apply is not available: "+why, "[d] Discard   [n] Not now (esc)")
	} else {
		lines = append(lines, "[a] Apply   [d] Discard   [n] Not now (esc)")
	}
	lines = append(lines, "", baseCheckLine(*cs, in.check))
	for _, p := range cs.Paths {
		lines = append(lines, fmt.Sprintf("  %s (%s): %s", p.Path, p.Op, pathEffect(p, in.check, *cs)))
	}
	for _, p := range cs.Paths {
		lines = append(lines, "", fmt.Sprintf("%s (%s)", p.Path, p.Op))
		lines = append(lines, pathDiffLines(p, in.content)...)
	}
	return lines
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

// newApplyHuhForm builds the choice form for colour mode.
func (f *applyForm) newHuhForm(turnID, changeSetID, workspace string, s State, in changesInput) {
	ti := s.Turns[turnID]
	cs := ti.ChangeSet
	if cs == nil {
		return
	}

	// Build panel content with safe text
	var panelLines []string
	panelLines = append(panelLines,
		"Apply change set "+cs.ID+" of turn "+turnID+"?",
		"workspace "+safeLine(workspace),
	)

	// Show each path with its operation and consequence
	for _, p := range cs.Paths {
		effect := pathEffect(p, in.check, *cs)
		panelLines = append(panelLines, safeLine(fmt.Sprintf("  %s (%s): %s", p.Path, p.Op, effect)))
	}

	// Always show all three choices: Apply, Discard, Not now
	// If Apply is blocked, the effect and applyBlock reason will be shown in the description
	choices := []huh.Option[string]{
		{Key: "Apply", Value: "apply"},
		{Key: "Discard", Value: "discard"},
		{Key: "Not now", Value: "not_now"},
	}

	f.choice = ""
	f.huhForm = huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title(panelLines[0]).
			Description(strings.Join(panelLines[1:], "\n")).
			Options(choices...).
			Value(&f.choice),
	)).WithShowHelp(false)
}

// openApplyForm opens the form for the turn on screen, refusing when there
// is nothing to apply.
func (a *App) openApplyForm() tea.Cmd {
	turn := a.changesTurn()
	ti, ok := a.state.Turns[turn]
	switch {
	case !ok || turn == "":
		a.refusal = "no turn to apply; nothing sent"
		return nil
	case ti.ChangeSet == nil:
		a.refusal = "turn " + turn + " has no change set; nothing sent"
		return nil
	case a.cl == nil:
		a.refusal = "engine: not connected"
		return nil
	case !applicable(ti.ChangeSet.State):
		a.refusal = "change set " + ti.ChangeSet.ID + " is " + ti.ChangeSet.State + "; nothing to apply"
		return nil
	}
	a.applyForm = &applyForm{turn: turn, changeSet: ti.ChangeSet.ID}
	a.refusal = ""
	a.panelRow = 0

	if a.plainMode() {
		// Plain mode: use single-line prompt
		a.setPrompt(applyPrompt)
		a.refreshApplyForm()
		return tea.Batch(a.fetchEvidenceContent(), a.checkBase(turn))
	}

	// Colour mode: use Huh form
	a.applyForm.useHuh = true
	in := changesInput{content: a.content, check: a.baseChecks[turn]}
	a.applyForm.newHuhForm(turn, ti.ChangeSet.ID, a.workspaceDir(), a.state, in)
	if a.applyForm.huhForm == nil {
		a.refusal = "turn " + turn + " has no change set; nothing sent"
		a.applyForm = nil
		return nil
	}
	a.refreshApplyForm()
	return tea.Batch(tea.Batch(a.fetchEvidenceContent(), a.checkBase(turn)), a.applyForm.huhForm.Init())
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
	cs := a.state.Turns[f.turn].ChangeSet
	if cs == nil || cs.ID != f.changeSet || a.changesTurn() != f.turn {
		a.panel = []string{"The change set this form was opened for is no longer the one on screen.", "[n] Not now (esc); run /apply again."}
		return
	}

	if f.useHuh {
		// For Huh form, panel shows the form context (workspace, paths, diffs)
		in := changesInput{content: a.content, check: a.baseChecks[f.turn]}
		a.panel = applyFormLines(a.state, f.turn, a.candidateIDByTurn[f.turn], a.workspaceDir(), in)
		return
	}

	// Plain mode: show single-line prompt with [a]/[d]/[n] choices
	in := changesInput{content: a.content, check: a.baseChecks[f.turn]}
	a.panel = applyFormLines(a.state, f.turn, a.candidateIDByTurn[f.turn], a.workspaceDir(), in)
}

// closeApplyForm takes the form down without sending anything.
func (a *App) closeApplyForm(why string) {
	a.applyForm = nil
	a.panel, a.panelRow = nil, 0
	a.setPrompt(defaultPrompt)
	a.refusal = why
}

// view renders the form into the input region for Huh mode.
func (f *applyForm) view(width, rows int) string {
	if f.huhForm == nil {
		return ""
	}
	clip := lipgloss.NewStyle().MaxWidth(max(width, 1))
	// Show the full Huh form without filtering empty lines to keep the choices visible
	lines := strings.Split(f.huhForm.View(), "\n")
	// Ensure we have at least rows available (the form needs space for all choices)
	availableRows := max(rows, 5) // at least 5 rows for title + options + padding
	if len(lines) > availableRows {
		lines = lines[:availableRows]
	}
	for len(lines) < availableRows {
		lines = append(lines, "")
	}
	for i, l := range lines {
		lines[i] = clip.Render(l)
	}
	return strings.Join(lines, "\n")
}

// applyFormKey handles a key while the form is open in plain mode.
func (a *App) applyFormKey(k string) tea.Cmd {
	f := a.applyForm
	if f == nil {
		return nil
	}

	// Plain mode: handle a/d/n/esc
	if a.scrollPanel(k) {
		return nil
	}
	switch k {
	case "n", "N", "esc":
		a.closeApplyForm("apply cancelled; nothing sent")
	case "ctrl+c", "ctrl+d":
		a.closeApplyForm("")
		cmd, _ := a.detachKey(k)
		return cmd
	case "a", "A":
		return a.submitApplyChoice("apply")
	case "d", "D":
		return a.submitApplyChoice("discard")
	}
	return nil
}

// submitApplyChoice processes the user's choice (apply, discard, or not_now).
func (a *App) submitApplyChoice(choice string) tea.Cmd {
	f := a.applyForm
	if f == nil {
		return nil
	}

	// Handle explicit outcomes: apply, discard, or not_now (which sends nothing)
	switch choice {
	case "not_now", "":
		// Not now or no choice: close and send nothing
		a.closeApplyForm("apply cancelled; nothing sent")
		return nil
	case "discard":
		// Discard: check state and send discard
	case "apply":
		// Apply: proceed below
	default:
		// Unknown choice: close and send nothing
		a.closeApplyForm("apply cancelled; nothing sent")
		return nil
	}

	// The choice binds to the change set now on screen, not the one the
	// form opened on.
	ti := a.state.Turns[f.turn]
	cs := ti.ChangeSet
	if cs == nil || cs.ID != f.changeSet || a.changesTurn() != f.turn {
		a.closeApplyForm("change set changed; nothing sent")
		return nil
	}
	if a.cl == nil {
		a.closeApplyForm("engine: not connected")
		return nil
	}

	discard := choice == "discard"
	if !discard {
		if why := applyBlock(ti, changesInput{content: a.content, check: a.baseChecks[f.turn]}); why != "" {
			a.refusal = "apply not sent: " + why
			return nil
		}
	} else if !applicable(cs.State) {
		a.closeApplyForm("change set " + cs.ID + " is " + cs.State + "; nothing to discard")
		return nil
	}
	a.closeApplyForm("")
	return a.sendApply(f.turn, cs.ID, discard)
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
	gen, cl := a.gen, a.cl
	return func() tea.Msg {
		done := applyDoneMsg{gen: gen, turn: turn, changeSet: changeSet, discard: discard}
		if discard {
			r, err := cl.Discard(context.Background(), turn)
			if err != nil {
				done.err = err
				return done
			}
			done.text = changeResultText("discarded", turn, changeSet, r.State, r.Paths)
			return done
		}
		r, err := cl.Apply(context.Background(), turn)
		if err != nil {
			done.err = err
			return done
		}
		done.text = changeResultText("applied", turn, changeSet, r.State, r.Paths)
		return done
	}
}

// onApplyDone shows what the engine answered and reads the turn's record
// again, so the changes tab and the apply form show the engine's state and not
// the copy held from before.
func (a *App) onApplyDone(msg applyDoneMsg) (tea.Model, tea.Cmd) {
	if msg.gen != a.gen {
		return a, nil
	}
	line := msg.text
	if msg.err != nil {
		line = notAppliableLine(msg.err, msg.changeSet, msg.discard)
		if line == "" {
			line = formatRefusal(msg.err)
		}
	}
	a.say(line)
	if a.cl == nil {
		return a, nil
	}
	return a, turnCmd(a.ctx, a.gen, a.cl, msg.turn)
}

// notAppliableLine is the refusal of an apply or discard the engine refused
// with not_appliable, in the wording of the local check: the state the engine
// gave. It is empty for any other refusal, and for one that names no state.
func notAppliableLine(err error, changeSet string, discard bool) string {
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.ErrorCodeNotAppliable || we.Detail == nil {
		return ""
	}
	state := *we.Detail
	if state == "" || state == "state" || state == "no_change_set" {
		return ""
	}
	verb := "apply"
	if discard {
		verb = "discard"
	}
	return safeLine("change set " + changeSet + " is " + state + "; nothing to " + verb)
}
