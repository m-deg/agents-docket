package ui

import (
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

func TestNewSessionDuringReload(t *testing.T) {
	for _, kind := range []string{"create", "fork"} {
		t.Run(kind, func(t *testing.T) {
			h := reload2933Home(t)
			h.launchingSessions = make(map[string]time.Time)
			h.attachOnCreate = true
			old := h.sessionLoadSequence
			inst := session.NewInstance("new", t.TempDir())
			inst.GroupPath = "g"
			inst.Tool = "shell"
			if kind == "create" {
				h.Update(sessionCreatedMsg{instance: inst})
			} else {
				h.Update(sessionForkedMsg{instance: inst, sourceID: "g1"})
			}
			if h.instanceByID[inst.ID] != inst || h.flatItems[h.cursor].Session != inst {
				t.Fatal("new session not selected during reload")
			}
			if kind == "create" && inst.GetLastAccessedAtThreadSafe().IsZero() {
				t.Fatal("new session was not opened")
			}
			if h.sessionLoadSequence == old {
				t.Fatal("stale reload could overwrite the selection")
			}
		})
	}
}
