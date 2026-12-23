package tui

import (
	"encoding/json"
	"strings"

	"github.com/charmbracelet/lipgloss"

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
	a.syncPresentStateNotice()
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
	a.syncPresentStateNotice()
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

// The three phrases the status line carries for the open conversation (v26
// delta, section 7): one of them, or none.
const (
	// phraseNoSandbox is a warning: the conversation's opt-out is in force, or
	// the open turn is recorded none.
	phraseNoSandbox = "no sandbox"
	// phraseNotPermitted is a notice: a stored opt-out the roster no longer
	// permits, so the conversation's turns run sandboxed.
	phraseNotPermitted = "sandboxed: opt-out not permitted"
	// phraseChecking is a notice: the TUI holds no snapshot, and states no
	// sandbox state it has not read on its present connection.
	phraseChecking = "sandbox: checking"
)

// The two notices of section 7.
const (
	// noticePresentState is of the conversation's present state: it is in
	// the chat exactly while the snapshot held says it, once, and leaves no
	// row behind when the snapshot is dropped or says otherwise.
	noticePresentState = "the roster no longer permits this conversation's sandbox opt-out; its turns run sandboxed"
	// noticeAdmittedTurn is of an admitted turn and of nothing else, shown
	// when the reply to a submit or a retry that carries opt_out_not_applied
	// is handled, and kept with that turn as history.
	noticeAdmittedTurn = "this turn runs sandboxed: the roster did not permit the conversation's sandbox opt-out when it was submitted"
)

// notPermitted says whether the snapshot gives a stored opt-out the roster
// does not permit: opt_out true and next_turn required.
func (snap *sandboxSnapshot) notPermitted() bool {
	return snap != nil && snap.OptOut && snap.NextTurn == "required"
}

// inForce says whether the snapshot gives the opt-out in force: opt_out true
// and next_turn none.
func (snap *sandboxSnapshot) inForce() bool {
	return snap != nil && snap.OptOut && snap.NextTurn == "none"
}

// sandboxPhraseOf decides the phrase of the status line (v26 delta, section
// 7). With a turn open in the conversation the line follows that turn: no
// sandbox exactly when its sandbox is "none", and for a turn recorded
// required (an empty Sandbox) sandboxed: opt-out not permitted exactly when
// the snapshot held says so; with no snapshot held, and for a turn of any
// other state, none of the three. With no turn open it follows the snapshot,
// and says sandbox: checking while none is held. It is "" on a connection
// without the feature and with no conversation open.
func sandboxPhraseOf(feature bool, conv string, snap *sandboxSnapshot, open *TurnInfo) string {
	if !feature || conv == "" {
		return ""
	}
	if open != nil {
		switch open.Sandbox {
		case "none":
			return phraseNoSandbox
		case "":
			if snap.notPermitted() {
				return phraseNotPermitted
			}
		}
		return ""
	}
	switch {
	case snap == nil:
		return phraseChecking
	case snap.notPermitted():
		return phraseNotPermitted
	case snap.inForce():
		return phraseNoSandbox
	}
	return ""
}

// sandboxPhrase is the phrase the status line carries now, or "".
func (a *App) sandboxPhrase() string {
	var open *TurnInfo
	if ti, ok := a.openTurnOfConversation(); ok {
		open = &ti
	}
	return sandboxPhraseOf(a.sandboxFeature(), a.conversationID, a.sandboxHeld(), open)
}

// openTurnOfConversation is the turn open in the open conversation, the
// latest submitted when records disagree, or false when none is. A turn is
// the conversation's by the conversation its submit reply or turn_submitted
// event named, else by the scope of the conversation's turns. A turn of no
// known conversation outside the scope is not the conversation's: with the
// TUI started on no conversation, every turn would otherwise count, another
// client's included. The status line's own choice of turn (CurrentTurn, or
// an open turn of another conversation) is not followed here. The turn's
// Sandbox is what the submit's reply or the turn reply gave; an open turn
// the TUI has seen neither reply for, another client's before its turn
// record is read, has an empty Sandbox and is drawn as a turn recorded
// required, which is what the status line follows (section 7: "from the
// submit's reply and the turn reply").
func (a *App) openTurnOfConversation() (TurnInfo, bool) {
	conv := a.conversationID
	if conv == "" {
		return TurnInfo{}, false
	}
	s := a.state
	var found TurnInfo
	ok := false
	for id, ti := range s.Turns {
		if isTerminalState(ti.State) || isTerminalState(s.TurnState[id]) {
			continue
		}
		known := s.TurnConversation[id]
		inScope := s.Scope != nil && s.Scope.ConversationID == conv && s.Scope.Turns[id]
		if known != conv && (known != "" || !inScope) {
			continue
		}
		if !ok || ti.SubmitSeq > found.SubmitSeq || ti.SubmitSeq == found.SubmitSeq && ti.SubmittedAt.After(found.SubmittedAt) {
			found, ok = ti, true
		}
	}
	return found, ok
}

// The styles of the phrases, from the style table the TUI draws with
// (form_theme.go): the blocking red for the warning, the accent for a notice.
var (
	sandboxWarningStyle = lipgloss.NewStyle().Foreground(colourBlock)
	sandboxNoticeStyle  = lipgloss.NewStyle().Foreground(colourAccent)
)

// styleSandboxPhrase draws the phrase in its style within the fitted status
// line, whose width it leaves as it is: the warning for no sandbox, the notice
// style for the other two. A plain frame keeps the words and adds nothing; so
// does a line the fit has cut the phrase from.
func styleSandboxPhrase(line, phrase string, plain bool) string {
	if phrase == "" || plain {
		return line
	}
	at := -1
	if strings.HasPrefix(line, phrase) {
		at = 0
	} else if i := strings.Index(line, statusSep+phrase); i >= 0 {
		at = i + len(statusSep)
	}
	if at < 0 {
		return line
	}
	rest := line[at+len(phrase):]
	if rest != "" && !strings.HasPrefix(rest, statusSep) && !strings.HasPrefix(rest, " ") {
		return line
	}
	style := sandboxNoticeStyle
	if phrase == phraseNoSandbox {
		style = sandboxWarningStyle
	}
	return line[:at] + style.Render(phrase) + rest
}

// syncPresentStateNotice keeps the notice of the present state in step with
// the snapshot held (v26 delta, section 7; deliverable 4). The notice states
// the present and is not history: it is a row of the chat exactly while the
// snapshot held gives a stored opt-out the roster no longer permits, and it
// is taken out, leaving no row behind, when the TUI holds no snapshot (a
// moment that dropped it, a reconnect, a connection without the feature, an
// opening) or holds one of another state. It is added once when a snapshot
// that says it is taken and none stands: not again at a submit, nor at a
// later read of the same state; the first snapshot after a reconnect that
// shows the state for the first time shows it then. Where it stands is
// decided when it is added (showPresentStateNotice), so a snapshot of the
// same state read again moves nothing. Nothing else removes it: it is not
// subject to the reload notices' cap, nor to any eviction by count
// (chat_notice.go), so the row stands for as long as the snapshot says it
// and is never drawn twice for one opening.
func (a *App) syncPresentStateNotice() {
	a.syncSandboxSaid() // a /sandbox notice of the state leaves with its snapshot (sandbox_command.go)
	want := a.sandboxHeld().notPermitted()
	switch {
	case want && a.presentNotice == 0:
		a.presentNotice = a.showPresentStateNotice()
	case !want && a.presentNotice != 0:
		a.removeNotice(a.presentNotice)
		a.presentNotice = 0
	}
}

// showPresentStateNotice puts the notice of the present state in the chat of
// the open conversation, after the conversation's turns as they are now
// (those the chat draws and the opened turns of its first load, drawn or
// not yet) and before any turn that arrives later, and returns its id. The
// place does not depend on the order the read and the turn records arrive
// in at an opening: while a first load is in progress the opened turns are
// not drawn, and the notice stands after them once they are, so a chat
// following at the bottom shows it when the load ends; the same holds where
// a record read after the notice changes what a turn draws. The notice is a
// row of the chat, as a notice of the engine's is (engineNotice, reload.go):
// wrapped at spaces to the width of each frame, read by scrolling the chat
// at every size the TUI draws, dismissed by no key, and taking nothing from
// the message line or the panel. It has no headline: its words are the whole
// of it.
func (a *App) showPresentStateNotice() int {
	after := map[string]bool{}
	for _, id := range chatTurns(a.state) {
		after[id] = true
	}
	for _, id := range a.openTurns {
		after[id] = true
	}
	return a.addNotice(engineNotice{opening: a.opening, afterTurns: after, lines: []string{noticePresentState}, atWords: true})
}

// noteSubmitReply handles what the reply to a submit or a retry says of the
// admitted turn. The notice of the admitted turn is shown when the reply
// carries opt_out_not_applied, once per reply, whether or not a snapshot is
// held, a replayed reply included; it changes neither the status line nor
// what the notice of the present state rests on, and no read answered later
// shows it again. It is of its turn and its conversation, not of an opening:
// it stands immediately after the turn's rows in the chat of the
// conversation the reply names, whenever that conversation is shown, so a
// reply handled after the operator switched conversations is shown in no
// other conversation and is not lost, but is read beside its turn when its
// conversation is opened again. It is history and lives as long as its turn
// is drawn: it is kept by its conversation and its turn, under no cap and
// evicted by no count, neither by later admissions in its own conversation
// nor by those in another (chat_notice.go). The turn's record keeps the
// reply's members.
func (a *App) noteSubmitReply(msg submitMsg) {
	if msg.err != nil {
		return
	}
	if msg.optOutNotApplied {
		conv := msg.conversationID
		if conv == "" && (!msg.sub.openingSet || msg.sub.opening == a.opening) {
			conv = a.conversationID
		}
		opening := a.opening
		if msg.sub.openingSet {
			opening = msg.sub.opening
		}
		a.addNotice(engineNotice{opening: opening, conv: conv, turn: msg.turnID, lines: []string{noticeAdmittedTurn}, atWords: true})
	}
	a.noteTurnSandbox(msg.turnID, msg.sandbox, msg.optOutNotApplied)
}

// turnSandbox is what a submit's reply said of a turn whose record does not
// exist yet.
type turnSandbox struct {
	sandbox          string
	optOutNotApplied bool
}

// noteTurnSandbox puts the reply's members on the turn's record, or keeps
// them until the record exists: a reply can be handled before the turn has a
// record, and a record is never made here, so a selected turn keeps the
// state and time its selection gave it.
func (a *App) noteTurnSandbox(turnID, sandbox string, optOutNotApplied bool) {
	if turnID == "" || sandbox == "" && !optOutNotApplied {
		return
	}
	if a.sandboxPending == nil {
		a.sandboxPending = map[string]turnSandbox{}
	}
	a.sandboxPending[turnID] = turnSandbox{sandbox: sandbox, optOutNotApplied: optOutNotApplied}
	a.settleTurnSandbox()
}

// settleTurnSandbox moves what replies said onto the records that now exist.
func (a *App) settleTurnSandbox() {
	if len(a.sandboxPending) == 0 {
		return
	}
	var turns map[string]TurnInfo
	for id, ts := range a.sandboxPending {
		ti, ok := a.state.Turns[id]
		if !ok {
			continue
		}
		if turns == nil {
			turns = copyMap(a.state.Turns)
		}
		if ts.sandbox != "" {
			ti.Sandbox = ts.sandbox
		}
		ti.OptOutNotApplied = ti.OptOutNotApplied || ts.optOutNotApplied
		turns[id] = ti
		delete(a.sandboxPending, id)
	}
	if turns != nil {
		a.state.Turns = turns
	}
}

// stateWithSandboxTurn is the state with UnsandboxedTurn set from the open
// conversation's open turn: its id when the turn's sandbox is "none", on a
// connection with the feature conversation_sandbox.
func (a *App) stateWithSandboxTurn() State {
	s := a.state
	s.UnsandboxedTurn = ""
	if !a.sandboxFeature() {
		return s
	}
	if ti, ok := a.openTurnOfConversation(); ok && ti.Sandbox == "none" {
		s.UnsandboxedTurn = ti.ID
	}
	return s
}
