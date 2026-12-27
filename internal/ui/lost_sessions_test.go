package ui

import (
	"fmt"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/assert"

	"github.com/asheshgoplani/agent-deck/internal/fleet"
	"github.com/asheshgoplani/agent-deck/internal/session"
)

func TestLostSessionsNotice(t *testing.T) {
	previous := assessFleet
	t.Cleanup(func() { assessFleet = previous })
	checks := 0
	assessment := fleet.Assessment{}
	assessFleet = func([]*session.Instance) fleet.Assessment { checks++; return assessment }
	home := NewHome()
	home.profile = session.DefaultProfile
	// check returns the notice after a check that finds failed sessions, of which
	// tmux reports lost ones gone.
	check := func(failed, lost int) string {
		var instances []*session.Instance
		for n := range failed {
			instances = append(instances, &session.Instance{ID: fmt.Sprint("s", n), Status: session.StatusError})
		}
		assessment = fleet.Assessment{Down: lost, MassDeath: lost >= fleet.DefaultMinDead}
		home.maintenanceMsg = ""
		home.Update(home.lostSessionsCmd(instances)())
		return home.maintenanceMsg
	}

	assert.Empty(t, check(1, 1), "one failed session")
	assert.Zero(t, checks, "too few to ask tmux")
	notice := check(167, 167)
	assert.Equal(t, "167 terminals were lost. Reopen them: agent-deck fleet recover --yes", notice)
	assert.LessOrEqual(t, lipgloss.Width(" "+notice+" "), 80, "the command must fit an ordinary terminal")
	assert.Empty(t, check(167, 167), "a loss is reported once")
	assert.Equal(t, 1, checks, "sessions that stay down cost nothing")
	assert.Empty(t, check(168, 168), "one more failure is not another loss")
	assert.Empty(t, check(2, 0), "the sessions are back")
	assert.Contains(t, check(6, 6), "6 terminals", "another loss")
	assert.Empty(t, check(20, 0), "failures with their terminals open")

	home.profile = "work"
	notice = check(40, 40)
	assert.Contains(t, notice, "agent-deck -p work fleet recover --yes")
	assert.LessOrEqual(t, lipgloss.Width(" "+notice+" "), 80)
}

func TestNoticeEndsOnlyItself(t *testing.T) {
	home := NewHome()
	assert.NotNil(t, home.showNotice("second", lostSessionsNoticeTime))
	home.Update(clearMaintenanceMsg{text: "first"})
	assert.Equal(t, "second", home.maintenanceMsg)
	home.Update(clearMaintenanceMsg{text: "second"})
	assert.Empty(t, home.maintenanceMsg)
}

// The dialog resumes a conversation by its id, as `add --resume-session` does.
func TestCreateSessionRefusesAHeldConversation(t *testing.T) {
	const id = "0a1b2c3d-1111-4222-8333-444455556666"
	home := NewHome()
	home.instances = []*session.Instance{{ID: "holder-id", Title: "holder", Tool: "claude", ClaudeSessionID: id}}
	options, err := session.MarshalToolOptions(&session.ClaudeOptions{SessionMode: "resume", ResumeSessionID: id})
	assert.NoError(t, err)
	cmd := home.createSessionInGroupWithWorktreeAndOptions("again", t.TempDir(), "", "claude", "", "", "", "",
		false, false, options, nil, "", "", "", false, nil, "", "", "temp", false)
	created, ok := cmd().(sessionCreatedMsg)
	assert.True(t, ok)
	assert.ErrorContains(t, created.err, `"holder"`)
	assert.Nil(t, created.instance)
}
