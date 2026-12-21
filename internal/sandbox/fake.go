package sandbox

import (
	"context"
	"errors"
	"io"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// FakeChunk is one write to a fake command's pipe.
type FakeChunk struct {
	// Delay is how long the command runs before this write.
	Delay time.Duration
	// Data is written to the pipe in one write.
	Data []byte
}

// FakeScript scripts one fake command.
type FakeScript struct {
	// StartErr, when set, makes Start fail with it.
	StartErr error
	// Chunks are written to the pipe in order.
	Chunks []FakeChunk
	// Runtime is how long the shell runs from start to exit, counting the
	// chunk delays; the shell exits after its last chunk if that is later.
	Runtime time.Duration
	// ExitWhenServerDone, for a command started with Spec.ServerPipes, makes
	// the shell exit as soon as the server's side of its standard output is
	// closed with FakeServerProcess.ServerOut().Close(), after its chunks
	// have been written, instead of at Runtime. Runtime is then only the
	// upper bound on how long an unanswered shell lives. Without
	// Spec.ServerPipes it has no effect.
	ExitWhenServerDone bool
	// Exit is the status of a shell that exits by itself.
	Exit ExitStatus
	// IgnoreTerm makes SIGTERM end nothing; SIGKILL still does.
	IgnoreTerm bool
	// HoldPipe makes a descendant keep the pipe open after the shell exits,
	// until a Terminate that ends it.
	HoldPipe bool
	// NeverConfirm makes the descendant survive every Terminate, so that
	// ConfirmEmpty never returns nil and a held pipe never closes.
	NeverConfirm bool
}

// FakeTermination records one Terminate call.
type FakeTermination struct {
	// Call is the index of the Start call whose process was signalled.
	Call int
	// Signal is the signal passed.
	Signal syscall.Signal
}

// Fake is a scriptable Backend for engine tests. It runs no process: each
// Start replays the next queued FakeScript. It is safe for concurrent use.
type Fake struct {
	mu       sync.Mutex
	enforced CapSet
	reason   string
	// unconfined makes the fake stand for the None backend.
	unconfined bool
	scripts    []FakeScript
	starts     []Spec
	seqs       []uint64
	terms      []FakeTermination
	servers    map[int]*FakeServerProcess
	// leftovers are what Recover reports, by scratch directory.
	leftovers map[string]*FakeLeftover
}

// ErrFakeExhausted is returned by Start when no script is queued.
var ErrFakeExhausted = errors.New("sandbox: fake backend has no script queued")

// NewFake returns a fake backend that reports the given capabilities and
// replays scripts in order, one per Start.
func NewFake(enforced CapSet, scripts ...FakeScript) *Fake {
	return &Fake{enforced: enforced, scripts: append([]FakeScript{}, scripts...)}
}

// fakeStartSeq orders the starts of every fake, so that the starts of a
// confined and an unconfined fake can be listed as one sequence.
var fakeStartSeq atomic.Uint64

// NewFakeUnconfined returns a fake of the unconfined backend: it reports the
// name and capabilities of None (NoneName, {D}), replays scripts as Fake
// does, and its starts are recorded as not confined.
func NewFakeUnconfined(scripts ...FakeScript) *Fake {
	f := NewFake(Caps(D), scripts...)
	f.unconfined = true
	return f
}

// FakeStart is one start recorded by a fake, with whether it was confined.
type FakeStart struct {
	Spec Spec
	// Confined is false for a start on a fake made by NewFakeUnconfined.
	Confined bool
}

// StartsConfined returns every start of the given fakes, command or local
// instance alike, in the order they were made, with whether each was
// confined.
func StartsConfined(fakes ...*Fake) []FakeStart {
	type entry struct {
		seq uint64
		FakeStart
	}
	var all []entry
	for _, f := range fakes {
		if f == nil {
			continue
		}
		f.mu.Lock()
		for i, sp := range f.starts {
			all = append(all, entry{f.seqs[i], FakeStart{Spec: cloneSpec(sp), Confined: !f.unconfined}})
		}
		f.mu.Unlock()
	}
	sort.Slice(all, func(i, j int) bool { return all[i].seq < all[j].seq })
	out := make([]FakeStart, len(all))
	for i, e := range all {
		out[i] = e.FakeStart
	}
	return out
}

// Confined reports whether the fake records its starts as confined.
func (f *Fake) Confined() bool { return !f.unconfined }

// SetCapabilities changes what the backend reports.
func (f *Fake) SetCapabilities(enforced CapSet, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enforced, f.reason = enforced, reason
}

// Push queues further scripts.
func (f *Fake) Push(scripts ...FakeScript) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scripts = append(f.scripts, scripts...)
}

