package acceptance

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/boldfield/syndic/internal/candidate"
	"github.com/boldfield/syndic/internal/engine"
	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/tools"
	"github.com/boldfield/syndic/internal/transport/fake"
	"github.com/boldfield/syndic/internal/wire"
)

func init() {
	cover(v6AttachPara, "with the turn, attempt and every other identity field held fixed, changing only an attachment's content changes the candidate hash, and so does changing only its path, with no tools, with no change set, and in round 2", "TestV6AttachmentPolicy_CandidateBinding")
	cover(v6AttachPara, "two submits identical except that their attachments lists are in reverse order produce the same manifest hash and requests that present the attachments in the same order with the same bytes", "TestV6AttachmentPolicy_ReversedListCanonicalRendering")
	cover(v6AttachPara, "a submit refused at the policy step (a participant outside the egress destinations, or web with file content turned off) opens no file", "TestV6AttachmentPolicy_RefusalsBeforeAnyOpen")
	cover(v6AttachPara, "with the combination allowed, a web_fetch whose URL contains 16 bytes of an attachment is refused by the canary on the turn's first web call", "TestV6AttachmentPolicy_FirstWebCallCanary")
	cover(v6AttachPara, "after an attachment turn is admitted a tool-free submit under a preset with a participant outside the destinations is refused egress with route history, a refused attachment submit taints nothing, and a later turn's requests carry no attachment block", "TestV6AttachmentPolicy_HistoryTaint")
}

// v6apCandidateFixture is one run of a review turn whose attachments are the
// only thing a test varies: the roster, the author's replies and the
// reviewer's steps are the same in every run. The turn and attempt ids are
// the engine's, so the candidate hash is recomputed from the run's recorded
// identity with the attachments substituted, which holds every other identity
// field fixed.
type v6apCandidateFixture struct {
	roster   string
	author   []string
	reviewer []fake.Step
}

// v6apRun is what one run of the fixture recorded.
type v6apRun struct {
	manifest   string // the turn's attachments hash
	candidates []string
	identity   func(round int, atts []candidate.Attachment) candidate.Identity
	stored     []candidate.Attachment
}

