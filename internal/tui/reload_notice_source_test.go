package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/boldfield/syndic/internal/wire"
	tea "github.com/charmbracelet/bubbletea"
)

// Round 6, both reviewers and the operator's note: whether an item has changed
// since a notice was received is read from the item's source key, never from
// its rendering (chat_source.go). These tests draw the chat through App.Update
// and App.View on the fake engine, and none sleeps.

// refuseWith makes the fake engine refuse /reload with the lines given.
func (r *reloadRig) refuseWith(lines []string) {
	r.t.Helper()
	r.eng.set(func(e *reloadEngine) { e.reloadErr = &wire.Error{Code: wire.ErrorCodeRosterInvalid, Refusals: lines} })
}

// colourAt gives the rig a terminal that renders Markdown, at the size given:
// colour on, and the size at or above the plain threshold of 80 by 24.
func (r *reloadRig) colourAt(w, h int) {
	r.t.Helper()
	r.app.terminalCapabilities.Color = true
	r.app.Update(resizeMsg(w, h))
}

// itemEnd is the characters the chat draws of the item now.
func itemEnd(a *App, item string) int {
	end := 0
	for _, r := range a.layoutChat().rows {
		if r.Item == item && r.End > end {
			end = r.End
		}
	}
	return end
}

// Sol, round 6: an approved turn's candidate is still being fetched, and is
// drawn as the 8-character "loading…". The refusal arrives; then the content
// arrives, and it is 8 characters too. The item's rows hold as many
// characters as before, but its source changed: the loaded answer stands
// after the notice, whole, and a chat at the bottom shows it.
func TestReloadNoticeStandsBeforeAnAnswerLoadedToTheSameLength(t *testing.T) {
	r := newReloadRig(t)
	r.refuseWith(refusalLines(64))
	r.connect()
	addTurn(r.app, "t1", 1, "approved", "the question", "placeholder")
	delete(r.app.content.data, "candidate:cand-t1") // the candidate's content is still being fetched
	r.app.chatLaidOut, r.app.chatKeptValid = false, false
	if v := r.app.View(); !strings.Contains(v, "loading…") {
		t.Fatalf("the answer is not loading:\n%s", v)
	}
	r.dispatch("/reload")
	wantBodyOrder(t, chatBody(r.app), "the question", "approved by", "loading…", reloadRefusedHeadline, "refusal 63", "refusal 00")
	if v := r.app.View(); !strings.Contains(v, "refusal 00:") {
		t.Fatalf("the refusal is not shown:\n%s", v)
	}
	before := itemEnd(r.app, "t1/answer")

	r.app.Update(contentMsg{ref: "candidate:cand-t1", data: "complete"})
	if after := itemEnd(r.app, "t1/answer"); after != before {
		t.Fatalf("premise: the loaded answer holds %d characters and the placeholder held %d; the case needs them equal", after, before)
	}
	body := chatBody(r.app)
	wantBodyOrder(t, body, "the question", "approved by", reloadRefusedHeadline, "refusal 63", "refusal 00", "complete")
	if strings.Contains(body, "loading…") {
		t.Fatalf("the placeholder outlived the answer:\n%s", body)
	}
	l := r.app.layoutChat()
	wantWhole(t, l.rows, "t1/answer")
	if v := r.app.View(); !strings.Contains(v, "complete") || !l.bottom {
		t.Fatalf("a chat at the bottom does not show the loaded answer:\n%s", v)
	}
}

// markdownTable is a Markdown table of 60 body rows with long cells. Rendered,
// its cells are padded and wrapped to the width, so its rows hold other
// characters at 80 columns than at 100 (v6 addendum 5, section 3).
func markdownTable() string {
	var b strings.Builder
	b.WriteString("| left column with a long heading | right column with another long heading |\n")
	b.WriteString("| --- | --- |\n")
	for i := range 60 {
		fmt.Fprintf(&b, "| table row %02d has a long cell of text that pads the column out | and a second long cell of text in row %02d |\n", i, i)
	}
	return b.String()
}

