package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/boldfield/syndic/internal/client"
	"github.com/boldfield/syndic/internal/wire"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/google/uuid"
)

type tab int

const (
	tabChat tab = iota
	tabTranscript
	tabParticipants
	numTabs
)

// tabChanges follows the fixed tabs. It exists whenever a turn of the open
// conversation's scope has a change set in a merged record, so a conversation
// without one never shows it.
const tabChanges = numTabs

// tabBarHeight and stripHeight are the one-line regions at the top and bottom.
const (
	tabBarHeight = 1
	stripHeight  = 1
)

// App is the root Bubble Tea model. All of its state changes in Update; the
// commands it starts only carry results back as messages.
type App struct {
	ctx    context.Context
	cancel context.CancelFunc
	socket string

	// gen numbers connection attempts. A message from an older one is stale.
	gen int
	cl  *client.Client

	width, height  int
	state          State
	tab            tab
	input          textarea.Model
	killBuf        string                        // the text the last kills removed from the input, for Ctrl+Y; not persisted, not the clipboard
	killRun        bool                          // the last key was a kill, so the next kill joins killBuf
	killPrev       bool                          // killRun as the current key found it
	undo           undoList                      // the steps of undo for the main input
	history        inputHistory                  // the texts submitted from the main input in this process; never written to disk
	walk           *historyWalk                  // the walk through the history under way, or nil
	search         *historySearch                // the Ctrl+R search under way, or nil
	recalled       *inputState                   // the recalled entry no list opens on until the input differs from it, or nil
	exitArmed      bool                          // one Ctrl+C or Ctrl+D has been pressed where it detaches; the next one detaches
	refusal        string                        // the one-line message under the body: a refusal, or what a command did
	panel          []string                      // lines shown in place of the tab until dismissed: /help, /why, the release warning
	panelRow       int                           // first visible line of the panel; PgUp and PgDn move it
	nameSeqs       map[string]int64              // the highest seq seen in a conversation_name reply, per conversation
	convName       *string                       // the open conversation's name, when it is known
	submitsOut     map[string]*outstandingSubmit // submits this TUI sent that have no outcome yet, by submission id
	hideHolds      map[int]int                   // /hide requests awaiting their decision, by the opening that sent them: the prompt is held meanwhile
	sandbox        *sandboxSnapshot              // the snapshot of the open conversation's sandbox state, if one is held
	presentNotice  int                           // the id of the notice of the present state in the chat, or 0 while none is
	sandboxPending map[string]turnSandbox        // what a submit's reply said of a turn whose record does not exist yet
	sandboxFloor   map[string]int64              // the greatest seq handled in a conversation_sandbox reply or event, per conversation, on this connection
	sandboxSaid    *sandboxSaid                  // the notice a /sandbox command showed of the snapshot held, withdrawn with that snapshot
	hiddenSeqs     map[string]int64              // the highest seq seen in a conversation_hidden reply, per conversation, on this connection
	hidesPending   map[string]int                // /hide requests of a conversation not yet decided
	hideConflicts  map[string]int                // what was seen that conflicts with leaving, per conversation with a /hide pending
	showsOut       map[string]int                // changes by this TUI that would show a conversation and have no outcome yet
	hideWaits      []*hideDecision               // /hide requests that succeeded and wait for such a change
	hiddenUnknown  []hiddenPending               // conversations whose /hide or /unhide had no answer, to be read once connected
	opening        int                           // counts the openings of the chat: a conversation opened again is another opening
	nameUnknown    []string                      // conversations whose change of name had no answer, to be read once connected
	fork           *forkMark                     // the open conversation's fork point when it is a child
	convNameKnown  bool                          // a reply has set convName for the open conversation
	conv           *convChooser                  // the open /conversations list, or nil
	convEpoch      int                           // counts openings of the list, to drop late replies
	question       *question                     // the yes/no question being answered: a quick profile approval or provisional deadlines
	questions      []*question                   // questions waiting behind it, or behind confirm
	confirm        confirmPrompt                 // a confirmation prompt waiting for its reason; it takes the next line typed
	applyForm      *applyForm                    // the /apply choice form, bound to one change set
	reasonForm     *reasonForm                   // a form prompting for a required reason (Huh or fallback)

	statusRefreshPending bool
	statusDirty          bool // a trigger arrived while a refresh was in flight
	now                  func() time.Time
	tick                 func(time.Duration, func(time.Time) tea.Msg) tea.Cmd // schedules a message after a duration; tea.Tick, or a test's clock
	tickRunning          bool
	onEvent              func(wire.Frame)
	onSubmitRequest      func(wire.SubmitRequest)
	allowProvisional     bool // the user accepted provisional deadlines for this process

	content              *ContentCache
	drafts               *bool                                 // the user's drafts toggle; nil until set, then it overrides the quick profile
	quickSelection       *QuickSelection                       // quick profile state
	workDir              string                                // where the quick profile search starts; the process directory when empty
	chatRowsFn           func() ([]string, []FollowRow, []int) // tests only: stands in for the chat's rows
	chatHeight           int                                   // tests only: when positive, the rows the chat shows
	chatFollow           *Follow                               // where the chat tab stands: at the bottom, or holding a place by content
	chatLaidOut          bool                                  // the chat follow holds the chat's rows as they are now: no message was handled since layoutChat
	chatKept             chatKeptRows                          // the rows of the last layout, valid while chatLaidOut holds
	chatKeptValid        bool                                  // the last message only scrolled the chat, so chatKept is still the rows it draws
	pinOff               bool                                  // tests only: draw the window with nothing pinned, to compare frames
	chatScrolled         bool                                  // the message being handled moved the chat and nothing else
	chatInputOnly        bool                                  // the key being handled went to the input and nothing else
	chatTurnRows         chatTurnCache                         // the rows of each ended turn, for the messages that changed other turns
	noChatReuse          bool                                  // tests only: lay the chat out again for every message
	chatRowsCalls        int                                   // tests only: how many times chatRows ran
	candidateIDByTurn    map[string]string
	inputs               map[string]string           // what the user typed for each turn submitted by this process
	openBlocksByTurn     map[string][]wire.OpenBlock // open blocks from turn replies
	overrideReasons      map[string]string           // the reason of each override event
	terminalCapabilities TerminalCapabilities        // terminal color, alt-screen, mouse support
	want                 regionWant                  // optional regions the layout reserves lines for; none in milestone D
	inputOverflow        bool                        // the input's text was taller than it shows, so it may be scrolled
	attached             attachments                 // the pending attachment set: the tokens in the input
	rawMode              bool                        // /raw on|off; true disables Markdown rendering
	mouseEnabled         bool                        // /mouse on|off; default false

	// The transcript tab: the loaded items of one turn, their rendering
	// at the current width, and the scroll position within it.
	tTurn       string
	tItems      []wire.TranscriptItem
	tLoading    bool // a load is in flight
	tReload     bool // a trigger arrived while it was
	tStale      bool // tLines no longer matches what is known
	tLines      []string
	tRows       []FollowRow // the item and characters each line of tLines shows
	tFollow     *Follow     // where the transcript stands: at the bottom, or holding a place by content
	quarantined map[string]bool
	blockDetail map[string]wire.OpenBlock // evidence and remedy of each block seen in a turn reply
	pSelected   int                       // index of the selected row of the participants tab, in id order
	pScrolled   bool                      // the participants tab shows its full content from pScroll, not fitted around the selection
	pScroll     int                       // first line shown while pScrolled
	cScroll     int                       // first line of the changes tab shown
	cKeyed      bool                      // a scrolling key of the changes tab moved its view in this message
	cView       *changesView              // the changes tab's view after the last message
	cChosen     string                    // the entry the user chose on the changes tab, by entryKey; "" while by default
	expanded    map[string]bool           // the changes tab's expanded entries, by change set, for the life of the process
	baseChecks  map[string]*baseCheck     // the live base check of each turn's change set
	baseSeq     map[string]int            // the newest base check begun for each turn
	baseDone    map[string]int            // the begin order of the check whose result each turn shows
	recSync     map[string]recordSync     // the record reads of each turn: only the one begun last counts
	readSeq     int                       // the sequence of the last record read begun
	readFloor   int                       // the sequence of the first record read begun on the present connection
	discardsOut map[string]int            // of those, the discards: the rest are applies
	commandsOut map[string]int            // apply and discard sent and not completed, by turn and change set
	refused     []refusedCommand          // refused commands waiting for their record to settle

	list          listState     // the command list's selection and dismissal
	files         fileListState // the file list's result, selection and dismissal
	showShortHelp bool          // ? showed the short help line

	reviewsDrawer       *ReviewsDrawer    // the reviews drawer state
	reviewCountFinal    map[string]bool   // true once the count was read from a terminal turn
	reviewCounts        map[string]*int   // review_count per turn, from conversation info; a key marks the count as read
	reviewsLoading      map[string]bool   // turns whose reviews are being fetched
	deliberationLoading map[string]bool   // turns whose proposals and critiques are being fetched
	deliberationSeen    map[string]string // what each turn's deliberation fetch last saw change: see deliberationMark
	drawerAnimating     bool              // a drawerFrameMsg is on its way

	// Conversation startup options
	conversationID string   // the open conversation; empty until the first submit creates one
	convTurns      int      // turns the open conversation holds
	openTurns      []string // turns the conversation held when it was opened, oldest first
	firstLoad      *firstLoad
	roundsIsSet    bool   // a round limit was set, by --rounds or /rounds
	rounds         int    // round limit for this process
	roundsSource   string // where the round limit came from: "--rounds" or "/rounds"

	// Notification state: process-scoped, not persisted
	notify                 bool              // /notify on|off; default false
	liveFromSeq            int64             // boundary seq between replay and live events
	lastProcessedSeq       int64             // highest seq processed, used to deduplicate bells
	missedTerminalEvents   map[string]string // turn ids -> outcome, for display on reconnect; keyed by turn id
	missedTerminalEventsTm map[string]string // turn ids -> timestamp for missed terminal events
	isFirstConnect         bool              // true until first successful connection
	pending                *client.Client    // a dialed connection whose status and subscribe are in flight; nil when none
	redial                 time.Duration     // the wait before the next dial after a dialed connection dropped; grows to maxBackoff
	lastHello              *wire.HelloReply  // the latest hello an engine answered while it is held to be answering; nil when nothing answers
	reloadSeq              int               // numbers the reload observation's deadlines; an older one is stale
	probeSeq               int               // numbers the chains that read hello again while the engine answers probing
	confirmedReloads       map[string]bool   // the reload ids some hello answered with state started
	observedReloads        map[string]bool   // the reload ids whose observation began; each begins once
	notices                []engineNotice    // the engine's lines shown in the chat, oldest first
	noticeSeq              int               // numbers the notices
	autoFlag               bool              // --auto was given and the roster has not yet been asked
	emitBell               func()            // injectable bell emitter; if nil, bells are not emitted
	reporter               *terminalReporter // the terminal's title; nil when none is written
}

// Option configures an App.
type Option func(*App)

// WithEventObserver calls f for every event frame the App applies, in order.
func WithEventObserver(f func(wire.Frame)) Option {
	return func(a *App) { a.onEvent = f }
}

// WithSubmitObserver calls f with every submit request the App sends, from
// the goroutine that sends it.
func WithSubmitObserver(f func(wire.SubmitRequest)) Option {
	return func(a *App) { a.onSubmitRequest = f }
}

// WithWorkDir starts the quick profile search in dir rather than the process's working directory.
func WithWorkDir(dir string) Option {
	return func(a *App) { a.workDir = dir }
}

// WithTerminalCapabilities sets the terminal rendering capabilities.
func WithTerminalCapabilities(caps TerminalCapabilities) Option {
	return func(a *App) { a.terminalCapabilities = caps }
}

// WithNotify enables terminal notifications for terminal events.
func WithNotify(notify bool) Option {
	return func(a *App) { a.notify = notify }
}

// WithMouse enables mouse input for tabs and drawer interaction.
func WithMouse(mouse bool) Option {
	return func(a *App) { a.mouseEnabled = mouse }
}

// WithBellEmitter sets a custom bell emitter function; used for testing.
func WithBellEmitter(emit func()) Option {
	return func(a *App) { a.emitBell = emit }
}

// WithConversation starts the app on the conversation id, which holds the
// turns with the given ids, oldest first. The caller has already resolved the
// id and checked its workspace. An empty id starts an empty conversation that
// the first submit creates. The chat shows only this conversation's turns.
func WithConversation(id string, turnIDs []string) Option {
	return func(a *App) { a.openConversation(id, turnIDs) }
}

// WithRounds sets the round limit for this process.
func WithRounds(n int) Option {
	return func(a *App) {
		a.setRounds(n, "--rounds")
	}
}