// hash is the candidate hash of the round's recorded identity with atts.
func (r v6apRun) hash(t *testing.T, round int, atts []candidate.Attachment) string {
	t.Helper()
	got, err := candidate.Hash(r.identity(round, atts))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (f v6apCandidateFixture) run(t *testing.T, files map[string]string, paths ...string) v6apRun {
	t.Helper()
	dir := v6aWorkspace(t, files)
	h := enginetest.New(t, f.roster, map[string][]fake.Step{"author": revAuthor(f.author...), "reviewer": revAcks(f.reviewer...)})
	reply := v6aSubmit(t, h, v6aReq("s1", "review", dir, nil, paths...))
	row := v6aWaitEnd(t, h, reply.TurnID)
	if row.TerminalState != engine.StateApproved {
		t.Fatalf("turn ended %q %q; states %v", row.TerminalState, row.TerminalReason, h.TurnStates(reply.TurnID))
	}
	var attempts []string
	for _, ev := range h.Events() {
		if p, ok := ev.Payload.(*wire.EvAttemptBegun); ok && ev.TurnID == reply.TurnID && p.Participant == "author" {
			attempts = append(attempts, p.AttemptID)
		}
	}
	manifest := ""
	if mh := h.Engine.Hello().ManifestHash; mh != nil {
		manifest = *mh
	}
	r := v6apRun{manifest: row.AttachmentsHash}
	for _, a := range v6aAtts(t, h, reply.TurnID) {
		r.stored = append(r.stored, candidate.Attachment{Path: a.Path, ContentSHA256: a.SHA256, ContentLen: a.ByteLen})
	}
	r.identity = func(round int, atts []candidate.Attachment) candidate.Identity {
		return candidate.Identity{
			ManifestHash:    manifest,
			TurnID:          reply.TurnID,
			AuthorAttemptID: attempts[round],
			ContextHash:     reply.ContextHash,
			Round:           round,
			Content:         []byte(f.author[round]),
			Attachments:     atts,
		}
	}
	for _, c := range h.Adapters["reviewer"].Calls() {
		if c.Request.Envelope.Phase == "review" {
			r.candidates = append(r.candidates, c.Request.Envelope.CandidateHash)
		}
	}
	return r
}

func TestV6AttachmentPolicy_CandidateBinding(t *testing.T) {
	t.Parallel()
	approve := []fake.Step{snapApprove()}
	cases := []struct {
		name    string
		fixture v6apCandidateFixture
		rounds  int // review requests the fixture makes
	}{
		{"no tools", v6apCandidateFixture{v6aToolFree(), []string{revAnswer}, approve}, 1},
		// The author may read and write but changes nothing: no change set.
		{"no change set", v6apCandidateFixture{v6aRoster(), []string{revAnswer}, approve}, 1},
		{"round 2", v6apCandidateFixture{v6aToolFree(), []string{revAnswer, revRevised}, []fake.Step{
			revBlock0("b1", "e"),
			revV2(1, "approve", "", "", "b1 withdrawn"),
		}}, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := tc.fixture.run(t, map[string]string{"a.txt": "ONE\n"}, "a.txt")
			other := tc.fixture.run(t, map[string]string{"a.txt": "TWO\n"}, "a.txt")
			for name, r := range map[string]v6apRun{"base": base, "other": other} {
				if len(r.candidates) != tc.rounds || len(r.stored) != 1 {
					t.Fatalf("%s run: %d review requests and %d attachments, want %d and 1", name, len(r.candidates), len(r.stored), tc.rounds)
				}
			}
			for name, r := range map[string]v6apRun{"base": base, "other": other} {
				for round, got := range r.candidates {
					// The engine's hash is the identity with the stored
					// attachments, round by round.
					if want := r.hash(t, round, r.stored); got != want {
						t.Fatalf("%s run round %d: engine hash %s, identity with its attachments %s", name, round+1, got, want)
					}
					// Everything else held fixed, changing only the content or
					// only the path, or dropping the attachment, changes it.
					content, moved := r.stored[0], r.stored[0]
					content.ContentSHA256 = "00" + content.ContentSHA256[2:]
					moved.Path = "z-" + moved.Path
					for what, atts := range map[string][]candidate.Attachment{"content": {content}, "path": {moved}, "none": nil} {
						if got == r.hash(t, round, atts) {
							t.Fatalf("%s run round %d: hash %s ignores a change of the attachment's %s", name, round+1, got, what)
						}
					}
				}
			}
			// The two runs differ only in the attached bytes: the engine's
			// hashes and the manifests differ.
			for round := range base.candidates {
				if base.candidates[round] == other.candidates[round] {
					t.Fatalf("round %d: the same hash for different attached content", round+1)
				}
			}
			if base.manifest == other.manifest {
				t.Fatalf("manifest hash %s is the same for different content", base.manifest)
			}
		})
	}
}

