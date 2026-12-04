package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"
)

// applyPrompt is the single-line question under TERM=dumb, without colour or
// on a small screen: all three choices, one key each.
const applyPrompt = "apply? [a]pply [d]iscard [n]ot now (esc) > "

// stoppedPrompt is the question on a stopped effect set: Continue with the
// next, Discard the rest or Not now.
const stoppedPrompt = "stopped: [c]ontinue with the next [d]iscard the rest [n]ot now (esc) > "

// applyFormRows is the input lines the Huh select needs: the title line and
// one line for each of its three choices, less the refusal row view adds.
const applyFormRows = 3

// The apply form's choices. Only applyChoiceApply, applyChoiceContinue and
// applyChoiceDiscard ever send; every other value, an empty one included,
// sends nothing.
const (
	applyChoiceApply    = "apply"
	applyChoiceContinue = "continue"
	applyChoiceDiscard  = "discard"
	applyChoiceNotNow   = "not_now"
)

// newHuhForm builds the three-choice select, with Not now highlighted so that
// a bare Enter sends nothing. Huh's submit command quits the program, so the
// caller drops it and answers on completion itself. It returns the command
// that starts the form.
func (f *applyForm) newHuhForm(stopped bool) tea.Cmd {
	f.choice = applyChoiceNotNow
	title := "Apply the effects of turn " + f.turn + "?"
	if f.changeSet != "" {
		title = "Apply change set " + f.changeSet + " of turn " + f.turn + "?"
	}
	first := huh.NewOption("Apply", applyChoiceApply)
	discard := huh.NewOption("Discard", applyChoiceDiscard)
	if stopped {
		title = "Effect set of turn " + f.turn + " stopped"
		first = huh.NewOption("Continue with the next", applyChoiceContinue)
		discard = huh.NewOption("Discard the rest", applyChoiceDiscard)
	}
	f.huhForm = huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title(safeLine(title)).
			Options(first, discard, huh.NewOption("Not now", applyChoiceNotNow)).
			Value(&f.choice),
	)).WithTheme(formTheme()).WithShowHelp(false)
	return f.huhForm.Init()
}

