package ui

// A session's status never splits its group: a group is one list in its stored
// order whether its sessions are working or not. Upstream's "Active on top"
// view split each open group in two by session status; Agents Docket does not
// offer it. These tests drive the real view key,
// saved-state loader and list builder.

import (
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

// localRows names the local rows in screen order: G:<path> for a group
// header, S:<title> for a session and "--" for a view divider.
func localRows(h *Home) string {
	var out []string
	for _, it := range h.flatItems {
		switch it.Type {
		case session.ItemTypeGroup:
			out = append(out, "G:"+it.Path)
		case session.ItemTypeSession:
			out = append(out, "S:"+it.Session.Title)
		case session.ItemTypeDivider:
			out = append(out, "--")
		}
	}
	return strings.Join(out, " ")
}

// wholeTwoGroupRows is buildTwoGroupHome's list with every group whole.
const wholeTwoGroupRows = "G:alpha S:a1 S:a2 S:a3 G:beta S:b1 S:b2"

// wholeRemoteRows is activeTopFixture's remote section with every group whole.
const wholeRemoteRows = "H:remotes/box H:remotes/box/old S:e H:remotes/box/work S:a S:b S:c S:d"

// The views Agents Docket offers, spelled out so this file also compiles on a
// tree without the fix and fails there by its assertions.
var offeredGroupViews = []session.GroupViewMode{session.GroupViewNormal, session.GroupViewPopulatedTop}

func TestViewKeyKeepsEveryGroupWhole(t *testing.T) {
	home, _ := buildTwoGroupHome(t)
	setOnlySessionRunning(t, home, "a2")
	home.remoteSessionsMu.Lock()
	home.remoteSessions = map[string][]session.RemoteSessionInfo{"box": activeTopFixture()}
	home.remoteSessionsMu.Unlock()
	home.rebuildFlatItems()
	// The view key saves the view to the test profile that every NewHome
	// reads, so a failure part-way must not leave later tests in another view.
	t.Cleanup(func() {
		home.groupViewMode = session.GroupViewNormal
		home.saveUIState()
	})

	// Four presses go round upstream's three views and Agents Docket's two.
	for press := 1; press <= 4; press++ {
		home.handleMainKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
		if got := localRows(home); got != wholeTwoGroupRows {
			t.Fatalf("local rows after %d presses of the view key:\n got  %s\n want %s", press, got, wholeTwoGroupRows)
		}
		if got := strings.Join(remoteRows(home.flatItems), " "); got != wholeRemoteRows {
			t.Fatalf("remote rows after %d presses of the view key:\n got  %s\n want %s", press, got, wholeRemoteRows)
		}
	}
}

func TestGroupRowsIgnoreSessionStatus(t *testing.T) {
	for _, mode := range offeredGroupViews {
		t.Run(mode.Label(), func(t *testing.T) {
			home, _ := buildTwoGroupHome(t)
			home.groupViewMode = mode
			// "" leaves every session idle.
			for _, running := range []string{"a1", "a3", "b2", ""} {
				setOnlySessionRunning(t, home, running)
				home.rebuildFlatItems()
				if got := localRows(home); got != wholeTwoGroupRows {
					t.Fatalf("with %q running:\n got  %s\n want %s", running, got, wholeTwoGroupRows)
				}
			}
		})
	}
}

func TestRemoteGroupRowsIgnoreSessionStatus(t *testing.T) {
	for _, mode := range offeredGroupViews {
		t.Run(mode.Label(), func(t *testing.T) {
			h := newActiveTopRemoteHome(mode, session.ViewModeOptions{}, activeTopFixture(), nil)
			if got := strings.Join(remoteRows(h.flatItems), " "); got != wholeRemoteRows {
				t.Fatalf("remote rows:\n got  %s\n want %s", got, wholeRemoteRows)
			}
		})
	}
}

// A list that an older build saved in "Active on top" reopens whole, and the
// next save stores the normal view.
func TestSavedActiveOnTopViewReopensWhole(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	session.ClearUserConfigCache()
	t.Cleanup(session.ClearUserConfigCache)
	storage, err := session.NewStorageWithProfile("_saved_active_on_top")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { storage.Close() })
	if err := storage.GetDB().SetMeta("ui_state", `{"group_view_mode":1}`); err != nil {
		t.Fatal(err)
	}

	home, _ := buildTwoGroupHome(t)
	setOnlySessionRunning(t, home, "a2")
	home.storage = storage
	home.loadUIState()
	home.rebuildFlatItems()

	if home.groupViewMode != session.GroupViewNormal {
		t.Fatalf("restored view = %v, want the normal view", home.groupViewMode)
	}
	if got := localRows(home); got != wholeTwoGroupRows {
		t.Fatalf("rows after restoring a saved Active on top view:\n got  %s\n want %s", got, wholeTwoGroupRows)
	}

	if err := home.saveUIStateErr(); err != nil {
		t.Fatal(err)
	}
	raw, err := storage.GetDB().GetMeta("ui_state")
	if err != nil {
		t.Fatal(err)
	}
	var saved uiState
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		t.Fatalf("saved ui_state %q: %v", raw, err)
	}
	if saved.GroupViewMode != int(session.GroupViewNormal) {
		t.Fatalf("saved group_view_mode = %d, want the normal view", saved.GroupViewMode)
	}
}

// applyUIState is the second place saved state reaches the list.
func TestAppliedActiveOnTopViewStaysWhole(t *testing.T) {
	home, _ := buildTwoGroupHome(t)
	setOnlySessionRunning(t, home, "a2")
	home.applyUIState(uiState{GroupViewMode: int(session.GroupViewActiveTop)})
	home.rebuildFlatItems()

	if got := localRows(home); got != wholeTwoGroupRows {
		t.Fatalf("rows after applying a saved Active on top view:\n got  %s\n want %s", got, wholeTwoGroupRows)
	}
}