// v6apManifest is the manifest hash of files, computed from the design's
// definition independently of the engine's stored value.
func v6apManifest(t *testing.T, files map[string]string) string {
	t.Helper()
	var atts []candidate.Attachment
	for path, body := range files {
		sum := sha256.Sum256([]byte(body))
		atts = append(atts, candidate.Attachment{Path: path, ContentSHA256: hex.EncodeToString(sum[:]), ContentLen: int64(len(body))})
	}
	hash, err := candidate.AttachmentManifestHash(atts)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func TestV6AttachmentPolicy_ReversedListCanonicalRendering(t *testing.T) {
	t.Parallel()
	files := map[string]string{"a.txt": "AAA\n", "b.txt": "BBB\n", "c.txt": "CCC\n"}
	type run struct {
		manifest   string
		candidates []string
		blocks     map[string]string // by role and phase
	}
	do := func(paths ...string) run {
		dir := v6aWorkspace(t, files)
		h := enginetest.New(t, v6aToolFree(), map[string][]fake.Step{
			"author":   revAuthor(revAnswer),
			"reviewer": revAcks(snapApprove()),
		})
		reply := v6aSubmit(t, h, v6aReq("s1", "review", dir, nil, paths...))
		row := v6aWaitEnd(t, h, reply.TurnID)
		if row.TerminalState != engine.StateApproved {
			t.Fatalf("turn ended %q %q", row.TerminalState, row.TerminalReason)
		}
		r := run{manifest: row.AttachmentsHash, blocks: map[string]string{}}
		for _, who := range []string{"author", "reviewer"} {
			for _, c := range h.Adapters[who].Calls() {
				if b := v6aBlock(c.Request); b != "" {
					r.blocks[who+"/"+c.Request.Envelope.Phase] = b
				}
				if who == "reviewer" && c.Request.Envelope.Phase == "review" {
					r.candidates = append(r.candidates, c.Request.Envelope.CandidateHash)
				}
			}
		}
		return r
	}
	forward := do("a.txt", "b.txt", "c.txt")
	reversed := do("c.txt", "b.txt", "a.txt")

	if want := v6apManifest(t, files); forward.manifest != want {
		t.Fatalf("manifest hash = %s, want %s from the design's definition", forward.manifest, want)
	}
	if forward.manifest != reversed.manifest {
		t.Fatalf("manifest hashes differ: %s and %s", forward.manifest, reversed.manifest)
	}
	if len(forward.blocks) != 2 || len(reversed.blocks) != 2 {
		t.Fatalf("blocks of forward %v, of reversed %v, want the author's and the reviewer's request in each", len(forward.blocks), len(reversed.blocks))
	}
	for key, block := range forward.blocks {
		if reversed.blocks[key] != block {
			t.Fatalf("%s: requests differ between the lists:\n%s\n---\n%s", key, block, reversed.blocks[key])
		}
		ia, ib, ic := strings.Index(block, "a.txt"), strings.Index(block, "b.txt"), strings.Index(block, "c.txt")
		if ia < 0 || ia >= ib || ib >= ic {
			t.Fatalf("%s: attachments are not in ascending path order (%d, %d, %d):\n%s", key, ia, ib, ic, block)
		}
		for _, body := range files {
			if !strings.Contains(block, body) {
				t.Fatalf("%s: block lacks %q", key, body)
			}
		}
	}
}

// v6apWebRoster adds a solo preset whose only tool is web to the egress
// roster (a reviewer on "lan", outside the destinations), and, when webOff,
// turns web with file content off.
func v6apWebRoster(t *testing.T, webOff bool) string {
	t.Helper()
	extra := "\n[presets.webonly]\nmode = \"solo\"\nauthor = \"author\"\nrequired_reviewers = []\ntools = [\"web\"]\n"
	if webOff {
		extra += "\n[tools]\nallow_web_with_read = false\n"
	}
	return egRoster(t, "", extra)
}

func v6apHarness(t *testing.T, roster string, opts ...enginetest.Option) *enginetest.Harness {
	t.Helper()
	return enginetest.New(t, roster, map[string][]fake.Step{
		"author":   {enginetest.Reply("a1"), enginetest.Reply("a2"), enginetest.Reply("a3"), enginetest.Reply("a4")},
		"reviewer": {snapApprove(), enginetest.Reply("ok"), enginetest.Reply("ok"), snapApprove(), enginetest.Reply("ok")},
	}, egOptions(opts...)...)
}

// The attachment named by these submits does not exist. A policy refusal is
// reached before any file is opened, so it is the refusal; a submit that
// opened the file first would be refused attachment not_found instead.
func TestV6AttachmentPolicy_RefusalsBeforeAnyOpen(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		roster      string
		preset      string
		participant string
		allowed     string // a preset of the same roster that passes policy
	}{
		{"destination", v6apWebRoster(t, false), "review", "reviewer", "plain"},
		{"web disabled", v6apWebRoster(t, true), "webonly", "author", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := v6apHarness(t, tc.roster)
			dir := t.TempDir()
			before := v6aCounts(t, h)
			_, err := h.Engine.Submit(v6aReq("s1", tc.preset, dir, nil, "missing.txt"))
			we := v6aWire(t, err)
			if we.Code != wire.ErrorCodeEgress || we.Participant == nil || *we.Participant != tc.participant || we.Route == nil || *we.Route != "attachment" {
				t.Fatalf("refusal = %+v, want egress, participant %q, route attachment (not an attachment refusal: the file must not have been opened)", we, tc.participant)
			}
			v6aWantCounts(t, h, before, "the policy refusal")
			if n := len(h.Adapters["author"].Calls()) + len(h.Adapters["reviewer"].Calls()); n != 0 {
				t.Fatalf("%d model calls after a refused submit", n)
			}

			// Controls: where policy passes, the same missing file is reached
			// and refused as a file, so the refusals above are owed to policy.
			control := tc.allowed
			if control == "" {
				// web disabled: the same preset with the combination allowed.
				h = v6apHarness(t, v6apWebRoster(t, false))
				control = tc.preset
			}
			_, err = h.Engine.Submit(v6aReq("s2", control, dir, nil, "missing.txt"))
			v6aWantAttachment(t, err, "missing.txt", "not_found")
		})
	}
}