// NewApp returns an App that talks to the engine socket at socketPath.
func NewApp(ctx context.Context, socketPath string, opts ...Option) *App {
	ctx, cancel := context.WithCancel(ctx)
	a := &App{
		ctx:                    ctx,
		cancel:                 cancel,
		socket:                 socketPath,
		input:                  newInput(),
		chatFollow:             NewFollow(),
		tFollow:                NewFollow(),
		width:                  80,
		height:                 24,
		state:                  NewState(),
		now:                    time.Now,
		tick:                   tea.Tick,
		content:                NewContentCache(),
		candidateIDByTurn:      make(map[string]string),
		inputs:                 make(map[string]string),
		openBlocksByTurn:       make(map[string][]wire.OpenBlock),
		overrideReasons:        make(map[string]string),
		quarantined:            make(map[string]bool),
		blockDetail:            make(map[string]wire.OpenBlock),
		reviewsDrawer:          NewReviewsDrawer(),
		reviewCounts:           map[string]*int{},
		reviewsLoading:         make(map[string]bool),
		deliberationLoading:    make(map[string]bool),
		deliberationSeen:       make(map[string]string),
		missedTerminalEvents:   make(map[string]string),
		missedTerminalEventsTm: make(map[string]string),
		isFirstConnect:         true,
		emitBell:               func() { _, _ = fmt.Fprint(os.Stdout, "\x07") },
	}
	a.state.ConnState = ConnStateConnecting
	for _, o := range opts {
		o(a)
	}
	a.mouseEnabled = a.mouseEnabled && a.mouseAllowed()
	var errs []error
	if a.workDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			errs = append(errs, fmt.Errorf("quick: cannot find the working directory: %w", err))
		}
		a.workDir = wd
	}
	qs, err := NewQuickSelection(a.workDir)
	if err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		a.refusal = errors.Join(errs...).Error()
	}
	a.quickSelection = qs
	return a
}

// CurrentTurn is the open turn the UI knows of, or "".
func (a *App) CurrentTurn() string { return a.state.CurrentTurn }

// SetDraftsEnabled sets the drafts toggle.
func (a *App) SetDraftsEnabled(enabled bool) { a.drafts = &enabled }

// draftsOn reports whether the author's unreviewed output is shown for the
// turn: the user's toggle if set, else the turn's quick profile.
func (a *App) draftsOn(turnID string) bool {
	if a.drafts != nil {
		return *a.drafts
	}
	if ti, ok := a.state.Turns[turnID]; ok && ti.QuickProfile != nil {
		return a.state.QuickProfiles[*ti.QuickProfile].Drafts
	}
	return false
}

// plainMode reports whether the screen is drawn plain: colour off, TERM=dumb,
// or smaller than the minimum size. Plain mode has no spinner, pips, meter,
// Markdown, animation or mouse.
func (a *App) plainMode() bool {
	return !a.terminalCapabilities.Color || a.width < regionMinWidth || a.height < regionMinHeight
}

// answerIn gathers what the answer tab needs for the turn.
func (a *App) answerIn(turnID string) answerInput {
	plainMode := a.plainMode()
	return answerInput{
		content:        a.content,
		drafts:         a.draftsOn(turnID),
		candidateID:    a.candidateIDByTurn[turnID],
		openBlocks:     a.openBlocksByTurn[turnID],
		overrideReason: a.overrideReasons[turnID],
		plainMode:      plainMode,
		rawMode:        a.rawMode,
		now:            a.now(),
		width:          a.width,
		reviewCount:    a.reviewCounts[turnID],
		budgetNotice:   a.state.LastBudgetNotice,
	}
}

// chatIn gathers what the chat tab needs.
func (a *App) chatIn() chatInput {
	ci := chatInput{
		answer:               a.answerIn,
		inputs:               a.inputs,
		content:              a.content,
		width:                a.width,
		dumb:                 a.terminalCapabilities.Dumb,
		missedTerminalEvents: a.missedTerminalEvents,
		missedTerminalTimes:  a.missedTerminalEventsTm,
		opened:               a.openedTurns(),
		holding:              a.firstLoadInProgress(),
		openedSettled:        a.firstLoad != nil && a.firstLoad.state == firstLoadEnded,
		fork:                 a.forkRowIn(),
		notices:              a.chatNotices(),
	}
	if a.reviewsDrawer.IsOpen() {
		ci.selectedDrawerTurnID = a.reviewsDrawer.selectedTurnID()
	}
	return ci
}

// fetchAnswerContent starts the fetches the answer tab is waiting on.
func (a *App) fetchAnswerContent() tea.Cmd {
	return tea.Batch(fetchRefs(a.ctx, a.cl, a.content, chatRefs(a.state, a.chatIn()))...)
}

// transcriptIn gathers what the transcript tab needs.
func (a *App) transcriptIn() transcriptInput {
	return transcriptInput{items: a.tItems, content: a.content, quarantined: a.quarantined, blockDetail: a.blockDetail, reloading: a.tLoading || a.tReload, now: a.now()}
}

// fetchTranscriptContent starts the fetches the transcript tab is waiting on.
func (a *App) fetchTranscriptContent() tea.Cmd {
	return tea.Batch(fetchRefs(a.ctx, a.cl, a.content, transcriptRefs(a.state, a.tTurn, a.tItems))...)
}

// fetchReviewsForTurn starts fetching reviews for a turn, paginating through all results.
func (a *App) fetchReviewsForTurn(turnID string) tea.Cmd {
	if turnID == "" || a.reviewsLoading[turnID] || a.cl == nil {
		return nil
	}
	a.reviewsLoading[turnID] = true
	return func() tea.Msg {
		var allItems []wire.ReviewItem
		cursor := (*string)(nil)
		limit := 50

		for {
			items, nextCursor, err := a.cl.VerifiedReviewsPage(a.ctx, turnID, cursor, &limit)
			if err != nil {
				return reviewsMsg{turnID: turnID, items: nil, content: map[string]string{}, err: err}
			}
			allItems = append(allItems, items...)
			if nextCursor == nil {
				break
			}
			cursor = nextCursor
		}

		content := make(map[string]string)
		var failed []string
		for i, item := range allItems {
			// Fetch oversized record if present
			if item.Oversized && item.Record != nil {
				fullItem, err := a.cl.FetchOversizedRecord(a.ctx, &item)
				if err != nil {
					failed = append(failed, formatRefusal(err))
					continue
				}
				allItems[i] = fullItem
				item = fullItem
			}

			// Fetch commentary
			if item.Commentary != nil {
				data, err := a.cl.FetchReviewContent(a.ctx, item.Commentary)
				if err != nil {
					failed = append(failed, formatRefusal(err))
				} else {
					content[item.Commentary.Ref] = string(data)
				}
			}

			// Fetch blocks' evidence and remedy
			for _, block := range item.Blocks {
				if block.Evidence != nil {
					data, err := a.cl.FetchReviewContent(a.ctx, block.Evidence)
					if err != nil {
						failed = append(failed, formatRefusal(err))
					} else {
						content[block.Evidence.Ref] = string(data)
					}
				}
				if block.Remedy != nil {
					data, err := a.cl.FetchReviewContent(a.ctx, block.Remedy)
					if err != nil {
						failed = append(failed, formatRefusal(err))
					} else {
						content[block.Remedy.Ref] = string(data)
					}
				}
			}
		}

		var warn error
		if len(failed) > 0 {
			warn = errors.New(strings.Join(failed, "; "))
		}
		return reviewsMsg{turnID: turnID, items: allItems, content: content, err: nil, warn: warn}
	}
}

// fetchDeliberationForTurn starts fetching a deliberate turn's proposals,
// critiques and dispositions with their bodies.
func (a *App) fetchDeliberationForTurn(turnID string) tea.Cmd {
	if turnID == "" || a.deliberationLoading[turnID] || a.cl == nil {
		return nil
	}
	if _, ok := a.reviewsDrawer.deliberate[turnID]; !ok {
		return nil
	}
	a.deliberationLoading[turnID] = true
	a.deliberationSeen[turnID] = a.deliberationMark(turnID)
	return func() tea.Msg {
		var all []wire.DeliberationItem
		var cursor *string
		limit := 50
		for {
			reply, err := a.cl.Deliberation(a.ctx, turnID, cursor, &limit)
			if err != nil {
				return deliberationMsg{turnID: turnID, err: err}
			}
			all = append(all, reply.Items...)
			if reply.NextCursor == nil {
				break
			}
			cursor = reply.NextCursor
		}
		content := make(map[string]string)
		var failed []string
		for _, it := range all {
			data, err := a.cl.FetchReviewContent(a.ctx, &it.Content)
			if err != nil {
				failed = append(failed, formatRefusal(err))
				continue
			}
			content[it.Content.Ref] = string(data)
		}
		var warn error
		if len(failed) > 0 {
			warn = errors.New(strings.Join(failed, "; "))
		}
		return deliberationMsg{turnID: turnID, items: all, content: content, warn: warn}
	}
}

// syncDeliberation refetches the open drawer's deliberate turn when its items
// may have changed since it was last fetched.
func (a *App) syncDeliberation() tea.Cmd {
	if !a.reviewsDrawer.IsOpen() {
		return nil
	}
	a.updateDrawerTurns()
	turnID := a.reviewsDrawer.selectedTurnID()
	if !a.reviewsDrawer.deliberate[turnID] {
		return nil
	}
	if a.deliberationMark(turnID) == a.deliberationSeen[turnID] {
		return nil
	}
	return a.fetchDeliberationForTurn(turnID)
}

// deliberationMark names what a deliberate turn's items depend on: the
// proposals and critiques accepted, and the candidate and round a disposition
// is recorded for, which move without another proposal or critique.
func (a *App) deliberationMark(turnID string) string {
	n := 0
	for _, ai := range a.state.Attempts {
		if ai.TurnID == turnID && (ai.Phase == "proposal" || ai.Phase == "critique") && attemptDone(ai) {
			n++
		}
	}
	ti := a.state.Turns[turnID]
	hash := ""
	if ti.CandidateHash != nil {
		hash = *ti.CandidateHash
	}
	return fmt.Sprintf("%d/%s/%d", n, hash, ti.Round)
}

// updateDrawerTurns updates the drawer with the current chat turns and roster order.
func (a *App) updateDrawerTurns() {
	turns := chatTurns(a.state)
	a.reviewsDrawer.SetTurns(turns)

	deliberate := make(map[string]bool)
	for _, id := range turns {
		if ti := a.state.Turns[id]; ti.Preset != "" {
			if _, ok := deliberatePresetOf(a.state, ti); ok {
				deliberate[id] = !isTerminalState(ti.State)
			}
		}
	}
	a.reviewsDrawer.SetDeliberate(deliberate)

	var participants []string
	if a.state.Status != nil {
		for _, p := range a.state.Status.Participants {
			participants = append(participants, p.ID)
		}
	}
	a.reviewsDrawer.SetRoster(participants)
}

// syncTranscript points the transcript at the turn the UI is showing, and
// starts loading it when that changes.
func (a *App) syncTranscript() tea.Cmd {
	t := answerTurn(a.state)
	if t == a.tTurn {
		return nil
	}
	a.tTurn, a.tItems = t, nil
	a.tFollow.End()
	a.tStale = true
	a.tLines, a.tRows = nil, nil
	return a.reloadTranscript()
}

// reloadTranscript loads the transcript again, or notes that it must be once
// the load in flight ends.
func (a *App) reloadTranscript() tea.Cmd {
	if a.cl == nil || a.tTurn == "" {
		return nil
	}
	if a.tLoading {
		a.tReload = true
		return nil
	}
	a.tLoading = true
	return transcriptCmd(a.ctx, a.gen, a.cl, a.tTurn)
}

// onTranscript replaces the loaded items with a complete reload.
func (a *App) onTranscript(msg transcriptMsg) (tea.Model, tea.Cmd) {
	if msg.gen != a.gen {
		return a, nil
	}
	a.tLoading = false
	if msg.err != nil {
		a.refusal = "transcript: " + formatRefusal(msg.err)
		a.tReload = false
		return a, nil
	}
	if msg.turn == a.tTurn {
		a.tItems = msg.items
	}
	if a.tReload || msg.turn != a.tTurn {
		a.tReload = false
		return a, a.reloadTranscript()
	}
	return a, nil
}

// transcriptTrigger reloads the transcript when an event concerns the turn it shows.
func (a *App) transcriptTrigger(turnID string) tea.Cmd {
	cmd := a.syncTranscript()
	if turnID != "" && turnID == a.tTurn {
		return tea.Batch(cmd, a.reloadTranscript())
	}
	return cmd
}

// forgetEndedWaits is called on the clock. A waiting retry's line counts down
// on it, so it reports true, and the transcript is drawn again, while any
// attempt holds a wait, whether or not the wait has ended: a wait that ends
// between two ticks is drawn once more, without its line, on the first tick
// after it. That attempt's wait is then forgotten, so later ticks leave the
// transcript alone until something else changes it.
func (a *App) forgetEndedWaits() bool {
	now := a.now()
	redraw := false
	var attempts map[string]AttemptInfo
	for id, ai := range a.state.Attempts {
		if ai.RetryN <= 0 {
			continue
		}
		redraw = true
		if now.Before(ai.RetryUntil) && !attemptDone(ai) {
			continue
		}
		if attempts == nil {
			attempts = copyMap(a.state.Attempts)
		}
		ai.RetryN, ai.RetryUntil = 0, time.Time{}
		attempts[id] = ai
	}
	if attempts != nil {
		a.state.Attempts = attempts
	}
	return redraw
}

