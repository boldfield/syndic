package tui

import (
	"context"
	"encoding/json"

	"github.com/boldfield/syndic/internal/client"
	tea "github.com/charmbracelet/bubbletea"
)

// The words shown in place of a change set's state while its record is not
// settled (v6 addendum 3, section 4).
const (
	stateRefreshing = "refreshing…"
	stateUnknown    = "state unknown"
)

// readStatus is how the read of a turn's record begun last stands.
type readStatus int

const (
	readIdle    readStatus = iota // no read tracked: the record is as merged
	readPending                   // the read begun last has not finished
	readOK                        // the read begun last succeeded
	readFailed                    // the read begun last failed
)

// recordSync is what is known of the reads of one turn's record: the one begun
// last is the only one whose result counts.
type recordSync struct {
	began  int // the sequence of the read begun last
	status readStatus
}

// commandKey names a change set within a turn, for the commands outstanding on it.
func commandKey(turn, changeSet string) string { return turn + "\x00" + changeSet }

// refusedCommand is an apply or discard the engine refused: once the record
// settles, its sentence is the state's if the state does not admit the command.
type refusedCommand struct {
	turn      string
	changeSet string
	discard   bool
}

// turnReadCmd requests the turn's record as read number seq.
func turnReadCmd(ctx context.Context, gen int, cl *client.Client, turnID string, seq int) tea.Cmd {
	return func() tea.Msg {
		turn, err := cl.Turn(ctx, turnID)
		if err != nil {
			return turnMsg{gen: gen, id: turnID, seq: seq, err: err}
		}
		return turnMsg{gen: gen, turn: &turn, id: turnID, seq: seq}
	}
}

// beginRead begins a read of the turn's record. It is ordered after every read
// begun before it, and from now on only it counts.
func (a *App) beginRead(turn string) tea.Cmd {
	if a.cl == nil || turn == "" {
		return nil
	}
	a.readSeq++
	if a.recSync == nil {
		a.recSync = map[string]recordSync{}
	}
	a.recSync[turn] = recordSync{began: a.readSeq, status: readPending}
	return turnReadCmd(a.ctx, a.gen, a.cl, turn, a.readSeq)
}

// beginScopeReads begins a read of the record of every turn of the scope, oldest first.
func (a *App) beginScopeReads() []tea.Cmd {
	var cmds []tea.Cmd
	for _, id := range a.scopeTurns() {
		cmds = append(cmds, a.beginRead(id))
	}
	return cmds
}

