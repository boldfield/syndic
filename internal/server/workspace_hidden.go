package server

import (
	"bytes"
	"encoding/json"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/boldfield/syndic/internal/wire"
)

// handleWorkspaceHidden answers workspace_hidden (v22 section 2). It is judged
// in this order, the first refusal being the answer: the request id; stopping;
// the workspace member; the hidden member; the size of the reply.
func (c *connection) handleWorkspaceHidden(frame wire.Frame) {
	if frame.ID == "" {
		c.sendError("", &wire.Error{Code: wire.ErrorCodeBadRequest})
		return
	}
	if err := c.server.engine.RefuseIfStopping(); err != nil {
		c.respond(frame.ID, "workspace_hidden", nil, err)
		return
	}
	workspace, ok := workspaceMember(frame.Body)
	if !ok {
		c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
		return
	}
	hiddenCount, hiddenValue, err := wire.FindMember(frame.Body, "hidden")
	value := string(bytes.TrimSpace(hiddenValue))
	if err != nil || hiddenCount != 1 || (value != "true" && value != "false") {
		c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeBadRequest})
		return
	}
	hidden := value == "true"
	if hook := c.server.afterWorkspaceHiddenChecks; hook != nil {
		hook(frame.ID)
	}

	change, err := c.server.store.ChangeWorkspaceHidden(workspace, hidden, func(changed int) bool {
		return replyFits(frame.ID, wire.WorkspaceHiddenReply{Workspace: workspace, Hidden: hidden, Changed: changed})
	})
	if err != nil {
		c.respond(frame.ID, "workspace_hidden", nil, err)
		return
	}
	if change.Declined {
		c.sendError(frame.ID, &wire.Error{Code: wire.ErrorCodeFrame})
		return
	}
	c.respond(frame.ID, "workspace_hidden", wire.WorkspaceHiddenReply{Workspace: workspace, Hidden: hidden, Changed: change.Changed}, nil)
}

// includeHiddenMember finds the body's include_hidden member from its own
// bytes: absent is false, one member holding JSON true or false is that value,
// and anything else (null, another value, or more than one member of the key)
// is not ok.
func includeHiddenMember(body []byte) (includeHidden, ok bool) {
	count, value, err := wire.FindMember(body, "include_hidden")
	if err != nil || count > 1 {
		return false, false
	}
	if count == 0 {
		return false, true
	}
	switch string(bytes.TrimSpace(value)) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

// workspaceMember finds the body's workspace member from its own bytes: exactly
// one member of that key, holding either null (a nil result) or a string that
// is not empty and decodes without loss. ok is false for anything else.
func workspaceMember(body []byte) (workspace *string, ok bool) {
	count, value, err := wire.FindMember(body, "workspace")
	if err != nil || count != 1 {
		return nil, false
	}
	value = bytes.TrimSpace(value)
	if string(value) == "null" {
		return nil, true
	}
	text, ok := decodeLossless(value)
	if !ok || text == "" {
		return nil, false
	}
	return &text, true
}

// decodeLossless decodes the JSON string literal raw, and reports false where
// the standard decoding would repair it: bytes that are not UTF-8, or an escape
// of half a surrogate pair.
func decodeLossless(raw []byte) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' || !utf8.Valid(raw) {
		return "", false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if i >= len(raw) || raw[i] != 'u' {
			continue
		}
		r, ok := hex4(raw, i+1)
		if !ok {
			return "", false
		}
		i += 4
		switch {
		case utf16.IsSurrogate(r) && r >= 0xdc00:
			return "", false
		case utf16.IsSurrogate(r):
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return "", false
			}
			low, ok := hex4(raw, i+3)
			if !ok || low < 0xdc00 || low > 0xdfff {
				return "", false
			}
			i += 6
		}
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return "", false
	}
	return text, true
}

func hex4(b []byte, i int) (rune, bool) {
	if i+4 > len(b) {
		return 0, false
	}
	var r rune
	for _, ch := range b[i : i+4] {
		switch {
		case ch >= '0' && ch <= '9':
			r = r<<4 | rune(ch-'0')
		case ch >= 'a' && ch <= 'f':
			r = r<<4 | rune(ch-'a'+10)
		case ch >= 'A' && ch <= 'F':
			r = r<<4 | rune(ch-'A'+10)
		default:
			return 0, false
		}
	}
	return r, true
}