// Starts returns every Spec the backend was started with, in order.
func (f *Fake) Starts() []Spec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Spec{}, f.starts...)
}

// Terminations returns every Terminate call, in order.
func (f *Fake) Terminations() []FakeTermination {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FakeTermination{}, f.terms...)
}

// Name implements Backend.
func (f *Fake) Name() string {
	if f.unconfined {
		return NoneName
	}
	return "fake"
}

// Config implements Backend.
func (f *Fake) Config() map[string]string { return map[string]string{} }

// Capabilities implements Backend.
func (f *Fake) Capabilities() (CapSet, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.enforced, f.reason
}

// Start implements Backend. The spec is recorded even when the script makes
// Start fail.
func (f *Fake) Start(ctx context.Context, spec Spec) (Process, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	call := len(f.starts)
	f.starts = append(f.starts, cloneSpec(spec))
	f.seqs = append(f.seqs, fakeStartSeq.Add(1))
	if len(f.scripts) == 0 {
		return nil, ErrFakeExhausted
	}
	script := f.scripts[0]
	f.scripts = f.scripts[1:]
	if script.StartErr != nil {
		return nil, script.StartErr
	}
	pr, pw := io.Pipe()
	p := &fakeProcess{
		backend:  f,
		call:     call,
		script:   script,
		out:      pr,
		pw:       pw,
		killed:   make(chan struct{}),
		descDead: make(chan struct{}),
		exited:   make(chan struct{}),
	}
	if script.ExitWhenServerDone && spec.ServerPipes {
		p.serverDone = make(chan struct{})
	}
	p.pending.cond = sync.NewCond(&p.pending.mu)
	go p.run(time.Now())
	go p.drain()
	if spec.ServerPipes {
		sp := newFakeServerProcess(p)
		if f.servers == nil {
			f.servers = map[int]*FakeServerProcess{}
		}
		f.servers[call] = sp
		return sp, nil
	}
	return p, nil
}

// Server returns the process of the Start call with that index when it was
// started with Spec.ServerPipes, or nil.
func (f *Fake) Server(call int) *FakeServerProcess {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.servers[call]
}

// FakeServerProcess is the process of a fake command started with
// Spec.ServerPipes: standard input, standard output and standard error are
// three separate pipes. Output still carries the script's chunks. The
// ServerIn, ServerOut and ServerErr methods are the server's own ends.
type FakeServerProcess struct {
	*fakeProcess
	inR        *io.PipeReader
	inW        *io.PipeWriter
	outR, errR *io.PipeReader
	outW, errW *io.PipeWriter
	closeOnce  sync.Once
	serverOut  *fakeServerOut
}

func newFakeServerProcess(p *fakeProcess) *FakeServerProcess {
	sp := &FakeServerProcess{fakeProcess: p}
	sp.inR, sp.inW = io.Pipe()
	sp.outR, sp.outW = io.Pipe()
	sp.errR, sp.errW = io.Pipe()
	sp.serverOut = &fakeServerOut{w: sp.outW, done: p.serverDone}
	return sp
}

// Stdin is the engine's end of the server's standard input.
func (p *FakeServerProcess) Stdin() io.WriteCloser { return p.inW }

// Stdout is the engine's end of the server's standard output.
func (p *FakeServerProcess) Stdout() io.ReadCloser { return p.outR }

// Stderr is the engine's end of the server's standard error.
func (p *FakeServerProcess) Stderr() io.ReadCloser { return p.errR }

// ServerIn is what the server reads as its standard input.
func (p *FakeServerProcess) ServerIn() io.Reader { return p.inR }

