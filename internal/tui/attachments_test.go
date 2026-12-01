package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/boldfield/syndic/internal/wire"
)

const attachHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func attachRecord(path string, n int64, hash string) wire.AttachmentRecord {
	return wire.AttachmentRecord{Path: path, SHA256: hash, ByteLen: n, Ref: "content:" + hash}
}

// attachApp is a chat app holding one turn admitted with the attachments.
func attachApp(t *testing.T, web bool, atts ...wire.AttachmentRecord) *App {
	t.Helper()
	a := chatApp(t)
	addTurn(a, "t1", 1, "approved", "look at these", "the answer")
	ti := a.state.Turns["t1"]
	ti.Attachments, ti.WebFileAllowed = atts, web
	a.state.Turns["t1"] = ti
	return a
}

func TestChatShowsAdmittedAttachmentRecord(t *testing.T) {
	a := attachApp(t, false, attachRecord("docs/a.txt", 1536, attachHash))
	chat := renderChat(a.state, a.chatIn())
	want := "  attachment docs/a.txt 1.5 KB 0123456"
	if !strings.Contains(chat, want+"\n") {
		t.Fatalf("chat lacks %q:\n%s", want, chat)
	}
	if strings.Contains(chat, webFileNote) {
		t.Fatalf("web + file content shown for a turn without the combination:\n%s", chat)
	}
	// The line follows the input and precedes the answer.
	in, att, ans := strings.Index(chat, "› look at these"), strings.Index(chat, want), strings.Index(chat, "the answer")
	if !(in >= 0 && in < att && att < ans) {
		t.Fatalf("order input %d, attachment %d, answer %d:\n%s", in, att, ans, chat)
	}
}

func TestChatWebFileDisclosureComesFromTheTurnRecord(t *testing.T) {
	// No participants are known: the line cannot come from the live roster.
	a := attachApp(t, true, attachRecord("a.txt", 5, attachHash))
	if !strings.Contains(renderChat(a.state, a.chatIn()), "attachment a.txt 5 B 0123456 "+webFileNote) {
		t.Fatalf("disclosure missing:\n%s", renderChat(a.state, a.chatIn()))
	}
}

func TestMergeTurnKeepsWebFileAcrossOrderAndRoster(t *testing.T) {
	reply := func() *wire.TurnReply {
		return &wire.TurnReply{State: "approved", Preset: "p", Attachments: []wire.AttachmentRecord{attachRecord("a.txt", 5, attachHash)}, WebFileAllowed: true}
	}
	participants := map[string]ParticipantInfo{"author": {ID: "author"}}
	turnFirst := MergeTurn(State{Turns: map[string]TurnInfo{}}, "t1", reply(), chatNow)
	turnFirst.Participants = participants
	partsFirst := State{Turns: map[string]TurnInfo{}, Participants: participants}
	partsFirst = MergeTurn(partsFirst, "t1", reply(), chatNow)
	for name, s := range map[string]State{"turn first": turnFirst, "participants first": partsFirst} {
		ti := s.Turns["t1"]
		if !ti.WebFileAllowed || len(ti.Attachments) != 1 {
			t.Errorf("%s: %+v", name, ti)
		}
	}
	// A later record that carries only one of the two fixed facts keeps the other.
	s := MergeTurn(turnFirst, "t1", &wire.TurnReply{State: "approved", WebFileAllowed: true}, chatNow)
	if len(s.Turns["t1"].Attachments) != 1 {
		t.Error("a flag-only reply cleared the attachments")
	}
	s = MergeTurn(turnFirst, "t1", &wire.TurnReply{State: "approved", Attachments: reply().Attachments}, chatNow)
	if !s.Turns["t1"].WebFileAllowed {
		t.Error("an attachments-only reply cleared the disclosure")
	}
}

func TestChatAttachmentLinesWrapAtNarrowWidth(t *testing.T) {
	long := strings.Repeat("deep/", 24) + "file.txt"
	a := attachApp(t, true, attachRecord(long, 2048, attachHash))
	a.width = 80
	in := a.chatIn()
	in.width = 80
	lines, _ := chatLines(a.state, in)
	var joined string
	for _, l := range lines {
		if w := len([]rune(l)); w > 80 {
			t.Errorf("line of %d cells: %q", w, l)
		}
		joined += strings.TrimPrefix(l, contentPrefix)
	}
	for _, want := range []string{"2.0 KB", "0123456", webFileNote} {
		if !strings.Contains(strings.ReplaceAll(joined, " ", ""), strings.ReplaceAll(want, " ", "")) {
			t.Errorf("%q lost in wrapping:\n%s", want, strings.Join(lines, "\n"))
		}
	}
}

// hostile carries ESC, CR, a bidi override, an invalid byte and a C1 control.
const attachHostile = "a\x1b[2J\rb\u202ec\xffd\u009be"