// refreshTranscript renders the tab again when something it shows changed, and
// keeps the view where it was, or at the bottom if it was there.
func (a *App) refreshTranscript() {
	if a.tab != tabTranscript || !a.tStale {
		return
	}
	a.tStale = false
	a.tLines, a.tRows = transcriptRows(a.state, a.tTurn, a.transcriptIn(), a.width)
}

// layoutTranscript places the view on the lines as they are now: the first line to show,
// whether it is at the bottom and how many lines are new.
func (a *App) layoutTranscript() (first int, bottom bool, count int) {
	return a.tFollow.Layout(a.tRows, a.bodyHeight())
}

// scrollTranscript handles a scroll key; the view follows new lines only when it is at the
// bottom.
func (a *App) scrollTranscript(key string) {
	page := max(a.bodyHeight()-1, 1)
	a.layoutTranscript()
	switch key {
	case "up":
		a.tFollow.Scroll(-1)
	case "down":
		a.tFollow.Scroll(1)
	case "pgup":
		a.tFollow.Scroll(-page)
	case "pgdown":
		a.tFollow.Scroll(page)
	case "home":
		a.tFollow.Home()
	case "end":
		a.tFollow.End()
	}
}

// scrollTranscriptRows moves the transcript by n rows; up is negative.
func (a *App) scrollTranscriptRows(n int) {
	a.layoutTranscript()
	a.tFollow.Scroll(n)
}

// Init starts the first connection, from the beginning of the journal.
func (a *App) Init() tea.Cmd {
	return tea.Batch(textarea.Blink, dialCmd(a.ctx, a.gen, a.socket, 0))
}

// Update handles one message, then starts any content fetch the answer tab
// now needs. A content reply itself starts none, so a failing fetch is retried
// on the next event or tick, not in a loop.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	a.noteInput(msg)
	_, cmd := a.update(msg)
	a.syncTitle()
	a.syncStatus()
	a.refreshApplyForm()
	a.forgetStaleList()
	a.forgetStaleFileList()
	a.clampTab()
	a.settleChangesView()
	cmds := []tea.Cmd{cmd, a.syncTranscript(), a.syncDeliberation(), a.syncFileList()}
	switch m := msg.(type) {
	case tea.KeyMsg:
		a.tStale = a.tStale || m.String() == "tab" || m.String() == "shift+tab"
	case tickMsg, drawerFrameMsg:
		a.tStale = a.tStale || a.forgetEndedWaits()
	default:
		a.tStale = true
	}
	a.refreshTranscript()
	if _, ok := msg.(contentMsg); !ok {
		cmds = append(cmds, a.fetchAnswerContent(), a.fetchTranscriptContent(), a.fetchEvidenceContent())
	}
	return a, tea.Batch(cmds...)
}

// update handles one message, then sets the input viewport the layout now
// gives it: View only reads the model.
func (a *App) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	w := a.input.Width()
	wasLaidOut := a.chatLaidOut
	defer func() {
		a.endRecallIfEdited()
		fitInput(&a.input, a.inputRows(), a.input.Width() != w)
		// Any message can change what the chat draws, except one that only
		// scrolls it: the wheel and the keys pgup, pgdown, home, end, up and
		// down, once they reached the chat's own move. They change the first
		// visible row, not the rows. A message not listed here, and the window
		// size message, always drops the rows.
		keep := a.chatScrolled && scrollsChatOnly(msg) && !a.noChatReuse && a.chatRowsFn == nil
		// A key that only edited the input leaves the chat's rows as they were, unless
		// some turn's rows read the clock.
		if _, isKey := msg.(tea.KeyMsg); isKey && a.chatInputOnly && wasLaidOut && a.chatKeptValidFor() {
			keep = true
		}
		a.chatScrolled, a.chatInputOnly = false, false
		a.chatKeptValid = keep
		if !keep {
			a.chatLaidOut = false
		}
	}()

	if k, isKey := msg.(tea.KeyMsg); isKey && a.exitArmed {
		// Armed comes first: before a form's own update sees the key.
		if s := k.String(); s == "ctrl+c" || s == "ctrl+d" {
			return a, a.quit()
		}
		a.exitArmed = false
	}

	if a.applyForm != nil && a.applyForm.huhForm != nil {
		return a.updateApplyHuh(msg)
	}
	if a.reasonForm != nil && a.reasonForm.useHuh && a.reasonForm.huhForm != nil {
		if keyMsg, isKey := msg.(tea.KeyMsg); isKey {
			switch keyMsg.String() {
			case "esc":
				a.cancelConfirm(a.confirm.cancelText())
				return a, nil
			case "ctrl+c", "ctrl+d":
				if a.reasonForm.reasonValue != "" {
					// Typed text: ctrl+c clears it; ctrl+d stays the field's delete key.
					if keyMsg.String() == "ctrl+c" {
						return a, a.reasonForm.reset()
					}
				} else {
					a.exitArmed = true
					return a, nil
				}
			}
			return a, a.reasonForm.Update(msg)
		}
		// Huh advances through internal messages; they reach the form
		// while every application message still takes its normal path.
		fcmd := a.reasonForm.Update(msg)
		if a.reasonForm.IsCompleted() {
			// The form's own submit command quits the program: drop it.
			return a, a.confirmEnter()
		}
		m, cmd := a.updateApp(msg)
		return m, tea.Batch(fcmd, cmd)
	}
	return a.updateApp(msg)
}

// updateApp handles an application message.
func (a *App) updateApp(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		if a.reviewsDrawer.IsOpen() && (a.width < regionMinWidth || a.height < regionMinHeight) {
			// A drawer too small to draw must not keep the keyboard.
			a.reviewsDrawer.ForceClose()
			a.want.Drawer = false
		}
		a.input.SetWidth(max(a.width, 1))
		if a.mouseEnabled && a.plainMode() {
			// Plain mode never has the mouse: release capture on shrinking.
			// Growing back does not restore it; the user re-enables with /mouse on.
			a.mouseEnabled = false
			return a, tea.DisableMouse
		}
		return a, nil
	case tea.KeyMsg:
		return a.updateKey(msg)
	case tea.MouseMsg:
		return a.updateMouse(msg)
	case dialedMsg:
		return a, a.onDialed(msg)
	case subscribeFailedMsg:
		return a, a.onSubscribeFailed(msg)
	case connectedMsg:
		return a.onConnected(msg)
	case eventMsg:
		return a.onFrame(msg)
	case reloadReplyMsg:
		return a, a.onReloadReply(msg)
	case reloadDeadlineMsg:
		a.onReloadDeadline(msg)
		return a, nil
	case reloadProbeTickMsg:
		return a, a.onReloadProbeTick(msg)
	case reloadProbeMsg:
		return a, a.onReloadProbe(msg)
	case submitMsg:
		return a, a.onSubmit(msg)
	case statusMsg:
		return a.onStatusRefresh(msg)
	case reviewCountsMsg:
		return a.onReviewCounts(msg)
	case turnMsg:
		return a.onTurn(msg)
	case evidenceMsg:
		return a.onEvidence(msg)
	case baseCheckMsg:
		return a.onBaseCheck(msg)
	case commandMsg:
		return a.onCommand(msg)
	case applyDoneMsg:
		return a.onApplyDone(msg)
	case whyMsg:
		return a.onWhy(msg)
	case nameReplyMsg:
		return a.onNameReply(msg)
	case hiddenReadMsg:
		return a.onHiddenRead(msg)
	case hideReplyMsg:
		return a.onHideReply(msg)
	case listChangeMsg:
		return a.onListChange(msg)
	case rowReadMsg:
		return a.onRowRead(msg)
	case conversationNameMsg:
		return a.onConversationName(msg)
	case sandboxReplyMsg:
		return a.onSandboxReply(msg)
	case sandboxCmdMsg:
		return a, a.onSandboxCmd(msg)
	case sandboxCreatedMsg:
		return a, a.onSandboxCreated(msg)
	case forkParentNameMsg:
		return a.onForkParentName(msg)
	case switchMsg:
		return a.onSwitch(msg)
	case workspacesMsg:
		return a.onWorkspaces(msg)
	case conversationsMsg:
		return a.onConversations(msg)
	case contentMsg:
		return a.onContent(msg)
	case transcriptMsg:
		return a.onTranscript(msg)
	case fileListMsg:
		a.onFileList(msg)
		return a, nil
	case reviewsMsg:
		return a.onReviews(msg)
	case deliberationMsg:
		return a.onDeliberation(msg)
	case tickMsg:
		// The message itself re-renders; keep the one tick chain going while a turn is open.
		a.tickRunning = false
		return a, a.ensureTick()
	case drawerFrameMsg:
		a.drawerAnimating = false
		a.reviewsDrawer.Step()
		a.syncDrawerWant()
		return a, a.animateDrawer()
	}
	return a, a.disarmOnInputChange(func() tea.Cmd { return a.updateInput(msg) })
}

// disarmOnInputChange runs edit, which hands a message that is not a key to
// the input, and disarms the exit in the same update if the input's text
// changed: clipboard text that arrived after Ctrl+V. Tests drive it with their
// own edit, as the text area's paste message cannot be built outside it.
func (a *App) disarmOnInputChange(edit func() tea.Cmd) tea.Cmd {
	before := a.input.Value()
	var pre inputState
	if a.search != nil {
		pre = a.saveInput()
	}
	cmd := a.recordStep(stepOne, func() tea.Cmd {
		cmd := edit()
		if a.search != nil && a.input.Value() != before {
			// The accepted entry is a step before the paste's own.
			a.acceptSearchOnPaste(pre)
		}
		return cmd
	})
	if a.input.Value() != before {
		a.exitArmed = false
	}
	return cmd
}

// chatKeptValidFor reports whether the kept rows can stand for the next layout of an
// unchanged chat: they exist, and no turn in them reads the clock.
func (a *App) chatKeptValidFor() bool {
	return !a.noChatReuse && a.chatRowsFn == nil && !a.chatTurnRows.live && a.chatKept.lines != nil
}

