package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// hideReplyMsg carries what became of a /hide or /unhide request for one
// conversation. It says which opening of the chat and which connection sent
// the request, since the reply is judged against both when it is handled.
type hideReplyMsg struct {
	conv    string
	hide    bool // the request hid; false: it showed
	opening int  // the opening of the chat that sent it
	cl      *client.Client
	mark    int // the conflicts seen for the conversation when the request was sent
	reply   wire.ConversationHiddenReply
	err     error
}

const hideUnsupported = "the engine does not support hiding"

func cmdHide(a *App, args []string) tea.Cmd   { return a.hideCommand("/hide", true, args) }
func cmdUnhide(a *App, args []string) tea.Cmd { return a.hideCommand("/unhide", false, args) }

// hideCommand hides or shows the open conversation. Before the first submit
// there is no conversation, and nothing is sent; so too when the connection's
// hello lacks the feature.
func (a *App) hideCommand(word string, hide bool, args []string) tea.Cmd {
	if hide && a.cl != nil && len(args) == 0 && a.conversationID != "" {
		if blocked, late := a.blockingSubmit(a.conversationID); blocked {
			if late {
				a.say("/hide: a submit to this conversation may have been sent and has no reply or turn yet, and it can still be admitted; nothing is sent. This can last: `x` in the conversation list and `syndic hide` hide a conversation without moving the chat, and a submit admitted late shows it again all the same")
			} else {
				a.say("/hide: a submit to this conversation has no reply or turn yet, and it could be admitted after the hiding; nothing is sent. Enter /hide again once it has its outcome")
			}
			return nil
		}
	}
	switch {
	case len(args) > 0:
		a.refusal = "usage: " + word
		return nil
	case a.cl == nil:
		a.refusal = "engine: not connected"
		return nil
	case !a.cl.HelloHasFeature(wire.FeatureConversationHidden):
		a.say(word + ": " + hideUnsupported)
		return nil
	case a.conversationID == "":
		verb := "hide"
		if !hide {
			verb = "show"
		}
		a.say(word + ": there is nothing to " + verb + " yet; the first submit creates a conversation")
		return nil
	}
	cl, ctx, conv, opening := a.cl, a.ctx, a.conversationID, a.opening
	mark := a.hideConflicts[conv]
	if hide {
		a.holdStarted(opening, conv)
	} else {
		a.showStarted(conv)
	}
	return func() tea.Msg {
		return sendHidden(ctx, cl, conv, hide, opening, mark)
	}
}

func sendHidden(ctx context.Context, cl *client.Client, conv string, hide bool, opening, mark int) tea.Msg {
	reply, err := cl.SetConversationHidden(ctx, conv, hide)
	return hideReplyMsg{conv: conv, hide: hide, opening: opening, cl: cl, mark: mark, reply: reply, err: err}
}

// leaveInputs are what the decision to leave the open conversation after a
// /hide depends on.
type leaveInputs struct {
	hidden         bool // the reply says the conversation is hidden
	sameOpening    bool // the opening on screen is the one that sent the request
	sameConnection bool // the connection now is the one that sent it
	stale          bool // the reply's seq is lower than the highest seen: a state replaced
}

// leavesConversation says whether the reply to /hide takes the chat off the
// conversation, to an empty one that the next submit creates.
func leavesConversation(in leaveInputs) bool {
	return in.hidden && in.sameOpening && in.sameConnection && !in.stale
}

// noteHiddenSeq keeps the highest seq seen for the reply's conversation and
// says whether the reply is of a state already replaced. An answer from a
// connection other than the current one is neither counted nor judged: the
// numbers of two journals say nothing of each other.
func (a *App) noteHiddenSeq(cl *client.Client, reply wire.ConversationHiddenReply) (stale bool) {
	stale, _ = a.noteSeq(cl, reply)
	return stale
}

