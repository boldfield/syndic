package tui

import (
	"encoding/json"
	"strings"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// sandboxSnapshot is the five values of one reply to a conversation_sandbox
// request for the open conversation, a read's or a set's (v26 delta, section
// 7). The values of one reply are never joined to those of another or of an
// event.
type sandboxSnapshot struct {
	OptOut        bool
	Seq           int64
	Permitted     bool
	RosterSandbox string
	NextTurn      string
}

// sandboxHeld is the snapshot of the open conversation, or nil when the TUI
// holds none: at a moment that dropped it before a reply was taken, after a
// refusal, with no connection, and on a connection whose hello lacks the
// feature. What is drawn of the sandbox rests on this alone.
func (a *App) sandboxHeld() *sandboxSnapshot {
	if a.cl == nil || !a.sandboxFeature() {
		return nil
	}
	return a.sandbox
}

// sandboxFeature says whether the present connection's hello has the feature
// conversation_sandbox. The hello of the present connection decides each time.
func (a *App) sandboxFeature() bool {
	return a.cl != nil && a.cl.HelloHasFeature(wire.FeatureConversationSandbox)
}

// readSandboxNow sends one read of the open conversation's state on the
// present connection and drops nothing. It sends nothing, and returns nil,
// with no conversation open or without the feature.
func (a *App) readSandboxNow() tea.Cmd {
	if a.conversationID == "" || !a.sandboxFeature() {
		return nil
	}
	return sandboxReadCmd(a.ctx, a.cl, a.conversationID)
}

// dropSandboxAndRead forgets the snapshot, then reads: a moment of section 7. The
// read goes whatever other request is unanswered.
func (a *App) dropSandboxAndRead() tea.Cmd {
	a.sandbox = nil
	a.clearWithdrewNotice()
	return a.readSandboxNow()
}

// sandboxAtConnect is the moment of a connection made: what an earlier
// connection held or learned is gone, and the open conversation is read.
func (a *App) sandboxAtConnect() tea.Cmd {
	a.sandboxFloor = nil
	return a.dropSandboxAndRead()
}

// raiseSandboxFloor keeps the greatest seq handled for conv on this
// connection, in a reply or an event.
func (a *App) raiseSandboxFloor(conv string, seq int64) {
	if held, seen := a.sandboxFloor[conv]; seen && held >= seq {
		return
	}
	if a.sandboxFloor == nil {
		a.sandboxFloor = map[string]int64{}
	}
	a.sandboxFloor[conv] = seq
}

// takeSandboxReply takes a reply to a conversation_sandbox request, a read's
// or a set's, sent on cl, as the snapshot of the open conversation. It is
// taken when its seq is not less than the greatest handled for the
// conversation on the present connection, and ignored otherwise; one from a
// connection that is not the present one is discarded whatever its seq. It
// says whether the reply became the snapshot, and sends nothing.
func (a *App) takeSandboxReply(cl *client.Client, reply wire.ConversationSandboxReply) bool {
	if cl == nil || cl != a.cl || !a.sandboxFeature() {
		return false
	}
	conv := reply.ConversationID
	if floor, seen := a.sandboxFloor[conv]; seen && reply.Seq < floor {
		return false
	}
	a.raiseSandboxFloor(conv, reply.Seq)
	if conv == "" || conv != a.conversationID {
		return false
	}
	a.sandbox = &sandboxSnapshot{OptOut: reply.OptOut, Seq: reply.Seq, Permitted: reply.Permitted, RosterSandbox: reply.RosterSandbox, NextTurn: reply.NextTurn}
	if !reply.OptOut || reply.NextTurn != "required" {
		a.clearWithdrewNotice()
	}
	a.noteSandboxSnapshot()
	return true
}

// onSandboxReply handles the reply of a read. A refusal, or an error of a
// connection that ended, gives no snapshot, changes nothing held, and is not
// sent again. A reply calls for no read.
func (a *App) onSandboxReply(msg sandboxReplyMsg) (tea.Model, tea.Cmd) {
	if msg.err == nil {
		a.takeSandboxReply(msg.cl, msg.reply)
	}
	return a, nil
}

// onSandboxChanged handles a conversation_sandbox_changed event of the
// present connection. An event counts toward the floor of its conversation
// whether or not that conversation is open. For the open conversation with an
// event whose seq is greater than the snapshot's, or with no snapshot held, it
// is a moment: the snapshot is dropped and one read is sent. An event whose
// seq is not greater changes nothing and sends nothing.
func (a *App) onSandboxChanged(f wire.Frame) tea.Cmd {
	var ev wire.EvConversationSandboxChanged
	if !a.sandboxFeature() || json.Unmarshal(f.Body, &ev) != nil {
		return nil
	}
	moment := ev.ConversationID != "" && ev.ConversationID == a.conversationID &&
		(a.sandbox == nil || ev.Seq > a.sandbox.Seq)
	a.raiseSandboxFloor(ev.ConversationID, ev.Seq)
	if !moment {
		return nil
	}
	return a.dropSandboxAndRead()
}

// The phrases of the status line (v26 delta, section 7).
const (
	phraseNoSandbox     = "no sandbox"
	phraseNotPermitted  = "sandboxed: opt-out not permitted"
	phraseSandboxChecks = "sandbox: checking"
)

// The two notices (v26 delta, section 7).
const (
	noticeRosterWithdrew = "the roster no longer permits this conversation's sandbox opt-out; its turns run sandboxed"
	noticeNotApplied     = "this turn runs sandboxed: the roster did not permit the conversation's sandbox opt-out when it was submitted"
)

// sandboxPhrase is the phrase the status line carries for the open
// conversation, or "". open is the turn open in the conversation, nil when
// there is none. With a turn open the line follows that turn's recorded
// state: no sandbox exactly when it is "none"; for a turn recorded required
// (an empty Sandbox), the not-permitted phrase exactly when the snapshot held
// says so; for any other state, nothing. With no turn open it follows the
// snapshot, or says it is checking while none is held.
func sandboxPhrase(s State, open *TurnInfo) string {
	if !s.sandboxFeature {
		return ""
	}
	snap := s.sandboxSnap
	notPermitted := snap != nil && snap.OptOut && snap.NextTurn == "required"
	if open != nil {
		switch open.Sandbox {
		case "none":
			return phraseNoSandbox
		case "":
			if notPermitted {
				return phraseNotPermitted
			}
		}
		return ""
	}
	switch {
	case snap == nil:
		return phraseSandboxChecks
	case notPermitted:
		return phraseNotPermitted
	case snap.OptOut && snap.NextTurn == "none":
		return phraseNoSandbox
	}
	return ""
}

// openTurnInScope is the turn open in the conversation shown, whichever turn
// the status line's own selection follows: the current turn when it is open
// and of that conversation, otherwise an open turn of it, the latest
// submitted.
func openTurnInScope(s State) *TurnInfo {
	if ti, ok := s.Turns[s.CurrentTurn]; ok && !isTerminalState(ti.State) && s.ofSandboxConv(s.CurrentTurn) {
		return &ti
	}
	var found *TurnInfo
	for id, ti := range s.Turns {
		if isTerminalState(ti.State) || !s.ofSandboxConv(id) {
			continue
		}
		if found == nil || ti.SubmittedAt.After(found.SubmittedAt) {
			t := ti
			found = &t
		}
	}
	return found
}

// ofSandboxConv says whether the turn belongs to the open conversation: by
// the conversation a turn_submitted event or a submit reply gave it, else by
// the scope of the conversation's turns. A turn of no known conversation,
// with no scope, belongs to none: with the TUI started on no conversation
// every turn is in scope, another client's included.
func (s State) ofSandboxConv(turnID string) bool {
	if conv := s.TurnConversation[turnID]; conv != "" {
		return conv == s.sandboxConv
	}
	return s.Scope != nil && s.Scope.Turns[turnID]
}

// sandboxWarning and sandboxNotice style the phrases on the status line, from
// styles the TUI has: the red of a blocking mark and the accent.
var (
	sandboxWarning = draftBanner
	sandboxNotice  = promptMark
)

// styleSandboxPhrase draws the phrase of the status line, already fitted, in
// its style. The plain frame keeps the words and adds nothing.
func styleSandboxPhrase(line, phrase string, plain bool) string {
	if phrase == "" || plain {
		return line
	}
	i := strings.LastIndex(line, phrase)
	if i < 0 {
		return line
	}
	st := sandboxNotice
	if phrase == phraseNoSandbox {
		st = sandboxWarning
	}
	return line[:i] + st.Render(phrase) + line[i+len(phrase):]
}

// sandboxView is the state as the status line draws the sandbox of the open
// conversation from: the feature of the present connection and the snapshot.
func (a *App) sandboxView() State {
	st := a.state
	st.sandboxFeature = a.sandboxFeature() && a.conversationID != ""
	st.sandboxConv = a.conversationID
	st.sandboxSnap = a.sandboxHeld()
	return st
}

// noteSandboxSnapshot shows the notice of the present state when the
// snapshot just taken gives the opt-out with a roster that no longer permits
// it, once for a conversation while it stays open.
func (a *App) noteSandboxSnapshot() {
	snap := a.sandbox
	if snap == nil || a.sandboxNoticed || !snap.OptOut || snap.NextTurn != "required" {
		return
	}
	a.sandboxNoticed = true
	a.sandboxNotes = append(a.sandboxNotes, noticeRosterWithdrew)
}

// clearWithdrewNotice takes the notice of the present state off the screen
// when it is still shown: the state it described is no longer held. The
// admitted turn's notice stays.
func (a *App) clearWithdrewNotice() {
	kept := a.sandboxNotes[:0:0]
	for _, n := range a.sandboxNotes {
		if n != noticeRosterWithdrew {
			kept = append(kept, n)
		}
	}
	a.sandboxNotes = kept
}

// noteOptOutNotApplied shows the notice of an admitted turn when the reply
// that admitted it says the roster did not permit the opt-out.
func (a *App) noteOptOutNotApplied(msg submitMsg) {
	if msg.optOutNotApplied {
		a.sandboxNotes = append(a.sandboxNotes, noticeNotApplied)
	}
}

// dismissSandboxNotes takes both notices off the screen: the operator
// dismissed them, or an opening left the conversation they were of.
func (a *App) dismissSandboxNotes() { a.sandboxNotes = nil }

// sandboxNoticeLines is the notices as drawn, wrapped to the width, in the
// order they were shown. They have their own rows above the input, so no
// panel, form, question or line under the body replaces or clips them. The
// notice of the present state is drawn only while the snapshot held still
// says it: never with no snapshot held, a dropped connection included.
func (a *App) sandboxNoticeLines(width int) []string {
	if len(a.sandboxNotes) == 0 {
		return nil
	}
	snap := a.sandboxHeld()
	withdrew := snap != nil && snap.OptOut && snap.NextTurn == "required"
	var shown []string
	for _, n := range a.sandboxNotes {
		if n == noticeRosterWithdrew && !withdrew {
			continue
		}
		shown = append(shown, n)
	}
	if len(shown) == 0 {
		return nil
	}
	return strings.Split(renderPanel(shown, nil, width), "\n")
}

// noteSubmitSandbox keeps the sandbox members of an admitting reply on the
// turn's record. An empty sandbox says nothing of a turn already known.
func (a *App) noteSubmitSandbox(msg submitMsg) {
	if msg.sandbox == "" && !msg.optOutNotApplied {
		return
	}
	ti, ok := a.state.Turns[msg.turnID]
	if !ok {
		saved := a.state.CurrentTurn
		a.state.CurrentTurn = msg.turnID
		a.ensureTurnInfo()
		a.state.CurrentTurn = saved
		if ti, ok = a.state.Turns[msg.turnID]; !ok {
			return
		}
	}
	if msg.sandbox != "" {
		ti.Sandbox = msg.sandbox
	}
	ti.OptOutNotApplied = ti.OptOutNotApplied || msg.optOutNotApplied
	turns := copyMap(a.state.Turns)
	turns[msg.turnID] = ti
	a.state.Turns = turns
}
