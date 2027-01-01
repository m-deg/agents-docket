package tmux

import (
	"fmt"
	"strings"
	"testing"
)

func TestStandbyHiddenUntilClaim(t *testing.T) {
	s := NewSession("standby-codex", t.TempDir())
	s.InstanceID = "test-id"
	s.MarkStandby("test")

	s.RunCommandAsInitialProcess = true
	if err := s.Start("sleep 60"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Kill() })
	visible := func() bool {
		sessions, err := DiscoverAllTmuxSessions()
		if err != nil {
			t.Fatal(err)
		}
		for _, other := range sessions {
			if s.Name == other.Name {
				return true
			}
		}
		return false
	}
	ReapStandby("test", func(string) bool { return true })
	if visible() || !s.StandbyUntouched() {
		t.Fatal("waiting session should be marked and hidden")
	}
	if err := s.ClaimStandby(); err != nil {
		t.Fatal(err)
	}
	if !visible() || s.ClaimStandby() == nil {
		t.Fatal("claim must publish exactly once")
	}
	ReapStandby("test", func(string) bool { return true })
	if !visible() {
		t.Fatal("cleanup removed claimed session")
	}
}

func TestStandbyDeadOwnerCleanup(t *testing.T) {
	s := NewSession("standby-claude", t.TempDir())
	s.InstanceID = "test-id"
	s.MarkStandby("test")
	parts := strings.Split(s.StandbyMarker, ":")
	s.StandbyMarker = fmt.Sprintf("%s:99999999:test-id", parts[0])
	s.RunCommandAsInitialProcess = true
	if err := s.Start("sleep 60"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Kill() })
	ReapStandby("other", func(string) bool { return true })
	ReapStandby("test", func(string) bool { return false })
	if !s.StandbyUntouched() {
		t.Fatal("removed another profile's session or persisted session")
	}
	ReapStandby("test", func(id string) bool { return id == "test-id" })
	if exists, err := s.ProbeExists(); err != nil || exists {
		t.Fatalf("leftover exists=%v err=%v", exists, err)
	}
}

func TestStandbyExposeWhenChanged(t *testing.T) {
	s := NewSession("standby-claude", t.TempDir())
	s.InstanceID = "changed"
	s.MarkStandby("test")
	s.StandbyMarker = strings.Split(s.StandbyMarker, ":")[0] + ":99999999:changed"
	s.RunCommandAsInitialProcess = true
	if err := s.Start("sleep 60"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Kill() })
	if err := s.runBoundedRun("split-window", "-d", "-t", "="+s.Name+":", "sleep 60"); err != nil {
		t.Fatal(err)
	}
	if s.ClaimStandby() == nil {
		t.Fatal("accepted an altered session")
	}
	ReapStandby("test", func(string) bool { return true })
	out, err := s.runBoundedOutput("display-message", "-p", "-t", "="+s.Name+":", "#{@agentdeck_ready}|#{window_panes}")
	if err != nil || strings.TrimSpace(string(out)) != "|2" {
		t.Fatalf("changed session disappeared or stayed hidden: %q %v", out, err)
	}
}