// tableThenRefusal is a chat of one approved turn whose answer is a long
// Markdown table, rendered in colour at 100 by 40, with /reload refused with
// 64 lines and the refusal shown at the bottom.
func tableThenRefusal(t *testing.T) *reloadRig {
	t.Helper()
	r := newReloadRig(t)
	r.colourAt(100, 40)
	r.refuseWith(refusalLines(64))
	r.connect()
	addTurn(r.app, "t1", 1, "approved", "the question", markdownTable())
	if body := chatBody(r.app); !strings.Contains(body, "table row 59") || strings.Contains(body, "| --- |") {
		t.Fatalf("the table is not rendered:\n%s", body)
	}
	r.dispatch("/reload")
	wantBodyOrder(t, chatBody(r.app), "the question", "table row 00", "table row 59", reloadRefusedHeadline, "refusal 63", "refusal 00")
	if v := r.app.View(); !strings.Contains(v, "refusal 00:") {
		t.Fatalf("the refusal is not shown:\n%s", v)
	}
	return r
}

// resizeTable takes the rig to 80 by 40, still in colour, and checks the
// premise of the case: the table's rows hold other characters than at 100.
func resizeTable(t *testing.T, r *reloadRig) {
	t.Helper()
	wide := itemEnd(r.app, "t1/answer")
	r.app.Update(resizeMsg(80, 40))
	if narrow := itemEnd(r.app, "t1/answer"); narrow == wide {
		t.Fatalf("premise: the table holds %d characters at 80 columns as at 100; the resize changes nothing the old measure read", wide)
	}
}

// Sol, round 6: the table is resized from 100 to 80 columns while the chat
// follows at the bottom, with no engine event and no content reply. The
// table's padding changed, its source did not: the notice does not move, and
// the view still ends on the last refusal line.
func TestReloadNoticeKeepsItsPlaceWhenATableIsResizedWhileFollowing(t *testing.T) {
	r := tableThenRefusal(t)
	resizeTable(t, r)
	wantBodyOrder(t, chatBody(r.app), "the question", "table row 00", "table row 59", reloadRefusedHeadline, "refusal 63", "refusal 00")
	l := r.app.layoutChat()
	if !l.bottom || l.count != 0 {
		t.Fatalf("after the resize: bottom %t, count %d", l.bottom, l.count)
	}
	v := r.app.View()
	if !strings.Contains(v, "refusal 00:") || strings.Contains(v, "table row") {
		t.Fatalf("after the resize the view does not end on the last refusal line:\n%s", v)
	}
	// And back: the order is still the same.
	r.app.Update(resizeMsg(100, 40))
	wantBodyOrder(t, chatBody(r.app), "the question", "table row 59", reloadRefusedHeadline, "refusal 00")
	if v := r.app.View(); !strings.Contains(v, "refusal 00:") {
		t.Fatalf("after resizing back the view does not end on the last refusal line:\n%s", v)
	}
}

// Sol, round 6: the same resize with the chat away from the bottom, after
// Home. Nothing arrived, so the count of new rows stays 0, and the order of
// the chat is unchanged.
func TestReloadNoticeKeepsItsPlaceWhenATableIsResizedWhileAway(t *testing.T) {
	r := tableThenRefusal(t)
	r.app.workDir = "/ws" // so the conversation line has room for a count
	press(r.app, tea.KeyMsg{Type: tea.KeyHome})
	if l := r.app.layoutChat(); l.bottom || l.count != 0 || strings.Contains(conversationLine(r.app), "new lines") {
		t.Fatalf("after Home: bottom %t, count %d, line %q", l.bottom, l.count, conversationLine(r.app))
	}
	resizeTable(t, r)
	l := r.app.layoutChat()
	if l.bottom || l.count != 0 || l.first != 0 {
		t.Fatalf("after the resize: bottom %t, count %d, first %d; want away at the first row with no new rows", l.bottom, l.count, l.first)
	}
	if line := conversationLine(r.app); strings.Contains(line, "new lines") {
		t.Fatalf("the conversation line counts rows that did not arrive: %q", line)
	}
	wantBodyOrder(t, strings.Join(l.lines, "\n"), "the question", "table row 00", "table row 59", reloadRefusedHeadline, "refusal 63", "refusal 00")
	// A refusal that then arrives is new: its 65 rows, and it stands last.
	r.dispatch("/reload")
	l = r.app.layoutChat()
	if l.count != 65 || l.first != 0 {
		t.Fatalf("after a second refusal the count is %d and the first row %d, want 65 new rows from the first row", l.count, l.first)
	}
	body := strings.Join(l.lines, "\n")
	wantBodyOrder(t, body, "table row 59", reloadRefusedHeadline, "refusal 00")
	if n, last := strings.Count(body, reloadRefusedHeadline), l.lines[len(l.lines)-1]; n != 2 || !strings.Contains(last, "refusal 00") {
		t.Fatalf("after a second refusal the chat has %d notices and ends on %q, want 2 ending on the last refusal line", n, last)
	}
}

