package wire

import (
	"sort"
	"time"
)

// workspaceInstant parses an item's time; ok is false when it has none.
func workspaceInstant(item WorkspaceItem) (time.Time, bool) {
	if item.LastSubmittedAt == nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, *item.LastSubmittedAt)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// SortWorkspaces orders by last submission as an instant, latest first;
// entries with no time last; among equals by workspace as bytes, the null
// entry last. The command line and the TUI both list workspaces in this order.
func SortWorkspaces(items []WorkspaceItem) {
	sort.SliceStable(items, func(i, j int) bool {
		ti, oki := workspaceInstant(items[i])
		tj, okj := workspaceInstant(items[j])
		if oki != okj {
			return oki
		}
		if oki && !ti.Equal(tj) {
			return ti.After(tj)
		}
		wi, wj := items[i].Workspace, items[j].Workspace
		if (wi == nil) != (wj == nil) {
			return wj == nil
		}
		if wi == nil {
			return false
		}
		return *wi < *wj
	})
}
