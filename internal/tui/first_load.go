package tui

// firstLoadState is where a first load stands (v6 addendum 8, section 1).
type firstLoadState int

const (
	firstLoadNone      firstLoadState = iota // no opening with turns is on record
	firstLoadRunning                         // an opened turn is still awaited
	firstLoadEnded                           // the first moment none was awaited has passed
	firstLoadAbandoned                       // an opening or a new conversation ended it while awaited
)

// firstLoad is the record of the first load of the last opening: the opened
// turns in order, which of them are still awaited and which had their record
// read.
type firstLoad struct {
	state   firstLoadState
	baseSeq int // a read counts only if its sequence is above this: begun at or after the opening
	turns   []string
	awaited map[string]bool
	read    map[string]bool
}

// beginFirstLoad starts the record of an opening of the given turns; with no
// turns, or none at all (showing a new conversation), it begins no first load.
// Any first load in progress is abandoned, so its late replies count for nothing.
func (a *App) beginFirstLoad(turnIDs []string) {
	fl := &firstLoad{baseSeq: a.readSeq, awaited: map[string]bool{}, read: map[string]bool{}}
	for _, id := range turnIDs {
		if id == "" || fl.awaited[id] {
			continue
		}
		fl.turns = append(fl.turns, id)
		fl.awaited[id] = true
	}
	if len(fl.turns) > 0 {
		fl.state = firstLoadRunning
	} else if a.firstLoadInProgress() {
		fl.state = firstLoadAbandoned
	}
	a.firstLoad = fl
}

// settleFirstLoad takes the result of read seq of the turn, which passed the
// connection check and readLands: a success or a failure settles the turn.
func (a *App) settleFirstLoad(turn string, seq int, failed bool) {
	fl := a.firstLoad
	if fl == nil || seq <= fl.baseSeq {
		return
	}
	if !fl.has(turn) {
		return
	}
	if !failed {
		fl.read[turn] = true
	}
	if fl.state != firstLoadRunning {
		return
	}
	delete(fl.awaited, turn)
	if len(fl.awaited) == 0 {
		fl.state = firstLoadEnded
	}
}

func (fl *firstLoad) has(turn string) bool {
	for _, id := range fl.turns {
		if id == turn {
			return true
		}
	}
	return false
}

// firstLoadInProgress reports whether the chat is in a first load.
func (a *App) firstLoadInProgress() bool {
	return a.firstLoad != nil && a.firstLoad.state == firstLoadRunning
}

// firstLoadCount is <k> of <n>: the opened turns no longer awaited, and all of them.
func (a *App) firstLoadCount() (k, n int) {
	if a.firstLoad == nil {
		return 0, 0
	}
	n = len(a.firstLoad.turns)
	return n - len(a.firstLoad.awaited), n
}

// openedTurns is the turns the conversation held at the opening, oldest first.
func (a *App) openedTurns() []string {
	if a.firstLoad == nil {
		return nil
	}
	return append([]string(nil), a.firstLoad.turns...)
}

// openedTurnRead reports whether a read of the opened turn's record succeeded
// since the opening, as its result said and not as a.state.Turns holds it.
func (a *App) openedTurnRead(turn string) bool {
	return a.firstLoad != nil && a.firstLoad.read[turn]
}