func (a *App) updateKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Only a kill sets killRun again, so any other key ends the run.
	a.killPrev, a.killRun = a.killRun, false
	a.beginKeyUndo()
	if a.applyForm != nil {
		// The form owns the keyboard: a, d, n and esc choose.
		return a, a.applyFormKey(msg.String())
	}
	if a.question != nil {
		// A question owns the keyboard: only y/n and esc answer it, ctrl+c
		// and ctrl+d clear or detach as anywhere else, and the scroll keys
		// move a panel taller than the tab.
		if a.scrollPanel(msg.String()) {
			return a, nil
		}
		switch msg.String() {
		case "y", "Y":
			return a, a.answer(true)
		case "n", "N", "esc":
			return a, a.answer(false)
		case "ctrl+c", "ctrl+d":
			cmd, _ := a.detachKey(msg.String())
			return a, cmd
		}
		return a, nil
	}
	if a.confirm != nil {
		// A confirmation owns the keyboard: the line is its answer.
		switch msg.String() {
		case "ctrl+c", "ctrl+d":
			if cmd, ok := a.detachKey(msg.String()); ok {
				return a, cmd
			}
		case "esc":
			a.cancelConfirm(a.confirm.cancelText())
			return a, nil
		case "enter":
			return a, a.confirmEnter()
		}
		return a, a.updateInput(msg)
	}

	// Drawer focus takes priority: it blocks input changes and navigation keys.
	if a.reviewsDrawer.IsOpen() && a.tab == tabChat {
		drawerHeight := a.layout().Drawer
		a.reviewsDrawer.SetDrawerHeight(drawerHeight)
		// Turns that arrived while the drawer is open become selectable.
		a.updateDrawerTurns()
		switch msg.String() {
		case "ctrl+c", "ctrl+d":
			// Only the empty-input detach passes through; the input is
			// not the drawer's to clear.
			if a.input.Value() == "" {
				a.exitArmed = true
			}
			return a, nil
		case "up":
			a.reviewsDrawer.SelectUp()
			if turnID := a.reviewsDrawer.selectedTurnID(); turnID != "" {
				return a, tea.Batch(a.fetchReviewsForTurn(turnID), a.fetchDeliberationForTurn(turnID))
			}
			return a, nil
		case "down":
			a.reviewsDrawer.SelectDown()
			if turnID := a.reviewsDrawer.selectedTurnID(); turnID != "" {
				return a, tea.Batch(a.fetchReviewsForTurn(turnID), a.fetchDeliberationForTurn(turnID))
			}
			return a, nil
		case "left":
			a.reviewsDrawer.SelectRoundLeft()
			return a, nil
		case "right":
			a.reviewsDrawer.SelectRoundRight()
			return a, nil
		case "pgup":
			a.reviewsDrawer.Scroll(-max(drawerHeight-2, 1), a.width, a.content)
			return a, nil
		case "pgdown":
			a.reviewsDrawer.Scroll(max(drawerHeight-2, 1), a.width, a.content)
			return a, nil
		case "home":
			a.reviewsDrawer.Home(a.width, a.content)
			return a, nil
		case "end":
			a.reviewsDrawer.End()
			return a, nil
		case "esc", "ctrl+o":
			return a, a.closeDrawer()
		default:
			// Input cannot change while drawer is focused; ignore other keys
			return a, nil
		}
	}

	if a.conv != nil {
		if m, cmd, ok := a.conversationKey(msg); ok {
			return m, cmd
		}
	}
	if a.search != nil {
		if a.searchKey(msg) {
			return a, nil
		}
	} else if msg.String() == "ctrl+r" {
		a.startSearch()
		return a, nil
	}
	if msg.Paste {
		// A paste is text, whatever it contains: line breaks stay as typed.
		return a, a.recordStep(stepOne, func() tea.Cmd {
			return a.updateInputFn(func() tea.Cmd {
				a.input.InsertString(normalizePaste(msg.Runes))
				return nil
			})
		})
	}
	if msg.String() == "?" && a.input.Value() == "" {
		a.showShortHelp = !a.showShortHelp
		return a, nil
	}
	if a.commandListOpen() {
		switch msg.String() {
		case "up":
			a.moveCommandSel(-1)
			return a, nil
		case "down":
			a.moveCommandSel(1)
			return a, nil
		case "tab":
			a.recordStep(stepOne, func() tea.Cmd { a.completeCommand(); return nil })
			return a, nil
		case "esc":
			a.closeCommandList()
			return a, nil
		}
	}
	if a.fileListOpen() {
		switch msg.String() {
		case "up":
			a.moveFileSel(-1)
			return a, nil
		case "down":
			a.moveFileSel(1)
			return a, nil
		case "tab":
			a.recordStep(stepOne, func() tea.Cmd { a.completeFile(); return nil })
			return a, nil
		case "esc":
			a.closeFileList()
			return a, nil
		}
	}
	if a.changesKeysActive() {
		if cmd, ok := a.changesKey(msg.String()); ok {
			return a, cmd
		}
	}
	switch msg.String() {
	case "ctrl+c", "ctrl+d":
		if cmd, ok := a.detachKey(msg.String()); ok {
			return a, cmd
		}
	case "esc":
		a.panel, a.refusal, a.panelRow = nil, "", 0
		return a, a.closeDrawer()
	case "ctrl+o":
		if a.tab == tabChat {
			if a.reviewsDrawer.IsOpen() {
				return a, a.closeDrawer()
			} else if a.width >= regionMinWidth && a.height >= regionMinHeight {
				turns := chatTurns(a.state)
				if len(turns) > 0 {
					return a, a.openDrawer(len(turns) - 1)
				}
			}
		}
		return a, nil
	case "tab":
		return a, a.setTab((a.tab + 1) % a.tabCount())
	case "shift+tab":
		return a, a.setTab((a.tab + a.tabCount() - 1) % a.tabCount())
	case "enter":
		return a, a.enter()
	}

	if len(a.panel) > 0 {
		// A panel stands in for the tab, so the scroll keys move it.
		if !a.scrollPanel(msg.String()) {
			return a, a.updateInput(msg)
		}
		return a, nil
	}

	if a.tab == tabTranscript {
		switch msg.String() {
		case "up", "down", "pgup", "pgdown", "home", "end":
			a.scrollTranscript(msg.String())
			return a, nil
		}
	}
	if a.tab == tabChat {
		page := max(a.answerHeight()-1, 1)
		switch msg.String() {
		case "up":
			a.scrollAnswer(-1)
			return a, nil
		case "down":
			a.scrollAnswer(1)
			return a, nil
		case "pgup":
			a.scrollAnswer(-page)
			return a, nil
		case "pgdown":
			a.scrollAnswer(page)
			return a, nil
		case "home", "end":
			// With text in the input these keys still move its cursor.
			if a.input.Value() != "" {
				break
			}
			if msg.String() == "home" {
				a.moveChat((*Follow).Home)
			} else {
				a.moveChat((*Follow).End)
			}
			return a, nil
		}
	}

	if a.tab == tabParticipants {
		switch msg.String() {
		case "up":
			a.pSelected = max(a.selectedParticipant()-1, 0)
			a.pScrolled = false
			return a, nil
		case "down":
			a.pSelected = a.selectedParticipant() + 1
			a.pScrolled = false
			return a, nil
		case "pgup", "pgdown":
			// Page through the full content, which the fitted view cuts: the
			// pools and orphaned holds below the detail.
			page := max(a.bodyHeight()-1, 1)
			if msg.String() == "pgup" {
				page = -page
			}
			if !a.pScrolled {
				a.pScrolled, a.pScroll = true, 0
			}
			last := a.participantsMaxScroll()
			a.pScroll = min(max(min(a.pScroll, last)+page, 0), last)
			if a.pScroll == 0 && page < 0 {
				a.pScrolled = false
			}
			return a, nil
		}
	}

	return a, a.updateInput(msg)
}

// exitNotice is the line above the input while the exit is armed.
const exitNotice = "Press Ctrl+C or Ctrl+D again to detach. The daemon keeps working."

// detachKey handles Ctrl+C and Ctrl+D. Ctrl+C clears a non-empty input;
// either arms the exit on an empty one; a second press, taken at the top of
// update, detaches exactly as /quit. Neither cancels a turn: detaching leaves
// the engine alone. ok is false when the key is the input's,
// as Ctrl+D (delete forward) is on a non-empty line.
func (a *App) detachKey(k string) (cmd tea.Cmd, ok bool) {
	if a.input.Value() != "" {
		if k == "ctrl+d" {
			return nil, false
		}
		a.recordStep(stepOne, func() tea.Cmd { a.clearInput(); return nil })
		a.endWalk()
		return nil, true
	}
	a.exitArmed = true
	return nil, true
}

// updateInput passes a message to the input. When its text shrinks back to
// fit, it is laid out again from its first line, so no line above the cursor
// stays scrolled out of sight.
func (a *App) updateInput(msg tea.Msg) tea.Cmd {
	// What the input does with a message is its own: it draws no row of the chat.
	a.chatInputOnly = !a.reviewsDrawer.IsOpen()
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return a.passToInput(msg)
	}
	if k.Paste {
		// A paste into a prompt's answer line: a step of its own.
		return a.recordStep(stepOne, func() tea.Cmd { return a.passToInput(msg) })
	}
	switch k.String() {
	case "ctrl+_":
		a.undoKey()
		return nil
	case "ctrl+p", "ctrl+n":
		// A confirmation or reason prompt's answer line only moves by row.
		if a.confirm == nil && a.historyKey(k.String()) {
			return nil
		}
	case "ctrl+y":
		return a.recordStep(stepOne, a.yank)
	}
	if forward, kill := killKeys[k.String()]; kill {
		return a.recordStep(stepOne, func() tea.Cmd { return a.kill(msg, forward) })
	}
	return a.recordStep(stepKindOf(k), func() tea.Cmd { return a.passToInput(msg) })
}

// passToInput hands a message to the text area and keeps the tokens whole.
func (a *App) passToInput(msg tea.Msg) tea.Cmd {
	return a.updateInputFn(func() (cmd tea.Cmd) {
		a.input, cmd = a.input.Update(msg)
		return cmd
	})
}

// killKeys are the textarea's kill commands, each true when it removes text
// after the cursor.
var killKeys = map[string]bool{
	"ctrl+k": true, "alt+d": true, "alt+delete": true,
	"ctrl+u": false, "ctrl+w": false, "alt+backspace": false,
}

// kill passes a kill key to the input and keeps what it removed in the kill
// buffer: after a kill, a forward one appends and a backward one prepends;
// otherwise the buffer is replaced. A kill that removes nothing leaves it be.
func (a *App) kill(msg tea.Msg, forward bool) tea.Cmd {
	before := []rune(a.input.Value())
	cmd := a.updateInputFn(func() (cmd tea.Cmd) {
		a.input, cmd = a.input.Update(msg)
		return cmd
	})
	// Taken once the tokens are reconciled, so a token the kill touched is
	// in the buffer whole.
	removed := removedText(before, []rune(a.input.Value()), inputOffset(a.input))
	a.killRun = true
	switch {
	case removed == "":
	case !a.killPrev:
		a.killBuf = removed
	case forward:
		a.killBuf += removed
	default:
		a.killBuf = removed + a.killBuf
	}
	return cmd
}

// removedText is what a deletion took out of before to leave after. Every kill
// removes one run that starts at the cursor, which is at off once it is done,
// so the run is found by position, not by comparing the texts. A run that
// does not fit before and after yields nothing.
func removedText(before, after []rune, off int) string {
	n := len(before) - len(after)
	if n <= 0 || off < 0 || off+n > len(before) ||
		string(before[:off])+string(before[off+n:]) != string(after) {
		return ""
	}
	return string(before[off : off+n])
}

// yank inserts the kill buffer at the cursor, as plain text like a paste.
func (a *App) yank() tea.Cmd {
	if a.killBuf == "" {
		return nil
	}
	return a.updateInputFn(func() tea.Cmd {
		a.input.InsertString(a.killBuf)
		return nil
	})
}

// updateInputFn runs an edit of the input, then keeps the attachment tokens
// atomic: a token the edit touched is deleted whole, the others move with
// their text, and the cursor never rests inside one.
func (a *App) updateInputFn(edit func() tea.Cmd) tea.Cmd {
	old, oldOff := []rune(a.input.Value()), inputOffset(a.input)
	cmd := edit()
	if len(a.attached.tokens) > 0 {
		cur, curOff := []rune(a.input.Value()), inputOffset(a.input)
		out, off := a.attached.reconcileTokens(old, oldOff, cur, curOff)
		off = a.attached.keepCursorOut(oldOff, off)
		if string(out) != string(cur) || off != curOff {
			setInputOffset(&a.input, out, off)
		}
	}
	n := inputLines(a.input)
	if a.inputOverflow && n <= maxInputRows {
		row, li := a.input.Line(), a.input.LineInfo()
		a.input.SetValue(a.input.Value())
		for a.input.Line() > row {
			a.input.CursorUp()
		}
		a.input.SetCursor(li.StartColumn + li.ColumnOffset)
	}
	if n > maxInputRows {
		// The input scrolls to its cursor against the lines it last drew, so
		// it draws the new ones before scrolling again: a paste of many lines
		// shows its last line at once.
		_ = a.input.View()
		a.input, _ = a.input.Update(nil)
	}
	a.inputOverflow = n > maxInputRows
	if a.input.Value() != "" {
		a.showShortHelp = false // ? is short help only on an empty input
	}
	return cmd
}

// scrollPanel moves a shown panel for a scroll key, and reports whether it did.
func (a *App) scrollPanel(k string) bool {
	if len(a.panel) == 0 {
		return false
	}
	page := max(a.bodyHeight()-1, 1)
	switch k {
	case "up":
		a.panelRow--
	case "down":
		a.panelRow++
	case "pgup":
		a.panelRow -= page
	case "pgdown":
		a.panelRow += page
	default:
		return false
	}
	a.panelRow = min(max(a.panelRow, 0), a.maxPanelRow())
	return true
}

// setPrompt changes the input's prompt.
func (a *App) setPrompt(p string) { setInputPrompt(&a.input, p, a.width) }

// clearInput empties the input.
func (a *App) clearInput() {
	a.input.Reset()
	a.attached.clear()
	a.inputOverflow = false
	a.recalled = nil
	a.search = nil
}

// enter runs a command or submits the line. A command clears the line; a
// submit clears it only once the engine accepts it.
func (a *App) enter() tea.Cmd {
	if a.confirm != nil {
		return a.confirmEnter()
	}
	line := a.input.Value()
	if strings.TrimSpace(line) == "" {
		return nil
	}
	// A submission attempt, refused or not: the text is kept before it is
	// looked at in any other way, and the steps of undo and any walk end.
	a.history.add(line)
	a.discardUndo()
	a.refusal, a.panel, a.panelRow = "", nil, 0
	if isCommand(line) {
		a.clearInput()
		return dispatch(a, line)
	}
	if a.holdsPrompt() {
		a.say("a /hide of this conversation has no decision yet; the draft is kept and nothing is submitted")
		return nil
	}
	if a.cl == nil {
		a.refusal = "engine: not connected"
		return nil
	}
	var profiles []wire.QuickProfile
	if a.state.Status != nil {
		profiles = a.state.Status.QuickProfiles
	}
	// The request is sent from another goroutine, so it points at copies,
	// never at fields that later messages change.
	var conversationID *string
	if id := a.conversationID; id != "" {
		conversationID = &id
	}
	var maxRounds *int
	if n := a.rounds; a.roundsIsSet {
		maxRounds = &n
	}
	var contextFrom *string
	if from := a.state.ContextFrom; from != "" {
		contextFrom = &from
	}
	quick := a.quickSelection.selected(profiles)
	attachments := a.attached.paths()
	return a.send(submission{
		input:            line,
		preset:           a.state.NextPreset,
		quickProfile:     quick,
		allowProvisional: a.allowProvisional,
		workspace:        a.workDir,
		conversationID:   conversationID,
		maxRounds:        maxRounds,
		contextFromTurn:  contextFrom,
		attachments:      attachments,
		selected:         a.selectsMode(quick, attachments),
	})
}