// ServerOut is what the server writes as its standard output.
// Closing it ends the engine's standard output, and ends the shell when the
// script says ExitWhenServerDone.
func (p *FakeServerProcess) ServerOut() io.WriteCloser { return p.serverOut }

// ServerErr is what the server writes as its standard error.
func (p *FakeServerProcess) ServerErr() io.Writer { return p.errW }

// Terminate signals the process; the server's output pipes close with it.
func (p *FakeServerProcess) Terminate(sig syscall.Signal) error {
	err := p.fakeProcess.Terminate(sig)
	p.closeOnce.Do(func() { _ = p.outW.Close(); _ = p.errW.Close() })
	return err
}

// fakeServerOut is the server's end of standard output; Close also tells the
// shell that its server has finished.
type fakeServerOut struct {
	w    *io.PipeWriter
	done chan struct{} // nil unless the script says ExitWhenServerDone
	once sync.Once
}

func (o *fakeServerOut) Write(b []byte) (int, error) { return o.w.Write(b) }

func (o *fakeServerOut) Close() error {
	err := o.w.Close()
	o.once.Do(func() {
		if o.done != nil {
			close(o.done)
		}
	})
	return err
}

func cloneSpec(s Spec) Spec {
	s.Argv = append([]string(nil), s.Argv...)
	s.Env = append([]string(nil), s.Env...)
	s.System.Path = append([]string(nil), s.System.Path...)
	s.System.ReadOnlyPaths = append([]string(nil), s.System.ReadOnlyPaths...)
	s.System.Devices = append([]string(nil), s.System.Devices...)
	if s.Proxy != nil {
		l := *s.Proxy
		s.Proxy = &l
	}
	return s
}

type fakeProcess struct {
	backend *Fake
	call    int
	script  FakeScript
	out     *io.PipeReader
	pw      *io.PipeWriter

	mu       sync.Mutex
	killSig  syscall.Signal
	killed   chan struct{} // closed by the first Terminate that ends the shell
	descDead chan struct{} // closed when the holding descendant ends
	exited   chan struct{} // closed when the shell has exited
	// serverDone is closed when the test closes the server's output; nil
	// unless the script says ExitWhenServerDone.
	serverDone chan struct{}
	status     ExitStatus

	// pending stands in for the kernel pipe buffer: the shell's writes land
	// here and never block, so shell exit, Wait and Terminate do not depend
	// on anyone reading Output. drain delivers the chunks to the pipe in
	// order, one Write each.
	pending struct {
		mu     sync.Mutex
		cond   *sync.Cond
		chunks [][]byte
		closed bool // every writer has gone; close the pipe once drained
	}
}

func (p *fakeProcess) run(start time.Time) {
	for _, c := range p.script.Chunks {
		if !p.sleep(c.Delay) {
			break
		}
		p.emit(c.Data)
	}
	if rest := p.script.Runtime - time.Since(start); rest > 0 {
		p.sleepOrServerDone(rest)
	}

	p.mu.Lock()
	select {
	case <-p.killed:
		p.status = SignalStatus(p.killSig, true)
	default:
		p.status = p.script.Exit
	}
	p.mu.Unlock()
	close(p.exited)

	if p.script.HoldPipe {
		<-p.descDead
	}
	p.pending.mu.Lock()
	p.pending.closed = true
	p.pending.mu.Unlock()
	p.pending.cond.Signal()
}

// emit buffers one write by the shell without waiting for a reader.
func (p *fakeProcess) emit(data []byte) {
	p.pending.mu.Lock()
	p.pending.chunks = append(p.pending.chunks, append([]byte(nil), data...))
	p.pending.mu.Unlock()
	p.pending.cond.Signal()
}

// drain delivers buffered writes to the pipe, and closes it after the last
// writer has gone and everything buffered has been delivered, as a reader
// of a real pipe sees end of file only after the buffered bytes. If the
// reader closes Output, what remains is discarded.
func (p *fakeProcess) drain() {
	for {
		p.pending.mu.Lock()
		for len(p.pending.chunks) == 0 && !p.pending.closed {
			p.pending.cond.Wait()
		}
		if len(p.pending.chunks) == 0 {
			p.pending.mu.Unlock()
			_ = p.pw.Close()
			return
		}
		c := p.pending.chunks[0]
		p.pending.chunks = p.pending.chunks[1:]
		p.pending.mu.Unlock()
		if _, err := p.pw.Write(c); err != nil {
			return
		}
	}
}