// noteSeq is noteHiddenSeq that also says whether the reply raised the highest
// seq of its conversation. A first observation at seq 0, a conversation never
// changed, is not a rise; one above 0 is.
func (a *App) noteSeq(cl *client.Client, reply wire.ConversationHiddenReply) (stale, raised bool) {
	if cl == nil || cl != a.cl {
		return false, false
	}
	held, seen := a.hiddenSeqs[reply.ID]
	if seen && reply.Seq < held {
		return true, false
	}
	raised = reply.Seq > held
	if a.hiddenSeqs == nil {
		a.hiddenSeqs = map[string]int64{}
	}
	a.hiddenSeqs[reply.ID] = reply.Seq
	return false, raised
}

// runsOn says what is still running in the open conversation, to be named in
// the notice of leaving it: a turn and an apply each run on.
func (a *App) runsOn() string {
	var parts []string
	if turn := a.state.CurrentTurn; turn != "" && a.state.inScope(turn) && !isTerminalState(a.state.TurnState[turn]) {
		parts = append(parts, "turn "+shortID(turn))
	}
	for key, n := range a.commandsOut {
		turn, _, _ := strings.Cut(key, "\x00")
		if n > a.discardsOut[key] && a.state.inScope(turn) {
			parts = append(parts, "an apply of turn "+shortID(turn))
			break
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "; " + strings.Join(parts, " and ") + " there runs on"
}

// discardStarted counts a discard among the commands sent, so that an apply
// outstanding can be told from it.
func (a *App) discardStarted(turn, changeSet string) {
	if a.discardsOut == nil {
		a.discardsOut = map[string]int{}
	}
	a.discardsOut[commandKey(turn, changeSet)]++
}

// discardFinished uncounts one.
func (a *App) discardFinished(turn, changeSet string) {
	k := commandKey(turn, changeSet)
	if a.discardsOut[k] > 0 {
		a.discardsOut[k]--
	}
	if a.discardsOut[k] == 0 {
		delete(a.discardsOut, k)
	}
}

// hiddenPending is a /hide or /unhide of a conversation that had no answer.
type hiddenPending struct {
	conv string
	word string // "/hide", "/unhide" or "x"
	list bool   // the change was made from the conversation list
}

// hideNotKnown is the notice of a change that may have been sent and had no
// reply of its own.
func hideNotKnown(word, who string) string {
	return word + ": " + who + ": not known whether the conversation was changed; the change may still take effect, and it is not sent again"
}

func (a *App) onHideReply(msg hideReplyMsg) (tea.Model, tea.Cmd) {
	word := "/unhide"
	if msg.hide {
		word = "/hide"
	} else {
		a.showFinished(msg)
	}
	who := "conversation " + msg.conv
	if msg.err != nil {
		if msg.hide {
			// Every way a request ends is a decision: it leaves, it stays, or
			// the outcome is not known. A later read of the state does not renew it.
			a.holdEnded(msg.opening, msg.conv)
		}
		var cmd tea.Cmd
		switch client.OutcomeOf(msg.err) {
		case client.OutcomeReply:
			a.say(word + ": " + who + ": " + formatRefusal(msg.err) + "; the conversation stays open")
		case client.OutcomeNeverSent:
			a.say(word + ": " + who + ": the request was not sent; nothing was changed")
		default:
			cmd = a.onHiddenUnknown(word, msg, false)
		}
		return a, tea.Batch(cmd, a.resolveHideWaits(msg.conv))
	}
	reply := msg.reply
	sameConnection := msg.cl != nil && msg.cl == a.cl
	stale := a.noteHiddenSeq(msg.cl, reply)
	who = "conversation " + reply.ID
	// A success makes an open list read again, whatever it stores.
	reread := a.rereadAfterChange(msg.cl)
	if !msg.hide {
		switch {
		case stale:
			a.say(word + ": " + who + ": the state has changed since")
		case reply.Hidden:
			a.say(word + ": " + who + " is hidden")
		default:
			a.say(word + ": " + who + " is shown")
		}
		return a, tea.Batch(reread, a.resolveHideWaits(msg.conv))
	}
	d := &hideDecision{
		word:           word,
		conv:           reply.ID,
		opening:        msg.opening,
		cl:             msg.cl,
		seq:            reply.Seq,
		mark:           msg.mark,
		sameConnection: sameConnection,
		stale:          stale,
	}
	switch {
	case !reply.Hidden:
		a.holdEnded(msg.opening, msg.conv)
		a.say(word + ": " + who + " is not hidden")
		return a, reread
	case stale:
		a.holdEnded(msg.opening, msg.conv)
		a.say(word + ": " + who + ": the state has changed since; the screen stays")
		return a, reread
	case !d.canLeave(a):
		// Only the notice changes: another opening, or another connection.
		a.holdEnded(msg.opening, msg.conv)
		a.say(word + ": " + who + " is hidden; open it again with /switch " + reply.ID)
		return a, reread
	case a.showsOut[d.conv] > 0:
		// A change by this TUI that would show the conversation has no outcome:
		// the decision waits for it, and the prompt stays held.
		a.hideWaits = append(a.hideWaits, d)
		return a, reread
	}
	return a, tea.Batch(reread, a.decideHide(d))
}

// rereadAfterChange reads the open list again from its first page, in the kind
// it has, when a change by this TUI succeeded, whichever connection carried
// the reply: only the counting of the highest seq belongs to a connection. It
// does not open a list that was closed or change the kind of one that is open.
func (a *App) rereadAfterChange(cl *client.Client) tea.Cmd {
	if cl == nil || !a.listOpen() {
		return nil
	}
	return a.rereadConversations()
}

// rereadAfterRise reads the open list again when an answer raised the highest
// seq of a conversation: what the list shows, or is about to show, may be older
// than what the TUI has just learned.
func (a *App) rereadAfterRise(cl *client.Client, raised bool) tea.Cmd {
	if !raised {
		return nil
	}
	return a.rereadAfterChange(cl)
}

// listChangeMsg carries what became of an x in the conversation list. It is
// handled whatever has become of the list that sent it.
type listChangeMsg struct {
	conv  string
	hide  bool // the request hid; false: it showed
	cl    *client.Client
	reply wire.ConversationHiddenReply
	err   error
}

// onListChange handles the reply to an x. It is never dropped: it is counted in
// the highest seq, a refusal is reported as one, and a success reads the open
// list again, in the kind it has now. It does not move the chat.
func (a *App) onListChange(msg listChangeMsg) (tea.Model, tea.Cmd) {
	const word = "x"
	who := "conversation " + msg.conv
	shown := hideReplyMsg{conv: msg.conv, hide: msg.hide, cl: msg.cl, reply: msg.reply, err: msg.err}
	if !msg.hide {
		a.showFinished(shown)
	}
	if msg.err != nil {
		var cmd tea.Cmd
		switch client.OutcomeOf(msg.err) {
		case client.OutcomeReply:
			a.say(word + ": " + who + ": " + formatRefusal(msg.err))
		case client.OutcomeNeverSent:
			a.say(word + ": " + who + ": the request was not sent; nothing was changed")
		default:
			cmd = a.onHiddenUnknown(word, shown, true)
		}
		return a, tea.Batch(cmd, a.resolveHideWaits(msg.conv))
	}
	who = "conversation " + msg.reply.ID
	stale := a.noteHiddenSeq(msg.cl, msg.reply)
	switch {
	case stale:
		a.say(word + ": " + who + ": the state has changed since")
	case msg.reply.Hidden:
		a.say(word + ": " + who + " is hidden")
	default:
		a.say(word + ": " + who + " is shown")
	}
	return a, tea.Batch(a.rereadAfterChange(msg.cl), a.resolveHideWaits(msg.conv))
}

// rowReadMsg carries the answer of a read of one row of a reading of the list
// that was sent without hidden.
type rowReadMsg struct {
	gen   int
	epoch int // the reading that asked
	conv  string
	cl    *client.Client
	reply wire.ConversationHiddenReply
	err   error
}

// readRowsCmd reads the state of each row of a reading that was sent without
// hidden. The reads carry their reading's number.
func (a *App) readRowsCmd(epoch int, items []wire.ConversationSummary) tea.Cmd {
	var cmds []tea.Cmd
	gen, cl, ctx := a.gen, a.cl, a.ctx
	for _, it := range items {
		if it.Hidden != nil {
			continue
		}
		id := it.ID
		cmds = append(cmds, func() tea.Msg {
			reply, err := cl.ConversationHidden(ctx, id)
			return rowReadMsg{gen: gen, epoch: epoch, conv: id, cl: cl, reply: reply, err: err}
		})
	}
	return tea.Batch(cmds...)
}

// onRowRead handles the answer of the read of a row. In the current reading it
// sets the row's mark unless the answer is of a state already replaced, and
// does not read the list again. In any other it sets no mark, and an answer
// that raises the highest seq reads the list that is open now again.
func (a *App) onRowRead(msg rowReadMsg) (tea.Model, tea.Cmd) {
	current := msg.gen == a.gen && a.conv != nil && a.conv.workspaces == nil && msg.epoch == a.conv.epoch && msg.cl == a.cl
	if msg.err != nil {
		if current {
			a.say("conversation list: could not read whether conversation " + msg.conv + " is hidden; it stays marked not known")
		}
		return a, nil
	}
	stale, raised := a.noteSeq(msg.cl, msg.reply)
	if !current {
		return a, a.rereadAfterRise(msg.cl, raised)
	}
	if stale {
		return a, nil
	}
	for i := range a.conv.items {
		if a.conv.items[i].ID == msg.conv {
			hidden := msg.reply.Hidden
			a.conv.items[i].Hidden = &hidden
		}
	}
	return a, nil
}

// hideDecision is a /hide that succeeded and has not yet been decided.
type hideDecision struct {
	word           string
	conv           string
	opening        int
	cl             *client.Client
	seq            int64
	mark           int  // the conflicts seen before the request was sent
	sameConnection bool // the connection was the one that sent it when the reply was handled
	stale          bool
	shows          []showOutcome // the outcomes of changes that would show it, while this waited
}

// canLeave says whether the opening and the connection now are the ones that
// sent the request.
func (d *hideDecision) canLeave(a *App) bool {
	return leavesConversation(leaveInputs{
		hidden:         true,
		sameOpening:    d.opening == a.opening && d.conv == a.conversationID,
		sameConnection: d.cl != nil && d.cl == a.cl,
		stale:          false,
	})
}

// showOutcome is what became of a change by this TUI that would show a
// conversation, as the decision of a /hide that waited for it sees it.
type showOutcome struct {
	success bool
	seq     int64
	unknown bool // it may have been sent and had no reply
}

// decideHide acts on a /hide that succeeded, with nothing waited for: it
// leaves unless something seen conflicts with it, and then reads the state first.
func (a *App) decideHide(d *hideDecision) tea.Cmd {
	if !d.canLeave(a) {
		a.holdEnded(d.opening, d.conv)
		a.say(d.word + ": conversation " + d.conv + " is hidden; open it again with /switch " + d.conv)
		return nil
	}
	if a.hideConflicts[d.conv] > d.mark {
		return a.reconcileHide(d)
	}
	a.leaveHidden(d)
	return nil
}

func (a *App) leaveHidden(d *hideDecision) {
	running := a.runsOn()
	a.holdEnded(d.opening, d.conv)
	a.openConversation("", nil)
	a.say(fmt.Sprintf("%s: conversation %s is hidden; open it again with /switch %s%s", d.word, d.conv, d.conv, running))
}

// hiddenReadMsg carries the answer of a read of a conversation's state.
type hiddenReadMsg struct {
	conv  string
	word  string // the command a read with no /hide to reconcile stands behind
	cl    *client.Client
	d     *hideDecision // the /hide that the read reconciles, or nil
	mark  int           // the conflicts seen when the read was sent
	reply wire.ConversationHiddenReply
	err   error
}

// readHiddenCmd reads whether the conversation is hidden.
func readHiddenCmd(ctx context.Context, cl *client.Client, conv, word string, d *hideDecision, mark int) tea.Cmd {
	return func() tea.Msg {
		reply, err := cl.ConversationHidden(ctx, conv)
		return hiddenReadMsg{conv: conv, word: word, cl: cl, d: d, mark: mark, reply: reply, err: err}
	}
}

// reconcileHide reads the state before leaving, since something seen
// conflicts with it. The prompt stays held until the answer is handled.
func (a *App) reconcileHide(d *hideDecision) tea.Cmd {
	return readHiddenCmd(a.ctx, a.cl, d.conv, d.word, d, a.hideConflicts[d.conv])
}

// onHiddenRead handles the answer of a read of a conversation's state.
func (a *App) onHiddenRead(msg hiddenReadMsg) (tea.Model, tea.Cmd) {
	d := msg.d
	word := msg.word
	if d != nil {
		word = d.word
	}
	if word == "" {
		word = "/hide"
	}
	who := "conversation " + msg.conv
	left := false
	if d != nil {
		// leaving ends the hold itself, before the opening changes
		defer func() {
			if !left {
				a.holdEnded(d.opening, d.conv)
			}
		}()
	}
	if msg.err != nil {
		if d != nil {
			a.say(word + ": " + who + ": could not read whether it is hidden; the screen stays")
		} else {
			a.say(word + ": " + who + ": could not read whether it is hidden")
		}
		return a, nil
	}
	reply := msg.reply
	who = "conversation " + reply.ID
	stale, raised := a.noteSeq(msg.cl, reply)
	reread := a.rereadAfterRise(msg.cl, raised)
	state := "is not hidden"
	if reply.Hidden {
		state = "is hidden"
	}
	switch {
	case msg.cl == nil || msg.cl != a.cl:
		a.say(word + ": " + who + ": read on an earlier connection; " + state + " there")
	case stale:
		a.say(word + ": " + who + ": the state has changed since; the screen stays")
	case d == nil:
		a.say(word + ": " + who + " " + state + " (read; this does not show whether the change ran)")
	case !reply.Hidden:
		a.say(word + ": " + who + " is not hidden; the screen stays")
	case a.hideConflicts[d.conv] > msg.mark:
		a.say(word + ": " + who + ": the conversation was seen again while its state was read, so the screen stays")
	case !d.canLeave(a):
		a.say(word + ": " + who + " is hidden; open it again with /switch " + reply.ID)
	default:
		left = true
		a.leaveHidden(d)
	}
	return a, reread
}

// onHiddenUnknown handles a /hide or /unhide that had no reply of its own, as
// a change of name is: it is never sent again, and the state is read once the
// TUI is connected, where that connection's hello has the feature.
func (a *App) onHiddenUnknown(word string, msg hideReplyMsg, fromList bool) tea.Cmd {
	who := "conversation " + msg.conv
	if a.cl == nil || a.cl == msg.cl {
		a.hiddenUnknown = append(a.hiddenUnknown, hiddenPending{conv: msg.conv, word: word, list: fromList})
		a.say(hideNotKnown(word, who))
		return nil
	}
	if !a.cl.HelloHasFeature(wire.FeatureConversationHidden) {
		a.say(word + ": " + who + ": not known whether the conversation was changed; could not read the state" + listNotRefreshed(a, fromList))
		return nil
	}
	a.say(hideNotKnown(word, who))
	cmd := readHiddenCmd(a.ctx, a.cl, msg.conv, word, nil, 0)
	if fromList && a.listOpen() {
		return tea.Batch(cmd, a.rereadConversations())
	}
	return cmd
}

// listNotRefreshed says that an open list could not be read again, where a
// change from the list was left with no answer and the connection cannot read.
func listNotRefreshed(a *App, fromList bool) string {
	if fromList && a.conv != nil && a.conv.workspaces == nil {
		return "; the conversation list could not be refreshed"
	}
	return ""
}

// afterReconnectHidden is what a new connection owes the changes left with no
// answer: a read of each conversation's state, or a notice that it cannot be
// read. The state it finds is not taken as proof that a request ran, and it
// moves nothing on screen.
func (a *App) afterReconnectHidden() []tea.Cmd {
	pending := a.hiddenUnknown
	a.hiddenUnknown = nil
	if len(pending) == 0 {
		return nil
	}
	fromList := slices.ContainsFunc(pending, func(p hiddenPending) bool { return p.list })
	if !a.cl.HelloHasFeature(wire.FeatureConversationHidden) {
		for i, p := range pending {
			if !slices.Contains(pending[:i], p) {
				a.say(p.word + ": conversation " + p.conv + ": could not read the state; it is still not known whether the change was made" + listNotRefreshed(a, p.list))
			}
		}
		return nil
	}
	var cmds []tea.Cmd
	for i, p := range pending {
		if !slices.Contains(pending[:i], p) {
			cmds = append(cmds, readHiddenCmd(a.ctx, a.cl, p.conv, p.word, nil, 0))
		}
	}
	if fromList && a.listOpen() {
		cmds = append(cmds, a.rereadConversations())
	}
	return cmds
}

// showStarted counts a change by this TUI that would show the conversation
// and has no outcome yet. One started while a /hide of it is being decided is
// itself something seen.
func (a *App) showStarted(conv string) {
	if a.showsOut == nil {
		a.showsOut = map[string]int{}
	}
	a.showsOut[conv]++
	a.noteSeenAgain(conv)
}

// showFinished gives the change its outcome and hands it to the /hide that
// waits for it.
func (a *App) showFinished(msg hideReplyMsg) {
	if a.showsOut[msg.conv] > 0 {
		a.showsOut[msg.conv]--
	}
	if a.showsOut[msg.conv] == 0 {
		delete(a.showsOut, msg.conv)
	}
	out := showOutcome{}
	switch {
	case msg.err == nil:
		out.success, out.seq = true, msg.reply.Seq
	case client.OutcomeOf(msg.err) == client.OutcomeNeverSent:
		return // it changed nothing
	case client.OutcomeOf(msg.err) != client.OutcomeReply:
		out.unknown = true
	}
	for _, d := range a.hideWaits {
		if d.conv == msg.conv {
			d.shows = append(d.shows, out)
		}
	}
}

// resolveHideWaits decides the /hide requests of the conversation that waited
// for changes to show it, once none is left. A success of a change with a
// higher seq keeps the chat; one that is not known keeps it too; a refusal, or
// a success that does not supersede the hide, is followed by the read.
func (a *App) resolveHideWaits(conv string) tea.Cmd {
	if a.showsOut[conv] > 0 {
		return nil
	}
	var cmds []tea.Cmd
	waits := a.hideWaits
	a.hideWaits = nil
	for _, d := range waits {
		if d.conv != conv {
			a.hideWaits = append(a.hideWaits, d)
			continue
		}
		cmds = append(cmds, a.resolveHideWait(d))
	}
	return tea.Batch(cmds...)
}

func (a *App) resolveHideWait(d *hideDecision) tea.Cmd {
	who := "conversation " + d.conv
	var superseded, unknown, reconcile bool
	for _, o := range d.shows {
		switch {
		case o.unknown:
			unknown = true
		case o.success && o.seq > d.seq:
			superseded = true
		default:
			reconcile = true
		}
	}
	switch {
	case !d.canLeave(a):
		a.holdEnded(d.opening, d.conv)
		a.say(d.word + ": " + who + " is hidden; open it again with /switch " + d.conv)
	case superseded:
		a.holdEnded(d.opening, d.conv)
		a.say(d.word + ": " + who + ": a later /unhide of this TUI succeeded; the screen stays")
	case unknown:
		a.holdEnded(d.opening, d.conv)
		a.say(d.word + ": " + who + ": a change to show it again has no known outcome, so the screen stays")
	case reconcile:
		return a.reconcileHide(d)
	default:
		return a.decideHide(d)
	}
	return nil
}

// noteSeenAgain records that something seen conflicts with leaving the
// conversation, for every /hide of it that has not been decided.
func (a *App) noteSeenAgain(conv string) {
	if a.hidesPending[conv] == 0 {
		return
	}
	if a.hideConflicts == nil {
		a.hideConflicts = map[string]int{}
	}
	a.hideConflicts[conv]++
}

// noteListed records the conversations of a list the TUI has handled: in a
// default listing each is an item, and in an inclusive one an item with
// hidden: false is. An item that does not say is not one.
func (a *App) noteListed(items []wire.ConversationSummary, inclusive bool) {
	if len(a.hidesPending) == 0 {
		return
	}
	for _, c := range items {
		if inclusive && (c.Hidden == nil || *c.Hidden) {
			continue
		}
		a.noteSeenAgain(c.ID)
	}
}

// outstandingSubmit is a submit this TUI sent that has no outcome yet.
type outstandingSubmit struct {
	conv string // the conversation it was sent to; empty when it was to create one
	late bool   // it may have been sent and has had no reply
}

func (a *App) submitStarted(id, conv string) {
	if a.submitsOut == nil {
		a.submitsOut = map[string]*outstandingSubmit{}
	}
	a.submitsOut[id] = &outstandingSubmit{conv: conv}
}

// submitAnswered gives a submit its outcome when its own reply is handled or
// when the client library reports it never sent; one that may have been sent
// with no reply stays outstanding. A provisional refusal is handled before
// this and keeps the entry until the question is answered.
func (a *App) submitAnswered(msg submitMsg) {
	entry := a.submitsOut[msg.sub.id]
	if entry == nil {
		return
	}
	if msg.err != nil {
		switch client.OutcomeOf(msg.err) {
		case client.OutcomePossiblySent, client.OutcomeNoReply:
			entry.late = true
			return
		}
	}
	delete(a.submitsOut, msg.sub.id)
}

// submitSeen gives a submit its outcome when its turn is seen.
func (a *App) submitSeen(id string) {
	delete(a.submitsOut, id)
}

// blockingSubmit says whether a submit this TUI sent to the conversation has
// no outcome, and whether any of them may have been sent with no reply.
func (a *App) blockingSubmit(conv string) (blocked, late bool) {
	for _, s := range a.submitsOut {
		if s.conv == conv {
			blocked = true
			late = late || s.late
		}
	}
	return blocked, late
}

// holdsPrompt says whether a /hide sent from the opening on screen has not
// been decided, so that nothing is submitted from it.
func (a *App) holdsPrompt() bool { return a.hideHolds[a.opening] > 0 }

func (a *App) holdStarted(opening int, conv string) {
	if a.hideHolds == nil {
		a.hideHolds = map[int]int{}
	}
	if a.hidesPending == nil {
		a.hidesPending = map[string]int{}
	}
	a.hideHolds[opening]++
	a.hidesPending[conv]++
}

func (a *App) holdEnded(opening int, conv string) {
	if a.hideHolds[opening] > 0 {
		a.hideHolds[opening]--
	}
	if a.hideHolds[opening] == 0 {
		delete(a.hideHolds, opening)
	}
	if a.hidesPending[conv] > 0 {
		a.hidesPending[conv]--
	}
	if a.hidesPending[conv] == 0 {
		delete(a.hidesPending, conv)
		delete(a.hideConflicts, conv)
	}
}
