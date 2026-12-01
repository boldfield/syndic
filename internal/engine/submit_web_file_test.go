package engine_test

import (
	"testing"

	"github.com/boldfield/syndic/internal/engine/enginetest"
	"github.com/boldfield/syndic/internal/transport"
	"github.com/boldfield/syndic/internal/transport/fake"
)

func webFileOf(t *testing.T, h *enginetest.Harness, turnID string) bool {
	t.Helper()
	row, err := h.Store.GetTurn(turnID)
	if err != nil {
		t.Fatal(err)
	}
	return row.WebFileAllowed
}

// The turn records, at admission, that web and file content were combined: an
// attachment under a preset that gives a participant web, with no read or
// write role. An attachment without web, and web without an attachment, do not.
func TestSubmitRecordsWebFileCombination(t *testing.T) {
	roster := attachRoster(t) + `
[presets.webonly]
mode = "solo"
author = "author"
required_reviewers = []
tools = ["web"]
allow_web_with_read = true
`
	h := enginetest.New(t, roster, map[string][]fake.Step{
		"author": {enginetest.Reply("a1"), enginetest.Reply("a2"), enginetest.Reply("a3")},
	},
		enginetest.WithToolCalls("author", transport.TriYes),
		enginetest.WithToolCalls("reviewer", transport.TriYes),
		enginetest.WithModelToolCalls("local", "refmodel", transport.TriYes),
		enginetest.WithModelToolCalls("lan", "refmodel", transport.TriYes))
	dir := workspaceWith(t, map[string]string{"data.txt": "hello"})

	web := submitSolo(t, h, attachReq("s1", "webonly", dir, nil, "data.txt"))
	if !webFileOf(t, h, web.TurnID) {
		t.Fatal("attachment under a web-only preset not recorded as web + file content")
	}
	plain := submitSolo(t, h, attachReq("s2", "solo", dir, nil, "data.txt"))
	if webFileOf(t, h, plain.TurnID) {
		t.Fatal("attachment without web recorded as web + file content")
	}
	conv := web.ConversationID
	bare := submitSolo(t, h, presetIn("s3", "webonly", &conv))
	if webFileOf(t, h, bare.TurnID) {
		t.Fatal("web turn without attachments recorded as web + file content")
	}
	// The record is the admission's: FindSubmission and the stored row agree.
	if row, found, err := h.Store.FindSubmission("s1"); err != nil || !found || !row.WebFileAllowed {
		t.Fatalf("FindSubmission = %+v, %v, %v", row, found, err)
	}
}