// send submits under a new submission id.
func (a *App) send(sub submission) tea.Cmd {
	sub.id = uuid.NewString()
	if !sub.openingSet {
		sub.opening, sub.openingSet = a.opening, true
	}
	conv := ""
	if sub.conversationID != nil {
		conv = *sub.conversationID
	}
	a.submitStarted(sub.id, conv)
	if a.state.Scope != nil {
		a.state.Scope.Submissions[sub.id] = true
	}
	// The submission id ties a /mode preset to the turn it started, whatever order the reply and the event arrive in.
	if sub.preset != "" {
		a.state.ModeSubmissionID = sub.id
	}
	return submitCmd(a.ctx, a.cl, sub, a.onSubmitRequest)
}

// ensureTick starts the one-second tick chain if a turn is open and none runs.
func (a *App) ensureTick() tea.Cmd {
	if a.state.CurrentTurn == "" || a.tickRunning {
		return nil
	}
	a.tickRunning = true
	return tickCmd()
}

// ensureTurnInfo makes sure the open turn has a TurnInfo for the strip to show.
func (a *App) ensureTurnInfo() {
	id := a.state.CurrentTurn
	if id == "" {
		return
	}
	if _, ok := a.state.Turns[id]; ok {
		return
	}
	turns := copyMap(a.state.Turns)
	state := a.state.TurnState[id]
	if state == "" {
		state = "submitted"
	}
	if state == wire.StateSelecting {
		// A turn that is being selected has no preset yet.
		turns[id] = TurnInfo{ID: id, State: state, SubmittedAt: a.now(), ReviewerStates: map[string]string{}}
	} else {
		turns[id] = TurnInfo{ID: id, State: state, Preset: a.state.Run.DefaultPreset, ReviewerStates: map[string]string{}}
	}
	a.state.Turns = turns
	a.settleTurnSandbox()
}

func (a *App) onSubmit(msg submitMsg) tea.Cmd {
	var we *wire.Error
	if errors.As(msg.err, &we) && we.Code == wire.ErrorCodeProvisional && !msg.sub.allowProvisional {
		return a.onProvisional(msg.sub)
	}
	a.submitAnswered(msg)
	// What the reply says of the admitted turn's sandbox goes on the turn's
	// record once each path below has made or found it.
	defer a.noteSubmitReply(msg)
	if msg.err != nil {
		if errors.As(msg.err, &we) && we.Code == wire.ErrorCodeBusy {
			// The open turn may be another conversation's, after /new or /switch.
			a.say(formatRefusal(msg.err) + a.openTurnOwner(we))
			return nil
		}
		a.refusal = formatRefusal(msg.err)
		return nil
	}
	if msg.sub.retryOf == "" {
		// A retry turn's input is the source's, read from the turn's record.
		a.inputs[msg.turnID] = msg.sub.input
	}
	a.state.TurnConversation = withTurnConversation(a.state.TurnConversation, msg.turnID, msg.conversationID)
	if msg.state == wire.StateSelecting && a.state.TurnState[msg.turnID] == "" {
		// The turn appears at once; its preset and estimate arrive with the selection.
		a.state = setTurnState(a.state, msg.turnID, wire.StateSelecting)
	}
	// A reply that belongs to an earlier opening does not move the screen:
	// the conversation was left since, and what is typed now is not its input.
	if msg.sub.openingSet && msg.sub.opening != a.opening {
		if !isTerminalState(a.state.TurnState[msg.turnID]) && a.state.CurrentTurn == "" {
			a.state.CurrentTurn = msg.turnID
			a.ensureTurnInfo()
			return a.ensureTick()
		}
		return nil
	}
	// The reply names the conversation the turn joined; later submits continue it.
	var opened tea.Cmd
	if msg.conversationID != "" {
		if msg.conversationID != a.conversationID {
			// The submit created the conversation it joined: an opening of section 7.
			a.conversationID = msg.conversationID
			opened = a.dropSandboxAndRead()
		}
		if a.state.Scope != nil {
			a.state.Scope.ConversationID = msg.conversationID
		}
	}
	if a.state.Scope != nil {
		a.state.Scope.add(msg.turnID)
	}
	a.convTurns++
	if msg.sub.retryOf == "" {
		// A retry submits neither the text in the input nor its attachments.
		a.clearInput()
		a.discardUndo()
	}
	a.state.NextPreset = "" // /mode applies to one submit
	if isTerminalState(a.state.TurnState[msg.turnID]) {
		return opened
	}
	a.state.CurrentTurn = msg.turnID
	a.ensureTurnInfo()
	return tea.Batch(opened, a.ensureTick())
}

func (a *App) onConnected(msg connectedMsg) (tea.Model, tea.Cmd) {
	if msg.gen != a.gen {
		_ = msg.cl.Close()
		return a, nil
	}
	a.cl, a.pending, a.redial = msg.cl, nil, 0
	a.state.Hello = msg.cl.Hello()
	a.observeReloadHello(a.state.Hello, true)
	a.state = MergeStatus(a.state, &msg.status)
	a.updateQuickProfileState()
	if a.autoFlag {
		a.autoFlag = false
		if selectorOf(a.state) == nil {
			a.state.Auto = autoUnset
			a.say("--auto: " + noSelectorRefusal + "; selection stays off")
		}
	}
	a.state.ConnState = ConnStateConnected
	a.statusRefreshPending, a.statusDirty = false, false
	a.liveFromSeq = msg.liveFromSeq
	// The first connection's replay is history this process never saw live:
	// count it as processed so no notice or bell claims it. live_from_seq is
	// the first live seq, so the boundary event itself is not covered.
	if a.isFirstConnect {
		a.lastProcessedSeq = max(a.lastProcessedSeq, a.liveFromSeq-1)
		// A reconnection before any frame arrives resumes here, not at 0.
		a.state.LastSeq = max(a.state.LastSeq, msg.sinceSeq)
		a.isFirstConnect = false
	}
	cmds := []tea.Cmd{readCmd(a.ctx, a.gen, a.cl), readNameCmd(a.ctx, a.cl, a.conversationID), a.readForkParentNameCmd(), a.reloadProbeChain()}
	cmds = append(cmds, a.afterReconnectNames()...)
	cmds = append(cmds, a.afterReconnectHidden()...)
	cmds = append(cmds, a.sandboxAtConnect())
	open := ""
	for _, id := range msg.status.TurnsOpen {
		if a.state.inScope(id) {
			open = id
			break
		}
	}
	// What was outstanding on the old connection never completes, and its reads
	// are fenced off: every record of the scope is read again. A refusal whose
	// record had not settled is left as the refusal it was shown as.
	a.commandsOut, a.discardsOut, a.refused = nil, nil, nil
	// The chat shows every turn of the conversation, so each turn's record is read.
	firstRead := a.readSeq + 1
	a.readFloor = firstRead
	cmds = append(cmds, a.beginScopeReads()...)
	if open != "" {
		a.state.CurrentTurn = open
		a.ensureTurnInfo()
		// The limit and deadline of a turn that is already open come from its
		// record, read on this connection unless the scope's reads just began it.
		if a.recSync[open].began < firstRead {
			cmds = append(cmds, a.beginRead(open))
		}
	}
	// An open turn of another conversation is drawn by the status line from its
	// record, not from an event this connection may not replay.
	for _, id := range msg.status.TurnsOpen {
		if !a.state.inScope(id) && a.recSync[id].began < firstRead {
			cmds = append(cmds, a.beginRead(id))
		}
	}
	cmds = append(cmds, a.ensureTick(), a.syncTranscript(), a.reloadTranscript())
	return a, tea.Batch(cmds...)
}

// conversationHeader names the open conversation by id prefix and turn count.
func (a *App) conversationHeader() string {
	if a.conversationID == "" {
		return "conversation: new (created at the first submit) · workspace " + safeLine(a.workDir)
	}
	return fmt.Sprintf("conversation %s, %d turns · workspace %s", shortID(a.conversationID), a.convTurns, safeLine(a.workDir))
}

// withScrollInfo returns text with info flush against the right edge of a
// line w cells wide, or text alone when both do not fit: scroll info never
// costs the text a character.
func withScrollInfo(text string, w int, info string) string {
	gap := w - ansi.StringWidth(text) - ansi.StringWidth(info)
	if gap < 1 && text != "" {
		return text
	}
	return text + strings.Repeat(" ", max(gap, 0)) + info
}

// turnsAbove is how many turns lie wholly above line first, given the line
// each turn starts at, the line after each turn's last (turnEnd) and the total
// number of lines. The rows of an engine notice between two turns, or after the
// last, are no turn's: a turn whose rows all stand above the view is earlier
// even when the view is in a notice that follows it.
func turnsAbove(starts, ends []int, total, first int) int {
	n := 0
	for i := range starts {
		if turnEnd(starts, ends, i, total) <= first {
			n++
		}
	}
	return n
}

// turnEnd is the line after the last of turn i. It is the turn's recorded end
// when there is one; a layout without ends, as a test's stand-in rows, extends
// each turn to the start of the next and the last to the end of the chat.
func turnEnd(starts, ends []int, i, total int) int {
	if i < len(ends) {
		return ends[i]
	}
	if i+1 < len(starts) {
		return starts[i+1]
	}
	return total
}

// shortID is the first eight characters of an id.
func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// updateQuickProfileState sets the quick profile banners from the project
// selection and the roster's profiles, and opens the approval prompt when the
// operator has not yet answered for this state.
func (a *App) updateQuickProfileState() {
	a.state.UnapprovedProfile, a.state.QuickInvalid = nil, ""
	qs := a.quickSelection
	if qs.Override != nil {
		return // typed by the operator: no approval, no banner
	}
	if qs.Invalid != "" {
		a.state.QuickInvalid = qs.Invalid
		return
	}
	if qs.ProjectProfile == "" || a.state.Status == nil {
		return
	}
	var def *wire.QuickProfile
	for i := range a.state.Status.QuickProfiles {
		if a.state.Status.QuickProfiles[i].Name == qs.ProjectProfile {
			def = &a.state.Status.QuickProfiles[i]
		}
	}
	if def == nil {
		a.cancelApproval() // an absent profile cannot be approved
		msg := qs.ProjectProfile + " (engine has no such profile)"
		a.state.UnapprovedProfile = &msg
		return
	}
	if qs.approvedFor(def.DefinitionSHA256) {
		a.cancelApproval()
		return
	}
	a.state.UnapprovedProfile = &qs.ProjectProfile
	if qs.declined[qs.stateKey(def.DefinitionSHA256)] {
		return
	}
	a.requestApproval(*def)
}

// requestApproval shows the file, the profile and its effect and asks yes or
// no. An approval already pending for another state is replaced.
func (a *App) requestApproval(def wire.QuickProfile) {
	qs := a.quickSelection
	if ap := a.pendingApproval(); ap != nil {
		if ap.definitionSHA256 == def.DefinitionSHA256 && ap.fileSHA256 == qs.ProjectFileSHA {
			return
		}
		a.cancelApproval()
	}
	ap := &approvalPrompt{
		filePath:         qs.ProjectFilePath,
		profileName:      qs.ProjectProfile,
		fileSHA256:       qs.ProjectFileSHA,
		definitionSHA256: def.DefinitionSHA256,
	}
	budgets := "none"
	if def.Budgets != nil {
		if b, err := json.Marshal(def.Budgets); err == nil {
			budgets = string(b)
		}
	}
	a.ask(&question{approval: ap, yes: approvalYes(ap), no: approvalNo(ap), lines: []string{
		"Project file: " + safeLine(qs.ProjectFilePath),
		"selects quick profile \"" + safeLine(qs.ProjectProfile) + "\":",
		"",
		"  preset:  " + presetWithReviewer(a.state, def.Preset),
		fmt.Sprintf("  drafts:  %v", def.Drafts),
		"  budgets: " + budgets,
		"",
		"Approve this selection? (y/n)",
	}})
}

