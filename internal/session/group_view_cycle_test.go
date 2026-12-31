package session

import (
	"slices"
	"testing"
)

// The view key must never reach "Active on top": it splits an open group in
// two by session status.
func TestNextGroupViewModeNeverSplitsByStatus(t *testing.T) {
	mode := GroupViewNormal
	var visited []GroupViewMode
	for range 4 {
		mode = NextGroupViewMode(mode)
		visited = append(visited, mode)
	}
	want := []GroupViewMode{GroupViewPopulatedTop, GroupViewNormal, GroupViewPopulatedTop, GroupViewNormal}
	if !slices.Equal(visited, want) {
		t.Fatalf("four presses from the normal view gave %v, want %v", visited, want)
	}
}

func TestNextGroupViewModeLeavesAnUnofferedView(t *testing.T) {
	for _, mode := range []GroupViewMode{GroupViewActiveTop, GroupViewMode(-1), GroupViewMode(99)} {
		if got := NextGroupViewMode(mode); got != GroupViewNormal {
			t.Errorf("NextGroupViewMode(%d) = %d, want the normal view", mode, got)
		}
	}
}

func TestRestoredGroupViewMode(t *testing.T) {
	for _, c := range []struct {
		name   string
		stored int
		want   GroupViewMode
	}{
		{"normal", int(GroupViewNormal), GroupViewNormal},
		{"active on top saved by an older build", int(GroupViewActiveTop), GroupViewNormal},
		{"populated on top", int(GroupViewPopulatedTop), GroupViewPopulatedTop},
		{"negative", -1, GroupViewNormal},
		{"past the last mode", GroupViewModeCount, GroupViewNormal},
		{"far out of range", 99, GroupViewNormal},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := RestoredGroupViewMode(c.stored); got != c.want {
				t.Fatalf("RestoredGroupViewMode(%d) = %d, want %d", c.stored, got, c.want)
			}
		})
	}
}