func TestAttachmentControlsCannotEscapeChatOrTranscript(t *testing.T) {
	hash := "ab\x1b[31m" + attachHash
	rec := wire.AttachmentRecord{Path: attachHostile, SHA256: hash, ByteLen: 3, Ref: "content:x"}
	for _, raw := range []bool{false, true} {
		a := attachApp(t, true, rec)
		a.rawMode = raw
		a.content.Store("content:x", "body "+attachHostile+"\n", nil)
		assertSafeRunes(t, "chat", renderChat(a.state, a.chatIn()))
		a.tTurn = "t1"
		a.tItems = []wire.TranscriptItem{{Ref: "msg:m1", ByteLen: 0}}
		for _, l := range transcriptLines(a.state, "t1", a.transcriptIn(), 60) {
			assertSafeRunes(t, "transcript", l)
		}
		for _, l := range strings.Split(a.View(), "\n") {
			assertSafeRunes(t, "view", l)
		}
	}
	if got := renderChat(attachApp(t, false, rec).state, chatInput{width: 200, answer: func(string) answerInput { return answerInput{} }}); !strings.Contains(got, `\x1b[31m`) {
		t.Errorf("control in the hash not made visible:\n%s", got)
	}
}

func transcriptWith(a *App, width int) string {
	a.tTurn = "t1"
	a.tItems = []wire.TranscriptItem{{Ref: "msg:m1"}}
	return strings.Join(transcriptLines(a.state, "t1", a.transcriptIn(), width), "\n")
}

func TestTranscriptShowsAdmittedContentAndDisclosure(t *testing.T) {
	a := attachApp(t, true, attachRecord("a.txt", 11, attachHash))
	if out := transcriptWith(a, 80); !strings.Contains(out, "(loading…)") {
		t.Fatalf("no loading state:\n%s", out)
	}
	if refs := transcriptRefs(a.state, "t1", a.tItems); len(refs) != 1 || refs[0] != "content:"+attachHash {
		t.Fatalf("refs = %v", refs)
	}
	a.content.Store("content:"+attachHash, "hello\x1b[0m world", nil)
	out := transcriptWith(a, 80)
	for _, want := range []string{"attachments:", "  a.txt (11 B, 0123456)", `  hello\x1b[0m world`, "  " + webFileNote} {
		if !strings.Contains(out, want) {
			t.Errorf("transcript lacks %q:\n%s", want, out)
		}
	}
	// Without the combination the transcript does not state it.
	a = attachApp(t, false, attachRecord("a.txt", 11, attachHash))
	a.content.Store("content:"+attachHash, "hello", nil)
	if out := transcriptWith(a, 80); strings.Contains(out, webFileNote) || !strings.Contains(out, "hello") {
		t.Errorf("transcript without the combination:\n%s", out)
	}
	// A failed fetch and a record without a ref both settle.
	a.content.Store("content:"+attachHash, "", errors.New("boom"))
	if out := transcriptWith(a, 80); !strings.Contains(out, "(could not load: boom)") {
		t.Errorf("error not shown:\n%s", out)
	}
	a = attachApp(t, false, wire.AttachmentRecord{Path: "a.txt", SHA256: attachHash, ByteLen: 1})
	if out := transcriptWith(a, 80); !strings.Contains(out, "(no content)") || len(transcriptRefs(a.state, "t1", a.tItems)) != 0 {
		t.Errorf("empty ref:\n%s", out)
	}
}

func TestTranscriptAttachmentHeaderWrapsToWidth(t *testing.T) {
	long := strings.Repeat("deep/", 24) + "file.txt"
	a := attachApp(t, true, attachRecord(long, 11, attachHash))
	a.content.Store("content:"+attachHash, strings.Repeat("x", 300), nil)
	out := transcriptWith(a, 80)
	for _, l := range strings.Split(out, "\n") {
		if w := len([]rune(l)); w > 80 {
			t.Errorf("line of %d cells: %q", w, l)
		}
	}
	if !strings.Contains(strings.ReplaceAll(out, "\n  ", ""), "(11 B, 0123456)") {
		t.Errorf("size and hash lost:\n%s", out)
	}
}

func TestAttachmentsRenderInPlainAndCrowdedLayouts(t *testing.T) {
	var atts []wire.AttachmentRecord
	for _, p := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		atts = append(atts, attachRecord(p+".txt", 10, attachHash))
	}
	for _, color := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		a := NewApp(ctx, "", WithTerminalCapabilities(TerminalCapabilities{Color: color, AltScreen: color}))
		a.now = func() time.Time { return chatNow }
		a.width, a.height = 80, 24
		a.state.ConnState = ConnStateConnected
		a.state.Status = &wire.StatusReply{DefaultPreset: "review"}
		addTurn(a, "t1", 1, "approved", "look", "the answer")
		ti := a.state.Turns["t1"]
		ti.Attachments, ti.WebFileAllowed = atts, true
		a.state.Turns["t1"] = ti
		v := a.View()
		assertFits(t, "attachments", v, 80, 24)
		lines := strings.Split(v, "\n")
		if !strings.Contains(lines[len(lines)-1], "tab: switch") {
			t.Errorf("color=%v: status line not last: %q", color, lines[len(lines)-1])
		}
		if color == false && sgrSeq.MatchString(v) {
			t.Errorf("colour in a plain view")
		}
		cancel()
	}
}