// scopeTurns is the turns of the open conversation's scope: those it held when
// opened and those that joined it since.
func (a *App) scopeTurns() []string {
	seen := map[string]bool{}
	var ids []string
	add := func(id string) {
		if !seen[id] && a.state.inScope(id) {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, id := range a.openTurns {
		add(id)
	}
	if a.state.Scope != nil {
		for id := range a.state.Scope.Turns {
			add(id)
		}
	}
	return ids
}

// readLands decides whether the result of read seq of the turn counts, and
// records it. A result of a read begun before the last one is dropped, success
// or failure; a result with no sequence is not tracked and always counts.
func (a *App) readLands(turn string, seq int, failed bool) bool {
	if seq == 0 {
		return true
	}
	rs := a.recSync[turn]
	if seq != rs.began {
		return false
	}
	rs.status = readOK
	if failed {
		rs.status = readFailed
	}
	a.recSync[turn] = rs
	return true
}

// settled reports whether the turn's change set may be acted on: no apply or
// discard sent for it is outstanding and the read begun last succeeded.
func (a *App) settled(turn string) bool {
	switch a.recSync[turn].status {
	case readPending, readFailed:
		return false
	}
	return a.commandsOut[commandKey(turn, changeSetID(a.state.Turns[turn]))] == 0
}

// changeSetWord is what stands in for the state of the turn's change set while
// it is not settled, and "" once it is.
func (a *App) changeSetWord(turn string) string {
	switch {
	case a.recSync[turn].status == readFailed:
		return stateUnknown
	case !a.settled(turn):
		return stateRefreshing
	}
	return ""
}

// touchRecord begins a read again when the last one failed or was begun on an
// earlier connection, whose reply never counts: an entry selected, expanded or
// named by a command is read again.
func (a *App) touchRecord(turn string) tea.Cmd {
	switch rs := a.recSync[turn]; {
	case rs.status == readFailed, rs.status == readPending && !a.readOut(turn):
		return a.beginRead(turn)
	}
	return nil
}

// readOut reports whether a read of the turn's record begun on the present
// connection is out. A read begun on an earlier one is fenced off: its reply
// is dropped, so it stays pending until another read is begun.
func (a *App) readOut(turn string) bool {
	rs := a.recSync[turn]
	return rs.status == readPending && rs.began >= a.readFloor
}

// notSettledLine is what a command says when it names a change set that is not settled.
func notSettledLine(changeSet string) string {
	return "change set " + changeSet + " is being refreshed; nothing sent"
}

// effectsNotSettledLine is notSettledLine for a turn with effects and no change set.
func effectsNotSettledLine(turn string) string {
	return "the effects of turn " + turn + " are being refreshed; nothing sent"
}

// commandStarted counts an apply or discard sent for the change set.
func (a *App) commandStarted(turn, changeSet string) {
	if a.commandsOut == nil {
		a.commandsOut = map[string]int{}
	}
	a.commandsOut[commandKey(turn, changeSet)]++
}

// commandFinished uncounts one.
func (a *App) commandFinished(turn, changeSet string) {
	k := commandKey(turn, changeSet)
	if a.commandsOut[k] > 0 {
		a.commandsOut[k]--
	}
	if a.commandsOut[k] == 0 {
		delete(a.commandsOut, k)
	}
}

// admitsCommand reports whether the turn's change set, as recorded, takes the command.
func admitsCommand(ti TurnInfo, discard bool) bool {
	if discard {
		return discardable(ti)
	}
	return ti.ChangeSet == nil || applicable(ti.ChangeSet.State) || (ti.ChangeSet.State == "applied" && effectSetOpen(ti.EffectsState))
}

// notAdmittedLine is the sentence for a command a settled state does not admit.
func notAdmittedLine(changeSet, state string, discard bool) string {
	verb := "apply"
	if discard {
		verb = "discard"
	}
	return safeLine("change set " + changeSet + " is " + state + "; nothing to " + verb)
}

// settleRefused says, once the record has settled, the sentence for a refused
// command whose state does not admit it, in place of the refusal.
func (a *App) settleRefused(turn string) {
	if len(a.refused) == 0 || !a.settled(turn) {
		return
	}
	kept := a.refused[:0]
	for _, r := range a.refused {
		if r.turn != turn {
			kept = append(kept, r)
			continue
		}
		ti := a.state.Turns[turn]
		if ti.ChangeSet != nil && ti.ChangeSet.ID == r.changeSet && !admitsCommand(ti, r.discard) {
			a.say(notAdmittedLine(r.changeSet, ti.ChangeSet.State, r.discard))
		}
	}
	a.refused = kept
}

// eventTurns is the turns whose records an event of a change set invalidates,
// by "Whose event": the turn it names, else the turn whose record holds the
// change set it names, and with none to be found every turn of the scope. A
// turn outside the scope changes nothing.
func (a *App) eventTurns(body json.RawMessage) []string {
	var b struct {
		TurnID      string `json:"turn_id"`
		ChangeSetID string `json:"change_set_id"`
	}
	_ = json.Unmarshal(body, &b)
	turn := b.TurnID
	if turn == "" && b.ChangeSetID != "" {
		for id, ti := range a.state.Turns {
			if ti.ChangeSet != nil && ti.ChangeSet.ID == b.ChangeSetID {
				turn = id
				break
			}
		}
	}
	switch {
	case turn == "":
		return a.scopeTurns()
	case a.state.inScope(turn):
		return []string{turn}
	}
	return nil
}