// onFrame applies a frame. Any stream error, including the engine's stopping
// notice, and the engine_stopping event itself, count as losing the connection.
func (a *App) onFrame(msg eventMsg) (tea.Model, tea.Cmd) {
	if msg.gen != a.gen {
		return a, nil
	}
	if msg.err != nil {
		return a, a.reconnect()
	}
	a.state = apply(a.state, msg.frame)
	a.settleTurnSandbox()
	if msg.frame.Kind == wire.EventKindTurnState {
		// The override's reason travels on the turn_state event; the turn record
		// that follows keeps only the literal "override".
		var body wire.EvTurnState
		if json.Unmarshal(msg.frame.Body, &body) == nil && body.State == "overridden" && body.Reason != nil {
			a.overrideReasons[body.TurnID] = *body.Reason
		}
	}

	// Handle notifications for terminal events
	bell, notice, turnID, outcome, at := a.shouldNotify(msg.frame)
	if notice {
		a.recordMissedTerminalEvent(turnID, outcome, at)
	}

	if a.onEvent != nil {
		a.onEvent(msg.frame)
	}
	if msg.frame.Kind == wire.EventKindEngineStopping {
		// A stop that is the first half of a reload is observed as one, by
		// this TUI and every other connected one; a replayed stop is history.
		var begin tea.Cmd
		if id, oldRun := reloadOfStopping(a.state, msg.frame); id != "" && msg.frame.Seq >= a.liveFromSeq {
			begin = a.beginReload(id, oldRun)
		}
		return a, tea.Batch(begin, a.reconnect())
	}

	// The next read is always armed here, and only here, so there is exactly
	// one outstanding read; status and turn replies never re-arm it.
	cmds := []tea.Cmd{readCmd(a.ctx, a.gen, a.cl)}
	if bell {
		bellCmd := a.bellCmd()
		if bellCmd != nil {
			cmds = append(cmds, bellCmd)
		}
	}
	if changeSetEvent(msg.frame.Kind) {
		// An apply or a discard changed the change set: the record says how,
		// and the open changes tab shows it again.
		for _, id := range a.eventTurns(msg.frame.Body) {
			cmds = append(cmds, a.beginRead(id))
		}
	}
	switch msg.frame.Kind {
	case wire.EventKindEngineStarted, wire.EventKindParticipantState, wire.EventKindCapacity,
		wire.EventKindMemberHealth, wire.EventKindCooldown, wire.EventKindCooldownCleared:
		// A health row or a cooldown changed: the participants reply carries
		// what the tab shows of them (v10 delta, section 9).
		cmds = append(cmds, a.requestStatus())
	case wire.EventKindTurnSubmitted:
		var body wire.EvTurnSubmitted
		if json.Unmarshal(msg.frame.Body, &body) == nil {
			a.submitSeen(body.SubmissionID)
			a.noteSeenAgain(body.ConversationID)
			// The record carries the configured turn deadline and token limit.
			cmds = append(cmds, a.beginRead(body.TurnID))
		}
	case wire.EventKindConversationSandboxChanged:
		cmds = append(cmds, a.onSandboxChanged(msg.frame))
	case wire.EventKindTurnState:
		var body wire.EvTurnState
		if json.Unmarshal(msg.frame.Body, &body) == nil && isTerminalState(body.State) {
			cmds = append(cmds, a.beginRead(body.TurnID))
		}
	case wire.EventKindMessageAppended:
		var body wire.EvMessageAppended
		if json.Unmarshal(msg.frame.Body, &body) == nil {
			cmds = append(cmds, a.transcriptTrigger(body.TurnID))
		}
	case wire.EventKindAttemptBegun, wire.EventKindAttemptCompleted, wire.EventKindAttemptUnknown:
		var body struct {
			AttemptID string `json:"attempt_id"`
		}
		if json.Unmarshal(msg.frame.Body, &body) == nil {
			// An attempt begun after the turn ended (terminal delivery) has no turn of its own.
			turnID := a.state.Attempts[body.AttemptID].TurnID
			if turnID == "" {
				turnID = answerTurn(a.state)
			}
			cmds = append(cmds, a.transcriptTrigger(turnID))
			if msg.frame.Kind == wire.EventKindAttemptCompleted && a.state.Attempts[body.AttemptID].TurnID != "" && isTerminalState(a.state.TurnState[turnID]) {
				// An attempt of the turn that completes after the turn ended is a late result,
				// and only the turn record says it was quarantined.
				cmds = append(cmds, a.beginRead(turnID))
			}
		}
	}
	if msg.frame.Kind == wire.EventKindCapacity {
		cmds = append(cmds, a.onLateResult(msg.frame))
	}
	cmds = append(cmds, a.ensureTick())
	return a, tea.Batch(cmds...)
}

// onLateResult handles the release of a hold by a late result. The result was
// quarantined and no attempt event says so, so the transcript and the turn
// record, which carries the mark, are read again.
func (a *App) onLateResult(f wire.Frame) tea.Cmd {
	var body wire.EvCapacity
	if json.Unmarshal(f.Body, &body) != nil || body.State != "released" || body.How == nil || *body.How != "late_result" {
		return nil
	}
	turnID := a.state.Attempts[body.HeldByAttempt].TurnID
	if turnID == "" {
		turnID = answerTurn(a.state)
	}
	if turnID == "" {
		return nil
	}
	return tea.Batch(a.transcriptTrigger(turnID), a.beginRead(turnID))
}

// requestStatus asks for a fresh status, coalescing a burst: while one request
// is in flight a trigger only marks it dirty, and the reply sends one more.
func (a *App) requestStatus() tea.Cmd {
	if a.statusRefreshPending {
		a.statusDirty = true
		return nil
	}
	a.statusRefreshPending = true
	return statusCmd(a.ctx, a.gen, a.cl)
}

// onStatusRefresh applies a status reply. It never re-arms the event read.
func (a *App) onStatusRefresh(msg statusMsg) (tea.Model, tea.Cmd) {
	if msg.gen != a.gen {
		return a, nil
	}
	a.statusRefreshPending = false
	if msg.err != nil {
		a.refusal = "status: " + formatRefusal(msg.err)
		a.statusDirty = false
		return a, nil
	}
	a.state = MergeStatus(a.state, &msg.status)
	a.updateQuickProfileState()
	a.ensureTurnInfo()
	if a.statusDirty {
		a.statusDirty = false
		return a, a.requestStatus()
	}
	return a, nil
}

// onTurn merges a turn reply. It never re-arms the event read.
func (a *App) onTurn(msg turnMsg) (tea.Model, tea.Cmd) {
	if msg.gen != a.gen {
		return a, nil
	}
	if !a.readLands(msg.id, msg.seq, msg.err != nil) {
		return a, nil
	}
	loading := a.firstLoadInProgress()
	a.settleFirstLoad(msg.id, msg.seq, msg.err != nil)
	if loading && !a.firstLoadInProgress() {
		// The opened turns are drawn at once, with the chat at its bottom.
		a.chatFollow.End()
	}
	if msg.err != nil {
		a.refusal = "turn: " + formatRefusal(msg.err)
		return a, nil
	}
	prevHash := a.state.Turns[msg.id].CandidateHash
	prevAttempts := a.state.Attempts
	a.state = MergeTurn(a.state, msg.id, msg.turn, a.now())
	a.settleTurnSandbox()
	// A reply read while an attempt was running can arrive after the event that
	// completed it; a completed attempt is never shown as running again.
	for id, before := range prevAttempts {
		if now := a.state.Attempts[id]; attemptDone(before) && !attemptDone(now) {
			attempts := copyMap(a.state.Attempts)
			attempts[id] = before
			a.state.Attempts = attempts
		}
	}
	// A reply read before the candidate was frozen can arrive after a newer one;
	// a candidate once seen is never forgotten.
	if ti, ok := a.state.Turns[msg.id]; ok && ti.CandidateHash == nil && prevHash != nil {
		turns := copyMap(a.state.Turns)
		ti.CandidateHash = prevHash
		turns[msg.id] = ti
		a.state.Turns = turns
	}
	refresh := a.refreshReviewCounts(msg.id)
	for _, at := range msg.turn.Attempts {
		if at.Quarantined {
			a.quarantined[at.ID] = true
		}
	}
	for _, b := range msg.turn.OpenBlocks {
		a.blockDetail[b.ID] = b
	}
	if msg.turn.CandidateID != nil {
		a.candidateIDByTurn[msg.id] = *msg.turn.CandidateID
	}
	// A stale reply (read before the blocks were raised) carries an empty list
	// and can arrive after the terminal one, even claiming a terminal state; known
	// blocks are never wiped by it.
	if len(msg.turn.OpenBlocks) > 0 || len(a.openBlocksByTurn[msg.id]) == 0 {
		a.openBlocksByTurn[msg.id] = msg.turn.OpenBlocks
	}
	a.settleRefused(msg.id)
	cmds := []tea.Cmd{a.syncTranscript(), refresh}
	if msg.id == a.changesTurn() {
		// Progress and the change set are rebuilt from what the journal stored;
		// nothing is run again.
		if a.cl != nil {
			cmds = append(cmds, evidenceCmd(a.ctx, a.gen, a.cl, msg.id))
		}
	}
	// The change set of an entry on show settled: its base is checked again,
	// whichever turn is on screen.
	if a.settled(msg.id) && (a.entryExpanded(msg.id) || a.applyForm != nil && a.applyForm.turn == msg.id) {
		cmds = append(cmds, a.checkBase(msg.id))
	}
	return a, tea.Batch(cmds...)
}

// onEvidence folds a turn's stored evidence into the state.
func (a *App) onEvidence(msg evidenceMsg) (tea.Model, tea.Cmd) {
	if msg.gen != a.gen {
		return a, nil
	}
	if msg.err != nil {
		a.refusal = "evidence: " + formatRefusal(msg.err)
		return a, nil
	}
	a.state = fillTargets(foldEvidence(a.state, msg.turn, msg.items), a.content)
	return a, nil
}

// onBaseCheck stores a finished base check unless the change set has moved on
// or a check begun after it has already finished: the last finished result
// stands until a check begun later replaces it.
func (a *App) onBaseCheck(msg baseCheckMsg) (tea.Model, tea.Cmd) {
	if cs := a.state.Turns[msg.turn].ChangeSet; cs != nil && cs.ID == msg.check.changeSet && msg.seq > a.baseDone[msg.turn] {
		checks := copyMap(a.baseChecks)
		bc := msg.check
		checks[msg.turn] = &bc
		a.baseChecks = checks
		done := copyMap(a.baseDone)
		done[msg.turn] = msg.seq
		a.baseDone = done
	}
	return a, nil
}

// attemptDone reports whether the attempt has a final status.
func attemptDone(ai AttemptInfo) bool { return ai.Status != "" && ai.Status != "in_progress" }

// onContent stores a fetched body.
func (a *App) onContent(msg contentMsg) (tea.Model, tea.Cmd) {
	a.content.Store(msg.ref, msg.data, msg.err)
	a.state = fillTargets(a.state, a.content)
	return a, nil
}

// reconnect drops the current connection and starts a new one that resumes
// after the last seq seen. Bumping gen fences off the old connection's
// outstanding commands. The replay is across runs, so the seq is kept when
// hello shows a new run; status is fetched on every connect.
func (a *App) reconnect() tea.Cmd {
	a.gen++
	a.hiddenSeqs = nil              // the numbers of another connection's journal say nothing of these
	a.sandboxFloor = nil            // likewise
	a.withdrawConnectionQuestions() // a /sandbox off question is of the connection it was asked on (sandbox_command.go)
	var lost tea.Cmd
	if a.cl != nil || a.pending != nil {
		// A connection was held, or an engine had answered hello on one being
		// made, and it is gone. A /resume while already disconnected loses
		// nothing and leaves the reload's deadline as it is.
		a.closeConnections()
		lost = a.onReloadConnectionLost()
	}
	a.syncPresentStateNotice() // no connection holds no snapshot: the notice of the present state goes
	a.state.ConnState = ConnStateReconnecting
	a.statusRefreshPending, a.statusDirty = false, false
	a.tLoading, a.tReload = false, false
	a.redial = 0
	return tea.Batch(a.dialCmd(0), lost)
}

// nextRedial is how long the next attempt waits after a connection that an
// engine answered hello on was dropped before status and subscribe were
// answered: the backoff a dial that fails has, from 100 ms doubling to 2 s,
// so an engine that answers hello and drops the connection is not dialed in
// a tight loop. A connection made, or a /resume, starts it over.
func (a *App) nextRedial() time.Duration {
	if a.redial < minBackoff {
		a.redial = minBackoff
	}
	delay := a.redial
	a.redial = min(2*delay, maxBackoff)
	return delay
}

// closeConnections closes the connection held and the one being made, if any.
func (a *App) closeConnections() {
	if a.cl != nil {
		_ = a.cl.Close()
		a.cl = nil
	}
	if a.pending != nil {
		_ = a.pending.Close()
		a.pending = nil
	}
}

// dialCmd is the connection attempt of the current generation, after delay.
func (a *App) dialCmd(delay time.Duration) tea.Cmd {
	return dialCmd(a.ctx, a.gen, a.socket, delay)
}

