package session

// GroupViewCycleOrder is the order the TUI's view key steps through, and the
// full set of views Agents Docket offers.
//
// "Active on top" is not in it. That view splits an open group in two by
// session status, so a group's rows move every time a session starts or stops
// working. In Agents Docket a session's status never splits its group.
// GroupViewActiveTop and its code stay as upstream wrote them, so that merges
// from upstream stay small; the TUI picks a view only through NextGroupViewMode
// and RestoredGroupViewMode, and neither returns it.
var GroupViewCycleOrder = []GroupViewMode{GroupViewNormal, GroupViewPopulatedTop}

// NextGroupViewMode returns the view the view key switches to from mode.
func NextGroupViewMode(mode GroupViewMode) GroupViewMode {
	for i, m := range GroupViewCycleOrder {
		if m == mode {
			return GroupViewCycleOrder[(i+1)%len(GroupViewCycleOrder)]
		}
	}
	return GroupViewNormal
}

// RestoredGroupViewMode returns the view to show for a mode read from saved
// state: that mode when it is offered, GroupViewNormal otherwise. A list that
// an older build saved in "Active on top" therefore reopens whole.
func RestoredGroupViewMode(stored int) GroupViewMode {
	for _, m := range GroupViewCycleOrder {
		if int(m) == stored {
			return m
		}
	}
	return GroupViewNormal
}
