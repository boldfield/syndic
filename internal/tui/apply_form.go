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
	f.order = []string{first.Value, discard.Value, applyChoiceNotNow}
	f.sel = huh.NewSelect[string]().
		Title(safeLine(title)).
		Options(first, discard, huh.NewOption("Not now", applyChoiceNotNow)).
		Value(&f.choice)
	f.huhForm = huh.NewForm(huh.NewGroup(f.sel)).WithTheme(formTheme()).WithShowHelp(false)
	return f.huhForm.Init()
}

// highlighted is the index in the form's order of the highlighted choice.
// Huh writes the bound value on Up and Down but not on end or G, so the
// select's own hovered option is the one asked, and the bound value is made
// to follow it.
func (f *applyForm) highlighted() int {
	if f.sel != nil {
		if v, ok := f.sel.Hovered(); ok {
			f.choice = v
		}
	}
	for i, v := range f.order {
		if v == f.choice {
			return i
		}
	}
	return len(f.order) - 1
}

// applyFormLines picks the lines the form draws in n rows from its title lines and
// its choice lines: with four or more the title and the choices, with three
// the choices, with two the highlighted choice and its neighbour, with one the
// highlighted choice. Choices stay in the form's order.
func applyFormLines(title, choices []string, hi, n int) []string {
	switch {
	case n >= len(choices)+1:
		// A title that wraps keeps only the rows left after the choices.
		return append(append([]string{}, title[:min(len(title), n-len(choices))]...), choices...)
	case n >= len(choices) || len(choices) < 2:
		return choices
	case n == 2:
		i := min(hi, len(choices)-2)
		return choices[i : i+2]
	}
	return choices[hi : hi+1]
}

// view renders the select into the input region: the refusal row, then rows
// lines, as renderInput does, so the panel and tab bar stay on screen. While
// the exit is armed the first row is the notice and the form has the rest.
func (f *applyForm) view(width, rows int, armed bool) string {
	clip := lipgloss.NewStyle().MaxWidth(max(width, 1))
	var lines []string
	for _, l := range strings.Split(f.huhForm.View(), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	region := max(rows, 1) + 1
	n := region
	var out []string
	if armed {
		out = append(out, ToSafeText([]byte(exitNotice)))
		n--
	}
	if k := len(f.order); len(lines) >= k && k > 0 {
		hi := min(f.highlighted(), k-1)
		out = append(out, applyFormLines(lines[:len(lines)-k], lines[len(lines)-k:], hi, n)...)
	} else {
		out = append(out, lines[:min(n, len(lines))]...)
	}
	for len(out) < region {
		out = append(out, "")
	}
	for i, l := range out {
		out[i] = clip.Render(l)
	}
	return strings.Join(out, "\n")
}

// update passes a message to the Huh select.
func (f *applyForm) update(msg tea.Msg) tea.Cmd {
	m, cmd := f.huhForm.Update(msg)
	f.huhForm = m.(*huh.Form)
	f.highlighted()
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
	if !a.settled(f.turn) {
		// Not settled: nothing is sent, the form stays, and a failed read is begun again.
		f.notice = effectsNotSettledLine(f.turn)
		if cs != nil {
			f.notice = notSettledLine(cs.ID)
		}
		return a.touchRecord(f.turn)
	}
	if !discard && a.whereStale(f.turn) {
		// The question says where a call goes only from a record of the present
		// connection: nothing is sent until that record is read.
		f.notice = effectsNotSettledLine(f.turn)
		if cs != nil {
			f.notice = notSettledLine(cs.ID)
		}
		return a.touchWhere(f.turn)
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