// view renders the select into the input region: the refusal row, then rows
// lines, as renderInput does, so the panel and tab bar stay on screen.
func (f *applyForm) view(width, rows int) string {
	clip := lipgloss.NewStyle().MaxWidth(max(width, 1))
	var lines []string
	for _, l := range strings.Split(f.huhForm.View(), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	rows = max(rows, 1) + 1
	lines = lines[:min(rows, len(lines))]
	for len(lines) < rows {
		lines = append(lines, "")
	}
	for i, l := range lines {
		lines[i] = clip.Render(l)
	}
	return strings.Join(lines, "\n")
}

// update passes a message to the Huh select.
func (f *applyForm) update(msg tea.Msg) tea.Cmd {
	m, cmd := f.huhForm.Update(msg)
	f.huhForm = m.(*huh.Form)
	return cmd
}

// applyFormKey handles a key in the one-line question: a applies, d
// discards, n and esc send nothing.
func (a *App) applyFormKey(k string) tea.Cmd {
	if a.scrollPanel(k) {
		return nil
	}
	switch k {
	case "n", "N", "esc":
		return a.applyChoice(applyChoiceNotNow)
	case "ctrl+c", "ctrl+d":
		if a.input.Value() == "" {
			// The first press arms and leaves the prompt open.
			a.exitArmed = true
			return nil
		}
		a.closeApplyForm("")
		cmd, _ := a.detachKey(k)
		return cmd
	case "a", "A":
		return a.applyChoice(applyChoiceApply)
	case "c", "C":
		return a.applyChoice(applyChoiceContinue)
	case "d", "D":
		return a.applyChoice(applyChoiceDiscard)
	}
	return nil
}

// updateApplyHuh routes a message while the Huh select owns the keyboard: no
// key reaches the one-line handler, so nothing is sent until Enter selects
// Apply or Discard. Esc is Not now; ctrl+c and ctrl+d leave as anywhere else;
// the page keys scroll the panel.
func (a *App) updateApplyHuh(msg tea.Msg) (tea.Model, tea.Cmd) {
	f := a.applyForm
	key, isKey := msg.(tea.KeyMsg)
	if isKey {
		switch k := key.String(); k {
		case "esc":
			return a, a.applyChoice(applyChoiceNotNow)
		case "ctrl+c", "ctrl+d":
			if a.input.Value() == "" {
				a.exitArmed = true
				return a, nil
			}
			a.closeApplyForm("")
			cmd, _ := a.detachKey(k)
			return a, cmd
		case "pgup", "pgdown":
			// up and down move the selection; the page keys scroll the panel.
			a.scrollPanel(k)
			return a, nil
		}
	}
	// Enter reaches completion through Huh's own messages, so any message can
	// complete the form. Its submit command quits the program: drop it.
	fcmd := f.update(msg)
	if f.huhForm.State == huh.StateCompleted {
		cmd := a.applyChoice(f.choice)
		if a.applyForm == f {
			// Refused with the form still open: a fresh select, Not now again,
			// and any read the refusal began.
			_, _, stopped := stoppingEffect(a.state.Turns[f.turn])
			cmd = tea.Batch(cmd, f.newHuhForm(stopped))
		}
		return a, cmd
	}
	if isKey {
		return a, fcmd
	}
	// Huh advances through internal messages; they reach the form while every
	// application message still takes its normal path.
	m, cmd := a.updateApp(msg)
	return m, tea.Batch(fcmd, cmd)
}

// applyChoice acts on a choice. Apply, Continue and Discard send once, for the
// change set and effect set now on screen, and close the form; Not now and
// anything else close it and send nothing. A refused Apply leaves the form open
// with the reason.
func (a *App) applyChoice(choice string) tea.Cmd {
	f := a.applyForm
	if f == nil {
		return nil
	}
	if choice != applyChoiceApply && choice != applyChoiceContinue && choice != applyChoiceDiscard {
		a.closeApplyForm("apply cancelled; nothing sent")
		return nil
	}
	discard := choice == applyChoiceDiscard
	// The choice binds to the change set now on screen, not the one the form
	// opened on.
	ti := a.state.Turns[f.turn]
	cs := ti.ChangeSet
	if changeSetID(ti) != f.changeSet || (cs == nil && len(ti.Effects) == 0) {
		a.closeApplyForm("change set changed; nothing sent")
		return nil
	}
	if a.cl == nil {
		a.closeApplyForm("engine: not connected")
		return nil
	}
	if cs != nil && !a.settled(f.turn) {
		// Not settled: nothing is sent, the form stays, and a failed read is begun again.
		f.notice = notSettledLine(cs.ID)
		return a.touchRecord(f.turn)
	}
	f.notice = ""
	continueAfter := ""
	stopIdx, stopping, stopped := stoppingEffect(ti)
	switch {
	case choice == applyChoiceContinue:
		if !stopped {
			a.closeApplyForm("no stopped effect to continue after; nothing sent")
			return nil
		}
		continueAfter = stopping.EffectID
	case stopped && !discard:
		// A stopped set offers Continue, Discard and Not now; Apply is none of them.
		a.refusal = "apply not sent: the effect set stopped at " + effectLabel(stopIdx)
		return nil
	case !discard:
		if why := applyBlock(ti, changesInput{content: a.content, check: a.baseChecks[f.turn]}); why != "" {
			a.refusal = "apply not sent: " + why
			return nil
		}
	case !discardable(ti):
		a.closeApplyForm(nothingToDiscard(ti))
		return nil
	}
	a.closeApplyForm("")
	return a.sendApplyAfter(f.turn, f.changeSet, discard, continueAfter)
}

// nothingToDiscard is the refusal for a turn whose change set or effect set can
// no longer be discarded, naming the state it is in. /discard and the apply
// form's Discard both show it.
func nothingToDiscard(ti TurnInfo) string {
	if ti.ChangeSet != nil {
		return "change set " + ti.ChangeSet.ID + " is " + ti.ChangeSet.State + "; nothing to discard"
	}
	if len(ti.Effects) > 0 {
		return "effect set is " + ti.EffectsState + "; nothing to discard"
	}
	return "nothing to discard"
}

// discardable reports whether a discard has anything to take: a change set that
// can still be applied or an effect set that is appliable, resumable or stopped.
func discardable(ti TurnInfo) bool {
	return (ti.ChangeSet != nil && applicable(ti.ChangeSet.State)) || effectSetOpen(ti.EffectsState)
}