// markdownThenRefusal is a chat of two approved turns, the first with a
// Markdown heading and bold words, rendered in colour at 100 by 40, then a
// one-line refusal. It returns the chat's order as it stands.
func markdownThenRefusal(t *testing.T) (*reloadRig, []string) {
	t.Helper()
	r := newReloadRig(t)
	r.colourAt(100, 40)
	r.refuseWith([]string{"the refusal line"})
	r.connect()
	addTurn(r.app, "t1", 1, "approved", "first question", "# Heading\n\nfirst answer with **bold** words")
	addTurn(r.app, "t2", 2, "approved", "second question", "second answer")
	if body := chatBody(r.app); strings.Contains(body, "**bold**") {
		t.Fatalf("Markdown is not rendered:\n%s", body)
	}
	r.dispatch("/reload")
	order := []string{"first question", "Heading", "first answer with", "second question", "second answer", reloadRefusedHeadline, "the refusal line"}
	wantBodyOrder(t, chatBody(r.app), order...)
	return r, order
}

// Opus, round 6: /raw on and then /raw off after a refusal. Markdown off
// changes how the first answer is drawn, not what it is: the notice keeps its
// place after the second turn in both modes.
func TestReloadNoticeKeepsItsPlaceAcrossRawMode(t *testing.T) {
	r, order := markdownThenRefusal(t)
	r.dispatch("/raw on")
	r.app.chatLaidOut, r.app.chatKeptValid = false, false
	body := chatBody(r.app)
	if !strings.Contains(body, "**bold**") {
		t.Fatalf("premise: /raw on did not change the rendering:\n%s", body)
	}
	wantBodyOrder(t, body, "first question", "# Heading", "first answer with **bold**", "second question", "second answer", reloadRefusedHeadline, "the refusal line")
	r.dispatch("/raw off")
	r.app.chatLaidOut, r.app.chatKeptValid = false, false
	body = chatBody(r.app)
	if strings.Contains(body, "**bold**") {
		t.Fatalf("premise: /raw off did not restore the rendering:\n%s", body)
	}
	wantBodyOrder(t, body, order...)
	if v := r.app.View(); !strings.Contains(v, "the refusal line") {
		t.Fatalf("the chat at the bottom does not end on the refusal:\n%s", v)
	}
}

// Opus, round 6: a resize to 70 columns, under the plain threshold of 80,
// turns Markdown off; back at 100 it is on again. Neither move changes any
// item's source, so the notice keeps its place after the second turn.
func TestReloadNoticeKeepsItsPlaceAcrossThePlainThreshold(t *testing.T) {
	r, order := markdownThenRefusal(t)
	r.app.Update(resizeMsg(70, 40))
	body := chatBody(r.app)
	if !strings.Contains(body, "**bold**") {
		t.Fatalf("premise: the chat at 70 columns is not plain:\n%s", body)
	}
	wantBodyOrder(t, body, "first question", "# Heading", "first answer with **bold**", "second question", "second answer", reloadRefusedHeadline, "the refusal line")
	r.app.Update(resizeMsg(100, 40))
	body = chatBody(r.app)
	if strings.Contains(body, "**bold**") {
		t.Fatalf("premise: the chat at 100 columns is still plain:\n%s", body)
	}
	wantBodyOrder(t, body, order...)
	if v := r.app.View(); !strings.Contains(v, "the refusal line") {
		t.Fatalf("the chat at the bottom does not end on the refusal:\n%s", v)
	}
}