// v6apNet is a controllable network: every lookup and dial is counted, and a
// dial reaches an httptest server that counts the requests it receives.
type v6apNet struct {
	mu      sync.Mutex
	lookups int
	dials   int
	hits    atomic.Int32
	server  *httptest.Server
}

func newV6apNet(t *testing.T) *v6apNet {
	t.Helper()
	n := &v6apNet{}
	n.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.hits.Add(1)
		_, _ = fmt.Fprint(w, "page")
	}))
	t.Cleanup(n.server.Close)
	return n
}

func (n *v6apNet) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	n.mu.Lock()
	n.lookups++
	n.mu.Unlock()
	return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
}

func (n *v6apNet) counts() (lookups, dials int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.lookups, n.dials
}

func (n *v6apNet) option() enginetest.Option {
	return enginetest.WithSearchNetwork(&tools.SearchNetwork{
		Resolver: n,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			n.mu.Lock()
			n.dials++
			n.mu.Unlock()
			var d net.Dialer
			return d.DialContext(ctx, network, n.server.Listener.Addr().String())
		},
		TLSConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // the test server's certificate is self-signed
	})
}

func TestV6AttachmentPolicy_FirstWebCallCanary(t *testing.T) {
	t.Parallel()
	// The attachment's bytes; the URL carries exactly 16 bytes of them.
	const body = "zq-attached-0123456789abcdef-qz\n"
	const leaked = "0123456789abcdef"
	if len(leaked) != 16 || !strings.Contains(body, leaked) {
		t.Fatal("fixture: the URL must carry 16 bytes of the attachment")
	}
	stub := newV6apNet(t)
	h := enginetest.New(t, v6apWebRoster(t, false), map[string][]fake.Step{
		"author": {
			// The turn's first web call, with no web call before it.
			snapStep(nil, snapCall("f1", tools.NameWebFetch, "url", "https://pub.test/?q="+leaked)),
			enginetest.Reply("final answer"),
		},
		"reviewer": {snapApprove()},
	}, egOptions(stub.option())...)
	dir := v6aWorkspace(t, map[string]string{"data.txt": body})
	reply := v6aSubmit(t, h, v6aReq("s1", "webonly", dir, nil, "data.txt"))
	row := v6aWaitEnd(t, h, reply.TurnID)
	if row.TerminalState != engine.StateSoloComplete {
		t.Fatalf("turn ended %q %q; states %v", row.TerminalState, row.TerminalReason, h.TurnStates(reply.TurnID))
	}
	if !row.WebFileAllowed {
		t.Fatalf("the turn record does not state that web and file content were combined: %+v", row)
	}
	res := snapResults(t, h, reply.TurnID, "author")
	if len(res) != 1 {
		t.Fatalf("author calls = %+v, want the one web_fetch", res)
	}
	snapWantError(t, res, "f1", tools.ErrCodeRefused)
	if r := res["f1"]; !strings.Contains(r.Body, tools.RuleCanary) {
		t.Fatalf("refusal text %q, want the canary rule named", r.Body)
	}
	if lookups, dials := stub.counts(); lookups != 0 || dials != 0 || stub.hits.Load() != 0 {
		t.Fatalf("lookups %d, dials %d, requests %d: a canary refusal sends nothing", lookups, dials, stub.hits.Load())
	}
	// The referee would have been put the call through the author's adapter;
	// only the tool step and the final answer were.
	if n := len(h.Adapters["author"].Calls()); n != 2 {
		t.Fatalf("author adapter calls = %d, want 2 (tool step, final answer): the refused call reached the referee", n)
	}
}

