package tui

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/boldfield/syndic/internal/wire"
)

// mergeAuthorTools is the account a turn keeps after at: the later one replaces
// the earlier. A record or event of an earlier round never replaces a later round's.
func mergeAuthorTools(have *wire.AuthorTools, at wire.AuthorTools) *wire.AuthorTools {
	if have != nil && at.Round < have.Round {
		return have
	}
	return &at
}

// applyAuthorTools folds an author_tools event into its turn.
func applyAuthorTools(s State, body []byte) State {
	var at wire.EvAuthorTools
	if json.Unmarshal(body, &at) != nil || at.TurnID == "" {
		return s
	}
	turns := copyMap(s.Turns)
	ti, ok := turns[at.TurnID]
	if !ok {
		ti = TurnInfo{ID: at.TurnID}
	}
	ti.AuthorTools = mergeAuthorTools(ti.AuthorTools, at)
	turns[at.TurnID] = ti
	s.Turns = turns
	return s
}

// accountListsFromBody reads the withdrawn and withheld lists from the canonical
// bytes of an account carried by account_ref (the block body without its figures).
func accountListsFromBody(data string) (withdrawn, withheld []wire.AuthorToolReason, ok bool) {
	lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "syndic-author-tools/") {
		return nil, nil, false
	}
	i := 1
	for _, header := range []string{"offered", "withdrawn", "withheld"} {
		if i >= len(lines) {
			return nil, nil, false
		}
		n, err := strconv.Atoi(strings.TrimPrefix(lines[i], header+" "))
		if err != nil || !strings.HasPrefix(lines[i], header+" ") || n < 0 || i+1+n > len(lines) {
			return nil, nil, false
		}
		for _, l := range lines[i+1 : i+1+n] {
			sp := strings.LastIndex(l, " ")
			if header == "offered" {
				continue
			}
			if sp < 0 {
				return nil, nil, false
			}
			r := wire.AuthorToolReason{Name: l[:sp], Reason: l[sp+1:]}
			if header == "withdrawn" {
				withdrawn = append(withdrawn, r)
			} else {
				withheld = append(withheld, r)
			}
		}
		i += 1 + n
	}
	return withdrawn, withheld, true
}

// groupedReasons is "<names> (<reason>)" groups: names sharing a reason joined
// by ", " in byte order, the groups joined by "; " in byte order of reason.
func groupedReasons(tools []wire.AuthorToolReason) string {
	by := map[string][]string{}
	for _, t := range tools {
		by[t.Reason] = append(by[t.Reason], t.Name)
	}
	reasons := make([]string, 0, len(by))
	for r := range by {
		reasons = append(reasons, r)
	}
	sort.Strings(reasons)
	groups := make([]string, 0, len(reasons))
	for _, r := range reasons {
		names := by[r]
		sort.Strings(names)
		groups = append(groups, strings.Join(names, ", ")+" ("+r+")")
	}
	return strings.Join(groups, "; ")
}

// authorToolsRef is the content ref a turn's account is carried by, if any.
func authorToolsRef(ti TurnInfo) string {
	if ti.AuthorTools == nil {
		return ""
	}
	return ti.AuthorTools.AccountRef
}

// authorToolsLines are the withheld and withdrawn lines of a turn, drawn from
// its account's line and lists alone, wrapped as the turn's prompt is. The
// withheld and withdrawn lines take the incomplete outcome line's style;
// nothing withheld takes the default style.
func authorToolsLines(ti TurnInfo, content *ContentCache, width int, plain bool) []string {
	at := ti.AuthorTools
	if at == nil {
		return nil
	}
	withdrawn, withheld := at.Withdrawn, at.Withheld
	if at.AccountRef != "" && content != nil {
		item := content.Get(at.AccountRef)
		withdrawn, withheld = nil, nil
		if item.Ready && item.Err == nil {
			if wd, wh, ok := accountListsFromBody(item.Data); ok {
				withdrawn, withheld = wd, wh
			}
		}
	}
	var lines []string
	draw := func(text string, styled bool) {
		var rows []string
		if width > 0 {
			rows, _ = promptLines(text, width)
		} else {
			rows = []string{contentPrefix + strings.ReplaceAll(ToSafeText([]byte(text)), "\n", "\n"+contentPrefix)}
		}
		for _, r := range rows {
			if styled && !plain {
				r = outcomeStyles[markIncomplete].Render(r)
			}
			lines = append(lines, r)
		}
	}
	switch at.Line {
	case "withheld":
		if len(withheld) > 0 {
			draw("withheld from "+at.Participant+": "+groupedReasons(withheld), true)
		}
	case "nothing_withheld":
		draw("nothing withheld from "+at.Participant, false)
	}
	if len(withdrawn) > 0 {
		draw("withdrawn from "+at.Participant+": "+groupedReasons(withdrawn), true)
	}
	return lines
}
