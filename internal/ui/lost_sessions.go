package ui

import (
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/asheshgoplani/agent-deck/internal/fleet"
	"github.com/asheshgoplani/agent-deck/internal/session"
)

// lostSessionsNoticeTime is how long the notice stays on screen.
const lostSessionsNoticeTime = 5 * time.Minute

// lostSessionsMsg is the result of one check: how many sessions show an error,
// and how many of all sessions lost their terminals together.
type lostSessionsMsg struct{ failed, lost int }

// assessFleet only reads: it asks tmux which sessions exist. A variable so that
// tests need no tmux.
var assessFleet = func(instances []*session.Instance) fleet.Assessment {
	return fleet.NewDetector().Assess(instances)
}

// lostSessionsCmd checks whether many sessions lost their terminals together, as
// when tmux crashes. It asks tmux only when more sessions show an error than at
// the last check, so sessions that stay down cost nothing.
func (h *Home) lostSessionsCmd(instances []*session.Instance) tea.Cmd {
	before := h.failedSessions
	return func() tea.Msg {
		var msg lostSessionsMsg
		for _, inst := range instances {
			if inst.GetStatusThreadSafe() == session.StatusError {
				msg.failed++
			}
		}
		if msg.failed > before && msg.failed >= fleet.DefaultMinDead {
			if as := assessFleet(instances); as.MassDeath {
				msg.lost = as.Down
			}
		}
		return msg
	}
}

// showLostSessions tells the user how to bring the sessions back, once for each
// loss. Agent Deck does not restart them by itself, because every restart opens
// an agent.
func (h *Home) showLostSessions(msg lostSessionsMsg) tea.Cmd {
	if msg.failed < h.failedSessions {
		h.lostSessions = min(h.lostSessions, msg.failed) // some are back
	}
	h.failedSessions = msg.failed
	if msg.lost < h.lostSessions+fleet.DefaultMinDead {
		return nil
	}
	h.lostSessions = msg.lost
	command := "agent-deck fleet recover --yes"
	if h.profile != "" && h.profile != session.DefaultProfile {
		command = "agent-deck -p " + h.profile + " fleet recover --yes"
	}
	return h.showNotice(fmt.Sprintf("%d terminals were lost. Reopen them: %s", msg.lost, command), lostSessionsNoticeTime)
}

// showNotice puts text in the banner for a while.
func (h *Home) showNotice(text string, duration time.Duration) tea.Cmd {
	h.maintenanceMsg = text
	h.maintenanceMsgTime = time.Now()
	// The banner takes a row from the embedded pane.
	h.syncEmbeddedTerminalGeometry()
	return tea.Tick(duration, func(time.Time) tea.Msg { return clearMaintenanceMsg{text: text} })
}