// sleepOrServerDone is sleep that also ends when the server is done.
func (p *fakeProcess) sleepOrServerDone(d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-p.killed:
	case <-p.serverDone:
	}
}

// sleep waits d, and reports false when the shell was killed first.
func (p *fakeProcess) sleep(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-p.killed:
		return false
	}
}

func (p *fakeProcess) Output() io.ReadCloser { return p.out }

func (p *fakeProcess) Wait() (ExitStatus, error) {
	<-p.exited
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status, nil
}

func (p *fakeProcess) Terminate(sig syscall.Signal) error {
	p.backend.mu.Lock()
	p.backend.terms = append(p.backend.terms, FakeTermination{Call: p.call, Signal: sig})
	p.backend.mu.Unlock()

	if sig == syscall.SIGTERM && p.script.IgnoreTerm {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.killed:
		return nil
	default:
	}
	p.killSig = sig
	close(p.killed)
	if !p.script.NeverConfirm {
		close(p.descDead)
	}
	return nil
}

func (p *fakeProcess) ConfirmEmpty(ctx context.Context) error {
	if p.script.NeverConfirm {
		<-ctx.Done()
		return ctx.Err()
	}
	select {
	case <-p.exited:
	case <-ctx.Done():
		return ctx.Err()
	}
	if p.script.HoldPipe {
		select {
		case <-p.descDead:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// AddLeftover registers what an earlier engine left running for the call
// whose scratch directory is scratchDir, as Recover reports it: a contained
// process that SIGTERM ends unless the script says IgnoreTerm, that SIGKILL
// ends, and that nothing ends when the script says NeverConfirm.
func (f *Fake) AddLeftover(scratchDir string, script FakeScript) *FakeLeftover {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := &FakeLeftover{backend: f, script: script, call: -1}
	if f.leftovers == nil {
		f.leftovers = map[string]*FakeLeftover{}
	}
	f.leftovers[scratchDir] = l
	return l
}

// fakeContainer is the container a confined fake's lock record names.
const fakeContainer = "fake_container"

// WriteLockRecord writes at path the supervisor lock record a start on this
// fake would leave, as the engine writes one before a real supervisor
// starts: it names UnconfinedContainer for a fake made by NewFakeUnconfined
// and a container of the fake's own otherwise. A recovery test seeds with
// it what an earlier engine would have left, so that recovery can tell
// which fake started each instance.
func (f *Fake) WriteLockRecord(path string) error {
	lf, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lf.Close() }()
	container := fakeContainer
	if f.unconfined {
		container = containProcessGroup
	}
	return writeLockRecord(lf, container, nil)
}

// Recover implements Recoverer.
func (f *Fake) Recover(ctx context.Context, spec Spec) (Terminable, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.leftovers[spec.ScratchDir]
	if !ok {
		return nil, nil
	}
	return l, nil
}

// FakeLeftover is a contained process an earlier engine left running.
type FakeLeftover struct {
	// OnTerminate, when set before the leftover is recovered, runs at each
	// Terminate call.
	OnTerminate func(sig syscall.Signal)

	backend *Fake
	script  FakeScript
	call    int

	mu   sync.Mutex
	dead bool
}

// Alive reports whether the process still runs.
func (l *FakeLeftover) Alive() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.dead
}

// Terminate implements Terminable.
func (l *FakeLeftover) Terminate(sig syscall.Signal) error {
	l.backend.mu.Lock()
	l.backend.terms = append(l.backend.terms, FakeTermination{Call: l.call, Signal: sig})
	l.backend.mu.Unlock()
	if l.OnTerminate != nil {
		l.OnTerminate(sig)
	}
	if l.script.NeverConfirm || (sig == syscall.SIGTERM && l.script.IgnoreTerm) {
		return nil
	}
	l.mu.Lock()
	l.dead = true
	l.mu.Unlock()
	return nil
}

// ConfirmEmpty implements Terminable.
func (l *FakeLeftover) ConfirmEmpty(ctx context.Context) error {
	if l.Alive() {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}
