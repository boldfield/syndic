package tui

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
)

// An item of the chat has a source key: a key of the values the item is built
// from, and of nothing it is drawn with. The turn's record, the bytes of a body
// the item shows, the attempts, verdicts and tool calls it reads, the block or
// the budget figures it states: all of these are its source. The width and
// height, plain mode, /raw on or off, the colour profile, the table padding and
// the spinner's frame are not, and never enter the key. Two renderings of one
// item at different widths or in different modes have the same key, and an
// item whose text was replaced in place under the same id, a loaded answer for
// "loading…", has a different key even when the new text is as long as the old.
//
// The key is what an engine notice records of each drawn item when it is
// received, and what tells an item "changed since receipt" from one that is
// not (engineNotice, placeNotices). It is computed where the item is built, in
// turnRows and answerItems, from the values that are to hand there, so it
// cannot drift from what the item shows.

// sourceKey is the key of the values given, in order. The values are encoded
// as JSON and hashed, so a key is short whatever a body's size; what matters
// is only whether two keys are equal. Every value an item reads is encodable;
// one that is not keys the item on the error, which is as stable as the value.
func sourceKey(parts ...any) string {
	b, err := json.Marshal(parts)
	if err != nil {
		return "unencodable: " + err.Error()
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// bodySource is what an item built from the body behind a content ref reads
// of it: the ref, the bytes, the error and whether the fetch completed, which
// is what bodyRaw draws from. It has no body when the cache is nil.
func bodySource(cc *ContentCache, ref string) []any {
	if cc == nil || ref == "" {
		return []any{ref}
	}
	item := cc.Get(ref)
	errText := ""
	if item.Err != nil {
		errText = item.Err.Error()
	}
	return []any{ref, item.Data, errText, item.Err != nil, item.Ready}
}

// turnAttempts are the attempts of the turn, by id, as the progress line and
// the outcome read them.
func turnAttempts(s State, turnID string) []AttemptInfo {
	var out []AttemptInfo
	for _, ai := range s.Attempts {
		if ai.TurnID == turnID {
			out = append(out, ai)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