func TestV6AttachmentPolicy_HistoryTaint(t *testing.T) {
	t.Parallel()
	t.Run("admitted attachment turn taints later tool-free history", func(t *testing.T) {
		t.Parallel()
		h := v6apHarness(t, v6apWebRoster(t, false))
		dir := v6aWorkspace(t, map[string]string{"data.txt": "ATTACHED-CONTENT\n"})
		first := v6aSubmit(t, h, v6aReq("s1", "plain", dir, nil, "data.txt"))
		v6aWaitEnd(t, h, first.TurnID)
		if row, err := h.Store.GetTurn(first.TurnID); err != nil || !row.FileTainted {
			t.Fatalf("attachment turn: %+v, %v, want file_tainted", row, err)
		}
		conv := first.ConversationID
		before := v6aCounts(t, h)
		// Tool-free, no attachment, a participant outside the destinations.
		_, err := h.Engine.Submit(v6aReq("s2", "review", dir, &conv))
		we := v6aWire(t, err)
		if we.Code != wire.ErrorCodeEgress || we.Route == nil || *we.Route != "history" || we.Participant == nil || *we.Participant != "reviewer" {
			t.Fatalf("refusal = %+v, want egress, route history, participant reviewer", we)
		}
		v6aWantCounts(t, h, before, "the history refusal")
	})

	t.Run("a refused attachment submit does not taint", func(t *testing.T) {
		t.Parallel()
		h := v6apHarness(t, v6apWebRoster(t, false))
		dir := v6aWorkspace(t, map[string]string{"data.txt": "ATTACHED-CONTENT\n"})
		clean := v6aSubmit(t, h, v6aReq("s1", "plain", dir, nil))
		v6aWaitEnd(t, h, clean.TurnID)
		conv := clean.ConversationID
		before := v6aCounts(t, h)

		// Refused at the policy step: the reviewer is outside the destinations.
		_, err := h.Engine.Submit(v6aReq("s2", "review", dir, &conv, "data.txt"))
		egWantEgress(t, err, "reviewer", "attachment")
		// Refused at reading: the file is missing, after policy passed.
		_, err = h.Engine.Submit(v6aReq("s3", "plain", dir, &conv, "missing.txt"))
		v6aWantAttachment(t, err, "missing.txt", "not_found")
		v6aWantCounts(t, h, before, "the refused submits")

		// The same tool-free submit to the conversation is admitted: nothing
		// refused above left a taint for it to meet.
		next := v6aSubmit(t, h, v6aReq("s4", "review", dir, &conv))
		row := v6aWaitEnd(t, h, next.TurnID)
		if row.FileTainted {
			t.Fatalf("a turn after refused attachment submits is file_tainted: %+v", row)
		}
	})

	t.Run("a later turn carries no attachment block", func(t *testing.T) {
		t.Parallel()
		h := v6aSoloHarness(t, v6aToolFree(), enginetest.Reply("a1"), enginetest.Reply("a2"))
		dir := v6aWorkspace(t, map[string]string{"data.txt": "ATTACHED-CONTENT\n"})
		first := v6aSubmit(t, h, v6aReq("s1", "solo", dir, nil, "data.txt"))
		v6aWaitEnd(t, h, first.TurnID)
		firstCalls := len(h.Adapters["author"].Calls())
		if firstCalls == 0 || v6aBlock(h.Adapters["author"].Calls()[0].Request) == "" {
			t.Fatal("the attachment turn's request carries no attachment block")
		}
		conv := first.ConversationID
		second := v6aSubmit(t, h, v6aReq("s2", "solo", dir, &conv))
		v6aWaitEnd(t, h, second.TurnID)
		later := h.Adapters["author"].Calls()[firstCalls:]
		if len(later) == 0 {
			t.Fatal("the later turn made no request")
		}
		for i, c := range later {
			if b := v6aBlock(c.Request); b != "" {
				t.Fatalf("later request %d carries an attachment block: %q", i, b)
			}
			for _, m := range c.Request.Messages {
				if strings.Contains(m.Content, "ATTACHED-CONTENT") {
					t.Fatalf("later request %d carries the attachment bytes: %q", i, m.Content)
				}
			}
		}
	})
}
