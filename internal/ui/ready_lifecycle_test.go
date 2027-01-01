package ui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

// Run the real start, claim and refill paths, with a disposable CLI that
// draws a prompt but never contacts an account.
func TestReadySessionRefill(t *testing.T) {
	skipIfNoTmuxBinaryUI(t)
	home := setXDGTestHome(t)
	dir := t.TempDir()
	writeXDGTestConfig(t, home, "[ui]\nready_session_path = \""+dir+"\"\n[claude]\nhooks_enabled = false\n")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	const fake = `#!/bin/sh
printf 'Claude Code\n─────────────────────────────────────────────────────\n❯ \n─────────────────────────────────────────────────────\n'
exec sleep 60
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	prev := waitTimerPrimary
	waitTimerPrimary = func() bool { return true }
	t.Cleanup(func() { waitTimerPrimary = prev })
	source := session.NewInstanceWithTool("source", dir, "claude")
	source.Command = "claude"
	h := &Home{ctx: context.Background(), profile: "test", instances: []*session.Instance{source}}
	h.startReadyPool(dir)
	t.Cleanup(h.StopReadySessions)
	wait := func() *session.Instance {
		deadline := time.Now().Add(22 * time.Second)
		for time.Now().Before(deadline) {
			h.ready.mu.Lock()
			s := h.ready.slots["claude"]
			h.ready.mu.Unlock()
			if s != nil {
				return s.inst
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("no waiting prompt")
		return nil
	}
	first := wait()
	start := time.Now()
	msg := h.createSessionInGroupWithWorktreeAndOptions("claimed", dir, "claude", "claude", "test", "", "", "", false, false, nil, nil, "", "", "", false, nil, "", "", "", true)().(sessionCreatedMsg)
	t.Logf("creation through shared path %v", time.Since(start))
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	t.Cleanup(func() { _ = msg.instance.KillAndWait() })
	if msg.instance != first || !msg.instance.GetAutoName() {
		t.Fatal("failed to claim waiting instance")
	}
	replacement := wait()
	if replacement.ID == first.ID || replacement.ClaudeSessionID == first.ClaudeSessionID {
		t.Fatal("recycled conversation")
	}
	h.StopReadySessions()
	if exists, err := replacement.GetTmuxSession().ProbeExists(); err != nil || exists {
		t.Fatalf("replacement survived shutdown: %v", err)
	}
	if exists, err := first.GetTmuxSession().ProbeExists(); err != nil || !exists {
		t.Fatal("shutdown killed claimed prompt")
	}
}