// onDialed takes the hello an engine answered on a connection being made, and
// goes on to status and subscribe. A connection of an ended generation is
// closed; what its hello settles of a reload is still recorded.
func (a *App) onDialed(msg dialedMsg) tea.Cmd {
	if msg.gen != a.gen {
		_ = msg.cl.Close()
		a.observeReloadHello(msg.cl.Hello(), false)
		return nil
	}
	a.pending = msg.cl
	a.observeReloadHello(msg.cl.Hello(), true)
	return a.subscribeCmd(msg.cl)
}

// subscribeCmd fetches status and subscribes on cl after the last seq seen,
// or from the first subscription when nothing has been subscribed to yet.
func (a *App) subscribeCmd(cl *client.Client) tea.Cmd {
	kind := connectResume
	if a.isFirstConnect {
		kind = connectFirst // nothing has been subscribed to yet
	}
	return subscribeCmd(a.ctx, a.gen, cl, kind, a.state.LastSeq)
}

// onSubscribeFailed ends a connection whose status or subscribe failed and
// starts the next attempt. An engine that refused the request is answering:
// its hello stands, and the next attempt waits a moment. A transport error
// means the connection is gone, like a held one lost, and the next attempt
// waits the backoff a failing dial would.
func (a *App) onSubscribeFailed(msg subscribeFailedMsg) tea.Cmd {
	_ = msg.cl.Close()
	if msg.gen != a.gen {
		return nil
	}
	a.pending = nil
	var we *wire.Error
	if errors.As(msg.err, &we) {
		return tea.Batch(a.dialCmd(reloadProbeInterval), a.onReloadAnswered())
	}
	return tea.Batch(a.dialCmd(a.nextRedial()), a.onReloadConnectionLost())
}

// quit leaves the engine alone: closing the socket never cancels a turn.
func (a *App) quit() tea.Cmd {
	a.gen++
	a.cancel()
	a.closeConnections()
	return tea.Quit
}

// layout allocates the screen's lines to its regions; see allocate.
func (a *App) layout() heights {
	rows := inputLines(a.input)
	if a.applyForm != nil && a.applyForm.huhForm != nil {
		// The select shows its title and all three choices, and one more row
		// for the notice while the exit is armed.
		rows = max(rows, applyFormRows)
		if a.exitArmed {
			rows = max(rows, applyFormRows+1)
		}
	}
	return allocate(layoutIn{
		Height:     a.height,
		Width:      a.width,
		Banners:    len(renderBanners(a.state)),
		InputLines: rows,
		Want:       a.regionWant(),
		BandOn:     a.bandOn(),
	})
}

// regionWant is the want with the command list and short help filled in.
func (a *App) regionWant() regionWant {
	w := a.want
	if a.commandListOpen() {
		w.ListLines = len(commandListMatches(a.input.Value()))
	} else if a.fileListOpen() {
		w.ListLines = a.fileListWant()
	}
	w.Help = a.showShortHelp
	w.Attached = w.Attached || len(a.attached.tokens) > 0
	return w
}

// bodyHeight is the number of lines left for the active tab.
func (a *App) bodyHeight() int { return a.layout().Body }

// inputRows is how many lines the input viewport shows, 1 to maxInputViewport;
// a longer text scrolls inside it.
func (a *App) inputRows() int { return a.layout().Input }

// panelLines is the panel as shown, wrapped to the width.
func (a *App) panelLines() []string {
	var own []bool
	if f := a.applyForm; f != nil && len(f.own) == len(a.panel) {
		own = f.own
	}
	return strings.Split(renderPanel(a.panel, own, a.width), "\n")
}

// maxPanelRow is the last first-line that still fills the body.
func (a *App) maxPanelRow() int { return max(len(a.panelLines())-a.bodyHeight(), 0) }

// isTerminalTooSmall reports whether the terminal is below the minimum size (40×10).
func (a *App) isTerminalTooSmall() bool {
	return a.width < 40 || a.height < 10
}

// answerHeight is the lines of the chat tab below its conversation header.
func (a *App) answerHeight() int {
	h := max(a.bodyHeight()-1, 0)
	if a.chatHeight > 0 {
		h = a.chatHeight
	}
	if a.firstLoadInProgress() {
		// The loading row takes one of the rows below the conversation line.
		h = max(h-1, 0)
	}
	return h
}

// chatLayout is the chat as drawn at the current width, with the first row the tab shows,
// whether it is at the bottom and how many rows are new.
type chatLayout struct {
	lines  []string
	rows   []FollowRow
	starts []int
	ends   []int
	first  int
	bottom bool
	count  int
}

// chatKeptRows are the rows of a chat layout, kept for the messages that only scroll.
type chatKeptRows struct {
	lines  []string
	rows   []FollowRow
	starts []int
	ends   []int
}

// scrollsChatOnly reports whether msg is one of the messages that only scroll the chat.
func scrollsChatOnly(msg tea.Msg) bool {
	switch m := msg.(type) {
	case tea.MouseMsg:
		return m.Action == tea.MouseActionPress &&
			(m.Button == tea.MouseButtonWheelUp || m.Button == tea.MouseButtonWheelDown)
	case tea.KeyMsg:
		switch m.String() {
		case "up", "down", "pgup", "pgdown", "home", "end":
			return true
		}
	}
	return false
}

// layoutChat lays the chat out and places the view on it. Everything that reads or moves
// the chat's position goes through it, so that all of them see the same rows.
func (a *App) layoutChat() chatLayout {
	var lines []string
	var rows []FollowRow
	var starts, ends []int
	switch {
	case a.chatRowsFn != nil:
		lines, rows, starts = a.chatRowsFn() // the stand-in gives no ends: each turn runs to the next
	case a.chatKeptValid && !a.noChatReuse:
		lines, rows, starts, ends = a.chatKept.lines, a.chatKept.rows, a.chatKept.starts, a.chatKept.ends
	default:
		a.chatRowsCalls++
		b := a.chatBuild()
		lines, rows, starts, ends = b.lines, b.rows, b.starts, b.ends
		a.chatKept = chatKeptRows{lines, rows, starts, ends}
	}
	var first, count int
	var bottom bool
	if a.chatRowsFn != nil {
		first, bottom, count = a.chatFollow.Layout(rows, a.answerHeight())
	} else {
		// The kept rows are never changed, so the follow may keep them too.
		first, bottom, count = a.chatFollow.LayoutShared(rows, a.answerHeight())
	}
	a.chatLaidOut = true
	return chatLayout{lines, rows, starts, ends, first, bottom, count}
}

// chatBuild builds the chat's rows as the View draws them. An engine notice that
// came to stand before an item the chat drew after it takes the chat's seen mark
// with it when the mark is in that item (Follow.MarkOvertaken), so that the rows
// of the notice count as new.
func (a *App) chatBuild() chatBuilt {
	var b chatBuilt
	if a.noChatReuse {
		b = (*chatTurnCache)(nil).build(a.state, a.chatIn())
	} else {
		b = a.chatTurnRows.build(a.state, a.chatIn())
	}
	a.chatFollow.MarkOvertaken(b.rows, b.overtaken)
	return b
}

// moveChat moves the chat on its rows as they are now. The View after the last message
// laid them out, so a key draws the chat once, in the View that follows it, unless a
// message was handled since.
func (a *App) moveChat(m func(*Follow)) {
	if !a.chatLaidOut {
		a.layoutChat()
	}
	m(a.chatFollow)
	a.chatScrolled = true
}

// scrollAnswer moves the chat tab by delta lines, staying within the text.
func (a *App) scrollAnswer(delta int) {
	a.moveChat(func(f *Follow) { f.Scroll(delta) })
}

// tabGap separates the tab names in the tab bar.
const tabGap = "  "

// tabNames are the tabs' names, in tab order.
func (a *App) tabNames() []string {
	names := []string{"chat", "transcript", "participants"}
	if a.changesAvailable() {
		names = append(names, "changes")
	}
	return names
}

// tabCount is how many tabs there are now.
func (a *App) tabCount() tab { return tab(len(a.tabNames())) }

// changesTurn is the turn the changes tab is about: the one the other tabs show.
func (a *App) changesTurn() string { return answerTurn(a.state) }

// commandTurn is the turn /apply and /discard name: the selected entry's while
// the changes tab is active, the turn on screen on any other tab. Naming the
// selected entry chooses it.
func (a *App) commandTurn() string {
	if a.tab != tabChanges {
		return a.changesTurn()
	}
	turn := a.selectedEntry()
	if turn == "" {
		return a.changesTurn()
	}
	a.cChosen = entryKey(turn, a.state.Turns[turn])
	return turn
}

// changesAvailable reports whether the changes tab has an entry to list.
func (a *App) changesAvailable() bool { return len(a.changeEntries()) > 0 }

// changeEntries is the turns the changes tab lists, newest first: each turn of
// the scope whose merged record has a change set, whichever turn is on screen.
// A turn with an effect set and no change set is listed too (OQ-16). With no
// conversation scope there is nothing to list.
func (a *App) changeEntries() []string {
	sc := a.state.Scope
	if sc == nil {
		return nil
	}
	var out []string
	for i := len(sc.Order) - 1; i >= 0; i-- {
		id := sc.Order[i]
		if ti := a.state.Turns[id]; sc.Turns[id] && (ti.ChangeSet != nil || len(ti.Effects) > 0) {
			out = append(out, id)
		}
	}
	return out
}

// selectedEntry is the turn of the entry the changes tab has selected: the
// one the user chose, kept by change set, or by default the newest.
func (a *App) selectedEntry() string {
	entries := a.changeEntries()
	if len(entries) == 0 {
		return ""
	}
	if a.cChosen != "" {
		for _, turn := range entries {
			if entryKey(turn, a.state.Turns[turn]) == a.cChosen {
				return turn
			}
		}
	}
	return entries[0]
}

// entryKey names the turn's entry for as long as the process runs: its change
// set, or its effect set when it has no change set.
func entryKey(turn string, ti TurnInfo) string {
	if ti.ChangeSet != nil {
		return "change set " + ti.ChangeSet.ID
	}
	return "effects of turn " + turn
}

// entryExpanded reports whether the turn's entry is expanded.
func (a *App) entryExpanded(turn string) bool {
	return a.expanded[entryKey(turn, a.state.Turns[turn])]
}

// setEntryExpanded expands or collapses the turn's entry. Expanding one
// requests its contents, and checks its base while its state takes an apply;
// the state is kept per change set across tabs and conversations, and is not
// persisted.
func (a *App) setEntryExpanded(turn string, on bool) tea.Cmd {
	ti, ok := a.state.Turns[turn]
	if !ok {
		return nil
	}
	if a.expanded == nil {
		a.expanded = map[string]bool{}
	}
	key := entryKey(turn, ti)
	if !on {
		delete(a.expanded, key)
		return nil
	}
	a.expanded[key] = true
	var check tea.Cmd
	if ti.ChangeSet != nil && applicable(ti.ChangeSet.State) {
		check = a.checkBase(turn)
	}
	return tea.Batch(a.fetchEvidenceContent(), check, a.touchRecord(turn))
}

// clampTab returns to the chat when the active tab is gone: no turn of the
// scope has a change set any more.
func (a *App) clampTab() {
	if a.tab >= a.tabCount() {
		a.tab = tabChat
	}
}

// changesIn gathers what the changes tab needs to draw the turn's entry.
func (a *App) changesIn(turn string) changesInput {
	return changesInput{content: a.content, check: a.baseChecks[turn], width: a.width, colour: !a.plainMode(), unsettled: a.changeSetWord(turn)}
}

// changesRows is the changes tab's rows, unclipped.
func (a *App) changesRows() []string {
	rows, _ := a.changesLayout()
	return rows
}

// scrollChanges moves the changes tab by n lines, within its content.
func (a *App) scrollChanges(n int) {
	total := len(a.changesRows())
	a.cScroll = min(max(a.cScroll+n, 0), max(total-a.bodyHeight(), 0))
}

// fetchEvidenceContent starts the fetches the tool progress, the changes tab
// and the apply form wait on: the arguments of the on-screen turn's tool
// calls, every entry's input for its title, and the contents of a change set
// only while its entry is expanded or the apply form is open on it.
func (a *App) fetchEvidenceContent() tea.Cmd {
	refs := toolArgRefs(a.state, a.changesTurn())
	contents := func(ti TurnInfo) {
		refs = append(refs, changesRefs(ti.ChangeSet)...)
		refs = append(refs, effectRefs(ti)...)
	}
	for _, turn := range a.changeEntries() {
		ti := a.state.Turns[turn]
		if ti.InputRef != "" {
			refs = append(refs, ti.InputRef)
		}
		if a.entryExpanded(turn) {
			contents(ti)
		}
	}
	if f := a.applyForm; f != nil {
		contents(a.state.Turns[f.turn])
	}
	return tea.Batch(fetchRefs(a.ctx, a.cl, a.content, refs)...)
}

// checkBase begins a base check of the turn's change set while its state takes
// an apply; an applied or discarded one is not checked. Checks are ordered by
// when they began.
func (a *App) checkBase(turnID string) tea.Cmd {
	cs := a.state.Turns[turnID].ChangeSet
	if cs == nil || !applicable(cs.State) {
		return nil
	}
	workspace := a.workDir
	if workspace == "" {
		workspace, _ = os.Getwd()
	}
	seq := copyMap(a.baseSeq)
	seq[turnID]++
	a.baseSeq = seq
	return baseCheckCmd(workspace, turnID, seq[turnID], *cs)
}

// tabBar names the tabs, the active one in brackets.
func (a *App) tabBar() string {
	names := a.tabNames()
	parts := make([]string, len(names))
	for i, n := range names {
		if tab(i) == a.tab {
			n = "[" + n + "]"
		}
		parts[i] = n
	}
	return strings.Join(parts, tabGap)
}

// statusLine is the strip with the hints at its right edge, w cells wide:
// ctrl+o: reviews while the chat tab is active, then keyHint.
func (a *App) statusLine(w int) string {
	plainMode := a.plainMode()
	phrase := a.sandboxPhrase()
	line := renderStatusLineWith(a.state, phrase, w, a.now(), a.tab == tabChat, plainMode)
	return styleSandboxPhrase(line, phrase, plainMode)
}

// View lays out the tab bar, the active tab, banners, the input and, last, the status line.
func (a *App) View() string {
	w := a.width

	// When the terminal is too small, show a resize message
	if a.isTerminalTooSmall() {
		msg := "Terminal too small. Resize to 40×10."
		if a.exitArmed {
			msg = "Press again to detach"
		} else if ansi.StringWidth(msg) > w {
			msg = "Terminal too small."
		}
		return ansi.Truncate(msg, w, "")
	}

	hs := a.layout()
	banners := foldBanners(renderBanners(a.state), hs.Banners)

	// Clip all banners to width
	for i, banner := range banners {
		banners[i] = ansi.Truncate(banner, w, "")
	}

	bodyHeight := hs.Body

	var tabView string
	var chat chatLayout
	var tInfo string
	switch a.tab {
	case tabChat:
		chat = a.layoutChat()

	case tabTranscript:
		first, bottom, count := a.layoutTranscript()
		tabView = strings.Join(a.tLines[min(first, len(a.tLines)):], "\n")
		tInfo = fmt.Sprintf("%d%%", scrollPercent(len(a.tLines), bodyHeight, first))
		if !bottom && count > 0 {
			tInfo = fmt.Sprintf("↓ %d new lines · %s", count, tInfo)
		}
	case tabChanges:
		full := a.changesRows()
		first := min(a.cScroll, max(len(full)-bodyHeight, 0))
		tabView = strings.Join(full[first:], "\n")
		tInfo = fmt.Sprintf("%d%%", scrollPercent(len(full), bodyHeight, first))
	case tabParticipants:
		if a.pScrolled {
			// A refresh can shorten the content under the offset, so the
			// start is kept within the last full page as it is now.
			full := strings.Split(a.participantsFull(w), "\n")
			tabView = strings.Join(full[min(a.pScroll, max(len(full)-bodyHeight, 0)):], "\n")
		} else {
			tabView = renderParticipants(a.stateWithSandboxTurn(), w, bodyHeight, a.selectedParticipantID(), a.now())
		}
	}
	lines := strings.Split(tabView, "\n")
	if a.conv != nil && len(a.panel) == 0 {
		lines = a.conversationLines(bodyHeight, w)
	}
	if len(a.panel) > 0 {
		lines = a.panelLines()
		start := min(a.panelRow, a.maxPanelRow())
		lines = lines[start:]
		if len(lines) > bodyHeight && bodyHeight > 0 {
			// The panel goes on below: its last visible line says so.
			lines = append(lines[:bodyHeight-1], fmt.Sprintf("… %d more lines (PgDn)", len(lines)-bodyHeight+1))
		}
	}

	if a.tab == tabChat && len(a.panel) == 0 && a.conv == nil {
		answerHeight := a.answerHeight() // the layout's own count, loading row and tests' chatHeight included
		loading := a.firstLoadInProgress()
		start := chat.first
		// The window is copied: the rows are kept, and the clipping below writes to its lines.
		total := max(len(chat.lines), 1)
		lines = make([]string, 0, answerHeight)
		if start < len(chat.lines) {
			lines = append(lines, chat.lines[start:min(start+answerHeight, len(chat.lines))]...)
		}
		for len(lines) < answerHeight {
			lines = append(lines, "")
		}
		// The running turn's progress row, when it is above the window, is drawn over the
		// window's first row; the window itself was decided without it (v6 addendum 9).
		if i, ok := pinnedProgressRow(chat.rows, start, answerHeight, true); ok && !a.pinOff && i < len(chat.lines) {
			lines[0] = chat.lines[i]
		}
		// The first line of the chat names the open conversation, and at its
		// right how many turns are above the view and where the view stands.
		info := fmt.Sprintf("%d earlier · %d%%", turnsAbove(chat.starts, chat.ends, total, start), scrollPercent(total, answerHeight, start))
		if !chat.bottom && chat.count > 0 {
			info = fmt.Sprintf("↓ %d new lines · %s", chat.count, info)
		}
		head := []string{a.conversationLine(w, info)}
		if loading {
			k, n := a.firstLoadCount()
			head = append(head, loadingRow(k, n))
		}
		lines = append(head, lines[:answerHeight]...)
	}
	for len(lines) < bodyHeight {
		lines = append(lines, "")
	}
	lines = lines[:bodyHeight]

	// Clip all lines to width to handle wide characters and ANSI sequences
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, w, "")
	}

	// Clip input lines to width
	var inputLines string
	if a.applyForm != nil && a.applyForm.huhForm != nil {
		inputLines = a.applyForm.view(w, hs.Input, a.exitArmed)
	} else if a.reasonForm != nil && a.reasonForm.useHuh && a.reasonForm.huhForm != nil {
		// Render Huh form for colour mode
		inputLines = a.reasonForm.view(w, hs.Input, a.exitArmed)
	} else {
		notice := a.refusal
		if a.exitArmed {
			notice = exitNotice
		}
		if a.search != nil {
			notice = a.search.notice()
		}
		inputLines = renderInput(a.input, ToSafeText([]byte(notice)), w, hs.Input)
	}
	inputLinesList := strings.Split(inputLines, "\n")
	for i, line := range inputLinesList {
		inputLinesList[i] = ansi.Truncate(line, w, "")
	}
	inputLines = strings.Join(inputLinesList, "\n")

	// Build output: tab bar, tab, banners, the drawer or list, the attached
	// line, short help, input, status line. The optional regions' lines are
	// reserved here and filled by the tasks that own them.
	tabBar := a.tabBar()
	if a.tab == tabTranscript || a.tab == tabChanges {
		// The transcript and changes tabs show where their view stands at the tab bar's right.
		tabBar = withScrollInfo(tabBar, w, tInfo)
	}
	band := a.bandOn()
	// paint draws a header or foot row on the chrome background when the band applies.
	paint := func(row string) string {
		if band {
			return paintBand(row, w)
		}
		return row
	}
	if band && a.tab == tabChat && len(a.panel) == 0 && a.conv == nil && len(lines) > 0 {
		// The chat's first row names the open conversation: a header row.
		lines[0] = paintBand(lines[0], w)
	}
	rule := func() string { return ruleRow(w, a.plainMode(), a.terminalCapabilities.Dumb) }
	output := []string{paint(ansi.Truncate(tabBar, w, ""))}
	if hs.Rules > 0 && a.tab == tabChat && len(a.panel) == 0 && a.conv == nil && len(lines) > 0 {
		// The chat's first row is a header row: the rule goes under it.
		output = append(output, lines[0], rule())
		output = append(output, lines[1:]...)
	} else {
		if hs.Rules > 0 {
			output = append(output, rule())
		}
		output = append(output, lines...)
	}
	output = append(output, banners...)

	// Add drawer, list, attached, and help lines
	a.reviewsDrawer.SetDrawerHeight(hs.Drawer)
	plainMode := a.plainMode()
	drawerLines := strings.Split(a.reviewsDrawer.render(w, a.content, plainMode), "\n")
	drawerShown := min(a.reviewsDrawer.shownRows(), hs.Drawer)
	for i := 0; i < hs.Drawer; i++ {
		row := ""
		if i < len(drawerLines) {
			row = ansi.Truncate(drawerLines[i], w, "")
		}
		if band && i < drawerShown {
			row = paintDrawerRow(row, w)
		}
		output = append(output, row)
	}
	if hs.Rules > 0 {
		output = append(output, rule())
	}
	listLines := a.commandListLines(hs.List)
	if a.fileListOpen() {
		listLines = a.fileListLines(hs.List)
	}
	for i := range hs.List {
		output = append(output, paint(padLine(listLines, i, w)))
	}
	for range hs.Attached {
		output = append(output, paint(a.attachedLine(w)))
	}
	for range hs.Help {
		output = append(output, paint(ansi.Truncate(a.shortHelpLine(), w, "")))
	}

	if band {
		rows := strings.Split(inputLines, "\n")
		for i, row := range rows {
			rows[i] = paintBand(row, w)
		}
		inputLines = strings.Join(rows, "\n")
	}
	output = append(output, inputLines)
	output = append(output, paint(a.statusLine(w)))
	return strings.Join(output, "\n")
}

// selectedParticipantID is the id of the selected participants row, or "".
func (a *App) selectedParticipantID() string {
	ids := participantIDs(a.state)
	if len(ids) == 0 {
		return ""
	}
	return ids[a.selectedParticipant()]
}

// participantsFull is the participants tab at full length, not fitted to the body.
func (a *App) participantsFull(w int) string {
	return renderParticipants(a.stateWithSandboxTurn(), w, 0, a.selectedParticipantID(), a.now())
}

// participantsMaxScroll is the last first-line that still fills the body.
func (a *App) participantsMaxScroll() int {
	n := len(strings.Split(a.participantsFull(max(a.width, 1)), "\n"))
	return max(n-a.bodyHeight(), 0)
}

// selectedParticipant is the index of the selected participants row, kept
// within the roster as it stands.
func (a *App) selectedParticipant() int {
	return min(max(a.pSelected, 0), max(len(a.state.Participants)-1, 0))
}

// reviewsMsg carries the response from a reviews request.
type reviewsMsg struct {
	turnID  string
	items   []wire.ReviewItem
	content map[string]string // ref -> fetched content
	err     error
	warn    error // content that could not be fetched or verified; the rest is still shown
}

// deliberationMsg carries the response from a deliberation request.
type deliberationMsg struct {
	turnID  string
	items   []wire.DeliberationItem
	content map[string]string // ref -> fetched content
	err     error
	warn    error
}

// onDeliberation stores a deliberate turn's proposals, critiques and dispositions.
func (a *App) onDeliberation(msg deliberationMsg) (tea.Model, tea.Cmd) {
	a.deliberationLoading[msg.turnID] = false
	if msg.err != nil {
		a.reviewsDrawer.SetDeliberationError(msg.turnID, msg.err)
		a.say("deliberation: " + formatRefusal(msg.err))
		return a, nil
	}
	for ref, data := range msg.content {
		a.content.Store(ref, data, nil)
	}
	a.reviewsDrawer.UpdateDeliberation(msg.turnID, msg.items)
	if msg.warn != nil {
		a.say("deliberation: some content is unavailable: " + msg.warn.Error())
	}
	// More may have been accepted while this was fetched.
	return a, a.syncDeliberation()
}

// onReviews processes a reviews response and stores fetched content.
func (a *App) onReviews(msg reviewsMsg) (tea.Model, tea.Cmd) {
	a.reviewsLoading[msg.turnID] = false
	if msg.err != nil {
		a.reviewsDrawer.SetReviewsError(msg.turnID, msg.err)
		a.say("reviews: " + formatRefusal(msg.err))
		return a, nil
	}
	for ref, data := range msg.content {
		a.content.Store(ref, data, nil)
	}
	a.reviewsDrawer.UpdateReviews(msg.turnID, msg.items)
	if msg.warn != nil {
		a.say("reviews: some content is unavailable: " + msg.warn.Error())
	}
	return a, nil
}

// ExitMessage is what to print after the TUI exits: a turn still open keeps
// running without it.
func ExitMessage(a *App) string {
	if id := a.CurrentTurn(); id != "" {
		return "turn " + id + " is still running and will continue"
	}
	return ""
}

// clipToWidth clips a line to a maximum display width, accounting for wide characters and ANSI sequences.
// This function handles ANSI escape sequences properly without breaking them or counting them as visible width.
func clipToWidth(line string, width int) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(line, width, "")
}

// padLine is lines[i] clipped to the width, or empty past the end.
func padLine(lines []string, i, w int) string {
	if i >= len(lines) {
		return ""
	}
	return ansi.Truncate(lines[i], w, "")
}
